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
	"sync"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/mailspam"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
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
	guard      *breaker.HostGuard
	guardOnce  sync.Once
}

// hostGuard returns the client's breaker and stage-policy cache, building a
// default one for clients constructed without NewPluginHookClient.
func (c *PluginHookClient) hostGuard() *breaker.HostGuard {
	c.guardOnce.Do(func() {
		if c.guard == nil {
			c.guard = breaker.NewHostGuard(breaker.Config{})
		}
	})
	return c.guard
}

// stageFailClosedReporter is implemented by invokers that can tell whether a
// stage must fail closed (defer) when the plugin host cannot be reached.
type stageFailClosedReporter interface {
	FailClosed(stage string) bool
}

// deferOnHostFailureReason is the SMTP temp-fail text used when a stage that
// the plugin host last reported as fail-closed cannot be evaluated.
const deferOnHostFailureReason = "451 4.7.1 Temporary plugin failure"

// NewPluginHookClient constructs a PluginHookClient with a 3500ms timeout.
func NewPluginHookClient(baseURL, secret string) *PluginHookClient {
	return &PluginHookClient{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		secret:     strings.TrimSpace(secret),
		httpClient: &http.Client{Timeout: hookClientTimeout},
		guard:      breaker.NewHostGuard(breaker.Config{}),
	}
}

// FailClosed reports whether the plugin host last said stage has an approved
// security_critical fail-closed hook. Stages never reported are fail-open.
func (c *PluginHookClient) FailClosed(stage string) bool {
	if c == nil {
		return false
	}
	return c.hostGuard().FailClosed(stage)
}

// newPluginHookClientFromEnv returns nil when URMAIL_PLUGIN_HOST_URL is unset.
func newPluginHookClientFromEnv() PluginHookInvoker {
	baseURL := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_HOST_URL"))
	if baseURL == "" {
		return nil
	}
	// Milters only ever hold the hook secret (INTERNAL is the legacy fallback).
	return NewPluginHookClient(baseURL, pluginsecret.Hook(os.Getenv, nil))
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
	guard := c.hostGuard()
	// One breaker per stage: failures of one stage never lock the milter out of
	// the others (in particular not out of fail-closed SMTP stages).
	brk := guard.BreakerFor(stage)
	if !brk.Allow() {
		return out, fmt.Errorf("hook %s: %w", stage, breaker.ErrOpen)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		brk.Forget()
		return out, fmt.Errorf("build hook request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.secret != "" {
		httpReq.Header.Set("X-Internal-Secret", c.secret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", c.secret)
	}
	resp, err := c.httpClient.Do(httpReq) //nolint:gosec // G704: baseURL is operator-configured URMAIL_PLUGIN_HOST_URL.
	if err != nil {
		brk.ReportError(err)
		return out, fmt.Errorf("post hook %s: %w", stage, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxHookResponseBytes))
	if err != nil {
		brk.ReportError(err)
		return out, fmt.Errorf("read hook %s response: %w", stage, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Only 5xx counts against the host; a 4xx is the host refusing this one
		// request and must not be usable to trip the breaker.
		brk.ReportStatus(resp.StatusCode)
		return out, fmt.Errorf("hook %s returned status %d", stage, resp.StatusCode)
	}
	var parsed struct {
		plugingo.HookPipelineResponse
		FailClosedFlag *bool `json:"fail_closed"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		brk.Failure()
		return out, fmt.Errorf("decode hook %s response: %w", stage, err)
	}
	brk.Success()
	guard.Learn(stage, parsed.FailClosedFlag)
	return parsed.HookPipelineResponse, nil
}

// stagePolicyPath is the plugin host's read-only stage policy endpoint.
const stagePolicyPath = "/_internal/stage-policy"

// FetchStagePolicy reads the stages the plugin host protects with an approved
// security_critical fail-closed hook. It deliberately bypasses the per-stage
// breakers: it is a cheap read-only poll and its outcome says nothing about a
// particular hook stage.
func (c *PluginHookClient) FetchStagePolicy(ctx context.Context) ([]string, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("plugin hook client is not configured")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+stagePolicyPath, nil)
	if err != nil {
		return nil, fmt.Errorf("build stage policy request: %w", err)
	}
	if c.secret != "" {
		httpReq.Header.Set("X-Internal-Secret", c.secret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", c.secret)
	}
	resp, err := c.httpClient.Do(httpReq) //nolint:gosec // G704: baseURL is operator-configured URMAIL_PLUGIN_HOST_URL.
	if err != nil {
		return nil, fmt.Errorf("get stage policy: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHookResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read stage policy: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("stage policy returned status %d", resp.StatusCode)
	}
	var parsed struct {
		FailClosedStages *[]string `json:"fail_closed_stages"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode stage policy: %w", err)
	}
	if parsed.FailClosedStages == nil {
		// An answer without the member is not a snapshot (older host / wrong
		// service): never treat it as "nothing is fail-closed".
		return nil, fmt.Errorf("stage policy response has no fail_closed_stages")
	}
	return *parsed.FailClosedStages, nil
}

// StartStagePolicyRefresh loads the stage policy now and then every 60s until
// ctx ends, so a milter that has never completed a hook call (cold start, or
// the host being down) still knows which stages must defer. The last snapshot
// is kept while the host is unreachable and never expires; with no snapshot
// ever loaded unknown stages stay fail-open (a Warn is logged).
func (c *PluginHookClient) StartStagePolicyRefresh(ctx context.Context) {
	if c == nil || c.baseURL == "" {
		return
	}
	go breaker.RunStagePolicyRefresher(ctx, c.hostGuard().Policy, c.FetchStagePolicy, breaker.DefaultStagePolicyRefreshInterval, nil)
}

// startStagePolicyRefresh starts the refresh loop when hooks is a real client.
func startStagePolicyRefresh(ctx context.Context, hooks PluginHookInvoker) {
	if c, ok := hooks.(*PluginHookClient); ok {
		c.StartStagePolicyRefresh(ctx)
	}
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

	for _, stage := range []string{"smtp.inbound@1", "message.before_store@1", attachmentScanStage} {
		hookReq := buildHookRequest(stage, domain, workingReq)
		if stage == attachmentScanStage {
			// M4 inline 附件扫描：只有带附件的邮件才多一次宿主往返；扫描器看不到正文样本。
			hookReq.Attachments = extractHookAttachments(workingReq.Headers, workingReq.FullBody)
			if len(hookReq.Attachments) == 0 {
				continue
			}
			hookReq.BodySample = ""
		}
		hookResp, err := h.hooks.InvokeHook(ctx, stage, hookReq)
		if err != nil {
			// Decision D6: SMTP/storage stages fail closed (451 defer, the sender
			// retries and no mail is lost) when the plugin host last reported an
			// approved security_critical fail-closed hook at this stage; otherwise
			// (including stages never reported) they fail open.
			if fc, ok := h.hooks.(stageFailClosedReporter); ok && fc.FailClosed(stage) {
				fmt.Fprintf(os.Stderr, "urmail-milter: inbound hook %s failed (fail-closed, deferring): %v\n", stage, err)
				return mailspam.VerdictResponse{
					DeleteHeaders:  deleteHeaders,
					TempFail:       true,
					TempFailReason: deferOnHostFailureReason,
				}
			}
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
