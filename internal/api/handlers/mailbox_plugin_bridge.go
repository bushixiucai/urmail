package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

const (
	defaultBridgePluginHostURL = "http://127.0.0.1:18082"
	maxBridgeRequestBodyBytes  = 8 << 20
	maxBridgeResponseBodyBytes = 16 << 20
)

var pluginSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// PluginResolver abstracts plugin, domain-scope, and capability lookups for mailbox bridges.
type PluginResolver interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error)
	ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (domainID int64, domainName string, err error)
}

// MailboxPluginBridgeHandler serves generic mailbox-authenticated plugin RPC,
// capability routing, and OAuth callback redirects.
type MailboxPluginBridgeHandler struct {
	PlatformPool      *db.Pool
	PluginHostBaseURL string
	InternalSecret    string
	HTTPClient        *http.Client
	PluginResolver    PluginResolver
}

type pgPluginResolver struct {
	pool  *db.Pool
	store *plugin.PGStore
}

func (r *pgPluginResolver) ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error) {
	return r.store.ListPlugins(ctx)
}

func (r *pgPluginResolver) GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error) {
	return r.store.GetPlugin(ctx, pluginID)
}

func (r *pgPluginResolver) IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error) {
	return r.store.IsPluginAllowedForDomain(ctx, pluginID, domainID)
}

func (r *pgPluginResolver) ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error) {
	return r.store.ListCapabilityProviders(ctx, capability, domainID)
}

func (r *pgPluginResolver) ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (int64, string, error) {
	fallbackDomain := domainFromEmail(address)
	if r.pool == nil || r.pool.Pool == nil || mailboxID <= 0 {
		return 0, fallbackDomain, nil
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var domainID int64
	var domainName string
	err := r.pool.QueryRow(pctx,
		`SELECT COALESCE(m.domain_id, 0), COALESCE(d.fqdn, '')
		   FROM public.mailboxes m
		   LEFT JOIN public.domains d ON d.id = m.domain_id
		  WHERE m.id = $1`,
		mailboxID,
	).Scan(&domainID, &domainName)
	if err != nil {
		return 0, fallbackDomain, nil
	}
	if strings.TrimSpace(domainName) == "" {
		domainName = fallbackDomain
	}
	return domainID, strings.ToLower(strings.TrimSpace(domainName)), nil
}

func domainFromEmail(addr string) string {
	addr = strings.TrimSpace(addr)
	if idx := strings.LastIndex(addr, "@"); idx >= 0 && idx+1 < len(addr) {
		return strings.ToLower(strings.TrimSpace(addr[idx+1:]))
	}
	return ""
}

func (h *MailboxPluginBridgeHandler) resolver() PluginResolver {
	if h != nil && h.PluginResolver != nil {
		return h.PluginResolver
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgPluginResolver{
			pool:  h.PlatformPool,
			store: plugin.NewPGStore(h.PlatformPool.Pool),
		}
	}
	return nil
}

func (h *MailboxPluginBridgeHandler) httpClient() *http.Client {
	if h != nil && h.HTTPClient != nil {
		return h.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (h *MailboxPluginBridgeHandler) pluginHostBaseURL() string {
	if h != nil && strings.TrimSpace(h.PluginHostBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	}
	return defaultBridgePluginHostURL
}

// HandlePluginRPC proxies /api/v1/mailbox/plugins/:plugin_id/rpc/*path to the target plugin.
func (h *MailboxPluginBridgeHandler) HandlePluginRPC(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}
	res := h.resolver()
	if res == nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	rec, err := res.GetPlugin(c.Request.Context(), pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
		authError(c, http.StatusForbidden, "PLUGIN_DISABLED")
		return
	}

	domainID, domainName, err := res.ResolveMailboxDomain(c.Request.Context(), sess.MailboxID, sess.Address)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	allowed, err := res.IsPluginAllowedForDomain(c.Request.Context(), pluginID, domainID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if !allowed {
		authError(c, http.StatusForbidden, "PLUGIN_DOMAIN_FORBIDDEN")
		return
	}

	h.forwardToPlugin(c, pluginID, sess.TenantID, sess.MailboxID, domainName, sess.Address, c.Param("path"))
}

// HandleCapabilityRPC resolves a capability provider for the mailbox's domain and proxies the request.
func (h *MailboxPluginBridgeHandler) HandleCapabilityRPC(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	capability := strings.TrimSpace(c.Param("capability"))
	if capability == "" {
		authError(c, http.StatusBadRequest, "INVALID_CAPABILITY")
		return
	}
	res := h.resolver()
	if res == nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	domainID, domainName, err := res.ResolveMailboxDomain(c.Request.Context(), sess.MailboxID, sess.Address)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	providers, err := res.ListCapabilityProviders(c.Request.Context(), capability, domainID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	requestedProvider := strings.TrimSpace(c.Query("provider"))
	var target *plugin.CapabilityProviderRecord
	for i := range providers {
		prov := &providers[i]
		if !prov.Enabled {
			continue
		}
		if requestedProvider != "" {
			if prov.PluginID == requestedProvider {
				target = prov
				break
			}
			continue
		}
		if prov.IsDefault {
			target = prov
			break
		}
		if target == nil {
			target = prov
		}
	}
	if target == nil {
		authError(c, http.StatusNotFound, "CAPABILITY_UNAVAILABLE")
		return
	}

	h.forwardToPlugin(c, target.PluginID, sess.TenantID, sess.MailboxID, domainName, sess.Address, c.Param("path"))
}

func (h *MailboxPluginBridgeHandler) forwardToPlugin(c *gin.Context, pluginID string, tenantID, mailboxID int64, domainName, mailboxAddress, subPath string) {
	path := strings.TrimSpace(subPath)
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	var body []byte
	if c.Request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBridgeRequestBodyBytes+1))
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_REQUEST_BODY")
			return
		}
		if int64(len(raw)) > maxBridgeRequestBodyBytes {
			authError(c, http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE")
			return
		}
		body = raw
	}

	headers := make(map[string]string)
	for k, vals := range c.Request.Header {
		if len(vals) == 0 {
			continue
		}
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-urmail-") || lk == "authorization" || lk == "cookie" || lk == "host" {
			continue
		}
		if lk == "content-type" || lk == "accept" {
			headers[k] = vals[0]
		}
	}
	headers["X-Urmail-Mailbox-ID"] = strconv.FormatInt(mailboxID, 10)
	headers["X-Urmail-Tenant-ID"] = strconv.FormatInt(tenantID, 10)
	headers["X-Mailbox-ID"] = strconv.FormatInt(mailboxID, 10)
	headers["X-Tenant-ID"] = strconv.FormatInt(tenantID, 10)
	if domainName != "" {
		headers["X-Urmail-Domain"] = domainName
	}
	if addr := strings.TrimSpace(mailboxAddress); addr != "" {
		headers["X-Mailbox-Email"] = addr
		headers["X-Urmail-Mailbox-Address"] = addr
	}

	var bodyB64 string
	if len(body) > 0 {
		bodyB64 = base64.StdEncoding.EncodeToString(body)
	}
	callReq := plugingo.HTTPRequest{
		Method:  c.Request.Method,
		Path:    path,
		Query:   c.Request.URL.RawQuery,
		Headers: headers,
		BodyB64: bodyB64,
	}
	reqBytes, err := json.Marshal(callReq)
	if err != nil {
		authError(c, http.StatusInternalServerError, "PLUGIN_BRIDGE_ERROR")
		return
	}

	targetURL := h.pluginHostBaseURL() + "/_internal/call/" + url.PathEscape(pluginID)
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(reqBytes))
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if h.InternalSecret != "" {
		httpReq.Header.Set("X-Internal-Secret", h.InternalSecret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", h.InternalSecret)
	}

	resp, err := h.httpClient().Do(httpReq)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxBridgeResponseBodyBytes))
	if err != nil {
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(rawResp, &pluginResp); err != nil {
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	status := pluginResp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	contentType := "application/json"
	for k, v := range pluginResp.Headers {
		if strings.EqualFold(k, "Content-Type") && strings.TrimSpace(v) != "" {
			contentType = v
			continue
		}
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		c.Header(k, v)
	}
	var respBody []byte
	if pluginResp.BodyB64 != "" {
		respBody, err = base64.StdEncoding.DecodeString(pluginResp.BodyB64)
		if err != nil {
			authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
			return
		}
	}
	c.Data(status, contentType, respBody)
}

// HandleGenericPluginOAuthCallback handles GET /api/v1/oauth/plugin/:plugin_id/callback
// and redirects cleanly to /webmail/?plugin_oauth_id=...&code=...&state=...&error=...
func HandleGenericPluginOAuthCallback(c *gin.Context) {
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}
	q := url.Values{}
	q.Set("plugin_oauth_id", pluginID)
	if errMsg := strings.TrimSpace(c.Query("error")); errMsg != "" {
		q.Set("error", errMsg)
	}
	if code := strings.TrimSpace(c.Query("code")); code != "" {
		q.Set("code", code)
	}
	if state := strings.TrimSpace(c.Query("state")); state != "" {
		q.Set("state", state)
	}
	c.Redirect(http.StatusFound, "/webmail/?"+q.Encode())
}
