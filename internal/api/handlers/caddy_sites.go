package handlers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/caddysite"
	"github.com/bushixiucai/urmail/internal/mail/caddy"
	"github.com/bushixiucai/urmail/internal/mail/nginx"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/store"
)

// CaddySitesHandler manages super-admin Caddy custom sites, DNS sync, and static ZIP deployments.
type CaddySitesHandler struct {
	Store           *store.Queries
	AppPool         *db.Pool
	PlatformPool    *db.Pool
	Secrets         SecretsBox
	AgentSocket     string
	Reconcile       ReconcileTrigger
	MyHostname      string
	PrimaryDomain   string
	GrafanaHostname string
	PublicIPv4      string
	PublicIPv6      string
	Resolver        *onboarding.MultiResolver
}

type caddySiteRouteInput struct {
	PathPattern        string `json:"path_pattern"`
	StripPrefix        bool   `json:"strip_prefix"`
	RouteType          string `json:"route_type"`
	Target             string `json:"target"`
	PreserveHost       bool   `json:"preserve_host"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	RedirectCode       int    `json:"redirect_code"`
}

type caddySiteInput struct {
	SiteKey               string                    `json:"site_key"`
	Domain                string                    `json:"domain"`
	Aliases               []string                  `json:"aliases"`
	RedirectAliases       bool                      `json:"redirect_aliases"`
	Enabled               *bool                     `json:"enabled"`
	Mode                  string                    `json:"mode"`
	StaticSPAFallback     bool                      `json:"static_spa_fallback"`
	StaticBrowse          bool                      `json:"static_browse"`
	StaticIndexFiles      []string                  `json:"static_index_files"`
	UpstreamURL           string                    `json:"upstream_url"`
	PreserveHost          bool                      `json:"preserve_host"`
	InsecureSkipVerify    bool                      `json:"insecure_skip_verify"`
	ExtraHeadersUp        map[string]string         `json:"extra_headers_up"`
	ExtraHeadersDown      map[string]string         `json:"extra_headers_down"`
	TLSMode               string                    `json:"tls_mode"`
	CertificateID         *int64                    `json:"certificate_id"`
	CustomDirectives      string                    `json:"custom_directives"`
	DNSMode               string                    `json:"dns_mode"`
	DNSRecordType         string                    `json:"dns_record_type"`
	CloudflareProxied     bool                      `json:"cloudflare_proxied"`
	PlatformCredentialID  *int64                    `json:"platform_credential_id"`
	DNSZoneName           string                    `json:"dns_zone_name"`
	DNSZoneID             string                    `json:"dns_zone_id"`
	Remark                string                    `json:"remark"`
	SiteGroup             string                    `json:"site_group"`
	ForceHTTPS            *bool                     `json:"force_https"`
	HSTSEnabled           bool                      `json:"hsts_enabled"`
	HSTSMaxAge            *int                      `json:"hsts_max_age"`
	HSTSIncludeSubdomains bool                      `json:"hsts_include_subdomains"`
	CompressionEnabled    *bool                     `json:"compression_enabled"`
	DisabledBehavior      string                    `json:"disabled_behavior"`
	MaintenanceHTML       string                    `json:"maintenance_html"`
	AccessLogEnabled      *bool                     `json:"access_log_enabled"`
	SecurityConfig        *caddysite.SecurityConfig `json:"security_config"`
	ProxyConfig           *caddysite.ProxyConfig    `json:"proxy_config"`
	WAFConfig             *caddysite.WAFConfig      `json:"waf_config"`
	RedirectRules         []caddysite.RedirectRule  `json:"redirect_rules"`
	Routes                []caddySiteRouteInput     `json:"routes"`
}

func (h *CaddySitesHandler) agentClient() *agent.Client {
	if strings.TrimSpace(h.AgentSocket) == "" {
		return nil
	}
	return agent.NewClient(h.AgentSocket)
}

func (h *CaddySitesHandler) resolver() *onboarding.MultiResolver {
	if h.Resolver != nil {
		return h.Resolver
	}
	return onboarding.NewFallbackResolver()
}

func (h *CaddySitesHandler) loadMailDomainContext(ctx context.Context) (reserved []string, transport []string, mailHosts []string, mxTargets []string) {
	if nh := caddysite.NormalizeFQDN(h.MyHostname); nh != "" {
		reserved = append(reserved, nh)
		mailHosts = append(mailHosts, nh)
	}
	if ng := caddysite.NormalizeFQDN(h.GrafanaHostname); ng != "" {
		reserved = append(reserved, ng)
	}
	if h.PlatformPool == nil {
		return reserved, transport, mailHosts, mxTargets
	}
	q := db.Queries(h.PlatformPool)
	rows, err := q.PlatformListDomains(ctx)
	if err == nil {
		for _, d := range rows {
			fqdn := caddysite.NormalizeFQDN(d.Fqdn)
			if fqdn == "" {
				continue
			}
			if d.Mode == "managed" || fqdn == caddysite.NormalizeFQDN(h.MyHostname) {
				reserved = append(reserved, fqdn)
			} else {
				transport = append(transport, fqdn)
			}
		}
	}
	return reserved, transport, mailHosts, mxTargets
}

func (h *CaddySitesHandler) validateSiteInput(ctx context.Context, input *caddySiteInput, isCreate bool) error {
	input.SiteKey = strings.ToLower(strings.TrimSpace(input.SiteKey))
	input.Domain = caddysite.NormalizeFQDN(input.Domain)
	if isCreate && input.SiteKey == "" {
		input.SiteKey = strings.ReplaceAll(input.Domain, ".", "-")
		if len(input.SiteKey) > 63 {
			input.SiteKey = input.SiteKey[:63]
		}
	}
	if err := caddysite.ValidateSiteKey(input.SiteKey); err != nil {
		return err
	}
	reserved, transport, mailHosts, mxTargets := h.loadMailDomainContext(ctx)
	isMailRoot, err := caddysite.ValidateDomainAndAliases(input.Domain, input.Aliases, reserved, transport)
	if err != nil {
		return err
	}
	if input.Mode != "static" && input.Mode != "reverse_proxy" {
		return errors.New("CADDY_SITE_MODE_INVALID")
	}
	if input.Mode == "reverse_proxy" {
		if err := caddysite.ValidateUpstreamURL(input.UpstreamURL); err != nil {
			return err
		}
	}
	if input.TLSMode == "" {
		if isMailRoot {
			input.TLSMode = "mail_cert"
		} else {
			input.TLSMode = "acme_auto"
		}
	}
	switch input.TLSMode {
	case "acme_auto", "certificate", "mail_cert", "http_only":
	default:
		return errors.New("CADDY_SITE_TLS_MODE_INVALID")
	}
	if input.TLSMode == "mail_cert" && !isMailRoot {
		return errors.New("CADDY_SITE_MAIL_CERT_REQUIRES_MAIL_DOMAIN")
	}
	if err := caddysite.ValidateHeadersMap(input.ExtraHeadersUp); err != nil {
		return err
	}
	if err := caddysite.ValidateHeadersMap(input.ExtraHeadersDown); err != nil {
		return err
	}
	if err := caddysite.ValidateAndNormalizeSecurityConfig(input.SecurityConfig); err != nil {
		return err
	}
	if err := caddysite.ValidateProxyConfig(input.ProxyConfig); err != nil {
		return err
	}
	if err := caddysite.ValidateWAFConfig(input.WAFConfig); err != nil {
		return err
	}
	if err := caddysite.ValidateRedirectRules(input.RedirectRules); err != nil {
		return err
	}
	switch input.DisabledBehavior {
	case "", "maintenance", "offline":
	default:
		return errors.New("CADDY_SITE_DISABLED_BEHAVIOR_INVALID")
	}
	if input.HSTSMaxAge != nil && (*input.HSTSMaxAge < 0 || *input.HSTSMaxAge > 63072000) {
		return errors.New("CADDY_SITE_HSTS_MAX_AGE_INVALID")
	}
	if len(input.MaintenanceHTML) > 65536 {
		return errors.New("CADDY_SITE_MAINTENANCE_HTML_TOO_LARGE")
	}
	if err := caddysite.ValidateCustomDirectives(input.CustomDirectives, input.SiteKey); err != nil {
		return err
	}
	for _, r := range input.Routes {
		if err := caddysite.ValidateRoute(caddysite.SiteRoute{
			PathPattern: r.PathPattern,
			StripPrefix: r.StripPrefix,
			RouteType:   r.RouteType,
			Target:      r.Target,
		}, input.SiteKey); err != nil {
			return err
		}
	}
	if input.DNSMode == "" {
		input.DNSMode = "manual"
	}
	if input.DNSRecordType == "" {
		input.DNSRecordType = "a_aaaa"
	}
	if input.CloudflareProxied {
		if err := caddysite.ValidateCloudflareProxyAllowed(input.Domain, mailHosts, mxTargets); err != nil {
			return err
		}
		for _, alias := range input.Aliases {
			if err := caddysite.ValidateCloudflareProxyAllowed(alias, mailHosts, mxTargets); err != nil {
				return err
			}
		}
	}
	return nil
}

func siteToPreviewConfig(input caddySiteInput) nginx.CustomSiteConfig {
	routes := make([]nginx.CustomSiteRouteConfig, 0, len(input.Routes))
	for _, r := range input.Routes {
		routes = append(routes, nginx.CustomSiteRouteConfig{
			PathPattern:        strings.TrimSpace(r.PathPattern),
			StripPrefix:        r.StripPrefix,
			RouteType:          r.RouteType,
			Target:             strings.TrimSpace(r.Target),
			PreserveHost:       r.PreserveHost,
			InsecureSkipVerify: r.InsecureSkipVerify,
			RedirectCode:       r.RedirectCode,
		})
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	forceHTTPS := true
	if input.ForceHTTPS != nil {
		forceHTTPS = *input.ForceHTTPS
	}
	hstsMaxAge := 31536000
	if input.HSTSMaxAge != nil {
		hstsMaxAge = *input.HSTSMaxAge
	}
	compressionEnabled := true
	if input.CompressionEnabled != nil {
		compressionEnabled = *input.CompressionEnabled
	}
	disabledBehavior := input.DisabledBehavior
	if disabledBehavior == "" {
		disabledBehavior = "maintenance"
	}
	accessLogEnabled := true
	if input.AccessLogEnabled != nil {
		accessLogEnabled = *input.AccessLogEnabled
	}
	var secCfg caddysite.SecurityConfig
	if input.SecurityConfig != nil {
		secCfg = *input.SecurityConfig
	}
	var proxyCfg caddysite.ProxyConfig
	if input.ProxyConfig != nil {
		proxyCfg = *input.ProxyConfig
	}
	var wafCfg caddysite.WAFConfig
	if input.WAFConfig != nil {
		wafCfg = *input.WAFConfig
	}
	return nginx.CustomSiteConfig{
		SiteKey:               input.SiteKey,
		Domain:                input.Domain,
		Aliases:               input.Aliases,
		RedirectAliases:       input.RedirectAliases,
		Enabled:               enabled,
		Mode:                  input.Mode,
		StaticSPAFallback:     input.StaticSPAFallback,
		StaticBrowse:          input.StaticBrowse,
		StaticIndexFiles:      input.StaticIndexFiles,
		UpstreamURL:           strings.TrimSpace(input.UpstreamURL),
		PreserveHost:          input.PreserveHost,
		InsecureSkipVerify:    input.InsecureSkipVerify,
		ExtraHeadersUp:        input.ExtraHeadersUp,
		ExtraHeadersDown:      input.ExtraHeadersDown,
		TLSMode:               input.TLSMode,
		CustomDirectives:      input.CustomDirectives,
		ForceHTTPS:            forceHTTPS,
		HSTSEnabled:           input.HSTSEnabled,
		HSTSMaxAge:            hstsMaxAge,
		HSTSIncludeSubdomains: input.HSTSIncludeSubdomains,
		CompressionEnabled:    compressionEnabled,
		DisabledBehavior:      disabledBehavior,
		MaintenanceHTML:       input.MaintenanceHTML,
		AccessLogEnabled:      accessLogEnabled,
		SecurityConfig:        secCfg,
		ProxyConfig:           proxyCfg,
		WAFConfig:             wafCfg,
		RedirectRules:         input.RedirectRules,
		Routes:                routes,
	}
}

func serializeCaddySite(s store.CaddySite, routes []store.CaddySiteRoute, certsByID ...map[int64]store.TLSCertificateListItem) gin.H {
	var headersUp, headersDown map[string]string
	_ = json.Unmarshal(s.ExtraHeadersUp, &headersUp)
	_ = json.Unmarshal(s.ExtraHeadersDown, &headersDown)
	var healthDetail any
	if len(s.DnsHealthDetail) > 0 {
		_ = json.Unmarshal(s.DnsHealthDetail, &healthDetail)
	}
	var secCfg caddysite.SecurityConfig
	if len(s.SecurityConfig) > 0 {
		_ = json.Unmarshal(s.SecurityConfig, &secCfg)
	}
	secCfg = caddysite.RedactSecurityConfig(secCfg)
	var proxyCfg caddysite.ProxyConfig
	if len(s.ProxyConfig) > 0 {
		_ = json.Unmarshal(s.ProxyConfig, &proxyCfg)
	}
	var wafCfg caddysite.WAFConfig
	if len(s.WafConfig) > 0 {
		_ = json.Unmarshal(s.WafConfig, &wafCfg)
	}
	var redirectRules []caddysite.RedirectRule
	if len(s.RedirectRules) > 0 {
		_ = json.Unmarshal(s.RedirectRules, &redirectRules)
	}
	if redirectRules == nil {
		redirectRules = []caddysite.RedirectRule{}
	}
	var certID, credID *int64
	if s.CertificateID.Valid {
		v := s.CertificateID.Int64
		certID = &v
	}
	if s.PlatformCredentialID.Valid {
		v := s.PlatformCredentialID.Int64
		credID = &v
	}
	var certStatus, certIssuer string
	var certNotAfter any
	if certID != nil && len(certsByID) > 0 && certsByID[0] != nil {
		if cert, ok := certsByID[0][*certID]; ok {
			certStatus = cert.Status
			certIssuer = cert.Issuer
			certNotAfter = pgTimePtr(cert.NotAfter)
		}
	}
	routeList := make([]gin.H, 0, len(routes))
	for _, r := range routes {
		var opts map[string]any
		_ = json.Unmarshal(r.Options, &opts)
		routeList = append(routeList, gin.H{
			"id":                   r.ID,
			"sort_order":           r.SortOrder,
			"path_pattern":         r.PathPattern,
			"strip_prefix":         r.StripPrefix,
			"route_type":           r.RouteType,
			"target":               r.Target,
			"preserve_host":        opts["preserve_host"],
			"insecure_skip_verify": opts["insecure_skip_verify"],
			"redirect_code":        opts["redirect_code"],
		})
	}
	return gin.H{
		"id":                      s.ID,
		"site_key":                s.SiteKey,
		"domain":                  s.Domain,
		"aliases":                 s.Aliases,
		"redirect_aliases":        s.RedirectAliases,
		"enabled":                 s.Enabled,
		"mode":                    s.Mode,
		"static_spa_fallback":     s.StaticSpaFallback,
		"static_browse":           s.StaticBrowse,
		"static_index_files":      s.StaticIndexFiles,
		"upstream_url":            s.UpstreamUrl,
		"preserve_host":           s.PreserveHost,
		"insecure_skip_verify":    s.InsecureSkipVerify,
		"extra_headers_up":        headersUp,
		"extra_headers_down":      headersDown,
		"tls_mode":                s.TlsMode,
		"certificate_id":          certID,
		"cert_status":             certStatus,
		"cert_not_after":          certNotAfter,
		"cert_issuer":             certIssuer,
		"custom_directives":       s.CustomDirectives,
		"dns_mode":                s.DnsMode,
		"dns_record_type":         s.DnsRecordType,
		"cloudflare_proxied":      s.CloudflareProxied,
		"platform_credential_id":  credID,
		"dns_zone_name":           s.DnsZoneName,
		"dns_zone_id":             s.DnsZoneID,
		"dns_health_status":       s.DnsHealthStatus,
		"dns_last_checked_at":     pgTimePtr(s.DnsLastCheckedAt),
		"dns_health_detail":       healthDetail,
		"remark":                  s.Remark,
		"site_group":              s.SiteGroup,
		"force_https":             s.ForceHttps,
		"hsts_enabled":            s.HstsEnabled,
		"hsts_max_age":            s.HstsMaxAge,
		"hsts_include_subdomains": s.HstsIncludeSubdomains,
		"compression_enabled":     s.CompressionEnabled,
		"disabled_behavior":       s.DisabledBehavior,
		"maintenance_html":        s.MaintenanceHtml,
		"access_log_enabled":      s.AccessLogEnabled,
		"security_config":         secCfg,
		"proxy_config":            proxyCfg,
		"waf_config":              wafCfg,
		"redirect_rules":          redirectRules,
		"routes":                  routeList,
		"created_at":              pgTimePtr(s.CreatedAt),
		"updated_at":              pgTimePtr(s.UpdatedAt),
	}
}

// List returns custom Caddy sites with their routes, supporting optional server-side pagination and search.
func (h *CaddySitesHandler) List(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	pp := parsePageParams(c, 50)
	q := requestStore(c, h.Store)
	sites, err := q.ListCaddySites(c.Request.Context(), tenant)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITES_LIST_FAILED")
		return
	}
	certsByID := loadTLSCertMap(c.Request.Context(), q, tenant)
	items := make([]gin.H, 0, len(sites))
	for _, s := range sites {
		if pp.Query != "" {
			if !strings.Contains(strings.ToLower(s.Domain), pp.Query) &&
				!strings.Contains(strings.ToLower(s.SiteKey), pp.Query) &&
				!strings.Contains(strings.ToLower(s.Mode), pp.Query) &&
				!strings.Contains(strings.ToLower(s.Remark), pp.Query) &&
				!strings.Contains(strings.ToLower(s.SiteGroup), pp.Query) {
				continue
			}
		}
		routes, _ := q.ListCaddySiteRoutes(c.Request.Context(), store.ListCaddySiteRoutesParams{TenantID: tenant, SiteID: s.ID})
		items = append(items, serializeCaddySite(s, routes, certsByID))
	}
	paged, total := slicePage(items, pp.Page, pp.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"sites":     paged,
		"total":     total,
		"page":      pp.Page,
		"page_size": pp.PageSize,
	})
}

// Get returns a single custom Caddy site by ID.
func (h *CaddySitesHandler) Get(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	q := requestStore(c, h.Store)
	site, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_LOAD_FAILED")
		return
	}
	routes, _ := q.ListCaddySiteRoutes(c.Request.Context(), store.ListCaddySiteRoutesParams{TenantID: tenant, SiteID: site.ID})
	certsByID := loadTLSCertMap(c.Request.Context(), q, tenant)
	c.JSON(http.StatusOK, gin.H{"site": serializeCaddySite(site, routes, certsByID)})
}

// Create creates a new custom Caddy site and schedules config reconcile.
func (h *CaddySitesHandler) Create(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input caddySiteInput
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	if err := h.validateSiteInput(c.Request.Context(), &input, true); err != nil {
		authError(c, http.StatusBadRequest, err.Error())
		return
	}

	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	indexFiles := input.StaticIndexFiles
	if len(indexFiles) == 0 {
		indexFiles = []string{"index.html"}
	}
	headersUpJSON, _ := json.Marshal(input.ExtraHeadersUp)
	headersDownJSON, _ := json.Marshal(input.ExtraHeadersDown)
	var certID, credID, actorID pgtype.Int8
	if input.CertificateID != nil && *input.CertificateID > 0 {
		certID = pgtype.Int8{Int64: *input.CertificateID, Valid: true}
	}
	if input.PlatformCredentialID != nil && *input.PlatformCredentialID > 0 {
		credID = pgtype.Int8{Int64: *input.PlatformCredentialID, Valid: true}
	}
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		actorID = pgtype.Int8{Int64: access.UserID, Valid: true}
	}

	q := requestStore(c, h.Store)
	forceHTTPS := true
	if input.ForceHTTPS != nil {
		forceHTTPS = *input.ForceHTTPS
	}
	hstsMaxAge := int32(31536000)
	if input.HSTSMaxAge != nil && *input.HSTSMaxAge >= 0 && *input.HSTSMaxAge <= 63072000 {
		hstsMaxAge = int32(*input.HSTSMaxAge) // #nosec G115 -- bounded to [0, 63072000].
	}
	compressionEnabled := true
	if input.CompressionEnabled != nil {
		compressionEnabled = *input.CompressionEnabled
	}
	disabledBehavior := input.DisabledBehavior
	if disabledBehavior == "" {
		disabledBehavior = "maintenance"
	}
	accessLogEnabled := true
	if input.AccessLogEnabled != nil {
		accessLogEnabled = *input.AccessLogEnabled
	}
	secJSON := marshalJSONPtrOrDefault(input.SecurityConfig, "{}")
	proxyJSON := marshalJSONPtrOrDefault(input.ProxyConfig, "{}")
	wafJSON := marshalJSONPtrOrDefault(input.WAFConfig, "{}")
	redirectJSON := marshalJSONSliceOrDefault(input.RedirectRules, "[]")

	site, err := q.CreateCaddySite(c.Request.Context(), store.CreateCaddySiteParams{
		TenantID:              tenant,
		SiteKey:               input.SiteKey,
		Domain:                input.Domain,
		Aliases:               input.Aliases,
		RedirectAliases:       input.RedirectAliases,
		Enabled:               enabled,
		Mode:                  input.Mode,
		StaticSpaFallback:     input.StaticSPAFallback,
		StaticBrowse:          input.StaticBrowse,
		StaticIndexFiles:      indexFiles,
		UpstreamUrl:           strings.TrimSpace(input.UpstreamURL),
		PreserveHost:          input.PreserveHost,
		InsecureSkipVerify:    input.InsecureSkipVerify,
		ExtraHeadersUp:        headersUpJSON,
		ExtraHeadersDown:      headersDownJSON,
		TlsMode:               input.TLSMode,
		CertificateID:         certID,
		CustomDirectives:      input.CustomDirectives,
		DnsMode:               input.DNSMode,
		DnsRecordType:         input.DNSRecordType,
		CloudflareProxied:     input.CloudflareProxied,
		PlatformCredentialID:  credID,
		DnsZoneName:           strings.TrimSpace(input.DNSZoneName),
		DnsZoneID:             strings.TrimSpace(input.DNSZoneID),
		Remark:                strings.TrimSpace(input.Remark),
		SiteGroup:             strings.TrimSpace(input.SiteGroup),
		ForceHttps:            forceHTTPS,
		HstsEnabled:           input.HSTSEnabled,
		HstsMaxAge:            hstsMaxAge,
		HstsIncludeSubdomains: input.HSTSIncludeSubdomains,
		CompressionEnabled:    compressionEnabled,
		DisabledBehavior:      disabledBehavior,
		MaintenanceHtml:       input.MaintenanceHTML,
		AccessLogEnabled:      accessLogEnabled,
		SecurityConfig:        secJSON,
		ProxyConfig:           proxyJSON,
		WafConfig:             wafJSON,
		RedirectRules:         redirectJSON,
		CreatedBy:             actorID,
		UpdatedBy:             actorID,
	})
	if err != nil {
		authError(c, http.StatusConflict, "CADDY_SITE_CONFLICT")
		return
	}
	routes, err := replaceCaddySiteRoutes(c.Request.Context(), q, tenant, site.ID, input.Routes)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITE_ROUTES_SAVE_FAILED")
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusCreated, gin.H{"site": serializeCaddySite(site, routes)})
}

// Update updates an existing custom Caddy site and schedules config reconcile.
func (h *CaddySitesHandler) Update(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	q := requestStore(c, h.Store)
	existing, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}
	var input caddySiteInput
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	input.SiteKey = existing.SiteKey // site_key is immutable after creation
	if input.SecurityConfig != nil {
		var existingSec caddysite.SecurityConfig
		if len(existing.SecurityConfig) > 0 {
			_ = json.Unmarshal(existing.SecurityConfig, &existingSec)
		}
		caddysite.PreserveBasicAuthHashes(input.SecurityConfig, existingSec)
	}
	if err := h.validateSiteInput(c.Request.Context(), &input, false); err != nil {
		authError(c, http.StatusBadRequest, err.Error())
		return
	}

	enabled := existing.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	indexFiles := input.StaticIndexFiles
	if len(indexFiles) == 0 {
		indexFiles = []string{"index.html"}
	}
	headersUpJSON, _ := json.Marshal(input.ExtraHeadersUp)
	headersDownJSON, _ := json.Marshal(input.ExtraHeadersDown)
	var certID, credID, actorID pgtype.Int8
	if input.CertificateID != nil && *input.CertificateID > 0 {
		certID = pgtype.Int8{Int64: *input.CertificateID, Valid: true}
	}
	if input.PlatformCredentialID != nil && *input.PlatformCredentialID > 0 {
		credID = pgtype.Int8{Int64: *input.PlatformCredentialID, Valid: true}
	}
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		actorID = pgtype.Int8{Int64: access.UserID, Valid: true}
	}

	forceHTTPS := existing.ForceHttps
	if input.ForceHTTPS != nil {
		forceHTTPS = *input.ForceHTTPS
	}
	hstsMaxAge := existing.HstsMaxAge
	if input.HSTSMaxAge != nil && *input.HSTSMaxAge >= 0 && *input.HSTSMaxAge <= 63072000 {
		hstsMaxAge = int32(*input.HSTSMaxAge) // #nosec G115 -- bounded to [0, 63072000].
	}
	compressionEnabled := existing.CompressionEnabled
	if input.CompressionEnabled != nil {
		compressionEnabled = *input.CompressionEnabled
	}
	disabledBehavior := input.DisabledBehavior
	if disabledBehavior == "" {
		disabledBehavior = existing.DisabledBehavior
	}
	if disabledBehavior == "" {
		disabledBehavior = "maintenance"
	}
	accessLogEnabled := existing.AccessLogEnabled
	if input.AccessLogEnabled != nil {
		accessLogEnabled = *input.AccessLogEnabled
	}
	secJSON := marshalJSONPtrOrFallback(input.SecurityConfig, existing.SecurityConfig, "{}")
	proxyJSON := marshalJSONPtrOrFallback(input.ProxyConfig, existing.ProxyConfig, "{}")
	wafJSON := marshalJSONPtrOrFallback(input.WAFConfig, existing.WafConfig, "{}")
	redirectJSON := marshalJSONSliceOrFallback(input.RedirectRules, existing.RedirectRules, "[]")

	site, err := q.UpdateCaddySite(c.Request.Context(), store.UpdateCaddySiteParams{
		TenantID:              tenant,
		ID:                    id,
		Domain:                input.Domain,
		Aliases:               input.Aliases,
		RedirectAliases:       input.RedirectAliases,
		Enabled:               enabled,
		Mode:                  input.Mode,
		StaticSpaFallback:     input.StaticSPAFallback,
		StaticBrowse:          input.StaticBrowse,
		StaticIndexFiles:      indexFiles,
		UpstreamUrl:           strings.TrimSpace(input.UpstreamURL),
		PreserveHost:          input.PreserveHost,
		InsecureSkipVerify:    input.InsecureSkipVerify,
		ExtraHeadersUp:        headersUpJSON,
		ExtraHeadersDown:      headersDownJSON,
		TlsMode:               input.TLSMode,
		CertificateID:         certID,
		CustomDirectives:      input.CustomDirectives,
		DnsMode:               input.DNSMode,
		DnsRecordType:         input.DNSRecordType,
		CloudflareProxied:     input.CloudflareProxied,
		PlatformCredentialID:  credID,
		DnsZoneName:           strings.TrimSpace(input.DNSZoneName),
		DnsZoneID:             strings.TrimSpace(input.DNSZoneID),
		Remark:                strings.TrimSpace(input.Remark),
		SiteGroup:             strings.TrimSpace(input.SiteGroup),
		ForceHttps:            forceHTTPS,
		HstsEnabled:           input.HSTSEnabled,
		HstsMaxAge:            hstsMaxAge,
		HstsIncludeSubdomains: input.HSTSIncludeSubdomains,
		CompressionEnabled:    compressionEnabled,
		DisabledBehavior:      disabledBehavior,
		MaintenanceHtml:       input.MaintenanceHTML,
		AccessLogEnabled:      accessLogEnabled,
		SecurityConfig:        secJSON,
		ProxyConfig:           proxyJSON,
		WafConfig:             wafJSON,
		RedirectRules:         redirectJSON,
		UpdatedBy:             actorID,
	})
	if err != nil {
		authError(c, http.StatusConflict, "CADDY_SITE_UPDATE_FAILED")
		return
	}
	routes, err := replaceCaddySiteRoutes(c.Request.Context(), q, tenant, site.ID, input.Routes)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITE_ROUTES_SAVE_FAILED")
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"site": serializeCaddySite(site, routes)})
}

func replaceCaddySiteRoutes(ctx context.Context, q *store.Queries, tenantID, siteID int64, inputs []caddySiteRouteInput) ([]store.CaddySiteRoute, error) {
	if err := q.DeleteCaddySiteRoutes(ctx, store.DeleteCaddySiteRoutesParams{TenantID: tenantID, SiteID: siteID}); err != nil {
		return nil, err
	}
	out := make([]store.CaddySiteRoute, 0, len(inputs))
	for i, r := range inputs {
		optsJSON, _ := json.Marshal(map[string]any{
			"preserve_host":        r.PreserveHost,
			"insecure_skip_verify": r.InsecureSkipVerify,
			"redirect_code":        r.RedirectCode,
		})
		row, err := q.InsertCaddySiteRoute(ctx, store.InsertCaddySiteRouteParams{
			TenantID:    tenantID,
			SiteID:      siteID,
			SortOrder:   int32(i),
			PathPattern: strings.TrimSpace(r.PathPattern),
			StripPrefix: r.StripPrefix,
			RouteType:   r.RouteType,
			Target:      strings.TrimSpace(r.Target),
			Options:     optsJSON,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// Delete removes a custom Caddy site, optionally cleaning up matching A/AAAA/CNAME DNS records.
func (h *CaddySitesHandler) Delete(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	cleanupDNS := strings.EqualFold(c.Query("cleanup_dns"), "true") || c.Query("cleanup_dns") == "1"
	q := requestStore(c, h.Store)
	site, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}

	var dnsCleaned int
	if cleanupDNS && site.PlatformCredentialID.Valid {
		dnsCleaned = h.cleanupSiteDNSRecords(c.Request.Context(), tenant, site)
	}
	if err := q.DeleteCaddySite(c.Request.Context(), store.DeleteCaddySiteParams{TenantID: tenant, ID: id}); err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITE_DELETE_FAILED")
		return
	}
	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		_, _ = client.Do(ctx, agentd.OpSiteClear, map[string]any{"site_key": site.SiteKey})
		cancel()
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true, "dns_cleaned": dnsCleaned})
}

func (h *CaddySitesHandler) cleanupSiteDNSRecords(ctx context.Context, tenant int64, site store.CaddySite) int {
	if h.PlatformPool == nil || h.Secrets == nil || !site.PlatformCredentialID.Valid {
		return 0
	}
	credRow, err := db.Queries(h.PlatformPool).PlatformGetPlatformDNSCredential(ctx, store.PlatformGetPlatformDNSCredentialParams{
		TenantID: tenant,
		ID:       site.PlatformCredentialID.Int64,
	})
	if err != nil {
		return 0
	}
	dec, err := h.Secrets.DecryptString(credRow.EncryptedSecret)
	if err != nil {
		return 0
	}
	var creds dnsprovider.Credentials
	if json.Unmarshal([]byte(dec), &creds) != nil {
		return 0
	}
	manager, err := dnsprovider.NewRecordManager(credRow.Provider, creds)
	if err != nil {
		return 0
	}
	zone := dnsprovider.Zone{ID: site.DnsZoneID, Name: site.DnsZoneName}
	if zone.ID == "" || zone.Name == "" {
		z, err := manager.Probe(ctx, site.Domain)
		if err != nil {
			return 0
		}
		zone = z
	}
	existing, err := manager.List(ctx, zone)
	if err != nil {
		return 0
	}
	hosts := map[string]struct{}{caddysite.NormalizeFQDN(site.Domain): {}}
	for _, a := range site.Aliases {
		if na := caddysite.NormalizeFQDN(a); na != "" {
			hosts[na] = struct{}{}
		}
	}
	cleaned := 0
	for _, r := range existing {
		if _, matchHost := hosts[caddysite.NormalizeFQDN(r.Name)]; !matchHost {
			continue
		}
		// Strictly only delete A/AAAA/CNAME pointing to this urMail server; never touch MX/TXT/NS.
		if !h.matchesServerTarget(r) {
			continue
		}
		if manager.Delete(ctx, zone, r) == nil {
			cleaned++
		}
	}
	return cleaned
}

func (h *CaddySitesHandler) matchesServerTarget(r dnsprovider.RemoteRecord) bool {
	val := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Value)), ".")
	switch r.Type {
	case dnsprovider.RecordTypeA:
		return h.PublicIPv4 != "" && val == strings.TrimSpace(h.PublicIPv4)
	case dnsprovider.RecordTypeAAAA:
		return h.PublicIPv6 != "" && val == strings.TrimSpace(h.PublicIPv6)
	case dnsprovider.RecordTypeCNAME:
		return h.MyHostname != "" && val == caddysite.NormalizeFQDN(h.MyHostname)
	default:
		return false
	}
}

// Preview validates a site configuration, renders its Caddyfile block, and runs Caddy /adapt.
func (h *CaddySitesHandler) Preview(c *gin.Context) {
	var input caddySiteInput
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	if err := h.validateSiteInput(c.Request.Context(), &input, true); err != nil {
		authError(c, http.StatusBadRequest, err.Error())
		return
	}
	var snapOpts nginx.Snapshot
	client := h.agentClient()
	if client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		capResp, capErr := client.Do(ctx, agentd.OpCaddyCapabilities, map[string]any{})
		cancel()
		if capErr == nil && capResp != nil {
			var caps struct {
				Coraza    bool `json:"coraza"`
				RateLimit bool `json:"ratelimit"`
			}
			if json.Unmarshal([]byte(capResp.Stdout), &caps) == nil {
				snapOpts.CaddySupportsCoraza = caps.Coraza
				snapOpts.CaddySupportsRateLimit = caps.RateLimit
			}
		}
	}
	rendered := caddy.RenderCustomSiteBlock(siteToPreviewConfig(input), snapOpts)
	validated := false
	skipped := true
	if client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		resp, err := client.Do(ctx, agentd.OpCaddyValidate, map[string]any{"caddyfile": rendered})
		cancel()
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"valid":    false,
				"rendered": rendered,
				"error":    err.Error(),
			})
			return
		}
		validated = true
		skipped = resp != nil && strings.Contains(resp.Stdout, `"skipped":true`)
	}
	c.JSON(http.StatusOK, gin.H{
		"valid":     true,
		"validated": validated,
		"skipped":   skipped,
		"rendered":  rendered,
	})
}

func (h *CaddySitesHandler) desiredWebRecords(domain string, aliases []string, recordType string, proxied bool) []dnsprovider.Record {
	hosts := []string{caddysite.NormalizeFQDN(domain)}
	for _, a := range aliases {
		if na := caddysite.NormalizeFQDN(a); na != "" {
			hosts = append(hosts, na)
		}
	}
	records := make([]dnsprovider.Record, 0, len(hosts)*2)
	for _, host := range hosts {
		isApex := !strings.Contains(strings.TrimPrefix(host, "*."), ".") || h.isZoneApex(host)
		if recordType == "cname" && !isApex && h.MyHostname != "" {
			records = append(records, dnsprovider.Record{
				Type:     dnsprovider.RecordTypeCNAME,
				Name:     host,
				Value:    caddysite.NormalizeFQDN(h.MyHostname),
				TTL:      dnsprovider.DefaultTTL,
				Category: dnsprovider.CategoryWeb,
				Proxied:  proxied,
			})
			continue
		}
		if h.PublicIPv4 != "" {
			records = append(records, dnsprovider.Record{
				Type:     dnsprovider.RecordTypeA,
				Name:     host,
				Value:    h.PublicIPv4,
				TTL:      dnsprovider.DefaultTTL,
				Category: dnsprovider.CategoryWeb,
				Proxied:  proxied,
			})
		}
		if h.PublicIPv6 != "" {
			records = append(records, dnsprovider.Record{
				Type:     dnsprovider.RecordTypeAAAA,
				Name:     host,
				Value:    h.PublicIPv6,
				TTL:      dnsprovider.DefaultTTL,
				Category: dnsprovider.CategoryWeb,
				Proxied:  proxied,
			})
		}
	}
	return records
}

func (h *CaddySitesHandler) isZoneApex(host string) bool {
	return len(strings.Split(host, ".")) <= 2
}

// DNSProbe matches platform DNS credentials / managed zones and computes a diff preview.
func (h *CaddySitesHandler) DNSProbe(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input struct {
		Domain               string   `json:"domain"`
		Aliases              []string `json:"aliases"`
		DNSRecordType        string   `json:"dns_record_type"`
		CloudflareProxied    bool     `json:"cloudflare_proxied"`
		PlatformCredentialID *int64   `json:"platform_credential_id"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	domain := caddysite.NormalizeFQDN(input.Domain)
	if err := caddysite.ValidateFQDN(domain); err != nil {
		authError(c, http.StatusBadRequest, err.Error())
		return
	}
	_, _, mailHosts, mxTargets := h.loadMailDomainContext(c.Request.Context())
	proxyAllowed := caddysite.ValidateCloudflareProxyAllowed(domain, mailHosts, mxTargets) == nil
	for _, a := range input.Aliases {
		if caddysite.ValidateCloudflareProxyAllowed(a, mailHosts, mxTargets) != nil {
			proxyAllowed = false
			break
		}
	}
	if input.CloudflareProxied && !proxyAllowed {
		authError(c, http.StatusBadRequest, "CADDY_SITE_MAIL_HOST_PROXY_FORBIDDEN")
		return
	}

	desired := h.desiredWebRecords(domain, input.Aliases, input.DNSRecordType, input.CloudflareProxied)
	var matchedCred gin.H
	var plan *dnsprovider.RecordPlan
	if h.PlatformPool != nil && h.Secrets != nil {
		q := db.Queries(h.PlatformPool)
		creds, _ := q.ListPlatformDNSCredentials(c.Request.Context(), tenant)
		for _, cr := range creds {
			if input.PlatformCredentialID != nil && *input.PlatformCredentialID > 0 && cr.ID != *input.PlatformCredentialID {
				continue
			}
			if !cr.Enabled {
				continue
			}
			full, err := q.PlatformGetPlatformDNSCredential(c.Request.Context(), store.PlatformGetPlatformDNSCredentialParams{
				TenantID: tenant,
				ID:       cr.ID,
			})
			if err != nil {
				continue
			}
			dec, err := h.Secrets.DecryptString(full.EncryptedSecret)
			if err != nil {
				continue
			}
			var secret dnsprovider.Credentials
			if json.Unmarshal([]byte(dec), &secret) != nil {
				continue
			}
			mgr, err := dnsprovider.NewRecordManager(full.Provider, secret)
			if err != nil {
				continue
			}
			zone, ok := probeMatchingZone(c.Request.Context(), mgr, domain)
			if !ok {
				continue
			}
			matchedCred = gin.H{
				"id":        cr.ID,
				"name":      cr.Name,
				"provider":  cr.Provider,
				"zone_id":   zone.ID,
				"zone_name": zone.Name,
			}
			if existing, listErr := mgr.List(c.Request.Context(), zone); listErr == nil {
				existingPlain := make([]dnsprovider.Record, 0, len(existing))
				for _, er := range existing {
					existingPlain = append(existingPlain, er.Record)
				}
				p := dnsprovider.DiffRecords(existingPlain, desired)
				plan = &p
			}
			break
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"proxy_allowed":      proxyAllowed,
		"desired_records":    desired,
		"matched_credential": matchedCred,
		"plan":               plan,
	})
}

// DNSSync applies the site's desired web DNS records to the bound platform DNS credential.
func (h *CaddySitesHandler) DNSSync(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	if h.PlatformPool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "DNS_SYNC_UNAVAILABLE")
		return
	}
	q := db.Queries(h.PlatformPool)
	site, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}
	if !site.PlatformCredentialID.Valid {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_REQUIRED")
		return
	}
	_, _, mailHosts, mxTargets := h.loadMailDomainContext(c.Request.Context())
	if site.CloudflareProxied {
		if err := caddysite.ValidateCloudflareProxyAllowed(site.Domain, mailHosts, mxTargets); err != nil {
			authError(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	credRow, err := q.PlatformGetPlatformDNSCredential(c.Request.Context(), store.PlatformGetPlatformDNSCredentialParams{
		TenantID: tenant,
		ID:       site.PlatformCredentialID.Int64,
	})
	if err != nil {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_UNAVAILABLE")
		return
	}
	dec, err := h.Secrets.DecryptString(credRow.EncryptedSecret)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DNS_CREDENTIAL_DECRYPT_FAILED")
		return
	}
	var creds dnsprovider.Credentials
	if json.Unmarshal([]byte(dec), &creds) != nil {
		authError(c, http.StatusInternalServerError, "DNS_CREDENTIAL_INVALID")
		return
	}
	mgr, err := dnsprovider.NewRecordManager(credRow.Provider, creds)
	if err != nil {
		authError(c, http.StatusBadRequest, err.Error())
		return
	}
	zone := dnsprovider.Zone{ID: site.DnsZoneID, Name: site.DnsZoneName}
	if zone.ID == "" || zone.Name == "" {
		z, ok := probeMatchingZone(c.Request.Context(), mgr, site.Domain)
		if !ok {
			authError(c, http.StatusBadRequest, "DNS_ZONE_NOT_FOUND")
			return
		}
		zone = z
	}
	existing, err := mgr.List(c.Request.Context(), zone)
	if err != nil {
		authError(c, http.StatusBadGateway, "DNS_PROVIDER_LIST_FAILED")
		return
	}

	desired := h.desiredWebRecords(site.Domain, site.Aliases, site.DnsRecordType, site.CloudflareProxied)
	applied := 0
	for _, want := range desired {
		var matched *dnsprovider.RemoteRecord
		for i := range existing {
			if strings.EqualFold(existing[i].Name, want.Name) && existing[i].Type == want.Type {
				matched = &existing[i]
				break
			}
		}
		if matched == nil {
			if _, err := mgr.Create(c.Request.Context(), zone, want); err != nil {
				authError(c, http.StatusBadGateway, "DNS_PROVIDER_CREATE_FAILED")
				return
			}
			applied++
			continue
		}
		if matched.Value != want.Value || matched.Proxied != dnsprovider.EffectiveProxied(want, mailHosts) {
			if _, err := mgr.Update(c.Request.Context(), zone, *matched, want); err != nil {
				authError(c, http.StatusBadGateway, "DNS_PROVIDER_UPDATE_FAILED")
				return
			}
			applied++
		}
	}

	detailJSON, _ := json.Marshal(map[string]any{"synced": applied, "proxied": site.CloudflareProxied})
	_ = q.UpdateCaddySiteDNSHealth(c.Request.Context(), store.UpdateCaddySiteDNSHealthParams{
		TenantID:        tenant,
		ID:              site.ID,
		DnsHealthStatus: "healthy",
		DnsHealthDetail: detailJSON,
	})
	c.JSON(http.StatusOK, gin.H{"synced": applied, "health_status": "healthy"})
}

// DNSCheck runs a live proxy-aware DNS verification for a custom site.
func (h *CaddySitesHandler) DNSCheck(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	q := db.Queries(h.PlatformPool)
	site, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}

	hosts := append([]string{site.Domain}, site.Aliases...)
	checks := make([]gin.H, 0, len(hosts))
	status := "healthy"

	if site.CloudflareProxied && site.PlatformCredentialID.Valid && h.Secrets != nil {
		credRow, cErr := q.PlatformGetPlatformDNSCredential(c.Request.Context(), store.PlatformGetPlatformDNSCredentialParams{
			TenantID: tenant,
			ID:       site.PlatformCredentialID.Int64,
		})
		if cErr == nil && credRow.Provider == "cloudflare" {
			if dec, dErr := h.Secrets.DecryptString(credRow.EncryptedSecret); dErr == nil {
				var creds dnsprovider.Credentials
				if json.Unmarshal([]byte(dec), &creds) == nil {
					if mgr, mErr := dnsprovider.NewRecordManager(credRow.Provider, creds); mErr == nil {
						zone := dnsprovider.Zone{ID: site.DnsZoneID, Name: site.DnsZoneName}
						if zone.ID == "" {
							zone, _ = probeMatchingZone(c.Request.Context(), mgr, site.Domain)
						}
						if existing, lErr := mgr.List(c.Request.Context(), zone); lErr == nil {
							for _, host := range hosts {
								nh := caddysite.NormalizeFQDN(host)
								found := false
								proxiedOK := false
								for _, er := range existing {
									if caddysite.NormalizeFQDN(er.Name) == nh && h.matchesServerTarget(er) {
										found = true
										proxiedOK = er.Proxied
										break
									}
								}
								recStatus := "ok"
								if !found {
									recStatus = "missing"
									status = "drifted"
								} else if !proxiedOK {
									recStatus = "warning"
									if status == "healthy" {
										status = "warning"
									}
								}
								checks = append(checks, gin.H{"host": nh, "status": recStatus, "proxied": proxiedOK})
							}
						}
					}
				}
			}
		}
	}

	if len(checks) == 0 {
		res := h.resolver()
		for _, host := range hosts {
			nh := caddysite.NormalizeFQDN(host)
			ips, lookupErr := res.LookupA(c.Request.Context(), nh)
			if v6s, v6Err := res.LookupAAAA(c.Request.Context(), nh); v6Err == nil {
				ips = append(ips, v6s...)
			} else if lookupErr != nil {
				lookupErr = v6Err
			}
			recStatus := "missing"
			if len(ips) > 0 || lookupErr == nil {
				for _, ip := range ips {
					if h.PublicIPv4 != "" && ip.String() == h.PublicIPv4 {
						recStatus = "ok"
						break
					}
					if h.PublicIPv6 != "" && ip.String() == h.PublicIPv6 {
						recStatus = "ok"
						break
					}
				}
				if recStatus != "ok" && len(ips) > 0 {
					recStatus = "mismatch"
				}
			}
			if recStatus != "ok" {
				status = "drifted"
			}
			checks = append(checks, gin.H{"host": nh, "status": recStatus, "proxied": false})
		}
	}

	detailJSON, _ := json.Marshal(map[string]any{"checks": checks})
	_ = q.UpdateCaddySiteDNSHealth(c.Request.Context(), store.UpdateCaddySiteDNSHealthParams{
		TenantID:        tenant,
		ID:              site.ID,
		DnsHealthStatus: status,
		DnsHealthDetail: detailJSON,
	})
	c.JSON(http.StatusOK, gin.H{"health_status": status, "checks": checks})
}

// DeployZip receives an uploaded ZIP archive and forwards it to agentd for atomic extraction.
func (h *CaddySitesHandler) DeployZip(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	q := requestStore(c, h.Store)
	site, err := q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}
	client := h.agentClient()
	if client == nil {
		authError(c, http.StatusServiceUnavailable, "AGENT_UNAVAILABLE")
		return
	}

	fh, err := c.FormFile("file")
	if err != nil {
		authError(c, http.StatusBadRequest, "SITE_ZIP_FILE_REQUIRED")
		return
	}
	if fh.Size > 100*1024*1024 {
		authError(c, http.StatusRequestEntityTooLarge, "SITE_ZIP_TOO_LARGE")
		return
	}
	f, err := fh.Open()
	if err != nil {
		authError(c, http.StatusBadRequest, "SITE_ZIP_OPEN_FAILED")
		return
	}
	defer func() { _ = f.Close() }()

	zipBytes, err := io.ReadAll(io.LimitReader(f, 100*1024*1024+1))
	if err != nil || len(zipBytes) > 100*1024*1024 {
		authError(c, http.StatusRequestEntityTooLarge, "SITE_ZIP_TOO_LARGE")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	resp, agentErr := client.Do(ctx, agentd.OpSiteDeployZip, map[string]any{
		"site_key":   site.SiteKey,
		"zip_base64": base64.StdEncoding.EncodeToString(zipBytes),
	})
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadRequest, "SITE_ZIP_DEPLOY_FAILED")
		return
	}
	var out any
	if resp != nil {
		_ = json.Unmarshal([]byte(resp.Stdout), &out)
	}
	c.JSON(http.StatusOK, gin.H{"deployed": true, "result": out})
}

// ListFiles lists static files deployed for a custom site.
func (h *CaddySitesHandler) ListFiles(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	site, err := requestStore(c, h.Store).GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}
	client := h.agentClient()
	if client == nil {
		c.JSON(http.StatusOK, gin.H{"site_key": site.SiteKey, "file_count": 0, "total_bytes": 0, "files": []any{}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	resp, agentErr := client.Do(ctx, agentd.OpSiteListFiles, map[string]any{"site_key": site.SiteKey})
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadGateway, "SITE_LIST_FILES_FAILED")
		return
	}
	var out any
	if resp != nil {
		_ = json.Unmarshal([]byte(resp.Stdout), &out)
	}
	c.JSON(http.StatusOK, out)
}

// ClearFiles deletes all static files for a custom site.
func (h *CaddySitesHandler) ClearFiles(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	site, err := requestStore(c, h.Store).GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}
	client := h.agentClient()
	if client == nil {
		authError(c, http.StatusServiceUnavailable, "AGENT_UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	_, agentErr := client.Do(ctx, agentd.OpSiteClear, map[string]any{"site_key": site.SiteKey})
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadGateway, "SITE_CLEAR_FAILED")
		return
	}
	c.JSON(http.StatusOK, gin.H{"cleared": true})
}

// Toggle enables or disables a custom Caddy site and schedules config reconcile.
func (h *CaddySitesHandler) Toggle(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Enabled == nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	var actorID pgtype.Int8
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		actorID = pgtype.Int8{Int64: access.UserID, Valid: true}
	}
	q := requestStore(c, h.Store)
	site, err := q.ToggleCaddySiteEnabled(c.Request.Context(), store.ToggleCaddySiteEnabledParams{
		TenantID:  tenant,
		ID:        id,
		Enabled:   *input.Enabled,
		UpdatedBy: actorID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_TOGGLE_FAILED")
		return
	}
	routes, _ := q.ListCaddySiteRoutes(c.Request.Context(), store.ListCaddySiteRoutesParams{TenantID: tenant, SiteID: site.ID})
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"site": serializeCaddySite(site, routes)})
}

// Capabilities queries Caddy runtime capabilities (Coraza WAF, rate-limit, admin API) via agentd.
func (h *CaddySitesHandler) Capabilities(c *gin.Context) {
	fallback := gin.H{
		"coraza":                false,
		"ratelimit":             false,
		"caddy_admin_available": false,
	}
	client := h.agentClient()
	if client == nil {
		c.JSON(http.StatusOK, fallback)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	resp, err := client.Do(ctx, opCaddyCapabilities, map[string]any{})
	cancel()
	if err != nil || resp == nil {
		c.JSON(http.StatusOK, fallback)
		return
	}
	var out map[string]any
	if json.Unmarshal([]byte(resp.Stdout), &out) != nil || out == nil {
		c.JSON(http.StatusOK, fallback)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListeningPorts returns current local listening TCP ports via agentd.
func (h *CaddySitesHandler) ListeningPorts(c *gin.Context) {
	client := h.agentClient()
	if client == nil {
		c.JSON(http.StatusOK, gin.H{"ports": []any{}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	resp, err := client.Do(ctx, opSystemListeningPorts, map[string]any{})
	cancel()
	if err != nil {
		authError(c, http.StatusBadGateway, "SYSTEM_LISTENING_PORTS_FAILED")
		return
	}
	var out any
	if resp != nil {
		_ = json.Unmarshal([]byte(resp.Stdout), &out)
	}
	if out == nil {
		out = gin.H{"ports": []any{}}
	}
	c.JSON(http.StatusOK, out)
}

// IssueSSL issues an ACME certificate for the site's domain and aliases, binds it, and triggers reconcile.
func (h *CaddySitesHandler) IssueSSL(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	var site store.CaddySite
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		site, txErr = q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
		return txErr
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_LOAD_FAILED")
		return
	}

	primary := caddysite.NormalizeFQDN(site.Domain)
	sans := make([]string, 0, len(site.Aliases)+1)
	sans = append(sans, primary)
	for _, a := range site.Aliases {
		na := caddysite.NormalizeFQDN(a)
		if na != "" && na != primary {
			sans = append(sans, na)
		}
	}
	source := "acme_http01"
	if site.PlatformCredentialID.Valid || site.CloudflareProxied {
		source = "acme_dns01"
	}

	var certRow store.UpsertTLSCertificateRow
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		certRow, txErr = q.UpsertTLSCertificate(c.Request.Context(), store.UpsertTLSCertificateParams{
			TenantID:             tenant,
			Name:                 primary,
			Usage:                "web",
			PrimaryDomain:        primary,
			Sans:                 sans,
			Source:               source,
			PlatformCredentialID: site.PlatformCredentialID,
			Status:               "pending",
			AutoRenew:            true,
		})
		return txErr
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_SAVE_FAILED")
		return
	}

	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
		_, agentErr := client.Do(ctx, agentd.OpCertificateManage, map[string]any{
			"action":         "issue",
			"certificate_id": certRow.ID,
		})
		cancel()
		if agentErr != nil {
			zap.L().Warn("agent caddy-site ssl issue failed", zap.Int64("certificate_id", certRow.ID), zap.Error(agentErr))
			authError(c, http.StatusBadGateway, "CERTIFICATE_ISSUE_FAILED")
			return
		}
	}

	var actorID pgtype.Int8
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		actorID = pgtype.Int8{Int64: access.UserID, Valid: true}
	}
	var updatedSite store.CaddySite
	var routes []store.CaddySiteRoute
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		updatedSite, txErr = q.BindCaddySiteCertificate(c.Request.Context(), store.BindCaddySiteCertificateParams{
			TenantID:      tenant,
			ID:            site.ID,
			TlsMode:       "certificate",
			CertificateID: pgtype.Int8{Int64: certRow.ID, Valid: true},
			UpdatedBy:     actorID,
		})
		if txErr != nil {
			return txErr
		}
		routes, _ = q.ListCaddySiteRoutes(c.Request.Context(), store.ListCaddySiteRoutesParams{TenantID: tenant, SiteID: updatedSite.ID})
		return nil
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITE_BIND_CERT_FAILED")
		return
	}
	if h.Reconcile != nil {
		h.Reconcile.Trigger()
	}
	c.JSON(http.StatusOK, gin.H{
		"site":           serializeCaddySite(updatedSite, routes),
		"certificate_id": certRow.ID,
		"source":         source,
	})
}

// UploadSSL validates and installs a custom PEM certificate/key pair and binds it to the site.
func (h *CaddySitesHandler) UploadSSL(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	var input struct {
		CertPEM string `json:"cert_pem"`
		KeyPEM  string `json:"key_pem"`
	}
	if c.ShouldBindJSON(&input) != nil || h.Secrets == nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	certPEM := strings.TrimSpace(input.CertPEM)
	keyPEM := strings.TrimSpace(input.KeyPEM)
	if _, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM)); err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_KEY_PAIR_INVALID")
		return
	}
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_PEM_INVALID")
		return
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_PEM_INVALID")
		return
	}

	var site store.CaddySite
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		site, txErr = q.GetCaddySite(c.Request.Context(), store.GetCaddySiteParams{TenantID: tenant, ID: id})
		return txErr
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_LOAD_FAILED")
		return
	}

	primary := caddysite.NormalizeFQDN(leaf.Subject.CommonName)
	if primary == "" && len(leaf.DNSNames) > 0 {
		primary = caddysite.NormalizeFQDN(leaf.DNSNames[0])
	}
	if primary == "" {
		primary = caddysite.NormalizeFQDN(site.Domain)
	}
	encKey, err := h.Secrets.EncryptString(keyPEM)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_ENCRYPT_FAILED")
		return
	}
	status := "active"
	if time.Now().After(leaf.NotAfter) {
		status = "expired"
	}
	sans := make([]string, 0, len(leaf.DNSNames))
	for _, n := range leaf.DNSNames {
		if nn := caddysite.NormalizeFQDN(n); nn != "" {
			sans = append(sans, nn)
		}
	}

	var certRow store.UpsertTLSCertificateRow
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		certRow, txErr = q.UpsertTLSCertificate(c.Request.Context(), store.UpsertTLSCertificateParams{
			TenantID:      tenant,
			Name:          primary,
			Usage:         "web",
			PrimaryDomain: primary,
			Sans:          sans,
			Source:        "uploaded",
			Issuer:        leaf.Issuer.CommonName,
			NotBefore:     leaf.NotBefore.UTC().UnixMicro(),
			NotAfter:      leaf.NotAfter.UTC().UnixMicro(),
			Status:        status,
			AutoRenew:     false,
			CertPem:       certPEM,
			KeyPemEnc:     pgtype.Text{String: encKey, Valid: true},
		})
		return txErr
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_SAVE_FAILED")
		return
	}

	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		_, agentErr := client.Do(ctx, agentd.OpCertificateManage, map[string]any{
			"action":         "upload",
			"certificate_id": certRow.ID,
		})
		cancel()
		if agentErr != nil {
			zap.L().Warn("agent caddy-site ssl upload failed", zap.Int64("certificate_id", certRow.ID), zap.Error(agentErr))
			authError(c, http.StatusBadGateway, "CERTIFICATE_INSTALL_FAILED")
			return
		}
	}

	var actorID pgtype.Int8
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		actorID = pgtype.Int8{Int64: access.UserID, Valid: true}
	}
	var updatedSite store.CaddySite
	var routes []store.CaddySiteRoute
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		updatedSite, txErr = q.BindCaddySiteCertificate(c.Request.Context(), store.BindCaddySiteCertificateParams{
			TenantID:      tenant,
			ID:            site.ID,
			TlsMode:       "certificate",
			CertificateID: pgtype.Int8{Int64: certRow.ID, Valid: true},
			UpdatedBy:     actorID,
		})
		if txErr != nil {
			return txErr
		}
		routes, _ = q.ListCaddySiteRoutes(c.Request.Context(), store.ListCaddySiteRoutesParams{TenantID: tenant, SiteID: updatedSite.ID})
		return nil
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CADDY_SITE_BIND_CERT_FAILED")
		return
	}
	if h.Reconcile != nil {
		h.Reconcile.Trigger()
	}
	c.JSON(http.StatusOK, gin.H{
		"site":           serializeCaddySite(updatedSite, routes),
		"certificate_id": certRow.ID,
		"status":         status,
	})
}

func loadTLSCertMap(ctx context.Context, q *store.Queries, tenant int64) map[int64]store.TLSCertificateListItem {
	if q == nil {
		return nil
	}
	certs, err := q.ListTLSCertificates(ctx, tenant)
	if err != nil || len(certs) == 0 {
		return nil
	}
	out := make(map[int64]store.TLSCertificateListItem, len(certs))
	for _, cert := range certs {
		out[cert.ID] = cert
	}
	return out
}

func marshalJSONPtrOrDefault[T any](v *T, def string) []byte {
	if v == nil {
		return []byte(def)
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return []byte(def)
	}
	return b
}

func marshalJSONPtrOrFallback[T any](v *T, existing []byte, def string) []byte {
	if v != nil {
		return marshalJSONPtrOrDefault(v, def)
	}
	if len(existing) > 0 {
		return existing
	}
	return []byte(def)
}

func marshalJSONSliceOrDefault[T any](v []T, def string) []byte {
	if v == nil {
		return []byte(def)
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return []byte(def)
	}
	return b
}

func marshalJSONSliceOrFallback[T any](v []T, existing []byte, def string) []byte {
	if v != nil {
		return marshalJSONSliceOrDefault(v, def)
	}
	if len(existing) > 0 {
		return existing
	}
	return []byte(def)
}

// Ensure net package is used for future IP validation.
var _ = net.ParseIP
