package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	openapiv1 "github.com/bushixiucai/urmail/api/open/v1"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/messaging/send"
	opsopenapi "github.com/bushixiucai/urmail/internal/services/ops/openapi"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
)

var ginParamPattern = regexp.MustCompile(`:([A-Za-z0-9_]+)`)

func normalizeGinPathToOpenAPI(path string) string {
	trimmed := strings.TrimPrefix(path, "/api/open/v1")
	return ginParamPattern.ReplaceAllString(trimmed, `{$1}`)
}

func scanOpenAPIOperations(specBytes []byte) map[string]struct{} {
	ops := make(map[string]struct{})
	scanner := bufio.NewScanner(bytes.NewReader(specBytes))
	inPaths := false
	currentPath := ""
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inPaths = trimmed == "paths:"
			currentPath = ""
			continue
		}
		if !inPaths {
			continue
		}
		if indent == 2 && strings.HasPrefix(trimmed, "/") && strings.HasSuffix(trimmed, ":") {
			currentPath = strings.TrimSuffix(trimmed, ":")
			continue
		}
		if indent == 4 && currentPath != "" && strings.HasSuffix(trimmed, ":") {
			method := strings.ToUpper(strings.TrimSuffix(trimmed, ":"))
			switch method {
			case "GET", "POST", "PUT", "PATCH", "DELETE":
				ops[method+" "+currentPath] = struct{}{}
			}
		}
	}
	return ops
}

func TestOpenAPISpecParityWithRouter(t *testing.T) {
	specOps := scanOpenAPIOperations(openapiv1.OpenAPISpec)
	if len(specOps) == 0 {
		t.Fatal("no operations parsed from openapi.yaml")
	}

	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			APIKeys:     &apikey.Service{},
			PATs:        &pat.Service{},
			OAuth:       &oauth.Service{},
			Admin:       &admin.Service{},
			SSO:         &sso.Service{},
			Send:        &send.Service{},
			OpenMail:    &openmail.Service{},
			Grants:      &grants.Service{},
			Webhooks:    &webhook.Dispatcher{},
			Plugins:     &plugin.Service{},
			Marketplace: &marketplace.Service{},
			Ops:         &opsopenapi.Service{},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	routerOps := make(map[string]struct{})
	for _, rt := range svc.Router().Routes() {
		if !strings.HasPrefix(rt.Path, "/api/open/v1") && !strings.HasPrefix(rt.Path, "/.well-known/oauth-") {
			continue
		}
		norm := normalizeGinPathToOpenAPI(rt.Path)
		if norm == "/openapi.yaml" {
			continue
		}
		routerOps[strings.ToUpper(rt.Method)+" "+norm] = struct{}{}
	}

	for op := range routerOps {
		if _, ok := specOps[op]; !ok {
			t.Errorf("router endpoint missing from api/open/v1/openapi.yaml: %s", op)
		}
	}
	for op := range specOps {
		if _, ok := routerOps[op]; !ok {
			t.Errorf("openapi.yaml endpoint not registered on router: %s", op)
		}
	}
}

type stubAgentExecutor struct {
	installErr error
	removeErr  error
}

func (s *stubAgentExecutor) InstallPlugin(_ context.Context, _, _ string) error {
	return s.installErr
}

func (s *stubAgentExecutor) RemovePlugin(_ context.Context, _ string) error {
	return s.removeErr
}

func TestOpenAPIPluginStepUpAndAgentRefusalPaths(t *testing.T) {
	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			Plugins: &plugin.Service{},
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:   1,
					Role:     "platform_admin",
					AuthType: principal.AuthTypeSession,
					Scopes:   []string{"plugins:read", "plugins:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok != "valid-step-up" {
					return "", errors.New("invalid step-up token")
				}
				return "totp", nil
			},
			AgentExecutor: &stubAgentExecutor{
				installErr: plugin.ErrAgentUnavailable,
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Missing X-UrMail-Step-Up must return 401 STEP_UP_REQUIRED.
	reqNoStepUp := httptest.NewRequest(http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{"plugin_id":"telegram-bot","digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`))
	reqNoStepUp.Header.Set("Authorization", "Bearer session-tok")
	reqNoStepUp.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	svc.Router().ServeHTTP(rec1, reqNoStepUp)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("missing step-up status = %d, want 401: %s", rec1.Code, rec1.Body.String())
	}

	// 2. Valid step-up + unavailable agent must return 503 AGENT_UNAVAILABLE.
	reqAgentDown := httptest.NewRequest(http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{"plugin_id":"telegram-bot","digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`))
	reqAgentDown.Header.Set("Authorization", "Bearer session-tok")
	reqAgentDown.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	reqAgentDown.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	svc.Router().ServeHTTP(rec2, reqAgentDown)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("agent unavailable status = %d, want 503: %s", rec2.Code, rec2.Body.String())
	}
	var prob struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &prob)
	if prob.Code != "AGENT_UNAVAILABLE" {
		t.Fatalf("code = %q, want AGENT_UNAVAILABLE", prob.Code)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type memPlatformPluginStore struct {
	*memPluginStore
	configs map[string]string
}

func (m *memPlatformPluginStore) GetPlatformConfig(_ context.Context, pluginID string) (string, error) {
	if _, ok := m.plugins[pluginID]; !ok {
		return "", plugin.ErrPluginNotFound
	}
	return m.configs[pluginID], nil
}

func (m *memPlatformPluginStore) SetPlatformConfig(_ context.Context, pluginID, encrypted string) error {
	if _, ok := m.plugins[pluginID]; !ok {
		return plugin.ErrPluginNotFound
	}
	m.configs[pluginID] = encrypted
	return nil
}

func TestOpenAPIPluginPlatformConfigAndTestRoutes(t *testing.T) {
	store := &memPlatformPluginStore{
		memPluginStore: &memPluginStore{
			plugins: make(map[string]plugin.PluginRecord),
			tenants: make(map[string]plugin.TenantPluginRecord),
		},
		configs: make(map[string]string),
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	mktSvc, err := marketplace.New(marketplace.Options{
		LocalCatalog: plugin.BuiltInMarketplaceCatalog(),
	})
	if err != nil {
		t.Fatalf("marketplace.New: %v", err)
	}

	key := sha256.Sum256([]byte("test-pepper"))
	cipher, err := sso.NewAESGCMCipher(key[:])
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}

	var reloadCalled bool
	var webhookCalled bool
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/internal/reload"):
				if r.Header.Get("X-UrMail-Plugin-Secret") != "internal-sec" {
					t.Fatalf("unexpected plugin secret header: %q", r.Header.Get("X-UrMail-Plugin-Secret"))
				}
				reloadCalled = true
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			case strings.HasSuffix(r.URL.Path, "/getMe"):
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"username":"urmail_test_bot"}}`)), Header: make(http.Header)}, nil
			case strings.HasSuffix(r.URL.Path, "/setWebhook"):
				webhookCalled = true
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
			}
		}),
	}

	role := "platform_admin"
	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			Plugins:              pluginSvc,
			Marketplace:          mktSvc,
			PluginConfigCipher:   cipher,
			PluginInternalSecret: "internal-sec",
			TelegramHTTPClient:   httpClient,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:   1,
					TenantID: 1,
					Role:     role,
					AuthType: principal.AuthTypeSession,
					Scopes:   []string{"plugins:read", "plugins:write"},
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Install built-in telegram-bot by plugin_id only -> populates full BuiltInManifest.
	installReq := httptest.NewRequest(http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{"plugin_id":"telegram-bot"}`))
	installReq.Header.Set("Authorization", "Bearer tok")
	installReq.Header.Set("Content-Type", "application/json")
	recInstall := httptest.NewRecorder()
	svc.Router().ServeHTTP(recInstall, installReq)
	if recInstall.Code != http.StatusCreated {
		t.Fatalf("install status = %d, want 201: %s", recInstall.Code, recInstall.Body.String())
	}
	installed, err := pluginSvc.GetPlugin(context.Background(), "telegram-bot")
	if err != nil || len(installed.Manifest.PlatformConfigSchema) == 0 {
		t.Fatalf("expected built-in platform_config_schema to be populated, got %+v err=%v", installed.Manifest, err)
	}

	// 2. PUT platform-config saves encrypted config and masks token.
	putReq := httptest.NewRequest(http.MethodPut, "/api/open/v1/plugins/telegram-bot/platform-config", strings.NewReader(`{
		"bot_token": "123456:ABCDEF_SECRET_TOKEN",
		"mode": "webhook",
		"webhook_url": "https://mail.example.com/hooks/telegram/webhook",
		"ops_chat_ids": [-10012345]
	}`))
	putReq.Header.Set("Authorization", "Bearer tok")
	putReq.Header.Set("Content-Type", "application/json")
	recPut := httptest.NewRecorder()
	svc.Router().ServeHTTP(recPut, putReq)
	if recPut.Code != http.StatusOK {
		t.Fatalf("put platform-config status = %d, want 200: %s", recPut.Code, recPut.Body.String())
	}
	if !reloadCalled {
		t.Fatal("expected /internal/reload to be called after PUT platform-config")
	}
	if strings.Contains(recPut.Body.String(), "ABCDEF_SECRET_TOKEN") {
		t.Fatalf("response must mask bot_token: %s", recPut.Body.String())
	}

	// 3. PUT without bot_token preserves existing token.
	putPreserve := httptest.NewRequest(http.MethodPut, "/api/open/v1/plugins/telegram-bot/platform-config", strings.NewReader(`{
		"mode": "webhook",
		"webhook_url": "https://mail.example.com/hooks/telegram/webhook"
	}`))
	putPreserve.Header.Set("Authorization", "Bearer tok")
	putPreserve.Header.Set("Content-Type", "application/json")
	recPreserve := httptest.NewRecorder()
	svc.Router().ServeHTTP(recPreserve, putPreserve)
	if recPreserve.Code != http.StatusOK {
		t.Fatalf("put preserve status = %d, want 200: %s", recPreserve.Code, recPreserve.Body.String())
	}
	var maskedResp struct {
		BotTokenConfigured bool `json:"bot_token_configured"`
	}
	_ = json.Unmarshal(recPreserve.Body.Bytes(), &maskedResp)
	if !maskedResp.BotTokenConfigured {
		t.Fatal("expected bot_token_configured=true when bot_token omitted")
	}

	// 4. POST /test calls getMe + setWebhook and saves bot_username.
	testReq := httptest.NewRequest(http.MethodPost, "/api/open/v1/plugins/telegram-bot/test", nil)
	testReq.Header.Set("Authorization", "Bearer tok")
	recTest := httptest.NewRecorder()
	svc.Router().ServeHTTP(recTest, testReq)
	if recTest.Code != http.StatusOK {
		t.Fatalf("post test status = %d, want 200: %s", recTest.Code, recTest.Body.String())
	}
	if !webhookCalled {
		t.Fatal("expected setWebhook to be called")
	}
	var testResp struct {
		OK            bool   `json:"ok"`
		BotUsername   string `json:"bot_username"`
		Mode          string `json:"mode"`
		WebhookSynced bool   `json:"webhook_synced"`
	}
	_ = json.Unmarshal(recTest.Body.Bytes(), &testResp)
	if !testResp.OK || testResp.BotUsername != "urmail_test_bot" || !testResp.WebhookSynced {
		t.Fatalf("unexpected test response: %+v", testResp)
	}

	// 5. Non-platform-admin is forbidden.
	role = "tenant_admin"
	getForbidden := httptest.NewRequest(http.MethodGet, "/api/open/v1/plugins/telegram-bot/platform-config", nil)
	getForbidden.Header.Set("Authorization", "Bearer tok")
	recForbidden := httptest.NewRecorder()
	svc.Router().ServeHTTP(recForbidden, getForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin status = %d, want 403", recForbidden.Code)
	}
}
