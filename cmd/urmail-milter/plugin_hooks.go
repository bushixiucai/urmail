package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/mailspam"
)

const (
	hookClientTimeout      = 3500 * time.Millisecond
	maxHookBodySampleBytes = 64 << 10 // 64 KiB
	maxHookResponseBytes   = 1 << 20  // 1 MiB

	headerUrmailFolder = "X-Urmail-Folder"
	headerUrmailTags   = "X-Urmail-Tags"
)

// PluginHookInvoker invokes a plugin hook pipeline stage on urmail-plugin-host.
type PluginHookInvoker interface {
	InvokeHook(ctx context.Context, stage string, req plugingo.HookRequest) (plugingo.HookPipelineResponse, error)
}

// PluginHookClient calls urmail-plugin-host's internal hook pipeline endpoint.
type PluginHookClient struct {
	baseURL    string
	secret     string
	httpClient *http.Client
}

// NewPluginHookClient constructs a PluginHookClient with a 3500ms timeout.
func NewPluginHookClient(baseURL, secret string) *PluginHookClient {
	return &PluginHookClient{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		secret:     strings.TrimSpace(secret),
		httpClient: &http.Client{Timeout: hookClientTimeout},
	}
}

// newPluginHookClientFromEnv returns nil when URMAIL_PLUGIN_HOST_URL is unset.
func newPluginHookClientFromEnv() PluginHookInvoker {
	baseURL := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_HOST_URL"))
	if baseURL == "" {
		return nil
	}
	return NewPluginHookClient(baseURL, os.Getenv("URMAIL_PLUGIN_INTERNAL_SECRET"))
}

// InvokeHook sends POST <baseURL>/_internal/hooks/{stage} with X-Urmail-Internal-Secret.
func (c *PluginHookClient) InvokeHook(ctx context.Context, stage string, req plugingo.HookRequest) (plugingo.HookPipelineResponse, error) {
	var out plugingo.HookPipelineResponse
	if c == nil || c.baseURL == "" {
		return out, fmt.Errorf("plugin hook client is not configured")
	}
	if req.Stage == "" {
		req.Stage = stage
	}
	body, err := json.Marshal(req)
	if err != nil {
		return out, fmt.Errorf("marshal hook request: %w", err)
	}
	endpoint := c.baseURL + "/_internal/hooks/" + url.PathEscape(stage)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return out, fmt.Errorf("build hook request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.secret != "" {
		httpReq.Header.Set("X-Internal-Secret", c.secret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", c.secret)
	}
	resp, err := c.httpClient.Do(httpReq) //nolint:gosec // G704: baseURL is operator-configured URMAIL_PLUGIN_HOST_URL.
	if err != nil {
		return out, fmt.Errorf("post hook %s: %w", stage, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxHookResponseBytes))
	if err != nil {
		return out, fmt.Errorf("read hook %s response: %w", stage, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("hook %s returned status %d", stage, resp.StatusCode)
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return out, fmt.Errorf("decode hook %s response: %w", stage, err)
	}
	return out, nil
}

func buildHookRequest(stage, domain string, req mailspam.VerdictRequest) plugingo.HookRequest {
	headers := make([][2]string, 0, len(req.Headers))
	for _, h := range req.Headers {
		headers = append(headers, [2]string{h.Name, h.Value})
	}
	sample := req.BodySample
	if len(sample) == 0 && len(req.FullBody) > 0 {
		sample = req.FullBody
	}
	if len(sample) > maxHookBodySampleBytes {
		sample = sample[:maxHookBodySampleBytes]
	}
	return plugingo.HookRequest{
		Stage:        stage,
		Domain:       domain,
		EnvelopeFrom: req.EnvelopeFrom,
		Recipients:   append([]string(nil), req.Recipients...),
		ClientAddr:   req.ClientAddr,
		SASLUser:     req.SASLUser,
		Headers:      headers,
		BodySample:   string(sample),
	}
}

const (
	maxHeaderMutationCount = 32
	maxHeaderValueBytes    = 2048
)

func sanitizeHeaderValue(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.TrimSpace(v)
	if len(v) > maxHeaderValueBytes {
		v = v[:maxHeaderValueBytes]
	}
	return v
}

func isProtectedMailHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	if strings.HasPrefix(lower, "arc-") || strings.HasPrefix(lower, "x-urmail-") {
		return true
	}
	switch lower {
	case "from", "sender", "to", "cc", "bcc", "return-path", "date", "message-id",
		"dkim-signature", "authentication-results", "received",
		"mime-version", "content-type", "content-transfer-encoding":
		return true
	}
	return false
}

func sanitizeHeaderName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\r\n:\x00") {
		return ""
	}
	if isProtectedMailHeader(name) {
		return ""
	}
	return name
}

// applyHeaderMutations applies AddHeaders and SetHeaders to a copy of headers
// and returns the updated header slice, the headers to insert, and any existing
// header names that must be deleted for SetHeaders.
func applyHeaderMutations(headers []mailspam.Header, addHeaders, setHeaders [][2]string) ([]mailspam.Header, [][2]string, []string) {
	updated := append([]mailspam.Header(nil), headers...)
	var insertHeaders [][2]string
	var deleteHeaders []string
	seenDelete := make(map[string]struct{})

	for i, kv := range addHeaders {
		if i >= maxHeaderMutationCount {
			break
		}
		name := sanitizeHeaderName(kv[0])
		if name == "" {
			continue
		}
		val := sanitizeHeaderValue(kv[1])
		updated = append(updated, mailspam.Header{Name: name, Value: val})
		insertHeaders = append(insertHeaders, [2]string{name, val})
	}

	for i, kv := range setHeaders {
		if i >= maxHeaderMutationCount {
			break
		}
		name := sanitizeHeaderName(kv[0])
		if name == "" {
			continue
		}
		val := sanitizeHeaderValue(kv[1])
		existed := false
		filtered := make([]mailspam.Header, 0, len(updated)+1)
		for _, h := range updated {
			if strings.EqualFold(h.Name, name) {
				existed = true
				continue
			}
			filtered = append(filtered, h)
		}
		filtered = append(filtered, mailspam.Header{Name: name, Value: val})
		updated = filtered
		if existed {
			key := strings.ToLower(name)
			if _, ok := seenDelete[key]; !ok {
				seenDelete[key] = struct{}{}
				deleteHeaders = append(deleteHeaders, name)
			}
		}
		insertHeaders = append(insertHeaders, [2]string{name, val})
	}

	return updated, insertHeaders, deleteHeaders
}

type inboundHandler struct {
	hooks PluginHookInvoker
}

func (h *inboundHandler) Decide(ctx context.Context, req mailspam.VerdictRequest) mailspam.VerdictResponse {
	deleteHeaders := []string{headerUrmailFolder, headerUrmailTags}
	seenDelete := map[string]struct{}{
		strings.ToLower(headerUrmailFolder): {},
		strings.ToLower(headerUrmailTags):   {},
	}
	if req.PeerAddr != "" && !isTrustedMilterPeer(req.PeerAddr) {
		return mailspam.VerdictResponse{DeleteHeaders: deleteHeaders}
	}
	if h.hooks == nil {
		return mailspam.VerdictResponse{DeleteHeaders: deleteHeaders}
	}

	domain := inboundDomain(req)
	workingReq := req
	var insertHeaders [][2]string
	var folder string
	var tags []string
	var quarantined bool

	for _, stage := range []string{"smtp.inbound@1", "message.before_store@1"} {
		hookResp, err := h.hooks.InvokeHook(ctx, stage, buildHookRequest(stage, domain, workingReq))
		if err != nil {
			fmt.Fprintf(os.Stderr, "urmail-milter: inbound hook %s failed (fail-open): %v\n", stage, err)
			continue
		}
		switch strings.ToLower(strings.TrimSpace(hookResp.Action)) {
		case "defer":
			return mailspam.VerdictResponse{
				DeleteHeaders:  deleteHeaders,
				TempFail:       true,
				TempFailReason: hookResp.Reason,
			}
		case "reject":
			return mailspam.VerdictResponse{
				DeleteHeaders: deleteHeaders,
				Reject:        true,
				RejectReason:  hookResp.Reason,
			}
		case "quarantine":
			quarantined = true
		}

		updated, ins, dels := applyHeaderMutations(workingReq.Headers, hookResp.AddHeaders, hookResp.SetHeaders)
		workingReq.Headers = updated
		if len(dels) > 0 && len(insertHeaders) > 0 {
			delSet := make(map[string]struct{}, len(dels))
			for _, d := range dels {
				delSet[strings.ToLower(d)] = struct{}{}
			}
			deduped := insertHeaders[:0]
			for _, pair := range insertHeaders {
				if _, removed := delSet[strings.ToLower(pair[0])]; !removed {
					deduped = append(deduped, pair)
				}
			}
			insertHeaders = deduped
		}
		insertHeaders = append(insertHeaders, ins...)
		for _, d := range dels {
			key := strings.ToLower(d)
			if _, ok := seenDelete[key]; !ok {
				seenDelete[key] = struct{}{}
				deleteHeaders = append(deleteHeaders, d)
			}
		}
		if f := sanitizeHeaderValue(hookResp.Folder); f != "" {
			folder = f
		}
		for _, tag := range hookResp.Tags {
			if t := sanitizeHeaderValue(tag); t != "" {
				tags = append(tags, t)
			}
		}
	}

	if quarantined {
		insertHeaders = append(insertHeaders, [2]string{mailspam.HeaderNameSpam, "yes"})
	}
	if folder != "" {
		insertHeaders = append(insertHeaders, [2]string{headerUrmailFolder, folder})
	}
	if len(tags) > 0 {
		insertHeaders = append(insertHeaders, [2]string{headerUrmailTags, strings.Join(tags, ",")})
	}

	return mailspam.VerdictResponse{
		InsertHeaders: insertHeaders,
		DeleteHeaders: deleteHeaders,
	}
}

func inboundDomain(req mailspam.VerdictRequest) string {
	var uniqueDomain string
	for _, rcpt := range req.Recipients {
		if at := strings.LastIndex(rcpt, "@"); at > 0 && at+1 < len(rcpt) {
			d := strings.ToLower(strings.TrimSpace(rcpt[at+1:]))
			if d == "" {
				continue
			}
			if uniqueDomain == "" {
				uniqueDomain = d
			} else if uniqueDomain != d {
				// Multi-domain envelope: do not attribute to a single recipient's domain
				// so domain-scoped plugins cannot inspect/reject cross-domain recipients.
				return ""
			}
		}
	}
	if uniqueDomain != "" {
		return uniqueDomain
	}
	if at := strings.LastIndex(req.EnvelopeFrom, "@"); at > 0 && at+1 < len(req.EnvelopeFrom) {
		return strings.ToLower(strings.TrimSpace(req.EnvelopeFrom[at+1:]))
	}
	return ""
}
