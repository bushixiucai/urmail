package handlers

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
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
	return &http.Client{Timeout: 2500 * time.Millisecond}
}

func (h *AuthPolicyHookHandler) pluginHostBaseURL() string {
	if h != nil && strings.TrimSpace(h.PluginHostBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	}
	return defaultBridgePluginHostURL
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

	// Super-Admin Anti-Lockout Redline (D-E06): never block /console admin /login
	// or requests presenting a valid URMAIL_ADMIN_BYPASS_TOKEN.
	if strings.EqualFold(strings.TrimSpace(req.Service), "console") {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}
	if bypass := h.adminBypassToken(); bypass != "" {
		gotBypass := strings.TrimSpace(c.GetHeader("X-Urmail-Admin-Bypass"))
		if gotBypass != "" && subtle.ConstantTimeCompare([]byte(gotBypass), []byte(bypass)) == 1 {
			c.JSON(http.StatusOK, gin.H{"status": 0})
			return
		}
	}

	hookReq := plugingo.HookRequest{
		Stage:      authBeforeLoginStage,
		Domain:     domainFromEmail(req.Login),
		ClientAddr: strings.TrimSpace(req.SourceIP),
		SASLUser:   strings.TrimSpace(req.Login),
		Metadata: map[string]any{
			"service":  strings.TrimSpace(req.Service),
			"protocol": strings.TrimSpace(req.Protocol),
		},
	}
	payload, err := json.Marshal(hookReq)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}

	targetURL := h.pluginHostBaseURL() + "/_internal/hooks/" + authBeforeLoginStage
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if h.InternalSecret != "" {
		httpReq.Header.Set("X-Internal-Secret", h.InternalSecret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", h.InternalSecret)
	}

	resp, err := h.httpClient().Do(httpReq)
	if err != nil {
		// Fail-open default on transport/host error.
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}

	var hookResp plugingo.HookPipelineResponse
	if err := json.Unmarshal(rawResp, &hookResp); err != nil {
		c.JSON(http.StatusOK, gin.H{"status": 0})
		return
	}

	switch strings.ToLower(strings.TrimSpace(hookResp.Action)) {
	case "deny":
		reason := strings.TrimSpace(hookResp.Reason)
		if reason == "" {
			reason = "authentication denied"
		}
		c.JSON(http.StatusOK, gin.H{"status": -1, "msg": reason})
	case "require_challenge":
		c.JSON(http.StatusOK, gin.H{"status": -1, "msg": "approval challenge required"})
	default:
		// allow, continue, or safe-mode fallback -> allow
		c.JSON(http.StatusOK, gin.H{"status": 0})
	}
}
