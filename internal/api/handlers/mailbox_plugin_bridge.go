package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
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
	// InternalSecret authenticates /_internal/call (the plugin RPC proxy). It
	// must be the plugin-host CONTROL secret; the milter-held HOOK secret is
	// refused there.
	InternalSecret string
	HTTPClient     *http.Client
	PluginResolver PluginResolver
	AccessStore    plugin.WorkspaceAccessStore
	// RPCBreakers holds one circuit breaker per plugin for /_internal/call so a
	// crashing plugin cannot cut off RPC for the others. Nil builds a default group.
	RPCBreakers *breaker.Group

	rpcOnce sync.Once
	rpc     *breaker.Group
}

func (h *MailboxPluginBridgeHandler) rpcBreaker(pluginID string) *breaker.Breaker {
	if h == nil {
		return nil
	}
	h.rpcOnce.Do(func() {
		if h.RPCBreakers != nil {
			h.rpc = h.RPCBreakers
			return
		}
		h.rpc = breaker.NewGroup(breaker.Config{}, 0)
	})
	return h.rpc.Get(pluginID)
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

func (r *pgPluginResolver) ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, _ string) (int64, []int64, []int64, error) {
	if r.pool == nil {
		return 0, nil, nil, plugin.ErrNilStore
	}
	return plugin.NewPGWorkspaceAccessStore(r.pool.Pool).ResolveMailboxAudience(ctx, tenantID, mailboxID)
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

func (h *MailboxPluginBridgeHandler) accessStore() plugin.WorkspaceAccessStore {
	if h != nil && h.AccessStore != nil {
		return h.AccessStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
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
	subPath := c.Param("path")
	domainName, allowed := h.authorizePluginAccess(c, res, sess, pluginID, subPath)
	if !allowed {
		return
	}

	h.forwardToPlugin(c, pluginID, sess.TenantID, sess.MailboxID, domainName, sess.Address, subPath)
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

	subPath := c.Param("path")
	resolvedDomainName, allowed := h.authorizePluginAccess(c, res, sess, target.PluginID, subPath)
	if !allowed {
		return
	}
	if resolvedDomainName != "" {
		domainName = resolvedDomainName
	}

	h.forwardToPlugin(c, target.PluginID, sess.TenantID, sess.MailboxID, domainName, sess.Address, subPath)
}

type mailboxOrgContextResolver interface {
	ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, address string) (domainID int64, deptIDs []int64, groupIDs []int64, err error)
}

func resolveMailboxOrgContextFromResolver(ctx context.Context, resolver any, tenantID, mailboxID int64, address string) (int64, []int64, []int64, error) {
	if orgRes, ok := resolver.(mailboxOrgContextResolver); ok {
		return orgRes.ResolveMailboxOrgContext(ctx, tenantID, mailboxID, address)
	}
	if domRes, ok := resolver.(interface {
		ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (int64, string, error)
	}); ok {
		domainID, _, err := domRes.ResolveMailboxDomain(ctx, mailboxID, address)
		return domainID, nil, nil, err
	}
	return 0, nil, nil, nil
}

func (h *MailboxPluginBridgeHandler) authorizePluginAccess(c *gin.Context, res PluginResolver, sess webmail.Session, pluginID, subPath string) (string, bool) {
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := res.GetPlugin(ctx, pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return "", false
		}
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return "", false
	}
	if !isPluginRunningAndEnabled(rec) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return "", false
	}

	domainID, domainName, err := res.ResolveMailboxDomain(ctx, sess.MailboxID, sess.Address)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return "", false
	}
	allowedDomain, err := res.IsPluginAllowedForDomain(ctx, pluginID, domainID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return "", false
	}
	if !allowedDomain {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return "", false
	}

	access := h.accessStore()
	if access == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return "", false
	}
	orgDomainID, deptIDs, groupIDs, orgErr := resolveMailboxOrgContextFromResolver(ctx, res, sess.TenantID, sess.MailboxID, sess.Address)
	if orgErr != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return "", false
	}
	if orgDomainID > 0 {
		domainID = orgDomainID
	}
	policy, polErr := access.GetVisibilityPolicy(ctx, pluginID)
	if polErr != nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return "", false
	}
	if !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return "", false
	}

	if len(rec.Manifest.DelegatedScopes) > 0 {
		grants, grantErr := access.ListMailboxGrants(ctx, sess.TenantID, sess.MailboxID)
		if grantErr != nil {
			authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
			return "", false
		}
		var matchedGrant *plugin.MailboxPluginGrant
		for i := range grants {
			if grants[i].PluginID == pluginID {
				matchedGrant = &grants[i]
				break
			}
		}
		if matchedGrant != nil && matchedGrant.RevokedAt != nil {
			authError(c, http.StatusForbidden, "PLUGIN_CONSENT_REVOKED")
			return "", false
		}
		activeGrant := matchedGrant != nil && matchedGrant.RevokedAt == nil && matchedGrant.AddedToWorkspace
		// Generic app RPC may expose every operation offered by a source. Its
		// unrestricted interface therefore needs the full approved grant.
		if activeGrant && rec.Manifest.Providers != nil && len(rec.Manifest.Providers.Sources) > 0 {
			activeGrant = hasAllApprovedScopes(matchedGrant.GrantedScopes, rec.Manifest.DelegatedScopes) &&
				hasAllApprovedScopes(rec.ApprovedScopes, rec.Manifest.DelegatedScopes)
		}
		if !activeGrant && !isConsentBootstrapEndpoint(rec.Manifest.UserSettingsSchema, c.Request.Method, subPath) {
			pluginName := strings.TrimSpace(rec.Manifest.Name)
			if pluginName == "" {
				pluginName = rec.ID
			}
			requiredScopes := slices.Clone(rec.Manifest.DelegatedScopes)
			if requiredScopes == nil {
				requiredScopes = []string{}
			}
			c.JSON(http.StatusForbidden, gin.H{
				"error":           "plugin consent required",
				"code":            "PLUGIN_CONSENT_REQUIRED",
				"plugin_id":       rec.ID,
				"plugin_name":     pluginName,
				"required_scopes": requiredScopes,
			})
			return "", false
		}
	}

	return domainName, true
}

// isConsentBootstrapEndpoint reports whether the plugin itself declared
// (method, subPath) as callable before the mailbox has granted consent. The
// core hard-codes no plugin RPC names: a plugin opts in through its manifest
// user_settings_schema, and everything undeclared requires consent.
//
//	"x-status-endpoint": "/status"            // read-only status, GET
//	"x-consent-bootstrap": [                  // any other pre-consent RPCs
//	  {"method": "POST", "path": "/consent"}
//	]
func isConsentBootstrapEndpoint(userSettingsSchema json.RawMessage, method, subPath string) bool {
	if len(bytes.TrimSpace(userSettingsSchema)) == 0 {
		return false
	}
	var schema struct {
		StatusEndpoint   string `json:"x-status-endpoint"`
		ConsentBootstrap []struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"x-consent-bootstrap"`
	}
	if err := json.Unmarshal(userSettingsSchema, &schema); err != nil {
		return false
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	p := normalizeBridgeRPCPath(subPath)
	if method == http.MethodGet && schema.StatusEndpoint != "" && p == normalizeBridgeRPCPath(schema.StatusEndpoint) {
		return true
	}
	for _, e := range schema.ConsentBootstrap {
		if strings.ToUpper(strings.TrimSpace(e.Method)) == method && p == normalizeBridgeRPCPath(e.Path) {
			return true
		}
	}
	return false
}

func normalizeBridgeRPCPath(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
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

	// Per-plugin circuit breaker: after repeated transport/5xx failures stop
	// waiting on the host for this plugin and answer immediately.
	brk := h.rpcBreaker(pluginID)
	if !brk.Allow() {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	resp, err := h.httpClient().Do(httpReq)
	if err != nil {
		reportHostOutcome(brk, err)
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxBridgeResponseBodyBytes))
	if err != nil {
		reportHostOutcome(brk, err)
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		// An unknown plugin says nothing about host health.
		brk.Forget()
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Only 5xx counts against the plugin's breaker; a 4xx (bad request,
		// payload too large, ...) must not let a caller trip it.
		brk.ReportStatus(resp.StatusCode)
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	brk.Success()

	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(rawResp, &pluginResp); err != nil {
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	status := pluginResp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	contentType := sanitizeBridgePluginResponseHeaders(pluginResp.Headers, c.Header)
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

var allowedBridgeResponseHeaders = map[string]string{
	"cache-control":       "Cache-Control",
	"content-disposition": "Content-Disposition",
	"etag":                "ETag",
	"last-modified":       "Last-Modified",
	"vary":                "Vary",
	"x-request-id":        "X-Request-Id",
}

func sanitizeBridgePluginResponseHeaders(headers map[string]string, setHeader func(k, v string)) string {
	contentType := "application/json"
	for k, v := range headers {
		trimmedVal := strings.TrimSpace(v)
		if trimmedVal == "" || strings.ContainsAny(trimmedVal, "\r\n") {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "content-type" {
			contentType = trimmedVal
			continue
		}
		if canonical, ok := allowedBridgeResponseHeaders[lower]; ok {
			setHeader(canonical, trimmedVal)
		}
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		contentType = "application/octet-stream"
		setHeader("Content-Disposition", "attachment")
	} else {
		switch strings.ToLower(mediaType) {
		case "text/html", "application/xhtml+xml", "image/svg+xml":
			contentType = "application/octet-stream"
			setHeader("Content-Disposition", "attachment")
		}
	}

	setHeader("X-Content-Type-Options", "nosniff")
	setHeader("Content-Security-Policy", "default-src 'none'; sandbox")
	return contentType
}

// HandleGenericPluginOAuthCallback handles GET /api/v1/oauth/plugin/:plugin_id/callback
// and redirects cleanly to /workspace/apps/<plugin_id>?plugin_oauth_id=...&code=...&state=...&error=...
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
	c.Redirect(http.StatusFound, "/workspace/apps/"+url.PathEscape(pluginID)+"?"+q.Encode())
}
