package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/telegrambridge"
)

// MailboxTelegramHandler serves webmail-side Telegram Bot binding endpoints.
type MailboxTelegramHandler struct {
	Pool     *db.Pool
	Secrets  SecretsBox
	Telegram *telegrambridge.Store
}

func buildMailboxTelegramBindingResponse(rt telegrambridge.RuntimeConfig, mb *telegrambridge.MailboxBinding) gin.H {
	var telegramUsername string
	var notifyEnabled, isDefault, autoSummaryOnMatch bool
	contentPolicy := telegrambridge.ContentPolicyNotifyOnly
	filters := telegrambridge.MailboxFilters{
		Senders: []string{},
		Folders: []string{},
	}
	if mb != nil {
		telegramUsername = mb.TelegramUsername
		notifyEnabled = mb.NotifyEnabled
		isDefault = mb.IsDefault
		autoSummaryOnMatch = mb.AutoSummaryOnMatch
		if mb.ContentPolicy != "" {
			contentPolicy = mb.ContentPolicy
		}
		if mb.Filters.Senders != nil {
			filters.Senders = mb.Filters.Senders
		}
		if mb.Filters.Folders != nil {
			filters.Folders = mb.Filters.Folders
		}
	}
	return gin.H{
		"enabled":               rt.Enabled,
		"plugin_enabled":        rt.Enabled,
		"bot_username":          rt.BotUsername,
		"tenant_content_policy": contentPolicy,
		"bound":                 mb != nil,
		"binding":               mb,
		"telegram_username":     telegramUsername,
		"notify_enabled":        notifyEnabled,
		"is_default":            isDefault,
		"auto_summary_on_match": autoSummaryOnMatch,
		"filters":               filters,
	}
}

// GetBinding returns the authenticated mailbox's Telegram binding and policy.
func (h *MailboxTelegramHandler) GetBinding(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.Telegram == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
		return
	}
	rt, err := h.Telegram.GetRuntimeConfig(c.Request.Context())
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	mb, err := h.Telegram.GetMailboxBindingByMailbox(c.Request.Context(), session.TenantID, session.MailboxID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, buildMailboxTelegramBindingResponse(rt, mb))
}

// UpdateBinding updates notify_enabled, filters, auto_summary_on_match, or is_default.
func (h *MailboxTelegramHandler) UpdateBinding(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.Telegram == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
		return
	}
	var req struct {
		NotifyEnabled      *bool                          `json:"notify_enabled"`
		Filters            *telegrambridge.MailboxFilters `json:"filters"`
		AutoSummaryOnMatch *bool                          `json:"auto_summary_on_match"`
		IsDefault          *bool                          `json:"is_default"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	rt, err := h.Telegram.GetRuntimeConfig(c.Request.Context())
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	mb, err := h.Telegram.UpdateMailboxBinding(c.Request.Context(), session.TenantID, session.MailboxID, req.NotifyEnabled, req.Filters, req.AutoSummaryOnMatch, req.IsDefault)
	if errors.Is(err, telegrambridge.ErrBindingNotFound) {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, buildMailboxTelegramBindingResponse(rt, mb))
}

// DeleteBinding unbinds Telegram from this mailbox and revokes its app password.
func (h *MailboxTelegramHandler) DeleteBinding(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.Telegram == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
		return
	}
	if err := h.Telegram.DeleteMailboxBinding(c.Request.Context(), session.TenantID, session.MailboxID); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// CreateBindToken creates a hidden mailbox_app_passwords entry, seals the secret
// with SecretsBox, and returns a 5-minute Deep Link bind token.
func (h *MailboxTelegramHandler) CreateBindToken(c *gin.Context) {
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h.Telegram == nil || h.Pool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
		return
	}
	rt, err := h.Telegram.GetRuntimeConfig(c.Request.Context())
	if err != nil || !rt.Enabled || rt.BotUsername == "" {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
		return
	}

	prefix, plaintext, err := generateAppPasswordToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	hash, err := domainMail.HashPassword(plaintext)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	sealed, err := h.Secrets.EncryptString(plaintext)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}

	var created storepg.PlatformCreateMailboxAppPasswordRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var txErr error
		created, txErr = storepg.New(tx).PlatformCreateMailboxAppPassword(c.Request.Context(), storepg.PlatformCreateMailboxAppPasswordParams{
			TenantID:     session.TenantID,
			MailboxID:    session.MailboxID,
			Name:         "telegram-bot-bridge",
			Prefix:       prefix,
			PasswordHash: hash,
			Scopes:       "imap,smtp",
			ExpiresAt:    pgtype.Timestamptz{Valid: false},
		})
		return txErr
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	locale := "zh-CN"
	if l := strings.TrimSpace(c.GetHeader("Accept-Language")); strings.HasPrefix(strings.ToLower(l), "en") {
		locale = "en"
	}
	appPWID := created.ID
	tok, exp, err := h.Telegram.CreateBindToken(c.Request.Context(), "mailbox", session.TenantID, 0, session.MailboxID, session.Address, &appPWID, sealed, locale)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"token":        tok,
		"deep_link":    "https://t.me/" + rt.BotUsername + "?start=bind_" + tok,
		"bot_username": rt.BotUsername,
		"expires_at":   exp.Format(time.RFC3339),
	})
}
