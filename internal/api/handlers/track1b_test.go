package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubComposeHookInvoker struct {
	resp  plugingo.HookPipelineResponse
	err   error
	calls []plugingo.HookRequest
}

func (s *stubComposeHookInvoker) InvokeHook(_ context.Context, _ string, req plugingo.HookRequest) (plugingo.HookPipelineResponse, error) {
	s.calls = append(s.calls, req)
	return s.resp, s.err
}

func TestComposeBeforeSendHook(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects with 400 COMPOSE_HOOK_REJECTED and reason", func(t *testing.T) {
		invoker := &stubComposeHookInvoker{
			resp: plugingo.HookPipelineResponse{
				Action: "reject",
				Reason: "DLP policy blocked external recipient",
			},
		}
		h := &MailboxNativeHandler{HookInvoker: invoker}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)

		out := webmail.Outgoing{
			From:    "alice@example.com",
			To:      []string{"bob@external.test"},
			Subject: "Confidential",
			Text:    "secret payload",
		}
		ok := h.evaluateComposeBeforeSend(c, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}, &out)
		if ok {
			t.Fatalf("expected evaluateComposeBeforeSend to abort send")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "COMPOSE_HOOK_REJECTED") || !strings.Contains(rec.Body.String(), "DLP policy blocked external recipient") {
			t.Fatalf("unexpected error body: %s", rec.Body.String())
		}
		if len(invoker.calls) != 1 || invoker.calls[0].Stage != "mail.compose.before_send@1" {
			t.Fatalf("unexpected hook calls: %+v", invoker.calls)
		}
	})

	t.Run("defer also aborts with 400 COMPOSE_HOOK_REJECTED", func(t *testing.T) {
		invoker := &stubComposeHookInvoker{
			resp: plugingo.HookPipelineResponse{Action: "defer", Reason: "pending review"},
		}
		h := &MailboxNativeHandler{HookInvoker: invoker}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)

		out := webmail.Outgoing{From: "alice@example.com", To: []string{"bob@example.com"}, Subject: "Hi"}
		if h.evaluateComposeBeforeSend(c, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}, &out) {
			t.Fatalf("expected defer to abort send")
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "COMPOSE_HOOK_REJECTED") {
			t.Fatalf("expected 400 COMPOSE_HOOK_REJECTED, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("applies add_headers and set_headers cleanly and skips protected headers", func(t *testing.T) {
		invoker := &stubComposeHookInvoker{
			resp: plugingo.HookPipelineResponse{
				Action:     "allow",
				AddHeaders: [][2]string{{"X-Plugin-Tag", "signed"}, {"From", "spoof@evil.test"}},
				SetHeaders: [][2]string{{"X-Plugin-Tag", "verified"}, {"X-DLP-Scan", "clean"}},
			},
		}
		h := &MailboxNativeHandler{HookInvoker: invoker}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)

		out := webmail.Outgoing{From: "alice@example.com", To: []string{"bob@example.com"}, Subject: "Hello", Text: "Body"}
		if !h.evaluateComposeBeforeSend(c, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}, &out) {
			t.Fatalf("expected allow to proceed")
		}
		mime := webmail.BuildMIME(out.From, out)
		if !strings.Contains(mime, "X-Plugin-Tag: verified\r\n") {
			t.Fatalf("expected X-Plugin-Tag: verified in MIME, got:\n%s", mime)
		}
		if !strings.Contains(mime, "X-DLP-Scan: clean\r\n") {
			t.Fatalf("expected X-DLP-Scan: clean in MIME, got:\n%s", mime)
		}
		if strings.Contains(mime, "spoof@evil.test") {
			t.Fatalf("protected From header should not be overridden:\n%s", mime)
		}
	})

	t.Run("fails open on transport error", func(t *testing.T) {
		invoker := NewHTTPPluginHookInvoker("http://plugin-host.invalid", "sec")
		invoker.(*HTTPPluginHookInvoker).HTTPClient = &http.Client{
			Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			}),
		}
		h := &MailboxNativeHandler{HookInvoker: invoker}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)

		out := webmail.Outgoing{From: "alice@example.com", To: []string{"bob@example.com"}, Subject: "Hello"}
		if !h.evaluateComposeBeforeSend(c, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}, &out) {
			t.Fatalf("expected fail-open on transport error")
		}
	})
}

type recordedOutboxEvent struct {
	TenantID  int64
	EventType string
	Payload   map[string]any
}

type stubWorkspaceEventPublisher struct {
	mu     sync.Mutex
	events []recordedOutboxEvent
	err    error
}

func (s *stubWorkspaceEventPublisher) PublishEvent(_ context.Context, tenantID int64, eventType string, payload map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, recordedOutboxEvent{
		TenantID:  tenantID,
		EventType: eventType,
		Payload:   payload,
	})
	return s.err
}

func TestWorkspaceOutboxEventsBestEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st := newStubWorkspaceStore()
	pub := &stubWorkspaceEventPublisher{err: errors.New("outbox temporarily unavailable")}
	h := &WorkspaceAppsHandler{
		AppAccess:      stubBuiltinAccess(true),
		Service:        workspace.NewService(st),
		EventPublisher: pub,
	}

	r := gin.New()
	auth := r.Group("/api/v1/mailbox", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"})
		c.Next()
	})
	h.RegisterMailboxRoutes(auth)

	// 1. task.created.v1
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/workspace/tasks", strings.NewReader(`{"title":"Ship Track 1B"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateTask expected 201 even when outbox fails, got %d body=%s", rec.Code, rec.Body.String())
	}
	var createdTask struct {
		Task workspace.Task `json:"task"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createdTask)

	// 2. task.completed.v1
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/tasks/%d", createdTask.Task.ID), strings.NewReader(`{"status":"done"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateTask expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. note.updated.v1
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/workspace/note-spaces", strings.NewReader(`{"name":"Team Notes"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateNoteSpace expected 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	var spaceResp struct {
		Space workspace.NoteSpace `json:"space"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &spaceResp)

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/workspace/notes", jsonReader(map[string]any{"space_id": spaceResp.Space.ID, "title": "Spec", "content_md": "v1"})))
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateNote expected 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	var noteResp struct {
		Note workspace.Note `json:"note"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &noteResp)

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("/api/v1/mailbox/workspace/notes/%d", noteResp.Note.ID), strings.NewReader(`{"title":"Spec v2"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateNote expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	if len(pub.events) != 3 {
		t.Fatalf("expected 3 outbox events, got %d: %+v", len(pub.events), pub.events)
	}
	if pub.events[0].EventType != "task.created.v1" || pub.events[1].EventType != "task.completed.v1" || pub.events[2].EventType != "note.updated.v1" {
		t.Fatalf("unexpected outbox event types: %+v", pub.events)
	}
}

func jsonReader(v any) *bytes.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func TestPluginSDKUIBaseCSS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/_plugin-sdk/ui-base.css", GetPluginSDKUIBaseCSS)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-sdk/ui-base.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if corp := rec.Header().Get("Cross-Origin-Resource-Policy"); corp != "cross-origin" {
		t.Fatalf("unexpected CORP: %q", corp)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	body := rec.Body.String()
	for _, token := range []string{"--um-primary", "--um-radius", ".primary", ".secondary", ".danger", ".card", ".badge", ".tabs", ".alert", "table"} {
		if !strings.Contains(body, token) {
			t.Fatalf("expected CSS to contain %q", token)
		}
	}
}

type stubPluginPkgReader struct {
	rec plugin.PluginRecord
	pkg plugin.PackageRecord
}

func (s *stubPluginPkgReader) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	if pluginID != s.rec.ID {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return s.rec, nil
}

func (s *stubPluginPkgReader) GetPackage(_ context.Context, pluginID, version string) (plugin.PackageRecord, error) {
	if pluginID != s.rec.ID || version != s.rec.Version {
		return plugin.PackageRecord{}, plugin.ErrPluginNotFound
	}
	return s.pkg, nil
}

func TestGetPluginI18n(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, privKey, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	archiveBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: []byte(`{"schema_version":4,"compatibility":{"core_sdk":"^2.0.0"},"id":"demo-ui","name":"Demo UI","version":"1.0.0","publisher":"urmail-official","config_schema":{"type":"object","properties":{}}}`),
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		I18nFiles: map[string][]byte{
			"en.json":    []byte(`{"title":"Demo"}`),
			"zh-CN.json": []byte(`{"title":"演示"}`),
		},
	}, privKey)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}

	h := &MailboxPluginsHandler{
		PackageReader: &stubPluginPkgReader{
			rec: plugin.PluginRecord{ID: "demo-ui", Version: "1.0.0", Enabled: true},
			pkg: plugin.PackageRecord{PluginID: "demo-ui", Version: "1.0.0", PackageBytes: archiveBytes},
		},
	}

	r := gin.New()
	r.GET("/api/v1/console/plugins/:plugin_id/i18n/:locale", h.GetPluginI18n)

	// Exact locale match
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/console/plugins/demo-ui/i18n/zh-CN", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"title":"演示"}` {
		t.Fatalf("expected zh-CN catalog, got %d %s", rec.Code, rec.Body.String())
	}

	// Fallback to en.json
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/console/plugins/demo-ui/i18n/ja", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"title":"Demo"}` || rec.Header().Get("X-Urmail-I18n-Fallback") != "en" {
		t.Fatalf("expected en fallback, got %d %s fallback=%q", rec.Code, rec.Body.String(), rec.Header().Get("X-Urmail-I18n-Fallback"))
	}
}

func TestMailboxAppearancePrefsWorkspaceShellFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingsStore := newStubMailboxSelfSettingsStore()
	h := &MailboxAppearancePrefsHandler{
		SettingsStore: settingsStore,
		CoreVersion:   "1.0.0",
	}

	r := gin.New()
	auth := r.Group("/api/v1/mailbox", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"})
		c.Next()
	})
	auth.GET("/preferences/appearance", h.Get)
	auth.PUT("/preferences/appearance", h.Put)
	auth.PATCH("/preferences/appearance", h.Patch)

	// PUT initial prefs with sidebar_mode, pinned_apps, home_widgets
	putBody := `{
		"theme_mode": "dark",
		"sidebar_mode": "rail",
		"pinned_apps": ["mail", "calendar", "mail", "tasks"],
		"home_widgets": [{"id":"unread-mail","enabled":true,"order":1},{"id":"upcoming-events","enabled":false,"order":2}]
	}`
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(putBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// PATCH only sidebar_mode -> preserves theme_mode, pinned_apps, home_widgets
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"sidebar_mode":"expanded"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// GET and verify
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/preferences/appearance", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d", rec.Code)
	}
	var got struct {
		Preferences MailboxAppearancePrefs `json:"preferences"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	if got.Preferences.ThemeMode != "dark" || got.Preferences.SidebarMode != "expanded" {
		t.Fatalf("unexpected prefs: %+v", got.Preferences)
	}
	if len(got.Preferences.PinnedApps) != 3 || got.Preferences.PinnedApps[0] != "mail" || got.Preferences.PinnedApps[2] != "tasks" {
		t.Fatalf("unexpected pinned_apps: %+v", got.Preferences.PinnedApps)
	}
	if len(got.Preferences.HomeWidgets) != 2 || got.Preferences.HomeWidgets[0].ID != "unread-mail" {
		t.Fatalf("unexpected home_widgets: %+v", got.Preferences.HomeWidgets)
	}

	// Reject invalid sidebar_mode
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"sidebar_mode":"floating"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid sidebar_mode, got %d", rec.Code)
	}

	// Reject duplicate home_widgets id
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"home_widgets":[{"id":"a","enabled":true,"order":1},{"id":"a","enabled":false,"order":2}]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate widget id, got %d", rec.Code)
	}
}
