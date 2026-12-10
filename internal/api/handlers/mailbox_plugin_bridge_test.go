package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type proxyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f proxyRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type stubPluginResolver struct {
	plugins         map[string]plugin.PluginRecord
	domainAllowed   map[string]map[int64]bool
	capabilities    map[string][]plugin.CapabilityProviderRecord
	mailboxDomainID int64
	mailboxDomain   string
}

func (s *stubPluginResolver) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	rec, ok := s.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (s *stubPluginResolver) IsPluginAllowedForDomain(_ context.Context, pluginID string, domainID int64) (bool, error) {
	if m, ok := s.domainAllowed[pluginID]; ok {
		if allowed, exists := m[domainID]; exists {
			return allowed, nil
		}
		return false, nil
	}
	return true, nil
}

func (s *stubPluginResolver) ListCapabilityProviders(_ context.Context, capability string, _ int64) ([]plugin.CapabilityProviderRecord, error) {
	return s.capabilities[capability], nil
}

func (s *stubPluginResolver) ResolveMailboxDomain(_ context.Context, _ int64, address string) (int64, string, error) {
	dom := s.mailboxDomain
	if dom == "" {
		dom = domainFromEmail(address)
	}
	return s.mailboxDomainID, dom, nil
}

func setupBridgeRouter(h *MailboxPluginBridgeHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	v1.GET("/oauth/plugin/:plugin_id/callback", HandleGenericPluginOAuthCallback)

	mb := v1.Group("/mailbox")
	mb.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 42,
			Address:   "alice@example.com",
		})
		c.Next()
	})
	mb.Any("/plugins/:plugin_id/rpc/*path", h.HandlePluginRPC)
	mb.Any("/capabilities/:capability/*path", h.HandleCapabilityRPC)
	return r
}

func TestMailboxPluginBridgeRPCDomainDenialAndForwarding(t *testing.T) {
	var capturedURL string
	var capturedSecret string
	var capturedReq plugingo.HTTPRequest

	resolver := &stubPluginResolver{
		plugins: map[string]plugin.PluginRecord{
			"notes-ext": {ID: "notes-ext", Enabled: true, Status: plugin.StatusRunning},
			"blocked":   {ID: "blocked", Enabled: true, Status: plugin.StatusRunning},
			"disabled":  {ID: "disabled", Enabled: false, Status: plugin.StatusStopped},
		},
		domainAllowed: map[string]map[int64]bool{
			"notes-ext": {10: true},
			"blocked":   {10: false},
		},
		mailboxDomainID: 10,
		mailboxDomain:   "example.com",
	}

	respBytes, _ := json.Marshal(plugingo.HTTPResponse{
		Status:  http.StatusCreated,
		Headers: map[string]string{"Content-Type": "application/json", "X-Request-Id": "req-123", "X-Plugin-Echo": "ok", "Set-Cookie": "sid=evil"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"saved":true}`)),
	})

	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "bridge-secret-1",
		PluginResolver:    resolver,
		AccessStore:       newStubWorkspaceAccessStore(),
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				capturedURL = r.URL.String()
				capturedSecret = r.Header.Get("X-Urmail-Internal-Secret")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &capturedReq)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(respBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	r := setupBridgeRouter(h)

	// 1. Domain-scope denial returns 403.
	reqDenied := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/blocked/rpc/items", nil)
	recDenied := httptest.NewRecorder()
	r.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for domain-denied plugin, got %d body=%s", recDenied.Code, recDenied.Body.String())
	}

	// 2. Disabled plugin returns 403.
	reqDisabled := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/disabled/rpc/items", nil)
	recDisabled := httptest.NewRecorder()
	r.ServeHTTP(recDisabled, reqDisabled)
	if recDisabled.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disabled plugin, got %d body=%s", recDisabled.Code, recDisabled.Body.String())
	}

	// 3. Allowed plugin forwards method, path, query, body, and injected headers.
	reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/plugins/notes-ext/rpc/v1/notes?tag=work", strings.NewReader(`{"title":"hi"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("X-Urmail-Mailbox-ID", "999") // must be overwritten
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", recOK.Code, recOK.Body.String())
	}
	if recOK.Header().Get("X-Request-Id") != "req-123" {
		t.Fatalf("expected allowlisted X-Request-Id header, got %q", recOK.Header().Get("X-Request-Id"))
	}
	if recOK.Header().Get("X-Plugin-Echo") != "" {
		t.Fatalf("expected X-Plugin-Echo header to be stripped, got %q", recOK.Header().Get("X-Plugin-Echo"))
	}
	if recOK.Header().Get("Set-Cookie") != "" {
		t.Fatalf("expected Set-Cookie header to be stripped, got %q", recOK.Header().Get("Set-Cookie"))
	}
	if recOK.Body.String() != `{"saved":true}` {
		t.Fatalf("unexpected body: %s", recOK.Body.String())
	}
	if capturedURL != "http://plugin-host.invalid/_internal/call/notes-ext" {
		t.Fatalf("unexpected target url: %q", capturedURL)
	}
	if capturedSecret != "bridge-secret-1" {
		t.Fatalf("expected X-Urmail-Internal-Secret, got %q", capturedSecret)
	}
	if capturedReq.Method != http.MethodPost || capturedReq.Path != "/v1/notes" || capturedReq.Query != "tag=work" {
		t.Fatalf("unexpected forwarded HTTPRequest: %+v", capturedReq)
	}
	if capturedReq.Headers["X-Urmail-Mailbox-ID"] != "42" ||
		capturedReq.Headers["X-Urmail-Tenant-ID"] != "1" ||
		capturedReq.Headers["X-Urmail-Domain"] != "example.com" ||
		capturedReq.Headers["X-Mailbox-ID"] != "42" ||
		capturedReq.Headers["X-Tenant-ID"] != "1" ||
		capturedReq.Headers["X-Mailbox-Email"] != "alice@example.com" ||
		capturedReq.Headers["X-Urmail-Mailbox-Address"] != "alice@example.com" {
		t.Fatalf("unexpected injected headers: %+v", capturedReq.Headers)
	}
}

func TestMailboxPluginBridgeCapabilityResolution(t *testing.T) {
	var calledPlugins []string
	resolver := &stubPluginResolver{
		mailboxDomainID: 10,
		mailboxDomain:   "example.com",
		plugins: map[string]plugin.PluginRecord{
			"ai-fallback": {ID: "ai-fallback", Enabled: true, Status: plugin.StatusRunning},
			"ai-primary":  {ID: "ai-primary", Enabled: true, Status: plugin.StatusRunning},
		},
		capabilities: map[string][]plugin.CapabilityProviderRecord{
			"ai.assistant@1": {
				{PluginID: "ai-fallback", Capability: "ai.assistant@1", IsDefault: false, Priority: 1, Enabled: true},
				{PluginID: "ai-primary", Capability: "ai.assistant@1", IsDefault: true, Priority: 5, Enabled: true},
			},
		},
	}

	respBytes, _ := json.Marshal(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`)),
	})

	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "sec",
		PluginResolver:    resolver,
		AccessStore:       newStubWorkspaceAccessStore(),
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calledPlugins = append(calledPlugins, r.URL.Path)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(respBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	r := setupBridgeRouter(h)

	// Default provider (ai-primary) selected.
	reqDefault := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/capabilities/ai.assistant@1/summarize", strings.NewReader(`{}`))
	recDefault := httptest.NewRecorder()
	r.ServeHTTP(recDefault, reqDefault)
	if recDefault.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", recDefault.Code, recDefault.Body.String())
	}

	// Explicit ?provider=ai-fallback selected.
	reqExplicit := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/capabilities/ai.assistant@1/summarize?provider=ai-fallback", strings.NewReader(`{}`))
	recExplicit := httptest.NewRecorder()
	r.ServeHTTP(recExplicit, reqExplicit)
	if recExplicit.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", recExplicit.Code, recExplicit.Body.String())
	}

	// Unknown capability returns 404 CAPABILITY_UNAVAILABLE.
	reqMissing := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/capabilities/unknown.cap@1/ping", nil)
	recMissing := httptest.NewRecorder()
	r.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound || !strings.Contains(recMissing.Body.String(), "CAPABILITY_UNAVAILABLE") {
		t.Fatalf("expected 404 CAPABILITY_UNAVAILABLE, got %d body=%s", recMissing.Code, recMissing.Body.String())
	}

	if len(calledPlugins) != 2 || calledPlugins[0] != "/_internal/call/ai-primary" || calledPlugins[1] != "/_internal/call/ai-fallback" {
		t.Fatalf("unexpected called plugins: %+v", calledPlugins)
	}
}

func TestHandleGenericPluginOAuthCallback(t *testing.T) {
	r := setupBridgeRouter(&MailboxPluginBridgeHandler{})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/oauth/plugin/ext-mail/callback?code=abc&state=xyz", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	parsed, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location %q: %v", loc, err)
	}
	if parsed.Path != "/workspace/apps/ext-mail" {
		t.Fatalf("expected /workspace/apps/ext-mail path, got %q", parsed.Path)
	}
	q := parsed.Query()
	if q.Get("plugin_oauth_id") != "ext-mail" || q.Get("code") != "abc" || q.Get("state") != "xyz" {
		t.Fatalf("unexpected redirect query: %+v", q)
	}

	// Invalid slug returns 400.
	reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/oauth/plugin/Bad_Slug!/callback", nil)
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid slug, got %d", recBad.Code)
	}
}

func TestMailboxPluginBridgeGovernanceEnforcement(t *testing.T) {
	respBytes, _ := json.Marshal(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`)),
	})

	resolver := &stubPluginResolver{
		plugins: map[string]plugin.PluginRecord{
			"ai-ext": {
				ID:             "ai-ext",
				Enabled:        true,
				Status:         plugin.StatusRunning,
				ApprovedScopes: []string{"mail:read"},
				Manifest: plugin.Manifest{
					Name:            "AI Assistant",
					DelegatedScopes: []string{"mail:read"},
					// The core hard-codes no plugin RPC names: pre-consent endpoints
					// are opted into through the manifest.
					UserSettingsSchema: json.RawMessage(`{"type":"object","x-status-endpoint":"/status","x-consent-bootstrap":[{"method":"GET","path":"/consent"},{"method":"GET","path":"/target"},{"method":"GET","path":"/models"},{"method":"POST","path":"/consent"}]}`),
				},
			},
			"hidden-ext": {
				ID:      "hidden-ext",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					Name: "Hidden Ext",
				},
			},
		},
		capabilities: map[string][]plugin.CapabilityProviderRecord{
			"ai.summarize": {
				{PluginID: "ai-ext", Capability: "ai.summarize", Enabled: true, IsDefault: true},
			},
		},
		mailboxDomainID: 10,
		mailboxDomain:   "example.com",
	}

	access := newStubWorkspaceAccessStore()
	access.policies["hidden-ext"] = plugin.VisibilityPolicy{
		PluginID:       "hidden-ext",
		VisibilityMode: plugin.VisibilityDomains,
		DomainIDs:      []int64{999},
	}

	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "bridge-secret-gov",
		PluginResolver:    resolver,
		AccessStore:       access,
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(respBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	r := setupBridgeRouter(h)

	// 1. Visibility policy denial -> 403 APP_DISABLED
	reqHidden := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/hidden-ext/rpc/items", nil)
	recHidden := httptest.NewRecorder()
	r.ServeHTTP(recHidden, reqHidden)
	if recHidden.Code != http.StatusForbidden || !strings.Contains(recHidden.Body.String(), "APP_DISABLED") {
		t.Fatalf("expected 403 APP_DISABLED, got %d body=%s", recHidden.Code, recHidden.Body.String())
	}

	// 2. Action endpoint without consent -> 403 PLUGIN_CONSENT_REQUIRED with structured metadata
	reqNoConsent := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/plugins/ai-ext/rpc/assist", strings.NewReader(`{}`))
	recNoConsent := httptest.NewRecorder()
	r.ServeHTTP(recNoConsent, reqNoConsent)
	if recNoConsent.Code != http.StatusForbidden || !strings.Contains(recNoConsent.Body.String(), "PLUGIN_CONSENT_REQUIRED") {
		t.Fatalf("expected 403 PLUGIN_CONSENT_REQUIRED, got %d body=%s", recNoConsent.Code, recNoConsent.Body.String())
	}
	if !strings.Contains(recNoConsent.Body.String(), `"plugin_id":"ai-ext"`) || !strings.Contains(recNoConsent.Body.String(), `"plugin_name":"AI Assistant"`) {
		t.Fatalf("expected structured consent metadata, got %s", recNoConsent.Body.String())
	}

	// 3. Capability RPC without consent -> 403 PLUGIN_CONSENT_REQUIRED
	reqCapNoConsent := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/capabilities/ai.summarize/run", strings.NewReader(`{}`))
	recCapNoConsent := httptest.NewRecorder()
	r.ServeHTTP(recCapNoConsent, reqCapNoConsent)
	if recCapNoConsent.Code != http.StatusForbidden || !strings.Contains(recCapNoConsent.Body.String(), "PLUGIN_CONSENT_REQUIRED") {
		t.Fatalf("expected 403 PLUGIN_CONSENT_REQUIRED on capability RPC, got %d body=%s", recCapNoConsent.Code, recCapNoConsent.Body.String())
	}

	// 4. Read-only bootstrap/consent endpoints are allowed before grant
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/mailbox/plugins/ai-ext/rpc/status"},
		{http.MethodGet, "/api/v1/mailbox/plugins/ai-ext/rpc/consent"},
		{http.MethodGet, "/api/v1/mailbox/plugins/ai-ext/rpc/target"},
		{http.MethodGet, "/api/v1/mailbox/plugins/ai-ext/rpc/models"},
		{http.MethodPost, "/api/v1/mailbox/plugins/ai-ext/rpc/consent"},
	} {
		reqBoot := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil)
		recBoot := httptest.NewRecorder()
		r.ServeHTTP(recBoot, reqBoot)
		if recBoot.Code != http.StatusOK {
			t.Fatalf("%s %s: expected 200 without grant, got %d body=%s", tc.method, tc.path, recBoot.Code, recBoot.Body.String())
		}
	}

	// 5. After grant -> action & capability RPC succeed
	if _, err := access.GrantScopes(context.Background(), 1, 42, "ai-ext", []string{"mail:read"}); err != nil {
		t.Fatalf("GrantScopes: %v", err)
	}
	reqGranted := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/capabilities/ai.summarize/run", strings.NewReader(`{}`))
	recGranted := httptest.NewRecorder()
	r.ServeHTTP(recGranted, reqGranted)
	if recGranted.Code != http.StatusOK {
		t.Fatalf("expected 200 after grant, got %d body=%s", recGranted.Code, recGranted.Body.String())
	}

	// 6. After revoke -> 403 PLUGIN_CONSENT_REVOKED (even on /status)
	if err := access.RevokeGrant(context.Background(), 1, 42, "ai-ext"); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	reqRevoked := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/ai-ext/rpc/status", nil)
	recRevoked := httptest.NewRecorder()
	r.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusForbidden || !strings.Contains(recRevoked.Body.String(), "PLUGIN_CONSENT_REVOKED") {
		t.Fatalf("expected 403 PLUGIN_CONSENT_REVOKED, got %d body=%s", recRevoked.Code, recRevoked.Body.String())
	}
}

func TestSanitizeBridgePluginResponseHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	ct := sanitizeBridgePluginResponseHeaders(map[string]string{
		"Content-Type":                "image/svg+xml",
		"Set-Cookie":                  "admin=1; Path=/",
		"Location":                    "https://evil.example/phish",
		"Access-Control-Allow-Origin": "*",
		"Cache-Control":               "private, max-age=60",
		"Content-Disposition":         "inline; filename=evil.svg",
	}, rec.Header().Set)

	if ct != "application/octet-stream" {
		t.Fatalf("expected coerced Content-Type=application/octet-stream, got %q", ct)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("expected Content-Disposition=attachment, got %q", got)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("Set-Cookie must not be forwarded, got %q", got)
	}
	if got := rec.Header().Get("Location"); got != "" {
		t.Fatalf("Location must not be forwarded, got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin must not be forwarded, got %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=60" {
		t.Fatalf("expected allowlisted Cache-Control, got %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("expected sandbox CSP, got %q", got)
	}
}
