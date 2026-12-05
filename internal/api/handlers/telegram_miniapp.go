package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/store"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/telegrambridge"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const contextMiniAppClaims = "urmail.tg_miniapp_claims"

// TelegramMiniAppHandler serves /api/v1/tg-app/* endpoints for the Telegram Mini App.
type TelegramMiniAppHandler struct {
	Pool          *db.Pool
	MailboxAuth   MailboxNativeAuth
	Secrets       SecretsBox
	Store         *telegrambridge.Store
	MailOps       *telegrambridge.MailOps
	Queue         telegrambridge.QueueReader
	MiniAppSecret string
}

func (h *TelegramMiniAppHandler) miniAppSecret() string {
	if s := strings.TrimSpace(h.MiniAppSecret); s != "" {
		return s
	}
	if h.Store != nil {
		return telegrambridge.DeriveMiniAppSecret(h.Store.Pepper)
	}
	return ""
}

// Auth verifies Telegram WebApp.initData and mints a short-lived urmt_ bearer session.
func (h *TelegramMiniAppHandler) Auth(c *gin.Context) {
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
		return
	}
	var req struct {
		InitData string `json:"init_data" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	rt, err := h.Store.GetRuntimeConfig(c.Request.Context())
	if err != nil || !rt.Enabled || strings.TrimSpace(rt.BotToken) == "" {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
		return
	}
	tgUser, err := telegrambridge.VerifyInitData(req.InitData, rt.BotToken, time.Now().UTC())
	if err != nil {
		authError(c, http.StatusUnauthorized, "TELEGRAM_INIT_DATA_INVALID")
		return
	}
	locale := "zh-CN"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(tgUser.LanguageCode)), "en") {
		locale = "en"
	}
	exp := time.Now().UTC().Add(30 * time.Minute)
	token, err := telegrambridge.SignMiniAppToken(h.miniAppSecret(), telegrambridge.MiniAppClaims{
		TelegramUserID:   tgUser.ID,
		TelegramUsername: tgUser.Username,
		Locale:           locale,
		ExpiresAt:        exp.Unix(),
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	bindings, err := h.Store.ListMailboxBindingsByChat(c.Request.Context(), tgUser.ID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if bindings == nil {
		bindings = []telegrambridge.MailboxBinding{}
	}
	opsAuthorized, _ := h.Store.IsOpsAuthorized(c.Request.Context(), tgUser.ID)
	c.JSON(http.StatusOK, gin.H{
		"token":          token,
		"expires_at":     exp.Format(time.RFC3339),
		"telegram_user":  tgUser,
		"bot_username":   rt.BotUsername,
		"bindings":       bindings,
		"ops_authorized": opsAuthorized,
	})
}

// RequireAuth validates the Bearer urmt_ token for Mini App endpoints.
func (h *TelegramMiniAppHandler) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
		if !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
			c.Abort()
			return
		}
		token := strings.TrimSpace(authHeader[len("bearer "):])
		claims, err := telegrambridge.VerifyMiniAppToken(h.miniAppSecret(), token, time.Now().UTC())
		if err != nil {
			authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
			c.Abort()
			return
		}
		if h.Store == nil {
			authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
			c.Abort()
			return
		}
		rt, err := h.Store.GetRuntimeConfig(c.Request.Context())
		if err != nil || !rt.Enabled || strings.TrimSpace(rt.BotToken) == "" {
			authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
			c.Abort()
			return
		}
		c.Set(contextMiniAppClaims, claims)
		c.Next()
	}
}

func miniAppClaims(c *gin.Context) (*telegrambridge.MiniAppClaims, bool) {
	v, ok := c.Get(contextMiniAppClaims)
	if !ok {
		return nil, false
	}
	claims, ok := v.(*telegrambridge.MiniAppClaims)
	return claims, ok && claims != nil && claims.TelegramUserID > 0
}

// Me returns the authenticated Telegram user and bound mailboxes.
func (h *TelegramMiniAppHandler) Me(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	bindings, err := h.Store.ListMailboxBindingsByChat(c.Request.Context(), claims.TelegramUserID)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if bindings == nil {
		bindings = []telegrambridge.MailboxBinding{}
	}
	opsAuthorized, _ := h.Store.IsOpsAuthorized(c.Request.Context(), claims.TelegramUserID)
	c.JSON(http.StatusOK, gin.H{
		"telegram_user_id":  claims.TelegramUserID,
		"telegram_username": claims.TelegramUsername,
		"locale":            claims.Locale,
		"bindings":          bindings,
		"ops_authorized":    opsAuthorized,
	})
}

// OpsStatus returns read-only platform operational status exclusively for ops-authorized Telegram users.
// Strict dual-identity isolation: mailbox-only users always receive 403 UNAUTHORIZED_OPS.
func (h *TelegramMiniAppHandler) OpsStatus(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	allowed, err := h.Store.IsOpsAuthorized(c.Request.Context(), claims.TelegramUserID)
	if err != nil || !allowed {
		authError(c, http.StatusForbidden, "UNAUTHORIZED_OPS")
		return
	}
	status, err := h.Store.GetOpsStatus(c.Request.Context())
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	telegrambridge.EnrichOpsStatusWithQueue(c.Request.Context(), status, h.Queue)
	status["checked_at"] = time.Now().UTC().Format(time.RFC3339)
	c.JSON(http.StatusOK, status)
}

// PreviewBind verifies mailbox credentials (or a web bind token) and returns a
// short-lived confirmation payload without creating the binding yet.
func (h *TelegramMiniAppHandler) PreviewBind(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	var req struct {
		BindToken    string `json:"bind_token"`
		Email        string `json:"email"`
		Password     string `json:"password"`
		TOTPCode     string `json:"totp_code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	if tok := strings.TrimSpace(req.BindToken); tok != "" {
		prev, err := h.Store.PreviewBindToken(c.Request.Context(), tok)
		if err != nil {
			authError(c, http.StatusBadRequest, "BIND_TOKEN_INVALID")
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"mode":            "token",
			"kind":            prev.Kind,
			"mailbox_id":      prev.MailboxID,
			"mailbox_address": prev.MailboxAddress,
			"email":           prev.Email,
			"display_name":    prev.DisplayName,
			"expires_at":      prev.ExpiresAt.Format(time.RFC3339),
		})
		return
	}

	address := strings.TrimSpace(strings.ToLower(req.Email))
	password := req.Password
	if address == "" || len(address) > 320 || password == "" || len(password) > 4096 || !utf8.ValidString(password) || h.MailboxAuth == nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ipKey := "tg-bind-ip|" + c.ClientIP()
	limiterKey := "tg-bind|" + c.ClientIP() + "|" + address
	reservation, err := loginAttempts.BeginAttempt(limiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	defer reservation.Discard()

	tenantID, mailboxID, canonical, hash, err := h.MailboxAuth.Lookup(c.Request.Context(), address)
	if err != nil {
		_, _ = domainMail.VerifyPasswordContext(c.Request.Context(), password, dummyMailboxPasswordHash)
		reservation.RecordFailure()
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	matches, verifyErr := domainMail.VerifyPasswordContext(c.Request.Context(), password, hash)
	if verifyErr != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	if !matches {
		reservation.RecordFailure()
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	if h.Pool != nil && mailboxID > 0 {
		helper := &MailboxNativeHandler{Pool: h.Pool, Secrets: h.Secrets}
		mfaState, mfaErr := helper.mailboxMFAState(c.Request.Context(), tenantID, mailboxID)
		if mfaErr != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if mfaState.MfaEnabled {
			totpCode := strings.TrimSpace(req.TOTPCode)
			recoveryCode := strings.TrimSpace(req.RecoveryCode)
			if totpCode == "" && recoveryCode == "" {
				authError(c, http.StatusUnauthorized, "MAILBOX_MFA_REQUIRED")
				return
			}
			mfaOK := false
			if totpCode != "" && h.Secrets != nil && mfaState.MfaSecret.Valid {
				if secret, decErr := h.Secrets.DecryptString(mfaState.MfaSecret.String); decErr == nil {
					mfaOK = validateTOTP(totpCode, secret)
				}
			} else if recoveryCode != "" {
				if remaining, matched := consumeMailboxRecoveryCode(mfaState.MfaRecoveryCodes, recoveryCode); matched {
					if saveErr := helper.setMailboxMFA(c.Request.Context(), storepg.PlatformSetMailboxMFAConfigParams{
						MfaEnabled:                true,
						MfaSecret:                 mfaState.MfaSecret,
						MfaRecoveryCodes:          remaining,
						TenantID:                  tenantID,
						MailboxID:                 mailboxID,
						ExpectedCredentialVersion: mfaState.CredentialVersion,
					}); saveErr == nil {
						mfaOK = true
					}
				}
			}
			if !mfaOK {
				reservation.RecordFailure()
				authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
				return
			}
		}
	}
	reservation.CompleteSuccess()

	exp := time.Now().UTC().Add(5 * time.Minute)
	confirmToken, err := telegrambridge.SignBindConfirmToken(h.miniAppSecret(), telegrambridge.BindConfirmPayload{
		TelegramUserID: claims.TelegramUserID,
		TenantID:       tenantID,
		MailboxID:      mailboxID,
		MailboxAddress: canonical,
		ExpiresAt:      exp.Unix(),
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"mode":            "credentials",
		"kind":            "mailbox",
		"confirm_token":   confirmToken,
		"mailbox_id":      mailboxID,
		"mailbox_address": canonical,
		"expires_at":      exp.Format(time.RFC3339),
	})
}

// ConfirmBind completes the mailbox binding after explicit user confirmation.
func (h *TelegramMiniAppHandler) ConfirmBind(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	var req struct {
		BindToken    string `json:"bind_token"`
		ConfirmToken string `json:"confirm_token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	if tok := strings.TrimSpace(req.BindToken); tok != "" {
		kind, panel, mb, err := h.Store.ConsumeBindToken(c.Request.Context(), tok, claims.TelegramUserID, claims.TelegramUserID, claims.TelegramUsername, claims.Locale)
		if err != nil {
			authError(c, http.StatusBadRequest, "BIND_TOKEN_INVALID")
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"kind":    kind,
			"panel":   panel,
			"binding": mb,
		})
		return
	}

	payload, err := telegrambridge.VerifyBindConfirmToken(h.miniAppSecret(), req.ConfirmToken, time.Now().UTC())
	if err != nil || payload.TelegramUserID != claims.TelegramUserID {
		authError(c, http.StatusBadRequest, "BIND_TOKEN_INVALID")
		return
	}
	if h.Pool == nil || h.Secrets == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_UNAVAILABLE")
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
			TenantID:     payload.TenantID,
			MailboxID:    payload.MailboxID,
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

	appPWID := created.ID
	mb, err := h.Store.CreateDirectMailboxBinding(
		c.Request.Context(),
		payload.TenantID,
		payload.MailboxID,
		payload.MailboxAddress,
		claims.TelegramUserID,
		claims.TelegramUserID,
		claims.TelegramUsername,
		claims.Locale,
		&appPWID,
		sealed,
	)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"kind":    "mailbox",
		"binding": mb,
	})
}

func (h *TelegramMiniAppHandler) resolveBoundMailbox(ctx context.Context, tgUserID int64, mailboxIDParam string) (*telegrambridge.MailboxBinding, error) {
	mbID, err := strconv.ParseInt(strings.TrimSpace(mailboxIDParam), 10, 64)
	if err != nil || mbID <= 0 {
		return nil, telegrambridge.ErrBindingNotFound
	}
	list, err := h.Store.ListMailboxBindingsByChat(ctx, tgUserID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].MailboxID == mbID {
			return &list[i], nil
		}
	}
	return nil, telegrambridge.ErrBindingNotFound
}

// UpdateBinding updates notification settings, filters, or default mailbox for a bound mailbox.
func (h *TelegramMiniAppHandler) UpdateBinding(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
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
	if req.IsDefault != nil && *req.IsDefault {
		_ = h.Store.SetDefaultMailboxBinding(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID)
	}
	updated, err := h.Store.UpdateMailboxBinding(c.Request.Context(), b.TenantID, b.MailboxID, req.NotifyEnabled, req.Filters, req.AutoSummaryOnMatch, req.IsDefault)
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"binding": updated})
}

// DeleteBinding removes a bound mailbox from the authenticated Telegram user.
func (h *TelegramMiniAppHandler) DeleteBinding(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	if err := h.Store.UnbindMailboxByChat(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID); err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// ListFolders returns IMAP folders for a bound mailbox.
func (h *TelegramMiniAppHandler) ListFolders(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	folders, err := h.MailOps.ListFolders(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID)
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"folders": folders})
}

// ListMessages lists messages in a bound mailbox folder.
func (h *TelegramMiniAppHandler) ListMessages(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	folder := strings.TrimSpace(c.DefaultQuery("folder", "INBOX"))
	query := strings.TrimSpace(c.Query("q"))
	unreadOnly := c.Query("unread_only") == "true"
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "25"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	res, err := h.MailOps.ListMessages(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, folder, query, unreadOnly, limit, offset)
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, res)
}

// ListUnifiedMessages merges INBOX messages across all bound mailboxes for the authenticated Telegram user.
func (h *TelegramMiniAppHandler) ListUnifiedMessages(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	query := strings.TrimSpace(c.Query("q"))
	unreadOnly := c.Query("unread_only") == "true"
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "25"))
	res, err := h.MailOps.ListUnifiedInbox(c.Request.Context(), claims.TelegramUserID, query, unreadOnly, limit)
	if errors.Is(err, telegrambridge.ErrBindingNotFound) {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, res)
}

// ReadMessage returns full sanitized HTML/text body and attachment descriptors for Mini App display.
func (h *TelegramMiniAppHandler) ReadMessage(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	uid64, err := strconv.ParseUint(strings.TrimSpace(c.Param("uid")), 10, 32)
	if err != nil || uid64 == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	folder := strings.TrimSpace(c.DefaultQuery("folder", "INBOX"))
	loadImages := c.Query("load_images") == "1" || c.Query("load_images") == "true"
	scheme := webmail.ParseColorScheme(c.Query("theme"))
	res, err := h.MailOps.ReadMessageForMiniAppOpts(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, folder, uint32(uid64), loadImages, scheme)
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, res)
}

// CreateAttachmentLink mints a short-lived signed download URL compatible with Telegram WebView openLink / downloadFile.
func (h *TelegramMiniAppHandler) CreateAttachmentLink(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	uid64, err := strconv.ParseUint(strings.TrimSpace(c.Param("uid")), 10, 32)
	partID := strings.TrimSpace(c.Param("part_id"))
	if err != nil || uid64 == 0 || partID == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	folder := strings.TrimSpace(c.DefaultQuery("folder", "INBOX"))
	exp := time.Now().UTC().Add(2 * time.Minute)
	token, err := telegrambridge.SignAttachmentDownloadToken(h.miniAppSecret(), telegrambridge.AttachmentDownloadPayload{
		TelegramUserID: claims.TelegramUserID,
		TenantID:       b.TenantID,
		MailboxID:      b.MailboxID,
		Folder:         folder,
		UID:            uint32(uid64),
		PartID:         partID,
		ExpiresAt:      exp.Unix(),
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"url":        "/api/v1/tg-app/download/" + url.PathEscape(token),
		"expires_at": exp.Format(time.RFC3339),
	})
}

// DownloadAttachmentByToken streams an attachment authorized by a short-lived HMAC token.
func (h *TelegramMiniAppHandler) DownloadAttachmentByToken(c *gin.Context) {
	payload, err := telegrambridge.VerifyAttachmentDownloadToken(h.miniAppSecret(), c.Param("token"), time.Now().UTC())
	if err != nil {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	if h.Store == nil || h.MailOps == nil {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
		return
	}
	rt, err := h.Store.GetRuntimeConfig(c.Request.Context())
	if err != nil || !rt.Enabled || strings.TrimSpace(rt.BotToken) == "" {
		authError(c, http.StatusServiceUnavailable, "TELEGRAM_NOT_CONFIGURED")
		return
	}
	filename, ct, data, err := h.MailOps.GetAttachmentForMiniApp(c.Request.Context(), payload.TelegramUserID, payload.TenantID, payload.MailboxID, payload.Folder, payload.UID, payload.PartID)
	if err != nil {
		authError(c, http.StatusNotFound, "ATTACHMENT_NOT_FOUND")
		return
	}
	if strings.TrimSpace(filename) == "" {
		filename = "attachment.bin"
	}
	if strings.TrimSpace(ct) == "" {
		ct = "application/octet-stream"
	}
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(filename))
	c.Data(http.StatusOK, ct, data)
}

// DownloadAttachment streams an attachment safely with sandbox CSP.
func (h *TelegramMiniAppHandler) DownloadAttachment(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	uid64, err := strconv.ParseUint(strings.TrimSpace(c.Param("uid")), 10, 32)
	partID := strings.TrimSpace(c.Param("part_id"))
	if err != nil || uid64 == 0 || partID == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	folder := strings.TrimSpace(c.DefaultQuery("folder", "INBOX"))
	filename, ct, data, err := h.MailOps.GetAttachmentForMiniApp(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, folder, uint32(uid64), partID)
	if err != nil {
		authError(c, http.StatusNotFound, "ATTACHMENT_NOT_FOUND")
		return
	}
	if strings.TrimSpace(filename) == "" {
		filename = "attachment.bin"
	}
	if strings.TrimSpace(ct) == "" {
		ct = "application/octet-stream"
	}
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(filename))
	c.Data(http.StatusOK, ct, data)
}

// SummarizeMessage generates an on-demand AI summary for Mini App display.
func (h *TelegramMiniAppHandler) SummarizeMessage(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	uid64, err := strconv.ParseUint(strings.TrimSpace(c.Param("uid")), 10, 32)
	if err != nil || uid64 == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	folder := strings.TrimSpace(c.DefaultQuery("folder", "INBOX"))
	res, err := h.MailOps.SummarizeMessageForMiniApp(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, folder, uint32(uid64))
	if errors.Is(err, telegrambridge.ErrQuotaExceeded) {
		authError(c, http.StatusTooManyRequests, "AI_QUOTA_EXCEEDED")
		return
	}
	if errors.Is(err, telegrambridge.ErrAIUnavailable) {
		authError(c, http.StatusServiceUnavailable, "AI_UNAVAILABLE")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "AI_FAILED")
		return
	}
	c.JSON(http.StatusOK, res)
}

// MailAction performs read, unread, star, unstar, archive, spam, or delete on a message.
func (h *TelegramMiniAppHandler) MailAction(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	uid64, err := strconv.ParseUint(strings.TrimSpace(c.Param("uid")), 10, 32)
	if err != nil || uid64 == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req struct {
		Folder string `json:"folder"`
		Action string `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := h.MailOps.PerformAction(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, req.Folder, uint32(uid64), req.Action); err != nil {
		if errors.Is(err, telegrambridge.ErrInvalidAction) {
			authError(c, http.StatusBadRequest, "INVALID_ACTION")
			return
		}
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// BatchMailAction performs read, unread, star, unstar, archive, spam, or delete across multiple UIDs.
func (h *TelegramMiniAppHandler) BatchMailAction(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	var req struct {
		Folder string   `json:"folder"`
		UIDs   []uint32 `json:"uids" binding:"required"`
		Action string   `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.UIDs) == 0 || len(req.UIDs) > 100 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := h.MailOps.BatchAction(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, req.Folder, req.UIDs, req.Action); err != nil {
		if errors.Is(err, telegrambridge.ErrInvalidAction) {
			authError(c, http.StatusBadRequest, "INVALID_ACTION")
			return
		}
		authError(c, http.StatusBadGateway, "IMAP_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "count": len(req.UIDs)})
}

// ListRecentContacts returns recent recipients for autocomplete in Mini App compose.
func (h *TelegramMiniAppHandler) ListRecentContacts(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	if h.Pool == nil {
		c.JSON(http.StatusOK, gin.H{"contacts": []any{}})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	qStr := strings.ToLower(strings.TrimSpace(c.Query("q")))
	pCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := db.Queries(h.Pool.Pool).PlatformListRecentRecipients(pCtx, store.PlatformListRecentRecipientsParams{
		TenantID:  b.TenantID,
		MailboxID: b.MailboxID,
		PageLimit: 100,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"contacts": []any{}})
		return
	}
	type contactItem struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name,omitempty"`
		UseCount    int32  `json:"use_count"`
	}
	out := make([]contactItem, 0, min(len(rows), limit))
	for _, r := range rows {
		if qStr != "" && !strings.Contains(strings.ToLower(r.Email), qStr) && !strings.Contains(strings.ToLower(r.DisplayName), qStr) {
			continue
		}
		out = append(out, contactItem{
			Email:       r.Email,
			DisplayName: r.DisplayName,
			UseCount:    r.UseCount,
		})
		if len(out) >= limit {
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"contacts": out})
}

// SendMail sends an email or reply from a bound mailbox via the Mini App.
func (h *TelegramMiniAppHandler) SendMail(c *gin.Context) {
	claims, ok := miniAppClaims(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	b, err := h.resolveBoundMailbox(c.Request.Context(), claims.TelegramUserID, c.Param("mailbox_id"))
	if err != nil {
		authError(c, http.StatusNotFound, "BINDING_NOT_FOUND")
		return
	}
	var req struct {
		To          []string                `json:"to" binding:"required"`
		Cc          []string                `json:"cc"`
		Subject     string                  `json:"subject"`
		Body        string                  `json:"body" binding:"required"`
		InReplyTo   string                  `json:"in_reply_to"`
		References  string                  `json:"references"`
		Attachments []mailboxSendAttachment `json:"attachments"`
	}
	if !bindMailboxMessage(c, &req) {
		return
	}
	to := cleanAddrs(req.To)
	cc := cleanAddrs(req.Cc)
	if len(to) == 0 || len(req.Subject) > 998 || !utf8.ValidString(req.Subject) || !validReplyHeader(req.InReplyTo) || !validReplyHeader(req.References) || len(req.Attachments) > maxSendAttachments {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	atts, ok := decodeSendAttachments(c, req.Attachments)
	if !ok {
		return
	}
	msgID, err := h.MailOps.SendMessageForMiniAppFull(c.Request.Context(), claims.TelegramUserID, b.TenantID, b.MailboxID, to, cc, req.Subject, req.Body, req.InReplyTo, req.References, atts)
	if errors.Is(err, telegrambridge.ErrSendDenied) {
		authError(c, http.StatusForbidden, "SEND_DENIED")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "SEND_FAILED")
		return
	}
	if h.Pool != nil {
		names := extractRecipientDisplayNames(req.To, req.Cc)
		recordRecentRecipients(c.Request.Context(), db.Queries(h.Pool.Pool), b.TenantID, b.MailboxID, names, to, cc)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "message_id": msgID})
}
