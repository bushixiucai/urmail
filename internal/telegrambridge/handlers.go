package telegrambridge

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/agentd"
)

// QueueReader reads the bounded read-only Postfix queue snapshot from urmail-agent.
type QueueReader interface {
	QueueSnapshot(context.Context) (agentd.QueueSnapshot, error)
}

// Handler exposes the internal HTTP bridge for the Telegram Bot plugin.
type Handler struct {
	Store   *Store
	MailOps *MailOps
	Queue   QueueReader
}

// RegisterInternalRoutes mounts all /api/v1/internal/telegram/* routes on group.
func RegisterInternalRoutes(group *gin.RouterGroup, h *Handler) {
	if group == nil || h == nil {
		return
	}
	group.GET("/runtime-config", h.GetRuntimeConfig)
	group.POST("/bind/consume", h.ConsumeBindToken)
	group.GET("/bindings", h.ListBindings)
	group.POST("/bindings/default", h.SetDefaultBinding)
	group.POST("/bindings/unbind", h.Unbind)
	group.GET("/session", h.GetSession)
	group.PUT("/session", h.PutSession)
	group.DELETE("/session", h.DeleteSession)
	group.GET("/dispatch-context", h.GetDispatchContext)
	group.POST("/mail/read", h.MailRead)
	group.POST("/mail/summarize", h.MailSummarize)
	group.POST("/mail/action", h.MailAction)
	group.POST("/mail/send", h.MailSend)
	group.POST("/auth/challenge-respond", h.RespondChallenge)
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
	c.JSON(http.StatusOK, gin.H{
		"kind":    kind,
		"panel":   panel,
		"mailbox": mailbox,
	})
}

func (h *Handler) ListBindings(c *gin.Context) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(c.Query("chat_id")), 10, 64)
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
	c.JSON(http.StatusOK, gin.H{"bindings": bindings})
}

func (h *Handler) SetDefaultBinding(c *gin.Context) {
	var req struct {
		TelegramChatID int64 `json:"telegram_chat_id" binding:"required"`
		TenantID       int64 `json:"tenant_id" binding:"required"`
		MailboxID      int64 `json:"mailbox_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.Store.SetDefaultMailboxBinding(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) Unbind(c *gin.Context) {
	var req struct {
		TelegramChatID int64 `json:"telegram_chat_id" binding:"required"`
		TenantID       int64 `json:"tenant_id" binding:"required"`
		MailboxID      int64 `json:"mailbox_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.Store.UnbindMailboxByChat(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) GetSession(c *gin.Context) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(c.Query("chat_id")), 10, 64)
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
	var req ChatSession
	if err := c.ShouldBindJSON(&req); err != nil || req.TelegramChatID == 0 || req.TenantID <= 0 || req.MailboxID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.Store.PutChatSession(c.Request.Context(), req); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) DeleteSession(c *gin.Context) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(c.Query("chat_id")), 10, 64)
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
	dc, err := h.Store.GetDispatchContext(c.Request.Context())
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, dc)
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
	c.JSON(http.StatusOK, res)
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
	c.JSON(http.StatusOK, res)
}

func (h *Handler) MailAction(c *gin.Context) {
	var req struct {
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		TenantID       int64  `json:"tenant_id"`
		MailboxID      int64  `json:"mailbox_id"`
		Folder         string `json:"folder"`
		UID            uint32 `json:"uid" binding:"required"`
		Action         string `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if err := h.MailOps.PerformAction(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.Folder, req.UID, req.Action); err != nil {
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
	if err := h.MailOps.SendMessage(c.Request.Context(), req.TelegramChatID, req.TenantID, req.MailboxID, req.To, req.Subject, req.Body, req.InReplyTo); err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *Handler) RespondChallenge(c *gin.Context) {
	var req struct {
		ChallengeID    string `json:"challenge_id" binding:"required"`
		TelegramChatID int64  `json:"telegram_chat_id" binding:"required"`
		Decision       string `json:"decision" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	var approve bool
	switch strings.ToLower(strings.TrimSpace(req.Decision)) {
	case "approve", "approved":
		approve = true
	case "deny", "denied":
		approve = false
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_DECISION"}})
		return
	}
	ch, err := h.Store.RespondPushChallenge(c.Request.Context(), req.ChallengeID, req.TelegramChatID, approve)
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, ch)
}

func (h *Handler) OpsStatus(c *gin.Context) {
	status, err := h.Store.GetOpsStatus(c.Request.Context())
	if err != nil {
		writeBridgeError(c, err)
		return
	}
	enrichOpsStatusWithQueue(c.Request.Context(), status, h.Queue)
	c.JSON(http.StatusOK, status)
}

func enrichOpsStatusWithQueue(ctx context.Context, status map[string]any, queue QueueReader) {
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
