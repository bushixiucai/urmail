package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	domainSettings "github.com/bushixiucai/urmail/internal/domain/settings"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// AgentStatusReader reads the applied configuration status from the privileged agent.
type AgentStatusReader interface {
	ApplyStatus(ctx context.Context) (agentd.ApplyStatus, error)
}

// ConsoleHandler serves aggregated single-platform console overview and quick search.
type ConsoleHandler struct {
	Store        *store.Queries
	Platform     *store.Queries
	PlatformPool *db.Pool
	AdminStore   AdminStore
	Queue        QueueReader
	Agent        AgentStatusReader
	Stream       string
	Version      string
	DevMode      bool
	Quarantined  bool
	WorkersHeld  bool
	ManifestPath string
}

type consoleAgentStatus struct {
	Status            string `json:"status"`
	DesiredGeneration string `json:"desired_generation,omitempty"`
	AppliedGeneration string `json:"applied_generation,omitempty"`
	Ready             bool   `json:"ready"`
	Degraded          bool   `json:"degraded"`
	AppliedAt         any    `json:"applied_at,omitempty"`
}

// Overview returns the Ops Command Center snapshot filtered by caller RBAC and domain_scope.
func (h *ConsoleHandler) Overview(c *gin.Context) {
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	q := requestStore(c, h.Store)

	// 1. Platform & Agent health
	agentInfo := h.readAgentStatus(c.Request.Context())
	dbOK := q != nil

	// 2. Effective brand theme for the console shell
	var theme *domainSettings.EffectiveTheme
	if q != nil && h.Platform != nil {
		if tenant, err := q.GetTenantByID(platformCtx(c), tenantID); err == nil {
			actorID, _ := middleware.GetUserID(c)
			platCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: actorID})
			rawSettings, _ := q.ListSettingsByScopes(platCtx, store.ListSettingsByScopesParams{
				ScopeID:   tenant.BrandID,
				ScopeID_2: tenant.ID,
			})
			entries := make([]domainSettings.SettingEntry, 0, len(rawSettings))
			for _, s := range rawSettings {
				entries = append(entries, domainSettings.SettingEntry{
					Scope:   domainSettings.Scope(s.Scope),
					ScopeID: s.ScopeID,
					Key:     s.Key,
					Value:   json.RawMessage(s.Value),
				})
			}
			if brandRow, bErr := h.Platform.PlatformGetBrandThemeByTenant(platformCtx(c), tenantID); bErr == nil {
				src := domainSettings.BrandThemeSource{
					BrandID:      brandRow.BrandID,
					BrandSlug:    brandRow.BrandSlug,
					Theme:        json.RawMessage(brandRow.Theme),
					LogoURL:      textPtr(brandRow.LogoUrl),
					FaviconURL:   textPtr(brandRow.FaviconUrl),
					PrimaryColor: textPtr(brandRow.PrimaryColor),
				}
				theme, _ = domainSettings.BuildEffectiveTheme(src, entries)
			}
		}
	}

	// 3. Domain-scoped assets
	var domainsTotal, domainsActive, domainsPending, domainsAttention int64
	var mailboxesTotal, mailboxesActive, aliasesTotal int64
	wfHealthByID := map[int64]string{}
	if q != nil {
		if wfRows, wfErr := q.ListDomainsWorkflowFields(c.Request.Context(), tenantID); wfErr == nil {
			for _, wf := range wfRows {
				wfHealthByID[wf.ID] = wf.DnsHealthStatus
			}
		}
		if domains, err := q.ListDomainsByTenant(c.Request.Context(), tenantID); err == nil {
			for _, d := range domains {
				if !domainAllowed(c, d.ID) {
					continue
				}
				domainsTotal++
				if d.Status == "active" {
					domainsActive++
				}
				if d.Status == "pending" || d.Status == "pending_dns" {
					domainsPending++
				}
				if d.Status != "disabled" {
					if hs := wfHealthByID[d.ID]; hs == "drifted" || hs == "warning" {
						domainsAttention++
					}
				}
			}
		}
		if mailboxes, err := q.ListMailboxesByTenant(c.Request.Context(), tenantID); err == nil {
			for _, m := range mailboxes {
				if !domainAllowed(c, m.DomainID) {
					continue
				}
				mailboxesTotal++
				if m.Status == "active" {
					mailboxesActive++
				}
			}
		}
		if aliases, err := q.ListAliasesByTenant(c.Request.Context(), tenantID); err == nil {
			for _, a := range aliases {
				if !domainAllowed(c, a.DomainID) {
					continue
				}
				aliasesTotal++
			}
		}
	}

	var adminCount *int64
	if hasAnyPerm(c, rbac.PermAdminsRead, rbac.PermAdminsManage) && h.AdminStore != nil {
		if admins, _, err := h.AdminStore.ListAdmins(c.Request.Context(), false); err == nil {
			v := int64(len(admins))
			adminCount = &v
		}
	}

	// Storage usage
	var storageUsed *int64
	var storageAllocated int64
	var storageMeasuredAt any
	var storageError *string
	if q != nil {
		if row, err := q.GetTenantStorageUsage(c.Request.Context(), tenantID); err == nil {
			storageAllocated = row.BytesAllocated
			if row.Unlimited {
				storageAllocated = -1
			}
			storageMeasuredAt = microTimePtr(row.MeasuredAt)
			if row.UnknownCount == 0 {
				storageUsed = &row.BytesUsed
			} else {
				code := "STORAGE_USAGE_UNKNOWN"
				storageError = &code
			}
		}
	}

	// 4. Health metrics (RBAC gated)
	healthPayload := gin.H{}
	if hasAnyPerm(c, rbac.PermDeliveryRead, rbac.PermDeliveryManage) {
		var acceptanceRate *float64
		var terminalRecipients, acceptedRecipients int64
		if q != nil {
			now := time.Now().UTC()
			start := now.Add(-24 * time.Hour)
			if counts, err := q.TenantDeliveryOutcomeCounts(c.Request.Context(), store.TenantDeliveryOutcomeCountsParams{
				TenantID:   pgtype.Int8{Int64: tenantID, Valid: true},
				OccurredAt: timeutil.Micro(start),
				WindowEnd:  timeutil.Micro(now),
			}); err == nil {
				var sent int64
				for _, row := range counts {
					if row.Status == "sent" {
						sent = row.Count
					}
					if row.Status != "deferred" {
						terminalRecipients += row.Count
					}
				}
				acceptedRecipients = sent
				if terminalRecipients > 0 {
					v := float64(sent) / float64(terminalRecipients)
					acceptanceRate = &v
				}
			}
		}
		var queueDepth *int
		if h.Queue != nil {
			if snap, err := h.Queue.QueueSnapshot(c.Request.Context()); err == nil {
				visible := filterQueueByDomainScope(c, h.Platform, tenantID, snap.Entries)
				n := len(visible)
				queueDepth = &n
			}
		}
		healthPayload["delivery_24h"] = gin.H{
			"acceptance_rate":     acceptanceRate,
			"terminal_recipients": terminalRecipients,
			"accepted_recipients": acceptedRecipients,
		}
		healthPayload["queue_depth"] = queueDepth
	}

	if hasAnyPerm(c, rbac.PermSystemRead, rbac.PermSystemManage) && q != nil {
		var expiringCerts, errorCerts int64
		if certs, err := q.ListTLSCertificates(c.Request.Context(), tenantID); err == nil {
			cutoff := time.Now().UTC().Add(30 * 24 * time.Hour)
			for _, cert := range certs {
				if cert.Status == "error" || cert.Status == "failed" || cert.Status == "expired" {
					errorCerts++
				} else if cert.NotAfter != 0 && timeutil.FromMicro(cert.NotAfter).Before(cutoff) {
					expiringCerts++
				}
			}
		}
		healthPayload["certificates"] = gin.H{
			"expiring_30d": expiringCerts,
			"error_count":  errorCerts,
		}
	}

	if hasAnyPerm(c, rbac.PermBackupRead, rbac.PermBackupManage) && h.PlatformPool != nil {
		if tx, txErr := h.PlatformPool.PlatformTx(c.Request.Context()); txErr == nil {
			defer func() { _ = tx.Rollback(c.Request.Context()) }()
			if runs, err := store.NewCompat(tx).PlatformListBackupRuns(c.Request.Context()); err == nil && len(runs) > 0 {
				latest := runs[0]
				var finishedAt any
				if latest.FinishedAt != 0 {
					finishedAt = timeutil.FromMicro(latest.FinishedAt).UTC()
				}
				var startedAt any
				if latest.StartedAt != 0 {
					startedAt = timeutil.FromMicro(latest.StartedAt).UTC()
				}
				healthPayload["last_backup"] = gin.H{
					"state":       latest.State,
					"started_at":  startedAt,
					"finished_at": finishedAt,
					"bytes":       latest.Bytes,
				}
			} else {
				healthPayload["last_backup"] = nil
			}
		}
	}

	// 5. Recent audits (RBAC gated)
	var recentAudits []gin.H
	if hasAnyPerm(c, rbac.PermAuditRead, rbac.PermAuditExport) && q != nil {
		if logs, err := q.ListAuditLogsByTenant(c.Request.Context(), store.ListAuditLogsByTenantParams{
			TenantID: pgtype.Int8{Int64: tenantID, Valid: true},
			Limit:    5,
		}); err == nil {
			recentAudits = make([]gin.H, 0, len(logs))
			for _, l := range logs {
				var detail map[string]any
				_ = json.Unmarshal(l.Detail, &detail)
				recentAudits = append(recentAudits, gin.H{
					"id":            l.ID,
					"action":        l.Action,
					"target_type":   l.TargetType.String,
					"target_id":     l.TargetID.String,
					"actor_user_id": nullInt64Ptr(l.ActorUserID),
					"created_at":    timeutil.FromMicro(l.CreatedAt),
					"detail":        detail,
				})
			}
		}
	}

	mode := "production"
	if h.DevMode {
		mode = "development"
	}

	c.JSON(http.StatusOK, gin.H{
		"platform": gin.H{
			"version":      h.Version,
			"mode":         mode,
			"quarantined":  h.Quarantined,
			"workers_held": h.WorkersHeld,
			"db_ok":        dbOK,
			"agent":        agentInfo,
		},
		"theme": theme,
		"assets": gin.H{
			"domains_total":           domainsTotal,
			"domains_active":          domainsActive,
			"domains_pending":         domainsPending,
			"domains_attention":       domainsAttention,
			"mailboxes_total":         mailboxesTotal,
			"mailboxes_active":        mailboxesActive,
			"aliases_total":           aliasesTotal,
			"admins_total":            adminCount,
			"storage_bytes_used":      storageUsed,
			"storage_bytes_allocated": storageAllocated,
			"storage_measured_at":     storageMeasuredAt,
			"storage_error":           storageError,
		},
		"health":        healthPayload,
		"needs_setup":   domainsActive == 0 || mailboxesTotal == 0,
		"recent_audits": recentAudits,
	})
}

// Search handles Cmd+K quick search across authorized domains and mailboxes.
func (h *ConsoleHandler) Search(c *gin.Context) {
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	limit := 8
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 25 {
			limit = parsed
		}
	}
	q := requestStore(c, h.Store)

	domainsOut := make([]gin.H, 0)
	if q != nil && hasAnyPerm(c, rbac.PermDomainsRead, rbac.PermDomainsWrite) {
		if domains, err := q.ListDomainsByTenant(c.Request.Context(), tenantID); err == nil {
			for _, d := range domains {
				if !domainAllowed(c, d.ID) {
					continue
				}
				if query == "" || strings.Contains(strings.ToLower(d.Fqdn), query) {
					domainsOut = append(domainsOut, gin.H{
						"id":              d.ID,
						"fqdn":            d.Fqdn,
						"status":          d.Status,
						"lifecycle_state": resolveDomainLifecycleFallback(d.Status, d.ProvisioningState),
					})
					if len(domainsOut) >= limit {
						break
					}
				}
			}
		}
	}

	mailboxesOut := make([]gin.H, 0)
	if q != nil && hasAnyPerm(c, rbac.PermMailboxesRead, rbac.PermMailboxesWrite) {
		if mailboxes, err := q.ListMailboxesByTenant(c.Request.Context(), tenantID); err == nil {
			sort.Slice(mailboxes, func(i, j int) bool { return mailboxes[i].ID < mailboxes[j].ID })
			for _, m := range mailboxes {
				if !domainAllowed(c, m.DomainID) {
					continue
				}
				dn := ""
				if m.DisplayName.Valid {
					dn = strings.ToLower(m.DisplayName.String)
				}
				if query == "" || strings.Contains(strings.ToLower(m.Address), query) || (dn != "" && strings.Contains(dn, query)) {
					mailboxesOut = append(mailboxesOut, gin.H{
						"id":           m.ID,
						"address":      m.Address,
						"display_name": textPtr(m.DisplayName),
						"status":       m.Status,
					})
					if len(mailboxesOut) >= limit {
						break
					}
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"domains":   domainsOut,
		"mailboxes": mailboxesOut,
	})
}

func (h *ConsoleHandler) readAgentStatus(ctx context.Context) consoleAgentStatus {
	manifestPath := filepath.Clean(strings.TrimSpace(h.ManifestPath))
	if manifestPath == "." || manifestPath == "" {
		manifestPath = filepath.Join(agentd.StateRoot, "manifest.json")
	}
	var status agentd.ApplyStatus
	raw, err := os.ReadFile(manifestPath) // #nosec G304 -- trusted agent manifest path or test override
	switch {
	case err == nil:
		var wrapper struct {
			Status *agentd.ApplyStatus `json:"status"`
		}
		if json.Unmarshal(raw, &wrapper) == nil && wrapper.Status != nil {
			status = *wrapper.Status
		} else if json.Unmarshal(raw, &status) != nil {
			return consoleAgentStatus{Status: "unknown"}
		}
	case h.Agent != nil:
		rpcStatus, rpcErr := h.Agent.ApplyStatus(ctx)
		if rpcErr != nil {
			return consoleAgentStatus{Status: "unknown"}
		}
		status = rpcStatus
	default:
		return consoleAgentStatus{Status: "unknown"}
	}
	state := "synced"
	if status.Degraded || status.Error != "" || status.CertificateError != "" {
		state = "degraded"
	} else if !status.Ready || (status.Desired != "" && status.Desired != status.Applied) {
		state = "pending"
	}
	var appliedAt any
	if !status.AppliedAt.IsZero() {
		appliedAt = status.AppliedAt
	}
	return consoleAgentStatus{
		Status:            state,
		DesiredGeneration: status.Desired,
		AppliedGeneration: status.Applied,
		Ready:             status.Ready,
		Degraded:          status.Degraded,
		AppliedAt:         appliedAt,
	}
}

func hasAnyPerm(c *gin.Context, perms ...string) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil {
		return false
	}
	if access.IsSuperAdmin {
		return true
	}
	for _, want := range perms {
		for _, have := range access.Permissions {
			if have == want {
				return true
			}
		}
	}
	return false
}

func resolveDomainLifecycleFallback(status, provisioning string) string {
	switch status {
	case "disabled":
		return "disabled"
	case "active":
		if provisioning == "ready" {
			return "ready"
		}
		return "configuring"
	default:
		return "pending_dns"
	}
}

func nullInt64Ptr(v interface {
	Int64Value() (pgtype.Int8, error)
}) *int64 {
	if v == nil {
		return nil
	}
	n, err := v.Int64Value()
	if err != nil || !n.Valid {
		return nil
	}
	val := n.Int64
	return &val
}
