package handlers

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
)

func (h *AIConfigurationHandler) platformTenant(c *gin.Context) (int64, bool) {
	bindPlatformScope(c)
	if h.Pool == nil {
		authError(c, 503, "AI_DISABLED")
		return 0, false
	}
	uid, ok := middleware.GetUserID(c)
	if !ok {
		authError(c, 401, "UNAUTHORIZED")
		return 0, false
	}
	allowed, err := db.Queries(h.Pool).CheckPlatformAdmin(c.Request.Context(), uid)
	if err != nil || !allowed {
		authError(c, 403, "FORBIDDEN")
		return 0, false
	}
	tenant, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tenant <= 0 {
		authError(c, 400, "INVALID_PARAMS")
		return 0, false
	}
	return tenant, true
}

// PlatformGet returns configuration and tenant-consent metadata, never credentials.
func (h *AIConfigurationHandler) PlatformGet(c *gin.Context) {
	tenant, ok := h.platformTenant(c)
	if !ok {
		return
	}
	q := db.Queries(h.Pool)
	cfg, err := q.PlatformGetAIProvider(c.Request.Context(), tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		c.JSON(200, gin.H{"configuration": nil, "configured": false, "cloud_endpoints": safelyListedEndpoints(h.CloudEndpoints), "tenant_consent": gin.H{"allowed": false, "tenant_local_only": true, "requires_confirmation": true, "scope_hash": AICloudScopeHash}})
		return
	}
	if err != nil {
		authError(c, 503, "DB_ERROR")
		return
	}
	policy, err := aiTargetPolicy(c.Request.Context(), q, cfg)
	if err != nil {
		authError(c, 503, "DB_ERROR")
		return
	}
	configuration := gin.H{"mode": cfg.Mode, "provider": cfg.Provider, "endpoint": cfg.Endpoint, "model": cfg.Model, "enabled": cfg.Enabled, "credential_configured": cfg.EncryptedKey != "", "input_micros_per_million": cfg.InputMicrosPerMillion, "output_micros_per_million": cfg.OutputMicrosPerMillion, "cost_currency": cfg.CostCurrency}
	for key, value := range aiConfigurationQuotaFields(cfg) {
		configuration[key] = value
	}
	c.JSON(200, gin.H{"configured": true, "configuration": configuration, "tenant_consent": policy, "cloud_endpoints": safelyListedEndpoints(h.CloudEndpoints)})
}

// PlatformUsage prioritizes unfinished accounting metadata without model input/output.
func (h *AIConfigurationHandler) PlatformUsage(c *gin.Context) {
	tenant, ok := h.platformTenant(c)
	if !ok {
		return
	}
	rows, err := db.Queries(h.Pool).PlatformPendingAIUsage(c.Request.Context(), tenant)
	if err != nil {
		authError(c, 503, "DB_ERROR")
		return
	}
	metadata := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		item := aiTokenMetadata(row.ReservedTokens, row.ActualTokens)
		item["id"] = row.ID
		item["mailbox_id"] = row.MailboxID
		item["mode"] = row.Mode
		item["provider"] = row.Provider
		item["model"] = row.Model
		item["cost_currency"] = row.CostCurrency
		item["status"] = row.Status
		item["reserved_cost_micros"] = row.ReservedCostMicros
		item["actual_cost_micros"] = row.ActualCostMicros
		item["period_start"] = microTime(row.PeriodStart)
		item["period_end"] = microTime(row.PeriodEnd)
		item["updated_at"] = microTime(row.UpdatedAt)
		metadata = append(metadata, item)
	}
	c.JSON(200, gin.H{"requests": metadata})
}

// PlatformHealth applies the same tenant export policy to metadata diagnostics.
func (h *AIConfigurationHandler) PlatformHealth(c *gin.Context) {
	tenant, ok := h.platformTenant(c)
	if !ok {
		return
	}
	c.Set(middleware.ContextTenantID, tenant)
	h.Health(c)
}
