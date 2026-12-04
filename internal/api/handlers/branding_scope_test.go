package handlers

// brand174-503 regression: the PG public-brand branch must bind the platform
// isolation scope before invoking the scoped querier. method_scopes.json
// registers PublicBrandByHost / PublicBrandBySlug / PlatformPublicThemeSettings
// as platform-scoped, and no tenant middleware runs on the public /branding
// route, so the draft's unbound request context failed isolation with
// ErrPlatformScopeRequired and surfaced as 503 DB_ERROR on every request
// (QA brand174qa-run2: real api.New + httptest loopback + exclusive PG,
// GET /api/v1/branding = 503, go test exit 1). The fixture below replays the
// exact CheckMethod calls the generated ScopedQuerier performs, so an unbound
// context fails here exactly as it failed the real route — without needing a
// database. Contract assertions stay intact: valid config 200/no-store/public
// fields, unknown host per contract, real DB faults still fail closed.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
)

// scopeAssertFixture replays the ScopedQuerier scope enforcement for the
// three public-brand reads and simulates seeded rows / real DB faults.
type scopeAssertFixture struct {
	BrandingStore
	failWith error // non-nil: simulate a real database fault (not ErrNoRows)
}

func assertPlatformScope(ctx context.Context, _ string) error {
	sc, ok := isolation.ScopeFromContext(ctx)
	if !ok || sc.Scope != isolation.ScopePlatform {
		return isolation.ErrPlatformScopeRequired
	}
	return nil
}

func (s scopeAssertFixture) PublicBrandByHost(ctx context.Context, host string) (store.PublicBrandByHostRow, error) {
	if err := assertPlatformScope(ctx, "PublicBrandByHost"); err != nil {
		return store.PublicBrandByHostRow{}, err
	}
	if s.failWith != nil {
		return store.PublicBrandByHostRow{}, s.failWith
	}
	if host == "branded.example" {
		return store.PublicBrandByHostRow{Slug: "hosted", Name: "Hosted Brand", Theme: []byte(`{"primary":"#123456"}`)}, nil
	}
	return store.PublicBrandByHostRow{}, pgx.ErrNoRows
}

func (s scopeAssertFixture) PublicBrandBySlug(ctx context.Context, slug string) (store.PublicBrandBySlugRow, error) {
	if err := assertPlatformScope(ctx, "PublicBrandBySlug"); err != nil {
		return store.PublicBrandBySlugRow{}, err
	}
	if s.failWith != nil {
		return store.PublicBrandBySlugRow{}, s.failWith
	}
	return store.PublicBrandBySlugRow{}, pgx.ErrNoRows
}

func (s scopeAssertFixture) PlatformPublicThemeSettings(ctx context.Context, brandID int64) ([]store.PlatformPublicThemeSettingsRow, error) {
	if err := assertPlatformScope(ctx, "PlatformPublicThemeSettings"); err != nil {
		return nil, err
	}
	if s.failWith != nil {
		return nil, s.failWith
	}
	return []store.PlatformPublicThemeSettingsRow{}, nil
}

func TestBrandingPublicRouteBindsPlatformScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/branding", NewBrandingHandler(scopeAssertFixture{}).Public)

	// valid configured host: 200 + real row + no-store + public projection,
	// with all three platform-scoped reads passing isolation enforcement.
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/branding", nil)
	req.Host = "branded.example"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("configured host = %d %s（scope 未绑定时此处为 503 DB_ERROR，即 QA run2 复现）", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if !strings.Contains(w.Body.String(), `"slug":"hosted"`) || !strings.Contains(w.Body.String(), `"name":"Hosted Brand"`) || !strings.Contains(w.Body.String(), `"source":"host"`) {
		t.Fatalf("configured host body = %s", w.Body.String())
	}

	// unknown host: contract fallback (hardcoded default, zero configured leak).
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/branding", nil)
	req.Host = "unknown.example"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"urMail"`) || strings.Contains(w.Body.String(), "Hosted Brand") {
		t.Fatalf("unknown host = %d %s", w.Code, w.Body.String())
	}
}

func TestBrandingPublicRouteRealDBFaultStillFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dbFault := errors.New("simulated connection refused (not ErrNoRows)")
	r := gin.New()
	r.GET("/branding", NewBrandingHandler(scopeAssertFixture{failWith: dbFault}).Public)
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/branding", nil)
	req.Host = "branded.example"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "DB_ERROR") {
		t.Fatalf("real DB fault = %d %s, want 503 DB_ERROR (fail-closed)", w.Code, w.Body.String())
	}
}
