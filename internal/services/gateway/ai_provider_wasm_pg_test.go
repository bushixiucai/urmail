package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type aiVendorTransport func(*http.Request) (*http.Response, error)

func (f aiVendorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Runs the independently released, signed application in the real WASM host.
// Only identity issuance and the off-site model are fixtures.
func TestOfficialAITaskWASMPostgres(t *testing.T) {
	path := os.Getenv("URMAIL_TEST_AI_ARTIFACT")
	if path == "" {
		t.Skip("set URMAIL_TEST_AI_ARTIFACT to a signed official application")
	}
	ctx := context.Background()
	t.Setenv("URMAIL_PLUGIN_KV_KEY", "integration-only-test-key")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := plugin.UnpackArchive(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := plugin.VerifyArchiveSignature(pkg, plugin.OfficialPublicKeyB64); err != nil {
		t.Fatal(err)
	}
	id := pkg.Manifest.ID
	if id != "urmail-ai" || pkg.Manifest.Providers == nil || len(pkg.Manifest.Providers.AITasks) != 6 {
		t.Fatal("unexpected artifact")
	}
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 219)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'fixture.test','delegated','active','fixture',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'member','member@fixture.test','x' FROM domains;`)
	if err != nil {
		t.Fatal(err)
	}
	who := aitask.Owner{TenantID: 1}
	if err = pool.QueryRow(ctx, "SELECT id FROM mailboxes").Scan(&who.MailboxID); err != nil {
		t.Fatal(err)
	}
	plugins, err := plugin.NewService(plugin.NewPGStore(pool.Pool), &pgPluginClientBinder{})
	if err != nil {
		t.Fatal(err)
	}
	plugins.SetCoreVersion("2.0.0")
	if _, err = plugins.InstallPackage(ctx, raw, false); err != nil {
		t.Fatal(err)
	}
	cfg := json.RawMessage(`{"provider":"openai","endpoint":"https://company.example/v1","api_key":"fixture-company","model":"company","enable_writing_assist":true,"enable_reading_assist":true,"personal_byok_mode":"public","cost_micros_per_thousand_tokens":1000}`)
	const pepper = "integration-only-pepper"
	if _, _, err = plugins.UpdatePluginConfig(ctx, id, pepper, cfg); err != nil {
		t.Fatal(err)
	}
	store := &pgPluginHostStore{plugins: plugins, pool: pool.Pool, pepper: pepper}
	gw := httptest.NewServer(newTestPluginHostRouter(PluginHostDeps{Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"token": {PluginID: id}}}, Store: store}))
	defer gw.Close()
	var calls, localCalls atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localCalls.Add(1)
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"bullets":["local summary"],"todos":[],"key_dates":[],"language":"en"}`}}}, "usage": map[string]int{"total_tokens": 7}})
	}))
	defer local.Close()
	vendor := &http.Client{Transport: aiVendorTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if r.URL.Path != "/v1/chat/completions" || r.URL.Host != req.Model+".example" || r.Header.Get("Authorization") != "Bearer fixture-"+req.Model {
			return nil, fmt.Errorf("unexpected provider configuration")
		}
		content := `{"subject":"Fixture subject","body":"Fixture draft","tone_notes":"","assumptions":[]}`
		if len(req.Messages) != 2 {
			return nil, fmt.Errorf("missing structured prompt")
		}
		switch prompt := req.Messages[0].Content; {
		case strings.Contains(prompt, `"revised_text"`):
			content = `{"revised_text":"Fixture improvement","changes":[],"tone":"neutral"}`
		case strings.Contains(prompt, `"translated_text"`):
			content = `{"translated_text":"Fixture translation","detected_source":"en"}`
		case strings.Contains(prompt, `"confidence"`):
			content = `{"category":"work","confidence":0.9}`
		case strings.Contains(prompt, `"risk_level"`):
			content = `{"score":0.1,"risk_level":"low","reasons":[],"indicators":[]}`
		case strings.Contains(prompt, `"bullets"`):
			content = `{"bullets":["Fixture summary"],"todos":[],"key_dates":[],"language":"en"}`
		}
		body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}, "usage": map[string]int{"total_tokens": 11}})
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	mgr := pluginhost.NewHostManager(nil, nil)
	defer mgr.Close(ctx)
	err = mgr.LoadOrUpdate(ctx, pluginhost.PluginSpec{PluginID: id, Version: pkg.Manifest.Version, Digest: pkg.Digest, CoreVersion: "2.0.0", Enabled: true, PackageBytes: raw,
		ExplicitAllowedOrigins: []string{local.URL}, ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"core:api@1", "core:kv@1", "net:http@1"}, TokenProvider: pluginhost.StaticTokenProvider{AccessToken: "token"}, GatewayURL: gw.URL, GatewayClient: gw.Client(), OutboundClient: vendor,
		SSRFGuard: &ssrf.Guard{LookupIP: func(context.Context, string, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		}}, ConfigJSON: cfg})
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(pluginhost.NewServer(mgr, pluginhost.ServerConfig{ControlSecret: []byte("test-control")}))
	defer host.Close()
	client := aitask.HostProvider{Client: plugin.ProviderClient{BaseURL: host.URL, ControlSecret: "test-control", HTTPClient: host.Client()}}
	if _, err = pool.Exec(ctx, "UPDATE integration.plugins SET enabled=true,status='running' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	access := plugin.NewPGWorkspaceAccessStore(pool.Pool)
	if _, err = access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: id, VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	service := aitask.NewMailboxService(pool, client, access)
	for _, task := range []string{aitask.Draft, aitask.Improve, aitask.Summary, aitask.Risk, aitask.Translate, aitask.Classify} {
		if err = service.SetDefaultProvider(ctx, task, id); err != nil {
			t.Fatal(err)
		}
	}
	if err = service.SetBudget(ctx, who, aitask.Budget{Calls: 1, Tokens: 20000, CostMicros: 20000}); err != nil {
		t.Fatal(err)
	}
	draft := aitask.RunRequest{Owner: who, Task: aitask.Draft, Input: aitask.Input{Instruction: "Write a meeting invitation."}, RequestID: "first"}
	check := func(r aitask.RunRequest, want error, expected string, expectedCalls int32) {
		t.Helper()
		out, err := service.Run(ctx, r)
		if !errors.Is(err, want) || calls.Load() != expectedCalls || (want == nil && (out.Status != "completed" || !strings.Contains(string(out.Result), expected))) {
			t.Fatalf("%s: status=%s error=%v, vendor calls=%d", r.RequestID, out.Status, err, calls.Load())
		}
	}
	check(draft, aitask.ErrDenied, "", 0)
	if _, err = pool.Exec(ctx, "INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES ($1,$2,$3,ARRAY['mail:read'])", who.TenantID, who.MailboxID, id); err != nil {
		t.Fatal(err)
	}
	check(draft, aitask.ErrConsent, "", 0)
	if err = service.SetCloudConsent(ctx, who, id, true); err != nil {
		t.Fatal(err)
	}
	check(draft, nil, "Fixture draft", 1)
	check(draft, nil, "Fixture draft", 1)
	draft.RequestID = "over-budget"
	check(draft, aitask.ErrBudget, "", 1)
	prefs := func(method, body string) string {
		t.Helper()
		response, err := mgr.CallHTTP(ctx, id, plugingo.HTTPRequest{Method: method, Path: "/preferences", Headers: map[string]string{"X-Urmail-Mailbox-ID": strconv.FormatInt(who.MailboxID, 10)}, BodyB64: base64.StdEncoding.EncodeToString([]byte(body))})
		b, _ := base64.StdEncoding.DecodeString(response.BodyB64)
		if err != nil || response.Status != 200 {
			t.Fatalf("preferences %s: %v status=%d body=%s", method, err, response.Status, b)
		}
		return string(b)
	}
	prefs("PATCH", `{"use_custom":true,"provider":"openai","endpoint":"https://personal.example/v1","model":"personal","api_key":"fixture-personal"}`)
	if body := prefs("GET", ""); strings.Contains(body, "fixture-personal") || !strings.Contains(body, `"key_configured":true`) {
		t.Fatal("personal settings failed to redact the key")
	}
	var stored []byte
	if err = pool.QueryRow(ctx, "SELECT value FROM integration.plugin_kv WHERE plugin_id=$1 AND key=$2", id, "secret:user_cfg:"+strconv.FormatInt(who.MailboxID, 10)).Scan(&stored); err != nil || bytes.Contains(stored, []byte("fixture-personal")) {
		t.Fatal("personal credential was not persisted as a secret", err)
	}
	improve := aitask.RunRequest{Owner: who, Task: aitask.Improve, Input: aitask.Input{Draft: "Make this more concise."}, RequestID: "personal"}
	if err = service.SetCloudConsent(ctx, who, id, false); err != nil {
		t.Fatal(err)
	}
	check(improve, aitask.ErrConsent, "", 1)
	if err = service.SetCloudConsent(ctx, who, id, true); err != nil {
		t.Fatal(err)
	}
	check(improve, nil, "Fixture improvement", 2)
	rows, err := service.Usage(ctx, who)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.Calls != 1 || row.Tokens != 11 || row.HeldCalls != 0 || (row.Payer == aitask.Company && row.CostMicros != 11) || (row.Payer == aitask.Personal && row.CostMicros != 0) {
			t.Fatal("wrong settlement", row)
		}
	}
	message := aitask.NativeMessage("INBOX", 12, 42)
	for i, tc := range []struct{ task, want string }{{aitask.Summary, "Fixture summary"}, {aitask.Translate, "Fixture translation"}, {aitask.Classify, "work"}, {aitask.Risk, "low"}} {
		r := aitask.RunRequest{Owner: who, Task: tc.task, RequestID: "reading-" + tc.task, Message: &message, Input: aitask.Input{Body: "Meeting at noon.", TargetLanguage: "zh"}}
		check(r, nil, tc.want, int32(i)+3)
	}
	if err = service.SetCloudConsent(ctx, who, id, false); err != nil {
		t.Fatal(err)
	}
	saved, err := service.Summaries(ctx, who, message)
	if err != nil || len(saved) != 1 {
		t.Fatal("saved summary after cloud revocation", saved, err)
	}
	prefs("PATCH", `{"use_custom":false}`)
	localConfig, _ := json.Marshal(map[string]any{"provider": "openai", "model": "local", "cost_micros_per_thousand_tokens": 0, "endpoint": local.URL + "/v1", "allow_private_endpoint": true, "allowed_private_endpoints": []string{local.URL + "/v1"}})
	if _, _, err = plugins.UpdatePluginConfig(ctx, id, pepper, localConfig); err != nil {
		t.Fatal(err)
	}
	if err = service.SetBudget(ctx, who, aitask.Budget{Calls: 2, Tokens: 30000, CostMicros: 30000}); err != nil {
		t.Fatal(err)
	}
	message = aitask.NativeMessage("INBOX", 13, 42)
	localRequest := aitask.RunRequest{Owner: who, Task: aitask.Summary, Message: &message, Input: aitask.Input{Body: "Local summary only."}}
	check(localRequest, nil, "local summary", 6)
	check(localRequest, nil, "local summary", 6)
	if localCalls.Load() != 1 {
		t.Fatalf("expected one private call, got %d", localCalls.Load())
	}

}
