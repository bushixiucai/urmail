package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
)

// MailboxCorporateDirectoryHandler handles both read-only mailbox directory access
// and tenant administrative directory management (WP06, I13).
type MailboxCorporateDirectoryHandler struct {
	Pool *db.Pool
	// Store serves the mailbox read surface. On the PG engine it is the
	// platform store behind a mailbox-scoped transaction (RLS-assisted);
	// on the SQLite slice runtime it is the slice store below, which
	// enforces the tenant scope at the application layer by binding every
	// query to the session's TenantID (architecture ruling ①: no RLS
	// dependency on the slice engine).
	Store CorporateDirectoryStore
	// AdminStore backs the tenant-admin management surface (platform
	// engine only — admin routes are not part of the slice mailbox gate).
	AdminStore *store.Queries
}

// CorporateDirectoryStore is the tenant-scoped read surface the mailbox
// directory endpoints need.
type CorporateDirectoryStore interface {
	PlatformGetTenantDirectorySettings(ctx context.Context, tenantID int64) (store.TenantDirectorySettings, error)
	PlatformListPublishedCorporateContacts(ctx context.Context, tenantID int64) ([]store.TenantDirectoryContacts, error)
	PlatformSearchPublishedCorporateContacts(ctx context.Context, arg store.PlatformSearchPublishedCorporateContactsParams) ([]store.TenantDirectoryContacts, error)
}

type corporateContactJSON struct {
	ID           int64           `json:"id"`
	DisplayName  string          `json:"display_name"`
	GivenName    string          `json:"given_name,omitempty"`
	FamilyName   string          `json:"family_name,omitempty"`
	Organization string          `json:"organization,omitempty"`
	Department   string          `json:"department,omitempty"`
	JobTitle     string          `json:"job_title,omitempty"`
	Emails       json.RawMessage `json:"emails"`
	Phones       json.RawMessage `json:"phones"`
	Addresses    json.RawMessage `json:"addresses,omitempty"`
	Note         string          `json:"note,omitempty"`
	CreatedAt    string          `json:"created_at,omitempty"`
	UpdatedAt    string          `json:"updated_at,omitempty"`
}

type directorySettingsRequest struct {
	Enabled bool `json:"enabled"`
}

type directoryContactRequest struct {
	DisplayName  string          `json:"display_name"`
	GivenName    string          `json:"given_name"`
	FamilyName   string          `json:"family_name"`
	Organization string          `json:"organization"`
	Department   string          `json:"department"`
	JobTitle     string          `json:"job_title"`
	Emails       json.RawMessage `json:"emails"`
	Phones       json.RawMessage `json:"phones"`
	Addresses    json.RawMessage `json:"addresses"`
	Note         string          `json:"note"`
}

func formatCorporateContact(c store.TenantDirectoryContacts) corporateContactJSON {
	emails := c.Emails
	if len(emails) == 0 || !json.Valid(emails) {
		emails = []byte("[]")
	}
	phones := c.Phones
	if len(phones) == 0 || !json.Valid(phones) {
		phones = []byte("[]")
	}
	addresses := c.Addresses
	if len(addresses) == 0 || !json.Valid(addresses) {
		addresses = []byte("[]")
	}
	return corporateContactJSON{
		ID:           c.ID,
		DisplayName:  c.DisplayName,
		GivenName:    c.GivenName,
		FamilyName:   c.FamilyName,
		Organization: c.Organization,
		Department:   c.Department,
		JobTitle:     c.JobTitle,
		Emails:       json.RawMessage(emails),
		Phones:       json.RawMessage(phones),
		Addresses:    json.RawMessage(addresses),
		Note:         c.Note,
		CreatedAt:    timeutil.FromMicro(c.CreatedAt).UTC().Format(time.RFC3339Nano),
		UpdatedAt:    timeutil.FromMicro(c.UpdatedAt).UTC().Format(time.RFC3339Nano),
	}
}

// List returns corporate directory contacts for mailbox users ONLY IF enabled is true.
func (h *MailboxCorporateDirectoryHandler) List(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	var q CorporateDirectoryStore
	switch {
	case h.Pool != nil:
		tx, err := h.Pool.MailboxTx(ctx, session.TenantID, session.MailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q = db.Queries(tx)
	case h.Store != nil:
		q = h.Store
	default:
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}

	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	settings, err := q.PlatformGetTenantDirectorySettings(pctx, session.TenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if !settings.Enabled {
		c.JSON(http.StatusOK, gin.H{"contacts": []corporateContactJSON{}, "enabled": false})
		return
	}

	rows, err := q.PlatformListPublishedCorporateContacts(pctx, session.TenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	contacts := make([]corporateContactJSON, len(rows))
	for i, row := range rows {
		contacts[i] = formatCorporateContact(row)
	}
	c.JSON(http.StatusOK, gin.H{"contacts": contacts, "enabled": true})
}

// Search performs a substring search across published corporate directory contacts.
func (h *MailboxCorporateDirectoryHandler) Search(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	query := strings.TrimSpace(c.Query("q"))
	if query == "" {
		c.JSON(http.StatusOK, gin.H{"contacts": []corporateContactJSON{}})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	var q CorporateDirectoryStore
	switch {
	case h.Pool != nil:
		tx, err := h.Pool.MailboxTx(ctx, session.TenantID, session.MailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q = db.Queries(tx)
	case h.Store != nil:
		q = h.Store
	default:
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}

	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	settings, err := q.PlatformGetTenantDirectorySettings(pctx, session.TenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if !settings.Enabled {
		c.JSON(http.StatusOK, gin.H{"contacts": []corporateContactJSON{}, "enabled": false})
		return
	}

	rows, err := q.PlatformSearchPublishedCorporateContacts(pctx, store.PlatformSearchPublishedCorporateContactsParams{
		TenantID: session.TenantID,
		Query:    query,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	contacts := make([]corporateContactJSON, len(rows))
	for i, row := range rows {
		contacts[i] = formatCorporateContact(row)
	}
	c.JSON(http.StatusOK, gin.H{"contacts": contacts})
}

// resolveAdminTenant returns tenantID for admin requests.
func (h *MailboxCorporateDirectoryHandler) resolveAdminTenant(c *gin.Context) (int64, bool) {
	if tid, ok := middleware.GetTenantID(c); ok && tid > 0 {
		return tid, true
	}
	if session, ok := middleware.GetMailboxSession(c); ok && session.TenantID > 0 {
		return session.TenantID, true
	}
	authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
	return 0, false
}

func (h *MailboxCorporateDirectoryHandler) getAdminQueries(c *gin.Context, tenantID int64) (*store.Queries, func() error, func(), error) {
	if v, ok := middleware.QueriesFromCtx(c); ok {
		if q, ok := v.(*store.Queries); ok {
			return q, func() error { return nil }, func() {}, nil
		}
	}
	if h.Pool != nil {
		tx, err := h.Pool.TenantTx(c.Request.Context(), tenantID)
		if err != nil {
			return nil, nil, nil, err
		}
		return db.Queries(tx), func() error { return tx.Commit(c.Request.Context()) }, func() { _ = tx.Rollback(c.Request.Context()) }, nil
	}
	if h.AdminStore != nil {
		return h.AdminStore, func() error { return nil }, func() {}, nil
	}
	return nil, nil, nil, errors.New("no store available")
}

func validateDirectoryContactRequest(req *directoryContactRequest) (string, bool) {
	cleanSingle := func(s string, maxLen int) (string, bool) {
		s = strings.TrimSpace(s)
		if utf8.RuneCountInString(s) > maxLen {
			return "", false
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return "", false
			}
		}
		return s, true
	}
	var ok bool
	if req.DisplayName, ok = cleanSingle(req.DisplayName, 200); !ok || req.DisplayName == "" {
		return "DISPLAY_NAME_INVALID", false
	}
	if req.GivenName, ok = cleanSingle(req.GivenName, 100); !ok {
		return "INVALID_REQUEST", false
	}
	if req.FamilyName, ok = cleanSingle(req.FamilyName, 100); !ok {
		return "INVALID_REQUEST", false
	}
	if req.Organization, ok = cleanSingle(req.Organization, 200); !ok {
		return "INVALID_REQUEST", false
	}
	if req.Department, ok = cleanSingle(req.Department, 200); !ok {
		return "INVALID_REQUEST", false
	}
	if req.JobTitle, ok = cleanSingle(req.JobTitle, 200); !ok {
		return "INVALID_REQUEST", false
	}
	req.Note = strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(req.Note) > 4000 {
		return "INVALID_REQUEST", false
	}
	normalizeJSONArray := func(raw json.RawMessage) (json.RawMessage, bool) {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return []byte("[]"), true
		}
		if !json.Valid(trimmed) || trimmed[0] != '[' {
			return nil, false
		}
		return trimmed, true
	}
	if req.Emails, ok = normalizeJSONArray(req.Emails); !ok {
		return "INVALID_REQUEST", false
	}
	if req.Phones, ok = normalizeJSONArray(req.Phones); !ok {
		return "INVALID_REQUEST", false
	}
	if req.Addresses, ok = normalizeJSONArray(req.Addresses); !ok {
		return "INVALID_REQUEST", false
	}
	return "", true
}

// GetSettings returns directory enablement status for the tenant administrator.
func (h *MailboxCorporateDirectoryHandler) GetSettings(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	q, _, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	settings, err := q.PlatformGetTenantDirectorySettings(pctx, tenantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusOK, gin.H{"enabled": false})
			return
		}
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":    settings.Enabled,
		"updated_at": timeutil.FromMicro(settings.UpdatedAt).UTC().Format(time.RFC3339Nano),
	})
}

// UpdateSettings allows an admin to enable or disable corporate directory.
func (h *MailboxCorporateDirectoryHandler) UpdateSettings(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	var req directorySettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	q, commit, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	res, err := q.PlatformSetTenantDirectorySettings(pctx, store.PlatformSetTenantDirectorySettingsParams{
		TenantID: tenantID,
		Enabled:  req.Enabled,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := commit(); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":    res.Enabled,
		"updated_at": timeutil.FromMicro(res.UpdatedAt).UTC().Format(time.RFC3339Nano),
	})
}

// AdminListContacts lists all directory contacts for the tenant.
func (h *MailboxCorporateDirectoryHandler) AdminListContacts(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	q, _, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := q.PlatformListTenantDirectoryContacts(pctx, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	contacts := make([]corporateContactJSON, len(rows))
	for i, r := range rows {
		contacts[i] = formatCorporateContact(r)
	}
	c.JSON(http.StatusOK, gin.H{"contacts": contacts})
}

// AdminCreateContact creates a new directory contact.
func (h *MailboxCorporateDirectoryHandler) AdminCreateContact(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	var req directoryContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	if errCode, valid := validateDirectoryContactRequest(&req); !valid {
		authError(c, http.StatusBadRequest, errCode)
		return
	}

	q, commit, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	created, err := q.PlatformInsertTenantDirectoryContact(pctx, store.PlatformInsertTenantDirectoryContactParams{
		TenantID:     tenantID,
		DisplayName:  req.DisplayName,
		GivenName:    req.GivenName,
		FamilyName:   req.FamilyName,
		Organization: req.Organization,
		Department:   req.Department,
		JobTitle:     req.JobTitle,
		Emails:       req.Emails,
		Phones:       req.Phones,
		Addresses:    req.Addresses,
		Note:         req.Note,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := commit(); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, formatCorporateContact(created))
}

// AdminUpdateContact updates an existing corporate directory contact.
func (h *MailboxCorporateDirectoryHandler) AdminUpdateContact(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	var req directoryContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	if errCode, valid := validateDirectoryContactRequest(&req); !valid {
		authError(c, http.StatusBadRequest, errCode)
		return
	}

	q, commit, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	updated, err := q.PlatformUpdateTenantDirectoryContact(pctx, store.PlatformUpdateTenantDirectoryContactParams{
		TenantID:     tenantID,
		ID:           id,
		DisplayName:  req.DisplayName,
		GivenName:    req.GivenName,
		FamilyName:   req.FamilyName,
		Organization: req.Organization,
		Department:   req.Department,
		JobTitle:     req.JobTitle,
		Emails:       req.Emails,
		Phones:       req.Phones,
		Addresses:    req.Addresses,
		Note:         req.Note,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			authError(c, http.StatusNotFound, "CONTACT_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := commit(); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, formatCorporateContact(updated))
}

// AdminDeleteContact deletes a corporate directory contact.
func (h *MailboxCorporateDirectoryHandler) AdminDeleteContact(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	tenantID, ok := h.resolveAdminTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}

	q, commit, cleanup, err := h.getAdminQueries(c, tenantID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DIRECTORY_UNAVAILABLE")
		return
	}
	defer cleanup()

	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	deleted, err := q.PlatformDeleteTenantDirectoryContact(pctx, store.PlatformDeleteTenantDirectoryContactParams{
		TenantID: tenantID,
		ID:       id,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if deleted == 0 {
		authError(c, http.StatusNotFound, "CONTACT_NOT_FOUND")
		return
	}
	if err := commit(); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// RegisterMailboxCorporateDirectoryRoutes registers webmail mailbox user endpoints.
func RegisterMailboxCorporateDirectoryRoutes(group *gin.RouterGroup, h *MailboxCorporateDirectoryHandler) {
	group.GET("/corporate-directory", h.List)
	group.GET("/corporate-directory/search", h.Search)
}

// RegisterAdminCorporateDirectoryRoutes registers tenant admin management endpoints.
func RegisterAdminCorporateDirectoryRoutes(group *gin.RouterGroup, h *MailboxCorporateDirectoryHandler) {
	readPerm := middleware.RequirePermission(rbac.PermMailboxesRead, rbac.PermMailboxesWrite)
	writePerm := middleware.RequirePermission(rbac.PermMailboxesWrite)

	group.GET("/directory/settings", readPerm, h.GetSettings)
	group.PUT("/directory/settings", writePerm, h.UpdateSettings)
	group.GET("/corporate-directory/settings", readPerm, h.GetSettings)
	group.PUT("/corporate-directory/settings", writePerm, h.UpdateSettings)
	group.GET("/directory/contacts", readPerm, h.AdminListContacts)
	group.POST("/directory/contacts", writePerm, h.AdminCreateContact)
	group.PUT("/directory/contacts/:id", writePerm, h.AdminUpdateContact)
	group.DELETE("/directory/contacts/:id", writePerm, h.AdminDeleteContact)
	group.GET("/corporate-directory/contacts", readPerm, h.AdminListContacts)
	group.POST("/corporate-directory/contacts", writePerm, h.AdminCreateContact)
	group.PUT("/corporate-directory/contacts/:id", writePerm, h.AdminUpdateContact)
	group.DELETE("/corporate-directory/contacts/:id", writePerm, h.AdminDeleteContact)
}
