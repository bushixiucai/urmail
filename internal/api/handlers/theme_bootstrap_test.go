package handlers

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubThemeMemStore struct {
	mu                sync.RWMutex
	themes            map[string]theme.ThemeRecord
	packages          map[string][]theme.ThemePackageRecord
	assignments       map[string]theme.ThemeAssignmentRecord
	trustedPublishers map[string]theme.TrustedPublisherRecord
	nextPkgID         int64
}

func newStubThemeMemStore() *stubThemeMemStore {
	return &stubThemeMemStore{
		themes:            make(map[string]theme.ThemeRecord),
		packages:          make(map[string][]theme.ThemePackageRecord),
		assignments:       make(map[string]theme.ThemeAssignmentRecord),
		trustedPublishers: make(map[string]theme.TrustedPublisherRecord),
		nextPkgID:         1,
	}
}

func (m *stubThemeMemStore) EnsureBuiltinTheme(_ context.Context, rec theme.ThemeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec.IsBuiltin = true
	rec.Status = theme.StatusRunning
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = now
	}
	rec.UpdatedAt = now
	m.themes[rec.ID] = rec
	return nil
}

func (m *stubThemeMemStore) SaveThemePackage(_ context.Context, pkg theme.ThemePackageRecord, checkedCoreVersion string) (theme.ThemePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if pkg.InstalledAt.IsZero() {
		pkg.InstalledAt = now
	}
	pkg.ID = m.nextPkgID
	m.nextPkgID++
	m.packages[pkg.ThemeID] = append([]theme.ThemePackageRecord{pkg}, m.packages[pkg.ThemeID]...)

	m.themes[pkg.ThemeID] = theme.ThemeRecord{
		ID:                 pkg.ThemeID,
		ThemeType:          pkg.Manifest.ThemeType,
		ActiveVersion:      pkg.Version,
		Publisher:          pkg.Publisher,
		Manifest:           pkg.Manifest,
		Status:             theme.StatusStopped,
		CheckedCoreVersion: checkedCoreVersion,
		InstalledAt:        now,
		UpdatedAt:          now,
	}
	return pkg, nil
}

func (m *stubThemeMemStore) GetThemePackage(_ context.Context, themeID, version string) (theme.ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == version {
			return pkg, nil
		}
	}
	return theme.ThemePackageRecord{}, theme.ErrPackageNotFound
}

func (m *stubThemeMemStore) ListThemePackages(_ context.Context, themeID string) ([]theme.ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.packages[themeID]), nil
}

func (m *stubThemeMemStore) GetTheme(_ context.Context, themeID string) (theme.ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *stubThemeMemStore) ListThemes(_ context.Context) ([]theme.ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]theme.ThemeRecord, 0, len(m.themes))
	for _, rec := range m.themes {
		out = append(out, rec)
	}
	return out, nil
}

func (m *stubThemeMemStore) DeleteTheme(_ context.Context, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if themeID == theme.BuiltinVellumID {
		return theme.ErrBuiltinThemeImmutable
	}
	if _, ok := m.themes[themeID]; !ok {
		return theme.ErrThemeNotFound
	}
	delete(m.themes, themeID)
	delete(m.packages, themeID)
	return nil
}

func (m *stubThemeMemStore) SetThemeCompatState(_ context.Context, themeID, status string, incompatibleReason *contracts.CompatibilityReport, checkedCoreVersion string, wasActiveBeforeIncompat bool) (theme.ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.Status = status
	rec.IncompatibleReason = incompatibleReason
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.WasActiveBeforeIncompat = wasActiveBeforeIncompat
	m.themes[themeID] = rec
	return rec, nil
}

func (m *stubThemeMemStore) SetThemeAutoUpdate(_ context.Context, themeID string, autoUpdate bool) (theme.ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.AutoUpdate = autoUpdate
	m.themes[themeID] = rec
	return rec, nil
}

func (m *stubThemeMemStore) AssignTheme(_ context.Context, scope string, domainID *int64, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := theme.ScopePlatform
	if scope == theme.ScopeDomain && domainID != nil {
		key = theme.ScopeDomain + ":" + string(rune('0'+*domainID))
		if *domainID >= 10 {
			key = theme.ScopeDomain + ":multi"
		}
	}
	if scope == theme.ScopeDomain && domainID != nil {
		key = "domain:" + jsonInt64(*domainID)
	}
	m.assignments[key] = theme.ThemeAssignmentRecord{Scope: scope, DomainID: domainID, ThemeID: themeID}
	if rec, ok := m.themes[themeID]; ok && rec.Status == theme.StatusStopped {
		rec.Status = theme.StatusRunning
		m.themes[themeID] = rec
	}
	return nil
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (m *stubThemeMemStore) GetThemeAssignment(_ context.Context, scope string, domainID *int64) (theme.ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := theme.ScopePlatform
	if scope == theme.ScopeDomain {
		if domainID == nil {
			return theme.ThemeAssignmentRecord{}, theme.ErrThemeNotFound
		}
		key = "domain:" + jsonInt64(*domainID)
	}
	rec, ok := m.assignments[key]
	if !ok {
		return theme.ThemeAssignmentRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *stubThemeMemStore) ListThemeAssignments(_ context.Context) ([]theme.ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]theme.ThemeAssignmentRecord, 0, len(m.assignments))
	for _, a := range m.assignments {
		out = append(out, a)
	}
	return out, nil
}

func (m *stubThemeMemStore) GetTrustedPublisher(_ context.Context, publisher string) (theme.TrustedPublisherRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.trustedPublishers[publisher]
	if !ok || rec.RevokedAt != nil {
		return theme.TrustedPublisherRecord{}, theme.ErrUntrustedPublisher
	}
	return rec, nil
}

type stubThemeDomainResolver struct {
	mailboxDomainID int64
	mailboxDomain   string
	hostDomains     map[string]int64
}

func (s *stubThemeDomainResolver) ResolveMailboxDomain(_ context.Context, _ int64, address string) (int64, string, error) {
	dom := s.mailboxDomain
	if dom == "" {
		dom = domainFromEmail(address)
	}
	return s.mailboxDomainID, dom, nil
}

func (s *stubThemeDomainResolver) ResolveDomainByHost(_ context.Context, hostOrDomain string) (int64, string, error) {
	host := normalizeThemeHost(hostOrDomain)
	if id, ok := s.hostDomains[host]; ok {
		return id, host, nil
	}
	return 0, host, nil
}

type stubThemeBrandResolver struct {
	brands map[string]PublicBrand
}

func (s *stubThemeBrandResolver) ResolvePublicBrand(_ context.Context, host string) (PublicBrand, error) {
	if b, ok := s.brands[host]; ok {
		return b, nil
	}
	if b, ok := s.brands["default"]; ok {
		return b, nil
	}
	return defaultPublicBrand("urMail", "mail.example.test"), nil
}

func buildTestSkinArchive(t *testing.T, id, publisher string, tokens map[string]string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	tokensRaw, err := json.Marshal(tokens)
	if err != nil {
		t.Fatalf("marshal tokens: %v", err)
	}
	manifest := theme.ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     theme.ThemeTypeSkin,
		ID:            id,
		Name:          id,
		Version:       "1.0.0",
		Publisher:     publisher,
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		CSPConnectSrc: []string{"https://fonts.example.test"},
	}
	raw, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		TokensJSON: tokensRaw,
		DistFiles: map[string][]byte{
			"theme.css": []byte(":root { --vellum-ground: #112233; }"),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return raw
}

func TestGetMailboxBootstrap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinVellum(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}

	oceanArchive := buildTestSkinArchive(t, "ocean-skin", "acme", map[string]string{
		"--vellum-ground": "#0b192c",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), oceanArchive, false); err != nil {
		t.Fatalf("InstallPackage ocean: %v", err)
	}

	sunsetArchive := buildTestSkinArchive(t, "sunset-skin", "acme", map[string]string{
		"--vellum-ground": "#3a1c1a",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), sunsetArchive, false); err != nil {
		t.Fatalf("InstallPackage sunset: %v", err)
	}

	incompatArchive := buildTestSkinArchive(t, "broken-skin", "acme", map[string]string{
		"--vellum-ground": "#000000",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), incompatArchive, false); err != nil {
		t.Fatalf("InstallPackage broken: %v", err)
	}
	if _, err := tStore.SetThemeCompatState(context.Background(), "broken-skin", theme.StatusDisabledIncompatible, nil, "1.0.0", false); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}

	dom10 := int64(10)
	if err := tSvc.AssignTheme(context.Background(), theme.ScopeDomain, &dom10, "ocean-skin"); err != nil {
		t.Fatalf("AssignTheme: %v", err)
	}

	h := &ThemeBootstrapHandler{
		Themes:         tSvc,
		ThemeStore:     tStore,
		DomainResolver: &stubThemeDomainResolver{mailboxDomainID: 10, mailboxDomain: "example.com"},
		SigningKey:     []byte("preview-test-key"),
	}

	t.Run("requires mailbox session", func(t *testing.T) {
		r := gin.New()
		r.GET("/api/v1/mailbox/theme/bootstrap", h.GetMailboxBootstrap)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	r := gin.New()
	r.GET("/api/v1/mailbox/theme/bootstrap", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "alice@example.com"})
		h.GetMailboxBootstrap(c)
	})

	t.Run("resolves pure domain theme without plugin fields and serves theme assets", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		var rawMap map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &rawMap); err != nil {
			t.Fatalf("unmarshal rawMap: %v", err)
		}
		for _, forbidden := range []string{"ui_slots", "home_widgets", "command_actions", "capabilities"} {
			if _, exists := rawMap[forbidden]; exists {
				t.Fatalf("pure theme bootstrap must not contain plugin field %q", forbidden)
			}
		}
		for _, required := range []string{"theme", "identity", "options", "layout", "login_skin", "user_choice", "preview"} {
			if _, exists := rawMap[required]; !exists {
				t.Fatalf("pure theme bootstrap missing field %q", required)
			}
		}

		var body struct {
			Theme BootstrapThemePayload `json:"theme"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Theme.ID != "ocean-skin" || body.Theme.Fallback {
			t.Fatalf("expected ocean-skin non-fallback, got %+v", body.Theme)
		}
		if !slices.Equal(body.Theme.Stylesheets, []string{"/api/v1/themes/ocean-skin/assets/theme.css"}) {
			t.Fatalf("unexpected stylesheets: %+v", body.Theme.Stylesheets)
		}
		var tokens theme.ThemeTokens
		if err := json.Unmarshal(body.Theme.Tokens, &tokens); err != nil || tokens.Light["--vellum-ground"] != "#0b192c" {
			t.Fatalf("unexpected theme tokens: %s", string(body.Theme.Tokens))
		}

		// Verify GET /api/v1/themes/:id/assets/*filepath serves theme.css with ETag & 304 support.
		assetRouter := gin.New()
		assetRouter.GET("/api/v1/themes/:id/assets/*filepath", h.GetThemeAsset)
		assetReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/ocean-skin/assets/theme.css", nil)
		assetRec := httptest.NewRecorder()
		assetRouter.ServeHTTP(assetRec, assetReq)
		if assetRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for theme.css, got %d body=%s", assetRec.Code, assetRec.Body.String())
		}
		if !strings.Contains(assetRec.Body.String(), "--vellum-ground") {
			t.Fatalf("unexpected theme.css body: %q", assetRec.Body.String())
		}
		etag := assetRec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("expected ETag header on theme asset")
		}
		req304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/ocean-skin/assets/theme.css", nil)
		req304.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		assetRouter.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("expected 304 on matching If-None-Match, got %d", rec304.Code)
		}

		reqTrav := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/ocean-skin/assets/%2e%2e/secret.txt", nil)
		recTrav := httptest.NewRecorder()
		assetRouter.ServeHTTP(recTrav, reqTrav)
		if recTrav.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on asset traversal, got %d", recTrav.Code)
		}
	})

	t.Run("fallback_theme=1 forces builtin-vellum", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap?fallback_theme=1", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		var body struct {
			Theme theme.ResolvedTheme `json:"theme"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Theme.ID != theme.BuiltinVellumID || !body.Theme.Fallback {
			t.Fatalf("expected builtin-vellum fallback=true, got %+v", body.Theme)
		}
	})

	t.Run("preview_theme resolves compatible theme and falls back for incompatible", func(t *testing.T) {
		signer := &ThemeServeHandler{SigningKey: h.SigningKey}
		sunsetCookie, _, err := signer.signPreviewCookie("sunset-skin", 42)
		if err != nil {
			t.Fatalf("signPreviewCookie: %v", err)
		}
		brokenCookie, _, err := signer.signPreviewCookie("broken-skin", 42)
		if err != nil {
			t.Fatalf("signPreviewCookie broken: %v", err)
		}

		// Unsigned / missing cookie must be ignored and fall back to domain theme.
		reqUnsigned := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap?preview_theme=sunset-skin", nil)
		recUnsigned := httptest.NewRecorder()
		r.ServeHTTP(recUnsigned, reqUnsigned)
		if recUnsigned.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recUnsigned.Code)
		}
		var unsignedBody struct {
			Theme theme.ResolvedTheme `json:"theme"`
		}
		if err := json.Unmarshal(recUnsigned.Body.Bytes(), &unsignedBody); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if unsignedBody.Theme.ID != "ocean-skin" {
			t.Fatalf("expected ocean-skin when preview cookie is missing, got %+v", unsignedBody.Theme)
		}

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap?preview_theme=sunset-skin", nil)
		req.AddCookie(&http.Cookie{Name: ThemePreviewCookieName, Value: sunsetCookie})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		var body struct {
			Theme theme.ResolvedTheme `json:"theme"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Theme.ID != "sunset-skin" || body.Theme.Fallback {
			t.Fatalf("expected sunset-skin preview, got %+v", body.Theme)
		}
		var tokens theme.ThemeTokens
		if err := json.Unmarshal(body.Theme.Tokens, &tokens); err != nil || tokens.Light["--vellum-ground"] != "#3a1c1a" {
			t.Fatalf("unexpected preview tokens: %s", string(body.Theme.Tokens))
		}

		// Incompatible preview theme falls back cleanly to builtin-vellum.
		reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap?preview_theme=broken-skin", nil)
		reqBad.AddCookie(&http.Cookie{Name: ThemePreviewCookieName, Value: brokenCookie})
		recBad := httptest.NewRecorder()
		r.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recBad.Code)
		}
		var badBody struct {
			Theme theme.ResolvedTheme `json:"theme"`
		}
		if err := json.Unmarshal(recBad.Body.Bytes(), &badBody); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if badBody.Theme.ID != theme.BuiltinVellumID || !badBody.Theme.Fallback {
			t.Fatalf("expected fallback to builtin-vellum, got %+v", badBody.Theme)
		}
	})
}

func TestGetPublicLoginSkin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinVellum(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}

	skinArchive := buildTestSkinArchive(t, "corp-skin", "acme", map[string]string{
		"--vellum-cta": "#0055aa",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), skinArchive, false); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	// Inject sensitive encrypted config on the stored theme to verify login-skin never exposes it.
	rec := tStore.themes["corp-skin"]
	rec.ConfigEncrypted = `{"secret_api_key":"top-secret"}`
	tStore.themes["corp-skin"] = rec

	dom20 := int64(20)
	if err := tSvc.AssignTheme(context.Background(), theme.ScopeDomain, &dom20, "corp-skin"); err != nil {
		t.Fatalf("AssignTheme: %v", err)
	}

	h := &ThemeBootstrapHandler{
		Themes:     tSvc,
		ThemeStore: tStore,
		DomainResolver: &stubThemeDomainResolver{
			hostDomains: map[string]int64{
				"corp.example.test": 20,
			},
		},
		BrandResolver: &stubThemeBrandResolver{
			brands: map[string]PublicBrand{
				"corp.example.test": {Slug: "corp", Name: "Corp Mail", Theme: map[string]string{"primary": "#0055aa"}},
			},
		},
	}

	r := gin.New()
	r.GET("/api/v1/themes/public/login-skin", h.GetPublicLoginSkin)

	t.Run("resolves from ?domain= and omits sensitive config", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/public/login-skin?domain=corp.example.test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "top-secret") || strings.Contains(w.Body.String(), "secret_api_key") {
			t.Fatalf("sensitive config leaked in public login-skin response: %s", w.Body.String())
		}
		var body struct {
			Domain string          `json:"domain"`
			Skin   PublicLoginSkin `json:"skin"`
			Brand  PublicBrand     `json:"brand"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Domain != "corp.example.test" || body.Skin.ID != "corp-skin" || body.Skin.Fallback {
			t.Fatalf("unexpected login skin response: %+v", body)
		}
		if body.Brand.Slug != "corp" || body.Brand.Name != "Corp Mail" {
			t.Fatalf("unexpected brand info: %+v", body.Brand)
		}
	})

	t.Run("resolves from Host header", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/public/login-skin", nil)
		req.Host = "corp.example.test:8443"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var body struct {
			Skin PublicLoginSkin `json:"skin"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Skin.ID != "corp-skin" {
			t.Fatalf("expected corp-skin from Host header, got %+v", body.Skin)
		}
	})

	t.Run("falls back cleanly to builtin-vellum when unmapped", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/public/login-skin?domain=unknown.example.test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var body struct {
			Skin PublicLoginSkin `json:"skin"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Skin.ID != theme.BuiltinVellumID || !body.Skin.Fallback {
			t.Fatalf("expected builtin-vellum fallback, got %+v", body.Skin)
		}
	})
}
