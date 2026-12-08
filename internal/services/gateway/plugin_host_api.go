package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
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

// CreateBindTokenRequest requests a short-lived bind token for a mailbox.
type CreateBindTokenRequest struct {
	MailboxID       int64    `json:"mailbox_id"`
	TTLSeconds      int      `json:"ttl_seconds,omitempty"`
	DelegatedScopes []string `json:"delegated_scopes,omitempty"`
}

// CreateBindTokenResult returns the generated one-time bind token and its expiry.
type CreateBindTokenResult struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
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
	Name        string   `json:"name"`
	Delimiter   string   `json:"delimiter,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	UnreadCount int      `json:"unread_count"`
	TotalCount  int      `json:"total_count"`
	Unread      int      `json:"unread"`
	Unseen      int      `json:"unseen"`
	Total       int      `json:"total"`
	Messages    int      `json:"messages"`
}

// PluginListMessagesOpts configures GET /mailboxes/:id/messages.
type PluginListMessagesOpts struct {
	Folder      string
	Limit       int
	Offset      int
	Query       string
	UnreadOnly  bool
	StarredOnly bool
}

// PluginGetMessageOpts configures GET /mailboxes/:id/messages/:uid.
type PluginGetMessageOpts struct {
	Folder     string
	LoadImages string
	MarkSeen   string
	Theme      string
}

// PluginMailListResult contains a paginated list of message summaries.
type PluginMailListResult struct {
	MailboxID      int64                      `json:"mailbox_id,omitempty"`
	MailboxAddress string                     `json:"mailbox_address,omitempty"`
	Folder         string                     `json:"folder,omitempty"`
	Total          int                        `json:"total"`
	HasMore        bool                       `json:"has_more"`
	Messages       []PluginMailMessageSummary `json:"messages"`
}

// PluginMailMessageSummary contains metadata-only message fields.
type PluginMailMessageSummary struct {
	MailboxID      int64      `json:"mailbox_id,omitempty"`
	MailboxAddress string     `json:"mailbox_address,omitempty"`
	UID            int64      `json:"uid"`
	UIDValidity    uint32     `json:"uid_validity,omitempty"`
	Folder         string     `json:"folder"`
	From           string     `json:"from"`
	To             []string   `json:"to,omitempty"`
	Subject        string     `json:"subject"`
	Snippet        string     `json:"snippet,omitempty"`
	Seen           bool       `json:"seen"`
	Unread         bool       `json:"unread"`
	Flagged        bool       `json:"flagged"`
	HasAttachments bool       `json:"has_attachments"`
	ReceivedAt     time.Time  `json:"received_at"`
	Date           *time.Time `json:"date,omitempty"`
}

// PluginMailAddress represents a structured email address.
type PluginMailAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// PluginMailMessageDetail contains full message details including body and attachments.
type PluginMailMessageDetail struct {
	PluginMailMessageSummary
	TenantID           int64                  `json:"tenant_id,omitempty"`
	FromAddresses      []PluginMailAddress    `json:"from_addresses,omitempty"`
	ToAddresses        []PluginMailAddress    `json:"to_addresses,omitempty"`
	CcAddresses        []PluginMailAddress    `json:"cc_addresses,omitempty"`
	ReplyToAddresses   []PluginMailAddress    `json:"reply_to_addresses,omitempty"`
	MessageID          string                 `json:"message_id,omitempty"`
	TextBody           string                 `json:"text_body,omitempty"`
	HTMLBody           string                 `json:"html_body,omitempty"`
	SanitizedHTML      string                 `json:"sanitized_html,omitempty"`
	HasRemoteImages    bool                   `json:"has_remote_images,omitempty"`
	RemoteImagesLoaded bool                   `json:"remote_images_loaded,omitempty"`
	Attachments        []PluginAttachmentMeta `json:"attachments,omitempty"`
}

// PluginAttachmentData holds base64-encoded attachment bytes.
type PluginAttachmentData struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	DataB64     string `json:"data_b64"`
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

// PluginSendAttachment describes an outbound email attachment.
type PluginSendAttachment struct {
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	ContentBase64 string `json:"content_base64"`
}

// PluginSendRequest sends an email on behalf of a delegated mailbox.
type PluginSendRequest struct {
	To          []string               `json:"to" binding:"required,min=1"`
	Cc          []string               `json:"cc,omitempty"`
	Bcc         []string               `json:"bcc,omitempty"`
	Subject     string                 `json:"subject"`
	Body        string                 `json:"body,omitempty"`
	TextBody    string                 `json:"text_body,omitempty"`
	HTMLBody    string                 `json:"html_body,omitempty"`
	InReplyTo   string                 `json:"in_reply_to,omitempty"`
	References  string                 `json:"references,omitempty"`
	Attachments []PluginSendAttachment `json:"attachments,omitempty"`
}

// PluginSendResult reports the queued message identifier.
type PluginSendResult struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
}

// PluginSummarizeRequest requests an AI summary of a message.
type PluginSummarizeRequest struct {
	Folder   string `json:"folder,omitempty"`
	Language string `json:"language,omitempty"`
	MaxWords int    `json:"max_words,omitempty"`
}

// PluginSummarizeResult contains the generated AI summary.
type PluginSummarizeResult struct {
	Summary     string `json:"summary"`
	SummaryText string `json:"summary_text,omitempty"`
	Language    string `json:"language,omitempty"`
	Model       string `json:"model,omitempty"`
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
	CreateBindToken(ctx context.Context, pluginID string, req CreateBindTokenRequest) (CreateBindTokenResult, error)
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
	ListMessages(ctx context.Context, mailboxID int64, opts PluginListMessagesOpts) (PluginMailListResult, error)
	GetMessage(ctx context.Context, mailboxID, uid int64, opts PluginGetMessageOpts) (PluginMailMessageDetail, error)
	ApplyMessageActions(ctx context.Context, mailboxID int64, folder string, uids []int64, actions []string) error
	MoveMessage(ctx context.Context, mailboxID, uid int64, folder, targetFolder string) error
	CreateAttachmentLinks(ctx context.Context, mailboxID int64, req PluginAttachmentLinksRequest) ([]PluginAttachmentLink, error)
	GetAttachment(ctx context.Context, mailboxID, uid int64, folder, partID string) (PluginAttachmentData, error)
	GetMailboxPreferences(ctx context.Context, mailboxID int64) (map[string]any, error)
	UpdateMailboxPreferences(ctx context.Context, mailboxID int64, patch map[string]any) (map[string]any, error)
	ListContacts(ctx context.Context, mailboxID int64, q string, limit int) ([]map[string]any, error)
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

// PluginCapabilityResolver resolves active capability providers for plugin-to-plugin calls.
type PluginCapabilityResolver interface {
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error)
}

// PluginWorkspaceGovernanceStore is an optional store (provided via PluginHostDeps.Governance
// or implemented by PluginHostDeps.Store) that checks per-mailbox visibility policies
// and mailbox_plugin_grants consent records.
type PluginWorkspaceGovernanceStore interface {
	IsPluginVisibleToMailbox(ctx context.Context, pluginID string, mailboxID int64) (bool, error)
	GetMailboxPluginGrant(ctx context.Context, pluginID string, mailboxID int64) (plugin.MailboxPluginGrant, bool, error)
	GetPluginAccountLinkingPolicy(ctx context.Context, pluginID string) (accountLinking bool, delegatedScopes []string, err error)
}

// PluginHostDeps bundles all dependencies required by /api/plugin/v1.
type PluginHostDeps struct {
	Authenticator        PluginTokenAuthenticator
	Store                PluginHostStore
	Governance           PluginWorkspaceGovernanceStore
	Mail                 PluginMailProxy
	AI                   PluginAISummarizer
	Approvals            PluginApprovalResponder
	Ops                  PluginOpsReader
	Capabilities         PluginCapabilityResolver
	PluginHostBaseURL    string
	PluginInternalSecret string
	HTTPClient           *http.Client
	SiteBaseURL          string
	PrimaryDomain        string
	MyHostname           string
}

// RegisterPluginHostRoutes mounts all /api/plugin/v1 endpoints onto rg.
func RegisterPluginHostRoutes(rg *gin.RouterGroup, deps PluginHostDeps) {
	if rg == nil {
		return
	}
	h := &pluginHostHandler{deps: deps}
	rg.Use(h.authMiddleware())

	rg.GET("/self/config", h.getSelfConfig)
	rg.GET("/self/site", h.getSelfSite)
	rg.Any("/capabilities/:capability/*path", h.callCapability)

	rg.POST("/bind-tokens", h.createBindToken)
	rg.POST("/bind-tokens/preview", h.previewBindToken)
	rg.POST("/bind-tokens/consume", h.consumeBindToken)
	rg.POST("/bind-tokens/cancel", h.cancelBindToken)

	rg.GET("/links", h.listLinks)
	rg.PATCH("/links/:id", h.patchLink)
	rg.DELETE("/links/:id", h.deleteLink)

	rg.GET("/mailboxes/:id/folders", h.listFolders)
	rg.GET("/mailboxes/:id/messages", h.listMessages)
	rg.GET("/mailboxes/:id/messages/:uid", h.getMessage)
	rg.POST("/mailboxes/:id/messages/actions", h.batchMessageActions)
	rg.POST("/mailboxes/:id/messages/:uid/actions", h.messageActions)
	rg.POST("/mailboxes/:id/messages/:uid/move", h.moveMessage)
	rg.POST("/mailboxes/:id/messages/:uid/summarize", h.summarizeMessage)
	rg.GET("/mailboxes/:id/messages/:uid/attachments/:part_id", h.getAttachment)
	rg.POST("/mailboxes/:id/attachments/links", h.attachmentLinks)
	rg.GET("/mailboxes/:id/preferences", h.getMailboxPreferences)
	rg.PATCH("/mailboxes/:id/preferences", h.updateMailboxPreferences)
	rg.GET("/mailboxes/:id/contacts", h.listContacts)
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

func (h *pluginHostHandler) getSelfSite(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"base_url":       h.deps.SiteBaseURL,
		"primary_domain": h.deps.PrimaryDomain,
		"my_hostname":    h.deps.MyHostname,
	})
}

func (h *pluginHostHandler) callCapability(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	capability := strings.TrimSpace(c.Param("capability"))
	if capability == "" {
		problem.Write(c, problem.BadRequest("INVALID_CAPABILITY", "Bad Request", "capability is required"))
		return
	}

	requiredScope := "capability:" + capability
	hasScope := slices.Contains(ident.ApprovedScopes, requiredScope)
	if !hasScope && capability == "ai.assistant@1" && slices.Contains(ident.ApprovedScopes, "ai:summarize") {
		hasScope = true
	}
	if !hasScope {
		problem.Write(c, problem.Forbidden("INSUFFICIENT_SCOPE", "Forbidden", "missing required scope "+requiredScope))
		return
	}

	if h.deps.Capabilities == nil {
		problem.Write(c, problem.NotFound("CAPABILITY_UNAVAILABLE", "Not Found", "capability resolver unavailable"))
		return
	}

	var domainID int64
	if rawDom := strings.TrimSpace(c.Query("domain_id")); rawDom != "" {
		parsed, err := strconv.ParseInt(rawDom, 10, 64)
		if err != nil || parsed < 0 {
			problem.Write(c, problem.BadRequest("INVALID_DOMAIN_ID", "Bad Request", "invalid domain_id"))
			return
		}
		domainID = parsed
	}

	providers, err := h.deps.Capabilities.ListCapabilityProviders(c.Request.Context(), capability, domainID)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	var target *plugin.CapabilityProviderRecord
	for i := range providers {
		prov := &providers[i]
		if !prov.Enabled {
			continue
		}
		if prov.IsDefault {
			target = prov
			break
		}
		if target == nil {
			target = prov
		}
	}
	if target == nil {
		problem.Write(c, problem.NotFound("CAPABILITY_UNAVAILABLE", "Not Found", "no enabled provider for capability"))
		return
	}

	subPath := strings.TrimSpace(c.Param("path"))
	if subPath == "" {
		subPath = "/"
	} else if !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}

	var body []byte
	if c.Request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (8<<20)+1))
		if err != nil {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST_BODY", "Bad Request", err.Error()))
			return
		}
		if int64(len(raw)) > 8<<20 {
			problem.Write(c, problem.New(http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE", "Payload Too Large", "request body exceeds 8 MiB"))
			return
		}
		body = raw
	}

	headers := map[string]string{
		"X-Urmail-Caller-Plugin": ident.PluginID,
	}
	if ct := strings.TrimSpace(c.GetHeader("Content-Type")); ct != "" {
		headers["Content-Type"] = ct
	}
	if acc := strings.TrimSpace(c.GetHeader("Accept")); acc != "" {
		headers["Accept"] = acc
	}

	var bodyB64 string
	if len(body) > 0 {
		bodyB64 = base64.StdEncoding.EncodeToString(body)
	}
	callReq := plugingo.HTTPRequest{
		Method:  c.Request.Method,
		Path:    subPath,
		Query:   c.Request.URL.RawQuery,
		Headers: headers,
		BodyB64: bodyB64,
	}
	reqBytes, err := json.Marshal(callReq)
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", err.Error()))
		return
	}

	baseURL := strings.TrimRight(strings.TrimSpace(h.deps.PluginHostBaseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18082"
	}
	targetURL := baseURL + "/_internal/call/" + url.PathEscape(target.PluginID)
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(reqBytes))
	if err != nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE", "Service Unavailable", err.Error()))
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if secret := strings.TrimSpace(h.deps.PluginInternalSecret); secret != "" {
		httpReq.Header.Set("X-Internal-Secret", secret)
		httpReq.Header.Set("X-Urmail-Internal-Secret", secret)
	}
	client := h.deps.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE", "Service Unavailable", err.Error()))
		return
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE", "Bad Gateway", err.Error()))
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		problem.Write(c, problem.NotFound("PLUGIN_NOT_FOUND", "Not Found", "capability provider plugin not found"))
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE", "Service Unavailable", "plugin host error"))
		return
	}

	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(rawResp, &pluginResp); err != nil {
		problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE", "Bad Gateway", err.Error()))
		return
	}
	status := pluginResp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	contentType := "application/json"
	for k, v := range pluginResp.Headers {
		if strings.EqualFold(k, "Content-Type") && strings.TrimSpace(v) != "" {
			contentType = v
			continue
		}
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		c.Header(k, v)
	}
	var respBody []byte
	if pluginResp.BodyB64 != "" {
		respBody, err = base64.StdEncoding.DecodeString(pluginResp.BodyB64)
		if err != nil {
			problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE", "Bad Gateway", err.Error()))
			return
		}
	}
	c.Data(status, contentType, respBody)
}

func (h *pluginHostHandler) createBindToken(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	var req CreateBindTokenRequest
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
			return
		}
	}
	if req.MailboxID <= 0 {
		rawID := strings.TrimSpace(c.GetHeader("X-Urmail-Mailbox-ID"))
		if rawID == "" {
			rawID = strings.TrimSpace(c.GetHeader("X-Mailbox-ID"))
		}
		if rawID != "" {
			parsed, err := strconv.ParseInt(rawID, 10, 64)
			if err != nil || parsed <= 0 {
				problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid X-Urmail-Mailbox-ID"))
				return
			}
			req.MailboxID = parsed
		}
	}
	if req.MailboxID <= 0 {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "mailbox_id is required"))
		return
	}
	if req.TTLSeconds <= 0 {
		req.TTLSeconds = 300
	} else if req.TTLSeconds > 3600 {
		req.TTLSeconds = 3600
	}

	if h.deps.Store == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "Service Unavailable", "plugin store unavailable"))
		return
	}

	ctx := c.Request.Context()
	gov := h.deps.Governance
	if gov == nil {
		if g, ok := h.deps.Store.(PluginWorkspaceGovernanceStore); ok {
			gov = g
		}
	}
	if gov != nil {
		visible, err := gov.IsPluginVisibleToMailbox(ctx, ident.PluginID, req.MailboxID)
		if err != nil {
			writePluginStoreError(c, err)
			return
		}
		if !visible {
			problem.Write(c, problem.Forbidden("PLUGIN_NOT_VISIBLE", "Forbidden", "plugin is not visible to mailbox"))
			return
		}
		accountLinking, delegatedScopes, err := gov.GetPluginAccountLinkingPolicy(ctx, ident.PluginID)
		if err != nil {
			writePluginStoreError(c, err)
			return
		}
		if !accountLinking {
			problem.Write(c, problem.BadRequest("PLUGIN_ACCOUNT_LINKING_UNSUPPORTED", "Bad Request", "plugin does not support account linking"))
			return
		}
		grant, hasGrant, err := gov.GetMailboxPluginGrant(ctx, ident.PluginID, req.MailboxID)
		if err != nil {
			writePluginStoreError(c, err)
			return
		}
		if hasGrant && grant.RevokedAt != nil {
			problem.Write(c, problem.Forbidden("PLUGIN_CONSENT_REVOKED", "Forbidden", "mailbox plugin consent has been revoked"))
			return
		}
		if len(req.DelegatedScopes) == 0 {
			req.DelegatedScopes = slices.Clone(delegatedScopes)
		} else {
			filtered := make([]string, 0, len(req.DelegatedScopes))
			for _, s := range req.DelegatedScopes {
				s = strings.TrimSpace(s)
				if s != "" && slices.Contains(delegatedScopes, s) && !slices.Contains(filtered, s) {
					filtered = append(filtered, s)
				}
			}
			req.DelegatedScopes = filtered
		}
	}

	res, err := h.deps.Store.CreateBindToken(ctx, ident.PluginID, req)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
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

// authorizeMailboxOperation enforces the governance & scope intersection:
// visibility + (approved_scopes ∩ mailbox_plugin_grants.granted_scopes [∩ plugin_account_links.delegated_scopes] ∩ content_policy).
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

	ctx := c.Request.Context()
	gov := h.deps.Governance
	if gov == nil {
		if g, ok := h.deps.Store.(PluginWorkspaceGovernanceStore); ok {
			gov = g
		}
	}

	if gov != nil {
		visible, err := gov.IsPluginVisibleToMailbox(ctx, ident.PluginID, mailboxID)
		if err != nil {
			writePluginStoreError(c, err)
			return false
		}
		if !visible {
			problem.Write(c, problem.Forbidden("PLUGIN_NOT_VISIBLE", "Forbidden", "plugin is not visible to mailbox"))
			return false
		}

		accountLinking, delegatedScopes, err := gov.GetPluginAccountLinkingPolicy(ctx, ident.PluginID)
		if err != nil {
			writePluginStoreError(c, err)
			return false
		}

		grant, hasGrant, err := gov.GetMailboxPluginGrant(ctx, ident.PluginID, mailboxID)
		if err != nil {
			writePluginStoreError(c, err)
			return false
		}
		if hasGrant && grant.RevokedAt != nil {
			problem.Write(c, problem.Forbidden("PLUGIN_CONSENT_REVOKED", "Forbidden", "mailbox plugin consent has been revoked"))
			return false
		}

		if accountLinking {
			link, linkErr := h.deps.Store.GetActiveMailboxLink(ctx, ident.PluginID, mailboxID)
			if linkErr != nil {
				if errors.Is(linkErr, ErrPluginDelegationMissing) || errors.Is(linkErr, ErrPluginNotFound) {
					problem.Write(c, problem.Forbidden("DELEGATION_REQUIRED", "Forbidden", "no active mailbox delegation for plugin"))
					return false
				}
				writePluginStoreError(c, linkErr)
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
			// Backward-compatible rule: if a legacy plugin_account_links row exists and NO
			// mailbox_plugin_grants row exists yet, allow; otherwise enforce granted_scopes.
			if hasGrant {
				if !grant.AddedToWorkspace {
					problem.Write(c, problem.Forbidden("PLUGIN_CONSENT_REQUIRED", "Forbidden", "mailbox plugin consent required"))
					return false
				}
				if !slices.Contains(grant.GrantedScopes, requiredScope) {
					problem.Write(c, problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not grant scope: "+requiredScope))
					return false
				}
			}
			return h.checkContentPolicy(c, ident.PluginID, link.ContentPolicy, minPolicy)
		}

		// account_linking: false
		if len(delegatedScopes) > 0 {
			if !hasGrant || !grant.AddedToWorkspace {
				problem.Write(c, problem.Forbidden("PLUGIN_CONSENT_REQUIRED", "Forbidden", "mailbox plugin consent required"))
				return false
			}
			if !slices.Contains(grant.GrantedScopes, requiredScope) {
				problem.Write(c, problem.Forbidden("DELEGATED_SCOPE_DENIED", "Forbidden", "user did not grant scope: "+requiredScope))
				return false
			}
		}
		return h.checkContentPolicy(c, ident.PluginID, "", minPolicy)
	}

	// Fallback when governance store is not configured: check plugin_account_links + content_policy.
	link, err := h.deps.Store.GetActiveMailboxLink(ctx, ident.PluginID, mailboxID)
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

	return h.checkContentPolicy(c, ident.PluginID, link.ContentPolicy, minPolicy)
}

func (h *pluginHostHandler) checkContentPolicy(c *gin.Context, pluginID, linkPolicy, minPolicy string) bool {
	effectivePolicy := linkPolicy
	if cfg, cfgErr := h.deps.Store.GetPluginConfig(c.Request.Context(), pluginID); cfgErr == nil {
		effectivePolicy = stricterContentPolicy(cfg.ContentPolicy, linkPolicy)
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
		Folder:      strings.TrimSpace(c.DefaultQuery("folder", "INBOX")),
		Limit:       parseIntDefault(c.Query("limit"), 25),
		Offset:      parseIntDefault(c.Query("offset"), 0),
		Query:       strings.TrimSpace(c.Query("q")),
		UnreadOnly:  c.Query("unread_only") == "true" || c.Query("unread_only") == "1",
		StarredOnly: c.Query("starred_only") == "true" || c.Query("starred_only") == "1",
	}
	res, err := h.deps.Mail.ListMessages(c.Request.Context(), mailboxID, opts)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	if res.Messages == nil {
		res.Messages = []PluginMailMessageSummary{}
	}
	c.JSON(http.StatusOK, res)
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
	opts := PluginGetMessageOpts{
		Folder:     strings.TrimSpace(c.DefaultQuery("folder", "INBOX")),
		LoadImages: strings.TrimSpace(c.Query("load_images")),
		MarkSeen:   strings.TrimSpace(c.Query("mark_seen")),
		Theme:      strings.TrimSpace(c.Query("theme")),
	}
	msg, err := h.deps.Mail.GetMessage(c.Request.Context(), mailboxID, uid, opts)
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
		Folder  string   `json:"folder"`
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
	if err := h.deps.Mail.ApplyMessageActions(c.Request.Context(), mailboxID, req.Folder, []int64{uid}, req.Actions); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *pluginHostHandler) batchMessageActions(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	var req struct {
		Folder  string   `json:"folder"`
		UIDs    []int64  `json:"uids" binding:"required,min=1"`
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
	if err := h.deps.Mail.ApplyMessageActions(c.Request.Context(), mailboxID, req.Folder, req.UIDs, req.Actions); err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "count": len(req.UIDs)})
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
		Folder       string `json:"folder"`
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
	if err := h.deps.Mail.MoveMessage(c.Request.Context(), mailboxID, uid, req.Folder, req.TargetFolder); err != nil {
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
	if strings.TrimSpace(req.Folder) == "" {
		req.Folder = strings.TrimSpace(c.Query("folder"))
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

func (h *pluginHostHandler) getAttachment(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	uid, err := parsePositiveInt64(c.Param("uid"))
	partID := strings.TrimSpace(c.Param("part_id"))
	if err != nil || partID == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "invalid uid or part_id"))
		return
	}
	if !h.authorizeMailboxOperation(c, ident, mailboxID, "mail:read", ContentPolicyFullBody) {
		return
	}
	if h.deps.Mail == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "MAIL_PROXY_UNAVAILABLE", "Service Unavailable", "mail proxy unavailable"))
		return
	}
	att, err := h.deps.Mail.GetAttachment(c.Request.Context(), mailboxID, uid, c.DefaultQuery("folder", "INBOX"), partID)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, att)
}

func (h *pluginHostHandler) getMailboxPreferences(c *gin.Context) {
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
	prefs, err := h.deps.Mail.GetMailboxPreferences(c.Request.Context(), mailboxID)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, prefs)
}

func (h *pluginHostHandler) updateMailboxPreferences(c *gin.Context) {
	ident, _ := pluginIdentityFromContext(c)
	mailboxID, err := parsePositiveInt64(c.Param("id"))
	if err != nil {
		problem.Write(c, problem.BadRequest("INVALID_MAILBOX_ID", "Bad Request", "invalid mailbox id"))
		return
	}
	var patch map[string]any
	if err := c.ShouldBindJSON(&patch); err != nil {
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
	prefs, err := h.deps.Mail.UpdateMailboxPreferences(c.Request.Context(), mailboxID, patch)
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, prefs)
}

func (h *pluginHostHandler) listContacts(c *gin.Context) {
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
	contacts, err := h.deps.Mail.ListContacts(c.Request.Context(), mailboxID, c.Query("q"), parseIntDefault(c.Query("limit"), 20))
	if err != nil {
		writePluginStoreError(c, err)
		return
	}
	if contacts == nil {
		contacts = []map[string]any{}
	}
	c.JSON(http.StatusOK, gin.H{"contacts": contacts})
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
