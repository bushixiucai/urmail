package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	composeBeforeSendStage     = "mail.compose.before_send@1"
	maxComposeHookBodySample   = 64 << 10
	maxComposeHookResponseSize = 1 << 20
)

// PluginHookInvoker invokes a plugin hook pipeline stage on urmail-plugin-host.
type PluginHookInvoker interface {
	InvokeHook(ctx context.Context, stage string, req plugingo.HookRequest) (plugingo.HookPipelineResponse, error)
}

// HTTPPluginHookInvoker calls urmail-plugin-host's /_internal/hooks/{stage} endpoint.
type HTTPPluginHookInvoker struct {
	PluginHostBaseURL string
	InternalSecret    string
	HTTPClient        *http.Client
}

// NewHTTPPluginHookInvoker returns nil when baseURL is empty so unconfigured environments skip network calls.
func NewHTTPPluginHookInvoker(baseURL, secret string) PluginHookInvoker {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil
	}
	return &HTTPPluginHookInvoker{
		PluginHostBaseURL: trimmed,
		InternalSecret:    strings.TrimSpace(secret),
		HTTPClient:        &http.Client{Timeout: 3500 * time.Millisecond},
	}
}

func (c *HTTPPluginHookInvoker) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 3500 * time.Millisecond}
}

// InvokeHook sends POST <baseURL>/_internal/hooks/{stage} with internal secret headers.
func (c *HTTPPluginHookInvoker) InvokeHook(ctx context.Context, stage string, req plugingo.HookRequest) (plugingo.HookPipelineResponse, error) {
	var out plugingo.HookPipelineResponse
	if c == nil || strings.TrimSpace(c.PluginHostBaseURL) == "" {
		return out, fmt.Errorf("plugin hook invoker is not configured")
	}
	if req.Stage == "" {
		req.Stage = stage
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	targetURL := strings.TrimRight(strings.TrimSpace(c.PluginHostBaseURL), "/") + "/_internal/hooks/" + url.PathEscape(stage)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return out, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.InternalSecret != "" {
		httpReq.Header.Set("X-Internal-Secret", c.InternalSecret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", c.InternalSecret)
	}
	resp, err := c.httpClient().Do(httpReq) //nolint:gosec // G704: targetURL is operator-configured PluginHostBaseURL.
	if err != nil {
		return out, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("plugin hook %s returned status %d", stage, resp.StatusCode)
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxComposeHookResponseSize))
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(rawResp, &out); err != nil {
		return out, err
	}
	return out, nil
}

// evaluateComposeBeforeSend runs mail.compose.before_send@1 before SMTP submission.
// Transport errors fail open; reject/defer verdicts abort the send with 400 COMPOSE_HOOK_REJECTED.
func (h *MailboxNativeHandler) evaluateComposeBeforeSend(c *gin.Context, session webmail.Session, out *webmail.Outgoing) bool {
	if h == nil || h.HookInvoker == nil || out == nil {
		return true
	}

	domain := domainFromEmail(out.From)
	if domain == "" {
		domain = domainFromEmail(session.Address)
	}

	recipients := make([]string, 0, len(out.To)+len(out.Cc)+len(out.Bcc))
	recipients = append(recipients, out.To...)
	recipients = append(recipients, out.Cc...)
	recipients = append(recipients, out.Bcc...)

	headers := [][2]string{
		{"From", out.From},
		{"Subject", out.Subject},
	}
	if strings.TrimSpace(out.InReplyTo) != "" {
		headers = append(headers, [2]string{"In-Reply-To", out.InReplyTo})
	}

	bodySample := out.Text
	if bodySample == "" {
		bodySample = out.HTML
	}
	if len(bodySample) > maxComposeHookBodySample {
		bodySample = bodySample[:maxComposeHookBodySample]
	}

	hookReq := plugingo.HookRequest{
		Stage:        composeBeforeSendStage,
		Domain:       domain,
		EnvelopeFrom: out.From,
		Recipients:   recipients,
		ClientAddr:   c.ClientIP(),
		SASLUser:     session.Address,
		Headers:      headers,
		BodySample:   bodySample,
		Metadata: map[string]any{
			"tenant_id":        session.TenantID,
			"mailbox_id":       session.MailboxID,
			"subject":          out.Subject,
			"has_attachments":  len(out.Attachments) > 0,
			"attachment_count": len(out.Attachments),
		},
	}

	hookCtx, cancel := context.WithTimeout(c.Request.Context(), 2500*time.Millisecond)
	defer cancel()

	verdict, err := h.HookInvoker.InvokeHook(hookCtx, composeBeforeSendStage, hookReq)
	if err != nil {
		// Fail-open on transport/host error.
		return true
	}

	action := strings.ToLower(strings.TrimSpace(verdict.Action))
	if action == "reject" || action == "defer" {
		errBody := gin.H{
			"code":    "COMPOSE_HOOK_REJECTED",
			"message": "error.COMPOSE_HOOK_REJECTED",
		}
		if reason := strings.TrimSpace(verdict.Reason); reason != "" {
			errBody["reason"] = reason
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": errBody})
		return false
	}

	applyComposeHookHeaders(out, verdict.AddHeaders, verdict.SetHeaders)
	return true
}

func applyComposeHookHeaders(out *webmail.Outgoing, addHeaders, setHeaders [][2]string) {
	if out == nil {
		return
	}
	sanitizeKey := func(k string) string {
		k = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(k, "\r", ""), "\n", ""))
		if k == "" || strings.ContainsAny(k, ":\x00") {
			return ""
		}
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "arc-") || strings.HasPrefix(lower, "x-urmail-") {
			return ""
		}
		switch lower {
		case "date", "from", "sender", "to", "cc", "bcc", "subject", "message-id",
			"in-reply-to", "references", "mime-version", "content-type",
			"content-transfer-encoding", "reply-to", "return-path",
			"dkim-signature", "authentication-results", "received":
			return ""
		}
		return k
	}
	sanitizeVal := func(v string) string {
		return strings.ReplaceAll(strings.ReplaceAll(v, "\r", ""), "\n", "")
	}

	for _, kv := range addHeaders {
		k := sanitizeKey(kv[0])
		if k == "" {
			continue
		}
		out.ExtraHeaders = append(out.ExtraHeaders, [2]string{k, sanitizeVal(kv[1])})
	}
	for _, kv := range setHeaders {
		k := sanitizeKey(kv[0])
		if k == "" {
			continue
		}
		v := sanitizeVal(kv[1])
		replaced := false
		for i := range out.ExtraHeaders {
			if strings.EqualFold(out.ExtraHeaders[i][0], k) {
				out.ExtraHeaders[i][1] = v
				replaced = true
			}
		}
		if !replaced {
			out.ExtraHeaders = append(out.ExtraHeaders, [2]string{k, v})
		}
	}
}
