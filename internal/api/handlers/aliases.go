package handlers

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/store"
)

// AliasStore exposes tenant-scoped alias operations.
type AliasStore interface {
	ListAliasesByTenant(ctx context.Context, tenantID int64) ([]store.ListAliasesByTenantRow, error)
	ListMailboxesByTenant(ctx context.Context, tenantID int64) ([]store.ListMailboxesByTenantRow, error)
	GetDomainByID(ctx context.Context, arg store.GetDomainByIDParams) (store.GetDomainByIDRow, error)
	CreateAlias(ctx context.Context, arg store.CreateAliasParams) (store.CreateAliasRow, error)
	DeleteAlias(ctx context.Context, arg store.DeleteAliasParams) error
	// MAIL-02: boolean cross-tenant routing-cycle preflight.
	AliasWouldCycle(ctx context.Context, arg store.AliasWouldCycleParams) (bool, error)
}

// AliasHandler defines the tenant mail management contract.
type AliasHandler struct {
	Store     AliasStore
	Reconcile ReconcileTrigger
}

// NewAliasHandler handles the tenant mail management request.
func NewAliasHandler(s AliasStore, r ReconcileTrigger) *AliasHandler {
	return &AliasHandler{Store: s, Reconcile: r}
}

// AliasResponse is the explicit public shape of an alias. tenant_id is
// implied by the request context, so it is not repeated in the body.
type AliasResponse struct {
	SenderLogins []string  `json:"sender_logins"`
	ID           int64     `json:"id"`
	DomainID     int64     `json:"domain_id"`
	DomainFQDN   string    `json:"domain_fqdn"`
	LocalPart    string    `json:"local_part"`
	Target       string    `json:"target"`
	Kind         string    `json:"kind"`
	Active       bool      `json:"active"`
	CreatedAt    time.Time `json:"created_at"`
}

func newAliasResponse(id, domainID int64, domainFQDN, localPart, target, kind string, active bool, createdAt time.Time, senderLogins []string) AliasResponse {
	if senderLogins == nil {
		senderLogins = []string{}
	}
	return AliasResponse{
		SenderLogins: senderLogins,
		ID:           id,
		DomainID:     domainID,
		DomainFQDN:   domainFQDN,
		LocalPart:    localPart,
		Target:       target,
		Kind:         kind,
		Active:       active,
		CreatedAt:    createdAt,
	}
}

// List handles the tenant mail management request.
func (h *AliasHandler) List(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	aliases, err := q.ListAliasesByTenant(c.Request.Context(), tenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	p := parsePageParams(c, 20)
	domainFilter := int64(0)
	if raw := strings.TrimSpace(c.Query("domain_id")); raw != "" && raw != "all" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			domainFilter = v
		}
	}
	kindFilter := strings.TrimSpace(c.Query("kind"))

	items := make([]AliasResponse, 0, len(aliases))
	for _, a := range aliases {
		if !domainAllowed(c, a.DomainID) {
			continue
		}
		if domainFilter > 0 && a.DomainID != domainFilter {
			continue
		}
		if p.Status == "active" && !a.Active {
			continue
		}
		if p.Status == "disabled" && a.Active {
			continue
		}
		if kindFilter != "" && kindFilter != "all" && a.Kind != kindFilter {
			continue
		}
		if p.Query != "" {
			source := strings.ToLower(a.LocalPart + "@" + a.DomainFqdn)
			if !strings.Contains(source, p.Query) &&
				!strings.Contains(strings.ToLower(a.Target), p.Query) {
				continue
			}
		}
		items = append(items, newAliasResponse(
			a.ID, a.DomainID, a.DomainFqdn, a.LocalPart, a.Target, a.Kind, a.Active, timeutil.FromMicro(a.CreatedAt), a.SenderLogins,
		))
	}

	paged, total := slicePage(items, p.Page, p.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"aliases":   paged,
		"total":     total,
		"page":      p.Page,
		"page_size": p.PageSize,
	})
}

// CreateAliasRequest defines the tenant mail management contract.
type CreateAliasRequest struct {
	DomainID     int64     `json:"domain_id" binding:"required"`
	LocalPart    string    `json:"local_part"` // empty for catchall
	Target       string    `json:"target" binding:"required"`
	Kind         string    `json:"kind"` // alias|catchall|forward
	SenderLogins *[]string `json:"sender_logins,omitempty"`
}

type aliasSenderLoginsStore interface {
	UpdateAliasSenderLogins(context.Context, store.UpdateAliasSenderLoginsParams) (store.MailboxAliases, error)
}

func validateTenantSenderLogins(kind string, raw []string, mailboxes []store.ListMailboxesByTenantRow) ([]string, bool) {
	if len(raw) > 50 || (kind == "catchall" && len(raw) > 0) {
		return nil, false
	}
	allowed := make(map[string]struct{}, len(mailboxes))
	for _, m := range mailboxes {
		if m.Status == "active" && m.SendEnabled {
			allowed[strings.ToLower(m.Address)] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		addr := strings.ToLower(strings.TrimSpace(item))
		if addr == "" || len(addr) > 254 || !validation.IsValidEmail(addr) {
			return nil, false
		}
		if _, ok := allowed[addr]; !ok {
			return nil, false
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	sort.Strings(out)
	return out, true
}

// canonicalAliasTarget normalizes a user-supplied target before validation and
// storage (MAIL-004). The domain part may be a U-label and is stored in the
// lowercase A-label wire form that the Postfix maps and the routers compare
// against; a non-ASCII local part is reported as the explicit EAI capability
// rejection instead of being silently rewritten. Every other malformed target
// is returned unchanged so the existing INVALID_ALIAS contract, status code
// and message stay exactly as before.
func canonicalAliasTarget(raw string) (target string, eai bool) {
	target = strings.ToLower(strings.TrimSpace(raw))
	normalized, err := validation.NormalizeEmail(target)
	if err != nil {
		return target, errors.Is(err, validation.ErrEAUNotSupported)
	}
	return normalized, false
}

// respondEAINotSupported reports the documented SMTPUTF8 capability boundary.
func respondEAINotSupported(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error": gin.H{"code": "EAI_NOT_SUPPORTED", "message": "mailbox.eai_not_supported"},
	})
}

// Create handles the tenant mail management request.
func (h *AliasHandler) Create(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	var req CreateAliasRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if !requireDomainInScope(c, req.DomainID) {
		return
	}

	domain, err := q.GetDomainByID(c.Request.Context(), store.GetDomainByIDParams{
		TenantID: tenantID,
		ID:       req.DomainID,
	})
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "DOMAIN_NOT_FOUND"}})
		return
	}

	kind := req.Kind
	if kind == "" {
		if req.LocalPart == "" {
			kind = "catchall"
		} else {
			kind = "alias"
		}
	}
	if kind != "alias" && kind != "catchall" && kind != "forward" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if len(req.LocalPart) > 64 || len(req.Target) > 320 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}

	local := strings.ToLower(strings.TrimSpace(req.LocalPart))
	target, eai := canonicalAliasTarget(req.Target)
	if eai {
		respondEAINotSupported(c)
		return
	}

	// Validate rule against domainMail
	existingAliases, err := q.ListAliasesByTenant(c.Request.Context(), tenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	existingMailboxes, err := q.ListMailboxesByTenant(c.Request.Context(), tenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	mailboxAddrs := make([]string, 0, len(existingMailboxes))
	for _, m := range existingMailboxes {
		mailboxAddrs = append(mailboxAddrs, m.Address)
	}

	rules := make([]domainMail.AliasRule, 0, len(existingAliases)+1)
	for _, a := range existingAliases {
		rules = append(rules, domainMail.AliasRule{
			Domain:    a.DomainFqdn,
			LocalPart: a.LocalPart,
			Target:    a.Target,
			Kind:      a.Kind,
		})
	}
	// Add candidate rule
	rules = append(rules, domainMail.AliasRule{
		Domain:    domain.Fqdn,
		LocalPart: local,
		Target:    target,
		Kind:      kind,
	})

	if err := domainMail.ValidateAliases(rules, mailboxAddrs); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_ALIAS", "message": err.Error()},
		})
		return
	}

	// MAIL-02: the tenant-local graph cannot see other tenants, but a routing
	// cycle across tenants would fail the whole-platform render. The database
	// predicate answers with a boolean only, so no other tenant's data is
	// revealed. Catch-all targets are not walkable edges in the renderer.
	if kind != "catchall" {
		// The cycle preflight is a platform-wide boolean by design (a
		// SECURITY DEFINER function that returns one bit and no rows). The
		// tenant route already authorized the target domain above.
		cycles, err := q.AliasWouldCycle(platformCtx(c), store.AliasWouldCycleParams{
			Domain:    domain.Fqdn,
			LocalPart: local,
			Target:    target,
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
			return
		}
		if cycles {
			c.JSON(http.StatusConflict, gin.H{
				"error": gin.H{"code": "ALIAS_CYCLE", "message": "alias.cycle"},
			})
			return
		}
	}

	var validatedLogins []string
	if req.SenderLogins != nil {
		var okLogins bool
		validatedLogins, okLogins = validateTenantSenderLogins(kind, *req.SenderLogins, existingMailboxes)
		if !okLogins {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_SENDER_LOGIN"}})
			return
		}
	}

	alias, err := q.CreateAlias(c.Request.Context(), store.CreateAliasParams{
		TenantID:  tenantID,
		DomainID:  domain.ID,
		LocalPart: local,
		Target:    target,
		Kind:      kind,
		Active:    true,
	})
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "ALIAS_CONFLICT", "message": "alias.already_exists"},
		})
		return
	}
	if req.SenderLogins != nil {
		if slStore, okSL := any(q).(aliasSenderLoginsStore); okSL {
			updated, slErr := slStore.UpdateAliasSenderLogins(c.Request.Context(), store.UpdateAliasSenderLoginsParams{
				TenantID:     tenantID,
				ID:           alias.ID,
				SenderLogins: validatedLogins,
			})
			if slErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
				return
			}
			alias = store.CreateAliasRow{
				ID:           updated.ID,
				TenantID:     updated.TenantID,
				DomainID:     updated.DomainID,
				LocalPart:    updated.LocalPart,
				Target:       updated.Target,
				Kind:         updated.Kind,
				Active:       updated.Active,
				CreatedAt:    updated.CreatedAt,
				SenderLogins: updated.SenderLogins,
			}
		}
	}

	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}

	c.JSON(http.StatusCreated, gin.H{
		"alias": newAliasResponse(
			alias.ID, alias.DomainID, domain.Fqdn, alias.LocalPart, alias.Target, alias.Kind, alias.Active, timeutil.FromMicro(alias.CreatedAt), alias.SenderLogins,
		),
	})
}

// Delete handles the tenant mail management request.
func (h *AliasHandler) Delete(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if lookup, ok := q.(interface {
		GetAliasByID(context.Context, store.GetAliasByIDParams) (store.GetAliasByIDRow, error)
	}); ok {
		if existing, lookupErr := lookup.GetAliasByID(c.Request.Context(), store.GetAliasByIDParams{TenantID: tenantID, ID: id}); lookupErr == nil {
			if !requireDomainInScope(c, existing.DomainID) {
				return
			}
		}
	}

	if err := q.DeleteAlias(c.Request.Context(), store.DeleteAliasParams{
		TenantID: tenantID,
		ID:       id,
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DELETE_FAILED"}})
		return
	}

	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type aliasUpdateStore interface {
	AliasStore
	GetAliasByID(context.Context, store.GetAliasByIDParams) (store.GetAliasByIDRow, error)
	UpdateAlias(context.Context, store.UpdateAliasParams) (store.MailboxAliases, error)
}

// Update validates the entire alias graph with the current rule replaced.
func (h *AliasHandler) Update(c *gin.Context) {
	tid, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(401, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(400, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	q := requestStore[aliasUpdateStore](c, nil)
	if q == nil {
		c.JSON(503, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	existing, err := q.GetAliasByID(c.Request.Context(), store.GetAliasByIDParams{TenantID: tid, ID: id})
	if err != nil {
		c.JSON(404, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
		return
	}
	if !requireDomainInScope(c, existing.DomainID) {
		return
	}
	var in struct {
		LocalPart    *string   `json:"local_part"`
		Target       *string   `json:"target"`
		Kind         *string   `json:"kind"`
		Active       *bool     `json:"active"`
		SenderLogins *[]string `json:"sender_logins,omitempty"`
	}
	if c.ShouldBindJSON(&in) != nil {
		c.JSON(400, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	local, target, kind, active := existing.LocalPart, existing.Target, existing.Kind, existing.Active
	if in.LocalPart != nil {
		local = strings.ToLower(strings.TrimSpace(*in.LocalPart))
	}
	if in.Target != nil {
		normalized, eai := canonicalAliasTarget(*in.Target)
		if eai {
			respondEAINotSupported(c)
			return
		}
		target = normalized
	}
	if in.Kind != nil {
		kind = *in.Kind
	}
	if in.Active != nil {
		active = *in.Active
	}
	if len(local) > 64 || len(target) > 320 || (kind != "alias" && kind != "catchall" && kind != "forward") {
		c.JSON(400, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	aliases, err := q.ListAliasesByTenant(c.Request.Context(), tid)
	if err != nil {
		c.JSON(500, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	mailboxes, err := q.ListMailboxesByTenant(c.Request.Context(), tid)
	if err != nil {
		c.JSON(500, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	rules := []domainMail.AliasRule{}
	addresses := []string{}
	for _, a := range aliases {
		if a.ID != id && a.Active {
			rules = append(rules, domainMail.AliasRule{Domain: a.DomainFqdn, LocalPart: a.LocalPart, Target: a.Target, Kind: a.Kind})
		}
	}
	if active {
		rules = append(rules, domainMail.AliasRule{Domain: existing.DomainFqdn, LocalPart: local, Target: target, Kind: kind})
	}
	for _, m := range mailboxes {
		if m.Status != "deleted" {
			addresses = append(addresses, m.Address)
		}
	}
	if domainMail.ValidateAliases(rules, addresses) != nil {
		c.JSON(400, gin.H{"error": gin.H{"code": "INVALID_ALIAS"}})
		return
	}
	// MAIL-02: same cross-tenant cycle preflight as create.
	if active && kind != "catchall" {
		cycles, err := q.AliasWouldCycle(c.Request.Context(), store.AliasWouldCycleParams{
			Domain:    existing.DomainFqdn,
			LocalPart: local,
			Target:    target,
		})
		if err != nil {
			c.JSON(500, gin.H{"error": gin.H{"code": "DB_ERROR"}})
			return
		}
		if cycles {
			c.JSON(409, gin.H{"error": gin.H{"code": "ALIAS_CYCLE", "message": "alias.cycle"}})
			return
		}
	}
	var validatedLogins []string
	if in.SenderLogins != nil {
		var okLogins bool
		validatedLogins, okLogins = validateTenantSenderLogins(kind, *in.SenderLogins, mailboxes)
		if !okLogins {
			c.JSON(400, gin.H{"error": gin.H{"code": "INVALID_SENDER_LOGIN"}})
			return
		}
	}
	row, err := q.UpdateAlias(c.Request.Context(), store.UpdateAliasParams{TenantID: tid, ID: id, LocalPart: local, Target: target, Kind: kind, Active: active})
	if err != nil {
		c.JSON(409, gin.H{"error": gin.H{"code": "ALIAS_CONFLICT"}})
		return
	}
	if in.SenderLogins != nil {
		if slStore, okSL := any(q).(aliasSenderLoginsStore); okSL {
			updated, slErr := slStore.UpdateAliasSenderLogins(c.Request.Context(), store.UpdateAliasSenderLoginsParams{
				TenantID:     tid,
				ID:           id,
				SenderLogins: validatedLogins,
			})
			if slErr != nil {
				c.JSON(500, gin.H{"error": gin.H{"code": "DB_ERROR"}})
				return
			}
			row = updated
		}
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(200, gin.H{"alias": newAliasResponse(row.ID, row.DomainID, existing.DomainFqdn, row.LocalPart, row.Target, row.Kind, row.Active, timeutil.FromMicro(row.CreatedAt), row.SenderLogins)})
}

// BatchAliasesRequest defines batch operations on aliases.
type BatchAliasesRequest struct {
	Action string  `json:"action" binding:"required"`
	IDs    []int64 `json:"ids" binding:"required,min=1,max=100"`
}

// Batch executes enable, disable, or delete across up to 100 authorized aliases.
func (h *AliasHandler) Batch(c *gin.Context) {
	fallback, _ := h.Store.(aliasUpdateStore)
	q := requestStore[aliasUpdateStore](c, fallback)
	if q == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	tid, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	var req BatchAliasesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if req.Action != "enable" && req.Action != "disable" && req.Action != "delete" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}

	var (
		activeRules []domainMail.AliasRule
		addresses   []string
	)
	if req.Action == "enable" {
		existingAliases, err := q.ListAliasesByTenant(c.Request.Context(), tid)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
			return
		}
		existingMailboxes, err := q.ListMailboxesByTenant(c.Request.Context(), tid)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
			return
		}
		for _, a := range existingAliases {
			if a.Active {
				activeRules = append(activeRules, domainMail.AliasRule{
					Domain:    a.DomainFqdn,
					LocalPart: a.LocalPart,
					Target:    a.Target,
					Kind:      a.Kind,
				})
			}
		}
		for _, m := range existingMailboxes {
			if m.Status != "deleted" {
				addresses = append(addresses, m.Address)
			}
		}
	}

	var affected int
	skippedIDs := make([]int64, 0)
	seen := make(map[int64]bool, len(req.IDs))
	for _, id := range req.IDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		existing, err := q.GetAliasByID(c.Request.Context(), store.GetAliasByIDParams{TenantID: tid, ID: id})
		if err != nil {
			skippedIDs = append(skippedIDs, id)
			continue
		}
		if !domainAllowed(c, existing.DomainID) {
			c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "DOMAIN_SCOPE_FORBIDDEN", "message": "error.DOMAIN_SCOPE_FORBIDDEN"}})
			return
		}
		switch req.Action {
		case "enable":
			candidate := domainMail.AliasRule{
				Domain:    existing.DomainFqdn,
				LocalPart: existing.LocalPart,
				Target:    existing.Target,
				Kind:      existing.Kind,
			}
			if !existing.Active {
				candidateRules := make([]domainMail.AliasRule, len(activeRules)+1)
				copy(candidateRules, activeRules)
				candidateRules[len(activeRules)] = candidate
				if domainMail.ValidateAliases(candidateRules, addresses) != nil {
					skippedIDs = append(skippedIDs, id)
					continue
				}
				if existing.Kind != "catchall" {
					cycles, err := q.AliasWouldCycle(c.Request.Context(), store.AliasWouldCycleParams{
						Domain:    existing.DomainFqdn,
						LocalPart: existing.LocalPart,
						Target:    existing.Target,
					})
					if err != nil {
						c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
						return
					}
					if cycles {
						skippedIDs = append(skippedIDs, id)
						continue
					}
				}
			}
			if _, err := q.UpdateAlias(c.Request.Context(), store.UpdateAliasParams{
				TenantID:  tid,
				ID:        id,
				LocalPart: existing.LocalPart,
				Target:    existing.Target,
				Kind:      existing.Kind,
				Active:    true,
			}); err != nil {
				skippedIDs = append(skippedIDs, id)
				continue
			}
			if !existing.Active {
				activeRules = append(activeRules, candidate)
			}
			affected++
		case "disable":
			if _, err := q.UpdateAlias(c.Request.Context(), store.UpdateAliasParams{
				TenantID:  tid,
				ID:        id,
				LocalPart: existing.LocalPart,
				Target:    existing.Target,
				Kind:      existing.Kind,
				Active:    false,
			}); err != nil {
				skippedIDs = append(skippedIDs, id)
				continue
			}
			affected++
		case "delete":
			if err := q.DeleteAlias(c.Request.Context(), store.DeleteAliasParams{TenantID: tid, ID: id}); err != nil {
				skippedIDs = append(skippedIDs, id)
				continue
			}
			affected++
		}
	}

	if affected > 0 && h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{
		"affected":    affected,
		"skipped_ids": skippedIDs,
	})
}
