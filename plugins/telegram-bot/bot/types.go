package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// FlexString unmarshals JSON strings, JSON numbers, or null into a string.
// This keeps the Telegram bot client compatible whether urmaild encodes IDs as
// JSON strings ("1") or integers (1).
type FlexString string

// UnmarshalJSON accepts a JSON string, number, or null.
func (s *FlexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = ""
		return nil
	}
	if trimmed[0] == '"' {
		var str string
		if err := json.Unmarshal(trimmed, &str); err != nil {
			return err
		}
		*s = FlexString(str)
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return err
	}
	*s = FlexString(num.String())
	return nil
}

// ContentPolicy controls how much email content may leave urMail for Telegram.
type ContentPolicy string

const (
	// PolicyNotifyOnly sends only metadata (fail-closed default).
	PolicyNotifyOnly ContentPolicy = "notify_only"
	// PolicySummary allows AI summaries in addition to metadata.
	PolicySummary ContentPolicy = "summary"
	// PolicyFullBody allows full email body viewing in addition to summaries.
	PolicyFullBody ContentPolicy = "full_body"
	// PolicyAllowSend allows full viewing plus replying and composing emails.
	PolicyAllowSend ContentPolicy = "allow_send"
)

// Effective normalizes unknown or empty policies to PolicyNotifyOnly (fail-closed).
func (p ContentPolicy) Effective() ContentPolicy {
	switch p {
	case PolicyNotifyOnly, PolicySummary, PolicyFullBody, PolicyAllowSend:
		return p
	default:
		return PolicyNotifyOnly
	}
}

// AllowsSummary reports whether AI summaries may be sent to Telegram.
func (p ContentPolicy) AllowsSummary() bool {
	switch p.Effective() {
	case PolicySummary, PolicyFullBody, PolicyAllowSend:
		return true
	default:
		return false
	}
}

// AllowsFullBody reports whether full message bodies may be sent to Telegram.
func (p ContentPolicy) AllowsFullBody() bool {
	switch p.Effective() {
	case PolicyFullBody, PolicyAllowSend:
		return true
	default:
		return false
	}
}

// AllowsSend reports whether users may reply or compose emails from Telegram.
func (p ContentPolicy) AllowsSend() bool {
	return p.Effective() == PolicyAllowSend
}

// Event type constants subscribed by the plugin manifest.
const (
	EventMessageReceived        = "message.received.v1"
	EventAuthLoginFailedAnomaly = "auth.login_failed_anomaly.v1"
	EventAuthLoginChallenge     = "auth.login_challenge.v1"
	EventDomainDNSError         = "domain.dns_error.v1"
	EventQuotaWarning           = "quota.warning.v1"
	EventBounceRateHigh         = "bounce_rate.high.v1"
	EventBackupFailed           = "backup.failed.v1"
)

// Runtime mode constants.
const (
	ModeWebhook = "webhook"
	ModePolling = "polling"
)

var (
	ErrNotBound        = errors.New("telegram-bot: mailbox not bound")
	ErrPolicyDenied    = errors.New("telegram-bot: blocked by tenant content policy")
	ErrUnauthorizedOps = errors.New("telegram-bot: unauthorized ops query")
	ErrInvalidConfig   = errors.New("telegram-bot: invalid configuration")
	ErrQuotaExceeded   = errors.New("telegram-bot: ai quota exceeded")
)

// RuntimeConfig holds the platform-wide Telegram Bot configuration fetched from urmaild.
type RuntimeConfig struct {
	Configured    bool    `json:"configured"`
	BotToken      string  `json:"bot_token"`
	BotUsername   string  `json:"bot_username,omitempty"`
	Mode          string  `json:"mode"` // "webhook" or "polling"
	WebhookURL    string  `json:"webhook_url,omitempty"`
	WebhookSecret string  `json:"webhook_secret,omitempty"`
	APIBaseURL    string  `json:"api_base_url,omitempty"`
	MiniAppURL    string  `json:"mini_app_url,omitempty"`
	OpsChatIDs    []int64 `json:"ops_chat_ids,omitempty"`
}

// NotificationFilter restricts which incoming emails trigger Telegram notifications.
type NotificationFilter struct {
	Senders []string `json:"senders,omitempty"`
	Folders []string `json:"folders,omitempty"`
	RuleIDs []string `json:"rule_ids,omitempty"`
}

// Matches returns true if the message attributes satisfy all non-empty filter dimensions.
func (f NotificationFilter) Matches(sender, folder string, ruleIDs []string) bool {
	if len(f.Senders) > 0 {
		s := strings.ToLower(strings.TrimSpace(sender))
		matched := false
		for _, want := range f.Senders {
			w := strings.ToLower(strings.TrimSpace(want))
			if w == "" {
				continue
			}
			if strings.HasPrefix(w, "@") {
				if strings.HasSuffix(s, w) {
					matched = true
					break
				}
			} else if s == w {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	if len(f.Folders) > 0 {
		fld := strings.ToLower(strings.TrimSpace(folder))
		matched := false
		for _, want := range f.Folders {
			if strings.ToLower(strings.TrimSpace(want)) == fld {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	if len(f.RuleIDs) > 0 {
		matched := false
		for _, want := range f.RuleIDs {
			if slices.Contains(ruleIDs, want) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	return true
}

// TenantConfig stores per-tenant plugin settings.
type TenantConfig struct {
	TenantID              FlexString         `json:"tenant_id"`
	Enabled               bool               `json:"enabled"`
	ContentPolicy         ContentPolicy      `json:"content_policy"`
	AdminChatIDs          []int64            `json:"admin_chat_ids,omitempty"`
	DefaultFilters        NotificationFilter `json:"default_filters,omitempty"`
	NotifyAnomalousLogins bool               `json:"notify_anomalous_logins"`
	NotifyTenantAlerts    bool               `json:"notify_tenant_alerts"`
}

// MailboxBinding represents a Telegram chat <-> urMail mailbox binding.
type MailboxBinding struct {
	ID                 int64              `json:"id,omitempty"`
	TenantID           FlexString         `json:"tenant_id"`
	MailboxID          int64              `json:"mailbox_id"`
	MailboxAddress     string             `json:"mailbox_address"`
	TelegramChatID     int64              `json:"telegram_chat_id"`
	TelegramUserID     int64              `json:"telegram_user_id"`
	TelegramUsername   string             `json:"telegram_username,omitempty"`
	Locale             string             `json:"locale,omitempty"`
	IsDefault          bool               `json:"is_default"`
	NotifyEnabled      bool               `json:"notify_enabled"`
	Filters            NotificationFilter `json:"filters,omitempty"`
	AutoSummaryOnMatch bool               `json:"auto_summary_on_match"`
	ContentPolicy      ContentPolicy      `json:"content_policy,omitempty"`
}

// PanelBinding represents a Telegram chat <-> urMail panel user binding.
type PanelBinding struct {
	UserID              FlexString `json:"user_id"`
	TelegramChatID      int64      `json:"telegram_chat_id"`
	TelegramUserID      int64      `json:"telegram_user_id"`
	TelegramUsername    string     `json:"telegram_username,omitempty"`
	Locale              string     `json:"locale,omitempty"`
	ReceiveOpsAlerts    bool       `json:"receive_ops_alerts"`
	ReceiveTenantAlerts bool       `json:"receive_tenant_alerts"`
}

// DispatchContext is returned by GET /dispatch-context for event delivery.
type DispatchContext struct {
	Tenant          TenantConfig     `json:"tenant"`
	MailboxBindings []MailboxBinding `json:"mailbox_bindings,omitempty"`
	PanelBindings   []PanelBinding   `json:"panel_bindings,omitempty"`
	OpsChatIDs      []int64          `json:"ops_chat_ids,omitempty"`
	MiniAppURL      string           `json:"mini_app_url,omitempty"`
}

// BindPreviewResult describes an unconsumed bind token before user confirmation.
type BindPreviewResult struct {
	Kind           string    `json:"kind"`
	TenantID       int64     `json:"tenant_id,omitempty"`
	MailboxID      int64     `json:"mailbox_id,omitempty"`
	MailboxAddress string    `json:"mailbox_address,omitempty"`
	Email          string    `json:"email,omitempty"`
	DisplayName    string    `json:"display_name,omitempty"`
	Locale         string    `json:"locale,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ChatStatus summarizes a chat's mailbox bindings, panel binding, and ops access.
type ChatStatus struct {
	Mailboxes     []MailboxBinding `json:"mailboxes"`
	HasPanel      bool             `json:"has_panel"`
	OpsAuthorized bool             `json:"ops_authorized"`
}

// InboxMessageSummary is a compact message entry returned by /mail/inbox.
type InboxMessageSummary struct {
	UID            uint32     `json:"uid"`
	UIDValidity    uint32     `json:"uid_validity,omitempty"`
	Subject        string     `json:"subject"`
	From           string     `json:"from"`
	Unread         bool       `json:"unread"`
	HasAttachments bool       `json:"has_attachments"`
	Date           *time.Time `json:"date,omitempty"`
}

// InboxPageResult is returned by POST /mail/inbox.
type InboxPageResult struct {
	MailboxID      int64                 `json:"mailbox_id"`
	MailboxAddress string                `json:"mailbox_address"`
	Folder         string                `json:"folder"`
	Total          int                   `json:"total"`
	HasMore        bool                  `json:"has_more"`
	Messages       []InboxMessageSummary `json:"messages"`
}

// BindConsumeRequest consumes a one-time Deep Link or manual bind token.
type BindConsumeRequest struct {
	Token            string `json:"token"`
	TelegramChatID   int64  `json:"telegram_chat_id"`
	TelegramUserID   int64  `json:"telegram_user_id"`
	TelegramUsername string `json:"telegram_username,omitempty"`
}

// BindConsumeResult describes the newly created binding.
type BindConsumeResult struct {
	Kind           string     `json:"kind"` // "panel" or "mailbox"
	TenantID       FlexString `json:"tenant_id,omitempty"`
	UserID         FlexString `json:"user_id,omitempty"`
	MailboxID      int64      `json:"mailbox_id,omitempty"`
	MailboxAddress string     `json:"mailbox_address,omitempty"`
	Locale         string     `json:"locale,omitempty"`
}

// UnbindRequest removes mailbox or panel bindings for a chat.
type UnbindRequest struct {
	TelegramChatID int64  `json:"telegram_chat_id"`
	Target         string `json:"target,omitempty"` // "", "all", "panel", or mailbox email
}

// UnbindResult reports what was unbound.
type UnbindResult struct {
	RemovedCount int    `json:"removed_count"`
	Locale       string `json:"locale,omitempty"`
}

// UseMailboxRequest switches the active/default mailbox for a Telegram chat.
type UseMailboxRequest struct {
	TelegramChatID int64  `json:"telegram_chat_id"`
	Email          string `json:"email,omitempty"`
	MailboxID      int64  `json:"mailbox_id,omitempty"`
}

// ChatSession represents an active conversational reply/compose session.
type ChatSession struct {
	TelegramChatID   int64      `json:"telegram_chat_id"`
	Mode             string     `json:"mode"` // "reply" or "compose"
	TenantID         FlexString `json:"tenant_id"`
	MailboxID        int64      `json:"mailbox_id"`
	ReplyFolder      string     `json:"reply_folder,omitempty"`
	ReplyUID         int64      `json:"reply_uid,omitempty"`
	ReplyUIDValidity int64      `json:"reply_uid_validity,omitempty"`
	ReplyToAddress   string     `json:"reply_to_address,omitempty"`
	ReplySubject     string     `json:"reply_subject,omitempty"`
}

// AttachmentMeta describes an email attachment without its binary content.
type AttachmentMeta struct {
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

// MailMessage represents an email fetched from urmaild.
type MailMessage struct {
	ID          string           `json:"id,omitempty"`
	TenantID    FlexString       `json:"tenant_id,omitempty"`
	MailboxID   int64            `json:"mailbox_id,omitempty"`
	Folder      string           `json:"folder"`
	UID         int64            `json:"uid,omitempty"`
	UIDValidity int64            `json:"uid_validity,omitempty"`
	From        string           `json:"from"`
	To          []string         `json:"to"`
	Subject     string           `json:"subject"`
	BodyText    string           `json:"body_text"`
	Attachments []AttachmentMeta `json:"attachments,omitempty"`
	ReceivedAt  time.Time        `json:"received_at,omitempty"`
}

// MailRef identifies a mailbox message by mailbox ID, folder, UID, and UIDValidity.
type MailRef struct {
	TelegramChatID int64  `json:"telegram_chat_id"`
	MailboxID      int64  `json:"mailbox_id"`
	Folder         string `json:"folder"`
	UID            int64  `json:"uid"`
	UIDValidity    int64  `json:"uid_validity"`
	MessageID      string `json:"message_id,omitempty"`
}

// SummarizeResult holds the AI summary and remaining quota metadata.
type SummarizeResult struct {
	Summary        string `json:"summary"`
	QuotaRemaining int    `json:"quota_remaining"`
}

// SendMailRequest represents a reply or new email sent from Telegram.
type SendMailRequest struct {
	TelegramChatID   int64    `json:"telegram_chat_id"`
	MailboxID        int64    `json:"mailbox_id,omitempty"`
	To               []string `json:"to,omitempty"`
	Subject          string   `json:"subject,omitempty"`
	Body             string   `json:"body"`
	ReplyFolder      string   `json:"reply_folder,omitempty"`
	ReplyUID         int64    `json:"reply_uid,omitempty"`
	ReplyUIDValidity int64    `json:"reply_uid_validity,omitempty"`
	InReplyToMsgID   string   `json:"in_reply_to_message_id,omitempty"`
}

// SendMailResult returns the queued/sent message identifier.
type SendMailResult struct {
	MessageID string `json:"message_id"`
}

// LoginChallengeResponse carries a user's 2FA/login confirmation decision.
type LoginChallengeResponse struct {
	ChallengeID    string `json:"challenge_id"`
	TelegramChatID int64  `json:"telegram_chat_id"`
	Approved       bool   `json:"approved"`
}

// OpsStatus summarizes platform operational health.
type OpsStatus struct {
	QueueDepth       int               `json:"queue_depth"`
	DeferredCount    int               `json:"deferred_count"`
	LastBackupStatus string            `json:"last_backup_status"`
	LastBackupAt     time.Time         `json:"last_backup_at"`
	ServiceHealth    map[string]string `json:"service_health"`
}

// WebAppInfo configures an inline button that opens a Telegram Mini App.
type WebAppInfo struct {
	URL string `json:"url"`
}

// InlineButton represents a Telegram inline keyboard button.
type InlineButton struct {
	Text         string      `json:"text"`
	CallbackData string      `json:"callback_data,omitempty"`
	WebApp       *WebAppInfo `json:"web_app,omitempty"`
}

// SendMessageRequest describes an outbound Telegram message.
type SendMessageRequest struct {
	ChatID      int64            `json:"chat_id"`
	Text        string           `json:"text"`
	ParseMode   string           `json:"parse_mode,omitempty"`
	Buttons     [][]InlineButton `json:"buttons,omitempty"`
	DisableLink bool             `json:"disable_web_page_preview,omitempty"`
}

// EditMessageRequest edits an existing Telegram message in-place.
type EditMessageRequest struct {
	ChatID      int64            `json:"chat_id"`
	MessageID   int64            `json:"message_id"`
	Text        string           `json:"text"`
	ParseMode   string           `json:"parse_mode,omitempty"`
	Buttons     [][]InlineButton `json:"buttons,omitempty"`
	DisableLink bool             `json:"disable_web_page_preview,omitempty"`
}

// BotCommand registers a command in Telegram's "/" menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// TelegramClient delivers messages, callback responses, and polls updates from Telegram Bot API.
type TelegramClient interface {
	SendMessage(ctx context.Context, botToken string, req SendMessageRequest) error
	EditMessageText(ctx context.Context, botToken string, req EditMessageRequest) error
	DeleteMessage(ctx context.Context, botToken string, chatID, messageID int64) error
	AnswerCallbackQuery(ctx context.Context, botToken string, callbackID string, text string) error
	GetUpdates(ctx context.Context, botToken string, offset int64, timeoutSec int) ([]TelegramUpdate, error)
	SetMyCommands(ctx context.Context, botToken string, languageCode string, commands []BotCommand) error
	SetChatCommands(ctx context.Context, botToken string, chatID int64, languageCode string, commands []BotCommand) error
	SetChatMenuButton(ctx context.Context, botToken string, text, webAppURL string) error
}

// BackendClient communicates with urmaild's internal Telegram plugin APIs.
type BackendClient interface {
	GetRuntimeConfig(ctx context.Context) (RuntimeConfig, error)
	GetDispatchContext(ctx context.Context, eventType, tenantID, userID string, mailboxID int64) (DispatchContext, error)
	PreviewBindToken(ctx context.Context, token string) (BindPreviewResult, error)
	CancelBindToken(ctx context.Context, token string) error
	ConsumeBindToken(ctx context.Context, req BindConsumeRequest) (BindConsumeResult, error)
	GetChatStatus(ctx context.Context, chatID int64) (ChatStatus, error)
	ListMailboxes(ctx context.Context, chatID int64) ([]MailboxBinding, error)
	UseMailbox(ctx context.Context, req UseMailboxRequest) (MailboxBinding, error)
	ToggleMailboxNotify(ctx context.Context, chatID, mailboxID int64, notifyEnabled bool) (MailboxBinding, error)
	Unbind(ctx context.Context, req UnbindRequest) (UnbindResult, error)
	GetSession(ctx context.Context, chatID int64) (*ChatSession, error)
	PutSession(ctx context.Context, sess ChatSession) error
	DeleteSession(ctx context.Context, chatID int64) error
	ListInbox(ctx context.Context, chatID, mailboxID int64, unreadOnly bool, limit, offset int) (InboxPageResult, error)
	ReadMail(ctx context.Context, ref MailRef) (MailMessage, error)
	SummarizeMail(ctx context.Context, ref MailRef) (SummarizeResult, error)
	SendMail(ctx context.Context, req SendMailRequest) (SendMailResult, error)
	MailAction(ctx context.Context, action string, ref MailRef) error
	RespondLoginChallenge(ctx context.Context, req LoginChallengeResponse) error
	GetOpsStatus(ctx context.Context, chatID int64) (OpsStatus, error)
}

// EventEnvelope is the standard urMail integration event payload.
type EventEnvelope struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	TenantID   FlexString      `json:"tenant_id"`
	UserID     FlexString      `json:"user_id,omitempty"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data"`
}

// MessageReceivedData is the payload for message.received.v1.
type MessageReceivedData struct {
	MessageID      string           `json:"message_id,omitempty"`
	MailboxID      int64            `json:"mailbox_id"`
	MailboxAddress string           `json:"mailbox_address,omitempty"`
	To             []string         `json:"to,omitempty"`
	From           string           `json:"from"`
	Subject        string           `json:"subject"`
	Folder         string           `json:"folder"`
	UID            int64            `json:"uid"`
	UIDValidity    int64            `json:"uid_validity"`
	RuleIDs        []string         `json:"rule_ids,omitempty"`
	Attachments    []AttachmentMeta `json:"attachments,omitempty"`
	ReceivedAt     time.Time        `json:"received_at,omitempty"`
}

// LoginAnomalyData is the payload for auth.login_failed_anomaly.v1.
type LoginAnomalyData struct {
	Email     string `json:"email"`
	IP        string `json:"ip"`
	Location  string `json:"location,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	Reason    string `json:"reason"`
	Attempts  int    `json:"attempts"`
}

// LoginChallengeData is the payload for auth.login_challenge.v1.
type LoginChallengeData struct {
	ChallengeID string `json:"challenge_id"`
	Token       string `json:"token,omitempty"`
	MailboxID   int64  `json:"mailbox_id,omitempty"`
	Email       string `json:"email"`
	IP          string `json:"ip"`
	Location    string `json:"location,omitempty"`
	UserAgent   string `json:"user_agent,omitempty"`
}

// DomainDNSErrorData is the payload for domain.dns_error.v1.
type DomainDNSErrorData struct {
	Domain     string `json:"domain"`
	RecordType string `json:"record_type"`
	Error      string `json:"error"`
}

// QuotaWarningData is the payload for quota.warning.v1.
type QuotaWarningData struct {
	Resource    string  `json:"resource"`
	UsedPercent float64 `json:"used_percent"`
	Detail      string  `json:"detail,omitempty"`
}

// BounceRateHighData is the payload for bounce_rate.high.v1.
type BounceRateHighData struct {
	Domain     string  `json:"domain"`
	BounceRate float64 `json:"bounce_rate"`
	Window     string  `json:"window"`
}

// BackupFailedData is the payload for backup.failed.v1.
type BackupFailedData struct {
	Target string `json:"target"`
	Error  string `json:"error"`
}

// TelegramUpdate represents a subset of the Telegram Bot API Update object.
type TelegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	Message       *TelegramMessage       `json:"message,omitempty"`
	CallbackQuery *TelegramCallbackQuery `json:"callback_query,omitempty"`
}

// TelegramMessage represents an incoming Telegram chat message.
type TelegramMessage struct {
	MessageID int64         `json:"message_id"`
	From      *TelegramUser `json:"from,omitempty"`
	Chat      TelegramChat  `json:"chat"`
	Text      string        `json:"text"`
}

// TelegramUser represents a Telegram user.
type TelegramUser struct {
	ID           int64  `json:"id"`
	Username     string `json:"username,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
}

// TelegramChat represents a Telegram chat.
type TelegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// TelegramCallbackQuery represents a Telegram inline button callback.
type TelegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    TelegramUser     `json:"from"`
	Message *TelegramMessage `json:"message,omitempty"`
	Data    string           `json:"data"`
}
