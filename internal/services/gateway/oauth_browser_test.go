package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

func newOAuthBrowserTestRouter(h *OAuthBrowserHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/oauth/authorize", h.HandleAuthorize)
	r.GET("/.well-known/oauth-authorization-server", h.HandleAuthorizationServerMetadata)
	r.GET("/.well-known/oauth-protected-resource", h.HandleProtectedResourceMetadata)
	r.POST("/api/open/v1/oauth/device/code", h.HandleDeviceCode)
	r.POST("/api/open/v1/oauth/device/approve", h.HandleDeviceApprove)
	return r
}

func TestOAuthBrowserAuthorizeRedirects(t *testing.T) {
	h := NewOAuthBrowserHandler(OAuthBrowserOptions{Issuer: "https://mail.example.com"})
	r := newOAuthBrowserTestRouter(h)

	// Default -> /console/oauth/authorize
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/oauth/authorize?response_type=code&client_id=cli-1&redirect_uri=https://app.example.com/cb&state=xyz&code_challenge=abc&code_challenge_method=S256", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/console/oauth/authorize?") {
		t.Fatalf("Location = %q, want prefix /console/oauth/authorize?", loc)
	}

	// Mailbox cookie -> /webmail/oauth/authorize
	reqMail := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://mail.example.com/oauth/authorize?response_type=code&client_id=cli-1&redirect_uri=https://app.example.com/cb", nil)
	reqMail.AddCookie(&http.Cookie{Name: CookieMailSIDHost, Value: "mail-sid"})
	recMail := httptest.NewRecorder()
	r.ServeHTTP(recMail, reqMail)
	if recMail.Code != http.StatusFound {
		t.Fatalf("mailbox status = %d, want 302", recMail.Code)
	}
	if loc := recMail.Header().Get("Location"); !strings.HasPrefix(loc, "/webmail/oauth/authorize?") {
		t.Fatalf("mailbox Location = %q, want prefix /webmail/oauth/authorize?", loc)
	}

	// Missing client_id -> 400
	reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/oauth/authorize?response_type=code&redirect_uri=https://app.example.com/cb", nil)
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d, want 400", recBad.Code)
	}
}

func TestOAuthDiscoveryMetadata(t *testing.T) {
	h := NewOAuthBrowserHandler(OAuthBrowserOptions{Issuer: "https://mail.example.com"})
	r := newOAuthBrowserTestRouter(h)

	// RFC 8414
	reqAS := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/.well-known/oauth-authorization-server", nil)
	recAS := httptest.NewRecorder()
	r.ServeHTTP(recAS, reqAS)
	if recAS.Code != http.StatusOK {
		t.Fatalf("RFC 8414 status = %d, want 200", recAS.Code)
	}
	var asMeta map[string]any
	if err := json.Unmarshal(recAS.Body.Bytes(), &asMeta); err != nil {
		t.Fatalf("unmarshal RFC 8414: %v", err)
	}
	if asMeta["issuer"] != "https://mail.example.com" || asMeta["device_authorization_endpoint"] != "https://mail.example.com/api/open/v1/oauth/device/code" {
		t.Fatalf("unexpected RFC 8414 metadata: %+v", asMeta)
	}

	// RFC 9728
	reqPR := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/.well-known/oauth-protected-resource", nil)
	recPR := httptest.NewRecorder()
	r.ServeHTTP(recPR, reqPR)
	if recPR.Code != http.StatusOK {
		t.Fatalf("RFC 9728 status = %d, want 200", recPR.Code)
	}
	var prMeta map[string]any
	if err := json.Unmarshal(recPR.Body.Bytes(), &prMeta); err != nil {
		t.Fatalf("unmarshal RFC 9728: %v", err)
	}
	if prMeta["resource"] != "https://mail.example.com/api/open/v1" {
		t.Fatalf("unexpected RFC 9728 metadata: %+v", prMeta)
	}
}

func TestOAuthDeviceCodeAndApprove(t *testing.T) {
	h := NewOAuthBrowserHandler(OAuthBrowserOptions{
		Issuer: "https://mail.example.com",
		SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
			return &principal.Principal{TenantID: 1, UserID: 5, SubType: principal.SubTypeAdmin}, nil
		},
	})
	r := newOAuthBrowserTestRouter(h)

	codeReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/device/code", bytes.NewBufferString(`{"client_id":"cli-dev","scope":"openmail:read"}`))
	codeReq.Header.Set("Content-Type", "application/json")
	codeRec := httptest.NewRecorder()
	r.ServeHTTP(codeRec, codeReq)
	if codeRec.Code != http.StatusOK {
		t.Fatalf("device/code status = %d, want 200 (%s)", codeRec.Code, codeRec.Body.String())
	}
	var codeResp map[string]any
	if err := json.Unmarshal(codeRec.Body.Bytes(), &codeResp); err != nil {
		t.Fatalf("unmarshal device/code: %v", err)
	}
	userCode, _ := codeResp["user_code"].(string)
	if userCode == "" || codeResp["device_code"] == "" {
		t.Fatalf("missing codes in response: %+v", codeResp)
	}

	approveReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/device/approve", bytes.NewBufferString(`{"user_code":"`+userCode+`","approved":true}`))
	approveReq.Header.Set("Content-Type", "application/json")
	approveRec := httptest.NewRecorder()
	r.ServeHTTP(approveRec, approveReq)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("device/approve status = %d, want 200 (%s)", approveRec.Code, approveRec.Body.String())
	}
	var approveResp map[string]any
	if err := json.Unmarshal(approveRec.Body.Bytes(), &approveResp); err != nil {
		t.Fatalf("unmarshal device/approve: %v", err)
	}
	if approveResp["status"] != "approved" {
		t.Fatalf("device/approve status = %v, want approved", approveResp["status"])
	}
}
