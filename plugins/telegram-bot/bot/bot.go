// Package bot implements the official out-of-container urMail.cn Telegram Bot plugin.
//
// It supports platform-default and tenant white-label bot token routing,
// OAuth 2.1 personal mailbox binding, strict tenant content delivery policies
// (defaulting fail-closed to notify_only), and all 7 core capabilities:
//  1. New email notifications with sender/folder/rule filters
//  2. Email viewing & AI summaries (routed to ai service with quota accounting)
//  3. Reply & compose/send email
//  4. Quick actions (mark read, archive, report spam, star)
//  5. Login confirmation / 2FA approval & anomalous login alerts
//  6. Tenant admin alerts (DNS errors, quota warnings, bounce rate spikes)
//  7. Platform ops alerts & quick status queries (queue, backup, service health)
package bot

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ContentPolicy controls how much email content may leave urMail for Telegram.
type ContentPolicy string

const (
	// PolicyNotifyOnly sends only sender and subject (fail-closed default).
	PolicyNotifyOnly ContentPolicy = "notify_only"
	// PolicySummary allows AI summaries in addition to sender and subject.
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
	EventMessageReceived         = "message.received.v1"
	EventAuthLoginFailedAnomaly  = "auth.login_failed_anomaly.v1"
	EventAuthLoginChallenge      = "auth.login_challenge.v1"
	EventDomainDNSError          = "domain.dns_error.v1"
	EventQuotaWarning            = "quota.warning.v1"
	EventBounceRateHigh          = "bounce_rate.high.v1"
	EventBackupFailed            = "backup.failed.v1"
)

var (
	ErrNotBound        = errors.New("telegram-bot: mailbox not bound")
	ErrTokenExpired    = errors.New("telegram-bot: oauth token expired")
	ErrPolicyDenied    = errors.New("telegram-bot: blocked by tenant content policy")
	ErrUnauthorizedOps = errors.New("telegram-bot: unauthorized ops query")
	ErrInvalidConfig   = errors.New("telegram-bot: invalid configuration")
	ErrQuotaExceeded   = errors.New("telegram-bot: ai quota exceeded")
)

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
	TenantID              string             `json:"tenant_id"`
	Enabled               bool               `json:"enabled"`
	ContentPolicy         ContentPolicy      `json:"content_policy"`
	WhiteLabelBotToken    string             `json:"white_label_bot_token,omitempty"`
	WhiteLabelBotUsername string             `json:"white_label_bot_username,omitempty"`
	WebhookSecret         string             `json:"webhook_secret,omitempty"`
	AdminChatIDs          []int64            `json:"admin_chat_ids,omitempty"`
	DefaultFilters        NotificationFilter `json:"default_filters,omitempty"`
	NotifyAnomalousLogins bool               `json:"notify_anomalous_logins"`
	NotifyTenantAlerts    bool               `json:"notify_tenant_alerts"`
}

// TenantConfigStore resolves tenant-level plugin configuration.
type TenantConfigStore interface {
	GetTenantConfig(ctx context.Context, tenantID string) (TenantConfig, error)
}

// UserPreferences stores per-user notification settings.
type UserPreferences struct {
	Enabled bool               `json:"enabled"`
	Filters NotificationFilter `json:"filters"`
}

// UserPreferencesStore resolves per-user notification preferences.
type UserPreferencesStore interface {
	GetUserPreferences(ctx context.Context, tenantID, userID string) (UserPreferences, error)
}

// OAuthToken represents a bound personal mailbox OAuth 2.1 credential.
type OAuthToken struct {
	TenantID       string    `json:"tenant_id"`
	UserID         string    `json:"user_id"`
	TelegramChatID int64     `json:"telegram_chat_id"`
	TelegramUserID int64     `json:"telegram_user_id"`
	AccessToken    string    `json:"access_token"`
	RefreshToken   string    `json:"refresh_token,omitempty"`
	Scopes         []string  `json:"scopes,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
}

// IsExpired reports whether the access token has expired at now.
func (t OAuthToken) IsExpired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)
}

// OAuthTokenStore persists Telegram-to-mailbox OAuth 2.1 bindings.
type OAuthTokenStore interface {
	GetByChatID(ctx context.Context, chatID int64) (OAuthToken, error)
	GetByUser(ctx context.Context, tenantID, userID string) (OAuthToken, error)
	Save(ctx context.Context, token OAuthToken) error
	DeleteByChatID(ctx context.Context, chatID int64) error
}

// OAuthExchanger exchanges OAuth 2.1 authorization codes and refreshes tokens.
type OAuthExchanger interface {
	ExchangeCode(ctx context.Context, tenantHint, code string, telegramChatID, telegramUserID int64) (OAuthToken, error)
	RefreshToken(ctx context.Context, token OAuthToken) (OAuthToken, error)
}

// MailMessage represents an email fetched from the mailbox service.
type MailMessage struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	UserID     string    `json:"user_id"`
	From       string    `json:"from"`
	To         []string  `json:"to"`
	Subject    string    `json:"subject"`
	Folder     string    `json:"folder"`
	BodyText   string    `json:"body_text"`
	ReceivedAt time.Time `json:"received_at"`
}

// MailReader fetches email details for a bound user.
type MailReader interface {
	GetMessage(ctx context.Context, tenantID, userID, accessToken, messageID string) (MailMessage, error)
}

// SummarizeRequest requests an AI summary routed to the ai service and counted against AI quota.
type SummarizeRequest struct {
	TenantID    string `json:"tenant_id"`
	UserID      string `json:"user_id"`
	AccessToken string `json:"access_token"`
	MessageID   string `json:"message_id"`
}

// SummarizeResult holds the AI summary and remaining quota metadata.
type SummarizeResult struct {
	Summary        string `json:"summary"`
	QuotaRemaining int    `json:"quota_remaining"`
}

// AISummarizer routes summary requests to the urMail ai service and accounts for AI quota.
type AISummarizer interface {
	SummarizeMessage(ctx context.Context, req SummarizeRequest) (SummarizeResult, error)
}

// SendMailRequest represents a reply or new email sent from Telegram.
type SendMailRequest struct {
	TenantID           string   `json:"tenant_id"`
	UserID             string   `json:"user_id"`
	AccessToken        string   `json:"access_token"`
	To                 []string `json:"to"`
	Subject            string   `json:"subject"`
	Body               string   `json:"body"`
	InReplyToMessageID string   `json:"in_reply_to_message_id,omitempty"`
}

// SendMailResult returns the queued/sent message identifier.
type SendMailResult struct {
	MessageID string `json:"message_id"`
}

// MailSender sends replies and new emails on behalf of a bound user.
type MailSender interface {
	SendMail(ctx context.Context, req SendMailRequest) (SendMailResult, error)
}

// MailActions performs quick mailbox mutations on a message.
type MailActions interface {
	MarkRead(ctx context.Context, tenantID, userID, accessToken, messageID string) error
	Archive(ctx context.Context, tenantID, userID, accessToken, messageID string) error
	ReportSpam(ctx context.Context, tenantID, userID, accessToken, messageID string) error
	Star(ctx context.Context, tenantID, userID, accessToken, messageID string) error
}

// LoginChallengeResponse carries a user's 2FA/login confirmation decision.
type LoginChallengeResponse struct {
	ChallengeID string `json:"challenge_id"`
	TenantID    string `json:"tenant_id"`
	UserID      string `json:"user_id"`
	AccessToken string `json:"access_token"`
	Approved    bool   `json:"approved"`
}

// AuthApprover submits 2FA/login challenge approvals or denials.
type AuthApprover interface {
	RespondLoginChallenge(ctx context.Context, req LoginChallengeResponse) error
}

// OpsStatus summarizes platform operational health.
type OpsStatus struct {
	QueueDepth       int               `json:"queue_depth"`
	DeferredCount    int               `json:"deferred_count"`
	LastBackupStatus string            `json:"last_backup_status"`
	LastBackupAt     time.Time         `json:"last_backup_at"`
	ServiceHealth    map[string]string `json:"service_health"`
}

// OpsReader queries platform-level queue, backup, and service health.
type OpsReader interface {
	GetStatus(ctx context.Context) (OpsStatus, error)
}

// InlineButton represents a Telegram inline keyboard button.
type InlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

// SendMessageRequest describes an outbound Telegram message.
type SendMessageRequest struct {
	ChatID      int64            `json:"chat_id"`
	Text        string           `json:"text"`
	Buttons     [][]InlineButton `json:"buttons,omitempty"`
	DisableLink bool             `json:"disable_web_page_preview,omitempty"`
}

// TelegramClient delivers messages and callback responses to Telegram Bot API.
type TelegramClient interface {
	SendMessage(ctx context.Context, botToken string, req SendMessageRequest) error
	AnswerCallbackQuery(ctx context.Context, botToken string, callbackID string, text string) error
}

// EventEnvelope is the standard urMail integration event payload.
type EventEnvelope struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	TenantID   string          `json:"tenant_id"`
	UserID     string          `json:"user_id,omitempty"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data"`
}

// MessageReceivedData is the payload for message.received.v1.
type MessageReceivedData struct {
	MessageID  string    `json:"message_id"`
	From       string    `json:"from"`
	Subject    string    `json:"subject"`
	Folder     string    `json:"folder"`
	RuleIDs    []string  `json:"rule_ids,omitempty"`
	BodyText   string    `json:"body_text,omitempty"`
	ReceivedAt time.Time `json:"received_at,omitempty"`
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
	ID       int64  `json:"id"`
	Username string `json:"username,omitempty"`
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

// Config wires dependencies and platform settings for Bot.
type Config struct {
	DefaultBotToken    string
	WebhookSecret      string
	PlatformOpsChatIDs []int64

	Telegram    TelegramClient
	Tokens      OAuthTokenStore
	OAuth       OAuthExchanger
	Tenants     TenantConfigStore
	Preferences UserPreferencesStore
	MailReader  MailReader
	AISummarize AISummarizer
	MailSender  MailSender
	MailActions MailActions
	Auth        AuthApprover
	Ops         OpsReader
	Now         func() time.Time
}

// Bot implements the urMail.cn Telegram Bot plugin runtime.
type Bot struct {
	cfg     Config
	opsSet  map[int64]struct{}
	nowFunc func() time.Time
}

// New constructs a Bot instance after validating required configuration.
func New(cfg Config) (*Bot, error) {
	if strings.TrimSpace(cfg.DefaultBotToken) == "" {
		return nil, fmt.Errorf("%w: default bot token is required", ErrInvalidConfig)
	}
	if cfg.Telegram == nil {
		return nil, fmt.Errorf("%w: telegram client is required", ErrInvalidConfig)
	}
	if cfg.Tokens == nil {
		return nil, fmt.Errorf("%w: oauth token store is required", ErrInvalidConfig)
	}
	opsSet := make(map[int64]struct{}, len(cfg.PlatformOpsChatIDs))
	for _, id := range cfg.PlatformOpsChatIDs {
		opsSet[id] = struct{}{}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Bot{
		cfg:     cfg,
		opsSet:  opsSet,
		nowFunc: nowFn,
	}, nil
}

// resolveTenant returns the tenant config, defaulting to PolicyNotifyOnly when absent.
func (b *Bot) resolveTenant(ctx context.Context, tenantID string) TenantConfig {
	if b.cfg.Tenants == nil || strings.TrimSpace(tenantID) == "" {
		return TenantConfig{
			TenantID:      tenantID,
			Enabled:       true,
			ContentPolicy: PolicyNotifyOnly,
		}
	}
	tc, err := b.cfg.Tenants.GetTenantConfig(ctx, tenantID)
	if err != nil {
		return TenantConfig{
			TenantID:      tenantID,
			Enabled:       true,
			ContentPolicy: PolicyNotifyOnly,
		}
	}
	tc.ContentPolicy = tc.ContentPolicy.Effective()
	return tc
}

// resolveBotToken selects the tenant white-label bot token if configured, else the platform default.
func (b *Bot) resolveBotToken(tc TenantConfig) (token string, isWhiteLabel bool) {
	if tok := strings.TrimSpace(tc.WhiteLabelBotToken); tok != "" {
		return tok, true
	}
	return b.cfg.DefaultBotToken, false
}

// resolveBoundToken fetches the user's OAuth token and refreshes it if expired.
func (b *Bot) resolveBoundToken(ctx context.Context, chatID int64) (OAuthToken, error) {
	tok, err := b.cfg.Tokens.GetByChatID(ctx, chatID)
	if err != nil {
		return OAuthToken{}, ErrNotBound
	}
	if tok.IsExpired(b.nowFunc()) {
		if b.cfg.OAuth == nil || strings.TrimSpace(tok.RefreshToken) == "" {
			return OAuthToken{}, ErrTokenExpired
		}
		refreshed, err := b.cfg.OAuth.RefreshToken(ctx, tok)
		if err != nil {
			return OAuthToken{}, ErrTokenExpired
		}
		if err := b.cfg.Tokens.Save(ctx, refreshed); err != nil {
			return OAuthToken{}, err
		}
		return refreshed, nil
	}
	return tok, nil
}

// HandleEvent processes an incoming urMail integration event.
func (b *Bot) HandleEvent(ctx context.Context, ev EventEnvelope) error {
	switch ev.Type {
	case EventMessageReceived:
		return b.handleMessageReceived(ctx, ev)
	case EventAuthLoginFailedAnomaly:
		return b.handleLoginAnomaly(ctx, ev)
	case EventAuthLoginChallenge:
		return b.handleLoginChallenge(ctx, ev)
	case EventDomainDNSError, EventQuotaWarning, EventBounceRateHigh:
		return b.handleTenantAdminAlert(ctx, ev)
	case EventBackupFailed:
		return b.handleBackupFailed(ctx, ev)
	default:
		return nil
	}
}

func (b *Bot) handleMessageReceived(ctx context.Context, ev EventEnvelope) error {
	var data MessageReceivedData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	tc := b.resolveTenant(ctx, ev.TenantID)
	if !tc.Enabled {
		return nil
	}

	tok, err := b.cfg.Tokens.GetByUser(ctx, ev.TenantID, ev.UserID)
	if err != nil {
		return nil // user has not bound Telegram
	}

	filter := tc.DefaultFilters
	if b.cfg.Preferences != nil {
		prefs, err := b.cfg.Preferences.GetUserPreferences(ctx, ev.TenantID, ev.UserID)
		if err == nil {
			if !prefs.Enabled {
				return nil
			}
			filter = prefs.Filters
		}
	}
	if !filter.Matches(data.From, data.Folder, data.RuleIDs) {
		return nil
	}

	policy := tc.ContentPolicy.Effective()
	var lines []string
	lines = append(lines, "New Email")
	lines = append(lines, fmt.Sprintf("From: %s", data.From))
	lines = append(lines, fmt.Sprintf("Subject: %s", data.Subject))
	if data.Folder != "" {
		lines = append(lines, fmt.Sprintf("Folder: %s", data.Folder))
	}

	if policy.AllowsSummary() && b.cfg.AISummarize != nil {
		res, err := b.cfg.AISummarize.SummarizeMessage(ctx, SummarizeRequest{
			TenantID:    ev.TenantID,
			UserID:      ev.UserID,
			AccessToken: tok.AccessToken,
			MessageID:   data.MessageID,
		})
		if err == nil && strings.TrimSpace(res.Summary) != "" {
			lines = append(lines, "")
			lines = append(lines, "AI Summary: "+res.Summary)
		} else if errors.Is(err, ErrQuotaExceeded) {
			lines = append(lines, "")
			lines = append(lines, "AI Summary: unavailable (quota exceeded)")
		}
	}

	if policy.AllowsFullBody() && strings.TrimSpace(data.BodyText) != "" {
		body := strings.TrimSpace(data.BodyText)
		if len(body) > 500 {
			body = body[:500] + "..."
		}
		lines = append(lines, "")
		lines = append(lines, body)
	}

	var buttons [][]InlineButton
	var row1 []InlineButton
	if policy.AllowsSummary() {
		row1 = append(row1, InlineButton{Text: "AI Summary", CallbackData: "summary:" + data.MessageID})
	}
	if policy.AllowsFullBody() {
		row1 = append(row1, InlineButton{Text: "Read", CallbackData: "read:" + data.MessageID})
	}
	if len(row1) > 0 {
		buttons = append(buttons, row1)
	}
	buttons = append(buttons, []InlineButton{
		{Text: "Mark Read", CallbackData: "act:read:" + data.MessageID},
		{Text: "Archive", CallbackData: "act:archive:" + data.MessageID},
		{Text: "Spam", CallbackData: "act:spam:" + data.MessageID},
		{Text: "Star", CallbackData: "act:star:" + data.MessageID},
	})

	botToken, _ := b.resolveBotToken(tc)
	return b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      tok.TelegramChatID,
		Text:        strings.Join(lines, "\n"),
		Buttons:     buttons,
		DisableLink: true,
	})
}

func (b *Bot) handleLoginAnomaly(ctx context.Context, ev EventEnvelope) error {
	var data LoginAnomalyData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	tc := b.resolveTenant(ctx, ev.TenantID)
	if !tc.Enabled {
		return nil
	}
	botToken, _ := b.resolveBotToken(tc)

	msg := fmt.Sprintf(
		"Security Alert: Anomalous Login Activity\nAccount: %s\nIP: %s\nLocation: %s\nAttempts: %d\nReason: %s",
		data.Email, data.IP, fallbackStr(data.Location, "unknown"), data.Attempts, data.Reason,
	)

	if ev.UserID != "" {
		if tok, err := b.cfg.Tokens.GetByUser(ctx, ev.TenantID, ev.UserID); err == nil {
			_ = b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
				ChatID: tok.TelegramChatID,
				Text:   msg,
			})
		}
	}
	if tc.NotifyAnomalousLogins {
		for _, adminChatID := range tc.AdminChatIDs {
			_ = b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
				ChatID: adminChatID,
				Text:   msg,
			})
		}
	}
	return nil
}

func (b *Bot) handleLoginChallenge(ctx context.Context, ev EventEnvelope) error {
	var data LoginChallengeData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	tc := b.resolveTenant(ctx, ev.TenantID)
	if !tc.Enabled {
		return nil
	}
	tok, err := b.cfg.Tokens.GetByUser(ctx, ev.TenantID, ev.UserID)
	if err != nil {
		return nil
	}
	botToken, _ := b.resolveBotToken(tc)
	text := fmt.Sprintf(
		"Login Confirmation Required\nAccount: %s\nIP: %s\nLocation: %s\nDevice: %s",
		data.Email, data.IP, fallbackStr(data.Location, "unknown"), fallbackStr(data.UserAgent, "unknown"),
	)
	return b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID: tok.TelegramChatID,
		Text:   text,
		Buttons: [][]InlineButton{
			{
				{Text: "Approve", CallbackData: "auth:approve:" + data.ChallengeID},
				{Text: "Deny", CallbackData: "auth:deny:" + data.ChallengeID},
			},
		},
	})
}

func (b *Bot) handleTenantAdminAlert(ctx context.Context, ev EventEnvelope) error {
	tc := b.resolveTenant(ctx, ev.TenantID)
	if !tc.Enabled || !tc.NotifyTenantAlerts || len(tc.AdminChatIDs) == 0 {
		return nil
	}

	var text string
	switch ev.Type {
	case EventDomainDNSError:
		var d DomainDNSErrorData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return fmt.Errorf("decode %s: %w", ev.Type, err)
		}
		text = fmt.Sprintf("Tenant Alert: DNS Error\nDomain: %s\nRecord: %s\nError: %s", d.Domain, d.RecordType, d.Error)
	case EventQuotaWarning:
		var d QuotaWarningData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return fmt.Errorf("decode %s: %w", ev.Type, err)
		}
		text = fmt.Sprintf("Tenant Alert: Quota Warning\nResource: %s\nUsage: %.1f%%\n%s", d.Resource, d.UsedPercent, d.Detail)
	case EventBounceRateHigh:
		var d BounceRateHighData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return fmt.Errorf("decode %s: %w", ev.Type, err)
		}
		text = fmt.Sprintf("Tenant Alert: High Bounce Rate\nDomain: %s\nRate: %.2f%% (%s)", d.Domain, d.BounceRate, d.Window)
	}

	botToken, _ := b.resolveBotToken(tc)
	var firstErr error
	for _, chatID := range tc.AdminChatIDs {
		if err := b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID: chatID,
			Text:   strings.TrimSpace(text),
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Bot) handleBackupFailed(ctx context.Context, ev EventEnvelope) error {
	var data BackupFailedData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	text := fmt.Sprintf("Platform Ops Alert: Backup Failed\nTarget: %s\nError: %s", data.Target, data.Error)
	var firstErr error
	for _, chatID := range b.cfg.PlatformOpsChatIDs {
		if err := b.cfg.Telegram.SendMessage(ctx, b.cfg.DefaultBotToken, SendMessageRequest{
			ChatID: chatID,
			Text:   text,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// HandleUpdate processes an incoming Telegram update routed through botKey ("default" or tenantID).
func (b *Bot) HandleUpdate(ctx context.Context, botKey string, upd TelegramUpdate) error {
	if upd.CallbackQuery != nil {
		return b.handleCallback(ctx, botKey, upd.CallbackQuery)
	}
	if upd.Message != nil {
		return b.handleCommand(ctx, botKey, upd.Message)
	}
	return nil
}

func (b *Bot) resolveReplyToken(ctx context.Context, botKey, boundTenantID string) string {
	if botKey != "" && botKey != "default" {
		tc := b.resolveTenant(ctx, botKey)
		tok, _ := b.resolveBotToken(tc)
		return tok
	}
	if boundTenantID != "" {
		tc := b.resolveTenant(ctx, boundTenantID)
		tok, _ := b.resolveBotToken(tc)
		return tok
	}
	return b.cfg.DefaultBotToken
}

func (b *Bot) reply(ctx context.Context, botToken string, chatID int64, text string) error {
	return b.cfg.Telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		DisableLink: true,
	})
}

func (b *Bot) handleCommand(ctx context.Context, botKey string, msg *TelegramMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	if idx := strings.IndexByte(cmd, '@'); idx > 0 {
		cmd = cmd[:idx]
	}

	replyToken := b.resolveReplyToken(ctx, botKey, "")
	chatID := msg.Chat.ID
	var telegramUserID int64
	if msg.From != nil {
		telegramUserID = msg.From.ID
	}

	switch cmd {
	case "/start", "/help":
		return b.reply(ctx, replyToken, chatID,
			"urMail.cn Telegram Bot\n"+
				"/bind <oauth_code> - Bind personal mailbox\n"+
				"/unbind - Unbind mailbox\n"+
				"/summary <msg_id> - AI summary\n"+
				"/read <msg_id> - Read message\n"+
				"/reply <msg_id> <body> - Reply to message\n"+
				"/compose <to> | <subject> | <body> - Send new email\n"+
				"/markread <msg_id>, /archive <msg_id>, /spam <msg_id>, /star <msg_id>\n"+
				"/approve <challenge_id>, /deny <challenge_id>\n"+
				"/ops - Platform status (ops only)")

	case "/bind":
		if len(fields) < 2 {
			return b.reply(ctx, replyToken, chatID, "Usage: /bind <oauth_code>")
		}
		if b.cfg.OAuth == nil {
			return b.reply(ctx, replyToken, chatID, "OAuth binding is not configured.")
		}
		tenantHint := ""
		if botKey != "" && botKey != "default" {
			tenantHint = botKey
		}
		tok, err := b.cfg.OAuth.ExchangeCode(ctx, tenantHint, fields[1], chatID, telegramUserID)
		if err != nil {
			return b.reply(ctx, replyToken, chatID, "Binding failed: "+err.Error())
		}
		if err := b.cfg.Tokens.Save(ctx, tok); err != nil {
			return b.reply(ctx, replyToken, chatID, "Failed to save binding: "+err.Error())
		}
		replyToken = b.resolveReplyToken(ctx, botKey, tok.TenantID)
		return b.reply(ctx, replyToken, chatID, fmt.Sprintf("Mailbox bound for tenant %s (user %s).", tok.TenantID, tok.UserID))

	case "/unbind":
		if err := b.cfg.Tokens.DeleteByChatID(ctx, chatID); err != nil {
			return b.reply(ctx, replyToken, chatID, "Failed to unbind: "+err.Error())
		}
		return b.reply(ctx, replyToken, chatID, "Mailbox unbound.")

	case "/ops", "/status":
		if _, ok := b.opsSet[chatID]; !ok {
			return b.reply(ctx, b.cfg.DefaultBotToken, chatID, "Unauthorized: platform ops access required.")
		}
		if b.cfg.Ops == nil {
			return b.reply(ctx, b.cfg.DefaultBotToken, chatID, "Ops reader not configured.")
		}
		st, err := b.cfg.Ops.GetStatus(ctx)
		if err != nil {
			return b.reply(ctx, b.cfg.DefaultBotToken, chatID, "Failed to query ops status: "+err.Error())
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Platform Ops Status\nQueue Depth: %d (Deferred: %d)\nLast Backup: %s",
			st.QueueDepth, st.DeferredCount, st.LastBackupStatus)
		if !st.LastBackupAt.IsZero() {
			fmt.Fprintf(&sb, " (%s)", st.LastBackupAt.UTC().Format(time.RFC3339))
		}
		if len(st.ServiceHealth) > 0 {
			sb.WriteString("\nServices:")
			for svc, health := range st.ServiceHealth {
				fmt.Fprintf(&sb, "\n- %s: %s", svc, health)
			}
		}
		return b.reply(ctx, b.cfg.DefaultBotToken, chatID, sb.String())
	}

	// Commands below require a bound mailbox.
	tok, err := b.resolveBoundToken(ctx, chatID)
	if err != nil {
		return b.reply(ctx, replyToken, chatID, "Please bind your mailbox first with /bind <oauth_code>.")
	}
	if botKey != "" && botKey != "default" && tok.TenantID != botKey {
		return b.reply(ctx, replyToken, chatID, "Bound mailbox does not belong to this tenant bot.")
	}
	tc := b.resolveTenant(ctx, tok.TenantID)
	botToken, _ := b.resolveBotToken(tc)
	policy := tc.ContentPolicy.Effective()

	switch cmd {
	case "/summary":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, "Usage: /summary <message_id>")
		}
		return b.sendSummary(ctx, botToken, chatID, tok, policy, fields[1])

	case "/read":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, "Usage: /read <message_id>")
		}
		return b.sendRead(ctx, botToken, chatID, tok, policy, fields[1])

	case "/reply":
		if !policy.AllowsSend() {
			return b.reply(ctx, botToken, chatID, "Denied by tenant policy: sending/replying requires allow_send.")
		}
		if len(fields) < 3 {
			return b.reply(ctx, botToken, chatID, "Usage: /reply <message_id> <body...>")
		}
		msgID := fields[1]
		body := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
		body = strings.TrimSpace(strings.TrimPrefix(body, msgID))
		if b.cfg.MailSender == nil {
			return b.reply(ctx, botToken, chatID, "Mail sender not configured.")
		}
		res, err := b.cfg.MailSender.SendMail(ctx, SendMailRequest{
			TenantID:           tok.TenantID,
			UserID:             tok.UserID,
			AccessToken:        tok.AccessToken,
			Body:               body,
			InReplyToMessageID: msgID,
		})
		if err != nil {
			return b.reply(ctx, botToken, chatID, "Reply failed: "+err.Error())
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf("Reply sent (id: %s).", res.MessageID))

	case "/compose", "/send":
		if !policy.AllowsSend() {
			return b.reply(ctx, botToken, chatID, "Denied by tenant policy: composing/sending requires allow_send.")
		}
		raw := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
		parts := strings.SplitN(raw, "|", 3)
		if len(parts) != 3 {
			return b.reply(ctx, botToken, chatID, "Usage: /compose <to> | <subject> | <body>")
		}
		toRaw := strings.Split(parts[0], ",")
		var to []string
		for _, addr := range toRaw {
			if a := strings.TrimSpace(addr); a != "" {
				to = append(to, a)
			}
		}
		subject := strings.TrimSpace(parts[1])
		body := strings.TrimSpace(parts[2])
		if len(to) == 0 || subject == "" || body == "" {
			return b.reply(ctx, botToken, chatID, "Usage: /compose <to> | <subject> | <body>")
		}
		if b.cfg.MailSender == nil {
			return b.reply(ctx, botToken, chatID, "Mail sender not configured.")
		}
		res, err := b.cfg.MailSender.SendMail(ctx, SendMailRequest{
			TenantID:    tok.TenantID,
			UserID:      tok.UserID,
			AccessToken: tok.AccessToken,
			To:          to,
			Subject:     subject,
			Body:        body,
		})
		if err != nil {
			return b.reply(ctx, botToken, chatID, "Send failed: "+err.Error())
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf("Email sent (id: %s).", res.MessageID))

	case "/markread", "/archive", "/spam", "/star":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, fmt.Sprintf("Usage: %s <message_id>", cmd))
		}
		action := strings.TrimPrefix(cmd, "/")
		if action == "markread" {
			action = "read"
		}
		msgStr, err := b.performMailAction(ctx, tok, action, fields[1])
		if err != nil {
			return b.reply(ctx, botToken, chatID, "Action failed: "+err.Error())
		}
		return b.reply(ctx, botToken, chatID, msgStr)

	case "/approve", "/deny":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, fmt.Sprintf("Usage: %s <challenge_id>", cmd))
		}
		if b.cfg.Auth == nil {
			return b.reply(ctx, botToken, chatID, "Auth approver not configured.")
		}
		approved := cmd == "/approve"
		err := b.cfg.Auth.RespondLoginChallenge(ctx, LoginChallengeResponse{
			ChallengeID: fields[1],
			TenantID:    tok.TenantID,
			UserID:      tok.UserID,
			AccessToken: tok.AccessToken,
			Approved:    approved,
		})
		if err != nil {
			return b.reply(ctx, botToken, chatID, "Challenge response failed: "+err.Error())
		}
		if approved {
			return b.reply(ctx, botToken, chatID, "Login approved.")
		}
		return b.reply(ctx, botToken, chatID, "Login denied.")

	default:
		return b.reply(ctx, botToken, chatID, "Unknown command. Use /help for available commands.")
	}
}

func (b *Bot) handleCallback(ctx context.Context, botKey string, cb *TelegramCallbackQuery) error {
	if cb.Message == nil {
		return nil
	}
	chatID := cb.Message.Chat.ID
	replyToken := b.resolveReplyToken(ctx, botKey, "")

	tok, err := b.resolveBoundToken(ctx, chatID)
	if err != nil {
		_ = b.cfg.Telegram.AnswerCallbackQuery(ctx, replyToken, cb.ID, "Mailbox not bound")
		return nil
	}
	tc := b.resolveTenant(ctx, tok.TenantID)
	botToken, _ := b.resolveBotToken(tc)
	policy := tc.ContentPolicy.Effective()

	parts := strings.SplitN(cb.Data, ":", 3)
	if len(parts) < 2 {
		return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Invalid action")
	}

	switch parts[0] {
	case "summary":
		_ = b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Fetching AI summary")
		return b.sendSummary(ctx, botToken, chatID, tok, policy, parts[1])

	case "read":
		_ = b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Fetching message")
		return b.sendRead(ctx, botToken, chatID, tok, policy, parts[1])

	case "act":
		if len(parts) != 3 {
			return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Invalid action")
		}
		resMsg, err := b.performMailAction(ctx, tok, parts[1], parts[2])
		if err != nil {
			return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Failed: "+err.Error())
		}
		return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, resMsg)

	case "auth":
		if len(parts) != 3 || b.cfg.Auth == nil {
			return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Unavailable")
		}
		approved := parts[1] == "approve"
		if err := b.cfg.Auth.RespondLoginChallenge(ctx, LoginChallengeResponse{
			ChallengeID: parts[2],
			TenantID:    tok.TenantID,
			UserID:      tok.UserID,
			AccessToken: tok.AccessToken,
			Approved:    approved,
		}); err != nil {
			return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Error: "+err.Error())
		}
		if approved {
			return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Login approved")
		}
		return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Login denied")

	default:
		return b.cfg.Telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "Unknown action")
	}
}

func (b *Bot) sendSummary(ctx context.Context, botToken string, chatID int64, tok OAuthToken, policy ContentPolicy, msgID string) error {
	if !policy.AllowsSummary() {
		return b.reply(ctx, botToken, chatID, "Denied by tenant policy: AI summaries are disabled under notify_only.")
	}
	if b.cfg.AISummarize == nil {
		return b.reply(ctx, botToken, chatID, "AI summarizer not configured.")
	}
	res, err := b.cfg.AISummarize.SummarizeMessage(ctx, SummarizeRequest{
		TenantID:    tok.TenantID,
		UserID:      tok.UserID,
		AccessToken: tok.AccessToken,
		MessageID:   msgID,
	})
	if err != nil {
		if errors.Is(err, ErrQuotaExceeded) {
			return b.reply(ctx, botToken, chatID, "AI summary unavailable: tenant/user AI quota exceeded.")
		}
		return b.reply(ctx, botToken, chatID, "AI summary failed: "+err.Error())
	}
	return b.reply(ctx, botToken, chatID, fmt.Sprintf("AI Summary (%s):\n%s", msgID, res.Summary))
}

func (b *Bot) sendRead(ctx context.Context, botToken string, chatID int64, tok OAuthToken, policy ContentPolicy, msgID string) error {
	if !policy.AllowsFullBody() {
		if policy.AllowsSummary() {
			return b.sendSummary(ctx, botToken, chatID, tok, policy, msgID)
		}
		return b.reply(ctx, botToken, chatID, "Denied by tenant policy: reading message content is disabled under notify_only.")
	}
	if b.cfg.MailReader == nil {
		return b.reply(ctx, botToken, chatID, "Mail reader not configured.")
	}
	m, err := b.cfg.MailReader.GetMessage(ctx, tok.TenantID, tok.UserID, tok.AccessToken, msgID)
	if err != nil {
		return b.reply(ctx, botToken, chatID, "Failed to read message: "+err.Error())
	}
	text := fmt.Sprintf("From: %s\nSubject: %s\n\n%s", m.From, m.Subject, m.BodyText)
	return b.reply(ctx, botToken, chatID, text)
}

func (b *Bot) performMailAction(ctx context.Context, tok OAuthToken, action, msgID string) (string, error) {
	if b.cfg.MailActions == nil {
		return "", errors.New("mail actions not configured")
	}
	switch action {
	case "read":
		if err := b.cfg.MailActions.MarkRead(ctx, tok.TenantID, tok.UserID, tok.AccessToken, msgID); err != nil {
			return "", err
		}
		return "Marked as read.", nil
	case "archive":
		if err := b.cfg.MailActions.Archive(ctx, tok.TenantID, tok.UserID, tok.AccessToken, msgID); err != nil {
			return "", err
		}
		return "Archived.", nil
	case "spam":
		if err := b.cfg.MailActions.ReportSpam(ctx, tok.TenantID, tok.UserID, tok.AccessToken, msgID); err != nil {
			return "", err
		}
		return "Reported as spam.", nil
	case "star":
		if err := b.cfg.MailActions.Star(ctx, tok.TenantID, tok.UserID, tok.AccessToken, msgID); err != nil {
			return "", err
		}
		return "Starred.", nil
	default:
		return "", fmt.Errorf("unsupported action %q", action)
	}
}

// Handler returns an http.Handler exposing /healthz, /events, and /telegram/webhook/{botKey}.
func (b *Bot) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","plugin":"telegram-bot"}`))
	})
	mux.HandleFunc("POST /events", b.serveEvents)
	mux.HandleFunc("POST /telegram/webhook/{botKey}", b.serveTelegramWebhook)
	return mux
}

func (b *Bot) serveEvents(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if secret := strings.TrimSpace(b.cfg.WebhookSecret); secret != "" {
		sig := strings.TrimSpace(r.Header.Get("X-UrMail-Signature"))
		if !verifyHMAC(body, secret, sig) {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
	}
	var ev EventEnvelope
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := b.HandleEvent(r.Context(), ev); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (b *Bot) serveTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	botKey := r.PathValue("botKey")
	if botKey == "" {
		botKey = "default"
	}
	if botKey != "default" && b.cfg.Tenants != nil {
		tc := b.resolveTenant(r.Context(), botKey)
		if tc.WebhookSecret != "" && r.Header.Get("X-Telegram-Bot-Api-Secret-Token") != tc.WebhookSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	var upd TelegramUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&upd); err != nil {
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	if err := b.HandleUpdate(r.Context(), botKey, upd); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func verifyHMAC(payload []byte, secret, signature string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	got := strings.TrimPrefix(strings.ToLower(signature), "sha256=")
	return hmac.Equal([]byte(expected), []byte(got))
}

func fallbackStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// MemoryOAuthTokenStore is an in-memory thread-safe OAuthTokenStore.
type MemoryOAuthTokenStore struct {
	mu     sync.RWMutex
	byChat map[int64]OAuthToken
	byUser map[string]int64
}

// NewMemoryOAuthTokenStore constructs an empty MemoryOAuthTokenStore.
func NewMemoryOAuthTokenStore() *MemoryOAuthTokenStore {
	return &MemoryOAuthTokenStore{
		byChat: make(map[int64]OAuthToken),
		byUser: make(map[string]int64),
	}
}

func userKey(tenantID, userID string) string {
	return tenantID + "\x00" + userID
}

func (s *MemoryOAuthTokenStore) GetByChatID(_ context.Context, chatID int64) (OAuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tok, ok := s.byChat[chatID]
	if !ok {
		return OAuthToken{}, ErrNotBound
	}
	return tok, nil
}

func (s *MemoryOAuthTokenStore) GetByUser(_ context.Context, tenantID, userID string) (OAuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chatID, ok := s.byUser[userKey(tenantID, userID)]
	if !ok {
		return OAuthToken{}, ErrNotBound
	}
	tok, ok := s.byChat[chatID]
	if !ok {
		return OAuthToken{}, ErrNotBound
	}
	return tok, nil
}

func (s *MemoryOAuthTokenStore) Save(_ context.Context, token OAuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byChat[token.TelegramChatID] = token
	s.byUser[userKey(token.TenantID, token.UserID)] = token.TelegramChatID
	return nil
}

func (s *MemoryOAuthTokenStore) DeleteByChatID(_ context.Context, chatID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tok, ok := s.byChat[chatID]; ok {
		delete(s.byUser, userKey(tok.TenantID, tok.UserID))
		delete(s.byChat, chatID)
	}
	return nil
}

// HTTPTelegramClient implements TelegramClient against the Telegram Bot HTTP API.
type HTTPTelegramClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewHTTPTelegramClient creates a Telegram Bot API client.
func NewHTTPTelegramClient(baseURL string, client *http.Client) *HTTPTelegramClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.telegram.org"
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &HTTPTelegramClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		HTTPClient: client,
	}
}

func (c *HTTPTelegramClient) SendMessage(ctx context.Context, botToken string, req SendMessageRequest) error {
	payload := map[string]any{
		"chat_id":                  req.ChatID,
		"text":                     req.Text,
		"disable_web_page_preview": req.DisableLink,
	}
	if len(req.Buttons) > 0 {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	}
	return c.postJSON(ctx, botToken, "sendMessage", payload)
}

func (c *HTTPTelegramClient) AnswerCallbackQuery(ctx context.Context, botToken, callbackID, text string) error {
	return c.postJSON(ctx, botToken, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	})
}

func (c *HTTPTelegramClient) postJSON(ctx context.Context, botToken, method string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/%s", c.BaseURL, botToken, method)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("telegram api %s: status %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// ParseChatIDList parses a comma-separated list of Telegram chat IDs.
func ParseChatIDList(raw string) ([]int64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid chat id %q: %w", s, err)
		}
		out = append(out, id)
	}
	return out, nil
}
