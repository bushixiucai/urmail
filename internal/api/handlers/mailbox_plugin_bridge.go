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
	// HookSecret authenticates the hook-pipeline calls (render_meta) with the
	// plugin-host HOOK secret. Empty falls back to InternalSecret, which only
	// matters for single-secret embedders (both resolve to the same value).
	HookSecret     string
	HTTPClient     *http.Client
	PluginResolver PluginResolver
	AccessStore    plugin.WorkspaceAccessStore
	// Guard protects hook-pipeline calls (render_meta) to the plugin host.
	// A nil Guard lazily builds a default one.
	Guard *breaker.HostGuard
	// RPCBreakers holds one circuit breaker per plugin for /_internal/call so a
	// crashing plugin cannot cut off RPC for the others. Nil builds a default group.
	RPCBreakers *breaker.Group

	guardOnce sync.Once
	guard     *breaker.HostGuard
	rpcOnce   sync.Once
	rpc       *breaker.Group
}

// hookSecret returns the secret presented on hook-pipeline calls.
func (h *MailboxPluginBridgeHandler) hookSecret() string {
	if v := strings.TrimSpace(h.HookSecret); v != "" {
		return v
	}
	return strings.TrimSpace(h.InternalSecret)
}

func (h *MailboxPluginBridgeHandler) hostGuard() *breaker.HostGuard {
	if h == nil {
		return nil
	}
	h.guardOnce.Do(func() {
		if h.Guard != nil {
			h.guard = h.Guard
			return
		}
		h.guard = breaker.NewHostGuard(breaker.Config{})
	})
	return h.guard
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

func (r *pgPluginResolver) ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, address string) (int64, []int64, []int64, error) {
	domainID, _, err := r.ResolveMailboxDomain(ctx, mailboxID, address)
	if err != nil {
		return 0, nil, nil, err
	}
	if r.pool == nil || r.pool.Pool == nil || mailboxID <= 0 {
		return domainID, []int64{}, []int64{}, nil
	}

	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	deptIDs := make([]int64, 0)
	if deptRows, qErr := r.pool.Query(pctx,
		`SELECT dm.department_id
		   FROM identity.department_members dm
		   JOIN identity.departments d ON d.id = dm.department_id
		  WHERE d.tenant_id = $1 AND dm.mailbox_id = $2
		  ORDER BY dm.department_id ASC`,
		tenantID, mailboxID,
	); qErr == nil {
		defer deptRows.Close()
		for deptRows.Next() {
			var id int64
			if scanErr := deptRows.Scan(&id); scanErr == nil && id > 0 {
				deptIDs = append(deptIDs, id)
			}
		}
	}

	groupIDs := make([]int64, 0)
	if groupRows, qErr := r.pool.Query(pctx,
		`SELECT gm.group_id
		   FROM identity.group_members gm
		   JOIN identity.groups g ON g.id = gm.group_id
		  WHERE g.tenant_id = $1 AND gm.mailbox_id = $2
		  ORDER BY gm.group_id ASC`,
		tenantID, mailboxID,
	); qErr == nil {
		defer groupRows.Close()
		for groupRows.Next() {
			var id int64
			if scanErr := groupRows.Scan(&id); scanErr == nil && id > 0 {
				groupIDs = append(groupIDs, id)
			}
		}
	}

	return domainID, deptIDs, groupIDs, nil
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
	if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
		authError(c, http.StatusForbidden, "PLUGIN_DISABLED")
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
		authError(c, http.StatusForbidden, "PLUGIN_NOT_VISIBLE")
		return "", false
	}

	access := h.accessStore()
	if access != nil {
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
			authError(c, http.StatusForbidden, "PLUGIN_NOT_VISIBLE")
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

const (
	renderMetaStage       = "mail.message.render_meta@1"
	renderMetaBudget      = 800 * time.Millisecond
	maxRenderMetaRespSize = 1 << 20
)

// RenderMetaBadge represents a plugin-contributed badge for a message row or header.
type RenderMetaBadge struct {
	PluginID string `json:"plugin_id,omitempty"`
	Label    string `json:"label"`
	Tone     string `json:"tone,omitempty"`
	Tooltip  string `json:"tooltip,omitempty"`
}

// RenderMetaBanner represents a plugin-contributed banner shown above a message body.
type RenderMetaBanner struct {
	PluginID string `json:"plugin_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Message  string `json:"message"`
	Tone     string `json:"tone,omitempty"`
	Action   string `json:"action,omitempty"`
}

type renderMetaHookResponse struct {
	plugingo.HookPipelineResponse
	Badges  []RenderMetaBadge  `json:"badges,omitempty"`
	Banners []RenderMetaBanner `json:"banners,omitempty"`
}

type pluginLister interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
}

// HandleRenderMeta serves GET /api/v1/mailbox/plugins/render-meta.
// It invokes mail.message.render_meta@1 across enabled visible plugins within an 800ms budget
// and fails open with empty badges/banners on any transport or host error.
func (h *MailboxPluginBridgeHandler) HandleRenderMeta(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	emptyResp := func() {
		c.JSON(http.StatusOK, gin.H{
			"badges":  []RenderMetaBadge{},
			"banners": []RenderMetaBanner{},
		})
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), renderMetaBudget)
	defer cancel()

	var domainName string
	var visiblePluginIDs []string
	if res := h.resolver(); res != nil {
		pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
		domainID, resolvedDomain, err := res.ResolveMailboxDomain(pctx, sess.MailboxID, sess.Address)
		if err == nil {
			domainName = resolvedDomain
		}
		if lister, hasList := res.(pluginLister); hasList {
			records, listErr := lister.ListPlugins(pctx)
			if listErr == nil {
				_, deptIDs, groupIDs, _ := resolveMailboxOrgContextFromResolver(pctx, res, sess.TenantID, sess.MailboxID, sess.Address)
				access := h.accessStore()
				grantByPlugin := make(map[string]plugin.MailboxPluginGrant)
				if access != nil {
					if grants, gErr := access.ListMailboxGrants(pctx, sess.TenantID, sess.MailboxID); gErr == nil {
						for _, g := range grants {
							grantByPlugin[g.PluginID] = g
						}
					}
				}
				for _, rec := range records {
					if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
						continue
					}
					if allowed, aErr := res.IsPluginAllowedForDomain(pctx, rec.ID, domainID); aErr != nil || !allowed {
						continue
					}
					if access != nil {
						policy, polErr := access.GetVisibilityPolicy(pctx, rec.ID)
						if polErr != nil || !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
							continue
						}
						if len(rec.Manifest.DelegatedScopes) > 0 {
							g, hasGrant := grantByPlugin[rec.ID]
							if !hasGrant || g.RevokedAt != nil || !g.AddedToWorkspace {
								continue
							}
						}
					}
					visiblePluginIDs = append(visiblePluginIDs, rec.ID)
				}
				if len(visiblePluginIDs) == 0 {
					emptyResp()
					return
				}
			}
		}
	}
	if domainName == "" {
		domainName = domainFromEmail(sess.Address)
	}

	meta := map[string]any{
		"tenant_id":  sess.TenantID,
		"mailbox_id": sess.MailboxID,
	}
	if v := strings.TrimSpace(c.Query("message_id")); v != "" {
		meta["message_id"] = v
	}
	if v := strings.TrimSpace(c.Query("folder")); v != "" {
		meta["folder"] = v
	}
	if v := strings.TrimSpace(c.Query("uid")); v != "" {
		meta["uid"] = v
	}
	fromAddr := strings.TrimSpace(c.Query("from"))
	if fromAddr != "" {
		meta["from"] = fromAddr
	}
	subject := strings.TrimSpace(c.Query("subject"))
	if subject != "" {
		meta["subject"] = subject
	}
	if len(visiblePluginIDs) > 0 {
		meta["visible_plugin_ids"] = visiblePluginIDs
	}
	// render_meta is a filter-mode hook: the plugin host runs the filters
	// starting from this value and merges the result into its response.
	meta["filter_initial"] = map[string]any{
		"badges":  []any{},
		"banners": []any{},
		"tags":    []string{},
	}

	var headers [][2]string
	if fromAddr != "" {
		headers = append(headers, [2]string{"From", fromAddr})
	}
	if subject != "" {
		headers = append(headers, [2]string{"Subject", subject})
	}
	if msgID := strings.TrimSpace(c.Query("message_id")); msgID != "" {
		headers = append(headers, [2]string{"Message-ID", msgID})
	}

	hookReq := plugingo.HookRequest{
		Stage:        renderMetaStage,
		Domain:       domainName,
		EnvelopeFrom: fromAddr,
		SASLUser:     sess.Address,
		Headers:      headers,
		Metadata:     meta,
	}
	payload, err := json.Marshal(hookReq)
	if err != nil {
		emptyResp()
		return
	}

	// render_meta is purely decorative: every failure (including an open
	// circuit breaker) degrades to empty badges/banners without waiting.
	guard := h.hostGuard()
	brk := guard.BreakerFor(renderMetaStage)
	if !brk.Allow() {
		emptyResp()
		return
	}

	targetURL := h.pluginHostBaseURL() + "/_internal/hooks/" + renderMetaStage
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		brk.Forget()
		emptyResp()
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if hookSecret := h.hookSecret(); hookSecret != "" {
		httpReq.Header.Set("X-Internal-Secret", hookSecret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", hookSecret)
	}

	client := h.httpClient()
	resp, err := client.Do(httpReq) //nolint:gosec // G704: targetURL is operator-configured PluginHostBaseURL.
	if err != nil {
		reportHostOutcome(brk, err)
		emptyResp()
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		brk.ReportStatus(resp.StatusCode)
		emptyResp()
		return
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRenderMetaRespSize))
	if err != nil {
		reportHostOutcome(brk, err)
		emptyResp()
		return
	}
	var hookResp renderMetaHookResponse
	if err := json.Unmarshal(rawResp, &hookResp); err != nil {
		brk.Failure()
		emptyResp()
		return
	}
	brk.Success()

	badges := hookResp.Badges
	if badges == nil {
		badges = []RenderMetaBadge{}
	}
	if len(badges) == 0 && len(hookResp.Tags) > 0 {
		for _, tag := range hookResp.Tags {
			if t := strings.TrimSpace(tag); t != "" {
				badges = append(badges, RenderMetaBadge{Label: t})
			}
		}
	}
	banners := hookResp.Banners
	if banners == nil {
		banners = []RenderMetaBanner{}
	}

	c.JSON(http.StatusOK, gin.H{
		"badges":  badges,
		"banners": banners,
	})
}
