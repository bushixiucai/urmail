package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestThemeBootstrap_SafeModeFallsBackToDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	call := func(recovery bool, query string) (id string, fallback bool, sheets int, safe bool, cc string) {
		h := &ThemeBootstrapHandler{
			DomainResolver: &stubThemeDomainResolver{mailboxDomainID: 10, mailboxDomain: "example.com"},
			Recovery:       staticRecoveryProvider(recovery),
		}
		r := gin.New()
		r.GET("/b", func(c *gin.Context) {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "a@example.com"})
			h.GetMailboxBootstrap(c)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/b"+query, nil))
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

	if id, fb, sheets, safe, _ := call(false, ""); id != theme.BuiltinDefaultID || fb || sheets != 0 || safe {
		t.Fatalf("normal mode must deliver builtin-default without fallback, got id=%s fallback=%v sheets=%d safe=%v", id, fb, sheets, safe)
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
	h := &ThemeBootstrapHandler{
		DomainResolver: &stubThemeDomainResolver{hostDomains: map[string]int64{"example.com": 10}},
		BrandResolver:  &stubThemeBrandResolver{},
		Recovery:       staticRecoveryProvider(true),
	}
	r := gin.New()
	r.GET("/login-skin", h.GetPublicLoginSkin)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login-skin?domain=example.com", nil))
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
