package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/store"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

// PlatformStore is the platform-pool query surface used by the admin API.
type PlatformStore interface {
	PlatformOverview(ctx context.Context) (store.PlatformOverviewRow, error)
	PlatformListTenants(ctx context.Context) ([]store.PlatformListTenantsRow, error)
	PlatformUpdateTenantStatus(ctx context.Context, arg store.PlatformUpdateTenantStatusParams) (store.PlatformUpdateTenantStatusRow, error)
	PlatformListBrands(ctx context.Context) ([]store.PlatformListBrandsRow, error)
	PlatformUpsertBrand(ctx context.Context, arg store.PlatformUpsertBrandParams) (store.PlatformUpsertBrandRow, error)
	PlatformListChannels(ctx context.Context) ([]store.Channels, error)
	PlatformUpsertChannel(ctx context.Context, arg store.PlatformUpsertChannelParams) (store.Channels, error)
	PlatformListAuditLogs(ctx context.Context, limit int32) ([]store.AuditLogs, error)
}

// PlatformHandler serves operations authorized by the current platform role.
type PlatformHandler struct {
	Store     PlatformStore
	Pool      *db.Pool
	Reconcile ReconcileTrigger
}

// NewPlatformHandler constructs the platform administration handler.
func NewPlatformHandler(s PlatformStore) *PlatformHandler {
	return &PlatformHandler{Store: s}
}

// PlatformTenant exposes the tenant fields used by the platform console.
type PlatformTenant struct {
	ID           int64     `json:"id"`
	BrandID      int64     `json:"brand_id"`
	Name         string    `json:"name"`
	Slug         string    `json:"slug"`
	Status       string    `json:"status"`
	DomainCount  int64     `json:"domain_count"`
	MailboxCount int64     `json:"mailbox_count"`
	CreatedAt    time.Time `json:"created_at"`
}

// Overview returns aggregate platform resource counts.
func (h *PlatformHandler) Overview(c *gin.Context) {
	row, err := requestStore(c, h.Store).PlatformOverview(platformCtx(c))
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"overview": row})
}

// ListTenants lists tenants with resource counts.
func (h *PlatformHandler) ListTenants(c *gin.Context) {
	rows, err := requestStore(c, h.Store).PlatformListTenants(platformCtx(c))
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	out := make([]PlatformTenant, 0, len(rows))
	for _, row := range rows {
		out = append(out, PlatformTenant{
			ID:           row.ID,
			BrandID:      row.BrandID,
			Name:         row.Name,
			Slug:         row.Slug,
			Status:       row.Status,
			DomainCount:  row.DomainCount,
			MailboxCount: row.MailboxCount,
			CreatedAt:    timeutil.FromMicro(row.CreatedAt),
		})
	}
	c.JSON(http.StatusOK, gin.H{"tenants": out})
}

// SuspendTenant suspends a tenant and schedules configuration application.
func (h *PlatformHandler) SuspendTenant(c *gin.Context) {
	h.setStatus(c, "suspended")
}

// ActivateTenant reactivates a tenant and schedules configuration application.
func (h *PlatformHandler) ActivateTenant(c *gin.Context) {
	h.setStatus(c, "active")
}

// CloseTenant closes a tenant without deleting historical billing data.
func (h *PlatformHandler) CloseTenant(c *gin.Context) {
	h.setStatus(c, "closed")
}

func (h *PlatformHandler) setStatus(c *gin.Context, status string) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if lock, ok := requestStore(c, h.Store).(interface {
		PlatformLockBillingTenant(context.Context, int64) error
	}); ok {
		if err := lock.PlatformLockBillingTenant(c.Request.Context(), id); err != nil {
			authError(c, 500, "DB_ERROR")
			return
		}
	}
	row, err := requestStore(c, h.Store).PlatformUpdateTenantStatus(platformCtx(c), store.PlatformUpdateTenantStatusParams{
		ID:     id,
		Status: status,
	})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "TENANT_NOT_FOUND"}})
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"tenant": PlatformTenant{
		ID:        row.ID,
		BrandID:   row.BrandID,
		Name:      row.Name,
		Slug:      row.Slug,
		Status:    row.Status,
		CreatedAt: timeutil.FromMicro(row.CreatedAt),
	}})
}

// Brands lists the compatibility brand administration view.
func (h *PlatformHandler) Brands(c *gin.Context) {
	rows, err := requestStore(c, h.Store).PlatformListBrands(platformCtx(c))
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		out = append(out, gin.H{"id": r.ID, "slug": r.Slug, "name": r.Name, "logo_url": r.LogoUrl, "favicon_url": r.FaviconUrl, "primary_color": r.PrimaryColor, "theme": r.Theme, "created_at": microTime(r.CreatedAt)})
	}
	c.JSON(http.StatusOK, gin.H{"brands": out})
}

var tenantSlugPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$")

// CreateTenantRequest identifies a tenant and its initial owner.
type CreateTenantRequest struct {
	Name          string `json:"name" binding:"required"`
	Slug          string `json:"slug" binding:"required"`
	BrandSlug     string `json:"brand_slug"`
	OwnerEmail    string `json:"owner_email" binding:"required"`
	OwnerPassword string `json:"owner_password" binding:"required,min=12,max=256"`
	FreeUntil     string `json:"free_until"`
	FreeReason    string `json:"free_reason"`
}

// CreateTenant creates a brand (if needed), tenant and owner account in one
// platform transaction. The owner is not made a platform administrator.
func (h *PlatformHandler) CreateTenant(c *gin.Context) {
	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	var req CreateTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	name := strings.TrimSpace(req.Name)
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	brandSlug := strings.ToLower(strings.TrimSpace(req.BrandSlug))
	if brandSlug == "" {
		brandSlug = "default"
	}
	owner := strings.ToLower(strings.TrimSpace(req.OwnerEmail))
	if name == "" || !tenantSlugPattern.MatchString(slug) || !tenantSlugPattern.MatchString(brandSlug) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if !strings.Contains(owner, "@") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	status := "pending"
	var freeEnd time.Time
	if req.FreeUntil != "" {
		until, e := time.Parse(time.RFC3339, req.FreeUntil)
		if e != nil || !until.After(time.Now()) || strings.TrimSpace(req.FreeReason) == "" || len(req.FreeReason) > 2000 {
			authError(c, 400, "INVALID_PARAMS")
			return
		}
		status = "active"
		freeEnd = until.UTC()
	} else if strings.TrimSpace(req.FreeReason) != "" {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	hash, err := panelpassword.HashContext(c.Request.Context(), req.OwnerPassword)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "HASH_FAILED"}})
		return
	}

	q, finish, rollback, err := platformMutationQueries(c, h.Pool)
	if err != nil {
		authError(c, 500, "DB_ERROR")
		return
	}
	defer rollback()
	brandID, err := q.PlatformEnsureManagedBrand(c.Request.Context(), store.PlatformEnsureManagedBrandParams{Slug: brandSlug, Name: req.Name})
	if supportError(c, err) {
		return
	}
	tenantID, err := q.PlatformCreateManagedTenant(c.Request.Context(), store.PlatformCreateManagedTenantParams{BrandID: brandID, Name: name, Slug: slug, Status: status})
	if err != nil {
		if !respondConstraintError(c, err) {
			authError(c, 409, "TENANT_EXISTS")
		}
		return
	}
	userID, err := q.PlatformFindManagedUser(c.Request.Context(), owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		userID, err = q.PlatformCreateManagedUser(c.Request.Context(), store.PlatformCreateManagedUserParams{Email: owner, PasswordHash: hash, DisplayName: pgtype.Text{String: name, Valid: true}})
	case err != nil:
	}
	if supportError(c, err) {
		return
	}
	if supportError(c, q.PlatformGrantTenantOwner(c.Request.Context(), store.PlatformGrantTenantOwnerParams{UserID: userID, TenantID: tenantID})) {
		return
	}
	if _, err = q.PlatformSetTenantOwner(c.Request.Context(), store.PlatformSetTenantOwnerParams{ID: tenantID, OwnerUserID: pgtype.Int8{Int64: userID, Valid: true}}); supportError(c, err) {
		return
	}
	if !freeEnd.IsZero() {
		middleware.SetPlatformAuditDetail(c, map[string]any{"free_until": freeEnd.Format(time.RFC3339), "grant_reason": strings.TrimSpace(req.FreeReason)})
	}
	middleware.SetPlatformAuditTenant(c, tenantID)
	if supportError(c, finish()) {
		return
	}
	c.JSON(http.StatusCreated, gin.H{"tenant": PlatformTenant{
		ID: tenantID, BrandID: brandID, Name: name, Slug: slug, Status: status,
	}})
}

// BrandInput defines editable visual branding fields.
type BrandInput struct {
	Slug         string          `json:"slug" binding:"required"`
	Name         string          `json:"name" binding:"required"`
	Theme        json.RawMessage `json:"theme"`
	LogoURL      string          `json:"logo_url"`
	FaviconURL   string          `json:"favicon_url"`
	PrimaryColor string          `json:"primary_color"`
}

// UpsertBrand serves the compatibility brand upsert implementation.
func (h *PlatformHandler) UpsertBrand(c *gin.Context) {
	var in BrandInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	theme := in.Theme
	if len(theme) == 0 {
		theme = json.RawMessage("{}")
	}
	if !json.Valid(theme) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	brand, err := requestStore(c, h.Store).PlatformUpsertBrand(platformCtx(c), store.PlatformUpsertBrandParams{
		Slug: in.Slug, Name: in.Name, Theme: theme,
		LogoUrl: textOrNull(in.LogoURL), FaviconUrl: textOrNull(in.FaviconURL),
		PrimaryColor: textOrNull(in.PrimaryColor),
	})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"brand": gin.H{"id": brand.ID, "slug": brand.Slug, "name": brand.Name, "logo_url": brand.LogoUrl, "favicon_url": brand.FaviconUrl, "primary_color": brand.PrimaryColor, "theme": brand.Theme, "created_at": microTime(brand.CreatedAt)}})
}

func textOrNull(value string) pgtype.Text {
	value = strings.TrimSpace(value)
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// ChannelInput defines a distribution channel and commission settings.
type ChannelInput struct {
	Code          string          `json:"code" binding:"required"`
	Name          string          `json:"name" binding:"required"`
	Kind          string          `json:"kind"`
	CommissionBps int32           `json:"commission_bps"`
	BrandID       *int64          `json:"brand_id"`
	ParentID      *int64          `json:"parent_id"`
	Contact       json.RawMessage `json:"contact"`
	Active        *bool           `json:"active"`
}

// Channels lists platform-managed distribution channels.
func (h *PlatformHandler) Channels(c *gin.Context) {
	rows, err := requestStore(c, h.Store).PlatformListChannels(platformCtx(c))
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		out = append(out, channelDTO(r))
	}
	c.JSON(http.StatusOK, gin.H{"channels": out})
}

// UpsertChannel validates and saves a distribution channel.
func (h *PlatformHandler) UpsertChannel(c *gin.Context) {
	var in ChannelInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	kind := in.Kind
	if kind == "" {
		kind = "agent"
	}
	if kind != "self" && kind != "agent" && kind != "reseller" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if in.CommissionBps < 0 || in.CommissionBps > 10000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	contact := in.Contact
	if len(contact) == 0 {
		contact = json.RawMessage("{}")
	}
	if !json.Valid(contact) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	var brandID, parentID pgtype.Int8
	if in.BrandID != nil {
		brandID = pgtype.Int8{Int64: *in.BrandID, Valid: true}
	}
	if in.ParentID != nil {
		parentID = pgtype.Int8{Int64: *in.ParentID, Valid: true}
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	row, err := requestStore(c, h.Store).PlatformUpsertChannel(platformCtx(c), store.PlatformUpsertChannelParams{
		BrandID: brandID, Code: in.Code, Name: in.Name, Kind: kind,
		CommissionBps: in.CommissionBps, ParentID: parentID,
		Contact: contact, Active: active,
	})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"channel": channelDTO(row)})
}

func channelDTO(r store.Channels) gin.H {
	return gin.H{"id": r.ID, "brand_id": r.BrandID, "code": r.Code, "name": r.Name, "kind": r.Kind, "commission_bps": r.CommissionBps, "parent_id": r.ParentID, "contact": r.Contact, "active": r.Active, "created_at": microTime(r.CreatedAt)}
}

// UpdateTenantRequest supplies the tenant display name.
type UpdateTenantRequest struct {
	Name string `json:"name" binding:"required"`
}

// UpdateTenant changes a tenant display name.
func (h *PlatformHandler) UpdateTenant(c *gin.Context) {
	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	var req UpdateTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if _, err := requestStore(c, db.Queries(h.Pool.Pool)).PlatformRenameTenant(c.Request.Context(), store.PlatformRenameTenantParams{ID: id, Name: strings.TrimSpace(req.Name)}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// TransferOwnerRequest identifies an existing account as the new tenant owner.
type TransferOwnerRequest struct {
	Email string `json:"email" binding:"required"`
}

// TransferOwner atomically transfers tenant ownership.
func (h *PlatformHandler) TransferOwner(c *gin.Context) {
	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	var req TransferOwnerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	q, finish, rollback, err := platformMutationQueries(c, h.Pool)
	if supportError(c, err) {
		return
	}
	defer rollback()
	if supportError(c, q.PlatformLockBillingTenant(c.Request.Context(), id)) {
		return
	}
	userID, err := q.PlatformFindManagedUser(c.Request.Context(), email)
	if err != nil {
		authError(c, 404, "USER_NOT_FOUND")
		return
	}
	if supportError(c, q.PlatformDemotePreviousOwners(c.Request.Context(), store.PlatformDemotePreviousOwnersParams{TenantID: id, UserID: userID})) {
		return
	}
	if supportError(c, q.PlatformGrantTenantOwner(c.Request.Context(), store.PlatformGrantTenantOwnerParams{UserID: userID, TenantID: id})) {
		return
	}
	if _, err = q.PlatformSetTenantOwner(c.Request.Context(), store.PlatformSetTenantOwnerParams{ID: id, OwnerUserID: pgtype.Int8{Int64: userID, Valid: true}}); supportError(c, err) {
		return
	}
	if supportError(c, finish()) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "owner_user_id": userID})
}

// AuditLogs lists redacted platform audit events.
func (h *PlatformHandler) AuditLogs(c *gin.Context) {
	limit := int32(100)
	if raw := c.Query("limit"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 32); err == nil && v > 0 && v <= 500 {
			limit = int32(v)
		}
	}
	logs, err := requestStore(c, h.Store).PlatformListAuditLogs(platformCtx(c), limit)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"logs": auditResponses(logs)})
}

type assumeTenantRequest struct {
	Reason string `json:"reason"`
}

func clientActorIP(c *gin.Context) *netip.Addr {
	if addr, err := netip.ParseAddr(c.ClientIP()); err == nil {
		return &addr
	}
	return nil
}

// AssumeTenant switches the platform admin's active session to inspect a target tenant.
func (h *PlatformHandler) AssumeTenant(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	var req assumeTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	val, exists := c.Get(middleware.ContextSession)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	session, ok := val.(store.Sessions)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: session.UserID})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.New(tx)
	tenant, err := q.PlatformGetTenantByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "TENANT_NOT_FOUND"}})
		return
	}
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	if tenant.Status != "active" && tenant.Status != "pending" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "TENANT_NOT_ASSUMABLE"}})
		return
	}
	if brand, branded := c.Get(middleware.ContextBrandID); branded && tenant.BrandID != brand.(int64) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN"}})
		return
	}

	var prevTenantID *int64
	if session.TenantID.Valid {
		prev := session.TenantID.Int64
		prevTenantID = &prev
	}
	detail, _ := json.Marshal(map[string]any{
		"actor_user_id":      session.UserID,
		"target_tenant_id":   tenant.ID,
		"previous_tenant_id": prevTenantID,
		"reason":             strings.TrimSpace(req.Reason),
	})
	if _, err := q.CreateAuditLog(ctx, storepg.CreateAuditLogParams{
		TenantID:    pgtype.Int8{Int64: tenant.ID, Valid: true},
		ActorUserID: pgtype.Int8{Int64: session.UserID, Valid: true},
		ActorIp:     clientActorIP(c),
		Action:      "platform.tenant.assume",
		TargetType:  pgtype.Text{String: "tenant", Valid: true},
		TargetID:    pgtype.Text{String: strconv.FormatInt(tenant.ID, 10), Valid: true},
		Detail:      detail,
	}); err != nil {
		middleware.RecordAuditFailure(true)
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "AUDIT_UNAVAILABLE"}})
		return
	}
	if err := q.UpdateSessionTenant(ctx, storepg.UpdateSessionTenantParams{
		ID:       session.ID,
		TenantID: pgtype.Int8{Int64: tenant.ID, Valid: true},
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"tenant_id":   tenant.ID,
		"tenant_name": tenant.Name,
		"tenant_slug": tenant.Slug,
	})
}

// ExitAssumeTenant exits tenant inspection and restores the admin's home tenant (or NULL if tenantless).
func (h *PlatformHandler) ExitAssumeTenant(c *gin.Context) {
	val, exists := c.Get(middleware.ContextSession)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	session, ok := val.(store.Sessions)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	if h.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform, ActorID: session.UserID})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.New(tx)
	tenants, err := q.GetUserTenants(ctx, session.UserID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	var homeTenantID pgtype.Int8
	var restoredTenantID *int64
	brandID, branded := c.Get(middleware.ContextBrandID)
	for _, t := range tenants {
		if branded && t.BrandID != brandID.(int64) {
			continue
		}
		homeTenantID = pgtype.Int8{Int64: t.ID, Valid: true}
		id := t.ID
		restoredTenantID = &id
		break
	}

	var exitedTenantID *int64
	var targetID pgtype.Text
	if session.TenantID.Valid {
		exited := session.TenantID.Int64
		exitedTenantID = &exited
		targetID = pgtype.Text{String: strconv.FormatInt(exited, 10), Valid: true}
	}
	detail, _ := json.Marshal(map[string]any{
		"actor_user_id":      session.UserID,
		"exited_tenant_id":   exitedTenantID,
		"restored_tenant_id": restoredTenantID,
	})
	if _, err := q.CreateAuditLog(ctx, storepg.CreateAuditLogParams{
		TenantID:    session.TenantID,
		ActorUserID: pgtype.Int8{Int64: session.UserID, Valid: true},
		ActorIp:     clientActorIP(c),
		Action:      "platform.tenant.assume_exit",
		TargetType:  pgtype.Text{String: "tenant", Valid: true},
		TargetID:    targetID,
		Detail:      detail,
	}); err != nil {
		middleware.RecordAuditFailure(true)
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "AUDIT_UNAVAILABLE"}})
		return
	}
	if err := q.UpdateSessionTenant(ctx, storepg.UpdateSessionTenantParams{
		ID:       session.ID,
		TenantID: homeTenantID,
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"tenant_id": restoredTenantID,
	})
}
