package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubMailboxPluginDiscoveryStore struct {
	stubPluginResolver
	list []plugin.PluginRecord
}

func (s *stubMailboxPluginDiscoveryStore) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	return s.list, nil
}

func TestMailboxPluginsListActiveRequiresSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &MailboxPluginsHandler{}
	r.GET("/plugins", h.ListActive)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/plugins", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without mailbox session, got %d", rec.Code)
	}
}

func TestMailboxPluginsListActiveNilPoolReturnsEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &MailboxPluginsHandler{}
	r.GET("/plugins", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 7})
		h.ListActive(c)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/plugins", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Plugins      []ActiveMailboxPlugin `json:"plugins"`
		Capabilities map[string][]string   `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Plugins) != 0 {
		t.Fatalf("expected empty plugins slice, got %+v", body.Plugins)
	}
	if len(body.Capabilities) != 0 {
		t.Fatalf("expected empty capabilities map, got %+v", body.Capabilities)
	}
}

func TestMailboxPluginsListActiveFiltersByDomainScopeAndReturnsCapabilities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &stubMailboxPluginDiscoveryStore{
		stubPluginResolver: stubPluginResolver{
			mailboxDomainID: 10,
			mailboxDomain:   "example.com",
			domainAllowed: map[string]map[int64]bool{
				"ai-helper":     {10: true},
				"ext-connector": {10: false},
				"notes-ext":     {10: true},
			},
			capabilities: map[string][]plugin.CapabilityProviderRecord{
				"": {
					{PluginID: "ai-helper", Capability: "ai.assistant@1", IsDefault: true, Priority: 1, Enabled: true},
					{PluginID: "ext-connector", Capability: "mail.source@1", IsDefault: true, Priority: 1, Enabled: true},
				},
			},
		},
		list: []plugin.PluginRecord{
			{
				ID:      "ai-helper",
				Version: "1.2.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					Provides: []string{"ai.assistant@1"},
					UISlots: []plugin.UISlotManifest{
						{Slot: "compose_toolbar", LabelKey: "ai.compose", IframeURL: "/ui/compose"},
					},
				},
			},
			{
				ID:      "ext-connector",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					Provides: []string{"mail.source@1"},
				},
			},
			{
				ID:      "disabled-ext",
				Version: "0.9.0",
				Enabled: false,
				Status:  plugin.StatusStopped,
				Manifest: plugin.Manifest{
					Provides: []string{"ai.assistant@1"},
				},
			},
			{
				ID:      "notes-ext",
				Version: "2.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
			},
		},
	}

	r := gin.New()
	h := &MailboxPluginsHandler{PluginStore: store}
	r.GET("/plugins", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 42,
			Address:   "alice@example.com",
		})
		h.ListActive(c)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/plugins", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var body struct {
		Plugins      []ActiveMailboxPlugin `json:"plugins"`
		Capabilities map[string][]string   `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Plugins) != 2 {
		t.Fatalf("expected 2 allowed active plugins, got %+v", body.Plugins)
	}
	if body.Plugins[0].ID != "ai-helper" || body.Plugins[0].Version != "1.2.0" {
		t.Fatalf("unexpected first plugin: %+v", body.Plugins[0])
	}
	if !slices.Equal(body.Plugins[0].Provides, []string{"ai.assistant@1"}) {
		t.Fatalf("unexpected provides: %+v", body.Plugins[0].Provides)
	}
	if len(body.Plugins[0].UISlots) == 0 || string(body.Plugins[0].UISlots) == "[]" {
		t.Fatalf("expected non-empty ui_slots, got %s", string(body.Plugins[0].UISlots))
	}
	if body.Plugins[1].ID != "notes-ext" || len(body.Plugins[1].Provides) != 0 || string(body.Plugins[1].UISlots) != "[]" {
		t.Fatalf("unexpected second plugin: %+v (ui_slots=%s)", body.Plugins[1], string(body.Plugins[1].UISlots))
	}
	if !slices.Equal(body.Capabilities["ai.assistant@1"], []string{"ai-helper"}) {
		t.Fatalf("expected ai.assistant@1 capability -> [ai-helper], got %+v", body.Capabilities)
	}
	if _, leaked := body.Capabilities["mail.source@1"]; leaked {
		t.Fatalf("domain-denied plugin leaked into capabilities: %+v", body.Capabilities)
	}
}
