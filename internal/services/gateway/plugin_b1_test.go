package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// ---- authenticator: single-row lookup, DB scopes authoritative ----

type fakeTokenVerifier struct {
	clients map[string]string // token -> client id
}

func (f *fakeTokenVerifier) VerifyAccessToken(_ context.Context, raw string) (*oauth.AccessTokenInfo, error) {
	id, ok := f.clients[raw]
	if !ok {
		return nil, oauth.ErrInvalidToken
	}
	return &oauth.AccessTokenInfo{ClientID: id}, nil
}

type fakePluginLookup struct {
	byClient     map[string]plugin.PluginRecord
	byID         map[string]plugin.PluginRecord
	clientLookup int
	listCalls    int
}

func (f *fakePluginLookup) GetPlugin(_ context.Context, id string) (plugin.PluginRecord, error) {
	rec, ok := f.byID[id]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (f *fakePluginLookup) GetPluginByClientID(_ context.Context, clientID string) (plugin.PluginRecord, error) {
	f.clientLookup++
	rec, ok := f.byClient[clientID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func TestOAuthPluginAuthenticatorUsesSingleRowLookupAndDBScopes(t *testing.T) {
	lookup := &fakePluginLookup{byClient: map[string]plugin.PluginRecord{
		"urc_ok":         {ID: "ok-plugin", Enabled: true, ApprovedByOperator: true, ApprovedScopes: []string{"mail:read"}},
		"urc_off":        {ID: "off-plugin", Enabled: false, ApprovedByOperator: true, ApprovedScopes: []string{"mail:read"}},
		"urc_unapproved": {ID: "unapproved", Enabled: true, ApprovedByOperator: false, ApprovedScopes: []string{"mail:read"}},
	}}
	auth := &oauthPluginAuthenticator{
		oauth:   &fakeTokenVerifier{clients: map[string]string{"tok-ok": "urc_ok", "tok-off": "urc_off", "tok-unapproved": "urc_unapproved", "tok-unknown": "urc_unknown"}},
		plugins: lookup,
	}

	ident, err := auth.Authenticate(t.Context(), "tok-ok")
	if err != nil {
		t.Fatalf("healthy plugin must authenticate: %v", err)
	}
	// The DB approved_scopes column is authoritative (the OAuth client may carry a wider scope set).
	if ident.PluginID != "ok-plugin" || !slices.Equal(ident.ApprovedScopes, []string{"mail:read"}) {
		t.Fatalf("unexpected identity: %+v", ident)
	}
	if lookup.clientLookup != 1 {
		t.Fatalf("expected exactly one single-row client lookup, got %d", lookup.clientLookup)
	}

	for _, tok := range []string{"tok-off", "tok-unapproved", "tok-unknown", "tok-invalid"} {
		if _, err := auth.Authenticate(t.Context(), tok); !errors.Is(err, ErrPluginUnauthorized) {
			t.Fatalf("token %s must be unauthorized, got %v", tok, err)
		}
	}
}

// ---- governance: fail-closed + domain scope ----

func TestPluginHostMailboxAccessFailsClosedWithoutGovernance(t *testing.T) {
	store := newStubPluginHostStore(PluginSelfConfig{
		PluginID:       "ext-app",
		ApprovedScopes: []string{"mail:read"},
		ContentPolicy:  ContentPolicySummary,
	})
	store.links[1] = PluginAccountLink{
		ID: 1, PluginID: "ext-app", MailboxID: 7, ExternalSubject: "tg:7",
		DelegatedScopes: []string{"mail:read"}, ContentPolicy: ContentPolicySummary,
	}
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{
			"tok": {PluginID: "ext-app", ApprovedScopes: []string{"mail:read"}},
		}},
		Store: store,
		Mail:  &stubPluginMailProxy{},
	})
	w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 GOVERNANCE_UNAVAILABLE without governance, got %d body=%s", w.Code, w.Body.String())
	}
	if !jsonContains(w.Body.Bytes(), "GOVERNANCE_UNAVAILABLE") {
		t.Fatalf("expected GOVERNANCE_UNAVAILABLE code, got %s", w.Body.String())
	}
}

func TestPluginHostMailboxAccessEnforcesDomainScope(t *testing.T) {
	store := newStubPluginHostStore(PluginSelfConfig{
		PluginID:       "ext-app",
		ApprovedScopes: []string{"mail:read"},
		ContentPolicy:  ContentPolicySummary,
	})
	store.links[1] = PluginAccountLink{
		ID: 1, PluginID: "ext-app", MailboxID: 7, ExternalSubject: "tg:7",
		DelegatedScopes: []string{"mail:read"}, ContentPolicy: ContentPolicySummary,
	}
	gov := &stubPluginGovernanceStore{autoGrant: true, accountLinking: true, domainDenied: map[int64]bool{7: true}}
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{
			"tok": {PluginID: "ext-app", ApprovedScopes: []string{"mail:read"}},
		}},
		Store:      store,
		Governance: gov,
		Mail:       &stubPluginMailProxy{},
	})
	w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil)
	if w.Code != http.StatusForbidden || !jsonContains(w.Body.Bytes(), "PLUGIN_DOMAIN_NOT_ALLOWED") {
		t.Fatalf("expected 403 PLUGIN_DOMAIN_NOT_ALLOWED, got %d body=%s", w.Code, w.Body.String())
	}
	gov.domainDenied = nil
	if w := doPluginReq(r, http.MethodGet, "/mailboxes/7/folders", "tok", nil); w.Code != http.StatusOK {
		t.Fatalf("expected 200 once the domain is allowed, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestSelfCheckPluginHostGovernance(t *testing.T) {
	if selfCheckPluginHostGovernance(zap.NewNop(), &PluginHostDeps{}) {
		t.Fatal("self-check must fail without a governance store")
	}
	if !selfCheckPluginHostGovernance(zap.NewNop(), &PluginHostDeps{Governance: &stubPluginGovernanceStore{}}) {
		t.Fatal("self-check must pass with a governance store")
	}
}

// ---- host control hook approval fields ----

func TestHostControlApprovedHookExposesApprovalFields(t *testing.T) {
	raw, err := json.Marshal(HostControlApprovedHook{Stage: "auth_login", SecurityCritical: true, Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["security_critical"] != true || m["approved"] != true {
		t.Fatalf("hook entries must expose security_critical and approved: %s", raw)
	}
}

// ---- boot tolerance ----

type bootFaultStore struct {
	plugin.Store
	plugin.CompatStore
	listErr   error
	listPanic bool
}

func (s *bootFaultStore) ListPlugins(context.Context) ([]plugin.PluginRecord, error) {
	if s.listPanic {
		panic("simulated store panic")
	}
	return nil, s.listErr
}

func (s *bootFaultStore) ListHookStageSafeModes(context.Context) ([]plugin.HookStageSafeModeRecord, error) {
	return nil, nil
}

type noopBinder struct{}

func (noopBinder) BindClient(_ context.Context, _ int64, pluginID string, _ []string) (string, string, error) {
	return "urc_" + pluginID, "urs_" + pluginID, nil
}

func TestRunBootCompatibilityCheckNeverStopsCore(t *testing.T) {
	cases := map[string]*bootFaultStore{
		"list error": {listErr: errors.New("db unreachable")},
		"list panic": {listPanic: true},
	}
	for name, store := range cases {
		t.Run(name, func(t *testing.T) {
			svc, err := plugin.NewService(store, noopBinder{})
			if err != nil {
				t.Fatal(err)
			}
			gw := &Service{logger: zap.NewNop(), openAPI: &OpenAPIDeps{Plugins: svc}}
			if err := gw.RunBootCompatibilityCheck(t.Context(), nil); err != nil {
				t.Fatalf("boot compatibility check must not return a fatal error, got %v", err)
			}
			if !gw.PluginSubsystemDegraded() {
				t.Fatal("expected the plugin subsystem to be flagged degraded")
			}
		})
	}
}

func TestRunBootCompatibilityCheckHealthyIsNotDegraded(t *testing.T) {
	svc, err := plugin.NewService(&bootFaultStore{}, noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	gw := &Service{logger: zap.NewNop(), openAPI: &OpenAPIDeps{Plugins: svc}}
	if err := gw.RunBootCompatibilityCheck(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if gw.PluginSubsystemDegraded() {
		t.Fatal("a clean boot must not be flagged degraded")
	}
}

func jsonContains(body []byte, needle string) bool {
	return strings.Contains(string(body), needle)
}
