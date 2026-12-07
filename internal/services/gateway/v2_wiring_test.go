package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type v2TestOAuthStore struct {
	noopOAuthStore
	mu          sync.Mutex
	clients     map[string]*oauth.ClientRecord
	tokens      map[string]*oauth.TokenRecord
	deviceCodes map[string]*oauth.DeviceCodeRecord
	byUserCode  map[string]*oauth.DeviceCodeRecord
}

func newV2TestOAuthStore() *v2TestOAuthStore {
	return &v2TestOAuthStore{
		clients:     make(map[string]*oauth.ClientRecord),
		tokens:      make(map[string]*oauth.TokenRecord),
		deviceCodes: make(map[string]*oauth.DeviceCodeRecord),
		byUserCode:  make(map[string]*oauth.DeviceCodeRecord),
	}
}

func (s *v2TestOAuthStore) CreateClient(_ context.Context, rec *oauth.ClientRecord) (*oauth.ClientRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *rec
	cp.GrantTypes = append([]string(nil), rec.GrantTypes...)
	cp.AllowedScopes = append([]string(nil), rec.AllowedScopes...)
	s.clients[cp.ClientID] = &cp
	return &cp, nil
}

func (s *v2TestOAuthStore) GetClientByID(_ context.Context, clientID string) (*oauth.ClientRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.clients[clientID]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (s *v2TestOAuthStore) CreateToken(_ context.Context, rec *oauth.TokenRecord) (*oauth.TokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	s.tokens[cp.AccessTokenHash] = &cp
	return &cp, nil
}

func (s *v2TestOAuthStore) GetTokenByAccessHash(_ context.Context, accessHash string) (*oauth.TokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.tokens[accessHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (s *v2TestOAuthStore) CreateDeviceCode(_ context.Context, rec *oauth.DeviceCodeRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	s.deviceCodes[cp.DeviceCodeHash] = &cp
	s.byUserCode[strings.ToUpper(cp.UserCode)] = &cp
	return nil
}

func (s *v2TestOAuthStore) GetDeviceCodeByHash(_ context.Context, deviceCodeHash string) (*oauth.DeviceCodeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.deviceCodes[deviceCodeHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (s *v2TestOAuthStore) GetDeviceCodeByUserCode(_ context.Context, userCode string) (*oauth.DeviceCodeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byUserCode[strings.ToUpper(strings.TrimSpace(userCode))]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (s *v2TestOAuthStore) UpdateDeviceCode(_ context.Context, rec *oauth.DeviceCodeRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	s.deviceCodes[cp.DeviceCodeHash] = &cp
	s.byUserCode[strings.ToUpper(cp.UserCode)] = &cp
	return nil
}

func (s *v2TestOAuthStore) ConsumeDeviceCode(_ context.Context, deviceCodeHash string) (*oauth.DeviceCodeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.deviceCodes[deviceCodeHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	if rec.Status != oauth.DeviceStatusAuthorized {
		return nil, oauth.ErrInvalidGrant
	}
	rec.Status = oauth.DeviceStatusConsumed
	cp := *rec
	return &cp, nil
}

func TestV2Wiring_DeviceFlowMCPClientBFFAndUrmaildProxy(t *testing.T) {
	var seenProxyPrincipal string
	urmaildTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/healthz" {
			seenProxyPrincipal = r.Header.Get("X-UrMail-Principal")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"status":"ok"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})

	oauthStore := newV2TestOAuthStore()
	oauthSvc, err := oauth.NewService(oauthStore, "v2-wiring-pepper")
	if err != nil {
		t.Fatalf("oauth.NewService: %v", err)
	}
	if _, err := oauthSvc.EnsureOfficialPublicClient(context.Background()); err != nil {
		t.Fatalf("EnsureOfficialPublicClient: %v", err)
	}

	svc, err := New(Options{
		PrincipalSecret:    "v2-wiring-principal-secret-32-bytes!",
		UrmaildBaseURL:     "http://urmaild.local:8080",
		UrmaildTransport:   urmaildTransport,
		MCPResourceBaseURL: "https://mail.example.test",
		OpenAPI: &OpenAPIDeps{
			OAuth: oauthSvc,
			SessionResolver: func(_ context.Context, r *http.Request) (*principal.Principal, error) {
				if r.Header.Get("Authorization") == "Bearer mailbox-session-tok" {
					return &principal.Principal{
						TenantID:         1,
						MailboxID:        77,
						AccountProfileID: 77,
						SubType:          principal.SubTypeMailbox,
						Role:             "mailbox_user",
						AuthType:         principal.AuthTypeSession,
						Scopes:           []string{"oauth:read", "oauth:write"},
					}, nil
				}
				return nil, ErrSessionNotFound
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Start RFC 8628 Device Flow.
	dcReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/device/code", strings.NewReader(`{
		"client_id": "`+oauth.OfficialPublicClientID+`",
		"scope": "mail:read offline_access",
		"sub_type": "mailbox",
		"device_id": "cli-dev-1"
	}`))
	dcReq.Header.Set("Content-Type", "application/json")
	dcRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(dcRec, dcReq)
	if dcRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/device/code status = %d, body = %s", dcRec.Code, dcRec.Body.String())
	}
	var dcResp struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	if err := json.Unmarshal(dcRec.Body.Bytes(), &dcResp); err != nil {
		t.Fatalf("decode device/code response: %v", err)
	}
	if dcResp.DeviceCode == "" || dcResp.UserCode == "" {
		t.Fatalf("expected non-empty device_code and user_code, got %+v", dcResp)
	}

	// 2. Poll before approval -> 400 authorization_pending.
	pollBody, _ := json.Marshal(map[string]string{
		"grant_type":  oauth.GrantDeviceCode,
		"client_id":   oauth.OfficialPublicClientID,
		"device_code": dcResp.DeviceCode,
	})
	pollReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/token", bytes.NewReader(pollBody))
	pollReq.Header.Set("Content-Type", "application/json")
	pollRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(pollRec, pollReq)
	if pollRec.Code != http.StatusBadRequest || !strings.Contains(pollRec.Body.String(), "authorization_pending") {
		t.Fatalf("expected 400 authorization_pending, got %d: %s", pollRec.Code, pollRec.Body.String())
	}

	// 3. Approve device code using mailbox session.
	approveBody, _ := json.Marshal(map[string]any{
		"user_code": dcResp.UserCode,
		"approved":  true,
	})
	appReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/device/approve", bytes.NewReader(approveBody))
	appReq.Header.Set("Content-Type", "application/json")
	appReq.Header.Set("Authorization", "Bearer mailbox-session-tok")
	appRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(appRec, appReq)
	if appRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/device/approve status = %d, body = %s", appRec.Code, appRec.Body.String())
	}

	// 4. Poll after approval -> 200 OK with access_token.
	pollReq2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/oauth/token", bytes.NewReader(pollBody))
	pollReq2.Header.Set("Content-Type", "application/json")
	pollRec2 := httptest.NewRecorder()
	svc.Router().ServeHTTP(pollRec2, pollReq2)
	if pollRec2.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token after approval status = %d, body = %s", pollRec2.Code, pollRec2.Body.String())
	}
	var tokenPair struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(pollRec2.Body.Bytes(), &tokenPair); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if tokenPair.AccessToken == "" {
		t.Fatalf("expected non-empty access_token, got %s", pollRec2.Body.String())
	}

	// 5. POST /mcp without token -> 401 with WWW-Authenticate resource_metadata.
	mcpUnauthReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	mcpUnauthReq.Header.Set("Content-Type", "application/json")
	mcpUnauthRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(mcpUnauthRec, mcpUnauthReq)
	if mcpUnauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /mcp status = %d, want 401", mcpUnauthRec.Code)
	}
	wwwAuth := mcpUnauthRec.Header().Get("WWW-Authenticate")
	if !strings.Contains(wwwAuth, "resource_metadata=") {
		t.Fatalf("expected WWW-Authenticate resource_metadata header, got %q", wwwAuth)
	}

	// 6. POST /mcp with Device Flow access token -> 200 OK.
	mcpReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Authorization", "Bearer "+tokenPair.AccessToken)
	mcpRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("authenticated POST /mcp status = %d, body = %s", mcpRec.Code, mcpRec.Body.String())
	}

	// 7. GET /api/client/v1/sync/delta with Device Flow access token -> 200 OK.
	bffReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/client/v1/sync/delta", nil)
	bffReq.Header.Set("Authorization", "Bearer "+tokenPair.AccessToken)
	bffRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(bffRec, bffReq)
	if bffRec.Code != http.StatusOK {
		t.Fatalf("GET /api/client/v1/sync/delta status = %d, body = %s", bffRec.Code, bffRec.Body.String())
	}

	// 8. GET /api/v1/healthz proxied to urmaild with signed X-UrMail-Principal.
	proxyReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/healthz", nil)
	proxyReq.Header.Set("Authorization", "Bearer "+tokenPair.AccessToken)
	proxyRec := httptest.NewRecorder()
	svc.Router().ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/healthz status = %d, body = %s", proxyRec.Code, proxyRec.Body.String())
	}
	if seenProxyPrincipal == "" {
		t.Fatal("expected X-UrMail-Principal header to be forwarded to urmaild")
	}
	verified, err := svc.signer.Verify(seenProxyPrincipal, time.Now())
	if err != nil {
		t.Fatalf("forwarded X-UrMail-Principal failed verification: %v", err)
	}
	if verified.AccountProfileID != 77 || verified.MailboxID != 77 {
		t.Fatalf("unexpected verified principal: %+v", verified)
	}
}
