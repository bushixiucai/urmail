package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// PlatformDNSCredentialHandler manages platform-wide reusable DNS provider credentials.
type PlatformDNSCredentialHandler struct {
	Store   *store.Queries
	Service *onboarding.Service
}

func pgTimePtr(t int64) *time.Time {
	if t == 0 {
		return nil
	}
	v := timeutil.FromMicro(t).UTC()
	return &v
}

func requirePlatformDNSCredentialWriteAccess(c *gin.Context) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil {
		return true
	}
	if rbac.HasPermission(access.IsSuperAdmin, access.Permissions, rbac.PermSystemManage) {
		return true
	}
	if rbac.HasPermission(access.IsSuperAdmin, access.Permissions, rbac.PermDomainsWrite) &&
		(access.IsSuperAdmin || access.DomainScope != rbac.DomainScopeSelected) {
		return true
	}
	authError(c, http.StatusForbidden, "DOMAIN_OUT_OF_SCOPE")
	return false
}

// probeMatchingZone probes fqdn and its parent labels down to the 2-label apex.
func probeMatchingZone(ctx context.Context, manager dnsprovider.RecordManager, fqdn string) (dnsprovider.Zone, bool) {
	labels := strings.Split(fqdn, ".")
	for i := 0; i <= len(labels)-2; i++ {
		candidate := strings.Join(labels[i:], ".")
		zone, err := manager.Probe(ctx, candidate)
		if err == nil && zone.Name == candidate {
			return zone, true
		}
	}
	return dnsprovider.Zone{}, false
}

// List returns masked metadata for platform DNS credentials; secrets are never returned.
func (h *PlatformDNSCredentialHandler) List(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	rows, err := requestStore(c, h.Store).ListPlatformDNSCredentials(c.Request.Context(), tenant)
	if err != nil {
		dnsError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{
			"id":          r.ID,
			"name":        r.Name,
			"provider":    r.Provider,
			"enabled":     r.Enabled,
			"verified_at": pgTimePtr(r.VerifiedAt),
			"created_at":  pgTimePtr(r.CreatedAt),
			"updated_at":  pgTimePtr(r.UpdatedAt),
		})
	}
	c.JSON(http.StatusOK, gin.H{"credentials": items})
}

// Save validates, optionally probes a zone, encrypts, and stores a platform DNS credential.
func (h *PlatformDNSCredentialHandler) Save(c *gin.Context) {
	if !requirePlatformDNSCredentialWriteAccess(c) {
		return
	}
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input struct {
		Name        string                  `json:"name"`
		Provider    string                  `json:"provider"`
		Credentials dnsprovider.Credentials `json:"credentials"`
		Zone        string                  `json:"zone"`
	}
	if c.ShouldBindJSON(&input) != nil || h.Service == nil || h.Service.Secrets == nil {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Provider = strings.TrimSpace(input.Provider)
	input.Zone = strings.TrimSpace(input.Zone)
	if input.Name == "" || input.Provider == "" {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
		return
	}
	manager, err := h.Service.NewManager(input.Provider, input.Credentials)
	if err != nil {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
		return
	}
	var zoneName string
	if input.Zone != "" {
		var normErr error
		zoneName, normErr = validation.NormalizeDomain(input.Zone)
		if normErr != nil {
			authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
			return
		}
	}
	raw, err := json.Marshal(input.Credentials)
	if err != nil {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
		return
	}
	cipher, err := h.Service.Secrets.EncryptString(string(raw))
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
		return
	}
	id, err := requestStore(c, h.Store).SavePlatformDNSCredential(c.Request.Context(), store.SavePlatformDNSCredentialParams{
		TenantID:        tenant,
		Name:            input.Name,
		Provider:        input.Provider,
		EncryptedSecret: cipher,
	})
	if err != nil {
		dnsError(c, err)
		return
	}
	if zoneName != "" {
		middleware.AfterCommit(c, func() {
			probeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			zone, probeErr := manager.Probe(probeCtx, zoneName)
			cancel()
			if probeErr != nil || zone.Name != zoneName {
				if h.Store != nil {
					delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = h.Store.DeletePlatformDNSCredential(delCtx, store.DeletePlatformDNSCredentialParams{
						TenantID: tenant,
						ID:       id,
					})
					delCancel()
				}
				authError(c, http.StatusConflict, "DNS_ZONE_UNAVAILABLE")
				return
			}
			c.JSON(http.StatusCreated, gin.H{
				"id":       id,
				"name":     input.Name,
				"provider": input.Provider,
				"enabled":  true,
			})
		})
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"id":       id,
		"name":     input.Name,
		"provider": input.Provider,
		"enabled":  true,
	})
}

// Delete removes a platform DNS credential.
func (h *PlatformDNSCredentialHandler) Delete(c *gin.Context) {
	if !requirePlatformDNSCredentialWriteAccess(c) {
		return
	}
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	credID, ok := marketingID(c, "cred_id")
	if !ok {
		return
	}
	if err := requestStore(c, h.Store).DeletePlatformDNSCredential(c.Request.Context(), store.DeletePlatformDNSCredentialParams{
		TenantID: tenant,
		ID:       credID,
	}); err != nil {
		dnsError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// MatchZone probes fqdn and its parent labels using the stored platform credential.
func (h *PlatformDNSCredentialHandler) MatchZone(c *gin.Context) {
	if !requirePlatformDNSCredentialWriteAccess(c) {
		return
	}
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	credID, ok := marketingID(c, "cred_id")
	if !ok {
		return
	}
	var input struct {
		FQDN string `json:"fqdn"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	fqdn, err := validation.NormalizeDomain(strings.TrimSpace(input.FQDN))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.Service == nil || h.Service.Pool == nil || h.Service.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
		return
	}
	uid, _ := middleware.GetUserID(c)
	platCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: uid})
	cred, err := db.Queries(h.Service.Pool.Pool).PlatformGetPlatformDNSCredential(platCtx, store.PlatformGetPlatformDNSCredentialParams{
		TenantID: tenant,
		ID:       credID,
	})
	if err != nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	plain, err := h.Service.Secrets.DecryptString(cred.EncryptedSecret)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
		return
	}
	var creds dnsprovider.Credentials
	if json.Unmarshal([]byte(plain), &creds) != nil {
		authError(c, http.StatusServiceUnavailable, "DNS_UNAVAILABLE")
		return
	}
	manager, err := h.Service.NewManager(cred.Provider, creds)
	if err != nil {
		authError(c, http.StatusBadRequest, "DNS_CREDENTIAL_INVALID")
		return
	}
	probeCtx, cancel := context.WithTimeout(platCtx, 30*time.Second)
	defer cancel()
	zone, matched := probeMatchingZone(probeCtx, manager, fqdn)
	c.JSON(http.StatusOK, gin.H{
		"matched":   matched,
		"zone_name": zone.Name,
		"zone_id":   zone.ID,
	})
}
