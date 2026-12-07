package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	storepg "github.com/bushixiucai/urmail/internal/store"
)

const (
	maxMailboxLabels    = 40
	maxMailboxLabelLen  = 48
	maxMailboxColorIdx  = 7
	mailboxLabelKeyword = "$urmail_l_%d"
)

type mailboxLabelView struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ColorIdx int32  `json:"color_idx"`
	Sort     int32  `json:"sort"`
	Keyword  string `json:"keyword"`
}

func toMailboxLabelView(row storepg.Labels) mailboxLabelView {
	return mailboxLabelView{
		ID:       row.ID,
		Name:     row.Name,
		ColorIdx: row.ColorIdx,
		Sort:     row.Sort,
		Keyword:  fmt.Sprintf(mailboxLabelKeyword, row.ID),
	}
}

// ListMailboxLabels returns custom 8-color labels for the authenticated mailbox.
func (h *MailboxNativeHandler) ListMailboxLabels(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		c.JSON(http.StatusOK, gin.H{"labels": []mailboxLabelView{}})
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := storepg.NewCompat(tx).PlatformListMailboxLabels(ctx, storepg.PlatformListMailboxLabelsParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	out := make([]mailboxLabelView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toMailboxLabelView(r))
	}
	c.JSON(http.StatusOK, gin.H{"labels": out})
}

type mailboxLabelReq struct {
	Name     string `json:"name"`
	ColorIdx int32  `json:"color_idx"`
	Sort     int32  `json:"sort"`
}

func validateLabelInput(req *mailboxLabelReq) bool {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > maxMailboxLabelLen || strings.ContainsAny(req.Name, "\r\n\x00") {
		return false
	}
	if req.ColorIdx < 0 || req.ColorIdx > maxMailboxColorIdx {
		return false
	}
	return true
}

// CreateMailboxLabel creates a new custom label for the authenticated mailbox.
func (h *MailboxNativeHandler) CreateMailboxLabel(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var req mailboxLabelReq
	if c.ShouldBindJSON(&req) != nil || !validateLabelInput(&req) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.NewCompat(tx)
	existing, err := q.PlatformListMailboxLabels(ctx, storepg.PlatformListMailboxLabelsParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if len(existing) >= maxMailboxLabels {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	row, err := q.PlatformCreateMailboxLabel(ctx, storepg.PlatformCreateMailboxLabelParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
		Name:      req.Name,
		ColorIdx:  req.ColorIdx,
		Sort:      req.Sort,
	})
	if err != nil {
		authError(c, http.StatusConflict, "CONFLICT")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"label": toMailboxLabelView(row)})
}

type mailboxLabelPatchReq struct {
	Name     *string `json:"name"`
	ColorIdx *int32  `json:"color_idx"`
	Sort     *int32  `json:"sort"`
}

// UpdateMailboxLabel renames or recolors an existing label.
func (h *MailboxNativeHandler) UpdateMailboxLabel(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req mailboxLabelPatchReq
	if c.ShouldBindJSON(&req) != nil || (req.Name == nil && req.ColorIdx == nil && req.Sort == nil) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.NewCompat(tx)
	existing, err := q.PlatformListMailboxLabels(ctx, storepg.PlatformListMailboxLabelsParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var current *storepg.Labels
	for i := range existing {
		if existing[i].ID == id {
			current = &existing[i]
			break
		}
	}
	if current == nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	merged := mailboxLabelReq{
		Name:     current.Name,
		ColorIdx: current.ColorIdx,
		Sort:     current.Sort,
	}
	if req.Name != nil {
		merged.Name = *req.Name
	}
	if req.ColorIdx != nil {
		merged.ColorIdx = *req.ColorIdx
	}
	if req.Sort != nil {
		merged.Sort = *req.Sort
	}
	if !validateLabelInput(&merged) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	row, err := q.PlatformUpdateMailboxLabel(ctx, storepg.PlatformUpdateMailboxLabelParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
		ID:        id,
		Name:      merged.Name,
		ColorIdx:  merged.ColorIdx,
		Sort:      merged.Sort,
	})
	if err != nil {
		authError(c, http.StatusConflict, "CONFLICT")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"label": toMailboxLabelView(row)})
}

// DeleteMailboxLabel deletes a custom label by ID.
func (h *MailboxNativeHandler) DeleteMailboxLabel(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n, err := storepg.NewCompat(tx).PlatformDeleteMailboxLabel(ctx, storepg.PlatformDeleteMailboxLabelParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
		ID:        id,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if n == 0 {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
