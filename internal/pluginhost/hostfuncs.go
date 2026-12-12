// Package pluginhost implements the Extism/wazero WASM plugin host runtime,
// host functions, HTTP/event/action server, tick scheduler, and PG watcher.
package pluginhost

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	extism "github.com/extism/go-sdk"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

const (
	defaultMaxResponseBytes int64  = 4 << 20 // 4 MiB
	defaultMaxRandomBytes   uint64 = 1 << 20 // 1 MiB
	defaultOutboundTimeout         = 15 * time.Second
	defaultGatewayTimeout          = 15 * time.Second
	secretKVKeyPrefix              = "secret:"
	secretKVEnvelopePrefix         = "urmail:kvenc:v1:" //nolint:gosec // KV envelope format prefix, not a secret
)

// TokenProvider supplies an OAuth Bearer token for a plugin's host_api_call requests.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// StaticTokenProvider returns a fixed Bearer token (useful for tests).
type StaticTokenProvider struct {
	AccessToken string
}

// Token returns the configured static token.
func (s StaticTokenProvider) Token(context.Context) (string, error) {
	if s.AccessToken == "" {
		return "", errors.New("pluginhost: empty static token")
	}
	return s.AccessToken, nil
}

// OAuthTokenManager exchanges plugin client_credentials with urmail-gateway
// and caches the resulting access token until shortly before expiration.
type OAuthTokenManager struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	HTTPClient   *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// Token returns a valid cached access token or fetches a new one.
func (m *OAuthTokenManager) Token(ctx context.Context) (string, error) {
	if m == nil {
		return "", errors.New("pluginhost: nil oauth token manager")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.token != "" && time.Now().Add(30*time.Second).Before(m.expiresAt) {
		return m.token, nil
	}
	if m.TokenURL == "" || m.ClientID == "" || m.ClientSecret == "" {
		return "", errors.New("pluginhost: incomplete oauth client credentials")
	}

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", m.ClientID)
	form.Set("client_secret", m.ClientSecret)
	form.Set("tenant_id", "1")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("pluginhost: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := m.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultGatewayTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("pluginhost: fetch oauth token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("pluginhost: read token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 256 {
			snippet = snippet[:256]
		}
		if snippet != "" {
			return "", fmt.Errorf("pluginhost: token endpoint returned HTTP %d: %s", resp.StatusCode, snippet)
		}
		return "", fmt.Errorf("pluginhost: token endpoint returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("pluginhost: decode token response: %w", err)
	}
	if parsed.AccessToken == "" {
		return "", errors.New("pluginhost: empty access_token in response")
	}
	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	m.token = parsed.AccessToken
	m.expiresAt = time.Now().Add(ttl)
	return m.token, nil
}

// KVStore is an optional direct KV backend (used when not proxying through gateway).
type KVStore interface {
	Get(ctx context.Context, pluginID, key string) (val []byte, found bool, err error)
	Put(ctx context.Context, pluginID, key string, val []byte, ttlSeconds int64) error
	Delete(ctx context.Context, pluginID, key string) error
	List(ctx context.Context, pluginID, prefix string, limit int) ([]string, error)
}

// HostEnv holds per-plugin dependencies exposed to WASM host functions.
type HostEnv struct {
	PluginID                 string
	GatewayURL               string
	TokenProvider            TokenProvider
	ApprovedHosts            []string
	ApprovedHostCapabilities []string
	ExplicitAllowedOrigins   []string
	ExtraMailPorts           []int
	ProxyURL                 string
	AllowHTTP                bool // For testing only; production requires HTTPS
	SSRFGuard                *ssrf.Guard
	GatewayClient            *http.Client
	OutboundClient           *http.Client
	MailDialContext          func(ctx context.Context, network, addr string) (net.Conn, error)
	MailTLSConfig            *tls.Config
	// allowPlaintextMailForTest lets in-package tests drive mock IMAP/SMTP
	// servers over net.Pipe with tls_mode "plain". It is honored only together
	// with MailDialContext and is unreachable from production configuration.
	allowPlaintextMailForTest bool
	KVStore                   KVStore
	KVSecretKey               []byte
	MaxResponseBytes          int64
	Logger                    *slog.Logger
	// HostCalls 是 host_call 的能力处理器注册表；nil 时使用进程级默认注册表。
	HostCalls *HostCapabilityRegistry
	// CallContextSecret 用于对转发到网关的 host_call 附带签名调用上下文（EX-31，复用 control 密钥）。
	CallContextSecret []byte
	// Inflight 是每应用并发在途上限（host_call / broker / 事件广播共用）；nil 表示不限制。
	Inflight *InflightLimiter

	transportMu       sync.Mutex
	outboundTransport *http.Transport
	explicitTransport *http.Transport
	gatewayTransport  *http.Transport
}

type syncHookContextKey struct{}

// WithSyncHookContext marks ctx as executing inside a synchronous hook/filter/action.
func WithSyncHookContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, syncHookContextKey{}, true)
}

// IsSyncHookContext reports whether ctx is executing inside a synchronous hook/filter/action.
func IsSyncHookContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(syncHookContextKey{}).(bool)
	return v
}

// HasHostCapability reports whether the given host capability is approved
// for this plugin environment.
func (e *HostEnv) HasHostCapability(capability string) bool {
	if e == nil || capability == "" {
		return false
	}
	for _, c := range e.ApprovedHostCapabilities {
		if c == capability {
			return true
		}
	}
	return false
}

func (e *HostEnv) hostCapabilityDeniedError(capability string) string {
	return fmt.Sprintf("%s: %s", ErrHostCapabilityDenied.Error(), capability)
}

func (e *HostEnv) maxRespBytes() int64 {
	if e.MaxResponseBytes > 0 {
		return e.MaxResponseBytes
	}
	return defaultMaxResponseBytes
}

func (e *HostEnv) logger() *slog.Logger {
	if e.Logger != nil {
		return e.Logger
	}
	return slog.Default()
}

func (e *HostEnv) gatewayClient() *http.Client {
	if e.GatewayClient != nil {
		return e.GatewayClient
	}
	if strings.HasPrefix(e.GatewayURL, "unix://") {
		e.transportMu.Lock()
		tr := e.gatewayTransport
		if tr == nil {
			sockPath := strings.TrimPrefix(e.GatewayURL, "unix://")
			tr = &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				},
				MaxIdleConns:    16,
				IdleConnTimeout: 60 * time.Second,
			}
			e.gatewayTransport = tr
		}
		e.transportMu.Unlock()
		return &http.Client{
			Timeout:   defaultGatewayTimeout,
			Transport: tr,
		}
	}
	return newGatewayHTTPClient(e.GatewayURL, defaultGatewayTimeout)
}

func newGatewayHTTPClient(gatewayURL string, timeout time.Duration) *http.Client {
	if strings.HasPrefix(gatewayURL, "unix://") {
		sockPath := strings.TrimPrefix(gatewayURL, "unix://")
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				},
			},
		}
	}
	return &http.Client{Timeout: timeout}
}

func (e *HostEnv) outboundClient(timeout time.Duration) (*http.Client, error) {
	if e.OutboundClient != nil {
		return e.OutboundClient, nil
	}
	if timeout <= 0 {
		timeout = defaultOutboundTimeout
	}
	transport, err := e.getOutboundTransport()
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func (e *HostEnv) getOutboundTransport() (*http.Transport, error) {
	e.transportMu.Lock()
	defer e.transportMu.Unlock()
	if e.outboundTransport != nil {
		return e.outboundTransport, nil
	}

	guard := e.SSRFGuard
	if guard == nil {
		guard = &ssrf.Guard{AllowHTTP: e.AllowHTTP}
	} else {
		// Copy guard and ensure AllowHosts never bypasses private IP checks.
		cp := *guard
		cp.AllowHosts = nil
		if e.AllowHTTP {
			cp.AllowHTTP = true
		}
		guard = &cp
	}

	transport := &http.Transport{
		DialContext:           guard.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if e.ProxyURL != "" {
		proxyParsed, err := url.Parse(e.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy URL: %w", err)
		}
		transport.Proxy = http.ProxyURL(proxyParsed)
	}
	e.outboundTransport = transport
	return transport, nil
}

// BuildHostFunctions constructs the extism:host/user host functions bound to env.
func BuildHostFunctions(env *HostEnv) []extism.HostFunction {
	return []extism.HostFunction{
		newJSONHostFunc("host_api_call", func(ctx context.Context, raw []byte) any {
			return env.handleHostAPICall(ctx, raw)
		}),
		newJSONHostFunc("http_request", func(ctx context.Context, raw []byte) any {
			return env.handleOutboundHTTP(ctx, raw)
		}),
		newJSONHostFunc("kv_get", func(ctx context.Context, raw []byte) any {
			return env.handleKVGet(ctx, raw)
		}),
		newJSONHostFunc("kv_put", func(ctx context.Context, raw []byte) any {
			return env.handleKVPut(ctx, raw)
		}),
		newJSONHostFunc("kv_delete", func(ctx context.Context, raw []byte) any {
			return env.handleKVDelete(ctx, raw)
		}),
		newJSONHostFunc("kv_list", func(ctx context.Context, raw []byte) any {
			return env.handleKVList(ctx, raw)
		}),
		newJSONHostFunc("mail_imap_op", func(ctx context.Context, raw []byte) any {
			return env.handleMailIMAPOp(ctx, raw)
		}),
		newJSONHostFunc("mail_smtp_send", func(ctx context.Context, raw []byte) any {
			return env.handleMailSMTPSend(ctx, raw)
		}),
		// ABI 3.1.0：通用宿主入口，后续宿主能力一律经它，不再新增导出函数。
		newJSONHostFunc("host_call", func(ctx context.Context, raw []byte) any {
			return env.handleHostCall(ctx, raw)
		}),
		extism.NewHostFunctionWithStack(
			"log",
			func(_ context.Context, p *extism.CurrentPlugin, stack []uint64) {
				raw, err := p.ReadBytes(stack[0])
				if err != nil {
					return
				}
				var req plugingo.LogRequest
				if err := json.Unmarshal(raw, &req); err != nil {
					return
				}
				env.emitLog(req)
			},
			[]extism.ValueType{extism.ValueTypePTR},
			nil,
		),
		extism.NewHostFunctionWithStack(
			"now_unix",
			func(_ context.Context, _ *extism.CurrentPlugin, stack []uint64) {
				stack[0] = uint64(time.Now().Unix()) //nolint:gosec // Unix timestamp is non-negative
			},
			nil,
			[]extism.ValueType{extism.ValueTypeI64},
		),
		extism.NewHostFunctionWithStack(
			"random_bytes",
			func(_ context.Context, p *extism.CurrentPlugin, stack []uint64) {
				n := stack[0]
				if n == 0 || n > defaultMaxRandomBytes {
					stack[0] = 0
					return
				}
				buf := make([]byte, n)
				if _, err := rand.Read(buf); err != nil {
					stack[0] = 0
					return
				}
				offs, err := p.WriteBytes(buf)
				if err != nil {
					stack[0] = 0
					return
				}
				stack[0] = offs
			},
			[]extism.ValueType{extism.ValueTypeI64},
			[]extism.ValueType{extism.ValueTypePTR},
		),
	}
}

func newJSONHostFunc(name string, fn func(ctx context.Context, raw []byte) any) extism.HostFunction {
	return extism.NewHostFunctionWithStack(
		name,
		func(ctx context.Context, p *extism.CurrentPlugin, stack []uint64) {
			raw, err := p.ReadBytes(stack[0])
			if err != nil {
				stack[0] = writeJSONResult(p, map[string]string{"error": err.Error()})
				return
			}
			res := fn(ctx, raw)
			stack[0] = writeJSONResult(p, res)
		},
		[]extism.ValueType{extism.ValueTypePTR},
		[]extism.ValueType{extism.ValueTypePTR},
	)
}

func writeJSONResult(p *extism.CurrentPlugin, v any) uint64 {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte(`{"error":"marshal host response failed"}`)
	}
	offs, err := p.WriteBytes(b)
	if err != nil {
		return 0
	}
	return offs
}

const maxHostRequestBodyBytes = 8 * 1024 * 1024

func isAllowedHostAPICallHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "content-type", "accept", "idempotency-key", "if-none-match":
		return true
	default:
		return false
	}
}

func (e *HostEnv) handleHostAPICall(ctx context.Context, raw []byte) plugingo.HostAPICallResponse {
	if !e.HasHostCapability("core:api@1") {
		return plugingo.HostAPICallResponse{Error: e.hostCapabilityDeniedError("core:api@1")}
	}
	var req plugingo.HostAPICallRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.HostAPICallResponse{Error: "invalid request JSON: " + err.Error()}
	}
	if _, guarded := aiProviderCallFrom(ctx); guarded &&
		(req.Method != http.MethodGet || req.Path != "/api/plugin/v1/self/config" || req.BodyB64 != "") {
		return plugingo.HostAPICallResponse{Error: "host API operation unavailable during an AI task"}
	}
	// /api/plugin/v1/call 只能经 host_call 访问：它会附带核心签名的调用上下文并走并发在途上限，
	// 应用不得经 host_api_call 绕过（EX-31 / EX-32）。
	// 同时检查「按原样发送的路径」与「网关解码后实际路由的路径」：`/api/plugin/v1/%63all` 这类
	// 百分号编码写法会被网关解码成 /call，不能凭字面比较放行。
	if cleaned, nErr := normalizePluginAPIPath(req.Path); nErr == nil {
		pathOnly, _, _ := strings.Cut(cleaned, "?")
		if pathOnly == gatewayCallPath || decodedPluginAPIPath(pathOnly) == gatewayCallPath {
			return plugingo.HostAPICallResponse{Error: "host_api_call cannot target " + gatewayCallPath + "; use host_call"}
		}
	}
	return e.doGatewayAPICall(ctx, req)
}

func (e *HostEnv) doGatewayAPICall(ctx context.Context, req plugingo.HostAPICallRequest) plugingo.HostAPICallResponse {
	return e.gatewayAPICall(ctx, req, nil, 0)
}

// gatewayAPICall 是 host_api_call 与 host_call 转发共用的网关客户端路径。
// coreHeaders 是核心附加的请求头（如签名调用上下文，应用不可指定）；maxResp > 0 时覆盖默认响应上限。
func (e *HostEnv) gatewayAPICall(ctx context.Context, req plugingo.HostAPICallRequest, coreHeaders map[string]string, maxResp int64) plugingo.HostAPICallResponse {
	if e.GatewayURL == "" {
		return plugingo.HostAPICallResponse{Error: "gateway URL not configured"}
	}
	if e.TokenProvider == nil {
		return plugingo.HostAPICallResponse{Error: "oauth token provider not configured"}
	}

	cleanPath, err := normalizePluginAPIPath(req.Path)
	if err != nil {
		return plugingo.HostAPICallResponse{Error: err.Error()}
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	if IsSyncHookContext(ctx) && method == http.MethodPost {
		pathOnly, _, _ := strings.Cut(cleanPath, "?")
		if strings.HasSuffix(pathOnly, "/send") && strings.Contains(pathOnly, "/mail/") {
			return plugingo.HostAPICallResponse{Error: "re-entrant mail send is not allowed inside synchronous hooks"}
		}
	}

	var bodyBytes []byte
	if req.BodyB64 != "" {
		if len(req.BodyB64) > base64.StdEncoding.EncodedLen(maxHostRequestBodyBytes)+4 {
			return plugingo.HostAPICallResponse{Error: "request body_b64 exceeds maximum allowed size"}
		}
		bodyBytes, err = base64.StdEncoding.DecodeString(req.BodyB64)
		if err != nil {
			return plugingo.HostAPICallResponse{Error: "invalid body_b64: " + err.Error()}
		}
		if len(bodyBytes) > maxHostRequestBodyBytes {
			return plugingo.HostAPICallResponse{Error: "request body exceeds maximum allowed size"}
		}
	}

	token, err := e.TokenProvider.Token(ctx)
	if err != nil {
		return plugingo.HostAPICallResponse{Error: "acquire oauth token: " + err.Error()}
	}

	baseURL := e.GatewayURL
	if strings.HasPrefix(baseURL, "unix://") {
		baseURL = "http://gateway"
	}
	targetURL := strings.TrimRight(baseURL, "/") + cleanPath
	httpReq, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return plugingo.HostAPICallResponse{Error: "build gateway request: " + err.Error()}
	}
	for k, v := range req.Headers {
		if !isAllowedHostAPICallHeader(k) {
			continue
		}
		httpReq.Header.Set(k, v)
	}
	for k, v := range coreHeaders {
		httpReq.Header.Set(k, v)
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("X-Plugin-ID", e.PluginID)

	resp, err := e.gatewayClient().Do(httpReq)
	if err != nil {
		return plugingo.HostAPICallResponse{Error: "gateway request failed: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	respLimit := e.maxRespBytes()
	if maxResp > 0 {
		respLimit = maxResp
	}
	respBody, err := readCapped(resp.Body, respLimit)
	if err != nil {
		return plugingo.HostAPICallResponse{Status: resp.StatusCode, Error: err.Error()}
	}

	headers := flattenHeaders(resp.Header)
	return plugingo.HostAPICallResponse{
		Status:  resp.StatusCode,
		Headers: headers,
		BodyB64: base64.StdEncoding.EncodeToString(respBody),
	}
}

// decodedPluginAPIPath 返回网关解码并清理后实际路由的路径；解码失败时原样返回（调用方另行拒绝）。
func decodedPluginAPIPath(p string) string {
	if d, err := url.PathUnescape(p); err == nil {
		p = d
	}
	return path.Clean("/" + strings.TrimLeft(p, "/"))
}

func normalizePluginAPIPath(rawPath string) (string, error) {
	if rawPath == "" {
		return "", errors.New("empty path")
	}
	if strings.Contains(rawPath, "://") {
		return "", errors.New("absolute URLs are not allowed in host_api_call")
	}
	pathPart, queryPart, hasQuery := strings.Cut(rawPath, "?")
	if strings.Contains(pathPart, "..") {
		return "", errors.New("path traversal is not allowed")
	}
	cleaned := path.Clean("/" + strings.TrimLeft(pathPart, "/"))
	if !strings.HasPrefix(cleaned, "/api/plugin/v1/") && cleaned != "/api/plugin/v1" {
		cleaned = "/api/plugin/v1" + cleaned
	}
	if !strings.HasPrefix(cleaned, "/api/plugin/v1") {
		return "", errors.New("host_api_call path must target /api/plugin/v1")
	}
	if cleaned == "/api/plugin/v1/_host" || strings.HasPrefix(cleaned, "/api/plugin/v1/_host/") {
		return "", errors.New("host_api_call path cannot target /api/plugin/v1/_host")
	}
	// 百分号编码绕过：网关会先解码再路由，所以对解码后的路径重复同样的限制。
	cleanedPath, _, _ := strings.Cut(cleaned, "?")
	decoded, err := url.PathUnescape(cleanedPath)
	if err != nil {
		return "", errors.New("invalid percent-encoding in path")
	}
	if strings.ContainsAny(decoded, "\x00\\") || strings.Contains(decoded, "..") {
		return "", errors.New("path traversal is not allowed")
	}
	if d := decodedPluginAPIPath(cleanedPath); !strings.HasPrefix(d, "/api/plugin/v1") ||
		d == "/api/plugin/v1/_host" || strings.HasPrefix(d, "/api/plugin/v1/_host/") {
		return "", errors.New("host_api_call path cannot target /api/plugin/v1/_host")
	}
	if hasQuery {
		return cleaned + "?" + queryPart, nil
	}
	return cleaned, nil
}

func (e *HostEnv) handleOutboundHTTP(ctx context.Context, raw []byte) plugingo.OutboundHTTPResponse {
	if !e.HasHostCapability("net:http@1") {
		return plugingo.OutboundHTTPResponse{Error: e.hostCapabilityDeniedError("net:http@1")}
	}
	var req plugingo.OutboundHTTPRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.OutboundHTTPResponse{Error: "invalid request JSON: " + err.Error()}
	}

	parsed, err := url.Parse(req.URL)
	if err != nil || parsed.Hostname() == "" {
		return plugingo.OutboundHTTPResponse{Error: "invalid URL"}
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}

	if isHardDeniedHostOrPort(host, port) {
		return plugingo.OutboundHTTPResponse{Error: fmt.Sprintf("target %s:%s is forbidden", host, port)}
	}

	reqOrigin, originValid := normalizeOrigin(req.URL)
	explicitAllowed := originValid && containsOrigin(reqOrigin, e.ExplicitAllowedOrigins)
	call, isAI := aiProviderCallFrom(ctx)
	if isAI && call.phase != "execute" {
		return plugingo.OutboundHTTPResponse{Error: "network unavailable during AI preflight or reconciliation"}
	}
	localAI := isAI && call.locality == "local"
	if localAI && !explicitAllowed {
		return plugingo.OutboundHTTPResponse{Error: "local AI requires an approved origin"}
	}
	if isAI && !localAI {
		// Cloud calls follow public egress rules, including DNS validation.
		explicitAllowed = false
	}

	if !explicitAllowed {
		if scheme != "https" && (!e.AllowHTTP || scheme != "http") {
			return plugingo.OutboundHTTPResponse{Error: fmt.Sprintf("URL scheme %q is not allowed", parsed.Scheme)}
		}
		if !isApprovedHost(host, e.ApprovedHosts) {
			return plugingo.OutboundHTTPResponse{Error: fmt.Sprintf("host %q is not in approved_hosts", host)}
		}
	}

	timeout := defaultOutboundTimeout
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
		if timeout > 60*time.Second {
			timeout = 60 * time.Second
		}
	}

	var (
		client *http.Client
		cErr   error
	)
	switch {
	case localAI:
		client = localAIClient(timeout)
		defer client.CloseIdleConnections()
	case explicitAllowed:
		client, cErr = e.explicitOriginClient(timeout)
	default:
		client, cErr = e.outboundClient(timeout)
	}
	if cErr != nil {
		return plugingo.OutboundHTTPResponse{Error: cErr.Error()}
	}

	// Validate URL against SSRF guard (checks DNS resolution against private/loopback/link-local IPs).
	// Keep active even when ProxyURL is set so proxy-configured hosts still enforce SSRF URL validation.
	if !explicitAllowed {
		guard := e.SSRFGuard
		if guard == nil {
			guard = &ssrf.Guard{AllowHTTP: e.AllowHTTP}
		} else {
			cp := *guard
			cp.AllowHosts = nil
			if e.AllowHTTP {
				cp.AllowHTTP = true
			}
			guard = &cp
		}
		if err := guard.ValidateURL(ctx, req.URL); err != nil {
			return plugingo.OutboundHTTPResponse{Error: err.Error()}
		}
	}

	var bodyBytes []byte
	if req.BodyB64 != "" {
		if len(req.BodyB64) > base64.StdEncoding.EncodedLen(maxHostRequestBodyBytes)+4 {
			return plugingo.OutboundHTTPResponse{Error: "request body_b64 exceeds maximum allowed size"}
		}
		bodyBytes, err = base64.StdEncoding.DecodeString(req.BodyB64)
		if err != nil {
			return plugingo.OutboundHTTPResponse{Error: "invalid body_b64: " + err.Error()}
		}
		if len(bodyBytes) > maxHostRequestBodyBytes {
			return plugingo.OutboundHTTPResponse{Error: "request body exceeds maximum allowed size"}
		}
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, method, req.URL, bytes.NewReader(bodyBytes))
	if err != nil {
		return plugingo.OutboundHTTPResponse{Error: "build http request: " + err.Error()}
	}
	for k, v := range req.Headers {
		if strings.EqualFold(k, "Host") {
			continue
		}
		httpReq.Header.Set(k, v)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return plugingo.OutboundHTTPResponse{Error: "http request failed: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := readCapped(resp.Body, e.maxRespBytes())
	if err != nil {
		return plugingo.OutboundHTTPResponse{Status: resp.StatusCode, Error: err.Error()}
	}

	return plugingo.OutboundHTTPResponse{
		Status:  resp.StatusCode,
		Headers: flattenHeaders(resp.Header),
		BodyB64: base64.StdEncoding.EncodeToString(respBody),
	}
}

// Local AI uses direct private-IP connections and declines redirects. The IP
// checked here is also the one the transport dials.
func localAIClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil || isHardDeniedHostOrPort(host, port) {
				return nil, errors.New("local AI target is forbidden")
			}
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(addresses) == 0 {
				return nil, errors.New("local AI target cannot be resolved")
			}
			for _, addr := range addresses {
				if isHardDeniedIP(addr.IP) || (!addr.IP.IsPrivate() && !addr.IP.IsLoopback()) {
					return nil, errors.New("local AI target must resolve to private addresses")
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func isApprovedHost(host string, approved []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, pattern := range approved {
		p := strings.ToLower(strings.TrimSpace(pattern))
		if p == "" {
			continue
		}
		if p == "*" || p == host {
			return true
		}
		if strings.HasPrefix(p, "*.") {
			suffix := p[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
	}
	return false
}

func containsOrigin(origin string, allowed []string) bool {
	for _, candidate := range allowed {
		if strings.EqualFold(strings.TrimSpace(candidate), origin) {
			return true
		}
	}
	return false
}

// hardDeniedInternalHosts are compose service names and platform-internal
// aliases that must never be reachable from a plugin, explicitly allowlisted or
// not. Names are matched case-insensitively against the bare host (trailing dot
// and ".<network>" style suffixes are normalised by hardDeniedHostKey).
var hardDeniedInternalHosts = map[string]struct{}{
	"metadata.google.internal": {}, "metadata.goog": {}, "metadata": {},
	"host.docker.internal": {}, "gateway.docker.internal": {}, "kubernetes.docker.internal": {},
	// compose.yaml services
	"pg": {}, "postgres": {}, "postgresql": {},
	"urmaild": {}, "urmail-gateway": {}, "urmail-plugin-host": {}, "urmail-agent": {},
	"urmail-signer": {}, "urmail-milter-inbound": {}, "urmail-spam": {}, "urmail-milter": {},
	"urmail-archive": {}, "urmail-readproxy": {}, "w3-readproxy": {},
	"dovecot": {}, "postfix": {}, "caddy": {},
	"prometheus": {}, "alertmanager": {}, "grafana": {}, "pushgateway": {}, "node-exporter": {},
	// legacy / alternate names
	"signer": {}, "milter": {}, "plugin-host": {}, "gateway": {},
}

// hardDeniedCorePorts are service ports that are denied for every target.
var hardDeniedCorePorts = map[int]struct{}{
	25: {}, 110: {}, 143: {}, 465: {}, 587: {}, 993: {}, 995: {}, 4190: {}, // MTA/MDA
	5432: {}, 8080: {}, 8081: {}, 12301: {}, 18082: {},
}

// hardDeniedInternalOnlyPorts are monitoring/control ports of the compose
// stack. They are denied only when the target looks internal (single-label
// name or private/loopback IP) so legitimate public services on e.g. :3000 or
// :9090 stay reachable.
var hardDeniedInternalOnlyPorts = map[int]struct{}{
	2019: {}, 3000: {}, 9090: {}, 9091: {}, 9093: {}, 9100: {}, 11339: {}, 12303: {},
}

func hardDeniedHostKey(host string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]")), ".")
	// "urmaild.urmail_default", "pg.urmail-plugins" ...: compose network suffixes.
	for _, suffix := range []string{".urmail_default", ".urmail-default", ".urmail-plugins", ".urmail_urmail-plugins"} {
		h = strings.TrimSuffix(h, suffix)
	}
	return h
}

func looksInternalHost(h string) bool {
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return !strings.Contains(h, ".") || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".local")
}

func isHardDeniedHostOrPort(host, port string) bool {
	h := hardDeniedHostKey(host)
	if _, ok := hardDeniedInternalHosts[h]; ok {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && isHardDeniedIP(ip) {
		return true
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 {
		return false
	}
	if _, ok := hardDeniedCorePorts[p]; ok {
		return true
	}
	if _, ok := hardDeniedInternalOnlyPorts[p]; ok && looksInternalHost(h) {
		return true
	}
	if (p >= 18100 && p <= 18199) || (p >= 19100 && p <= 19199) {
		return true
	}
	return false
}

func isHardDeniedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.Equal(net.ParseIP("100.100.100.200")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true
	}
	return ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()
}

func (e *HostEnv) explicitOriginClient(timeout time.Duration) (*http.Client, error) {
	if e.OutboundClient != nil {
		return e.OutboundClient, nil
	}
	if timeout <= 0 {
		timeout = defaultOutboundTimeout
	}
	transport, err := e.getExplicitTransport()
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func (e *HostEnv) getExplicitTransport() (*http.Transport, error) {
	e.transportMu.Lock()
	defer e.transportMu.Unlock()
	if e.explicitTransport != nil {
		return e.explicitTransport, nil
	}

	baseDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if isHardDeniedHostOrPort(host, port) {
				return nil, fmt.Errorf("ssrf: target %s:%s is forbidden", host, port)
			}
			if ip := net.ParseIP(host); ip != nil {
				if isHardDeniedIP(ip) {
					return nil, fmt.Errorf("ssrf: target IP %s is forbidden", ip.String())
				}
				return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("ssrf: failed to resolve host %s", host)
			}
			for _, ipAddr := range ips {
				if isHardDeniedIP(ipAddr.IP) {
					return nil, fmt.Errorf("ssrf: %s resolved to forbidden IP %s", host, ipAddr.IP.String())
				}
			}
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if e.ProxyURL != "" {
		proxyParsed, err := url.Parse(e.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy URL: %w", err)
		}
		transport.Proxy = http.ProxyURL(proxyParsed)
	}
	e.explicitTransport = transport
	return transport, nil
}

func isSecretKVRequest(key string, encrypted bool) bool {
	return encrypted || strings.HasPrefix(key, secretKVKeyPrefix)
}

func (e *HostEnv) deriveSecretKVKey() ([]byte, error) {
	var master []byte
	if len(e.KVSecretKey) > 0 {
		master = e.KVSecretKey
	} else {
		for _, envName := range []string{
			"URMAIL_PLUGIN_KV_KEY",
			"URMAIL_PLUGIN_CONFIG_PEPPER",
			"URMAIL_API_KEY_PEPPER",
			"URMAIL_PRINCIPAL_SECRET",
			"URMAIL_PLUGIN_INTERNAL_SECRET",
		} {
			if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
				master = []byte(v)
				break
			}
		}
	}
	if len(master) == 0 {
		return nil, errors.New("pluginhost: secret kv master key not configured")
	}
	mac := hmac.New(sha256.New, master)
	_, _ = mac.Write([]byte("urmail-plugin-kv-v1\x00"))
	_, _ = mac.Write([]byte(e.PluginID))
	return mac.Sum(nil), nil
}

func (e *HostEnv) encryptKVValue(key string, plaintext []byte) ([]byte, error) {
	derivedKey, err := e.deriveSecretKVKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derivedKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("pluginhost: generate kv nonce: %w", err)
	}
	aad := []byte(e.PluginID + "\x00" + key)
	combined := gcm.Seal(append([]byte(nil), nonce...), nonce, plaintext, aad)
	return []byte(secretKVEnvelopePrefix + base64.StdEncoding.EncodeToString(combined)), nil
}

func (e *HostEnv) decryptKVValue(key string, stored []byte) ([]byte, error) {
	if !bytes.HasPrefix(stored, []byte(secretKVEnvelopePrefix)) {
		return stored, nil
	}
	derivedKey, err := e.deriveSecretKVKey()
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(string(bytes.TrimPrefix(stored, []byte(secretKVEnvelopePrefix))))
	if err != nil {
		return nil, fmt.Errorf("pluginhost: decode encrypted kv value: %w", err)
	}
	block, err := aes.NewCipher(derivedKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return nil, errors.New("pluginhost: encrypted kv value too short")
	}
	aad := []byte(e.PluginID + "\x00" + key)
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], aad)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: decrypt kv value: %w", err)
	}
	return pt, nil
}

func (e *HostEnv) handleKVGet(ctx context.Context, raw []byte) plugingo.KVGetResponse {
	if !e.HasHostCapability("core:kv@1") {
		return plugingo.KVGetResponse{Error: e.hostCapabilityDeniedError("core:kv@1")}
	}
	var req struct {
		plugingo.KVGetRequest
		Encrypted bool `json:"encrypted,omitempty"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.KVGetResponse{Error: "invalid request JSON: " + err.Error()}
	}
	if req.Key == "" {
		return plugingo.KVGetResponse{Error: "empty key"}
	}
	if e.KVStore != nil {
		val, found, err := e.KVStore.Get(ctx, e.PluginID, req.Key)
		if err != nil {
			return plugingo.KVGetResponse{Error: err.Error()}
		}
		if !found {
			return plugingo.KVGetResponse{Found: false}
		}
		if bytes.HasPrefix(val, []byte(secretKVEnvelopePrefix)) {
			val, err = e.decryptKVValue(req.Key, val)
			if err != nil {
				return plugingo.KVGetResponse{Error: err.Error()}
			}
		}
		return plugingo.KVGetResponse{
			Found:    true,
			ValueB64: base64.StdEncoding.EncodeToString(val),
		}
	}

	apiResp := e.callKVAPI(ctx, http.MethodGet, "/api/plugin/v1/kv/"+url.PathEscape(req.Key), nil)
	if apiResp.Error != "" {
		return plugingo.KVGetResponse{Error: apiResp.Error}
	}
	if apiResp.Status == http.StatusNotFound {
		return plugingo.KVGetResponse{Found: false}
	}
	if apiResp.Status < 200 || apiResp.Status >= 300 {
		return plugingo.KVGetResponse{Error: fmt.Sprintf("kv_get returned HTTP %d", apiResp.Status)}
	}
	var out plugingo.KVGetResponse
	if err := decodeB64JSON(apiResp.BodyB64, &out); err != nil {
		return plugingo.KVGetResponse{Error: err.Error()}
	}
	if out.Error == "" {
		out.Found = true
		if out.ValueB64 != "" {
			rawVal, err := base64.StdEncoding.DecodeString(out.ValueB64)
			if err != nil {
				return plugingo.KVGetResponse{Error: "invalid value_b64 from kv store: " + err.Error()}
			}
			if bytes.HasPrefix(rawVal, []byte(secretKVEnvelopePrefix)) {
				pt, err := e.decryptKVValue(req.Key, rawVal)
				if err != nil {
					return plugingo.KVGetResponse{Error: err.Error()}
				}
				out.ValueB64 = base64.StdEncoding.EncodeToString(pt)
			}
		}
	}
	return out
}

func (e *HostEnv) handleKVPut(ctx context.Context, raw []byte) plugingo.KVPutResponse {
	if !e.HasHostCapability("core:kv@1") {
		return plugingo.KVPutResponse{Error: e.hostCapabilityDeniedError("core:kv@1")}
	}
	var req struct {
		plugingo.KVPutRequest
		Encrypted bool `json:"encrypted,omitempty"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.KVPutResponse{Error: "invalid request JSON: " + err.Error()}
	}
	if req.Key == "" {
		return plugingo.KVPutResponse{Error: "empty key"}
	}
	val, err := base64.StdEncoding.DecodeString(req.ValueB64)
	if err != nil {
		return plugingo.KVPutResponse{Error: "invalid value_b64: " + err.Error()}
	}
	if isSecretKVRequest(req.Key, req.Encrypted) {
		val, err = e.encryptKVValue(req.Key, val)
		if err != nil {
			return plugingo.KVPutResponse{Error: err.Error()}
		}
	}
	if e.KVStore != nil {
		if err := e.KVStore.Put(ctx, e.PluginID, req.Key, val, req.TTLSeconds); err != nil {
			return plugingo.KVPutResponse{Error: err.Error()}
		}
		return plugingo.KVPutResponse{OK: true}
	}

	payload, _ := json.Marshal(map[string]any{
		"value_b64":   base64.StdEncoding.EncodeToString(val),
		"ttl_seconds": req.TTLSeconds,
	})
	apiResp := e.callKVAPI(ctx, http.MethodPut, "/api/plugin/v1/kv/"+url.PathEscape(req.Key), payload)
	if apiResp.Error != "" {
		return plugingo.KVPutResponse{Error: apiResp.Error}
	}
	if apiResp.Status < 200 || apiResp.Status >= 300 {
		return plugingo.KVPutResponse{Error: fmt.Sprintf("kv_put returned HTTP %d", apiResp.Status)}
	}
	return plugingo.KVPutResponse{OK: true}
}

func (e *HostEnv) handleKVDelete(ctx context.Context, raw []byte) plugingo.KVDeleteResponse {
	if !e.HasHostCapability("core:kv@1") {
		return plugingo.KVDeleteResponse{Error: e.hostCapabilityDeniedError("core:kv@1")}
	}
	var req plugingo.KVDeleteRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.KVDeleteResponse{Error: "invalid request JSON: " + err.Error()}
	}
	if req.Key == "" {
		return plugingo.KVDeleteResponse{Error: "empty key"}
	}
	if e.KVStore != nil {
		if err := e.KVStore.Delete(ctx, e.PluginID, req.Key); err != nil {
			return plugingo.KVDeleteResponse{Error: err.Error()}
		}
		return plugingo.KVDeleteResponse{OK: true}
	}

	apiResp := e.callKVAPI(ctx, http.MethodDelete, "/api/plugin/v1/kv/"+url.PathEscape(req.Key), nil)
	if apiResp.Error != "" {
		return plugingo.KVDeleteResponse{Error: apiResp.Error}
	}
	if apiResp.Status < 200 || apiResp.Status >= 300 {
		return plugingo.KVDeleteResponse{Error: fmt.Sprintf("kv_delete returned HTTP %d", apiResp.Status)}
	}
	return plugingo.KVDeleteResponse{OK: true}
}

func (e *HostEnv) handleKVList(ctx context.Context, raw []byte) plugingo.KVListResponse {
	if !e.HasHostCapability("core:kv@1") {
		return plugingo.KVListResponse{Error: e.hostCapabilityDeniedError("core:kv@1")}
	}
	var req plugingo.KVListRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.KVListResponse{Error: "invalid request JSON: " + err.Error()}
	}
	if e.KVStore != nil {
		keys, err := e.KVStore.List(ctx, e.PluginID, req.Prefix, req.Limit)
		if err != nil {
			return plugingo.KVListResponse{Error: err.Error()}
		}
		return plugingo.KVListResponse{Keys: keys}
	}

	q := url.Values{}
	if req.Prefix != "" {
		q.Set("prefix", req.Prefix)
	}
	if req.Limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", req.Limit))
	}
	apiPath := "/api/plugin/v1/kv"
	if encoded := q.Encode(); encoded != "" {
		apiPath += "?" + encoded
	}
	apiResp := e.callKVAPI(ctx, http.MethodGet, apiPath, nil)
	if apiResp.Error != "" {
		return plugingo.KVListResponse{Error: apiResp.Error}
	}
	if apiResp.Status < 200 || apiResp.Status >= 300 {
		return plugingo.KVListResponse{Error: fmt.Sprintf("kv_list returned HTTP %d", apiResp.Status)}
	}
	var out plugingo.KVListResponse
	var rawWrap struct {
		Keys    []string `json:"keys"`
		Entries []struct {
			Key string `json:"key"`
		} `json:"entries"`
		Error string `json:"error"`
	}
	if err := decodeB64JSON(apiResp.BodyB64, &rawWrap); err != nil {
		return plugingo.KVListResponse{Error: err.Error()}
	}
	out.Error = rawWrap.Error
	if len(rawWrap.Keys) > 0 {
		out.Keys = rawWrap.Keys
	} else if len(rawWrap.Entries) > 0 {
		out.Keys = make([]string, 0, len(rawWrap.Entries))
		for _, ent := range rawWrap.Entries {
			out.Keys = append(out.Keys, ent.Key)
		}
	}
	return out
}

func (e *HostEnv) callKVAPI(ctx context.Context, method, apiPath string, body []byte) plugingo.HostAPICallResponse {
	req := plugingo.HostAPICallRequest{
		Method: method,
		Path:   apiPath,
	}
	if len(body) > 0 {
		req.Headers = map[string]string{"Content-Type": "application/json"}
		req.BodyB64 = base64.StdEncoding.EncodeToString(body)
	}
	return e.doGatewayAPICall(ctx, req)
}

const (
	maxLogMessageBytes = 4096
	maxLogFieldCount   = 16
	maxLogFieldValLen  = 1024
)

func (e *HostEnv) emitLog(req plugingo.LogRequest) {
	logger := e.logger().With("plugin_id", e.PluginID)
	msg := req.Message
	if len(msg) > maxLogMessageBytes {
		msg = msg[:maxLogMessageBytes] + "...[truncated]"
	}
	args := make([]any, 0, min(len(req.Fields), maxLogFieldCount)*2)
	count := 0
	for k, v := range req.Fields {
		if count >= maxLogFieldCount {
			break
		}
		if s, ok := v.(string); ok && len(s) > maxLogFieldValLen {
			v = s[:maxLogFieldValLen] + "...[truncated]"
		}
		args = append(args, k, v)
		count++
	}
	switch strings.ToLower(req.Level) {
	case "debug":
		logger.Debug(msg, args...)
	case "warn", "warning":
		logger.Warn(msg, args...)
	case "error":
		logger.Error(msg, args...)
	default:
		logger.Info(msg, args...)
	}
}

func readCapped(r io.Reader, limit int64) ([]byte, error) {
	lr := io.LimitReader(r, limit+1)
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response body exceeded limit of %d bytes", limit)
	}
	return b, nil
}

func flattenHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 {
			out[k] = strings.Join(vals, ", ")
		}
	}
	return out
}

func decodeB64JSON(b64 string, dst any) error {
	if b64 == "" {
		return errors.New("empty response body")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return fmt.Errorf("decode response body: %w", err)
	}
	return json.Unmarshal(raw, dst)
}
