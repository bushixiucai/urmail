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

func TestGetMailboxBootstrap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	aStore := newMockAppearanceStore()
	dom10 := int64(10)
	_, _ = aStore.SaveAppearanceDraft(context.Background(), theme.ScopePlatform, nil, nil, &theme.SiteIdentity{
		SiteName:          "Platform Mail",
		PrimaryColorLight: "#1e40af",
	}, nil, nil, false)
	_, _ = aStore.SaveThemeOptionsDraft(context.Background(), theme.ScopePlatform, nil, theme.BuiltinDefaultID, theme.ThemeOptionsPayload{
		StyleVariation: "warm-paper",
		Radius:         "rounded",
	})
	_, _ = aStore.PublishAppearance(context.Background(), theme.ScopePlatform, nil, 0, 1)

	_, _ = aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, &theme.SiteIdentity{
		SiteName: "Acme Mail",
	}, nil, nil, false)
	_, _ = aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 0, 1)

	h := &ThemeBootstrapHandler{
		AppearanceStore: aStore,
		DomainResolver: &stubThemeDomainResolver{
			mailboxDomainID: dom10,
			mailboxDomain:   "acme.test",
		},
	}

	r := gin.New()
	r.GET("/api/v1/mailbox/theme/bootstrap", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 42,
			Address:   "alice@acme.test",
		})
		h.GetMailboxBootstrap(c)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET bootstrap = %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Theme                BootstrapThemePayload     `json:"theme"`
		Identity             theme.SiteIdentity        `json:"identity"`
		Options              theme.ThemeOptionsPayload `json:"options"`
		StyleVariations      []theme.StyleVariation    `json:"style_variations"`
		ActiveStyleVariation string                    `json:"active_style_variation"`
		SafeMode             bool                      `json:"safe_mode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if resp.Theme.ID != theme.BuiltinDefaultID || resp.Theme.Fallback || len(resp.Theme.Stylesheets) != 0 {
		t.Fatalf("unexpected theme payload: %+v", resp.Theme)
	}
	if resp.Identity.SiteName != "Acme Mail" || resp.Identity.PrimaryColorLight != "#1e40af" {
		t.Fatalf("expected merged platform+domain identity, got %+v", resp.Identity)
	}
	if resp.Options.Radius != "rounded" || resp.ActiveStyleVariation != "warm-paper" {
		t.Fatalf("unexpected options/variation: %+v / %q", resp.Options, resp.ActiveStyleVariation)
	}
	if len(resp.StyleVariations) == 0 {
		t.Fatal("expected built-in style variations")
	}

	// Fallback query returns fallback=true.
	reqFB := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap?fallback_theme=1", nil)
	wFB := httptest.NewRecorder()
	r.ServeHTTP(wFB, reqFB)
	if wFB.Code != http.StatusOK {
		t.Fatalf("GET fallback bootstrap = %d", wFB.Code)
	}
	if err := json.Unmarshal(wFB.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal fallback: %v", err)
	}
	if resp.Theme.ID != theme.BuiltinDefaultID || !resp.Theme.Fallback {
		t.Fatalf("expected fallback=true, got %+v", resp.Theme)
	}
}

func TestGetPublicLoginSkin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	aStore := newMockAppearanceStore()
	dom10 := int64(10)
	_, _ = aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, &theme.SiteIdentity{
		SiteName:          "Acme Login",
		PrimaryColorLight: "#2563eb",
	}, nil, nil, false)
	_, _ = aStore.SaveThemeOptionsDraft(context.Background(), theme.ScopeDomain, &dom10, theme.BuiltinDefaultID, theme.ThemeOptionsPayload{
		LoginTagline: &theme.LoginTagline{En: "Welcome to Acme"},
	})
	_, _ = aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 0, 1)

	h := &ThemeBootstrapHandler{
		AppearanceStore: aStore,
		DomainResolver: &stubThemeDomainResolver{
			hostDomains: map[string]int64{"acme.test": dom10},
		},
		BrandResolver: &stubThemeBrandResolver{
			brands: map[string]PublicBrand{
				"acme.test": {Slug: "acme", Name: "Acme Brand", MailHost: "mail.acme.test"},
			},
		},
	}

	r := gin.New()
	r.GET("/api/v1/themes/public/login-skin", h.GetPublicLoginSkin)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/themes/public/login-skin?domain=acme.test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET login-skin = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Domain       string              `json:"domain"`
		Skin         PublicLoginSkin     `json:"skin"`
		Brand        PublicBrand         `json:"brand"`
		Identity     theme.SiteIdentity  `json:"identity"`
		LoginTagline *theme.LoginTagline `json:"login_tagline"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal login-skin: %v", err)
	}
	if resp.Domain != "acme.test" || resp.Skin.ID != theme.BuiltinDefaultID || resp.Brand.Name != "Acme Brand" {
		t.Fatalf("unexpected login-skin response: %+v", resp)
	}
	if resp.Identity.SiteName != "Acme Login" || resp.LoginTagline == nil || resp.LoginTagline.En != "Welcome to Acme" {
		t.Fatalf("expected domain identity and login tagline, got identity=%+v tagline=%+v", resp.Identity, resp.LoginTagline)
	}
}
