package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/db"
)

func TestWorkloadPoolDefaults(t *testing.T) {
	app, platform := &db.Pool{}, &db.Pool{}
	marketingApp, marketingPlatform := &db.Pool{}, &db.Pool{}
	legacy := workloadPoolDefaults(Options{AppPool: app, PlatformPool: platform})
	if legacy.MarketingAppPool != app || legacy.MarketingPlatformPool != platform {
		t.Fatal("legacy callers must inherit their existing pools")
	}
	explicit := workloadPoolDefaults(Options{AppPool: app, PlatformPool: platform, MarketingAppPool: marketingApp, MarketingPlatformPool: marketingPlatform})
	if explicit.MarketingAppPool != marketingApp || explicit.MarketingPlatformPool != marketingPlatform {
		t.Fatal("explicit isolated pools must never be replaced")
	}
	if explicit.AppPool != app || explicit.PlatformPool != platform {
		t.Fatal("core pools changed")
	}
	empty := workloadPoolDefaults(Options{})
	if empty.MarketingAppPool != nil || empty.MarketingPlatformPool != nil {
		t.Fatal("nil options must remain usable")
	}
}

// These requests exercise the real route registrations and authentication gates.
// They do not claim database saturation, RLS, or network-probe acceptance.
func TestWorkloadAndProbeRoutesRemainAuthenticated(t *testing.T) {
	engine := New(Options{Logger: zap.NewNop()})
	routes := []struct{ method, path string }{
		{"POST", "/api/v1/domains/1/verify"},
		{"GET", "/api/v1/marketing/channels"},
		{"POST", "/api/v1/marketing/templates"},
		{"GET", "/api/v1/marketing/campaigns/1/preview"},
		{"GET", "/api/v1/marketing/campaigns/1/report"},
		{"POST", "/api/v1/marketing/suppressions"},
		{"GET", "/api/v1/mailbox/plugins"},
		{"POST", "/api/v1/mailbox/capabilities/ai.assistant@1/v1/mailbox/assist"},
		{"GET", "/api/v1/mailbox/folders"},
	}
	for _, route := range routes {
		t.Run(route.method+route.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), route.method, route.path, nil))
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d; want authenticated route (401); body=%s", response.Code, response.Body.String())
			}
		})
	}
}
