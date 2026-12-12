package pluginhost

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter/conformance"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 本文件是 M5-T3b 的独立 PG 测试：真实 WASM 示例提供方（sdk/examples/source-sync-example）经插件宿主 HTTP、
// plugin.ProviderClient、provideradapter（PGGrants / PGSafeMode）整条链路；以及 M3 远程路径（真实 remote.Service，TLS 夹具服务）。
// 未设置 URMAIL_TEST_DATABASE_URL 时 testdb 自动跳过。

const (
	syncWasmPlugin   = "example-source-sync"
	syncRemotePlugin = "remote-agenda"
	syncCalScopes    = `ARRAY['source.calendar:read','source.calendar:write','source.contacts:read','source.contacts:write']`
)

var (
	exampleWasmOnce sync.Once
	exampleWasm     []byte
	exampleWasmErr  error
)

func syncRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// buildSyncExample 编译 sdk/examples/source-sync-example（每个测试进程只编译一次）。
func buildSyncExample(t *testing.T) (manifest []byte, wasm []byte) {
	t.Helper()
	root := syncRepoRoot(t)
	exampleWasmOnce.Do(func() {
		dir, err := os.MkdirTemp("", "urmail-source-sync-example-")
		if err != nil {
			exampleWasmErr = err
			return
		}
		out := filepath.Join(dir, "plugin.wasm")
		cmd := exec.CommandContext(context.Background(), "go", "build", "-buildmode=c-shared", "-o", out, "./sdk/examples/source-sync-example")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if b, err := cmd.CombinedOutput(); err != nil {
			exampleWasmErr = errors.New("build example: " + err.Error() + "\n" + string(b))
			return
		}
		exampleWasm, exampleWasmErr = os.ReadFile(out)
		_ = os.RemoveAll(dir)
	})
	if exampleWasmErr != nil {
		t.Fatal(exampleWasmErr)
	}
	raw, err := os.ReadFile(filepath.Join(root, "sdk", "examples", "source-sync-example", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw, exampleWasm
}

type syncPG struct {
	t        *testing.T
	ctx      context.Context
	pool     *db.Pool
	hostHits atomic.Int64
	// rewrite 非空时取代宿主应答（模拟提供方的特定应答）。
	rewrite atomic.Pointer[func(plugingo.ProviderRequest) *plugingo.ProviderResponse]
	client  plugin.ProviderClient
	salt    []byte

	manifestRaw []byte
}

// seedWasmPlugin 种入（或重置为）初始状态：示例插件已批准、已启用，邮箱 1 已授权，安全模式关闭。
func (s *syncPG) seedWasmPlugin() {
	s.t.Helper()
	s.exec(`DELETE FROM integration.mailbox_plugin_grants`)
	s.exec(`DELETE FROM integration.app_access_policies`)
	s.exec(`DELETE FROM integration.plugins`)
	s.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,enabled,status,approved_scopes)
	VALUES($1,'1.0.0','fixture',$2,true,true,'running',`+syncCalScopes+`)`, syncWasmPlugin, s.manifestRaw)
	s.exec(`INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode) VALUES('plugin',$1,'all')`, syncWasmPlugin)
	s.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES(1,1,$1,true,`+syncCalScopes+`)`, syncWasmPlugin)
	s.exec(`UPDATE ops.recovery_mode_state SET active=false WHERE id=1`)
}

// newSyncPG 建库、种入租户 / 两个邮箱 / 示例插件（已批准、已启用、邮箱 1 已授权），并起插件宿主 HTTP。
func newSyncPG(t *testing.T) *syncPG {
	t.Helper()
	ctx := t.Context()
	manifestRaw, wasm := buildSyncExample(t)
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 268)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'sync.example','delegated','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@sync.example','x'),(1,1,'b','b@sync.example','x')`)
	s := &syncPG{t: t, ctx: ctx, pool: pool, salt: []byte("sync-tenant-salt"), manifestRaw: manifestRaw}
	s.seedWasmPlugin()
	var manifest ManifestV2
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(func() { manager.Close(context.Background()) })
	if err := manager.LoadOrUpdate(ctx, PluginSpec{PluginID: manifest.ID, CoreVersion: "2.7.0", Enabled: true,
		PackageBytes: buildTestURPlug(t, manifest, wasm, nil)}); err != nil {
		t.Fatal(err)
	}
	host := NewServer(manager, ServerConfig{ControlSecret: []byte("sync-control")})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hostHits.Add(1)
		if f := s.rewrite.Load(); f != nil {
			body, _ := io.ReadAll(r.Body)
			var req plugingo.ProviderRequest
			if json.Unmarshal(body, &req) == nil {
				if resp := (*f)(req); resp != nil {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(resp)
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		host.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.client = plugin.ProviderClient{BaseURL: srv.URL, ControlSecret: "sync-control"}
	return s
}

func (s *syncPG) exec(q string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.ctx, q, args...); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
}

func (s *syncPG) factory(caller provideradapter.Caller) *provideradapter.Factory {
	if caller == nil {
		caller = s.client
	}
	return provideradapter.NewFactory(provideradapter.Deps{
		Caller:   caller,
		Grants:   provideradapter.PGGrants{Pool: s.pool},
		SafeMode: provideradapter.PGSafeMode(s.pool),
		SaltFor:  func(int64) []byte { return s.salt },
	})
}

func syncLink(kind synctypes.Kind, mailbox int64, pluginID, source string) synctypes.LinkRef {
	return synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: mailbox}, Kind: kind,
		Endpoint: "provider://" + pluginID + "/" + source, Direction: "both"}
}

func syncICS(uid, summary string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTART:20261211T120000Z\r\nDTEND:20261211T130000Z\r\nSUMMARY:" + summary + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

func wantAdapterCode(t *testing.T, err error, code synctypes.ErrorCode) *synctypes.AdapterError {
	t.Helper()
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want adapter code %s", err, code)
	}
	return ae
}

// TestDAVSourceSyncPG 依次运行本文件的全部场景。WASM 编译较慢，因此共用一个库 / 宿主；
// 每个场景前把授权状态复位（seedWasmPlugin）并清掉应答改写。
func TestDAVSourceSyncPG(t *testing.T) {
	s := newSyncPG(t)
	cases := []struct {
		name string
		fn   func(*testing.T, *syncPG)
	}{
		{"WasmExampleRoundTrip", syncCaseWasmExampleRoundTrip},
		{"WasmExamplePassesConformance", syncCaseWasmExamplePassesConformance},
		{"RevocationRejectsNextCall", syncCaseRevocationRejectsNextCall},
		{"SafeModeLifts", syncCaseSafeModeLifts},
		{"WriteScopeMustBeApproved", syncCaseWriteScopeMustBeApproved},
		{"AuthExpiredDoesNotRevoke", syncCaseAuthExpiredDoesNotRevoke},
		{"MaliciousResponsesAreRejected", syncCaseMaliciousResponsesAreRejected},
		{"RemoteProviderPath", syncCaseRemoteProviderPath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s.seedWasmPlugin()
			s.rewrite.Store(nil)
			tc.fn(t, s)
		})
	}
}

func syncCaseWasmExampleRoundTrip(t *testing.T, s *syncPG) {
	ad, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	caps, err := ad.Describe(s.ctx)
	if err != nil || !caps.CanWrite || caps.CursorKind != "provider" || caps.Scheduling.Upstream != "none" {
		t.Fatalf("describe: %+v %v", caps, err)
	}
	created, err := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u1", "Hosted"), RequestID: "wasm-1"})
	if err != nil || created.Status != "created" || created.Key == "" {
		t.Fatalf("create: %+v %v", created, err)
	}
	// 同一 request_id 重放（实例池复用同一 WASM 实例）：结果一致，不重复创建。
	again, err := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u1", "Hosted"), RequestID: "wasm-1"})
	if err != nil || again.Key != created.Key || again.ETag != created.ETag {
		t.Fatalf("replay: %+v %v", again, err)
	}
	d, err := ad.Changes(s.ctx, "", 200)
	if err != nil || len(d.Items) != 1 || !d.FullComplete || d.NextCursor == "" {
		t.Fatalf("changes: %+v %v", d, err)
	}
	items, err := ad.Fetch(s.ctx, []string{created.Key, "absent"})
	if err != nil || len(items) != 1 || string(items[0].Content) != string(syncICS("u1", "Hosted")) {
		t.Fatalf("fetch: %+v %v", items, err)
	}
	if _, err = ad.Upsert(s.ctx, synctypes.UpsertOp{Key: created.Key, IfMatch: `"stale"`, Content: syncICS("u1", "x"), RequestID: "wasm-2"}); err == nil {
		t.Fatal("stale if_match accepted")
	} else {
		wantAdapterCode(t, err, synctypes.ErrPreconditionFailed)
	}
	if _, err := ad.Delete(s.ctx, synctypes.DeleteOp{Key: created.Key, RequestID: "wasm-del"}); err != nil {
		t.Fatal(err)
	}
	delta, err := ad.Changes(s.ctx, d.NextCursor, 200)
	if err != nil || len(delta.Removed) != 1 || delta.Removed[0] != created.Key {
		t.Fatalf("delta: %+v %v", delta, err)
	}
	// 未授权的邮箱 2：无法打开适配器（拒绝先于任何提供方调用）。
	hits := s.hostHits.Load()
	_, err = s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 2, syncWasmPlugin, "agenda"))
	wantAdapterCode(t, err, synctypes.ErrSourceForbidden)
	if s.hostHits.Load() != hits {
		t.Fatal("an ungranted mailbox reached the provider host")
	}
}

// 一致性套件对真实 WASM 示例（经 HTTP 宿主 + PG 授权）通过；日历与通讯录各一遍。
func syncCaseWasmExamplePassesConformance(t *testing.T, s *syncPG) {
	for contract, decl := range map[string]string{plugingo.ProviderCalendarSync: "agenda_sync", plugingo.ProviderContactsSync: "people_sync"} {
		rep := conformance.Run(s.ctx, conformance.Target{Contract: contract, ProviderID: decl, MailboxID: 1,
			Call: func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
				return s.client.Call(ctx, syncWasmPlugin, req)
			}})
		if !rep.OK(true) {
			for _, r := range rep.Results {
				if r.Status == conformance.Fail {
					t.Errorf("%s: %s failed: %s", contract, r.Name, r.Detail)
				}
			}
			t.Fatalf("%s did not pass in strict mode", contract)
		}
	}
}

// 撤权 / 移出启用范围 / 改指 / 安全模式：下一次调用即被拒，且不再触达提供方。
func syncCaseRevocationRejectsNextCall(t *testing.T, s *syncPG) {
	manifestRaw, _ := buildSyncExample(t)
	withoutDecl := func() string {
		var m map[string]any
		_ = json.Unmarshal(manifestRaw, &m)
		delete(m["providers"].(map[string]any), "ext")
		out, _ := json.Marshal(m)
		return string(out)
	}()
	renamedDecl := func() string {
		var m map[string]any
		_ = json.Unmarshal(manifestRaw, &m)
		ext := m["providers"].(map[string]any)["ext"].(map[string]any)
		ext["source.calendar.sync@1"].([]any)[0].(map[string]any)["id"] = "agenda_sync_v2"
		out, _ := json.Marshal(m)
		return string(out)
	}()
	cases := []struct {
		name      string
		sqls      []string
		args      []any
		reopenOK  bool // 新打开的适配器绑定到新声明（改声明本就需要重新批准）
		readsOK   bool // 读仍可用，仅写被拒
		temporary bool // 以 TEMPORARY（非 SOURCE_FORBIDDEN）拒绝
	}{
		{name: "mailbox write scope revoked", sqls: []string{`UPDATE integration.mailbox_plugin_grants SET granted_scopes=ARRAY['source.calendar:read'] WHERE mailbox_id=1`}, readsOK: true},
		{name: "mailbox read scope revoked", sqls: []string{`UPDATE integration.mailbox_plugin_grants SET granted_scopes=ARRAY[]::text[] WHERE mailbox_id=1`}},
		{name: "removed from the workspace", sqls: []string{`UPDATE integration.mailbox_plugin_grants SET added_to_workspace=false WHERE mailbox_id=1`}},
		{name: "admin write approval withdrawn", sqls: []string{`UPDATE integration.plugins SET approved_scopes=ARRAY['source.calendar:read','source.contacts:read']`}},
		{name: "operator approval withdrawn", sqls: []string{`UPDATE integration.plugins SET approved_by_operator=false`}},
		{name: "plugin disabled", sqls: []string{`UPDATE integration.plugins SET enabled=false`}},
		{name: "audience removed", sqls: []string{`UPDATE integration.app_access_policies SET denied_domain_ids=ARRAY[1]::bigint[]`}},
		{name: "declaration removed from the manifest", sqls: []string{`UPDATE integration.plugins SET manifest=$1`}, args: []any{withoutDecl}},
		{name: "declaration replaced by another id", sqls: []string{`UPDATE integration.plugins SET manifest=$1`}, args: []any{renamedDecl}, reopenOK: true},
		{name: "plugin uninstalled", sqls: []string{`DELETE FROM integration.mailbox_plugin_grants`, `DELETE FROM integration.app_access_policies`, `DELETE FROM integration.plugins`}},
		{name: "safe mode", sqls: []string{`UPDATE ops.recovery_mode_state SET active=true WHERE id=1`}, temporary: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s.seedWasmPlugin()
			f := s.factory(nil)
			ad, err := f.Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ad.Changes(s.ctx, "", 10); err != nil {
				t.Fatalf("baseline call: %v", err)
			}
			for i, q := range tc.sqls {
				if i == 0 {
					s.exec(q, tc.args...)
				} else {
					s.exec(q)
				}
			}
			hits := s.hostHits.Load()
			_, readErr := ad.Changes(s.ctx, "", 10)
			_, writeErr := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u", "s"), RequestID: "rev-" + tc.name})
			want := synctypes.ErrSourceForbidden
			if tc.temporary {
				want = synctypes.ErrTemporary
			}
			if tc.readsOK {
				if readErr != nil {
					t.Fatalf("a read must still be allowed: %v", readErr)
				}
			} else {
				wantAdapterCode(t, readErr, want)
			}
			if ae := wantAdapterCode(t, writeErr, want); ae.Uncertain {
				t.Fatal("a refused write never reached the provider and must not be Uncertain")
			}
			// 被拒的调用不得触达提供方宿主（只读放行时那一次读除外）。
			allowed := int64(0)
			if tc.readsOK {
				allowed = 1
			}
			if got := s.hostHits.Load() - hits; got != allowed {
				t.Fatalf("host was called %d time(s) after revocation, want %d", got, allowed)
			}
			// 新打开的适配器同样被拒。
			if !tc.readsOK && !tc.temporary && !tc.reopenOK {
				_, err = f.Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
				wantAdapterCode(t, err, synctypes.ErrSourceForbidden)
			}
		})
	}
}

func syncCaseSafeModeLifts(t *testing.T, s *syncPG) {
	ad, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE ops.recovery_mode_state SET active=true WHERE id=1`)
	_, err = ad.Describe(s.ctx)
	if ae := wantAdapterCode(t, err, synctypes.ErrTemporary); !errors.Is(ae, provideradapter.ErrSafeMode) {
		t.Fatalf("cause = %v", ae.Cause)
	}
	s.exec(`UPDATE ops.recovery_mode_state SET active=false WHERE id=1`)
	if _, err := ad.Describe(s.ctx); err != nil {
		t.Fatalf("leaving safe mode must restore service: %v", err)
	}
}

// 写 scope 必须被管理员批准：清单声明了 source.calendar:write 但批准集合里没有 → 整条可写同步不可用（读写都拒）。
func syncCaseWriteScopeMustBeApproved(t *testing.T, s *syncPG) {
	s.exec(`UPDATE integration.plugins SET approved_scopes=ARRAY['source.calendar:read','source.contacts:read']`)
	_, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err == nil {
		ad, _ := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
		_, err = ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u", "s"), RequestID: "r"})
	}
	wantAdapterCode(t, err, synctypes.ErrSourceForbidden)
	// 重新批准后恢复。
	s.exec(`UPDATE integration.plugins SET approved_scopes=` + syncCalScopes)
	ad, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u", "s"), RequestID: "r"}); err != nil {
		t.Fatal(err)
	}
}

// AUTH_EXPIRED → ErrAuthFailed（API 码 SYNC_AUTH_FAILED，引擎据此让链路进入「需处理」）；
// 绝不吊销授权：授权与启用状态原样保留，来源恢复后同一适配器继续可用。
func syncCaseAuthExpiredDoesNotRevoke(t *testing.T, s *syncPG) {
	ad, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	expired := func(plugingo.ProviderRequest) *plugingo.ProviderResponse {
		return &plugingo.ProviderResponse{Error: plugingo.SourceSyncErrAuthExpired}
	}
	s.rewrite.Store(&expired)
	_, err = ad.Changes(s.ctx, "", 10)
	wantAdapterCode(t, err, synctypes.ErrAuthFailed)
	_, err = ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("u", "s"), RequestID: "r"})
	if ae := wantAdapterCode(t, err, synctypes.ErrAuthFailed); ae.Uncertain {
		t.Fatal("an explicit AUTH_EXPIRED answer is definite")
	}
	var enabled, approved bool
	var granted int
	if err := s.pool.QueryRow(s.ctx, `SELECT enabled, approved_by_operator FROM integration.plugins WHERE id=$1`, syncWasmPlugin).Scan(&enabled, &approved); err != nil || !enabled || !approved {
		t.Fatalf("plugin state changed: enabled=%v approved=%v err=%v", enabled, approved, err)
	}
	if err := s.pool.QueryRow(s.ctx, `SELECT count(*) FROM integration.mailbox_plugin_grants WHERE mailbox_id=1 AND added_to_workspace`).Scan(&granted); err != nil || granted != 1 {
		t.Fatalf("grant changed: %d %v", granted, err)
	}
	s.rewrite.Store(nil)
	if _, err := ad.Changes(s.ctx, "", 10); err != nil {
		t.Fatalf("the source recovered; the same adapter must work again: %v", err)
	}
}

// 提供方回的畸形 / 超限数据经真实宿主 HTTP 到达适配器时整批拒收。
func syncCaseMaliciousResponsesAreRejected(t *testing.T, s *syncPG) {
	ad, err := s.factory(nil).Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncWasmPlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	respond := func(data any) {
		f := func(req plugingo.ProviderRequest) *plugingo.ProviderResponse {
			if req.Operation != plugingo.SourceSyncOpChanges {
				return nil
			}
			raw, _ := json.Marshal(data)
			return &plugingo.ProviderResponse{OK: true, Data: raw}
		}
		s.rewrite.Store(&f)
	}
	items := make([]map[string]string, 201)
	for i := range items {
		items[i] = map[string]string{"key": "k" + strconv.Itoa(i), "content": "x"}
	}
	respond(map[string]any{"mode": "full", "items": items, "full_complete": true})
	_, err = ad.Changes(s.ctx, "", 200)
	wantAdapterCode(t, err, synctypes.ErrTooLarge)
	respond(map[string]any{"mode": "full", "items": []map[string]string{{"key": "../../etc/passwd\x00"}}})
	_, err = ad.Changes(s.ctx, "", 200)
	wantAdapterCode(t, err, synctypes.ErrIncomplete)
	respond(map[string]any{"mode": "full", "items": []map[string]string{{"key": "a", "content": string(make([]byte, 262145))}}})
	_, err = ad.Changes(s.ctx, "", 200)
	wantAdapterCode(t, err, synctypes.ErrTooLarge)
	s.rewrite.Store(nil)
	if _, err := ad.Changes(s.ctx, "", 200); err != nil {
		t.Fatalf("a rejected batch must not poison later calls: %v", err)
	}
}

// ---- M3 远程路径：真实 remote.Service（签名 / SSRF 白名单 / TLS）+ 夹具远程服务 ----

const syncRemoteManifest = `{
	"schema_version": 5, "id": "remote-agenda", "version": "1.0.0",
	"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
	"config_schema": {},
	"scopes": ["remote.service:use","source.calendar:read","source.calendar:write"],
	"delegated_scopes": ["source.calendar:read","source.calendar:write"],
	"providers": {
		"sources": [{"id":"agenda","kind":"calendar"}],
		"ext": {
			"source.calendar.sync@1": [{"id":"agenda_sync","source_id":"agenda"}],
			"remote.service@1": [{"id":"agenda","contracts":["source.calendar@1","source.calendar.sync@1"],"max_concurrency":2}]
		}
	},
	"host_capabilities": []
}`

func syncCaseRemoteProviderPath(t *testing.T, s *syncPG) {
	if _, err := plugin.ParseManifest([]byte(syncRemoteManifest)); err != nil {
		t.Fatalf("remote fixture manifest invalid: %v", err)
	}
	s.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities,publisher)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',ARRAY['remote.service:use','source.calendar:read','source.calendar:write'],true,ARRAY[]::text[],$3)`,
		syncRemotePlugin, syncRemoteManifest, plugin.OfficialPublisher)
	s.exec(`INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode) VALUES('plugin',$1,'all')`, syncRemotePlugin)
	s.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES(1,1,$1,true,ARRAY['source.calendar:read','source.calendar:write'])`, syncRemotePlugin)

	// 夹具远程服务：把 RemoteRequest 还原成 ProviderRequest 交给内存参考提供方（不验签：验签由 remote 包自己的测试覆盖）。
	mem := plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2, Scheduling: &plugingo.SourceSyncScheduling{Mode: "none"}})
	var remoteHits atomic.Int64
	var failNext atomic.Value // 一个 *plugingo.ProviderResponse：下一次应答用它
	remoteSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		var rr plugingo.RemoteRequest
		if json.Unmarshal(body, &rr) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if v, ok := failNext.Load().(*plugingo.ProviderResponse); ok && v != nil {
			failNext.Store((*plugingo.ProviderResponse)(nil))
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		out := plugingo.HandleSourceSync(plugingo.ProviderRequest{Contract: rr.Contract, ID: rr.ID, Operation: rr.Operation,
			RequestID: rr.RequestID, MailboxID: rr.MailboxID, Payload: rr.Payload}, mem)
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(remoteSrv.Close)
	u, _ := url.Parse(remoteSrv.URL)
	port, _ := strconv.Atoi(u.Port())
	roots := x509.NewCertPool()
	roots.AddCert(remoteSrv.Certificate())

	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := remote.NewStore(s.pool.Pool)
	signer, err := remote.NewTokenSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	svc := remote.New(remote.Config{
		Store: store, Keys: remote.NewKeyManager(store, box), Plugins: plugin.NewPGStore(s.pool.Pool), Tokens: signer,
		Client: &remotehttp.Client{TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
	})
	if _, err := svc.SetEndpoint(s.ctx, syncRemotePlugin, "agenda", remoteSrv.URL+"/urmail", 1); err != nil {
		t.Fatalf("SetEndpoint: %v", err)
	}
	if _, err := svc.AddAllow(s.ctx, syncRemotePlugin, remote.AllowInput{Kind: "cidr", Value: "127.0.0.1/32", Ports: []int{port}}, 1); err != nil {
		t.Fatalf("AddAllow: %v", err)
	}
	if _, err := svc.SetEnabled(s.ctx, syncRemotePlugin, "agenda", true, 1); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	plugin.SetRemoteDispatcher(svc)
	t.Cleanup(func() { plugin.SetRemoteDispatcher(nil) })

	// 传输对适配器透明：Caller 仍是同一个 plugin.ProviderClient（宿主地址甚至可以是无效的），
	// 远程声明的契约由进程级分派器接走。
	f := s.factory(plugin.ProviderClient{BaseURL: "http://127.0.0.1:1", ControlSecret: "unused"})
	ad, err := f.Open(s.ctx, syncLink(synctypes.KindCalendar, 1, syncRemotePlugin, "agenda"))
	if err != nil {
		t.Fatal(err)
	}
	hostBefore := s.hostHits.Load()
	caps, err := ad.Describe(s.ctx)
	if err != nil || !caps.CanWrite {
		t.Fatalf("describe via remote: %+v %v", caps, err)
	}
	res, err := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("r1", "Remote"), RequestID: "remote-1"})
	if err != nil || res.Status != "created" {
		t.Fatalf("upsert via remote: %+v %v", res, err)
	}
	if replay, err := ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("r1", "Remote"), RequestID: "remote-1"}); err != nil || replay.Key != res.Key {
		t.Fatalf("remote replay: %+v %v", replay, err)
	}
	d, err := ad.Changes(s.ctx, "", 200)
	if err != nil || len(d.Items) != 1 || !d.FullComplete {
		t.Fatalf("changes via remote: %+v %v", d, err)
	}
	if remoteHits.Load() != 4 || s.hostHits.Load() != hostBefore {
		t.Fatalf("remote hits=%d, WASM host hits changed by %d", remoteHits.Load(), s.hostHits.Load()-hostBefore)
	}
	// 远程服务的 AUTH_EXPIRED 同样映射为 ErrAuthFailed，且不吊销。
	failNext.Store(&plugingo.ProviderResponse{Error: plugingo.SourceSyncErrAuthExpired})
	_, err = ad.Changes(s.ctx, "", 10)
	wantAdapterCode(t, err, synctypes.ErrAuthFailed)
	if _, err := ad.Changes(s.ctx, "", 10); err != nil {
		t.Fatalf("remote recovered: %v", err)
	}
	// 熔断 / 关闭远程服务：错误是临时的（不是撤权），写不会被标成 Uncertain（请求没发出去）。
	if _, err := svc.SetEnabled(s.ctx, syncRemotePlugin, "agenda", false, 1); err != nil {
		t.Fatal(err)
	}
	_, err = ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("r2", "Remote2"), RequestID: "remote-2"})
	if err == nil {
		t.Fatal("a disabled remote service accepted a write")
	}
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) || ae.Code == synctypes.ErrSourceForbidden {
		t.Fatalf("a disabled remote service is not a revocation: %v", err)
	}
	// 撤权同样适用于远程来源。
	if _, err := svc.SetEnabled(s.ctx, syncRemotePlugin, "agenda", true, 1); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE integration.mailbox_plugin_grants SET granted_scopes=ARRAY['source.calendar:read'] WHERE plugin_id=$1`, syncRemotePlugin)
	hits := remoteHits.Load()
	_, err = ad.Upsert(s.ctx, synctypes.UpsertOp{IfNoneMatch: true, Content: syncICS("r3", "Remote3"), RequestID: "remote-3"})
	wantAdapterCode(t, err, synctypes.ErrSourceForbidden)
	if remoteHits.Load() != hits {
		t.Fatal("a revoked grant still reached the remote service")
	}
}
