package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubThemePluginStore struct {
	stubMailboxPluginDiscoveryStore
}

func TestPluginRuntimeBootstrap(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pStore := &stubThemePluginStore{
		stubMailboxPluginDiscoveryStore: stubMailboxPluginDiscoveryStore{
			stubPluginResolver: stubPluginResolver{
				domainAllowed: map[string]map[int64]bool{
					"ai-helper":  {10: true},
					"blocked-ai": {10: false},
				},
				capabilities: map[string][]plugin.CapabilityProviderRecord{
					"": {
						{PluginID: "ai-helper", Capability: "ai.assistant@1", IsDefault: true, Enabled: true},
						{PluginID: "blocked-ai", Capability: "mail.source@1", IsDefault: true, Enabled: true},
					},
				},
			},
			list: []plugin.PluginRecord{
				{
					ID:      "ai-helper",
					Version: "1.0.0",
					Enabled: true,
					Status:  plugin.StatusRunning,
					Manifest: plugin.Manifest{
						UISlots: []plugin.UISlotManifest{
							{ID: "ai-btn", Slot: "webmail.compose.toolbar@1", LabelKey: "plugin.ai.compose"},
							{ID: "admin-cfg", Slot: "console.plugin.settings@1", LabelKey: "plugin.ai.admin"},
						},
						HomeWidgets: []plugin.HomeWidgetManifest{
							{
								ID:           "ai-summary",
								TitleKey:     "plugin.ai.widget",
								Kind:         "rpc",
								RPCPath:      "/widget/summary",
								Size:         "2x1",
								ConfigSchema: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}}}`),
							},
							{
								ID:             "ai-opt-in",
								TitleKey:       "plugin.ai.optin",
								Kind:           "rpc",
								RPCPath:        "/widget/optin",
								DefaultEnabled: new(false),
							},
						},
						CommandActions: []plugin.CommandActionManifest{
							{ID: "ai-draft", LabelKey: "plugin.ai.draft", Action: "open_slot"},
						},
					},
				},
				{
					ID:      "blocked-ai",
					Version: "1.0.0",
					Enabled: true,
					Status:  plugin.StatusRunning,
					Manifest: plugin.Manifest{
						UISlots: []plugin.UISlotManifest{
							{ID: "blocked-btn", Slot: "webmail.sidebar.nav@1", LabelKey: "plugin.blocked"},
						},
					},
				},
				{
					ID:      "incompat-plugin",
					Version: "1.0.0",
					Enabled: false,
					Status:  plugin.StatusDisabledIncompatible,
					Manifest: plugin.Manifest{
						UISlots: []plugin.UISlotManifest{
							{ID: "incompat-btn", Slot: "webmail.message.toolbar@1", LabelKey: "plugin.incompat"},
						},
					},
				},
			},
		},
	}

	h := &PluginRuntimeBootstrapHandler{
		PluginStore:    pStore,
		DomainResolver: &stubThemeDomainResolver{mailboxDomainID: 10, mailboxDomain: "example.com"},
	}

	t.Run("requires mailbox session", func(t *testing.T) {
		r := gin.New()
		r.GET("/api/v1/mailbox/plugins/runtime", h.GetMailboxRuntime)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/runtime", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("returns domain-scoped ui_slots, home_widgets, command_actions, and capabilities", func(t *testing.T) {
		r := gin.New()
		r.GET("/api/v1/mailbox/plugins/runtime", func(c *gin.Context) {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "alice@example.com"})
			h.GetMailboxRuntime(c)
		})

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/runtime", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}

		var body struct {
			UISlots        []ThemeBootstrapUISlot       `json:"ui_slots"`
			HomeWidgets    []PluginRuntimeHomeWidget    `json:"home_widgets"`
			CommandActions []PluginRuntimeCommandAction `json:"command_actions"`
			Capabilities   map[string][]string          `json:"capabilities"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(body.UISlots) != 1 || body.UISlots[0].PluginID != "ai-helper" || body.UISlots[0].Slot != "webmail.compose.toolbar@1" {
			t.Fatalf("expected only allowed non-console ui_slot, got %+v", body.UISlots)
		}
		if len(body.HomeWidgets) != 2 || body.HomeWidgets[0].ID != "ai-summary" || !body.HomeWidgets[0].DefaultEnabled || body.HomeWidgets[0].RPCPath != "/widget/summary" {
			t.Fatalf("unexpected home_widgets: %+v", body.HomeWidgets)
		}
		if string(body.HomeWidgets[0].ConfigSchema) != `{"type":"object","properties":{"limit":{"type":"integer"}}}` {
			t.Fatalf("unexpected ConfigSchema on home widget 0: %s", body.HomeWidgets[0].ConfigSchema)
		}
		if body.HomeWidgets[1].ID != "ai-opt-in" || body.HomeWidgets[1].DefaultEnabled {
			t.Fatalf("expected DefaultEnabled=false on home widget 1, got %+v", body.HomeWidgets[1])
		}
		if len(body.CommandActions) != 1 || body.CommandActions[0].ID != "ai-draft" {
			t.Fatalf("unexpected command_actions: %+v", body.CommandActions)
		}
		if !slices.Equal(body.Capabilities["ai.assistant@1"], []string{"ai-helper"}) {
			t.Fatalf("expected ai.assistant@1 capability, got %+v", body.Capabilities)
		}
		if _, leaked := body.Capabilities["mail.source@1"]; leaked {
			t.Fatalf("domain-denied capability leaked: %+v", body.Capabilities)
		}
	})
}

func TestProxyPluginUI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var capturedURL string
	var capturedIfNoneMatch string

	pStore := &stubThemePluginStore{
		stubMailboxPluginDiscoveryStore: stubMailboxPluginDiscoveryStore{
			stubPluginResolver: stubPluginResolver{
				plugins: map[string]plugin.PluginRecord{
					"ui-demo":  {ID: "ui-demo", Enabled: true, Status: plugin.StatusRunning},
					"disabled": {ID: "disabled", Enabled: false, Status: plugin.StatusStopped},
					"incompat": {ID: "incompat", Enabled: true, Status: plugin.StatusDisabledIncompatible},
				},
			},
		},
	}

	upstreamCSP := "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'"
	h := &PluginRuntimeBootstrapHandler{
		PluginStore:       pStore,
		PluginHostBaseURL: "http://plugin-host.invalid",
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				capturedURL = r.URL.String()
				capturedIfNoneMatch = r.Header.Get("If-None-Match")
				hdr := make(http.Header)
				hdr.Set("Content-Security-Policy", upstreamCSP)
				hdr.Set("Cross-Origin-Resource-Policy", "same-origin")
				hdr.Set("X-Content-Type-Options", "nosniff")
				hdr.Set("Referrer-Policy", "no-referrer")
				contentType := "text/html; charset=utf-8"
				body := "<!doctype html><h1>Plugin UI</h1>"
				switch {
				case strings.HasSuffix(r.URL.Path, ".js"):
					contentType = "application/javascript; charset=utf-8"
					body = "console.log('plugin');"
				case strings.HasSuffix(r.URL.Path, ".css"):
					contentType = "text/css; charset=utf-8"
					body = "body { color: #111; }"
				}
				hdr.Set("Content-Type", contentType)
				hdr.Set("ETag", `"abc123"`)
				if capturedIfNoneMatch == `"cached-304"` {
					hdr.Del("Content-Type")
					return &http.Response{
						StatusCode: http.StatusNotModified,
						Header:     hdr,
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}),
		},
	}

	r := gin.New()
	r.GET("/_plugin-ui/:plugin_id", h.ProxyPluginUI)
	r.GET("/_plugin-ui/:plugin_id/*path", h.ProxyPluginUI)

	t.Run("proxies root and subpath with origin-scoped CSP and CORP per resource type", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://mail.example.test/_plugin-ui/ui-demo", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
		}
		if capturedURL != "http://plugin-host.invalid/_plugin-ui/ui-demo" {
			t.Fatalf("unexpected upstream url: %q", capturedURL)
		}
		wantCSP := "default-src 'none'; script-src https://mail.example.test/_plugin-ui/ui-demo/ https://mail.example.test/_plugin-sdk/ 'unsafe-inline'; style-src https://mail.example.test/_plugin-ui/ui-demo/ https://mail.example.test/_plugin-sdk/ 'unsafe-inline'; img-src https://mail.example.test/_plugin-ui/ui-demo/ data:; font-src https://mail.example.test/_plugin-ui/ui-demo/ data:; connect-src 'none'; frame-src 'self' about: data: blob:; child-src 'self' about: data: blob:; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"
		if got := w.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("CSP = %q, want %q", got, wantCSP)
		}
		if got := w.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
			t.Fatalf("CORP = %q, want same-origin", got)
		}
		if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := w.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
		}

		reqSub := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://mail.example.test/_plugin-ui/ui-demo/assets/panel.js?v=2", nil)
		reqSub.Header.Set("X-Forwarded-Proto", "https")
		reqSub.Header.Set("If-None-Match", `"abc123"`)
		wSub := httptest.NewRecorder()
		r.ServeHTTP(wSub, reqSub)
		if wSub.Code != http.StatusOK {
			t.Fatalf("expected 200 on subpath, got %d", wSub.Code)
		}
		if capturedURL != "http://plugin-host.invalid/_plugin-ui/ui-demo/assets/panel.js?v=2" {
			t.Fatalf("unexpected upstream subpath url: %q", capturedURL)
		}
		if capturedIfNoneMatch != `"abc123"` {
			t.Fatalf("expected If-None-Match forwarded, got %q", capturedIfNoneMatch)
		}
		if got := wSub.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("subpath JS CSP = %q, want %q", got, wantCSP)
		}
		if got := wSub.Header().Get("Cross-Origin-Resource-Policy"); got != "cross-origin" {
			t.Fatalf("subpath JS CORP = %q, want cross-origin", got)
		}

		reqCSS := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://mail.example.test/_plugin-ui/ui-demo/assets/panel.css", nil)
		reqCSS.Header.Set("X-Forwarded-Proto", "https")
		wCSS := httptest.NewRecorder()
		r.ServeHTTP(wCSS, reqCSS)
		if wCSS.Code != http.StatusOK {
			t.Fatalf("expected 200 on CSS subpath, got %d", wCSS.Code)
		}
		if got := wCSS.Header().Get("Cross-Origin-Resource-Policy"); got != "cross-origin" {
			t.Fatalf("subpath CSS CORP = %q, want cross-origin", got)
		}

		req304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://mail.example.test/_plugin-ui/ui-demo/assets/panel.js", nil)
		req304.Header.Set("X-Forwarded-Proto", "https")
		req304.Header.Set("If-None-Match", `"cached-304"`)
		w304 := httptest.NewRecorder()
		r.ServeHTTP(w304, req304)
		if w304.Code != http.StatusNotModified {
			t.Fatalf("expected 304 on cached JS subpath, got %d", w304.Code)
		}
		if got := w304.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("304 JS CSP = %q, want %q", got, wantCSP)
		}
		if got := w304.Header().Get("Cross-Origin-Resource-Policy"); got != "cross-origin" {
			t.Fatalf("304 JS CORP = %q, want cross-origin", got)
		}
	})

	t.Run("rejects disabled and disabled_incompatible plugins with 403", func(t *testing.T) {
		for _, id := range []string{"disabled", "incompat"} {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-ui/"+id+"/index.html", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for %s, got %d body=%s", id, w.Code, w.Body.String())
			}
		}
	})

	t.Run("returns 404 for unknown plugin and 400 for traversal", func(t *testing.T) {
		reqMissing := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-ui/nonexistent/index.html", nil)
		wMissing := httptest.NewRecorder()
		r.ServeHTTP(wMissing, reqMissing)
		if wMissing.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", wMissing.Code)
		}

		reqTrav := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-ui/ui-demo/%2e%2e/secret.txt", nil)
		wTrav := httptest.NewRecorder()
		r.ServeHTTP(wTrav, reqTrav)
		if wTrav.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on traversal, got %d", wTrav.Code)
		}
	})
}
