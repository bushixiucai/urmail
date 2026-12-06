package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	SiteKey              string                `json:"site_key"`
	Domain               string                `json:"domain"`
	Aliases              []string              `json:"aliases"`
	RedirectAliases      bool                  `json:"redirect_aliases"`
	Enabled              *bool                 `json:"enabled"`
	Mode                 string                `json:"mode"`
	StaticSPAFallback    bool                  `json:"static_spa_fallback"`
	StaticBrowse         bool                  `json:"static_browse"`
	StaticIndexFiles     []string              `json:"static_index_files"`
	UpstreamURL          string                `json:"upstream_url"`
	PreserveHost         bool                  `json:"preserve_host"`
	InsecureSkipVerify   bool                  `json:"insecure_skip_verify"`
	ExtraHeadersUp       map[string]string     `json:"extra_headers_up"`
	ExtraHeadersDown     map[string]string     `json:"extra_headers_down"`
	TLSMode              string                `json:"tls_mode"`
	CertificateID        *int64                `json:"certificate_id"`
	CustomDirectives     string                `json:"custom_directives"`
	DNSMode              string                `json:"dns_mode"`
	DNSRecordType        string                `json:"dns_record_type"`
	CloudflareProxied    bool                  `json:"cloudflare_proxied"`
	PlatformCredentialID *int64                `json:"platform_credential_id"`
	DNSZoneName          string                `json:"dns_zone_name"`
	DNSZoneID            string                `json:"dns_zone_id"`
	Routes               []caddySiteRouteInput `json:"routes"`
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
	return nginx.CustomSiteConfig{
		SiteKey:            input.SiteKey,
		Domain:             input.Domain,
		Aliases:            input.Aliases,
		RedirectAliases:    input.RedirectAliases,
		Mode:               input.Mode,
		StaticSPAFallback:  input.StaticSPAFallback,
		StaticBrowse:       input.StaticBrowse,
		StaticIndexFiles:   input.StaticIndexFiles,
		UpstreamURL:        strings.TrimSpace(input.UpstreamURL),
		PreserveHost:       input.PreserveHost,
		InsecureSkipVerify: input.InsecureSkipVerify,
		ExtraHeadersUp:     input.ExtraHeadersUp,
		ExtraHeadersDown:   input.ExtraHeadersDown,
		TLSMode:            input.TLSMode,
		CustomDirectives:   input.CustomDirectives,
		Routes:             routes,
	}
}

func serializeCaddySite(s store.CaddySite, routes []store.CaddySiteRoute) gin.H {
	var headersUp, headersDown map[string]string
	_ = json.Unmarshal(s.ExtraHeadersUp, &headersUp)
	_ = json.Unmarshal(s.ExtraHeadersDown, &headersDown)
	var healthDetail any
	if len(s.DnsHealthDetail) > 0 {
		_ = json.Unmarshal(s.DnsHealthDetail, &healthDetail)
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
		"id":                     s.ID,
		"site_key":               s.SiteKey,
		"domain":                 s.Domain,
		"aliases":                s.Aliases,
		"redirect_aliases":       s.RedirectAliases,
		"enabled":                s.Enabled,
		"mode":                   s.Mode,
		"static_spa_fallback":    s.StaticSpaFallback,
		"static_browse":          s.StaticBrowse,
		"static_index_files":     s.StaticIndexFiles,
		"upstream_url":           s.UpstreamUrl,
		"preserve_host":          s.PreserveHost,
		"insecure_skip_verify":   s.InsecureSkipVerify,
		"extra_headers_up":       headersUp,
		"extra_headers_down":     headersDown,
		"tls_mode":               s.TlsMode,
		"certificate_id":         certID,
		"custom_directives":      s.CustomDirectives,
		"dns_mode":               s.DnsMode,
		"dns_record_type":        s.DnsRecordType,
		"cloudflare_proxied":     s.CloudflareProxied,
		"platform_credential_id": credID,
		"dns_zone_name":          s.DnsZoneName,
		"dns_zone_id":            s.DnsZoneID,
		"dns_health_status":      s.DnsHealthStatus,
		"dns_last_checked_at":    pgTimePtr(s.DnsLastCheckedAt),
		"dns_health_detail":      healthDetail,
		"routes":                 routeList,
		"created_at":             pgTimePtr(s.CreatedAt),
		"updated_at":             pgTimePtr(s.UpdatedAt),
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
	items := make([]gin.H, 0, len(sites))
	for _, s := range sites {
		if pp.Query != "" {
			if !strings.Contains(strings.ToLower(s.Domain), pp.Query) &&
				!strings.Contains(strings.ToLower(s.SiteKey), pp.Query) &&
				!strings.Contains(strings.ToLower(s.Mode), pp.Query) {
				continue
			}
		}
		routes, _ := q.ListCaddySiteRoutes(c.Request.Context(), tenant, s.ID)
		items = append(items, serializeCaddySite(s, routes))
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
	site, err := q.GetCaddySite(c.Request.Context(), tenant, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
			return
		}
		authError(c, http.StatusInternalServerError, "CADDY_SITE_LOAD_FAILED")
		return
	}
	routes, _ := q.ListCaddySiteRoutes(c.Request.Context(), tenant, site.ID)
	c.JSON(http.StatusOK, gin.H{"site": serializeCaddySite(site, routes)})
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
	site, err := q.CreateCaddySite(c.Request.Context(), store.CreateCaddySiteParams{
		TenantID:             tenant,
		SiteKey:              input.SiteKey,
		Domain:               input.Domain,
		Aliases:              input.Aliases,
		RedirectAliases:      input.RedirectAliases,
		Enabled:              enabled,
		Mode:                 input.Mode,
		StaticSpaFallback:    input.StaticSPAFallback,
		StaticBrowse:         input.StaticBrowse,
		StaticIndexFiles:     indexFiles,
		UpstreamUrl:          strings.TrimSpace(input.UpstreamURL),
		PreserveHost:         input.PreserveHost,
		InsecureSkipVerify:   input.InsecureSkipVerify,
		ExtraHeadersUp:       headersUpJSON,
		ExtraHeadersDown:     headersDownJSON,
		TlsMode:              input.TLSMode,
		CertificateID:        certID,
		CustomDirectives:     input.CustomDirectives,
		DnsMode:              input.DNSMode,
		DnsRecordType:        input.DNSRecordType,
		CloudflareProxied:    input.CloudflareProxied,
		PlatformCredentialID: credID,
		DnsZoneName:          strings.TrimSpace(input.DNSZoneName),
		DnsZoneID:            strings.TrimSpace(input.DNSZoneID),
		CreatedBy:            actorID,
		UpdatedBy:            actorID,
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
	existing, err := q.GetCaddySite(c.Request.Context(), tenant, id)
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

	site, err := q.UpdateCaddySite(c.Request.Context(), store.UpdateCaddySiteParams{
		TenantID:             tenant,
		ID:                   id,
		Domain:               input.Domain,
		Aliases:              input.Aliases,
		RedirectAliases:      input.RedirectAliases,
		Enabled:              enabled,
		Mode:                 input.Mode,
		StaticSpaFallback:    input.StaticSPAFallback,
		StaticBrowse:         input.StaticBrowse,
		StaticIndexFiles:     indexFiles,
		UpstreamUrl:          strings.TrimSpace(input.UpstreamURL),
		PreserveHost:         input.PreserveHost,
		InsecureSkipVerify:   input.InsecureSkipVerify,
		ExtraHeadersUp:       headersUpJSON,
		ExtraHeadersDown:     headersDownJSON,
		TlsMode:              input.TLSMode,
		CertificateID:        certID,
		CustomDirectives:     input.CustomDirectives,
		DnsMode:              input.DNSMode,
		DnsRecordType:        input.DNSRecordType,
		CloudflareProxied:    input.CloudflareProxied,
		PlatformCredentialID: credID,
		DnsZoneName:          strings.TrimSpace(input.DNSZoneName),
		DnsZoneID:            strings.TrimSpace(input.DNSZoneID),
		UpdatedBy:            actorID,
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
	if err := q.DeleteCaddySiteRoutes(ctx, tenantID, siteID); err != nil {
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
	site, err := q.GetCaddySite(c.Request.Context(), tenant, id)
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}

	var dnsCleaned int
	if cleanupDNS && site.PlatformCredentialID.Valid {
		dnsCleaned = h.cleanupSiteDNSRecords(c.Request.Context(), tenant, site)
	}
	if err := q.DeleteCaddySite(c.Request.Context(), tenant, id); err != nil {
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
	credRow, err := db.Queries(h.PlatformPool).PlatformGetPlatformDNSCredential(ctx, tenant, site.PlatformCredentialID.Int64)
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
	rendered := caddy.RenderCustomSiteBlock(siteToPreviewConfig(input))
	validated := false
	skipped := true
	if client := h.agentClient(); client != nil {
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
			full, err := q.PlatformGetPlatformDNSCredential(c.Request.Context(), tenant, cr.ID)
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
	site, err := q.GetCaddySite(c.Request.Context(), tenant, id)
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

	credRow, err := q.PlatformGetPlatformDNSCredential(c.Request.Context(), tenant, site.PlatformCredentialID.Int64)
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
	site, err := q.GetCaddySite(c.Request.Context(), tenant, id)
	if err != nil {
		authError(c, http.StatusNotFound, "CADDY_SITE_NOT_FOUND")
		return
	}

	hosts := append([]string{site.Domain}, site.Aliases...)
	checks := make([]gin.H, 0, len(hosts))
	status := "healthy"

	if site.CloudflareProxied && site.PlatformCredentialID.Valid && h.Secrets != nil {
		credRow, cErr := q.PlatformGetPlatformDNSCredential(c.Request.Context(), tenant, site.PlatformCredentialID.Int64)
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
	site, err := q.GetCaddySite(c.Request.Context(), tenant, id)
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
	site, err := requestStore(c, h.Store).GetCaddySite(c.Request.Context(), tenant, id)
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
	site, err := requestStore(c, h.Store).GetCaddySite(c.Request.Context(), tenant, id)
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

// Ensure net package is used for future IP validation.
var _ = net.ParseIP
