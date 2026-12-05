package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
		if !strings.HasPrefix(rt.Path, "/api/open/v1") {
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
