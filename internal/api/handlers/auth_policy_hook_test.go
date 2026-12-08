package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func setupAuthPolicyRouter(h *AuthPolicyHookHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/v1/internal/auth-policy", h.Handle)
	return r
}

func TestAuthPolicyHookUnauthorized(t *testing.T) {
	h := &AuthPolicyHookHandler{InternalSecret: "top-secret"}
	r := setupAuthPolicyRouter(h)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy", strings.NewReader(`{"login":"alice@example.com"}`))
	req.Header.Set("X-Urmail-Internal-Secret", "wrong")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

func TestAuthPolicyHookAllowAndDeny(t *testing.T) {
	var action string
	var reason string
	var seenReq plugingo.HookRequest

	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "sec-auth",
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/_internal/hooks/auth.before_login@1" {
					t.Fatalf("unexpected hook path: %s", r.URL.Path)
				}
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &seenReq)
				respBytes, _ := json.Marshal(plugingo.HookPipelineResponse{
					Action: action,
					Reason: reason,
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(respBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	r := setupAuthPolicyRouter(h)

	// Allow
	action = "allow"
	reqAllow := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"alice@example.com","source_ip":"198.51.100.1","service":"imap","protocol":"imap"}`))
	reqAllow.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	recAllow := httptest.NewRecorder()
	r.ServeHTTP(recAllow, reqAllow)
	if recAllow.Code != http.StatusOK || !strings.Contains(recAllow.Body.String(), `"status":0`) {
		t.Fatalf("expected allow status:0, got %d body=%s", recAllow.Code, recAllow.Body.String())
	}
	if seenReq.Domain != "example.com" || seenReq.SASLUser != "alice@example.com" || seenReq.ClientAddr != "198.51.100.1" {
		t.Fatalf("unexpected HookRequest: %+v", seenReq)
	}

	// Deny
	action = "deny"
	reason = "geo blocked"
	reqDeny := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"alice@example.com","source_ip":"198.51.100.2","service":"imap"}`))
	reqDeny.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	recDeny := httptest.NewRecorder()
	r.ServeHTTP(recDeny, reqDeny)
	if recDeny.Code != http.StatusOK || !strings.Contains(recDeny.Body.String(), `"status":-1`) || !strings.Contains(recDeny.Body.String(), `"geo blocked"`) {
		t.Fatalf("expected deny status:-1 with reason, got %d body=%s", recDeny.Code, recDeny.Body.String())
	}

	// Require challenge
	action = "require_challenge"
	reason = ""
	reqChall := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"alice@example.com","source_ip":"198.51.100.3","service":"webmail"}`))
	reqChall.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	recChall := httptest.NewRecorder()
	r.ServeHTTP(recChall, reqChall)
	if recChall.Code != http.StatusOK || !strings.Contains(recChall.Body.String(), `"status":-1`) || !strings.Contains(recChall.Body.String(), `approval challenge required`) {
		t.Fatalf("expected challenge status:-1, got %d body=%s", recChall.Code, recChall.Body.String())
	}
}

func TestAuthPolicyHookSafeModeFallbackAndAntiLockout(t *testing.T) {
	pluginHostCalled := false
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "sec-auth",
		AdminBypassToken:  "bypass-xyz",
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				pluginHostCalled = true
				return nil, errors.New("plugin host unreachable")
			}),
		},
	}
	r := setupAuthPolicyRouter(h)

	// 1. Console service bypasses plugin host unconditionally.
	reqConsole := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"admin@example.com","service":"console"}`))
	reqConsole.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	recConsole := httptest.NewRecorder()
	r.ServeHTTP(recConsole, reqConsole)
	if recConsole.Code != http.StatusOK || !strings.Contains(recConsole.Body.String(), `"status":0`) {
		t.Fatalf("expected console allow, got %d body=%s", recConsole.Code, recConsole.Body.String())
	}
	if pluginHostCalled {
		t.Fatalf("console service must not call plugin host")
	}

	// 2. X-Urmail-Admin-Bypass header bypasses plugin host unconditionally.
	reqBypass := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"admin@example.com","service":"imap"}`))
	reqBypass.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	reqBypass.Header.Set("X-Urmail-Admin-Bypass", "bypass-xyz")
	recBypass := httptest.NewRecorder()
	r.ServeHTTP(recBypass, reqBypass)
	if recBypass.Code != http.StatusOK || !strings.Contains(recBypass.Body.String(), `"status":0`) {
		t.Fatalf("expected bypass allow, got %d body=%s", recBypass.Code, recBypass.Body.String())
	}
	if pluginHostCalled {
		t.Fatalf("bypass token must not call plugin host")
	}

	// 3. Fail-open fallback when plugin host errors.
	reqFallback := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
		strings.NewReader(`{"login":"alice@example.com","service":"imap"}`))
	reqFallback.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
	recFallback := httptest.NewRecorder()
	r.ServeHTTP(recFallback, reqFallback)
	if recFallback.Code != http.StatusOK || !strings.Contains(recFallback.Body.String(), `"status":0`) {
		t.Fatalf("expected fail-open status:0, got %d body=%s", recFallback.Code, recFallback.Body.String())
	}
	if !pluginHostCalled {
		t.Fatalf("expected plugin host to be called on normal imap request")
	}
}

func TestEvaluateBeforeLoginDirect(t *testing.T) {
	var action string
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "sec-auth",
		AdminBypassToken:  "bypass-direct",
		HTTPClient: &http.Client{
			Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				if action == "error" {
					return nil, errors.New("boom")
				}
				respBytes, _ := json.Marshal(plugingo.HookPipelineResponse{Action: action, Reason: "blocked by policy"})
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(respBytes)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	action = "allow"
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "alice@example.com", Service: "workspace", Protocol: "http"}); v.Action != "allow" {
		t.Fatalf("expected allow, got %+v", v)
	}

	action = "deny"
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "alice@example.com", Service: "workspace", Protocol: "http"}); v.Action != "deny" || v.Reason != "blocked by policy" {
		t.Fatalf("expected deny, got %+v", v)
	}

	action = "require_challenge"
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "alice@example.com", Service: "workspace", Protocol: "http"}); v.Action != "require_challenge" {
		t.Fatalf("expected require_challenge, got %+v", v)
	}

	// Console bypasses even when plugin host would deny.
	action = "deny"
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "admin@example.com", Service: "console", Protocol: "http"}); v.Action != "allow" {
		t.Fatalf("expected console bypass allow, got %+v", v)
	}

	// Valid bypass token bypasses even when plugin host would deny.
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "alice@example.com", Service: "workspace", Protocol: "http", BypassToken: "bypass-direct"}); v.Action != "allow" {
		t.Fatalf("expected token bypass allow, got %+v", v)
	}

	// Fail-open on transport error.
	action = "error"
	if v := h.EvaluateBeforeLogin(context.Background(), AuthBeforeLoginInput{Login: "alice@example.com", Service: "workspace", Protocol: "http"}); v.Action != "allow" {
		t.Fatalf("expected fail-open allow, got %+v", v)
	}
}
