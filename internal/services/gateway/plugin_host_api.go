package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/problem"
)

const pluginIdentityContextKey = "urmail.plugin_identity"

// ContentPolicy levels in ascending order of privilege.
const (
	ContentPolicyNotifyOnly = "notify_only"
	ContentPolicySummary    = "summary"
	ContentPolicyFullBody   = "full_body"
	ContentPolicyAllowSend  = "allow_send"
)

// Common domain errors returned by Plugin Host API dependencies.
var (
	ErrPluginUnauthorized      = errors.New("plugin host: unauthorized")
	ErrPluginNotFound          = errors.New("plugin host: not found")
	ErrPluginDelegationMissing = errors.New("plugin host: mailbox delegation missing or revoked")
	ErrPluginInvalidToken      = errors.New("plugin host: invalid or expired token")
	ErrPluginChallengeExpired  = errors.New("plugin host: approval challenge expired")
	ErrPluginChallengeOwner    = errors.New("plugin host: approval challenge owner mismatch")
	ErrPluginConflict          = errors.New("plugin host: conflict")
)

// PluginIdentity represents the authenticated plugin caller resolved from an OAuth Bearer token.
type PluginIdentity struct {
	PluginID       string
	ApprovedScopes []string
}

// PluginSelfConfig is returned by GET /self/config with decrypted secrets for the calling plugin.
type PluginSelfConfig struct {
	PluginID       string         `json:"plugin_id"`
	Version        string         `json:"version"`
	ApprovedScopes []string       `json:"approved_scopes"`
	ApprovedHosts  []string       `json:"approved_hosts,omitempty"`
	ContentPolicy  string         `json:"content_policy"`
	Config         map[string]any `json:"config"`
}

// BindTokenPreview describes a pending account bind token before consumption.
type BindTokenPreview struct {
	Token           string    `json:"token"`
	MailboxID       int64     `json:"mailbox_id"`
	Email           string    `json:"email"`
	DelegatedScopes []string  `json:"delegated_scopes"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// ConsumeBindTokenRequest binds an external account to a mailbox using a one-time bind token.
type ConsumeBindTokenRequest struct {
	Token           string         `json:"token" binding:"required"`
	ExternalSubject string         `json:"external_subject" binding:"required"`
	ExternalChatID  string         `json:"external_chat_id,omitempty"`
	DelegatedScopes []string       `json:"delegated_scopes,omitempty"`
	Preferences     map[string]any `json:"preferences,omitempty"`
}

// PluginAccountLink represents a mailbox <-> external_subject delegation grant.
type PluginAccountLink struct {
	ID                int64          `json:"id"`
	PluginID          string         `json:"plugin_id"`
	MailboxID         int64          `json:"mailbox_id"`
	Email             string         `json:"email,omitempty"`
	ExternalSubject   string         `json:"external_subject"`
	ExternalChatID    string         `json:"external_chat_id,omitempty"`
	DelegatedScopes   []string       `json:"delegated_scopes"`
	ContentPolicy     string         `json:"content_policy,omitempty"`
	IsActiveSelection bool           `json:"is_active_selection"`
	Preferences       map[string]any `json:"preferences,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	RevokedAt         *time.Time     `json:"revoked_at,omitempty"`
}

// AccountLinkFilter filters GET /links queries.
type AccountLinkFilter struct {
	ExternalSubject string
	MailboxID       int64
}

// AccountLinkPatch updates mutable fields on a plugin account link.
type AccountLinkPatch struct {
	IsActiveSelection *bool          `json:"is_active_selection,omitempty"`
	Preferences       map[string]any `json:"preferences,omitempty"`
}

// PluginMailFolder describes an IMAP folder for a delegated mailbox.
type PluginMailFolder struct {
	Name        string `json:"name"`
	UnreadCount int    `json:"unread_count"`
	TotalCount  int    `json:"total_count"`
}

// PluginListMessagesOpts configures GET /mailboxes/:id/messages.
type PluginListMessagesOpts struct {
	Folder string
	Limit  int
	Offset int
	Query  string
}

// PluginMailMessageSummary contains metadata-only message fields.
type PluginMailMessageSummary struct {
	UID        int64     `json:"uid"`
	Folder     string    `json:"folder"`
	From       string    `json:"from"`
	To         []string  `json:"to,omitempty"`
	Subject    string    `json:"subject"`
	Snippet    string    `json:"snippet,omitempty"`
	Seen       bool      `json:"seen"`
	Flagged    bool      `json:"flagged"`
	ReceivedAt time.Time `json:"received_at"`
}

// PluginMailMessageDetail contains full message details including body and attachments.
type PluginMailMessageDetail struct {
	PluginMailMessageSummary
	TextBody    string                 `json:"text_body,omitempty"`
	HTMLBody    string                 `json:"html_body,omitempty"`
	Attachments []PluginAttachmentMeta `json:"attachments,omitempty"`
}

// PluginAttachmentMeta describes a message attachment.
type PluginAttachmentMeta struct {
	PartID      string `json:"part_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

// PluginAttachmentLinksRequest requests signed download links for attachments.
type PluginAttachmentLinksRequest struct {
	UID     int64    `json:"uid" binding:"required"`
	PartIDs []string `json:"part_ids,omitempty"`
}

// PluginAttachmentLink is a short-lived signed attachment download URL.
type PluginAttachmentLink struct {
	PartID    string    `json:"part_id"`
	Filename  string    `json:"filename"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PluginSendRequest sends an email on behalf of a delegated mailbox.
type PluginSendRequest struct {
	To        []string `json:"to" binding:"required,min=1"`
	Cc        []string `json:"cc,omitempty"`
	Subject   string   `json:"subject" binding:"required"`
	TextBody  string   `json:"text_body,omitempty"`
	HTMLBody  string   `json:"html_body,omitempty"`
	InReplyTo string   `json:"in_reply_to,omitempty"`
}

// PluginSendResult reports the queued message identifier.
type PluginSendResult struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
}

// PluginSummarizeRequest requests an AI summary of a message.
type PluginSummarizeRequest struct {
	Language string `json:"language,omitempty"`
	MaxWords int    `json:"max_words,omitempty"`
}

// PluginSummarizeResult contains the generated AI summary.
type PluginSummarizeResult struct {
	Summary  string `json:"summary"`
	Language string `json:"language,omitempty"`
	Model    string `json:"model,omitempty"`
}

// PluginApprovalRespondRequest carries a user's approval decision for a login challenge.
type PluginApprovalRespondRequest struct {
	Token           string `json:"token" binding:"required"`
	ExternalSubject string `json:"external_subject" binding:"required"`
	Decision        string `json:"decision" binding:"required,oneof=approve reject"`
}

// PluginApprovalRespondResult reports the outcome of an approval challenge response.
// By design, plugins can never mint or receive session tokens.
type PluginApprovalRespondResult struct {
	ChallengeID string    `json:"challenge_id"`
	Status      string    `json:"status"`
	Decision    string    `json:"decision"`
	ResolvedAt  time.Time `json:"resolved_at"`
}

// PluginKVEntry represents a namespaced KV record for a plugin.
type PluginKVEntry struct {
	Key       string     `json:"key"`
	ValueB64  string     `json:"value_b64"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// PluginTokenAuthenticator verifies a plugin OAuth Bearer token.
type PluginTokenAuthenticator interface {
	Authenticate(ctx context.Context, bearerToken string) (PluginIdentity, error)
}

// PluginHostStore abstracts persistence for plugin config, bindings, KV, and event acks.
type PluginHostStore interface {
	GetPluginConfig(ctx context.Context, pluginID string) (PluginSelfConfig, error)
	PreviewBindToken(ctx context.Context, pluginID, token string) (BindTokenPreview, error)
	ConsumeBindToken(ctx context.Context, pluginID string, req ConsumeBindTokenRequest) (PluginAccountLink, error)
	CancelBindToken(ctx context.Context, pluginID, token string) error
	ListAccountLinks(ctx context.Context, pluginID string, filter AccountLinkFilter) ([]PluginAccountLink, error)
	GetActiveMailboxLink(ctx context.Context, pluginID string, mailboxID int64) (PluginAccountLink, error)
	UpdateAccountLink(ctx context.Context, pluginID string, linkID int64, patch AccountLinkPatch) (PluginAccountLink, error)
	DeleteAccountLink(ctx context.Context, pluginID string, linkID int64) error
	ListKV(ctx context.Context, pluginID, prefix string) ([]PluginKVEntry, error)
	GetKV(ctx context.Context, pluginID, key string) (PluginKVEntry, error)
	PutKV(ctx context.Context, pluginID, key string, value []byte, ttlSeconds *int64) error
	DeleteKV(ctx context.Context, pluginID, key string) error
	AckEventDelivery(ctx context.Context, pluginID, deliveryID string) error
}

// PluginMailProxy abstracts delegated mailbox read/action/send operations.
type PluginMailProxy interface {
	ListFolders(ctx context.Context, mailboxID int64) ([]PluginMailFolder, error)
	ListMessages(ctx context.Context, mailboxID int64, opts PluginListMessagesOpts) ([]PluginMailMessageSummary, error)
	GetMessage(ctx context.Context, mailboxID int64, uid int64) (PluginMailMessageDetail, error)
	ApplyMessageActions(ctx context.Context, mailboxID int64, uid int64, actions []string) error
	MoveMessage(ctx context.Context, mailboxID int64, uid int64, targetFolder string) error
	CreateAttachmentLinks(ctx context.Context, mailboxID int64, req PluginAttachmentLinksRequest) ([]PluginAttachmentLink, error)
	SendMessage(ctx context.Context, mailboxID int64, req PluginSendRequest) (PluginSendResult, error)
}

// PluginAISummarizer abstracts AI message summarization.
type PluginAISummarizer interface {
	SummarizeMessage(ctx context.Context, mailboxID int64, uid int64, req PluginSummarizeRequest) (PluginSummarizeResult, error)
}

// PluginApprovalResponder abstracts verification and resolution of login approval challenges.
type PluginApprovalResponder interface {
	RespondChallenge(ctx context.Context, pluginID, challengeID string, req PluginApprovalRespondRequest) (PluginApprovalRespondResult, error)
}

// PluginOpsReader abstracts read-only ops status and alert queries.
type PluginOpsReader interface {
	GetOpsStatus(ctx context.Context) (map[string]any, error)
	ListAlerts(ctx context.Context, limit int) ([]map[string]any, error)
}

// PluginHostDeps bundles all dependencies required by /api/plugin/v1.
type PluginHostDeps struct {
	Authenticator PluginTokenAuthenticator
	Store         PluginHostStore
	Mail          PluginMailProxy
	AI            PluginAISummarizer
	Approvals     PluginApprovalResponder
	Ops           PluginOpsReader
}

// RegisterPluginHostRoutes mounts all /api/plugin/v1 endpoints onto rg.
func RegisterPluginHostRoutes(rg *gin.RouterGroup, deps PluginHostDeps) {
	if rg == nil {
		return
	}
	h := &pluginHostHandler{deps: deps}
	rg.Use(h.authMiddleware())

	rg.GET("/self/config", h.getSelfConfig)

	rg.POST("/bind-tokens/preview", h.previewBindToken)
	rg.POST("/bind-tokens/consume", h.consumeBindToken)
	rg.POST("/bind-tokens/cancel", h.cancelBindToken)

	rg.GET("/links", h.listLinks)
	rg.PATCH("/links/:id", h.patchLink)
	rg.DELETE("/links/:id", h.deleteLink)

	rg.GET("/mailboxes/:id/folders", h.listFolders)
	rg.GET("/mailboxes/:id/messages", h.listMessages)
	rg.GET("/mailboxes/:id/messages/:uid", h.getMessage)
	rg.POST("/mailboxes/:id/messages/:uid/actions", h.messageActions)
	rg.POST("/mailboxes/:id/messages/:uid/move", h.moveMessage)
	rg.POST("/mailboxes/:id/messages/:uid/summarize", h.summarizeMessage)
	rg.POST("/mailboxes/:id/attachments/links", h.attachmentLinks)
	rg.POST("/mailboxes/:id/send", h.sendMessage)

	rg.POST("/approvals/:challenge_id/respond", h.respondApproval)

	rg.GET("/ops/status", h.getOpsStatus)
	rg.GET("/alerts", h.listAlerts)

	rg.GET("/kv", h.listKV)
	rg.GET("/kv/:key", h.getKV)
	rg.PUT("/kv/:key", h.putKV)
	rg.DELETE("/kv/:key", h.deleteKV)

	rg.POST("/events/:delivery_id/ack", h.ackEvent)
}

type pluginHostHandler struct {
	deps PluginHostDeps
}

func (h *pluginHostHandler) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.deps.Authenticator == nil {
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_AUTH_UNAVAILABLE", "Service Unavailable", "plugin authenticator unavailable"))
			c.Abort()
			return
		}
		authz := strings.TrimSpace(c.GetHeader("Authorization"))
		if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			problem.Write(c, problem.Unauthorized("MISSING_BEARER_TOKEN", "Unauthorized", "missing plugin bearer token"))
			c.Abort()
			return
		}
		token := strings.TrimSpace(authz[7:])
		if token == "" {
			problem.Write(c, problem.Unauthorized("MISSING_BEARER_TOKEN", "Unauthorized", "empty plugin bearer token"))
			c.Abort()
			return
		}
		ident, err := h.deps.Authenticator.Authenticate(c.Request.Context(), token)
		if err != nil || strings.TrimSpace(ident.PluginID) == "" {
			problem.Write(c, problem.Unauthorized("INVALID_PLUGIN_TOKEN", "Unauthorized", "invalid or expired plugin token"))
			c.Abort()
			return
		}
		c.Set(pluginIdentityContextKey, ident)
		c.Next()
	}
}

func pluginIdentityFromContext(c *gin.Context) (PluginIdentity, bool) {
	v, ok := c.Get(pluginIdentityContextKey)
	if !ok {
		return PluginIdentity{}, false
	}
	ident, ok := v.(PluginIdentity)
	return ident, ok
}

func (h *pluginHostHandler) getSelfConfig(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	cfg, err := h.deps.Store.GetPluginConfig(c.Request.Context(), ident.PluginID)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, cfg)
}

func (h *pluginHostHandler) previewBindToken(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	var req struct {
		Token string `json:"token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	preview, err := h.deps.Store.PreviewBindToken(c.Request.Context(), ident.PluginID, req.Token)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func (h *pluginHostHandler) consumeBindToken(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	var req ConsumeBindTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	link, err := h.deps.Store.ConsumeBindToken(c.Request.Context(), ident.PluginID, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, link)
}

func (h *pluginHostHandler) cancelBindToken(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	var req struct {
		Token string `json:"token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	if err := h.deps.Store.CancelBindToken(c.Request.Context(), ident.PluginID, req.Token); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) listLinks(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	var filter AccountLinkFilter
	filter.ExternalSubject = strings.TrimSpace(c.Query("external_subject"))
	if mbStr := strings.TrimSpace(c.Query("mailbox_id")); mbStr != "" {
		mbID, err := strconv.ParseInt(mbStr, 10, 64)
		if err != nil || mbID <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox_id"))
			return
		}
		filter.MailboxID = mbID
	}
	links, err := h.deps.Store.ListAccountLinks(c.Request.Context(), ident.PluginID, filter)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"links": links})
}

func (h *pluginHostHandler) patchLink(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	linkID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_LINK_ID", "Bad Request", "invalid link id"))
		return
	}
	var patch AccountLinkPatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	updated, err := h.deps.Store.UpdateAccountLink(c.Request.Context(), ident.PluginID, linkID, patch)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (h *pluginHostHandler) deleteLink(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	linkID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_LINK_ID", "Bad Request", "invalid link id"))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	if err := h.deps.Store.DeleteAccountLink(c.Request.Context(), ident.PluginID, linkID); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// authorizeMailboxOperation enforces the three-layer intersection:
// approved_scopes ∩ delegated_scopes ∩ content_policy.
func (h *pluginHostHandler) authorizeMailboxOperation(
	c *gin.Context,
	ident PluginIdentity,
	mailboxID int64,
	requiredScope string,
	minPolicy string,
) bool {
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return false
	}

	// 1. Check approved_scopes on the plugin's OAuth token.
	if !slices.Contains(ident.ApprovedScopes, requiredScope) {
		problem.Write(c, problem.Forbidden("SCOPE_DENIED", "Forbidden", "plugin lacks approved scope: "+requiredScope))
		return false
	}

	// 2. Check active delegation grant (plugin_account_links) for this mailbox.
	link, err := h.deps.Store.GetActiveMailboxLink(c.Request.Context(), ident.PluginID, mailboxID)
	if err != nil {
		if errors.Is(err, ErrPluginDelegationMissing) || errors.Is(err, ErrPluginNotFound) {
			problem.Write(c, problem.Forbidden("DELEGATION_REQUIRED", "Forbidden", "no active mailbox delegation for plugin"))
			return false
		}
		writePluginStoreError(c, err)
		return false
	}
	if link.RevokedAt != nil {
		problem.Write(c, problem.Forbidden("DELEGATION_REVOKED", "Forbidden", "mailbox delegation has been revoked"))
		return false
	}
	if !slices.Contains(link.DelegatedScopes, requiredScope) {
		problem.Write(c, problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not delegate scope: "+requiredScope))
		return false
	}

	// 3. Check content_policy (take stricter of plugin config policy and link policy).
	effectivePolicy := link.ContentPolicy
	if cfg, cfgErr := h.deps.Store.GetPluginConfig(c.Request.Context(), ident.PluginID); cfgErr == nil {
		effectivePolicy = stricterContentPolicy(cfg.ContentPolicy, link.ContentPolicy)
	}
	if effectivePolicy == "" {
		effectivePolicy = ContentPolicyNotifyOnly
	}
	if contentPolicyRank(effectivePolicy) < contentPolicyRank(minPolicy) {
		problem.Write(c, problem.Forbidden("CONTENT_POLICY_DENIED", "Forbidden",
			"content_policy "+effectivePolicy+" does not permit "+minPolicy+" operation"))
		return false
	}
	return true
}

func contentPolicyRank(policy string) int {
	switch strings.TrimSpace(policy) {
	case ContentPolicyNotifyOnly:
		return 1
	case ContentPolicySummary:
		return 2
	case ContentPolicyFullBody:
		return 3
	case ContentPolicyAllowSend:
		return 4
	default:
		return 0
	}
}

func stricterContentPolicy(a, b string) string {
	ra := contentPolicyRank(a)
	rb := contentPolicyRank(b)
	if ra == 0 {
		return b
	}
	if rb == 0 {
		return a
	}
	if ra <= rb {
		return a
	}
	return b
}

func (h *pluginHostHandler) listFolders(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyNotifyOnly) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	folders, err := h.deps.Mail.ListFolders(c.Request.Context(), mailboxID)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"folders": folders})
}

func (h *pluginHostHandler) listMessages(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyNotifyOnly) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	opts := PluginListMessagesOpts{
		Folder: strings.TrimSpace(c.DefaultQuery("folder", "INBOX")),
		Limit:  parseIntDefault(c.Query("limit"), 20),
		Offset: parseIntDefault(c.Query("offset"), 0),
		Query:  strings.TrimSpace(c.Query("q")),
	}
	msgs, err := h.deps.Mail.ListMessages(c.Request.Context(), mailboxID, opts)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"messages": msgs})
}

func (h *pluginHostHandler) getMessage(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_UID", "Bad Request", "invalid message uid"))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyFullBody) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	msg, err := h.deps.Mail.GetMessage(c.Request.Context(), mailboxID, uid)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, msg)
}

func (h *pluginHostHandler) messageActions(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_UID", "Bad Request", "invalid message uid"))
		return
	}
	var req struct {
		Actions []string `json:"actions" binding:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyNotifyOnly) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	if err := h.deps.Mail.ApplyMessageActions(c.Request.Context(), mailboxID, uid, req.Actions); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) moveMessage(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_UID", "Bad Request", "invalid message uid"))
		return
	}
	var req struct {
		TargetFolder string `json:"target_folder" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyNotifyOnly) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	if err := h.deps.Mail.MoveMessage(c.Request.Context(), mailboxID, uid, req.TargetFolder); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) summarizeMessage(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_UID", "Bad Request", "invalid message uid"))
		return
	}
	var req PluginSummarizeRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
			return
		}
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "ai:summarize", ContentPolicySummary) {
		return
	}
	if h.deps.AI == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "AI_UNAVAILABLE", "Service Unavailable", "ai summarizer unavailable"))
		return
	}
	res, err := h.deps.AI.SummarizeMessage(c.Request.Context(), mailboxID, uid, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *pluginHostHandler) attachmentLinks(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	var req PluginAttachmentLinksRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyFullBody) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	links, err := h.deps.Mail.CreateAttachmentLinks(c.Request.Context(), mailboxID, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"attachments": links})
}

func (h *pluginHostHandler) sendMessage(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	var req PluginSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:send", ContentPolicyAllowSend) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	res, err := h.deps.Mail.SendMessage(c.Request.Context(), mailboxID, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, res)
}

func (h *pluginHostHandler) respondApproval(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if !slices.Contains(ident.ApprovedScopes, "auth:challenge:respond") {
		problem.Write(c, problem.Forbidden("SCOPE_DENIED", "Forbidden", "plugin lacks approved scope: auth:challenge:respond"))
		return
	}
	challengeID := strings.TrimSpace(c.Param("challenge_id"))
	if challengeID == "" {
		problem.Write(c, problem.BadRequest("INVALID_CHALLENGE_ID", "Bad Request", "missing challenge_id"))
		return
	}
	var req PluginApprovalRespondRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	if h.deps.Approvals == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "APPROVALS_UNAVAILABLE", "Service Unavailable", "approval responder unavailable"))
		return
	}
	res, err := h.deps.Approvals.RespondChallenge(c.Request.Context(), ident.PluginID, challengeID, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *pluginHostHandler) getOpsStatus(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if !slices.Contains(ident.ApprovedScopes, "ops:read") {
		problem.Write(c, problem.Forbidden("SCOPE_DENIED", "Forbidden", "plugin lacks approved scope: ops:read"))
		return
	}
	if h.deps.Ops == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "OPS_UNAVAILABLE", "Service Unavailable", "ops reader unavailable"))
		return
	}
	status, err := h.deps.Ops.GetOpsStatus(c.Request.Context())
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}

func (h *pluginHostHandler) listAlerts(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if !slices.Contains(ident.ApprovedScopes, "alerts:read") {
		problem.Write(c, problem.Forbidden("SCOPE_DENIED", "Forbidden", "plugin lacks approved scope: alerts:read"))
		return
	}
	if h.deps.Ops == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "OPS_UNAVAILABLE", "Service Unavailable", "ops reader unavailable"))
		return
	}
	limit := parseIntDefault(c.Query("limit"), 20)
	alerts, err := h.deps.Ops.ListAlerts(c.Request.Context(), limit)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"alerts": alerts})
}

func (h *pluginHostHandler) listKV(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	entries, err := h.deps.Store.ListKV(c.Request.Context(), ident.PluginID, strings.TrimSpace(c.Query("prefix")))
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"entries": entries})
}

func (h *pluginHostHandler) getKV(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		problem.Write(c, problem.BadRequest("INVALID_KEY", "Bad Request", "missing kv key"))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	entry, err := h.deps.Store.GetKV(c.Request.Context(), ident.PluginID, key)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"found":      true,
		"key":        entry.Key,
		"value_b64":  entry.ValueB64,
		"expires_at": entry.ExpiresAt,
	})
}

func (h *pluginHostHandler) putKV(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		problem.Write(c, problem.BadRequest("INVALID_KEY", "Bad Request", "missing kv key"))
		return
	}
	var req struct {
		ValueB64   string `json:"value_b64" binding:"required"`
		TTLSeconds *int64 `json:"ttl_seconds,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}
	raw, err := base64.StdEncoding.DecodeString(req.ValueB64)
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_BASE64", "Bad Request", "value_b64 must be valid base64"))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	if err := h.deps.Store.PutKV(c.Request.Context(), ident.PluginID, key, raw, req.TTLSeconds); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) deleteKV(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		problem.Write(c, problem.BadRequest("INVALID_KEY", "Bad Request", "missing kv key"))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	if err := h.deps.Store.DeleteKV(c.Request.Context(), ident.PluginID, key); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) ackEvent(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	deliveryID := strings.TrimSpace(c.Param("delivery_id"))
	if deliveryID == "" {
		problem.Write(c, problem.BadRequest("INVALID_DELIVERY_ID", "Bad Request", "missing delivery_id"))
		return
	}
	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}
	if err := h.deps.Store.AckEventDelivery(c.Request.Context(), ident.PluginID, deliveryID); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func writePluginStoreError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrPluginUnauthorized):
		problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", err.Error()))
	case errors.Is(err, ErrPluginDelegationMissing), errors.Is(err, ErrPluginChallengeOwner):
		problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", err.Error()))
	case errors.Is(err, ErrPluginNotFound):
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", err.Error()))
	case errors.Is(err, ErrPluginInvalidToken), errors.Is(err, ErrPluginChallengeExpired):
		problem.Write(c, problem.BadRequest("INVALID_TOKEN", "Bad Request", err.Error()))
	case errors.Is(err, ErrPluginConflict):
		problem.Write(c, problem.Conflict("CONFLICT", "Conflict", err.Error()))
	default:
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
	}
}

func parsePositiveInt64(raw string) (int64, error) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v <= 0 {
		return 0, errors.New("must be positive integer")
	}
	return v, nil
}

func parseIntDefault(raw string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < 0 {
		return def
	}
	return v
}
