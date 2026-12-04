package handlers

import (
	"context"
	"math"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const snoozedFolderName = "Snoozed"

type mailboxSnoozeView struct {
	ID          int64     `json:"id"`
	Folder      string    `json:"folder"`
	FolderEnc   string    `json:"folder_enc"`
	UID         int64     `json:"uid"`
	UIDValidity int64     `json:"uid_validity"`
	SnoozeUntil time.Time `json:"snooze_until"`
	Status      string    `json:"status"`
	Subject     string    `json:"subject"`
	FromName    string    `json:"from_name"`
	FromEmail   string    `json:"from_email"`
}

func parseSenderAddress(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if addr, err := mail.ParseAddress(trimmed); err == nil && addr != nil {
		return strings.TrimSpace(addr.Name), strings.TrimSpace(addr.Address)
	}
	return "", trimmed
}

func toMailboxSnoozeView(r storepg.Snoozes) mailboxSnoozeView {
	return mailboxSnoozeView{
		ID:          r.ID,
		Folder:      r.Folder,
		FolderEnc:   webmail.EncodeFolderName(r.Folder),
		UID:         r.Uid,
		UIDValidity: r.UidValidity,
		SnoozeUntil: r.SnoozeUntil.Time.UTC(),
		Status:      r.Status,
	}
}

func toEnrichedMailboxSnoozeView(r storepg.PlatformListMailboxSnoozesEnrichedRow) mailboxSnoozeView {
	fromName, fromEmail := parseSenderAddress(r.Sender)
	return mailboxSnoozeView{
		ID:          r.ID,
		Folder:      r.Folder,
		FolderEnc:   webmail.EncodeFolderName(r.Folder),
		UID:         r.Uid,
		UIDValidity: r.UidValidity,
		SnoozeUntil: r.SnoozeUntil.Time.UTC(),
		Status:      r.Status,
		Subject:     r.Subject,
		FromName:    fromName,
		FromEmail:   fromEmail,
	}
}

// ListMailboxSnoozes returns pending snoozed messages for the mailbox.
func (h *MailboxNativeHandler) ListMailboxSnoozes(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		c.JSON(http.StatusOK, gin.H{"snoozes": []mailboxSnoozeView{}})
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

	rows, err := storepg.New(tx).PlatformListMailboxSnoozesEnriched(ctx, storepg.PlatformListMailboxSnoozesEnrichedParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	out := make([]mailboxSnoozeView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toEnrichedMailboxSnoozeView(r))
	}
	c.JSON(http.StatusOK, gin.H{"snoozes": out})
}

type createSnoozeReq struct {
	FolderEnc   string `json:"folder_enc"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uid_validity"`
	SnoozeUntil string `json:"snooze_until"`
}

// CreateMailboxSnooze moves a message into Snoozed and records its wake time.
func (h *MailboxNativeHandler) CreateMailboxSnooze(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	var req createSnoozeReq
	if c.ShouldBindJSON(&req) != nil || req.UID == 0 || req.FolderEnc == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	sourceFolder, err := webmail.DecodeFolderName(req.FolderEnc)
	if err != nil || sourceFolder == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	until, err := time.Parse(time.RFC3339, req.SnoozeUntil)
	if err != nil || until.Before(time.Now().Add(-time.Minute)) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	client, session, ok := h.dialIMAP(c)
	if !ok {
		return
	}
	defer func() { _ = client.Close() }()

	if req.UIDValidity != 0 {
		validity, err := client.FolderUIDValidity(c.Request.Context(), sourceFolder)
		if err != nil || validity != req.UIDValidity {
			authError(c, http.StatusConflict, "UIDVALIDITY_MISMATCH")
			return
		}
	}
	if fm, hasFM := client.(webmail.FolderManager); hasFM {
		_ = fm.CreateFolder(c.Request.Context(), snoozedFolderName)
	}
	moved, err := client.MoveMessages(c.Request.Context(), sourceFolder, []uint32{req.UID}, snoozedFolderName)
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
		return
	}
	destUID := int64(req.UID)
	if len(moved.DestinationUIDs) > 0 && moved.DestinationUIDs[0] != 0 {
		destUID = int64(moved.DestinationUIDs[0])
	}
	destValidity := int64(moved.DestinationUIDValidity)
	if destValidity == 0 {
		if v, verr := client.FolderUIDValidity(c.Request.Context(), snoozedFolderName); verr == nil {
			destValidity = int64(v)
		}
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row, err := storepg.New(tx).PlatformUpsertMailboxSnooze(ctx, storepg.PlatformUpsertMailboxSnoozeParams{
		TenantID:    session.TenantID,
		MailboxID:   session.MailboxID,
		Folder:      snoozedFolderName,
		Uid:         destUID,
		UidValidity: destValidity,
		SnoozeUntil: pgtype.Timestamptz{Time: until.UTC(), Valid: true},
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"snooze": toMailboxSnoozeView(row)})
}

// CancelMailboxSnooze wakes a snoozed message back to INBOX immediately.
func (h *MailboxNativeHandler) CancelMailboxSnooze(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	client, session, ok := h.dialIMAP(c)
	if !ok {
		return
	}
	defer func() { _ = client.Close() }()

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := storepg.New(tx)
	rows, err := q.PlatformListMailboxSnoozes(ctx, storepg.PlatformListMailboxSnoozesParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var target *storepg.Snoozes
	for i := range rows {
		if rows[i].ID == id {
			target = &rows[i]
			break
		}
	}
	if target == nil {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	if target.Uid > 0 && target.Uid <= math.MaxUint32 {
		_, _ = client.MoveMessages(c.Request.Context(), target.Folder, []uint32{uint32(target.Uid)}, "INBOX")
	}
	_, _ = q.PlatformUpdateMailboxSnoozeStatus(ctx, storepg.PlatformUpdateMailboxSnoozeStatusParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
		ID:        id,
		Status:    "cancelled", //nolint:misspell // matches snoozes.status CHECK constraint
	})
	if err := tx.Commit(ctx); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"canceled": true})
}

// wakeDueSnoozes moves any due snoozed messages back to INBOX using an already-open IMAP client.
func (h *MailboxNativeHandler) wakeDueSnoozes(ctx context.Context, session webmail.Session, client webmail.Client) {
	if h.Pool == nil || client == nil {
		return
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := h.Pool.PlatformTx(pctx)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback(pctx) }()

	q := storepg.New(tx)
	rows, err := q.PlatformListMailboxSnoozes(pctx, storepg.PlatformListMailboxSnoozesParams{
		TenantID:  session.TenantID,
		MailboxID: session.MailboxID,
	})
	if err != nil || len(rows) == 0 {
		return
	}
	now := time.Now().UTC()
	changed := false
	for _, r := range rows {
		if r.SnoozeUntil.Valid && !r.SnoozeUntil.Time.After(now) {
			if r.Uid > 0 && r.Uid <= math.MaxUint32 {
				_, _ = client.MoveMessages(ctx, r.Folder, []uint32{uint32(r.Uid)}, "INBOX")
			}
			_, _ = q.PlatformUpdateMailboxSnoozeStatus(pctx, storepg.PlatformUpdateMailboxSnoozeStatusParams{
				TenantID:  session.TenantID,
				MailboxID: session.MailboxID,
				ID:        r.ID,
				Status:    "woken",
			})
			changed = true
		}
	}
	if changed {
		_ = tx.Commit(pctx)
	}
}
