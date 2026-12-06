package telegrambridge

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/agentd"
)

// QueueReader reads the bounded read-only Postfix queue snapshot from urmail-agent.
type QueueReader interface {
	QueueSnapshot(context.Context) (agentd.QueueSnapshot, error)
}

// CertInventoryReader reads the read-only on-disk TLS certificate inventory from urmail-agent.
type CertInventoryReader interface {
	CertificateInventory(context.Context) ([]agentd.CertificateInventoryItem, error)
}

// Handler exposes the internal HTTP bridge for the Telegram Bot plugin.
type Handler struct {
	Store   *Store
	MailOps *MailOps
	Queue   QueueReader
	Certs   CertInventoryReader
}

// RegisterInternalRoutes mounts all /api/v1/internal/telegram/* routes on group.
func RegisterInternalRoutes(group *gin.RouterGroup, h *Handler) {
	if group == nil || h == nil {
		return
	}
	group.GET("/runtime-config", h.GetRuntimeConfig)
	group.POST("/bind/preview", h.PreviewBindToken)
	group.POST("/bind/cancel", h.CancelBindToken)
	group.POST("/bind/consume", h.ConsumeBindToken)
	group.GET("/bindings", h.ListBindings)
	group.GET("/mailboxes", h.ListBindings)
	group.POST("/bindings/default", h.SetDefaultBinding)
	group.POST("/mailboxes/use", h.SetDefaultBinding)
	group.POST("/mailboxes/toggle-notify", h.ToggleMailboxNotify)
	group.POST("/bindings/unbind", h.Unbind)
	group.POST("/unbind", h.Unbind)
	group.GET("/session", h.GetSession)
	group.PUT("/session", h.PutSession)
	group.DELETE("/session", h.DeleteSession)
	group.GET("/dispatch-context", h.GetDispatchContext)
	group.POST("/mail/inbox", h.MailInbox)
	group.POST("/mail/read", h.MailRead)
	group.POST("/mail/summarize", h.MailSummarize)
	group.POST("/mail/action", h.MailAction)
	group.POST("/mail/action/:action", h.MailAction)
	group.POST("/mail/send", h.MailSend)
	group.POST("/auth/challenge-respond", h.RespondChallenge)
	group.POST("/auth/challenge/respond", h.RespondChallenge)
	group.GET("/ops/status", h.OpsStatus)
}

func writeBridgeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrBindTokenInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BIND_TOKEN_INVALID"}})
	case errors.Is(err, ErrBindingNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "BINDING_NOT_FOUND"}})
	case errors.Is(err, ErrPolicyDenied):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "POLICY_DENIED"}})
	case errors.Is(err, ErrSendDenied):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "SEND_DENIED"}})
	case errors.Is(err, ErrQuotaExceeded):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"code": "AI_QUOTA_EXCEEDED"}})
	case errors.Is(err, ErrAIUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "AI_UNAVAILABLE"}})
	case errors.Is(err, ErrInvalidAction):
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ACTION"}})
	case errors.Is(err, ErrChallengeNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "CHALLENGE_NOT_FOUND"}})
	case errors.Is(err, ErrChallengeExpired):
		c.JSON(http.StatusGone, gin.H{"error": gin.H{"code": "CHALLENGE_EXPIRED"}})
	case errors.Is(err, ErrChallengeAlreadyUsed):
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "CHALLENGE_ALREADY_DECIDED"}})
	case errors.Is(err, ErrChallengeForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "CHALLENGE_FORBIDDEN"}})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
	}
}

func (h *Handler) GetRuntimeConfig(c *gin.Context) {
	rt, err := h.Store.GetRuntimeConfig(c.Request.Context())
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, rt)
}

func parseChatIDQuery(c *gin.Context) (int64, error) {
	raw := strings.TrimSpace(c.Query("telegram_chat_id"))
	if raw == "" {
		raw = strings.TrimSpace(c.Query("chat_id"))
	}
	return strconv.ParseInt(raw, 10, 64)
}

func (h *Handler) PreviewBindToken(c *gin.Context) {
	var req struct {
		Token string `json:"token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	prev, err := h.Store.PreviewBindToken(c.Request.Context(), req.Token)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, prev)
}

func (h *Handler) CancelBindToken(c *gin.Context) {
	var req struct {
		Token string `json:"token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.Store.CancelBindToken(c.Request.Context(), req.Token); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) ConsumeBindToken(c *gin.Context) {
	var req struct {
		Token            string `json:"token" binding:"required"`
		TelegramChatID   int64  `json:"telegram_chat_id" binding:"required"`
		TelegramUserID   int64  `json:"telegram_user_id"`
		TelegramUsername string `json:"telegram_username"`
		Locale           string `json:"locale"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	kind, panel, mailbox, err := h.Store.ConsumeBindToken(c.Request.Context(), req.Token, req.TelegramChatID, req.TelegramUserID, req.TelegramUsername, req.Locale)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	resp := gin.H{
		"kind":    kind,
		"panel":   panel,
		"mailbox": mailbox,
	}
	if panel != nil {
		resp["user_id"] = strconv.FormatInt(panel.UserID, 10)
		resp["locale"] = panel.Locale
	}
	if mailbox != nil {
		resp["tenant_id"] = strconv.FormatInt(mailbox.TenantID, 10)
		resp["mailbox_id"] = mailbox.MailboxID
		resp["mailbox_address"] = mailbox.MailboxAddress
		resp["locale"] = mailbox.Locale
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) ListBindings(c *gin.Context) {
	chatID, err := parseChatIDQuery(c)
	if err != nil || chatID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	bindings, err := h.Store.ListMailboxBindingsByChat(c.Request.Context(), chatID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	if bindings == nil {
		bindings = []MailboxBinding{}
	}
	_, hasPanel, _ := h.Store.HasAnyBinding(c.Request.Context(), chatID)
	opsAuth, _ := h.Store.IsOpsAuthorized(c.Request.Context(), chatID)
	c.JSON(http.StatusOK, gin.H{
		"bindings":       bindings,
		"mailboxes":      bindings,
		"has_panel":      hasPanel,
		"ops_authorized": opsAuth,
	})
}

func (h *Handler) SetDefaultBinding(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Email          string `json:"email"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.MailboxID <= 0 && strings.TrimSpace(req.Email) == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if req.TenantID > 0 && req.MailboxID > 0 {
		if err := h.Store.SetDefaultMailboxBinding(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID); err != nil {
			writeBridgeError(c, err)
			return
		}
		mb, err := h.Store.GetMailboxBindingForChat(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
			return
		}
		c.JSON(http.StatusOK, mb)
		return
	}
	mb, err := h.Store.SetDefaultMailboxByEmailOrID(c.Request.Context(), req.TelegramChatID, req.Email, req.MailboxID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, mb)
}

func (h *Handler) ToggleMailboxNotify(c *gin.Context) {
	var req struct {
		TelegramChatID int64 `json:"telegram_chat_id" binding:"required"`
		MailboxID      int64 `json:"mailbox_id" binding:"required"`
		NotifyEnabled  bool  `json:"notify_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	mb, err := h.Store.ToggleMailboxNotifyByChat(c.Request.Context(), req.TelegramChatID, req.MailboxID, req.NotifyEnabled)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, mb)
}

func (h *Handler) Unbind(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Target         string `json:"target"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if req.TenantID > 0 && req.MailboxID > 0 && strings.TrimSpace(req.Target) == "" {
		if err := h.Store.UnbindMailboxByChat(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID); err != nil {
			writeBridgeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "removed_count": 1})
		return
	}
	removed, locale, err := h.Store.UnbindByTarget(c.Request.Context(), req.TelegramChatID, req.Target)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "removed_count": removed, "locale": locale})
}

func (h *Handler) GetSession(c *gin.Context) {
	chatID, err := parseChatIDQuery(c)
	if err != nil || chatID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	sess, err := h.Store.GetChatSession(c.Request.Context(), chatID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	if sess == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *Handler) PutSession(c *gin.Context) {
	var raw struct {
		TelegramChatID   int64  `json:"telegram_chat_id" binding:"required"`
		Mode             string `json:"mode"`
		TenantID         any    `json:"tenant_id"`
		MailboxID        int64  `json:"mailbox_id"`
		ReplyFolder      string `json:"reply_folder"`
		ReplyUID         int64  `json:"reply_uid"`
		ReplyUIDValidity int64  `json:"reply_uid_validity"`
		ReplyToAddress   string `json:"reply_to_address"`
		ReplySubject     string `json:"reply_subject"`
	}
	if err := c.ShouldBindJSON(&raw); err != nil || raw.TelegramChatID == 0 || raw.MailboxID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	tenantID := parseFlexibleInt64(raw.TenantID)
	if tenantID <= 0 {
		if b, err := h.Store.GetMailboxBindingForChat(c.Request.Context(), raw.TelegramChatID, 0, raw.MailboxID); err == nil {
			tenantID = b.TenantID
		}
	}
	if tenantID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	sess := ChatSession{
		TelegramChatID:   raw.TelegramChatID,
		Mode:             raw.Mode,
		TenantID:         tenantID,
		MailboxID:        raw.MailboxID,
		ReplyFolder:      raw.ReplyFolder,
		ReplyUID:         raw.ReplyUID,
		ReplyUIDValidity: raw.ReplyUIDValidity,
		ReplyToAddress:   raw.ReplyToAddress,
		ReplySubject:     raw.ReplySubject,
	}
	if err := h.Store.PutChatSession(c.Request.Context(), sess); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func parseFlexibleInt64(v any) int64 {
	switch val := v.(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	case int:
		return int64(val)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		return n
	default:
		return 0
	}
}

func (h *Handler) DeleteSession(c *gin.Context) {
	chatID, err := parseChatIDQuery(c)
	if err != nil || chatID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.Store.DeleteChatSession(c.Request.Context(), chatID); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) GetDispatchContext(c *gin.Context) {
	tenantID, _ := strconv.ParseInt(strings.TrimSpace(c.Query("tenant_id")), 10, 64)
	userID, _ := strconv.ParseInt(strings.TrimSpace(c.Query("user_id")), 10, 64)
	mailboxID, _ := strconv.ParseInt(strings.TrimSpace(c.Query("mailbox_id")), 10, 64)
	dc, err := h.Store.GetEventDispatchContext(c.Request.Context(), tenantID, userID, mailboxID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, dc)
}

func (h *Handler) MailInbox(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Folder         string `json:"folder"`
		UnreadOnly     bool   `json:"unread_only"`
		Limit          int    `json:"limit"`
		Offset         int    `json:"offset"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	res, err := h.MailOps.ListMessages(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.Folder, "", req.UnreadOnly, req.Limit, req.Offset)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *Handler) MailRead(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Folder         string `json:"folder"`
		UID            uint32 `json:"uid" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	res, err := h.MailOps.ReadMessage(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.Folder, req.UID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	fromStr := ""
	if len(res.From) > 0 {
		if strings.TrimSpace(res.From[0].Name) != "" {
			fromStr = res.From[0].Name + " <" + res.From[0].Email + ">"
		} else {
			fromStr = res.From[0].Email
		}
	}
	toStrs := make([]string, 0, len(res.To))
	for _, a := range res.To {
		toStrs = append(toStrs, a.Email)
	}
	c.JSON(http.StatusOK, gin.H{
		"tenant_id":    strconv.FormatInt(res.TenantID, 10),
		"mailbox_id":   res.MailboxID,
		"folder":       res.Folder,
		"uid":          res.UID,
		"uid_validity": res.UIDValidity,
		"from":         fromStr,
		"to":           toStrs,
		"subject":      res.Subject,
		"body_text":    res.Text,
		"attachments":  res.Attachments,
		"received_at":  res.Date,
	})
}

func (h *Handler) MailSummarize(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Folder         string `json:"folder"`
		UID            uint32 `json:"uid" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	res, err := h.MailOps.SummarizeMessage(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.Folder, req.UID)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"summary":         res.SummaryText,
		"summary_raw":     res.Summary,
		"quota_remaining": 0,
		"model":           res.Model,
	})
}

func (h *Handler) MailAction(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Folder         string `json:"folder"`
		UID            uint32 `json:"uid" binding:"required"`
		Action         string `json:"action"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		action = strings.TrimSpace(c.Param("action"))
	}
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ACTION"}})
		return
	}
	if err := h.MailOps.PerformAction(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.Folder, req.UID, action); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) MailSend(c *gin.Context) {
	var req struct {
		TelegramChatID int64    `json:"telegram_chat_id" binding:"required"`
		TenantID       int64    `json:"tenant_id"`
		MailboxID      int64    `json:"mailbox_id"`
		To             []string `json:"to" binding:"required"`
		Subject        string   `json:"subject"`
		Body           string   `json:"body" binding:"required"`
		InReplyTo      string   `json:"in_reply_to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	msgID, err := h.MailOps.SendMessageWithID(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.To, req.Subject, req.Body, req.InReplyTo)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "message_id": msgID})
}

func (h *Handler) RespondChallenge(c *gin.Context) {
	var req struct {
		ChallengeID    string `json:"challenge_id" binding:"required"`
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		Decision       string `json:"decision"`
		Approved       *bool  `json:"approved"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	var approve bool
	if req.Approved != nil {
		approve = *req.Approved
	} else {
		switch strings.ToLower(strings.TrimSpace(req.Decision)) {
		case "approve", "approved":
			approve = true
		case "deny", "denied":
			approve = false
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_DECISION"}})
			return
		}
	}
	ch, err := h.Store.RespondPushChallenge(c.Request.Context(), req.ChallengeID, req.TelegramChatID, approve)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, ch)
}

func (h *Handler) OpsStatus(c *gin.Context) {
	chatID, err := parseChatIDQuery(c)
	if err != nil || chatID == 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "UNAUTHORIZED_OPS"}})
		return
	}
	allowed, authErr := h.Store.IsOpsAuthorized(c.Request.Context(), chatID)
	if authErr != nil || !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "UNAUTHORIZED_OPS"}})
		return
	}
	status, err := h.Store.GetOpsStatus(c.Request.Context())
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	EnrichOpsStatusWithQueue(c.Request.Context(), status, h.Queue)
	EnrichOpsStatusWithCerts(c.Request.Context(), status, h.Store, h.Certs)
	c.JSON(http.StatusOK, status)
}

// EnrichOpsStatusWithCerts merges on-disk panel and mail-domain ACME certificates
// into status["tls_certs"], deduplicating against DB-managed certificates.
func EnrichOpsStatusWithCerts(ctx context.Context, status map[string]any, store *Store, certs CertInventoryReader) {
	if status == nil || certs == nil {
		return
	}
	invCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	diskCerts, err := certs.CertificateInventory(invCtx)
	if err != nil || len(diskCerts) == 0 {
		return
	}

	tlsCerts, _ := status["tls_certs"].(map[string]any)
	if tlsCerts == nil {
		tlsCerts = map[string]any{
			"total":         int64(0),
			"expiring_soon": int64(0),
			"error_count":   int64(0),
		}
		status["tls_certs"] = tlsCerts
	}

	toInt64 := func(v any) int64 {
		switch n := v.(type) {
		case int64:
			return n
		case int:
			return int64(n)
		case float64:
			return int64(n)
		default:
			return 0
		}
	}

	total := toInt64(tlsCerts["total"])
	expiringSoon := toInt64(tlsCerts["expiring_soon"])
	errorCount := toInt64(tlsCerts["error_count"])

	var nextExpiry time.Time
	if raw, ok := tlsCerts["next_expiry_at"].(string); ok && raw != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, raw); parseErr == nil {
			nextExpiry = parsed.UTC()
		}
	}

	var dbKeys map[string]struct{}
	if total > 0 && store != nil {
		if keys, keyErr := store.TLSCertificateKeys(ctx); keyErr == nil {
			dbKeys = keys
		}
	}

	now := time.Now().UTC()
	expiringCutoff := now.Add(14 * 24 * time.Hour)
	for _, dc := range diskCerts {
		if len(dbKeys) > 0 {
			if _, dup := dbKeys[strings.ToLower(dc.PrimaryDomain)+"|"+dc.Usage]; dup {
				continue
			}
		}
		total++
		if dc.NotAfter != nil && !dc.NotAfter.IsZero() {
			na := dc.NotAfter.UTC()
			if !na.After(expiringCutoff) {
				expiringSoon++
			}
			if nextExpiry.IsZero() || na.Before(nextExpiry) {
				nextExpiry = na
			}
		}
		if dc.Status == "error" || dc.Status == "expired" {
			errorCount++
		}
	}

	tlsCerts["total"] = total
	tlsCerts["expiring_soon"] = expiringSoon
	tlsCerts["error_count"] = errorCount
	if !nextExpiry.IsZero() {
		tlsCerts["next_expiry_at"] = nextExpiry.UTC().Format(time.RFC3339)
	}
}

// EnrichOpsStatusWithQueue enriches an ops status map with live Postfix queue counts.
func EnrichOpsStatusWithQueue(ctx context.Context, status map[string]any, queue QueueReader) {
	if status == nil || queue == nil {
		return
	}
	serviceHealth, _ := status["service_health"].(map[string]string)
	if serviceHealth == nil {
		serviceHealth = map[string]string{}
		status["service_health"] = serviceHealth
	}
	snap, err := queue.QueueSnapshot(ctx)
	if err != nil {
		serviceHealth["postfix_queue"] = "degraded"
		return
	}
	deferred := 0
	for _, entry := range snap.Entries {
		if strings.EqualFold(entry.QueueName, "deferred") {
			deferred++
		}
	}
	status["queue_depth"] = len(snap.Entries)
	status["deferred_count"] = deferred
	serviceHealth["postfix_queue"] = "ok"
}
