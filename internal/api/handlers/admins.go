// Package handlers implements the HTTP API handlers for the urMail control plane and webmail.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/passwordwork"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

var (
	errAdminNotFound           = errors.New("admin not found")
	errAdminExists             = errors.New("admin already exists")
	errMailboxNotFound         = errors.New("mailbox not found")
	errAdminMailboxRequired    = errors.New("administrator requires a hosted mailbox")
	errLastSuperAdminProtected = errors.New("last active super admin cannot be removed or demoted")
)

// AdminRecord is the JSON representation of a platform administrator.
type AdminRecord struct {
	ID               int64     `json:"id"`
	MailboxID        int64     `json:"mailbox_id,omitempty"`
	Email            string    `json:"email"`
	DisplayName      string    `json:"display_name"`
	Status           string    `json:"status"`
	MFAEnabled       bool      `json:"mfa_enabled"`
	RolePreset       string    `json:"role_preset"`
	IsSuperAdmin     bool      `json:"is_super_admin"`
	Permissions      []string  `json:"permissions"`
	DomainScope      string    `json:"domain_scope"`
	AllowedDomainIDs []int64   `json:"allowed_domain_ids"`
	CreatedAt        time.Time `json:"created_at"`
}

// AdminDomainOption describes an assignable domain for domain-scoped admins.
type AdminDomainOption struct {
	ID     int64  `json:"id"`
	FQDN   string `json:"fqdn"`
	Status string `json:"status"`
}

// AdminPresetOption describes a built-in role preset for the UI.
type AdminPresetOption struct {
	ID          string   `json:"id"`
	Permissions []string `json:"permissions"`
}

// AdminStore defines persistence operations for multi-admin lifecycle & RBAC.
type AdminStore interface {
	ListAdmins(ctx context.Context, includeLegacy bool) ([]AdminRecord, []AdminDomainOption, error)
	CreateAdmin(ctx context.Context, in AdminCreateInput) (AdminRecord, error)
	UpdateAdmin(ctx context.Context, targetID int64, in AdminUpdateInput) (AdminRecord, error)
	ResetAdminPassword(ctx context.Context, targetID int64, passwordHash string) error
	ResetAdminMFA(ctx context.Context, targetID int64) error
	RevokeAdminSessions(ctx context.Context, targetID int64) error
	DeleteAdmin(ctx context.Context, targetID int64) error
}

// AdminCreateInput holds validated fields for creating an administrator.
type AdminCreateInput struct {
	MailboxID           int64
	Email               string
	DisplayName         string
	PasswordHash        string
	MailboxPasswordHash string
	RolePreset          string
	IsSuperAdmin        bool
	Permissions         []string
	DomainScope         string
	AllowedDomainIDs    []int64
	CreatedBy           int64
}

type mailboxPasswordResetter interface {
	ResetAdminPasswords(ctx context.Context, targetID int64, panelHash, mailboxHash string) error
}

// AdminUpdateInput holds validated fields for updating an administrator.
type AdminUpdateInput struct {
	DisplayName      *string
	Status           *string
	RolePreset       *string
	IsSuperAdmin     *bool
	Permissions      *[]string
	DomainScope      *string
	AllowedDomainIDs *[]int64
}

// AdminsHandler serves /api/v1/admins endpoints.
type AdminsHandler struct {
	Store AdminStore
}

// NewAdminsHandler constructs an AdminsHandler backed by Pool.
func NewAdminsHandler(pool *db.Pool) *AdminsHandler {
	if pool == nil {
		return &AdminsHandler{}
	}
	return &AdminsHandler{Store: &pgAdminStore{pool: pool}}
}

func presetOptions() []AdminPresetOption {
	presets := []string{
		rbac.PresetSuperAdmin,
		rbac.PresetMailAdmin,
		rbac.PresetOpsAdmin,
		rbac.PresetSecurityAuditor,
	}
	out := make([]AdminPresetOption, 0, len(presets))
	for _, id := range presets {
		out = append(out, AdminPresetOption{
			ID:          id,
			Permissions: rbac.PresetPermissions(id),
		})
	}
	return out
}

// List returns all administrators, built-in role presets, permission catalog, and domains.
func (h *AdminsHandler) List(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	includeLegacy := c.Query("include_legacy") == "true"
	admins, domains, err := h.Store.ListAdmins(c.Request.Context(), includeLegacy)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if admins == nil {
		admins = []AdminRecord{}
	}
	if domains == nil {
		domains = []AdminDomainOption{}
	}
	p := parsePageParams(c, 20)
	presetFilter := strings.TrimSpace(c.Query("role_preset"))
	filtered := make([]AdminRecord, 0, len(admins))
	for _, a := range admins {
		if p.Status != "" && p.Status != "all" && a.Status != p.Status {
			continue
		}
		if presetFilter != "" && presetFilter != "all" && a.RolePreset != presetFilter {
			continue
		}
		if p.Query != "" {
			if !strings.Contains(strings.ToLower(a.Email), p.Query) &&
				!strings.Contains(strings.ToLower(a.DisplayName), p.Query) {
				continue
			}
		}
		filtered = append(filtered, a)
	}
	paged, total := slicePage(filtered, p.Page, p.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"admins":      paged,
		"total":       total,
		"page":        p.Page,
		"page_size":   p.PageSize,
		"presets":     presetOptions(),
		"permissions": rbac.AllPermissions(),
		"domains":     domains,
	})
}

type createAdminRequest struct {
	MailboxID        int64    `json:"mailbox_id"`
	Email            string   `json:"email"`
	DisplayName      string   `json:"display_name"`
	Password         string   `json:"password"`
	RolePreset       string   `json:"role_preset"`
	IsSuperAdmin     bool     `json:"is_super_admin"`
	Permissions      []string `json:"permissions"`
	DomainScope      string   `json:"domain_scope"`
	AllowedDomainIDs []int64  `json:"allowed_domain_ids"`
}

// Create creates a new panel administrator with validated RBAC and domain scope.
func (h *AdminsHandler) Create(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var req createAdminRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if req.MailboxID <= 0 {
		addr, err := mail.ParseAddress(email)
		if err != nil || strings.ToLower(addr.Address) != email {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		if passwordwork.ValidateNew(req.Password) != nil {
			authError(c, http.StatusBadRequest, "PASSWORD_POLICY_INVALID")
			return
		}
	} else if req.Password != "" && passwordwork.ValidateNew(req.Password) != nil {
		authError(c, http.StatusBadRequest, "PASSWORD_POLICY_INVALID")
		return
	}

	preset, isSuper, perms, domainScope, domainIDs, ok := normalizeAdminRBAC(c, req.RolePreset, req.IsSuperAdmin, req.Permissions, req.DomainScope, req.AllowedDomainIDs)
	if !ok {
		return
	}
	if !callerMayGrant(c, isSuper, perms, domainScope, domainIDs) {
		authError(c, http.StatusForbidden, "PRIVILEGE_ESCALATION_DENIED")
		return
	}

	var hash, mboxHash string
	if req.Password != "" {
		var err error
		hash, err = panelpassword.HashContext(c.Request.Context(), req.Password)
		if err != nil {
			authError(c, http.StatusInternalServerError, "HASH_FAILED")
			return
		}
		var mboxErr error
		mboxHash, mboxErr = domainMail.HashPasswordContext(c.Request.Context(), req.Password)
		if mboxErr != nil {
			authError(c, http.StatusInternalServerError, "HASH_FAILED")
			return
		}
	} else {
		randTok, tokErr := randomHexToken()
		if tokErr != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		var err error
		hash, err = panelpassword.HashContext(c.Request.Context(), randTok)
		if err != nil {
			authError(c, http.StatusInternalServerError, "HASH_FAILED")
			return
		}
	}
	actorID, _ := middleware.GetUserID(c)
	created, err := h.Store.CreateAdmin(c.Request.Context(), AdminCreateInput{
		MailboxID:           req.MailboxID,
		Email:               email,
		DisplayName:         strings.TrimSpace(req.DisplayName),
		PasswordHash:        hash,
		MailboxPasswordHash: mboxHash,
		RolePreset:          preset,
		IsSuperAdmin:        isSuper,
		Permissions:         perms,
		DomainScope:         domainScope,
		AllowedDomainIDs:    domainIDs,
		CreatedBy:           actorID,
	})
	if errors.Is(err, errMailboxNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if errors.Is(err, errAdminMailboxRequired) {
		authError(c, http.StatusUnprocessableEntity, "ADMIN_MAILBOX_REQUIRED")
		return
	}
	if errors.Is(err, errAdminExists) {
		authError(c, http.StatusConflict, "ADMIN_ALREADY_EXISTS")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"admin": created})
}

type updateAdminRequest struct {
	DisplayName      *string   `json:"display_name"`
	Status           *string   `json:"status"`
	RolePreset       *string   `json:"role_preset"`
	IsSuperAdmin     *bool     `json:"is_super_admin"`
	Permissions      *[]string `json:"permissions"`
	DomainScope      *string   `json:"domain_scope"`
	AllowedDomainIDs *[]int64  `json:"allowed_domain_ids"`
}

// Update modifies an administrator's profile, status, permissions, or domain scope.
func (h *AdminsHandler) Update(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	targetID, ok := parseAdminIDParam(c)
	if !ok {
		return
	}
	if !h.callerMayModifyTargetAdmin(c, targetID) {
		return
	}
	var req updateAdminRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	var in AdminUpdateInput
	if req.DisplayName != nil {
		v := strings.TrimSpace(*req.DisplayName)
		in.DisplayName = &v
	}
	if req.Status != nil {
		st := strings.TrimSpace(*req.Status)
		if st != "active" && st != "disabled" {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		in.Status = &st
	}
	if req.RolePreset != nil || req.IsSuperAdmin != nil || req.Permissions != nil || req.DomainScope != nil || req.AllowedDomainIDs != nil {
		rawPreset := rbac.PresetCustom
		if req.RolePreset != nil {
			rawPreset = *req.RolePreset
		}
		rawSuper := false
		if req.IsSuperAdmin != nil {
			rawSuper = *req.IsSuperAdmin
		}
		var rawPerms []string
		if req.Permissions != nil {
			rawPerms = *req.Permissions
		}
		rawScope := rbac.DomainScopeAll
		if req.DomainScope != nil {
			rawScope = *req.DomainScope
		}
		var rawDomains []int64
		if req.AllowedDomainIDs != nil {
			rawDomains = *req.AllowedDomainIDs
		}

		preset, isSuper, perms, domainScope, domainIDs, valid := normalizeAdminRBAC(c, rawPreset, rawSuper, rawPerms, rawScope, rawDomains)
		if !valid {
			return
		}
		if !callerMayGrant(c, isSuper, perms, domainScope, domainIDs) {
			authError(c, http.StatusForbidden, "PRIVILEGE_ESCALATION_DENIED")
			return
		}
		if req.RolePreset != nil || req.IsSuperAdmin != nil {
			in.RolePreset = &preset
		}
		if req.IsSuperAdmin != nil || req.RolePreset != nil {
			in.IsSuperAdmin = &isSuper
		}
		if req.Permissions != nil || req.RolePreset != nil || req.IsSuperAdmin != nil {
			in.Permissions = &perms
		}
		if req.DomainScope != nil || req.IsSuperAdmin != nil {
			in.DomainScope = &domainScope
		}
		if req.AllowedDomainIDs != nil || req.DomainScope != nil || req.IsSuperAdmin != nil {
			in.AllowedDomainIDs = &domainIDs
		}
	}

	updated, err := h.Store.UpdateAdmin(c.Request.Context(), targetID, in)
	if errors.Is(err, errAdminNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if errors.Is(err, errLastSuperAdminProtected) {
		authError(c, http.StatusConflict, "LAST_SUPER_ADMIN_PROTECTED")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"admin": updated})
}

// ResetPassword rotates an administrator's password and revokes existing sessions.
func (h *AdminsHandler) ResetPassword(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	targetID, ok := parseAdminIDParam(c)
	if !ok {
		return
	}
	if !h.callerMayModifyTargetAdmin(c, targetID) {
		return
	}
	var req struct {
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || passwordwork.ValidateNew(req.Password) != nil {
		authError(c, http.StatusBadRequest, "PASSWORD_POLICY_INVALID")
		return
	}
	hash, err := panelpassword.HashContext(c.Request.Context(), req.Password)
	if err != nil {
		authError(c, http.StatusInternalServerError, "HASH_FAILED")
		return
	}
	mboxHash, mboxErr := domainMail.HashPasswordContext(c.Request.Context(), req.Password)
	if mboxErr != nil {
		authError(c, http.StatusInternalServerError, "HASH_FAILED")
		return
	}
	if resetter, ok := h.Store.(mailboxPasswordResetter); ok {
		err = resetter.ResetAdminPasswords(c.Request.Context(), targetID, hash, mboxHash)
	} else {
		err = h.Store.ResetAdminPassword(c.Request.Context(), targetID, hash)
	}
	if errors.Is(err, errAdminNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// ResetMFA disables MFA and clears recovery codes for the target admin.
func (h *AdminsHandler) ResetMFA(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	targetID, ok := parseAdminIDParam(c)
	if !ok {
		return
	}
	if !h.callerMayModifyTargetAdmin(c, targetID) {
		return
	}
	err := h.Store.ResetAdminMFA(c.Request.Context(), targetID)
	if errors.Is(err, errAdminNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// RevokeSessions terminates all active panel sessions for the target admin.
func (h *AdminsHandler) RevokeSessions(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	targetID, ok := parseAdminIDParam(c)
	if !ok {
		return
	}
	if !h.callerMayModifyTargetAdmin(c, targetID) {
		return
	}
	err := h.Store.RevokeAdminSessions(c.Request.Context(), targetID)
	if errors.Is(err, errAdminNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Delete removes an administrator (or disables if referenced by audit logs).
func (h *AdminsHandler) Delete(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	targetID, ok := parseAdminIDParam(c)
	if !ok {
		return
	}
	if !h.callerMayModifyTargetAdmin(c, targetID) {
		return
	}
	actorID, _ := middleware.GetUserID(c)
	if actorID == targetID {
		authError(c, http.StatusConflict, "CANNOT_DELETE_SELF")
		return
	}
	err := h.Store.DeleteAdmin(c.Request.Context(), targetID)
	if errors.Is(err, errAdminNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if errors.Is(err, errLastSuperAdminProtected) {
		authError(c, http.StatusConflict, "LAST_SUPER_ADMIN_PROTECTED")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.Status(http.StatusNoContent)
}

func parseAdminIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return 0, false
	}
	return id, true
}

func normalizeAdminRBAC(c *gin.Context, rawPreset string, rawSuper bool, rawPerms []string, rawScope string, rawDomains []int64) (preset string, isSuper bool, perms []string, domainScope string, domainIDs []int64, ok bool) {
	preset = strings.TrimSpace(rawPreset)
	if preset == "" {
		if rawSuper {
			preset = rbac.PresetSuperAdmin
		} else {
			preset = rbac.PresetCustom
		}
	}
	if !rbac.ValidPreset(preset) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	isSuper = rawSuper || preset == rbac.PresetSuperAdmin
	if isSuper {
		preset = rbac.PresetSuperAdmin
		perms = rbac.AllPermissions()
		domainScope = rbac.DomainScopeAll
		domainIDs = []int64{}
		ok = true
		return
	}

	if len(rawPerms) == 0 && preset != rbac.PresetCustom {
		rawPerms = rbac.PresetPermissions(preset)
	}
	cleanPerms, err := rbac.ValidatePermissions(rawPerms)
	if err != nil || len(cleanPerms) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	perms = cleanPerms

	domainScope = strings.TrimSpace(rawScope)
	if domainScope == "" {
		domainScope = rbac.DomainScopeAll
	}
	if domainScope != rbac.DomainScopeAll && domainScope != rbac.DomainScopeSelected {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if domainScope == rbac.DomainScopeSelected {
		seen := make(map[int64]struct{}, len(rawDomains))
		for _, id := range rawDomains {
			if id > 0 {
				if _, exists := seen[id]; !exists {
					seen[id] = struct{}{}
					domainIDs = append(domainIDs, id)
				}
			}
		}
		slices.Sort(domainIDs)
	}
	if domainIDs == nil {
		domainIDs = []int64{}
	}
	ok = true
	return
}

func callerMayGrant(c *gin.Context, targetSuper bool, targetPerms []string, targetDomainScope string, targetDomainIDs []int64) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil {
		return true
	}
	if access.IsSuperAdmin {
		return true
	}
	if targetSuper {
		return false
	}
	for _, perm := range targetPerms {
		if perm == rbac.PermAdminsManage {
			return false
		}
		if !rbac.HasPermission(false, access.Permissions, perm) {
			return false
		}
	}
	return domainScopeSubset(access, targetDomainScope, targetDomainIDs)
}

func domainScopeSubset(access *middleware.AdminAccess, targetScope string, targetDomainIDs []int64) bool {
	if access == nil || access.IsSuperAdmin || access.DomainScope != rbac.DomainScopeSelected {
		return true
	}
	if targetScope != rbac.DomainScopeSelected {
		return false
	}
	for _, id := range targetDomainIDs {
		if !slices.Contains(access.AllowedDomainIDs, id) {
			return false
		}
	}
	return true
}

func (h *AdminsHandler) callerMayModifyTargetAdmin(c *gin.Context, targetID int64) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil || access.IsSuperAdmin {
		return true
	}
	admins, _, err := h.Store.ListAdmins(c.Request.Context(), true)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return false
	}
	for _, a := range admins {
		if a.ID != targetID {
			continue
		}
		if a.IsSuperAdmin || rbac.HasPermission(false, a.Permissions, rbac.PermAdminsManage) {
			authError(c, http.StatusForbidden, "FORBIDDEN")
			return false
		}
		for _, perm := range a.Permissions {
			if !rbac.HasPermission(false, access.Permissions, perm) {
				authError(c, http.StatusForbidden, "FORBIDDEN")
				return false
			}
		}
		if !domainScopeSubset(access, a.DomainScope, a.AllowedDomainIDs) {
			authError(c, http.StatusForbidden, "FORBIDDEN")
			return false
		}
		return true
	}
	return true
}

type pgAdminStore struct {
	pool *db.Pool
}

func (s *pgAdminStore) ListAdmins(ctx context.Context, includeLegacy bool) ([]AdminRecord, []AdminDomainOption, error) {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	query := `
		SELECT u.id, COALESCE(ap.mailbox_id, 0), u.email, COALESCE(u.display_name, ''), u.status, u.mfa_enabled,
		       COALESCE(ap.role_preset, 'custom'),
		       COALESCE(ap.is_super_admin, false),
		       COALESCE(ap.permissions, '{}'::text[]),
		       COALESCE(ap.domain_scope, 'all'),
		       u.created_at
		FROM public.users u
		LEFT JOIN identity.admin_profiles ap ON ap.user_id = u.id`
	if !includeLegacy {
		query += ` WHERE ap.user_id IS NOT NULL`
	}
	query += ` ORDER BY COALESCE(ap.is_super_admin, false) DESC, u.id ASC`

	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	var admins []AdminRecord
	for rows.Next() {
		var rec AdminRecord
		var perms []string
		if scanErr := rows.Scan(
			&rec.ID, &rec.MailboxID, &rec.Email, &rec.DisplayName, &rec.Status, &rec.MFAEnabled,
			&rec.RolePreset, &rec.IsSuperAdmin, &perms, &rec.DomainScope, &rec.CreatedAt,
		); scanErr != nil {
			rows.Close()
			return nil, nil, scanErr
		}
		rec.Permissions = rbac.EffectivePermissions(rec.IsSuperAdmin, perms)
		rec.AllowedDomainIDs = []int64{}
		admins = append(admins, rec)
	}
	rows.Close()

	scopeRows, err := tx.Query(ctx, `SELECT user_id, domain_id FROM identity.admin_domain_scopes ORDER BY user_id ASC, domain_id ASC`)
	if err != nil {
		return nil, nil, err
	}
	scopeMap := make(map[int64][]int64)
	for scopeRows.Next() {
		var uid, did int64
		if scanErr := scopeRows.Scan(&uid, &did); scanErr == nil {
			scopeMap[uid] = append(scopeMap[uid], did)
		}
	}
	scopeRows.Close()
	for i := range admins {
		if ids, ok := scopeMap[admins[i].ID]; ok {
			admins[i].AllowedDomainIDs = ids
		}
	}

	domRows, err := tx.Query(ctx, `SELECT id, fqdn, status FROM public.domains ORDER BY fqdn ASC`)
	if err != nil {
		return nil, nil, err
	}
	var domains []AdminDomainOption
	for domRows.Next() {
		var d AdminDomainOption
		if scanErr := domRows.Scan(&d.ID, &d.FQDN, &d.Status); scanErr == nil {
			domains = append(domains, d)
		}
	}
	domRows.Close()

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return admins, domains, nil
}

func (s *pgAdminStore) CreateAdmin(ctx context.Context, in AdminCreateInput) (AdminRecord, error) {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return AdminRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec AdminRecord
	var mailboxID pgtype.Int8

	if in.MailboxID > 0 {
		var (
			mboxAddr          string
			mboxDisplayName   string
			mboxMFAEnabled    bool
			mboxMFASecret     pgtype.Text
			mboxRecoveryCodes []byte
		)
		mbErr := tx.QueryRow(ctx,
			`SELECT address, COALESCE(display_name, ''), mfa_enabled, mfa_secret, COALESCE(mfa_recovery_codes, '[]'::jsonb)
			 FROM public.mailboxes
			 WHERE id = $1 AND status = 'active'`,
			in.MailboxID,
		).Scan(&mboxAddr, &mboxDisplayName, &mboxMFAEnabled, &mboxMFASecret, &mboxRecoveryCodes)
		if errors.Is(mbErr, pgx.ErrNoRows) {
			return AdminRecord{}, errMailboxNotFound
		}
		if mbErr != nil {
			return AdminRecord{}, mbErr
		}
		var existingProfileUID int64
		if profErr := tx.QueryRow(ctx,
			`SELECT user_id FROM identity.admin_profiles WHERE mailbox_id = $1 LIMIT 1`,
			in.MailboxID,
		).Scan(&existingProfileUID); profErr == nil {
			return AdminRecord{}, errAdminExists
		} else if !errors.Is(profErr, pgx.ErrNoRows) {
			return AdminRecord{}, profErr
		}

		displayName := in.DisplayName
		if displayName == "" {
			displayName = mboxDisplayName
		}
		var existingID int64
		uErr := tx.QueryRow(ctx, `SELECT id FROM public.users WHERE lower(email) = lower($1)`, mboxAddr).Scan(&existingID)
		switch {
		case uErr == nil:
			var hasProfile bool
			if pErr := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.admin_profiles WHERE user_id = $1)`, existingID).Scan(&hasProfile); pErr != nil {
				return AdminRecord{}, pErr
			}
			if hasProfile {
				return AdminRecord{}, errAdminExists
			}
			if err := tx.QueryRow(ctx,
				`UPDATE public.users
				 SET display_name = COALESCE(NULLIF($2, ''), display_name),
				     status = 'active',
				     mfa_enabled = $3,
				     mfa_secret = $4
				 WHERE id = $1
				 RETURNING id, email, COALESCE(display_name, ''), status, mfa_enabled, created_at`,
				existingID, displayName, mboxMFAEnabled, mboxMFASecret,
			).Scan(&rec.ID, &rec.Email, &rec.DisplayName, &rec.Status, &rec.MFAEnabled, &rec.CreatedAt); err != nil {
				return AdminRecord{}, err
			}
		case errors.Is(uErr, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx,
				`INSERT INTO public.users (email, password_hash, display_name, status, mfa_enabled, mfa_secret)
				 VALUES ($1, $2, NULLIF($3, ''), 'active', $4, $5)
				 RETURNING id, email, COALESCE(display_name, ''), status, mfa_enabled, created_at`,
				strings.ToLower(mboxAddr), in.PasswordHash, displayName, mboxMFAEnabled, mboxMFASecret,
			).Scan(&rec.ID, &rec.Email, &rec.DisplayName, &rec.Status, &rec.MFAEnabled, &rec.CreatedAt); err != nil {
				return AdminRecord{}, err
			}
		default:
			return AdminRecord{}, uErr
		}

		var recoveryHashes []string
		if len(mboxRecoveryCodes) > 0 && json.Unmarshal(mboxRecoveryCodes, &recoveryHashes) == nil && len(recoveryHashes) > 0 {
			for _, h := range recoveryHashes {
				if h != "" {
					_, _ = tx.Exec(ctx,
						`INSERT INTO public.mfa_recovery_codes (user_id, code_hash) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
						rec.ID, h,
					)
				}
			}
		}
		if _, err := tx.Exec(ctx,
			`UPDATE public.mailboxes SET user_id = $2, updated_at = now() WHERE id = $1`,
			in.MailboxID, rec.ID,
		); err != nil {
			return AdminRecord{}, err
		}
		if in.MailboxPasswordHash != "" {
			if _, err := tx.Exec(ctx,
				`UPDATE public.mailboxes SET password_hash = $2, credential_version = credential_version + 1, updated_at = now() WHERE id = $1`,
				in.MailboxID, in.MailboxPasswordHash,
			); err != nil {
				return AdminRecord{}, err
			}
		}
		mailboxID = pgtype.Int8{Int64: in.MailboxID, Valid: true}
	} else {
		var existingID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM public.users WHERE lower(email) = $1`, in.Email).Scan(&existingID); err == nil {
			return AdminRecord{}, errAdminExists
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return AdminRecord{}, err
		}

		if err := tx.QueryRow(ctx,
			`INSERT INTO public.users (email, password_hash, display_name, status)
			 VALUES ($1, $2, NULLIF($3, ''), 'active')
			 RETURNING id, email, COALESCE(display_name, ''), status, mfa_enabled, created_at`,
			in.Email, in.PasswordHash, in.DisplayName,
		).Scan(&rec.ID, &rec.Email, &rec.DisplayName, &rec.Status, &rec.MFAEnabled, &rec.CreatedAt); err != nil {
			return AdminRecord{}, err
		}

		if localPart, domainFQDN, hasAt := strings.Cut(strings.ToLower(in.Email), "@"); hasAt && localPart != "" && domainFQDN != "" {
			var domainID, tenantID int64
			domErr := tx.QueryRow(ctx,
				`SELECT id, tenant_id FROM public.domains WHERE lower(fqdn) = lower($1) AND status = 'active' ORDER BY id ASC LIMIT 1`,
				domainFQDN,
			).Scan(&domainID, &tenantID)
			if domErr == nil {
				if tenantID <= 0 {
					tenantID = 1
				}
				var existingMailboxID int64
				mbErr := tx.QueryRow(ctx,
					`SELECT id FROM public.mailboxes WHERE lower(address) = lower($1) AND status <> 'deleted' LIMIT 1`,
					in.Email,
				).Scan(&existingMailboxID)
				switch {
				case errors.Is(mbErr, pgx.ErrNoRows):
					mboxHash := in.MailboxPasswordHash
					if mboxHash == "" {
						mboxHash = in.PasswordHash
					}
					if insErr := tx.QueryRow(ctx,
						`INSERT INTO public.mailboxes (tenant_id, domain_id, local_part, address, display_name, password_hash, quota_bytes, status, user_id)
						 VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, 0, 'active', $7)
						 RETURNING id`,
						tenantID, domainID, localPart, in.Email, in.DisplayName, mboxHash, rec.ID,
					).Scan(&existingMailboxID); insErr != nil {
						return AdminRecord{}, insErr
					}
				case mbErr != nil:
					return AdminRecord{}, mbErr
				default:
					// The mailbox already exists: it is the account. Bind it, and let the
					// supplied password become the mailbox password (single credential).
					if _, linkErr := tx.Exec(ctx,
						`UPDATE public.mailboxes SET user_id = $2, updated_at = now() WHERE id = $1`,
						existingMailboxID, rec.ID); linkErr != nil {
						return AdminRecord{}, linkErr
					}
					if in.MailboxPasswordHash != "" {
						if _, pwErr := tx.Exec(ctx,
							`UPDATE public.mailboxes SET password_hash = $2, credential_version = credential_version + 1, updated_at = now() WHERE id = $1`,
							existingMailboxID, in.MailboxPasswordHash); pwErr != nil {
							return AdminRecord{}, pwErr
						}
					}
				}
				mailboxID = pgtype.Int8{Int64: existingMailboxID, Valid: true}
			} else if !errors.Is(domErr, pgx.ErrNoRows) {
				return AdminRecord{}, domErr
			}
		}
		if !mailboxID.Valid {
			// Accounts are mailbox-primary: an administrator that cannot be backed by a
			// hosted mailbox would never be able to sign in, so it is not created.
			return AdminRecord{}, errAdminMailboxRequired
		}
	}

	storedPerms := in.Permissions
	if in.IsSuperAdmin {
		storedPerms = []string{}
	}
	var createdBy pgtype.Int8
	if in.CreatedBy > 0 {
		createdBy = pgtype.Int8{Int64: in.CreatedBy, Valid: true}
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO identity.admin_profiles (user_id, mailbox_id, role_preset, is_super_admin, permissions, domain_scope, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		rec.ID, mailboxID, in.RolePreset, in.IsSuperAdmin, storedPerms, in.DomainScope, createdBy,
	); err != nil {
		return AdminRecord{}, err
	}

	if in.DomainScope == rbac.DomainScopeSelected && !in.IsSuperAdmin {
		for _, did := range in.AllowedDomainIDs {
			if _, err := tx.Exec(ctx,
				`INSERT INTO identity.admin_domain_scopes (user_id, domain_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
				rec.ID, did,
			); err != nil {
				return AdminRecord{}, err
			}
		}
	}

	if err := syncLegacyAdminTablesTx(ctx, tx, rec.ID, in.IsSuperAdmin); err != nil {
		return AdminRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return AdminRecord{}, err
	}
	if mailboxID.Valid {
		rec.MailboxID = mailboxID.Int64
	}
	rec.RolePreset = in.RolePreset
	rec.IsSuperAdmin = in.IsSuperAdmin
	rec.Permissions = rbac.EffectivePermissions(in.IsSuperAdmin, in.Permissions)
	rec.DomainScope = in.DomainScope
	rec.AllowedDomainIDs = append([]int64{}, in.AllowedDomainIDs...)
	if rec.AllowedDomainIDs == nil {
		rec.AllowedDomainIDs = []int64{}
	}
	return rec, nil
}

func (s *pgAdminStore) UpdateAdmin(ctx context.Context, targetID int64, in AdminUpdateInput) (AdminRecord, error) {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return AdminRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock active super admins to prevent concurrent demotion/disabling of the last one.
	rows, err := tx.Query(ctx,
		`SELECT ap.user_id
		 FROM identity.admin_profiles ap
		 JOIN public.users u ON u.id = ap.user_id
		 WHERE ap.is_super_admin = true AND u.status = 'active'
		 FOR UPDATE OF ap, u`,
	)
	if err != nil {
		return AdminRecord{}, err
	}
	activeSuperIDs := make([]int64, 0, 4)
	for rows.Next() {
		var uid int64
		if scanErr := rows.Scan(&uid); scanErr == nil {
			activeSuperIDs = append(activeSuperIDs, uid)
		}
	}
	rows.Close()

	var rec AdminRecord
	var currentPerms []string
	err = tx.QueryRow(ctx,
		`SELECT u.id, u.email, COALESCE(u.display_name, ''), u.status, u.mfa_enabled, u.created_at,
		        COALESCE(ap.role_preset, 'custom'), COALESCE(ap.is_super_admin, false),
		        COALESCE(ap.permissions, '{}'::text[]), COALESCE(ap.domain_scope, 'all')
		 FROM public.users u
		 JOIN identity.admin_profiles ap ON ap.user_id = u.id
		 WHERE u.id = $1
		 FOR UPDATE OF u, ap`,
		targetID,
	).Scan(&rec.ID, &rec.Email, &rec.DisplayName, &rec.Status, &rec.MFAEnabled, &rec.CreatedAt,
		&rec.RolePreset, &rec.IsSuperAdmin, &currentPerms, &rec.DomainScope)
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminRecord{}, errAdminNotFound
	}
	if err != nil {
		return AdminRecord{}, err
	}

	nextDisplay := rec.DisplayName
	if in.DisplayName != nil {
		nextDisplay = *in.DisplayName
	}
	nextStatus := rec.Status
	if in.Status != nil {
		nextStatus = *in.Status
	}
	nextPreset := rec.RolePreset
	if in.RolePreset != nil {
		nextPreset = *in.RolePreset
	}
	nextSuper := rec.IsSuperAdmin
	if in.IsSuperAdmin != nil {
		nextSuper = *in.IsSuperAdmin
	}
	nextPerms := currentPerms
	if in.Permissions != nil {
		nextPerms = *in.Permissions
	}
	nextScope := rec.DomainScope
	if in.DomainScope != nil {
		nextScope = *in.DomainScope
	}

	wasActiveSuper := rec.IsSuperAdmin && rec.Status == "active"
	willBeActiveSuper := nextSuper && nextStatus == "active"
	if wasActiveSuper && !willBeActiveSuper && len(activeSuperIDs) <= 1 {
		return AdminRecord{}, errLastSuperAdminProtected
	}

	if _, err := tx.Exec(ctx,
		`UPDATE public.users SET display_name = NULLIF($2, ''), status = $3 WHERE id = $1`,
		targetID, nextDisplay, nextStatus,
	); err != nil {
		return AdminRecord{}, err
	}
	storedPerms := nextPerms
	if nextSuper {
		storedPerms = []string{}
	}
	if _, err := tx.Exec(ctx,
		`UPDATE identity.admin_profiles
		 SET role_preset = $2, is_super_admin = $3, permissions = $4, domain_scope = $5, updated_at = now()
		 WHERE user_id = $1`,
		targetID, nextPreset, nextSuper, storedPerms, nextScope,
	); err != nil {
		return AdminRecord{}, err
	}

	switch {
	case nextSuper || nextScope == rbac.DomainScopeAll:
		if _, err := tx.Exec(ctx, `DELETE FROM identity.admin_domain_scopes WHERE user_id = $1`, targetID); err != nil {
			return AdminRecord{}, err
		}
		rec.AllowedDomainIDs = []int64{}
	case in.AllowedDomainIDs != nil:
		if _, err := tx.Exec(ctx, `DELETE FROM identity.admin_domain_scopes WHERE user_id = $1`, targetID); err != nil {
			return AdminRecord{}, err
		}
		for _, did := range *in.AllowedDomainIDs {
			if _, err := tx.Exec(ctx,
				`INSERT INTO identity.admin_domain_scopes (user_id, domain_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
				targetID, did,
			); err != nil {
				return AdminRecord{}, err
			}
		}
		rec.AllowedDomainIDs = append([]int64{}, (*in.AllowedDomainIDs)...)
	default:
		domRows, qErr := tx.Query(ctx, `SELECT domain_id FROM identity.admin_domain_scopes WHERE user_id = $1 ORDER BY domain_id ASC`, targetID)
		if qErr != nil {
			return AdminRecord{}, qErr
		}
		rec.AllowedDomainIDs = []int64{}
		for domRows.Next() {
			var did int64
			if domRows.Scan(&did) == nil {
				rec.AllowedDomainIDs = append(rec.AllowedDomainIDs, did)
			}
		}
		domRows.Close()
	}

	if nextStatus != "active" {
		_, _ = tx.Exec(ctx, `DELETE FROM public.sessions WHERE user_id = $1`, targetID)
	}
	if err := syncLegacyAdminTablesTx(ctx, tx, targetID, nextSuper); err != nil {
		return AdminRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return AdminRecord{}, err
	}
	rec.DisplayName = nextDisplay
	rec.Status = nextStatus
	rec.RolePreset = nextPreset
	rec.IsSuperAdmin = nextSuper
	rec.Permissions = rbac.EffectivePermissions(nextSuper, nextPerms)
	rec.DomainScope = nextScope
	return rec, nil
}

func (s *pgAdminStore) ResetAdminPassword(ctx context.Context, targetID int64, passwordHash string) error {
	return s.ResetAdminPasswords(ctx, targetID, passwordHash, passwordHash)
}

func (s *pgAdminStore) ResetAdminPasswords(ctx context.Context, targetID int64, passwordHash, mailboxHash string) error {
	if mailboxHash == "" {
		mailboxHash = passwordHash
	}
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE public.users
		 SET password_hash = $2, password_changed_at = now()
		 WHERE id = $1 AND EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = id)`,
		targetID, passwordHash,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errAdminNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE public.mailboxes m
		 SET password_hash = $2,
		     credential_version = credential_version + 1,
		     updated_at = now()
		 FROM identity.admin_profiles ap
		 WHERE ap.user_id = $1
		   AND ap.mailbox_id = m.id`,
		targetID, mailboxHash,
	); err != nil {
		return err
	}
	_, _ = tx.Exec(ctx,
		`UPDATE public.mailbox_sessions
		 SET revoked_at = COALESCE(revoked_at, now())
		 WHERE revoked_at IS NULL
		   AND mailbox_id IN (
		       SELECT mailbox_id FROM identity.admin_profiles WHERE user_id = $1 AND mailbox_id IS NOT NULL
		   )`,
		targetID,
	)
	_, _ = tx.Exec(ctx, `DELETE FROM public.sessions WHERE user_id = $1`, targetID)
	return tx.Commit(ctx)
}

func (s *pgAdminStore) ResetAdminMFA(ctx context.Context, targetID int64) error {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE public.users
		 SET mfa_enabled = false, mfa_secret = NULL
		 WHERE id = $1 AND EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = id)`,
		targetID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errAdminNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE public.mailboxes m
		 SET mfa_enabled = false,
		     mfa_secret = NULL,
		     mfa_recovery_codes = '[]'::jsonb,
		     credential_version = credential_version + 1,
		     updated_at = now()
		 FROM identity.admin_profiles ap
		 WHERE ap.user_id = $1
		   AND ap.mailbox_id = m.id`,
		targetID,
	); err != nil {
		return err
	}
	_, _ = tx.Exec(ctx, `DELETE FROM public.mfa_recovery_codes WHERE user_id = $1`, targetID)
	return tx.Commit(ctx)
}

func (s *pgAdminStore) RevokeAdminSessions(ctx context.Context, targetID int64) error {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.admin_profiles WHERE user_id = $1)`, targetID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return errAdminNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM public.sessions WHERE user_id = $1`, targetID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *pgAdminStore) DeleteAdmin(ctx context.Context, targetID int64) error {
	tx, err := s.pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`SELECT ap.user_id
		 FROM identity.admin_profiles ap
		 JOIN public.users u ON u.id = ap.user_id
		 WHERE ap.is_super_admin = true AND u.status = 'active'
		 FOR UPDATE OF ap, u`,
	)
	if err != nil {
		return err
	}
	activeSuperIDs := make([]int64, 0, 4)
	for rows.Next() {
		var uid int64
		if rows.Scan(&uid) == nil {
			activeSuperIDs = append(activeSuperIDs, uid)
		}
	}
	rows.Close()

	var isSuper bool
	var status string
	err = tx.QueryRow(ctx,
		`SELECT ap.is_super_admin, u.status
		 FROM identity.admin_profiles ap
		 JOIN public.users u ON u.id = ap.user_id
		 WHERE ap.user_id = $1
		 FOR UPDATE OF ap, u`,
		targetID,
	).Scan(&isSuper, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return errAdminNotFound
	}
	if err != nil {
		return err
	}
	if isSuper && status == "active" && len(activeSuperIDs) <= 1 {
		return errLastSuperAdminProtected
	}

	_, _ = tx.Exec(ctx, `DELETE FROM public.sessions WHERE user_id = $1`, targetID)
	_, _ = tx.Exec(ctx, `DELETE FROM identity.admin_domain_scopes WHERE user_id = $1`, targetID)
	_, _ = tx.Exec(ctx, `DELETE FROM identity.admin_profiles WHERE user_id = $1`, targetID)
	_, _ = tx.Exec(ctx, `DELETE FROM public.platform_admins WHERE user_id = $1`, targetID)
	_, _ = tx.Exec(ctx, `DELETE FROM public.user_tenant_roles WHERE user_id = $1`, targetID)

	var hasAuditRefs bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.audit_logs WHERE actor_user_id = $1)`, targetID).Scan(&hasAuditRefs); err != nil {
		return err
	}
	if hasAuditRefs {
		if _, err := tx.Exec(ctx, `UPDATE public.users SET status = 'disabled' WHERE id = $1`, targetID); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `DELETE FROM public.users WHERE id = $1`, targetID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func syncLegacyAdminTablesTx(ctx context.Context, tx pgx.Tx, userID int64, isSuper bool) error {
	if isSuper {
		if _, err := tx.Exec(ctx, `INSERT INTO public.platform_admins (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, userID); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `DELETE FROM public.platform_admins WHERE user_id = $1`, userID); err != nil {
			return err
		}
	}
	var primaryTenantID int64
	err := tx.QueryRow(ctx, `SELECT id FROM public.tenants WHERE status = 'active' ORDER BY id ASC LIMIT 1`).Scan(&primaryTenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM public.tenants ORDER BY id ASC LIMIT 1`).Scan(&primaryTenantID)
	}
	if err == nil && primaryTenantID > 0 {
		role := "admin"
		if isSuper {
			role = "owner"
		}
		if _, execErr := tx.Exec(ctx,
			`INSERT INTO public.user_tenant_roles (user_id, tenant_id, role)
			 VALUES ($1, $2, $3)
			 ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = EXCLUDED.role`,
			userID, primaryTenantID, role,
		); execErr != nil {
			return execErr
		}
	}
	return nil
}
