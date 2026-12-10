package handlers

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

const authBeforeLoginStage = "auth.before_login@1"

// AuthPolicyHookHandler implements Dovecot auth_policy_server_url and
// Webmail auth.before_login@1 hook evaluation.
type AuthPolicyHookHandler struct {
	PluginHostBaseURL string
	InternalSecret    string
	AdminBypassToken  string
	HTTPClient        *http.Client
}

// AuthBeforeLoginInput is the normalized login context evaluated against
// auth.before_login@1 plugins.
type AuthBeforeLoginInput struct {
	Login       string
	SourceIP    string
	Service     string
	Protocol    string
	BypassToken string
}

// AuthBeforeLoginVerdict is the normalized policy outcome returned by
// EvaluateBeforeLogin.
type AuthBeforeLoginVerdict struct {
	Action string // "allow", "deny", "require_challenge"
	Reason string
}

type dovecotAuthPolicyRequest struct {
	Login    string `json:"login"`
	SourceIP string `json:"source_ip"`
	Service  string `json:"service"`
	Protocol string `json:"protocol"`
}

func (h *AuthPolicyHookHandler) verifyInternalSecret(c *gin.Context) bool {
	if h == nil || strings.TrimSpace(h.InternalSecret) == "" {
		return false
	}
	got := strings.TrimSpace(c.GetHeader("X-Urmail-Internal-Secret"))
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(h.InternalSecret)) == 1
}

func (h *AuthPolicyHookHandler) adminBypassToken() string {
	if h != nil && strings.TrimSpace(h.AdminBypassToken) != "" {
		return strings.TrimSpace(h.AdminBypassToken)
	}
	return strings.TrimSpace(os.Getenv("URMAIL_ADMIN_BYPASS_TOKEN"))
}

func (h *AuthPolicyHookHandler) httpClient() *http.Client {
	if h != nil && h.HTTPClient != nil {
		return h.HTTPClient
	}
	return &http.Client{Timeout: 3500 * time.Millisecond}
}

func (h *AuthPolicyHookHandler) pluginHostBaseURL() string {
	if h != nil && strings.TrimSpace(h.PluginHostBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	}
	return ""
}

// EvaluateBeforeLogin evaluates a login attempt against auth.before_login@1
// plugins, enforcing console/bypass anti-lockout rules and fail-open transport.
func (h *AuthPolicyHookHandler) EvaluateBeforeLogin(ctx context.Context, input AuthBeforeLoginInput) AuthBeforeLoginVerdict {
	if h == nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}

	// Super-Admin Anti-Lockout Redline (D-E06): never block /console admin /login
	// or requests presenting a valid URMAIL_ADMIN_BYPASS_TOKEN.
	if strings.EqualFold(strings.TrimSpace(input.Service), "console") {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}
	if bypass := h.adminBypassToken(); bypass != "" {
		gotBypass := strings.TrimSpace(input.BypassToken)
		if gotBypass != "" && subtle.ConstantTimeCompare([]byte(gotBypass), []byte(bypass)) == 1 {
			slog.Warn("auth.before_login bypassed via URMAIL_ADMIN_BYPASS_TOKEN",
				"login", strings.TrimSpace(input.Login),
				"service", strings.TrimSpace(input.Service),
				"source_ip", strings.TrimSpace(input.SourceIP),
			)
			return AuthBeforeLoginVerdict{Action: "allow"}
		}
	}

	baseURL := h.pluginHostBaseURL()
	if baseURL == "" && h.HTTPClient == nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}
	if baseURL == "" {
		baseURL = defaultBridgePluginHostURL
	}

	hookReq := plugingo.HookRequest{
		Stage:      authBeforeLoginStage,
		Domain:     domainFromEmail(input.Login),
		ClientAddr: strings.TrimSpace(input.SourceIP),
		SASLUser:   strings.TrimSpace(input.Login),
		Metadata: map[string]any{
			"service":  strings.TrimSpace(input.Service),
			"protocol": strings.TrimSpace(input.Protocol),
		},
	}
	payload, err := json.Marshal(hookReq)
	if err != nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}

	targetURL := baseURL + "/_internal/hooks/" + authBeforeLoginStage
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if h.InternalSecret != "" {
		httpReq.Header.Set("X-Internal-Secret", h.InternalSecret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", h.InternalSecret)
	}

	resp, err := h.httpClient().Do(httpReq) //nolint:gosec // G704: targetURL is operator-configured PluginHostBaseURL.
	if err != nil {
		// Fail-open default on transport/host error.
		return AuthBeforeLoginVerdict{Action: "allow"}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}

	var hookResp plugingo.HookPipelineResponse
	if err := json.Unmarshal(rawResp, &hookResp); err != nil {
		return AuthBeforeLoginVerdict{Action: "allow"}
	}

	switch strings.ToLower(strings.TrimSpace(hookResp.Action)) {
	case "deny":
		reason := strings.TrimSpace(hookResp.Reason)
		if reason == "" {
			reason = "authentication denied"
		}
		return AuthBeforeLoginVerdict{Action: "deny", Reason: reason}
	case "require_challenge":
		reason := strings.TrimSpace(hookResp.Reason)
		if reason == "" {
			reason = "approval challenge required"
		}
		return AuthBeforeLoginVerdict{Action: "require_challenge", Reason: reason}
	default:
		// allow, continue, or safe-mode fallback -> allow
		return AuthBeforeLoginVerdict{Action: "allow"}
	}
}

// Handle evaluates Dovecot auth-policy requests against auth.before_login@1 plugins.
func (h *AuthPolicyHookHandler) Handle(c *gin.Context) {
	if !h.verifyInternalSecret(c) {
		authError(c, http.StatusUnauthorized, "INTERNAL_AUTH_DENIED")
		return
	}

	var req dovecotAuthPolicyRequest
	if c.Request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"status": 0})
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				c.JSON(http.StatusOK, gin.H{"status": 0})
				return
			}
		}
	}

	verdict := h.EvaluateBeforeLogin(c.Request.Context(), AuthBeforeLoginInput{
		Login:       req.Login,
		SourceIP:    req.SourceIP,
		Service:     req.Service,
		Protocol:    req.Protocol,
		BypassToken: c.GetHeader("X-Urmail-Admin-Bypass"),
	})

	switch verdict.Action {
	case "deny", "require_challenge":
		slog.Warn("dovecot auth.before_login blocked",
			"login", req.Login,
			"service", req.Service,
			"protocol", req.Protocol,
			"source_ip", req.SourceIP,
			"action", verdict.Action,
			"reason", verdict.Reason,
		)
		c.JSON(http.StatusOK, gin.H{"status": -1, "msg": verdict.Reason})
	default:
		c.JSON(http.StatusOK, gin.H{"status": 0})
	}
}
