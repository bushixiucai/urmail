package gateway

import (
	"bufio"
	"bytes"
	"context"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestOpenAPIPluginStepUpAndGenericRoutes(t *testing.T) {
	store := &memPluginStore{
		plugins: make(map[string]plugin.PluginRecord),
		tenants: make(map[string]plugin.TenantPluginRecord),
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	var actionForwarded bool
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/_internal/actions/demo-bot/test") {
				actionForwarded = true
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"message_key":"plugin.demo.ok"}`)),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
		}),
	}

	role := "platform_admin"
	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			Plugins:              pluginSvc,
			PluginHostBaseURL:    "http://urmail-plugin-host:18082",
			PluginHostHTTPClient: httpClient,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         role,
					IsSuperAdmin: role == "platform_admin",
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok != "valid-step-up" {
					return "", errors.New("invalid step-up token")
				}
				return "totp", nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Missing X-UrMail-Step-Up must return 401 STEP_UP_REQUIRED.
	reqNoStepUp := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{"manifest":{"id":"demo-bot","version":"1.0.0","actions":[{"id":"test","label_key":"k","kind":"primary"}],"config_schema":{"type":"object"}}}`))
	reqNoStepUp.Header.Set("Authorization", "Bearer session-tok")
	reqNoStepUp.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	svc.Router().ServeHTTP(rec1, reqNoStepUp)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("missing step-up status = %d, want 401: %s", rec1.Code, rec1.Body.String())
	}

	// 2. Empty package_b64 is rejected with 400 PACKAGE_REQUIRED (legacy unsigned fallback removed).
	reqInstall := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins", strings.NewReader(`{
		"digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"manifest":{"id":"demo-bot","version":"1.0.0","actions":[{"id":"test","label_key":"k","kind":"primary"}],"config_schema":{"type":"object"}}
	}`))
	reqInstall.Header.Set("Authorization", "Bearer session-tok")
	reqInstall.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	reqInstall.Header.Set("Content-Type", "application/json")
	recInstall := httptest.NewRecorder()
	svc.Router().ServeHTTP(recInstall, reqInstall)
	if recInstall.Code != http.StatusBadRequest || !strings.Contains(recInstall.Body.String(), "PACKAGE_REQUIRED") {
		t.Fatalf("install without package_b64 status = %d, want 400 PACKAGE_REQUIRED: %s", recInstall.Code, recInstall.Body.String())
	}
	store.plugins["demo-bot"] = plugin.PluginRecord{
		ID:      "demo-bot",
		Version: "1.0.0",
		Enabled: true,
		Manifest: plugin.Manifest{
			ID:      "demo-bot",
			Version: "1.0.0",
			Actions: []plugin.ActionManifest{{ID: "test", LabelKey: "k", Kind: "primary"}},
		},
	}

	// 3. GET /plugins/:id/status returns generic status.
	reqStatus := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/demo-bot/status", nil)
	reqStatus.Header.Set("Authorization", "Bearer session-tok")
	recStatus := httptest.NewRecorder()
	svc.Router().ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200: %s", recStatus.Code, recStatus.Body.String())
	}

	// 4. POST /plugins/:id/actions/:action_id forwards to urmail-plugin-host.
	reqAction := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/demo-bot/actions/test", strings.NewReader(`{}`))
	reqAction.Header.Set("Authorization", "Bearer session-tok")
	reqAction.Header.Set("Content-Type", "application/json")
	recAction := httptest.NewRecorder()
	svc.Router().ServeHTTP(recAction, reqAction)
	if recAction.Code != http.StatusOK || !actionForwarded {
		t.Fatalf("action forward status = %d, forwarded=%v: %s", recAction.Code, actionForwarded, recAction.Body.String())
	}

	// 5. Non-admin role is forbidden.
	role = "tenant_admin"
	reqForbidden := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/demo-bot/status", nil)
	reqForbidden.Header.Set("Authorization", "Bearer session-tok")
	recForbidden := httptest.NewRecorder()
	svc.Router().ServeHTTP(recForbidden, reqForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin status = %d, want 403", recForbidden.Code)
	}
}
