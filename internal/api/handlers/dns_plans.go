package handlers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainmail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// DNSPlanHandler exposes explicit DNS previews and writes encrypted tenant
// credentials through the request transaction and mandatory audit boundary.
type DNSPlanHandler struct {
	Store       *store.Queries
	Service     *onboarding.Service
	Nameservers []string
}

func (h *DNSPlanHandler) tenantDomain(c *gin.Context) (int64, int64, bool) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return 0, 0, false
	}
	domain, ok := marketingID(c, "id")
	if !ok {
		return 0, 0, false
	}
	if !requireDomainInScope(c, domain) {
		return 0, 0, false
	}
	if h.Service == nil || h.Service.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
		return 0, 0, false
	}
	return tenant, domain, true
}
func dnsError(c *gin.Context, err error) {
	if respondConstraintError(c, err) {
		return
	}
	authError(c, http.StatusConflict, "DNS_PLAN_REQUIRES_REVIEW")
}

// Credentials lists safe metadata. Ciphertexts and credentials are never DTOs.
func (h *DNSPlanHandler) Credentials(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	rows, err := requestStore(c, h.Store).ListDNSCredentials(c.Request.Context(), store.ListDNSCredentialsParams{TenantID: tenant, DomainID: domain})
	if err != nil {
		dnsError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{"id": r.ID, "tenant_id": r.TenantID, "domain_id": r.DomainID, "provider": r.Provider, "zone_name": r.ZoneName, "zone_id": r.ZoneID, "version": r.Version, "enabled": r.Enabled, "verified_at": microTimePtr(r.VerifiedAt), "revoked_at": microTimePtr(r.RevokedAt), "updated_at": microTime(r.UpdatedAt)})
	}
	c.JSON(http.StatusOK, gin.H{"credentials": items})
}

// SaveCredential probes the exact zone read-only before encrypted persistence.
func (h *DNSPlanHandler) SaveCredential(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	value, exists := c.Get(dnsPreparedKey)
	proof, ok := value.(preparedDNSCredential)
	if !exists || !ok || proof.Tenant != tenant || proof.Domain != domain {
		authError(c, http.StatusServiceUnavailable, "DNS_PREPARATION_REQUIRED")
		return
	}
	q := requestStore(c, h.Store)
	if sq, isPG := any(q).(*store.Queries); isPG && sq != nil {
		_, err := sq.BindDomainDNSCredential(c.Request.Context(), store.BindDomainDNSCredentialParams{
			TenantID:             tenant,
			DomainID:             domain,
			Provider:             proof.Provider,
			ZoneName:             proof.Zone,
			ZoneID:               proof.ZoneID,
			EncryptedSecret:      proof.Cipher,
			PlatformCredentialID: proof.PlatformCredentialID,
			AutoVerify:           proof.AutoVerify,
		})
		if err != nil {
			dnsError(c, err)
			return
		}
	} else {
		_, err := q.SaveDNSCredential(c.Request.Context(), store.SaveDNSCredentialParams{
			TenantID:        tenant,
			DomainID:        domain,
			Provider:        proof.Provider,
			ZoneName:        proof.Zone,
			ZoneID:          proof.ZoneID,
			EncryptedSecret: proof.Cipher,
		})
		if err != nil {
			dnsError(c, err)
			return
		}
	}
	if proof.AutoVerify && h.Service != nil && h.Service.AfterChange != nil {
		middleware.AfterCommit(c, h.Service.AfterChange)
	}
	c.Status(http.StatusNoContent)
}

// RevokeCredential invalidates active plans and leases in the same transaction.
func (h *DNSPlanHandler) RevokeCredential(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	if err := requestStore(c, h.Store).RevokeDNSCredential(c.Request.Context(), store.RevokeDNSCredentialParams{TenantID: tenant, DomainID: domain}); err != nil {
		dnsError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Preview performs no external mutation and cannot confirm its own plan.
func (h *DNSPlanHandler) Preview(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	value, exists := c.Get(dnsPreparedKey)
	proof, ok := value.(preparedDNSPlan)
	if !exists || !ok || proof.Tenant != tenant || proof.Domain != domain {
		authError(c, http.StatusServiceUnavailable, "DNS_PREPARATION_REQUIRED")
		return
	}
	draft := proof.Draft
	var err error
	var id pgtype.UUID
	id.Valid = true
	if _, err = rand.Read(id.Bytes[:]); err != nil {
		authError(c, http.StatusInternalServerError, "DNS_UNAVAILABLE")
		return
	}
	id.Bytes[6] = (id.Bytes[6] & 15) | 64
	id.Bytes[8] = (id.Bytes[8] & 63) | 128
	before, _ := json.Marshal(draft.Before)
	desired, _ := json.Marshal(draft.Desired)
	changes, _ := json.Marshal(draft.Changes)
	_, err = requestStore(c, h.Store).CreateDNSPlan(c.Request.Context(), store.CreateDNSPlanParams{ID: id, TenantID: tenant, DomainID: domain, CredentialID: draft.CredentialID, CredentialVersion: draft.CredentialVersion, Kind: draft.Kind, DomainDigest: draft.DomainDigest, SourceDigest: draft.SourceDigest, BeforeRecords: before, DesiredRecords: desired, Changes: changes})
	if err != nil {
		dnsError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": id, "source_digest": draft.SourceDigest, "before_records": draft.Before, "desired_records": draft.Desired, "changes": draft.Changes, "expires_in_seconds": 900})
}

// Plans returns bounded public record snapshots and progress.
func (h *DNSPlanHandler) Plans(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	rows, err := requestStore(c, h.Store).ListDNSPlans(c.Request.Context(), store.ListDNSPlansParams{TenantID: tenant, DomainID: domain})
	if err != nil {
		dnsError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, p := range rows {
		items = append(items, gin.H{"id": p.ID, "domain_id": p.DomainID, "kind": p.Kind, "status": p.Status, "source_digest": p.SourceDigest, "before_records": json.RawMessage(p.BeforeRecords), "desired_records": json.RawMessage(p.DesiredRecords), "changes": json.RawMessage(p.Changes), "last_error_code": p.LastErrorCode, "expires_at": microTime(p.ExpiresAt), "created_at": microTime(p.CreatedAt), "updated_at": microTime(p.UpdatedAt)})
	}
	c.JSON(http.StatusOK, gin.H{"plans": items})
}
func dnsPlanID(c *gin.Context) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if id.Scan(c.Param("plan")) != nil || !id.Valid {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return id, false
	}
	return id, true
}

// Confirm requires the displayed immutable snapshot digest and explicit intent.
func (h *DNSPlanHandler) Confirm(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	id, ok := dnsPlanID(c)
	if !ok {
		return
	}
	var input struct {
		Digest  string `json:"source_digest"`
		Confirm bool   `json:"confirm"`
	}
	if c.ShouldBindJSON(&input) != nil || !input.Confirm {
		authError(c, http.StatusBadRequest, "DNS_CONFIRMATION_REQUIRED")
		return
	}
	q := requestStore(c, h.Store)
	p, err := q.GetDNSPlan(c.Request.Context(), store.GetDNSPlanParams{TenantID: tenant, ID: id})
	if err != nil || p.DomainID != domain {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err = q.ConfirmDNSPlan(c.Request.Context(), store.ConfirmDNSPlanParams{TenantID: tenant, ID: id, SourceDigest: input.Digest}); err != nil {
		dnsError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted"})
}

// Cancel does not pretend that an in-flight external write can be undone.
func (h *DNSPlanHandler) Cancel(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	id, ok := dnsPlanID(c)
	if !ok {
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	q := requestStore(c, h.Store)
	p, err := q.GetDNSPlan(c.Request.Context(), store.GetDNSPlanParams{TenantID: tenant, ID: id})
	if err != nil || p.DomainID != domain {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err = q.CancelDNSPlan(c.Request.Context(), store.CancelDNSPlanParams{TenantID: tenant, ID: id, Reason: input.Reason}); err != nil {
		dnsError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Retry requests a fresh durable provisioning attempt after explicit review.
func (h *DNSPlanHandler) Retry(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := requestStore(c, h.Store).RequestOnboardingRetry(c.Request.Context(), store.RequestOnboardingRetryParams{TenantID: tenant, DomainID: domain, Reason: input.Reason}); err != nil {
		dnsError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted"})
}

// Reconcile accepts only a fresh read-only observation, with explicit reason.
func (h *DNSPlanHandler) Reconcile(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	value, exists := c.Get(dnsPreparedKey)
	proof, ok := value.(preparedDNSObservation)
	if !exists || !ok || proof.Tenant != tenant || proof.Domain != domain {
		authError(c, http.StatusServiceUnavailable, "DNS_PREPARATION_REQUIRED")
		return
	}
	q := requestStore(c, h.Store)
	p, err := q.GetDNSPlan(c.Request.Context(), store.GetDNSPlanParams{TenantID: tenant, ID: proof.ID})
	if err != nil || p.DomainID != domain || p.Status != "uncertain" || p.Fence != proof.Fence {
		authError(c, http.StatusConflict, "DNS_REVIEW_REQUIRED")
		return
	}
	if err = q.ReviewDNSPlan(c.Request.Context(), store.ReviewDNSPlanParams{TenantID: tenant, ID: proof.ID, Reason: proof.Reason}); err != nil {
		dnsError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Rollback requests a durable guarded inverse; no handler writes DNS itself.
func (h *DNSPlanHandler) Rollback(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	id, ok := dnsPlanID(c)
	if !ok {
		return
	}
	var input struct {
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if c.ShouldBindJSON(&input) != nil || !input.Confirm || len(strings.TrimSpace(input.Reason)) < 10 {
		authError(c, http.StatusBadRequest, "DNS_REVIEW_REQUIRED")
		return
	}
	q := requestStore(c, h.Store)
	p, err := q.GetDNSPlan(c.Request.Context(), store.GetDNSPlanParams{TenantID: tenant, ID: id})
	if err != nil || p.DomainID != domain {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err = q.RequestDNSRollback(c.Request.Context(), store.RequestDNSRollbackParams{TenantID: tenant, ID: id, Reason: input.Reason}); err != nil {
		dnsError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted"})
}

// Abandon preserves uncertain journals and requires a new upstream preview;
// it does not report a rollback or silently replay abandoned writes.
func (h *DNSPlanHandler) Abandon(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	id, ok := dnsPlanID(c)
	if !ok {
		return
	}
	var input struct {
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm_unresolved"`
	}
	if c.ShouldBindJSON(&input) != nil || !input.Confirm || len(strings.TrimSpace(input.Reason)) < 10 {
		authError(c, http.StatusBadRequest, "DNS_REVIEW_REQUIRED")
		return
	}
	q := requestStore(c, h.Store)
	p, err := q.GetDNSPlan(c.Request.Context(), store.GetDNSPlanParams{TenantID: tenant, ID: id})
	if err != nil || p.DomainID != domain {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err = q.AbandonDNSPlan(c.Request.Context(), store.AbandonDNSPlanParams{TenantID: tenant, ID: id, Reason: input.Reason}); err != nil {
		dnsError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *DNSPlanHandler) buildGuidance(wf store.PlatformDNSDomainWorkflow) DNSGuidanceResponse {
	host := h.Service.Hostname
	if host == "" {
		host = "localhost"
	}
	host = strings.TrimSuffix(host, ".")
	dkimTXT := ""
	if wf.DkimPrivateKey.Valid && wf.DkimPrivateKey.String != "" {
		if txt, err := domainmail.PublicKeyTXT(wf.DkimPrivateKey.String); err == nil {
			dkimTXT = txt
		}
	}
	g := DNSGuidanceResponse{
		MX:           fmt.Sprintf("10 %s.", host),
		SPF:          "v=spf1 mx -all",
		DKIM:         dkimTXT,
		DMARC:        fmt.Sprintf("v=DMARC1; p=quarantine; rua=mailto:postmaster@%s", wf.Fqdn),
		Autoconfig:   host,
		Autodiscover: host,
	}
	if wf.Mode == "managed" && len(h.Nameservers) > 0 {
		g.Nameservers = append([]string(nil), h.Nameservers...)
	}
	if wf.Status != "active" && wf.VerificationToken != "" {
		g.VerificationName = "_urmail-verify." + wf.Fqdn
		g.VerificationValue = wf.VerificationToken
	}
	return g
}

// Status returns dynamic DNS guidance, setup mode, health status, and cached or live health details.
func (h *DNSPlanHandler) Status(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	uid, _ := middleware.GetUserID(c)
	platCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: uid})
	wf, err := db.Queries(h.Service.Pool.Pool).PlatformGetDNSDomainWorkflow(platCtx, store.PlatformGetDNSDomainWorkflowParams{
		TenantID: tenant,
		ID:       domain,
	})
	if err != nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}

	healthStatus := wf.DnsHealthStatus
	if healthStatus == "" {
		healthStatus = "unknown"
	}
	var lastCheckedAt *time.Time
	if wf.DnsLastCheckedAt != 0 {
		t := timeutil.FromMicro(wf.DnsLastCheckedAt).UTC()
		lastCheckedAt = &t
	}

	var detail json.RawMessage
	if len(wf.DnsHealthDetail) > 0 && string(wf.DnsHealthDetail) != "null" && string(wf.DnsHealthDetail) != "{}" {
		detail = json.RawMessage(wf.DnsHealthDetail)
	} else {
		checkCtx, cancel := context.WithTimeout(platCtx, 10*time.Second)
		res, checkErr := h.Service.CheckDomainDNS(checkCtx, onboarding.NewFallbackResolver(), wf, h.Nameservers)
		cancel()
		if checkErr == nil {
			if raw, mErr := json.Marshal(res); mErr == nil {
				detail = json.RawMessage(raw)
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"domain_id":           wf.ID,
		"fqdn":                wf.Fqdn,
		"dns_guidance":        h.buildGuidance(wf),
		"dns_setup_mode":      wf.DnsSetupMode,
		"dns_health_status":   healthStatus,
		"dns_last_checked_at": lastCheckedAt,
		"dns_health_detail":   detail,
		"lifecycle_state":     ComputeLifecycleState(wf.Status, wf.ProvisioningState, healthStatus),
	})
}

// Check performs a live DNS check outside a transaction and persists the health result.
func (h *DNSPlanHandler) Check(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	uid, _ := middleware.GetUserID(c)
	platCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: uid})
	wf, err := db.Queries(h.Service.Pool.Pool).PlatformGetDNSDomainWorkflow(platCtx, store.PlatformGetDNSDomainWorkflowParams{
		TenantID: tenant,
		ID:       domain,
	})
	if err != nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}

	checkCtx, cancel := context.WithTimeout(platCtx, 15*time.Second)
	defer cancel()
	check, err := h.Service.CheckDomainDNS(checkCtx, onboarding.NewFallbackResolver(), wf, h.Nameservers)
	if err != nil {
		dnsError(c, err)
		return
	}
	detailJSON, _ := json.Marshal(check)
	if err = db.Queries(h.Service.Pool.Pool).PlatformUpdateDomainDNSHealth(platCtx, store.PlatformUpdateDomainDNSHealthParams{
		TenantID:        tenant,
		ID:              domain,
		DnsHealthStatus: check.HealthStatus,
		DnsHealthDetail: detailJSON,
	}); err != nil {
		dnsError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"check":           check,
		"lifecycle_state": ComputeLifecycleState(wf.Status, wf.ProvisioningState, check.HealthStatus),
	})
}

// Discover resolves existing public DNS records for the domain.
func (h *DNSPlanHandler) Discover(c *gin.Context) {
	tenant, domain, ok := h.tenantDomain(c)
	if !ok {
		return
	}
	uid, _ := middleware.GetUserID(c)
	platCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: uid})
	wf, err := db.Queries(h.Service.Pool.Pool).PlatformGetDNSDomainWorkflow(platCtx, store.PlatformGetDNSDomainWorkflowParams{
		TenantID: tenant,
		ID:       domain,
	})
	if err != nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}

	discoverCtx, cancel := context.WithTimeout(platCtx, 15*time.Second)
	defer cancel()
	records, err := onboarding.DiscoverPublicRecords(discoverCtx, onboarding.NewFallbackResolver(), wf.Fqdn)
	if err != nil {
		authError(c, http.StatusBadGateway, "DNS_DISCOVERY_FAILED")
		return
	}

	c.JSON(http.StatusOK, gin.H{"records": records})
}
