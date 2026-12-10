package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func newSafeModeFixture(t *testing.T) (*theme.Service, *stubThemeMemStore) {
	t.Helper()
	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{Publisher: "acme", PublicKeyB64: pubB64}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinDefault(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinDefault: %v", err)
	}
	archive := buildTestSkinArchive(t, "ocean-skin", "acme", map[string]string{"--um-ground": "#0b192c"}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), archive, false); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	dom := int64(10)
	if err := tSvc.AssignTheme(context.Background(), theme.ScopeDomain, &dom, "ocean-skin"); err != nil {
		t.Fatalf("AssignTheme: %v", err)
	}
	return tSvc, tStore
}

func TestThemeBootstrap_SafeModeFallsBackToDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tSvc, tStore := newSafeModeFixture(t)

	call := func(recovery bool, query string) (id string, fallback bool, sheets int, safe bool, cc string) {
		h := &ThemeBootstrapHandler{
			Themes: tSvc, ThemeStore: tStore,
			DomainResolver: &stubThemeDomainResolver{mailboxDomainID: 10, mailboxDomain: "example.com"},
			SigningKey:     []byte("k"), Recovery: staticRecoveryProvider(recovery),
		}
		r := gin.New()
		r.GET("/b", func(c *gin.Context) {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "a@example.com"})
			h.GetMailboxBootstrap(c)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/b"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Theme    BootstrapThemePayload `json:"theme"`
			SafeMode bool                  `json:"safe_mode"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Theme.ID, body.Theme.Fallback, len(body.Theme.Stylesheets), body.SafeMode, w.Header().Get("Cache-Control")
	}

	if id, fb, sheets, safe, _ := call(false, ""); id != "ocean-skin" || fb || sheets == 0 || safe {
		t.Fatalf("normal mode must deliver the assigned theme, got id=%s fallback=%v sheets=%d safe=%v", id, fb, sheets, safe)
	}
	for name, args := range map[string]struct {
		recovery bool
		query    string
	}{"query": {false, "?safe_mode=1"}, "global recovery": {true, ""}} {
		id, fb, sheets, safe, cc := call(args.recovery, args.query)
		if id != theme.BuiltinDefaultID || !fb || sheets != 0 || !safe || cc != "no-store" {
			t.Fatalf("%s: want default/fallback/no sheets/safe/no-store, got id=%s fallback=%v sheets=%d safe=%v cc=%q", name, id, fb, sheets, safe, cc)
		}
	}
}

func TestThemeBootstrap_SafeModeLoginSkinUsesDefaultTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tSvc, tStore := newSafeModeFixture(t)
	h := &ThemeBootstrapHandler{
		Themes: tSvc, ThemeStore: tStore,
		DomainResolver: &stubThemeDomainResolver{hostDomains: map[string]int64{"example.com": 10}},
		BrandResolver:  &stubThemeBrandResolver{},
		Recovery:       staticRecoveryProvider(true),
	}
	r := gin.New()
	r.GET("/login-skin", h.GetPublicLoginSkin)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login-skin?domain=example.com", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var body struct {
		Skin     PublicLoginSkin `json:"skin"`
		SafeMode bool            `json:"safe_mode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Skin.ID != theme.BuiltinDefaultID || !body.Skin.Fallback || !body.SafeMode {
		t.Fatalf("recovery login skin must be the default fallback, got %+v safe=%v", body.Skin, body.SafeMode)
	}
}

func TestThemeBootstrap_AssetBlockedForRecoveryAndCorruptThemes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tSvc, tStore := newSafeModeFixture(t)
	get := func(h *ThemeBootstrapHandler) *httptest.ResponseRecorder {
		r := gin.New()
		r.GET("/api/v1/themes/:id/assets/*filepath", h.GetThemeAsset)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/themes/ocean-skin/assets/dist/theme.css", nil))
		return w
	}
	h := &ThemeBootstrapHandler{Themes: tSvc, ThemeStore: tStore, Recovery: staticRecoveryProvider(false)}
	if w := get(h); w.Code != http.StatusOK {
		t.Fatalf("baseline asset must be served, got %d", w.Code)
	}

	h.Recovery = staticRecoveryProvider(true)
	if w := get(h); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("recovery must block theme assets with no-store, got %d %q", w.Code, w.Header().Get("Cache-Control"))
	}

	h.Recovery = staticRecoveryProvider(false)
	if _, err := tStore.SetThemeCompatState(context.Background(), "ocean-skin", theme.StatusDisabledCorrupt, nil, "1.0.0", false); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}
	if w := get(h); w.Code != http.StatusNotFound {
		t.Fatalf("corrupt theme assets must not be served, got %d", w.Code)
	}
}

func TestResolveThemeOptions_PluginFilterOutputRevalidated(t *testing.T) {
	bad := func(_ context.Context, _ theme.ThemeOptionsPayload, _ int64, _ string) (theme.ThemeOptionsPayload, error) {
		return theme.ThemeOptionsPayload{Radius: "javascript:alert(1)"}, nil
	}
	got := resolveThemeOptionsWithPluginFilter(context.Background(), nil, 0, "x", theme.ThemeOptionsPayload{}, bad)
	if got.Radius == "javascript:alert(1)" {
		t.Fatalf("invalid plugin filter output must be discarded, got radius %q", got.Radius)
	}

	good := func(_ context.Context, _ theme.ThemeOptionsPayload, _ int64, _ string) (theme.ThemeOptionsPayload, error) {
		return theme.ThemeOptionsPayload{Radius: "rounded"}, nil
	}
	got = resolveThemeOptionsWithPluginFilter(context.Background(), nil, 0, "x", theme.ThemeOptionsPayload{}, good)
	if got.Radius != "rounded" {
		t.Fatalf("valid plugin filter output must still apply, got %q", got.Radius)
	}
}

func TestMailboxBootstrap_LegacyVellumAliasIsNotRewritten(t *testing.T) {
	got := normalizeThemeIDList([]string{" builtin-default ", "ocean-skin"})
	if len(got) != 2 || got[0] != theme.BuiltinDefaultID || got[1] != "ocean-skin" {
		t.Fatalf("ids must only be trimmed, got %v", got)
	}
	if got := normalizeThemeIDList([]string{"builtin-vellum"}); len(got) != 1 || got[0] != "builtin-vellum" {
		t.Fatalf("the retired alias must be passed through untouched (stored rows were migrated), got %v", got)
	}
}
