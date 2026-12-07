package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/store"
)

const dnsPreparedKey = "urmail.dns.prepared"

type preparedDNSCredential struct {
	Tenant, Domain                 int64
	Provider, Zone, ZoneID, Cipher string
	PlatformCredentialID           pgtype.Int8
	AutoVerify                     bool
}
type preparedDNSPlan struct {
	Tenant, Domain int64
	Draft          onboarding.Draft
}
type preparedDNSObservation struct {
	Tenant, Domain int64
	ID             pgtype.UUID
	Fence          int64
	Reason         string
}

// Preflight must run after authentication/CSRF/rate limiting and before
// RequireTenantTx. Provider reads finish before the business lock is acquired;
// only server-held ciphertext/public snapshots cross into the audited TX.
func (h *DNSPlanHandler) Preflight(c *gin.Context) {
	if !h.prepareDNS(c) {
		c.Abort()
		return
	}
	c.Next()
}
func (h *DNSPlanHandler) prepareDNS(c *gin.Context) bool {
	if _, exists := c.Get(middleware.ContextQueries); exists {
		authError(c, http.StatusServiceUnavailable, "DNS_PREPARATION_REQUIRED")
		return false
	}
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return false
	}
	uid, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	// This completed scalar query holds no transaction or advisory lock while
	// calling the provider. RequireTenantTx checks permissions again later.
	roleCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopeTenant, TenantID: tenant, ActorID: uid})
	if access := middleware.GetAdminAccess(c); access != nil {
		if !rbac.HasPermission(access.IsSuperAdmin, access.Permissions, rbac.PermDomainsWrite) || !domainAllowed(c, domain) {
			authError(c, http.StatusForbidden, "FORBIDDEN")
			return false
		}
	} else {
		role, err := db.Queries(h.Service.Pool.Pool).GetUserRoleForTenant(roleCtx, store.GetUserRoleForTenantParams{UserID: uid, TenantID: tenant})
		if err != nil || (role != "owner" && role != "admin") {
			authError(c, http.StatusForbidden, "FORBIDDEN")
			return false
		}
	}
	ctx, cancel := context.WithTimeout(roleCtx, 45*time.Second)
	defer cancel()
	switch {
	case c.Request.Method == http.MethodPut && strings.HasSuffix(c.FullPath(), "/dns/credentials"):
		var input struct {
			Provider             string                  `json:"provider"`
			Zone                 string                  `json:"zone"`
			Credentials          dnsprovider.Credentials `json:"credentials"`
			PlatformCredentialID *int64                  `json:"platform_credential_id"`
			AutoVerify           bool                    `json:"auto_verify"`
		}
		if c.ShouldBindJSON(&input) != nil || h.Service.Secrets == nil {
			authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
			return false
		}
		platCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: uid})
		d, err := db.Queries(h.Service.Pool.Pool).PlatformDNSDomain(platCtx, store.PlatformDNSDomainParams{TenantID: tenant, ID: domain})
		if err != nil || d.Status == "disabled" {
			authError(c, http.StatusForbidden, "DNS_ZONE_UNAUTHORIZED")
			return false
		}
		domainReady := d.Status == "active" && d.VerifiedAt != 0
		pendingAutoVerify := d.Status == "pending_dns" && input.AutoVerify
		if !domainReady && !pendingAutoVerify {
			authError(c, http.StatusForbidden, "DNS_ZONE_UNAUTHORIZED")
			return false
		}

		input.Zone = strings.TrimSpace(input.Zone)
		var zoneName string
		if input.Zone != "" {
			// MAIL-004: a provider zone may be typed in Unicode form. Normalize it
			// to the same lowercase A-label used for domains.fqdn so the ownership
			// comparison below cannot be bypassed or broken by an alias spelling.
			normalized, normErr := validation.NormalizeDomain(input.Zone)
			if normErr != nil {
				authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
				return false
			}
			zoneName = normalized
			if d.Fqdn != zoneName && !strings.HasSuffix(d.Fqdn, "."+zoneName) {
				authError(c, http.StatusForbidden, "DNS_ZONE_UNAUTHORIZED")
				return false
			}
		} else if input.PlatformCredentialID == nil {
			authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
			return false
		}

		var (
			provider       string
			creds          dnsprovider.Credentials
			cipher         string
			platformCredID pgtype.Int8
		)
		if input.PlatformCredentialID != nil {
			platCred, credErr := db.Queries(h.Service.Pool.Pool).PlatformGetPlatformDNSCredential(platCtx, store.PlatformGetPlatformDNSCredentialParams{
				TenantID: tenant,
				ID:       *input.PlatformCredentialID,
			})
			if credErr != nil {
				authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
				return false
			}
			plain, decErr := h.Service.Secrets.DecryptString(platCred.EncryptedSecret)
			if decErr != nil || json.Unmarshal([]byte(plain), &creds) != nil {
				authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
				return false
			}
			provider = platCred.Provider
			cipher = platCred.EncryptedSecret
			platformCredID = pgtype.Int8{Int64: platCred.ID, Valid: true}
		} else {
			provider = input.Provider
			creds = input.Credentials
			raw, marshalErr := json.Marshal(creds)
			if marshalErr != nil {
				authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
				return false
			}
			enc, encErr := h.Service.Secrets.EncryptString(string(raw))
			if encErr != nil {
				authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
				return false
			}
			cipher = enc
		}

		manager, err := h.Service.NewManager(provider, creds)
		if err != nil {
			authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
			return false
		}
		var zone dnsprovider.Zone
		if zoneName != "" {
			zone, err = manager.Probe(ctx, zoneName)
			if err != nil || zone.Name != zoneName {
				authError(c, http.StatusConflict, "DNS_ZONE_UNAVAILABLE")
				return false
			}
		} else {
			matchedZone, matched := probeMatchingZone(ctx, manager, d.Fqdn)
			if !matched {
				authError(c, http.StatusConflict, "DNS_ZONE_UNAVAILABLE")
				return false
			}
			zone = matchedZone
		}
		c.Set(dnsPreparedKey, preparedDNSCredential{
			Tenant:               tenant,
			Domain:               domain,
			Provider:             provider,
			Zone:                 zone.Name,
			ZoneID:               zone.ID,
			Cipher:               cipher,
			PlatformCredentialID: platformCredID,
			AutoVerify:           input.AutoVerify,
		})
		return true
	case c.Request.Method == http.MethodPost && strings.HasSuffix(c.FullPath(), "/dns/plans"):
		var input struct {
			Kind                string                     `json:"kind"`
			Imported            []dnsprovider.RemoteRecord `json:"imported_records"`
			ReviewedWebsite     bool                       `json:"reviewed_website_records"`
			IncludeOptional     map[string]bool            `json:"include_optional"`
			ConflictResolutions map[string]string          `json:"conflict_resolutions"`
			Options             *struct {
				IncludeOptional     map[string]bool   `json:"include_optional"`
				ConflictResolutions map[string]string `json:"conflict_resolutions"`
			} `json:"options"`
		}
		if c.ShouldBindJSON(&input) != nil || len(input.Imported) > 1000 || (input.Kind == "managed" && !input.ReviewedWebsite) {
			authError(c, http.StatusBadRequest, "DNS_IMPORT_REVIEW_REQUIRED")
			return false
		}
		includeOpt := make(map[string]bool)
		if input.Options != nil {
			for k, v := range input.Options.IncludeOptional {
				includeOpt[k] = v
			}
		}
		for k, v := range input.IncludeOptional {
			includeOpt[k] = v
		}
		if v, ok := includeOpt["autoconfig"]; ok && !v {
			if _, hasAutoDiscover := includeOpt["autodiscover"]; !hasAutoDiscover {
				includeOpt["autodiscover"] = false
			}
		}
		resolutions := make(map[string]string)
		if input.Options != nil {
			for k, v := range input.Options.ConflictResolutions {
				resolutions[k] = v
			}
		}
		for k, v := range input.ConflictResolutions {
			resolutions[k] = v
		}
		draft, err := h.Service.PrepareWithOptions(ctx, tenant, domain, input.Kind, input.Imported, onboarding.PlanOptions{
			IncludeOptional:     includeOpt,
			ConflictResolutions: resolutions,
		})
		if err != nil {
			dnsError(c, err)
			return false
		}
		c.Set(dnsPreparedKey, preparedDNSPlan{tenant, domain, draft})
		return true
	case c.Request.Method == http.MethodPost && strings.HasSuffix(c.FullPath(), "/reconcile"):
		id, ok := dnsPlanID(c)
		if !ok {
			return false
		}
		var input struct {
			Reason  string `json:"reason"`
			Confirm bool   `json:"confirm_observed"`
		}
		if c.ShouldBindJSON(&input) != nil || !input.Confirm || len(strings.TrimSpace(input.Reason)) < 10 {
			authError(c, http.StatusBadRequest, "DNS_REVIEW_REQUIRED")
			return false
		}
		p, err := db.Queries(h.Service.Pool.Pool).GetDNSPlan(ctx, store.GetDNSPlanParams{TenantID: tenant, ID: id})
		if err != nil || p.DomainID != domain || p.Status != "uncertain" {
			authError(c, http.StatusNotFound, "NOT_FOUND")
			return false
		}
		if err = h.Service.ObservePlan(ctx, p); err != nil {
			dnsError(c, err)
			return false
		}
		c.Set(dnsPreparedKey, preparedDNSObservation{tenant, domain, id, p.Fence, input.Reason})
		return true
	default:
		authError(c, http.StatusServiceUnavailable, "DNS_PREPARATION_REQUIRED")
		return false
	}
}
