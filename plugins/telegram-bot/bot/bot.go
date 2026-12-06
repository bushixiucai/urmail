// Package bot implements the official out-of-container urMail.cn Telegram Bot plugin.
//
// It operates as a single platform-wide Telegram Bot, communicating with urmaild
// via internal HTTP APIs, enforcing tenant content delivery policies (defaulting
// fail-closed to notify_only), and supporting webhook + polling dual-mode runtime
// with full zh-CN / en bilingual UX.
package bot

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxCallbackDataBytes    = 64
	parseModeHTML           = "HTML"
	nonCommandGuideCooldown = 60 * time.Second
)

func escHTML(s string) string {
	return html.EscapeString(s)
}

// FolderCodec encodes IMAP folder names into compact tokens so callback_data stays <= 64 bytes.
type FolderCodec struct {
	mu      sync.RWMutex
	toCode  map[string]string
	toName  map[string]string
	counter atomic.Uint64
}

// NewFolderCodec creates a new FolderCodec.
func NewFolderCodec() *FolderCodec {
	return &FolderCodec{
		toCode: make(map[string]string),
		toName: make(map[string]string),
	}
}

// Encode returns a compact folder code, reserving "I" for INBOX.
// maxCodeBytes constrains the encoded folder token length.
func (fc *FolderCodec) Encode(folder string, maxCodeBytes int) string {
	trimmed := strings.TrimSpace(folder)
	if trimmed == "" || strings.EqualFold(trimmed, "INBOX") {
		return "I"
	}
	if maxCodeBytes < 4 {
		maxCodeBytes = 4
	}

	fc.mu.RLock()
	if code, ok := fc.toCode[trimmed]; ok && len(code) <= maxCodeBytes {
		fc.mu.RUnlock()
		return code
	}
	fc.mu.RUnlock()

	// Try stateless base64url encoding if it fits comfortably.
	if encoded := "b" + base64.RawURLEncoding.EncodeToString([]byte(trimmed)); len(encoded) <= maxCodeBytes && len(encoded) <= 18 {
		fc.mu.Lock()
		fc.toCode[trimmed] = encoded
		fc.toName[encoded] = trimmed
		fc.mu.Unlock()
		return encoded
	}

	fc.mu.Lock()
	defer fc.mu.Unlock()
	if code, ok := fc.toCode[trimmed]; ok && len(code) <= maxCodeBytes {
		return code
	}
	seq := fc.counter.Add(1)
	code := "f" + strconv.FormatUint(seq, 36)
	fc.toCode[trimmed] = code
	fc.toName[code] = trimmed
	return code
}

// Decode resolves a compact folder code back to the original folder name.
func (fc *FolderCodec) Decode(code string) string {
	if code == "" || code == "I" {
		return "INBOX"
	}
	fc.mu.RLock()
	name, ok := fc.toName[code]
	fc.mu.RUnlock()
	if ok {
		return name
	}
	if strings.HasPrefix(code, "b") {
		if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "b")); err == nil && len(raw) > 0 {
			return string(raw)
		}
	}
	return code
}

// Config wires dependencies and initial platform settings for Bot.
type Config struct {
	BotToken           string
	Mode               string
	WebhookSecret      string
	MiniAppURL         string
	PlatformOpsChatIDs []int64

	Telegram TelegramClient
	Backend  BackendClient
	Now      func() time.Time
}

type pendingBindEntry struct {
	Token     string
	ChatID    int64
	TGUserID  int64
	Username  string
	Locale    string
	Preview   BindPreviewResult
	ExpiresAt time.Time
}

// Bot implements the urMail.cn Telegram Bot command, callback, and event handlers.
type Bot struct {
	mu            sync.RWMutex
	botToken      string
	mode          string
	webhookSecret string
	miniAppURL    string
	opsSet        map[int64]struct{}
	pendingBinds  map[string]pendingBindEntry
	guideCooldown map[int64]time.Time

	telegram TelegramClient
	backend  BackendClient
	folders  *FolderCodec
	nowFunc  func() time.Time
}

// New constructs a Bot instance. An empty BotToken is allowed for idle-safe startup.
func New(cfg Config) (*Bot, error) {
	if cfg.Telegram == nil {
		return nil, fmt.Errorf("%w: telegram client is required", ErrInvalidConfig)
	}
	if cfg.Backend == nil {
		return nil, fmt.Errorf("%w: backend client is required", ErrInvalidConfig)
	}
	mode := normalizeMode(cfg.Mode)
	opsSet := make(map[int64]struct{}, len(cfg.PlatformOpsChatIDs))
	for _, id := range cfg.PlatformOpsChatIDs {
		opsSet[id] = struct{}{}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Bot{
		botToken:      strings.TrimSpace(cfg.BotToken),
		mode:          mode,
		webhookSecret: strings.TrimSpace(cfg.WebhookSecret),
		miniAppURL:    strings.TrimSpace(cfg.MiniAppURL),
		opsSet:        opsSet,
		pendingBinds:  make(map[string]pendingBindEntry),
		guideCooldown: make(map[int64]time.Time),
		telegram:      cfg.Telegram,
		backend:       cfg.Backend,
		folders:       NewFolderCodec(),
		nowFunc:       nowFn,
	}, nil
}

func normalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModePolling:
		return ModePolling
	default:
		return ModeWebhook
	}
}

// ApplyRuntimeConfig updates the bot's active token, mode, webhook secret, mini_app_url, and ops chat IDs.
func (b *Bot) ApplyRuntimeConfig(rc RuntimeConfig) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.botToken = strings.TrimSpace(rc.BotToken)
	b.mode = normalizeMode(rc.Mode)
	b.webhookSecret = strings.TrimSpace(rc.WebhookSecret)
	if strings.TrimSpace(rc.MiniAppURL) != "" {
		b.miniAppURL = strings.TrimSpace(rc.MiniAppURL)
	}
	if rc.OpsChatIDs != nil {
		opsSet := make(map[int64]struct{}, len(rc.OpsChatIDs))
		for _, id := range rc.OpsChatIDs {
			opsSet[id] = struct{}{}
		}
		b.opsSet = opsSet
	}
}

func (b *Bot) currentMiniAppURL() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.miniAppURL
}

func (b *Bot) miniAppButton(text, query string) *InlineButton {
	return b.miniAppButtonWithBase("", text, query)
}

func (b *Bot) miniAppButtonWithBase(base, text, query string) *InlineButton {
	base = strings.TrimSpace(base)
	if base == "" {
		base = strings.TrimSpace(b.currentMiniAppURL())
	}
	if !strings.HasPrefix(base, "https://") {
		return nil
	}
	target := base
	if query != "" {
		sep := "?"
		if strings.Contains(base, "?") {
			sep = "&"
		}
		target = base + sep + query
	}
	return &InlineButton{
		Text:   text,
		WebApp: &WebAppInfo{URL: target},
	}
}

// StatusSnapshot returns whether the bot has a token configured and its active mode.
func (b *Bot) StatusSnapshot() (configured bool, mode string) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.botToken != "", b.mode
}

func (b *Bot) currentBotToken() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.botToken
}

func (b *Bot) currentWebhookSecret() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.webhookSecret
}

func (b *Bot) isOpsChat(chatID int64) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.opsSet[chatID]
	return ok
}

// buildMailCallback formats a compact callback_data string strictly <= 64 bytes.
func (b *Bot) buildMailCallback(prefix string, mbID int64, folder string, uid, uv int64) string {
	suffix := fmt.Sprintf(":%d:%d", uid, uv)
	basePrefix := fmt.Sprintf("%s:%d:", prefix, mbID)
	maxFCode := maxCallbackDataBytes - len(basePrefix) - len(suffix)
	fCode := b.folders.Encode(folder, maxFCode)
	data := basePrefix + fCode + suffix
	if len(data) > maxCallbackDataBytes {
		// Fallback to minimal numeric folder token if IDs are unexpectedly huge.
		fCode = "f0"
		data = basePrefix + fCode + suffix
		if len(data) > maxCallbackDataBytes {
			data = data[:maxCallbackDataBytes]
		}
	}
	return data
}

// HandleEvent processes an incoming urMail integration event by querying GET /dispatch-context.
func (b *Bot) HandleEvent(ctx context.Context, ev EventEnvelope) error {
	botToken := b.currentBotToken()
	if botToken == "" {
		return nil // idle-safe: ignore event delivery until bot token is configured
	}

	var mailboxID int64
	if ev.Type == EventMessageReceived && len(ev.Data) > 0 {
		var tmp struct {
			MailboxID int64 `json:"mailbox_id"`
		}
		_ = json.Unmarshal(ev.Data, &tmp)
		mailboxID = tmp.MailboxID
	}

	dc, err := b.backend.GetDispatchContext(ctx, ev.Type, string(ev.TenantID), string(ev.UserID), mailboxID)
	if err != nil {
		return fmt.Errorf("dispatch context: %w", err)
	}

	switch ev.Type {
	case EventMessageReceived:
		return b.handleMessageReceived(ctx, botToken, ev, dc)
	case EventAuthLoginFailedAnomaly:
		return b.handleLoginAnomaly(ctx, botToken, ev, dc)
	case EventAuthLoginChallenge:
		return b.handleLoginChallenge(ctx, botToken, ev, dc)
	case EventDomainDNSError, EventQuotaWarning, EventBounceRateHigh:
		return b.handleTenantAdminAlert(ctx, botToken, ev, dc)
	case EventBackupFailed:
		return b.handleBackupFailed(ctx, botToken, ev, dc)
	default:
		return nil
	}
}

func (b *Bot) handleMessageReceived(ctx context.Context, botToken string, ev EventEnvelope, dc DispatchContext) error {
	var data MessageReceivedData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	if !dc.Tenant.Enabled {
		return nil
	}
	policy := dc.Tenant.ContentPolicy.Effective()
	folder := fallbackStr(data.Folder, "INBOX")

	var firstErr error
	for _, binding := range dc.MailboxBindings {
		if !binding.NotifyEnabled {
			continue
		}
		filter := dc.Tenant.DefaultFilters
		if len(binding.Filters.Senders) > 0 || len(binding.Filters.Folders) > 0 || len(binding.Filters.RuleIDs) > 0 {
			filter = binding.Filters
		}
		if !filter.Matches(data.From, folder, data.RuleIDs) {
			continue
		}

		locale := NormalizeLocale(binding.Locale)
		msg := msgBundle(locale)

		toAddr := fallbackStr(binding.MailboxAddress, data.MailboxAddress)
		if toAddr == "" && len(data.To) > 0 {
			toAddr = strings.Join(data.To, ", ")
		}

		subj := fallbackStr(strings.TrimSpace(data.Subject), msg.NoSubject)
		var lines []string
		lines = append(lines, fmt.Sprintf("📩 <b>%s</b>", escHTML(subj)))
		lines = append(lines, fmt.Sprintf("👤 %s", escHTML(fallbackStr(data.From, msg.UnknownValue))))
		if toAddr != "" {
			lines = append(lines, fmt.Sprintf("📥 <code>%s</code> · <i>%s</i>", escHTML(toAddr), escHTML(folder)))
		} else {
			lines = append(lines, fmt.Sprintf("📁 <i>%s</i>", escHTML(folder)))
		}

		if len(data.Attachments) > 0 {
			attParts := make([]string, 0, len(data.Attachments))
			for _, att := range data.Attachments {
				attParts = append(attParts, fmt.Sprintf("%s (%s)", escHTML(att.Filename), formatBytesHuman(att.SizeBytes)))
			}
			lines = append(lines, fmt.Sprintf(msg.LabelAttachments+": %s", len(data.Attachments), strings.Join(attParts, ", ")))
		}

		// Auto-summary ONLY when binding opted in AND tenant policy allows summaries.
		if binding.AutoSummaryOnMatch && policy.AllowsSummary() {
			res, err := b.backend.SummarizeMail(ctx, MailRef{
				TelegramChatID: binding.TelegramChatID,
				MailboxID:      binding.MailboxID,
				Folder:         folder,
				UID:            data.UID,
				UIDValidity:    data.UIDValidity,
				MessageID:      data.MessageID,
			})
			if err == nil && strings.TrimSpace(res.Summary) != "" {
				lines = append(lines, "", fmt.Sprintf("<b>%s</b>\n<blockquote>%s</blockquote>", msg.LabelAISummary, escHTML(strings.TrimSpace(res.Summary))))
			} else if errors.Is(err, ErrQuotaExceeded) {
				lines = append(lines, "", fmt.Sprintf("<i>%s</i>", escHTML(msg.AISummaryQuotaExceed)))
			}
		}

		// Compact 2-row inline keyboard:
		// Row 1: fast triage (Mark Read, Star, Archive, Spam)
		// Row 2: AI Summary (only when policy allows) + Open Email in Mini App
		buttons := [][]InlineButton{
			{
				{Text: msg.BtnMarkRead, CallbackData: b.buildMailCallback("ac:r", binding.MailboxID, folder, data.UID, data.UIDValidity)},
				{Text: msg.BtnStar, CallbackData: b.buildMailCallback("ac:s", binding.MailboxID, folder, data.UID, data.UIDValidity)},
				{Text: msg.BtnArchive, CallbackData: b.buildMailCallback("ac:a", binding.MailboxID, folder, data.UID, data.UIDValidity)},
				{Text: msg.BtnSpam, CallbackData: b.buildMailCallback("ac:j", binding.MailboxID, folder, data.UID, data.UIDValidity)},
			},
		}
		var row2 []InlineButton
		if policy.AllowsSummary() {
			row2 = append(row2, InlineButton{
				Text:         msg.BtnAISummary,
				CallbackData: b.buildMailCallback("sum", binding.MailboxID, folder, data.UID, data.UIDValidity),
			})
		}
		q := fmt.Sprintf("mb=%d&folder=%s&uid=%d", binding.MailboxID, url.QueryEscape(folder), data.UID)
		if openBtn := b.miniAppButtonWithBase(dc.MiniAppURL, msg.BtnOpenMsgMiniApp, q); openBtn != nil {
			row2 = append(row2, *openBtn)
		}
		if len(row2) > 0 {
			buttons = append(buttons, row2)
		}

		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      binding.TelegramChatID,
			Text:        strings.Join(lines, "\n"),
			ParseMode:   parseModeHTML,
			Buttons:     buttons,
			DisableLink: true,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Bot) handleLoginAnomaly(ctx context.Context, botToken string, ev EventEnvelope, dc DispatchContext) error {
	var data LoginAnomalyData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	if !dc.Tenant.Enabled {
		return nil
	}

	sentChats := make(map[int64]struct{})
	sendToChat := func(chatID int64, locale string) {
		if _, done := sentChats[chatID]; done {
			return
		}
		sentChats[chatID] = struct{}{}
		msg := msgBundle(locale)
		text := fmt.Sprintf(
			"<b>%s</b>\n%s: <code>%s</code>\n%s: <code>%s</code>\n%s: %s\n%s: %d\n%s: %s",
			escHTML(msg.LoginAnomalyTitle),
			escHTML(msg.LabelAccount), escHTML(data.Email),
			escHTML(msg.LabelIP), escHTML(data.IP),
			escHTML(msg.LabelLocation), escHTML(fallbackStr(data.Location, msg.UnknownValue)),
			escHTML(msg.LabelAttempts), data.Attempts,
			escHTML(msg.LabelReason), escHTML(data.Reason),
		)
		_ = b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      chatID,
			Text:        text,
			ParseMode:   parseModeHTML,
			DisableLink: true,
		})
	}

	for _, pb := range dc.PanelBindings {
		sendToChat(pb.TelegramChatID, pb.Locale)
	}
	for _, mb := range dc.MailboxBindings {
		sendToChat(mb.TelegramChatID, mb.Locale)
	}
	if dc.Tenant.NotifyAnomalousLogins {
		for _, adminChatID := range dc.Tenant.AdminChatIDs {
			sendToChat(adminChatID, "zh-CN")
		}
	}
	return nil
}

func (b *Bot) handleLoginChallenge(ctx context.Context, botToken string, ev EventEnvelope, dc DispatchContext) error {
	var data LoginChallengeData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	if !dc.Tenant.Enabled {
		return nil
	}
	if data.Token != "" {
		if storer, ok := b.backend.(interface {
			StoreApprovalToken(ctx context.Context, challengeID, token string) error
		}); ok {
			_ = storer.StoreApprovalToken(ctx, data.ChallengeID, data.Token)
		}
	}

	approveCB := "mfa:y:" + data.ChallengeID
	if len(approveCB) > maxCallbackDataBytes {
		approveCB = approveCB[:maxCallbackDataBytes]
	}
	denyCB := "mfa:n:" + data.ChallengeID
	if len(denyCB) > maxCallbackDataBytes {
		denyCB = denyCB[:maxCallbackDataBytes]
	}

	var firstErr error
	sentChats := make(map[int64]struct{})
	for _, pb := range dc.PanelBindings {
		if _, done := sentChats[pb.TelegramChatID]; done {
			continue
		}
		sentChats[pb.TelegramChatID] = struct{}{}
		msg := msgBundle(pb.Locale)
		text := fmt.Sprintf(
			"<b>%s</b>\n%s: <code>%s</code>\n%s: <code>%s</code>\n%s: %s\n%s: <i>%s</i>",
			escHTML(msg.LoginChallengeTitle),
			escHTML(msg.LabelAccount), escHTML(data.Email),
			escHTML(msg.LabelIP), escHTML(data.IP),
			escHTML(msg.LabelLocation), escHTML(fallbackStr(data.Location, msg.UnknownValue)),
			escHTML(msg.LabelDevice), escHTML(fallbackStr(data.UserAgent, msg.UnknownValue)),
		)
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      pb.TelegramChatID,
			Text:        text,
			ParseMode:   parseModeHTML,
			DisableLink: true,
			Buttons: [][]InlineButton{
				{
					{Text: msg.BtnApprove, CallbackData: approveCB},
					{Text: msg.BtnDeny, CallbackData: denyCB},
				},
			},
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Bot) handleTenantAdminAlert(ctx context.Context, botToken string, ev EventEnvelope, dc DispatchContext) error {
	if !dc.Tenant.Enabled || !dc.Tenant.NotifyTenantAlerts {
		return nil
	}

	formatAlert := func(locale string) (string, error) {
		msg := msgBundle(locale)
		switch ev.Type {
		case EventDomainDNSError:
			var d DomainDNSErrorData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return "", fmt.Errorf("decode %s: %w", ev.Type, err)
			}
			return fmt.Sprintf("<b>%s</b>\n%s: <code>%s</code>\n%s: <code>%s</code>\n%s: %s",
				escHTML(msg.TenantDNSAlert), escHTML(msg.LabelDomain), escHTML(d.Domain), escHTML(msg.LabelRecord), escHTML(d.RecordType), escHTML(msg.LabelError), escHTML(d.Error)), nil
		case EventQuotaWarning:
			var d QuotaWarningData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return "", fmt.Errorf("decode %s: %w", ev.Type, err)
			}
			out := fmt.Sprintf("<b>%s</b>\n%s: <code>%s</code>\n%s: <b>%.1f%%</b>",
				escHTML(msg.TenantQuotaAlert), escHTML(msg.LabelResource), escHTML(d.Resource), escHTML(msg.LabelUsage), d.UsedPercent)
			if strings.TrimSpace(d.Detail) != "" {
				out += "\n" + escHTML(strings.TrimSpace(d.Detail))
			}
			return out, nil
		case EventBounceRateHigh:
			var d BounceRateHighData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return "", fmt.Errorf("decode %s: %w", ev.Type, err)
			}
			return fmt.Sprintf("<b>%s</b>\n%s: <code>%s</code>\n%s: <b>%.2f%%</b> (<i>%s</i>)",
				escHTML(msg.TenantBounceAlert), escHTML(msg.LabelDomain), escHTML(d.Domain), escHTML(msg.LabelRate), d.BounceRate, escHTML(d.Window)), nil
		}
		return "", nil
	}

	sent := make(map[int64]struct{})
	var firstErr error
	for _, pb := range dc.PanelBindings {
		if !pb.ReceiveTenantAlerts {
			continue
		}
		if _, ok := sent[pb.TelegramChatID]; ok {
			continue
		}
		sent[pb.TelegramChatID] = struct{}{}
		text, err := formatAlert(pb.Locale)
		if err != nil {
			return err
		}
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      pb.TelegramChatID,
			Text:        text,
			ParseMode:   parseModeHTML,
			DisableLink: true,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, chatID := range dc.Tenant.AdminChatIDs {
		if _, ok := sent[chatID]; ok {
			continue
		}
		sent[chatID] = struct{}{}
		text, err := formatAlert("zh-CN")
		if err != nil {
			return err
		}
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      chatID,
			Text:        text,
			ParseMode:   parseModeHTML,
			DisableLink: true,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Bot) handleBackupFailed(ctx context.Context, botToken string, ev EventEnvelope, dc DispatchContext) error {
	var data BackupFailedData
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		return fmt.Errorf("decode %s: %w", ev.Type, err)
	}

	sent := make(map[int64]struct{})
	var firstErr error
	sendOps := func(chatID int64, locale string) {
		if _, ok := sent[chatID]; ok {
			return
		}
		sent[chatID] = struct{}{}
		msg := msgBundle(locale)
		text := fmt.Sprintf("<b>%s</b>\n%s: <code>%s</code>\n%s: %s",
			escHTML(msg.PlatformBackupAlert), escHTML(msg.LabelTarget), escHTML(data.Target), escHTML(msg.LabelError), escHTML(data.Error))
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      chatID,
			Text:        text,
			ParseMode:   parseModeHTML,
			DisableLink: true,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	for _, pb := range dc.PanelBindings {
		if pb.ReceiveOpsAlerts {
			sendOps(pb.TelegramChatID, pb.Locale)
		}
	}
	for _, chatID := range dc.OpsChatIDs {
		sendOps(chatID, "zh-CN")
	}
	b.mu.RLock()
	for chatID := range b.opsSet {
		sendOps(chatID, "zh-CN")
	}
	b.mu.RUnlock()
	return firstErr
}

// HandleUpdate processes an incoming Telegram update (message or callback query).
func (b *Bot) HandleUpdate(ctx context.Context, upd TelegramUpdate) error {
	if upd.CallbackQuery != nil {
		return b.handleCallback(ctx, upd.CallbackQuery)
	}
	if upd.Message != nil {
		return b.handleMessage(ctx, upd.Message)
	}
	return nil
}

func (b *Bot) reply(ctx context.Context, botToken string, chatID int64, text string) error {
	if botToken == "" {
		return nil
	}
	return b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		DisableLink: true,
	})
}

func (b *Bot) resolveChatLocale(ctx context.Context, chatID int64, user *TelegramUser) string {
	if mailboxes, err := b.backend.ListMailboxes(ctx, chatID); err == nil && len(mailboxes) > 0 {
		for _, m := range mailboxes {
			if m.IsDefault && strings.TrimSpace(m.Locale) != "" {
				return NormalizeLocale(m.Locale)
			}
		}
		if strings.TrimSpace(mailboxes[0].Locale) != "" {
			return NormalizeLocale(mailboxes[0].Locale)
		}
	}
	if user != nil && strings.TrimSpace(user.LanguageCode) != "" {
		return NormalizeLocale(user.LanguageCode)
	}
	return "zh-CN"
}

func isPrivateChat(msgObj *TelegramMessage) bool {
	if msgObj == nil {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(msgObj.Chat.Type))
	return t == "" || t == "private"
}

func (b *Bot) replyHTML(ctx context.Context, botToken string, chatID int64, text string) error {
	if botToken == "" {
		return nil
	}
	return b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		ParseMode:   parseModeHTML,
		DisableLink: true,
	})
}

func (b *Bot) replyWithButtons(ctx context.Context, botToken string, chatID int64, text string, buttons [][]InlineButton) error {
	if botToken == "" {
		return nil
	}
	return b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		Buttons:     buttons,
		DisableLink: true,
	})
}

func (b *Bot) replyWithButtonsHTML(ctx context.Context, botToken string, chatID int64, text string, buttons [][]InlineButton) error {
	if botToken == "" {
		return nil
	}
	return b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		ParseMode:   parseModeHTML,
		Buttons:     buttons,
		DisableLink: true,
	})
}

func (b *Bot) replyOrEdit(ctx context.Context, botToken string, chatID, messageID int64, text string, buttons [][]InlineButton) error {
	if botToken == "" {
		return nil
	}
	if messageID > 0 {
		if err := b.telegram.EditMessageText(ctx, botToken, EditMessageRequest{
			ChatID:      chatID,
			MessageID:   messageID,
			Text:        text,
			Buttons:     buttons,
			DisableLink: true,
		}); err == nil {
			return nil
		}
	}
	return b.replyWithButtons(ctx, botToken, chatID, text, buttons)
}

func (b *Bot) replyOrEditHTML(ctx context.Context, botToken string, chatID, messageID int64, text string, buttons [][]InlineButton) error {
	if botToken == "" {
		return nil
	}
	if messageID > 0 {
		if err := b.telegram.EditMessageText(ctx, botToken, EditMessageRequest{
			ChatID:      chatID,
			MessageID:   messageID,
			Text:        text,
			ParseMode:   parseModeHTML,
			Buttons:     buttons,
			DisableLink: true,
		}); err == nil {
			return nil
		}
	}
	return b.replyWithButtonsHTML(ctx, botToken, chatID, text, buttons)
}

func defaultMenuCommands(locale string, hasMiniApp bool) []BotCommand {
	en := isEN(locale)
	desc := func(zhText, enText string) string {
		if en {
			return enText
		}
		return zhText
	}
	var cmds []BotCommand
	if hasMiniApp {
		cmds = append(cmds, BotCommand{Command: "app", Description: desc("打开邮箱 Mini App", "Open Mail Mini App")})
	}
	cmds = append(cmds,
		BotCommand{Command: "menu", Description: desc("打开主菜单与工作台", "Open main menu")},
		BotCommand{Command: "inbox", Description: desc("查看收件箱最近邮件", "Browse recent inbox emails")},
		BotCommand{Command: "mailboxes", Description: desc("管理已绑定邮箱", "Manage bound mailboxes")},
		BotCommand{Command: "bind", Description: desc("绑定邮箱或管理员账号", "Bind mailbox or admin account")},
		BotCommand{Command: "unbind", Description: desc("解除邮箱或面板绑定", "Unbind mailbox or panel")},
		BotCommand{Command: "help", Description: desc("显示帮助说明", "Show help")},
	)
	return cmds
}

func chatCommandsForStatus(locale string, st ChatStatus, hasMiniApp bool) []BotCommand {
	en := isEN(locale)
	desc := func(zhText, enText string) string {
		if en {
			return enText
		}
		return zhText
	}
	var cmds []BotCommand
	if hasMiniApp {
		cmds = append(cmds, BotCommand{Command: "app", Description: desc("打开邮箱 Mini App", "Open Mail Mini App")})
	}
	cmds = append(cmds, BotCommand{Command: "menu", Description: desc("打开主菜单与工作台", "Open main menu")})
	switch {
	case len(st.Mailboxes) > 0:
		cmds = append(cmds,
			BotCommand{Command: "inbox", Description: desc("查看收件箱最近邮件", "Browse recent inbox emails")},
			BotCommand{Command: "mailboxes", Description: desc("管理已绑定邮箱", "Manage bound mailboxes")},
			BotCommand{Command: "bind", Description: desc("绑定邮箱或管理员账号", "Bind mailbox or admin account")},
			BotCommand{Command: "unbind", Description: desc("解除邮箱或面板绑定", "Unbind mailbox or panel")},
		)
	case st.HasPanel:
		cmds = append(cmds,
			BotCommand{Command: "bind", Description: desc("绑定邮箱或管理员账号", "Bind mailbox or admin account")},
			BotCommand{Command: "unbind", Description: desc("解除邮箱或面板绑定", "Unbind mailbox or panel")},
		)
	default:
		cmds = append(cmds,
			BotCommand{Command: "bind", Description: desc("绑定邮箱或管理员账号", "Bind mailbox or admin account")},
		)
	}
	if st.OpsAuthorized {
		cmds = append(cmds, BotCommand{Command: "ops", Description: desc("查看平台运维状态", "View platform ops status")})
	}
	cmds = append(cmds, BotCommand{Command: "help", Description: desc("显示帮助说明", "Show help")})
	return cmds
}

func (b *Bot) syncChatCommands(ctx context.Context, botToken string, chatID int64, locale string, st ChatStatus) {
	if botToken == "" || chatID <= 0 {
		return
	}
	hasMiniApp := strings.HasPrefix(strings.TrimSpace(b.currentMiniAppURL()), "https://")
	_ = b.telegram.SetChatCommands(ctx, botToken, chatID, "", chatCommandsForStatus(locale, st, hasMiniApp))
}

func (b *Bot) sendMiniAppLauncher(ctx context.Context, botToken string, chatID int64, msg i18nBundle) error {
	openBtn := b.miniAppButton(msg.BtnOpenMiniApp, "")
	if openBtn == nil {
		return b.reply(ctx, botToken, chatID, msg.MiniAppUnavailable)
	}
	rows := [][]InlineButton{{*openBtn}}
	var secondRow []InlineButton
	if st, err := b.backend.GetChatStatus(ctx, chatID); err == nil && len(st.Mailboxes) > 0 {
		if composeBtn := b.miniAppButton(msg.BtnComposeMiniApp, "tab=compose"); composeBtn != nil {
			secondRow = append(secondRow, *composeBtn)
		}
	}
	secondRow = append(secondRow, InlineButton{Text: msg.BtnMainMenu, CallbackData: "menu:home"})
	rows = append(rows, secondRow)
	return b.replyWithButtonsHTML(ctx, botToken, chatID, msg.MiniAppLaunchText, rows)
}

func (b *Bot) shouldSendGuide(chatID int64) bool {
	now := b.nowFunc()
	b.mu.Lock()
	defer b.mu.Unlock()
	if last, ok := b.guideCooldown[chatID]; ok {
		elapsed := now.Sub(last)
		if elapsed >= 0 && elapsed < nonCommandGuideCooldown {
			return false
		}
	}
	b.guideCooldown[chatID] = now
	return true
}

func (b *Bot) handleNonCommandGuide(ctx context.Context, botToken string, chatID int64, msg i18nBundle) error {
	if !b.shouldSendGuide(chatID) {
		return nil
	}
	st, err := b.backend.GetChatStatus(ctx, chatID)
	if err != nil || (len(st.Mailboxes) == 0 && !st.HasPanel) {
		var rows [][]InlineButton
		if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
		return b.replyWithButtonsHTML(ctx, botToken, chatID, msg.GuideUnbound, rows)
	}
	var row []InlineButton
	if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
		row = append(row, *btn)
	}
	row = append(row, InlineButton{Text: msg.BtnMainMenu, CallbackData: "menu:home"})
	return b.replyWithButtonsHTML(ctx, botToken, chatID, msg.GuideBound, [][]InlineButton{row})
}

func (b *Bot) sendStartMenu(ctx context.Context, botToken string, chatID, editMsgID int64, locale string, msg i18nBundle) error {
	st, err := b.backend.GetChatStatus(ctx, chatID)
	if editMsgID == 0 && err == nil {
		b.syncChatCommands(ctx, botToken, chatID, locale, st)
	}
	if err != nil || (len(st.Mailboxes) == 0 && !st.HasPanel) {
		var rows [][]InlineButton
		if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
		if err == nil && st.OpsAuthorized {
			rows = append(rows, []InlineButton{{Text: msg.BtnOps, CallbackData: "menu:ops"}})
		}
		return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, msg.WelcomeUnbound, rows)
	}

	var rows [][]InlineButton
	if len(st.Mailboxes) > 0 {
		rows = append(rows, []InlineButton{
			{Text: msg.BtnInbox, CallbackData: "menu:inbox"},
			{Text: msg.BtnMailboxes, CallbackData: "menu:mailboxes"},
		})
	}
	if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
		rows = append(rows, []InlineButton{*btn})
	}
	if st.OpsAuthorized {
		rows = append(rows, []InlineButton{{Text: msg.BtnOps, CallbackData: "menu:ops"}})
	}

	if len(st.Mailboxes) == 0 {
		return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, msg.WelcomePanelBound, rows)
	}

	defaultAddr := st.Mailboxes[0].MailboxAddress
	for _, mb := range st.Mailboxes {
		if mb.IsDefault {
			defaultAddr = mb.MailboxAddress
			break
		}
	}
	text := fmt.Sprintf(msg.WelcomeBound, escHTML(defaultAddr), len(st.Mailboxes))
	return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, text, rows)
}

func (b *Bot) replyRoleHelp(ctx context.Context, botToken string, chatID int64, msg i18nBundle) error {
	st, err := b.backend.GetChatStatus(ctx, chatID)
	var rows [][]InlineButton
	if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
		rows = append(rows, []InlineButton{*btn})
	}
	var text string
	switch {
	case err != nil || (len(st.Mailboxes) == 0 && !st.HasPanel):
		text = msg.HelpUnbound
	case len(st.Mailboxes) > 0:
		text = msg.HelpMailbox
	default:
		text = msg.HelpPanelOnly
	}
	if err == nil && st.OpsAuthorized {
		text += msg.HelpOpsLine
	}
	return b.replyWithButtonsHTML(ctx, botToken, chatID, text, rows)
}

func (b *Bot) sendBindRequired(ctx context.Context, botToken string, chatID int64, msg i18nBundle) error {
	var rows [][]InlineButton
	if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
		rows = append(rows, []InlineButton{*btn})
	}
	return b.replyWithButtons(ctx, botToken, chatID, msg.BindRequired, rows)
}

func (b *Bot) formatOpsStatus(ctx context.Context, chatID int64, includeHomeBtn bool, msg i18nBundle) (string, [][]InlineButton, error) {
	st, err := b.backend.GetOpsStatus(ctx, chatID)
	if err != nil {
		return "", nil, err
	}
	var sb strings.Builder
	sb.WriteString(msg.OpsStatusHeader)
	sb.WriteString("\n" + fmt.Sprintf(msg.OpsQueueDepth, st.QueueDepth, st.DeferredCount))
	sb.WriteString("\n" + fmt.Sprintf(msg.OpsLastBackup, escHTML(st.LastBackupStatus)))
	if !st.LastBackupAt.IsZero() {
		sb.WriteString(" (<i>" + escHTML(st.LastBackupAt.UTC().Format(time.RFC3339)) + "</i>)")
	}
	if len(st.ServiceHealth) > 0 {
		sb.WriteString("\n" + msg.OpsServices)
		names := make([]string, 0, len(st.ServiceHealth))
		for svc := range st.ServiceHealth {
			names = append(names, svc)
		}
		sort.Strings(names)
		for _, svc := range names {
			sb.WriteString(fmt.Sprintf("\n• <code>%s</code>: %s", escHTML(svc), escHTML(st.ServiceHealth[svc])))
		}
	}
	sb.WriteString(fmt.Sprintf("\n\n<i>%s</i>", fmt.Sprintf(msg.OpsUpdatedAt, b.nowFunc().UTC().Format("15:04:05"))))
	buttons := [][]InlineButton{{{Text: msg.BtnRefresh, CallbackData: "ops:ref"}}}
	if includeHomeBtn {
		buttons = append(buttons, []InlineButton{{Text: msg.BtnBackMainMenu, CallbackData: "menu:home"}})
	}
	return sb.String(), buttons, nil
}

func buildMailboxSwitcherRows(boxes []MailboxBinding, activeMailboxID int64, uFlag int) [][]InlineButton {
	if len(boxes) <= 1 {
		return nil
	}
	var rows [][]InlineButton
	var row []InlineButton
	for _, mb := range boxes {
		label := truncateRunes(mb.MailboxAddress, 20)
		if mb.MailboxID == activeMailboxID {
			label = "✓ " + truncateRunes(mb.MailboxAddress, 18)
		}
		row = append(row, InlineButton{
			Text:         label,
			CallbackData: fmt.Sprintf("inb:%d:0:%d", mb.MailboxID, uFlag),
		})
		if len(row) == 2 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

func (b *Bot) renderInboxCard(ctx context.Context, botToken string, chatID, editMsgID, mailboxID int64, page int, unreadOnly bool, msg i18nBundle) error {
	if page < 0 {
		page = 0
	}
	const pageSize = 5
	res, err := b.backend.ListInbox(ctx, chatID, mailboxID, unreadOnly, pageSize, page*pageSize)
	if err != nil {
		if errors.Is(err, ErrNotBound) {
			return b.sendBindRequired(ctx, botToken, chatID, msg)
		}
		return b.replyOrEdit(ctx, botToken, chatID, editMsgID, fmt.Sprintf(msg.ReadFailed, err.Error()), nil)
	}
	boxes, _ := b.backend.ListMailboxes(ctx, chatID)
	uFlag := 0
	toggleBtn := InlineButton{Text: msg.BtnUnreadOnly, CallbackData: fmt.Sprintf("inb:%d:0:1", res.MailboxID)}
	if unreadOnly {
		uFlag = 1
		toggleBtn = InlineButton{Text: msg.BtnAllMessages, CallbackData: fmt.Sprintf("inb:%d:0:0", res.MailboxID)}
	}

	if len(res.Messages) == 0 && page == 0 {
		var rows [][]InlineButton
		rows = append(rows, []InlineButton{
			toggleBtn,
			{Text: msg.BtnRefresh, CallbackData: fmt.Sprintf("inb:%d:0:%d", res.MailboxID, uFlag)},
		})
		rows = append(rows, buildMailboxSwitcherRows(boxes, res.MailboxID, uFlag)...)
		if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
		rows = append(rows, []InlineButton{{Text: msg.BtnBackMainMenu, CallbackData: "menu:home"}})
		emptyText := fmt.Sprintf(msg.InboxEmpty, escHTML(res.MailboxAddress))
		if unreadOnly {
			emptyText = fmt.Sprintf(msg.InboxUnreadEmpty, escHTML(res.MailboxAddress))
		}
		return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, emptyText, rows)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(msg.InboxHeader, escHTML(res.MailboxAddress), page+1, res.Total))
	if unreadOnly {
		sb.WriteString(fmt.Sprintf(" · <i>%s</i>", escHTML(msg.InboxUnreadTag)))
	}
	var rows [][]InlineButton
	for idx, m := range res.Messages {
		att := ""
		if m.HasAttachments {
			att = " 📎"
		}
		subj := fallbackStr(strings.TrimSpace(m.Subject), msg.NoSubject)
		if m.Unread {
			sb.WriteString(fmt.Sprintf("\n%d. 🔵 <b>%s</b>%s\n   <i>%s</i>", idx+1, escHTML(subj), att, escHTML(m.From)))
		} else {
			sb.WriteString(fmt.Sprintf("\n%d. %s%s\n   <i>%s</i>", idx+1, escHTML(subj), att, escHTML(m.From)))
		}
		if btn := b.miniAppButton(fmt.Sprintf("#%d %s", idx+1, truncateRunes(subj, 18)), fmt.Sprintf("mb=%d&folder=%s&uid=%d", res.MailboxID, url.QueryEscape(fallbackStr(res.Folder, "INBOX")), m.UID)); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
	}
	var nav []InlineButton
	if page > 0 {
		nav = append(nav, InlineButton{Text: msg.BtnPrevPage, CallbackData: fmt.Sprintf("inb:%d:%d:%d", res.MailboxID, page-1, uFlag)})
	}
	nav = append(nav, toggleBtn)
	nav = append(nav, InlineButton{Text: msg.BtnRefresh, CallbackData: fmt.Sprintf("inb:%d:%d:%d", res.MailboxID, page, uFlag)})
	if res.HasMore {
		nav = append(nav, InlineButton{Text: msg.BtnNextPage, CallbackData: fmt.Sprintf("inb:%d:%d:%d", res.MailboxID, page+1, uFlag)})
	}
	rows = append(rows, nav)
	rows = append(rows, buildMailboxSwitcherRows(boxes, res.MailboxID, uFlag)...)
	rows = append(rows, []InlineButton{{Text: msg.BtnBackMainMenu, CallbackData: "menu:home"}})
	return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, sb.String(), rows)
}

func (b *Bot) renderMailboxesCard(ctx context.Context, botToken string, chatID, editMsgID, confirmUnbindID int64, msg i18nBundle) error {
	boxes, err := b.backend.ListMailboxes(ctx, chatID)
	if err != nil || len(boxes) == 0 {
		var rows [][]InlineButton
		if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
		rows = append(rows, []InlineButton{{Text: msg.BtnBackMainMenu, CallbackData: "menu:home"}})
		return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, msg.MailboxesEmpty, rows)
	}
	var sb strings.Builder
	sb.WriteString(msg.MailboxesHeader)
	var rows [][]InlineButton
	for _, mb := range boxes {
		sb.WriteString("\n• <code>" + escHTML(mb.MailboxAddress) + "</code>")
		if mb.IsDefault {
			sb.WriteString(msg.MailboxDefaultTag)
		}
		if !mb.NotifyEnabled {
			sb.WriteString(msg.MailboxNotifyOff)
		}
		var row []InlineButton
		if !mb.IsDefault {
			row = append(row, InlineButton{
				Text:         msg.BtnSetDefault + " (" + truncateRunes(mb.MailboxAddress, 14) + ")",
				CallbackData: fmt.Sprintf("mb:def:%d", mb.MailboxID),
			})
		}
		if mb.NotifyEnabled {
			row = append(row, InlineButton{
				Text:         msg.BtnToggleNotifyOff,
				CallbackData: fmt.Sprintf("mb:mut:%d:0", mb.MailboxID),
			})
		} else {
			row = append(row, InlineButton{
				Text:         msg.BtnToggleNotifyOn,
				CallbackData: fmt.Sprintf("mb:mut:%d:1", mb.MailboxID),
			})
		}
		if confirmUnbindID == mb.MailboxID {
			row = append(row,
				InlineButton{Text: msg.BtnConfirmUnbind, CallbackData: fmt.Sprintf("mb:unb_y:%d", mb.MailboxID)},
				InlineButton{Text: msg.BtnCancelBind, CallbackData: fmt.Sprintf("mb:unb_n:%d", mb.MailboxID)},
			)
		} else {
			row = append(row, InlineButton{
				Text:         msg.BtnUnbind,
				CallbackData: fmt.Sprintf("mb:unb:%d", mb.MailboxID),
			})
		}
		rows = append(rows, row)
	}
	if btn := b.miniAppButton(msg.BtnOpenMiniApp, ""); btn != nil {
		rows = append(rows, []InlineButton{*btn})
	}
	rows = append(rows, []InlineButton{{Text: msg.BtnBackMainMenu, CallbackData: "menu:home"}})
	return b.replyOrEditHTML(ctx, botToken, chatID, editMsgID, sb.String(), rows)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}

func (b *Bot) handleMessage(ctx context.Context, msgObj *TelegramMessage) error {
	text := strings.TrimSpace(msgObj.Text)
	if text == "" {
		return nil
	}
	botToken := b.currentBotToken()
	chatID := msgObj.Chat.ID
	privateChat := isPrivateChat(msgObj)
	var tgUserID int64
	var tgUsername string
	if msgObj.From != nil {
		tgUserID = msgObj.From.ID
		tgUsername = msgObj.From.Username
	}
	locale := b.resolveChatLocale(ctx, chatID, msgObj.From)
	msg := msgBundle(locale)

	// Non-command text: conversational reply sessions or friendly cooldown guide in private chat.
	if !strings.HasPrefix(text, "/") {
		if !privateChat {
			return nil
		}
		sess, err := b.backend.GetSession(ctx, chatID)
		if err == nil && sess != nil && sess.Mode == "reply" {
			return b.handleConversationalReply(ctx, botToken, chatID, locale, sess, text)
		}
		return b.handleNonCommandGuide(ctx, botToken, chatID, msg)
	}

	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	if idx := strings.IndexByte(cmd, '@'); idx > 0 {
		cmd = cmd[:idx]
	}

	// Enforce private chat for all personal mailbox / binding commands.
	if !privateChat {
		switch cmd {
		case "/ops", "/status":
			outText, buttons, err := b.formatOpsStatus(ctx, chatID, false, msg)
			if err != nil {
				if errors.Is(err, ErrUnauthorizedOps) || !b.isOpsChat(chatID) {
					return b.reply(ctx, botToken, chatID, msg.OpsUnauthorized)
				}
				return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.OpsFailed, err.Error()))
			}
			return b.replyWithButtonsHTML(ctx, botToken, chatID, outText, buttons)
		case "/help":
			st, err := b.backend.GetChatStatus(ctx, chatID)
			if err == nil && st.OpsAuthorized {
				return b.replyHTML(ctx, botToken, chatID, msg.HelpGroupOps)
			}
			return b.reply(ctx, botToken, chatID, msg.PrivateChatOnly)
		case "/bind":
			if msgObj.MessageID > 0 {
				_ = b.telegram.DeleteMessage(ctx, botToken, chatID, msgObj.MessageID)
			}
			return b.reply(ctx, botToken, chatID, msg.PrivateChatOnly)
		default:
			return b.reply(ctx, botToken, chatID, msg.PrivateChatOnly)
		}
	}

	switch cmd {
	case "/start":
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "bind_") {
			token := strings.TrimPrefix(fields[1], "bind_")
			return b.handleBindPreview(ctx, botToken, chatID, tgUserID, tgUsername, locale, token)
		}
		return b.sendStartMenu(ctx, botToken, chatID, 0, locale, msg)

	case "/app", "/miniapp":
		return b.sendMiniAppLauncher(ctx, botToken, chatID, msg)

	case "/menu":
		return b.sendStartMenu(ctx, botToken, chatID, 0, locale, msg)

	case "/help":
		return b.replyRoleHelp(ctx, botToken, chatID, msg)

	case "/bind":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, msg.BindUsage)
		}
		return b.handleBindPreview(ctx, botToken, chatID, tgUserID, tgUsername, locale, fields[1])

	case "/ops", "/status":
		outText, buttons, err := b.formatOpsStatus(ctx, chatID, true, msg)
		if err != nil {
			if errors.Is(err, ErrUnauthorizedOps) || !b.isOpsChat(chatID) {
				return b.reply(ctx, botToken, chatID, msg.OpsUnauthorized)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.OpsFailed, err.Error()))
		}
		return b.replyWithButtonsHTML(ctx, botToken, chatID, outText, buttons)
	}

	// Unbound user allowlist: block all remaining commands until bound.
	st, stErr := b.backend.GetChatStatus(ctx, chatID)
	if stErr != nil || (len(st.Mailboxes) == 0 && !st.HasPanel) {
		return b.sendBindRequired(ctx, botToken, chatID, msg)
	}

	if cmd == "/unbind" {
		target := ""
		if len(fields) >= 2 {
			target = fields[1]
		}
		res, err := b.backend.Unbind(ctx, UnbindRequest{
			TelegramChatID: chatID,
			Target:         target,
		})
		if err != nil {
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.UnbindFailed, err.Error()))
		}
		outLocale := fallbackStr(res.Locale, locale)
		outMsg := msgBundle(outLocale)
		if res.RemovedCount == 0 {
			return b.reply(ctx, botToken, chatID, outMsg.UnbindNone)
		}
		if freshSt, err := b.backend.GetChatStatus(ctx, chatID); err == nil {
			b.syncChatCommands(ctx, botToken, chatID, outLocale, freshSt)
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(outMsg.UnbindSuccess, res.RemovedCount))
	}

	// Dual-identity separation: mailbox commands require at least one bound mailbox.
	if len(st.Mailboxes) == 0 {
		switch cmd {
		case "/inbox", "/mailboxes", "/use", "/compose", "/send", "/cancel":
			return b.sendBindRequired(ctx, botToken, chatID, msg)
		default:
			return b.reply(ctx, botToken, chatID, msg.UnknownCommand)
		}
	}

	switch cmd {
	case "/inbox":
		return b.renderInboxCard(ctx, botToken, chatID, 0, 0, 0, false, msg)

	case "/mailboxes":
		return b.renderMailboxesCard(ctx, botToken, chatID, 0, 0, msg)

	case "/use":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, msg.UseUsage)
		}
		mb, err := b.backend.UseMailbox(ctx, UseMailboxRequest{
			TelegramChatID: chatID,
			Email:          fields[1],
		})
		if err != nil {
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.UseFailed, err.Error()))
		}
		outMsg := msgBundle(fallbackStr(mb.Locale, locale))
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(outMsg.UseSuccess, mb.MailboxAddress))

	case "/cancel":
		if err := b.backend.DeleteSession(ctx, chatID); err != nil {
			return b.reply(ctx, botToken, chatID, msg.CancelNone)
		}
		return b.reply(ctx, botToken, chatID, msg.CancelSuccess)

	case "/compose", "/send":
		raw := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
		parts := strings.SplitN(raw, "|", 3)
		if len(parts) != 3 {
			var rows [][]InlineButton
			if btn := b.miniAppButton(msg.BtnOpenMiniApp, "tab=compose"); btn != nil {
				rows = append(rows, []InlineButton{*btn})
			}
			return b.replyWithButtons(ctx, botToken, chatID, msg.ComposeUsage, rows)
		}
		var to []string
		for _, addr := range strings.Split(parts[0], ",") {
			if a := strings.TrimSpace(addr); a != "" {
				to = append(to, a)
			}
		}
		subject := strings.TrimSpace(parts[1])
		body := strings.TrimSpace(parts[2])
		if len(to) == 0 || subject == "" || body == "" {
			return b.reply(ctx, botToken, chatID, msg.ComposeUsage)
		}
		res, err := b.backend.SendMail(ctx, SendMailRequest{
			TelegramChatID: chatID,
			To:             to,
			Subject:        subject,
			Body:           body,
		})
		if err != nil {
			if errors.Is(err, ErrPolicyDenied) {
				return b.reply(ctx, botToken, chatID, msg.SendDisabled)
			}
			if errors.Is(err, ErrNotBound) {
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.SendFailed, err.Error()))
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.SendSuccess, res.MessageID))

	default:
		return b.reply(ctx, botToken, chatID, msg.UnknownCommand)
	}
}

func (b *Bot) handleBindPreview(ctx context.Context, botToken string, chatID, tgUserID int64, tgUsername, fallbackLocale, token string) error {
	trimmed := strings.TrimSpace(token)
	prev, err := b.backend.PreviewBindToken(ctx, trimmed)
	msg := msgBundle(fallbackStr(prev.Locale, fallbackLocale))
	if err != nil {
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.BindFailed, err.Error()))
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	confirmID := hex.EncodeToString(rnd[:])
	now := b.nowFunc()
	b.mu.Lock()
	for k, v := range b.pendingBinds {
		if now.After(v.ExpiresAt) {
			delete(b.pendingBinds, k)
		}
	}
	b.pendingBinds[confirmID] = pendingBindEntry{
		Token:     trimmed,
		ChatID:    chatID,
		TGUserID:  tgUserID,
		Username:  tgUsername,
		Locale:    fallbackStr(prev.Locale, fallbackLocale),
		Preview:   prev,
		ExpiresAt: now.Add(10 * time.Minute),
	}
	b.mu.Unlock()

	var lines []string
	lines = append(lines, msg.BindPreviewTitle)
	if prev.Kind == "panel" {
		target := fallbackStr(prev.Email, prev.DisplayName)
		lines = append(lines, fmt.Sprintf(msg.BindPreviewPanel, escHTML(target)))
		lines = append(lines, msg.BindPreviewCapsPanel)
	} else {
		lines = append(lines, fmt.Sprintf(msg.BindPreviewMailbox, escHTML(prev.MailboxAddress)))
		lines = append(lines, msg.BindPreviewCapsMail)
	}
	if !prev.ExpiresAt.IsZero() {
		lines = append(lines, fmt.Sprintf(msg.BindPreviewExpires, escHTML(prev.ExpiresAt.UTC().Format(time.RFC3339))))
	}

	buttons := [][]InlineButton{
		{
			{Text: msg.BtnConfirmBind, CallbackData: "bind:y:" + confirmID},
			{Text: msg.BtnCancelBind, CallbackData: "bind:n:" + confirmID},
		},
	}
	return b.replyWithButtonsHTML(ctx, botToken, chatID, strings.Join(lines, "\n"), buttons)
}

func (b *Bot) handleConversationalReply(ctx context.Context, botToken string, chatID int64, locale string, sess *ChatSession, body string) error {
	msg := msgBundle(locale)
	res, err := b.backend.SendMail(ctx, SendMailRequest{
		TelegramChatID:   chatID,
		MailboxID:        sess.MailboxID,
		To:               nonEmptySlice(sess.ReplyToAddress),
		Subject:          sess.ReplySubject,
		Body:             body,
		ReplyFolder:      sess.ReplyFolder,
		ReplyUID:         sess.ReplyUID,
		ReplyUIDValidity: sess.ReplyUIDValidity,
	})
	if err != nil {
		if errors.Is(err, ErrPolicyDenied) {
			_ = b.backend.DeleteSession(ctx, chatID)
			return b.reply(ctx, botToken, chatID, msg.SendDisabled)
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReplyFailed, err.Error()))
	}
	_ = b.backend.DeleteSession(ctx, chatID)
	return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReplySent, res.MessageID))
}

func (b *Bot) handleCallback(ctx context.Context, cb *TelegramCallbackQuery) error {
	if cb.Message == nil {
		return nil
	}
	botToken := b.currentBotToken()
	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID
	locale := b.resolveChatLocale(ctx, chatID, &cb.From)
	msg := msgBundle(locale)

	parts := strings.Split(cb.Data, ":")
	if len(parts) < 2 {
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
	}

	isOpsCallback := parts[0] == "ops" || (parts[0] == "menu" && parts[1] == "ops")
	if !isOpsCallback {
		if !isPrivateChat(cb.Message) {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.PrivateChatOnly)
		}
		if cb.From.ID != 0 && cb.From.ID != chatID {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
	}

	switch parts[0] {
	case "bind":
		if len(parts) < 3 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		confirmID := parts[2]
		b.mu.Lock()
		entry, ok := b.pendingBinds[confirmID]
		authorized := ok && entry.ChatID == chatID && (entry.TGUserID == 0 || cb.From.ID == 0 || cb.From.ID == entry.TGUserID)
		if authorized {
			delete(b.pendingBinds, confirmID)
		}
		b.mu.Unlock()

		if !authorized || b.nowFunc().After(entry.ExpiresAt) {
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindExpiredOrInvalid)
			if ok && entry.ChatID == chatID && b.nowFunc().After(entry.ExpiresAt) {
				return b.replyOrEdit(ctx, botToken, chatID, msgID, msg.BindExpiredOrInvalid, nil)
			}
			return nil
		}
		entryMsg := msgBundle(entry.Locale)
		if parts[1] == "n" {
			_ = b.backend.CancelBindToken(ctx, entry.Token)
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, entryMsg.BindCancelled)
			return b.replyOrEdit(ctx, botToken, chatID, msgID, entryMsg.BindCancelled, nil)
		}
		if parts[1] != "y" {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}

		res, err := b.backend.ConsumeBindToken(ctx, BindConsumeRequest{
			Token:            entry.Token,
			TelegramChatID:   chatID,
			TelegramUserID:   entry.TGUserID,
			TelegramUsername: entry.Username,
		})
		outLocale := fallbackStr(res.Locale, entry.Locale)
		outMsg := msgBundle(outLocale)
		if err != nil {
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(outMsg.BindFailed, err.Error()))
			return b.replyOrEdit(ctx, botToken, chatID, msgID, fmt.Sprintf(outMsg.BindFailed, err.Error()), nil)
		}
		if freshSt, stErr := b.backend.GetChatStatus(ctx, chatID); stErr == nil {
			b.syncChatCommands(ctx, botToken, chatID, outLocale, freshSt)
		}
		var rows [][]InlineButton
		if btn := b.miniAppButton(outMsg.BtnOpenMiniApp, ""); btn != nil && res.Kind != "panel" {
			rows = append(rows, []InlineButton{*btn})
		}
		if res.Kind == "panel" {
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, outMsg.BindPanelSuccess)
			return b.replyOrEdit(ctx, botToken, chatID, msgID, outMsg.BindPanelSuccess, rows)
		}
		addr := fallbackStr(res.MailboxAddress, entry.Preview.MailboxAddress)
		text := fmt.Sprintf(outMsg.BindMailboxSuccess, addr)
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, text)
		return b.replyOrEdit(ctx, botToken, chatID, msgID, text, rows)

	case "menu":
		switch parts[1] {
		case "home":
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.MenuUpdated)
			return b.sendStartMenu(ctx, botToken, chatID, msgID, locale, msg)
		case "inbox":
			st, stErr := b.backend.GetChatStatus(ctx, chatID)
			if stErr != nil || len(st.Mailboxes) == 0 {
				_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
			return b.renderInboxCard(ctx, botToken, chatID, msgID, 0, 0, false, msg)
		case "mailboxes":
			st, stErr := b.backend.GetChatStatus(ctx, chatID)
			if stErr != nil || len(st.Mailboxes) == 0 {
				_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, 0, msg)
		case "ops":
			outText, buttons, err := b.formatOpsStatus(ctx, chatID, isPrivateChat(cb.Message), msg)
			if err != nil {
				if errors.Is(err, ErrUnauthorizedOps) || !b.isOpsChat(chatID) {
					return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.OpsUnauthorized)
				}
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.OpsFailed, err.Error()))
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
			return b.replyOrEditHTML(ctx, botToken, chatID, msgID, outText, buttons)
		default:
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}

	case "ops":
		outText, buttons, err := b.formatOpsStatus(ctx, chatID, isPrivateChat(cb.Message), msg)
		if err != nil {
			if errors.Is(err, ErrUnauthorizedOps) || !b.isOpsChat(chatID) {
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.OpsUnauthorized)
			}
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.OpsFailed, err.Error()))
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.MenuUpdated)
		return b.replyOrEditHTML(ctx, botToken, chatID, msgID, outText, buttons)

	case "inb":
		if len(parts) < 3 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		st, stErr := b.backend.GetChatStatus(ctx, chatID)
		if stErr != nil || len(st.Mailboxes) == 0 {
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
			return b.sendBindRequired(ctx, botToken, chatID, msg)
		}
		mbID, _ := strconv.ParseInt(parts[1], 10, 64)
		page, _ := strconv.Atoi(parts[2])
		unreadOnly := len(parts) >= 4 && parts[3] == "1"
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
		return b.renderInboxCard(ctx, botToken, chatID, msgID, mbID, page, unreadOnly, msg)

	case "mb":
		if len(parts) < 3 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		st, stErr := b.backend.GetChatStatus(ctx, chatID)
		if stErr != nil || len(st.Mailboxes) == 0 {
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
			return b.sendBindRequired(ctx, botToken, chatID, msg)
		}
		mbID, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || mbID <= 0 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		switch parts[1] {
		case "def":
			if _, err := b.backend.UseMailbox(ctx, UseMailboxRequest{TelegramChatID: chatID, MailboxID: mbID}); err != nil {
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.UseFailed, err.Error()))
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.MenuUpdated)
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, 0, msg)
		case "mut":
			if len(parts) < 4 {
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
			}
			enable := parts[3] == "1"
			if _, err := b.backend.ToggleMailboxNotify(ctx, chatID, mbID, enable); err != nil {
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.ActionFailed, err.Error()))
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.MenuUpdated)
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, 0, msg)
		case "unb":
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, mbID, msg)
		case "unb_n":
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, "")
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, 0, msg)
		case "unb_y":
			if _, err := b.backend.Unbind(ctx, UnbindRequest{TelegramChatID: chatID, Target: strconv.FormatInt(mbID, 10)}); err != nil {
				return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.UnbindFailed, err.Error()))
			}
			if freshSt, stErr := b.backend.GetChatStatus(ctx, chatID); stErr == nil {
				b.syncChatCommands(ctx, botToken, chatID, locale, freshSt)
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.MenuUpdated)
			return b.renderMailboxesCard(ctx, botToken, chatID, msgID, 0, msg)
		default:
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
	case "sum":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.FetchingSummary)
		res, err := b.backend.SummarizeMail(ctx, ref)
		if err != nil {
			switch {
			case errors.Is(err, ErrNotBound):
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			case errors.Is(err, ErrPolicyDenied):
				return b.reply(ctx, botToken, chatID, msg.AISummaryDisabled)
			case errors.Is(err, ErrQuotaExceeded):
				return b.reply(ctx, botToken, chatID, msg.AISummaryQuotaExceed)
			default:
				return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.AISummaryFailed, err.Error()))
			}
		}
		return b.replyHTML(ctx, botToken, chatID, fmt.Sprintf("<b>%s</b>\n<blockquote>%s</blockquote>", msg.LabelAISummary, escHTML(strings.TrimSpace(res.Summary))))

	case "rd":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.FetchingMessage)
		m, err := b.backend.ReadMail(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrNotBound) {
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			if errors.Is(err, ErrPolicyDenied) {
				return b.reply(ctx, botToken, chatID, msg.ReadDisabled)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReadFailed, err.Error()))
		}
		body := m.BodyText
		truncated := false
		if utf8.RuneCountInString(body) > 3200 {
			body = truncateRunes(body, 3200)
			truncated = true
		}
		text := fmt.Sprintf("<b>%s:</b> %s\n<b>%s:</b> %s\n\n%s",
			escHTML(msg.LabelFrom), escHTML(m.From),
			escHTML(msg.LabelSubject), escHTML(m.Subject),
			escHTML(body),
		)
		if truncated {
			text += fmt.Sprintf("<i>%s</i>", escHTML(msg.BodyTruncatedHint))
		}
		var rows [][]InlineButton
		if btn := b.miniAppButton(msg.BtnOpenMsgMiniApp, fmt.Sprintf("mb=%d&folder=%s&uid=%d", ref.MailboxID, url.QueryEscape(ref.Folder), ref.UID)); btn != nil {
			rows = append(rows, []InlineButton{*btn})
		}
		return b.replyWithButtonsHTML(ctx, botToken, chatID, text, rows)

	case "rp":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		m, err := b.backend.ReadMail(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrNotBound) {
				_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			if errors.Is(err, ErrPolicyDenied) {
				_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.SendDisabled)
				return b.reply(ctx, botToken, chatID, msg.SendDisabled)
			}
			_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReadFailed, err.Error()))
		}
		replySubject := m.Subject
		if !strings.HasPrefix(strings.ToLower(replySubject), "re:") {
			replySubject = "Re: " + replySubject
		}
		if err := b.backend.PutSession(ctx, ChatSession{
			TelegramChatID:   chatID,
			Mode:             "reply",
			TenantID:         m.TenantID,
			MailboxID:        ref.MailboxID,
			ReplyFolder:      ref.Folder,
			ReplyUID:         ref.UID,
			ReplyUIDValidity: ref.UIDValidity,
			ReplyToAddress:   m.From,
			ReplySubject:     replySubject,
		}); err != nil {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.ActionFailed, err.Error()))
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BtnReply)
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReplyPrompt, m.From, replySubject))

	case "ac":
		if len(parts) < 6 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		ref, ok := b.parseMailCallbackRef(chatID, parts[2:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		var actionName, ackText string
		switch parts[1] {
		case "r":
			actionName, ackText = "read", msg.ActionMarkedRead
		case "a":
			actionName, ackText = "archive", msg.ActionArchived
		case "s":
			actionName, ackText = "star", msg.ActionStarred
		case "j":
			actionName, ackText = "spam", msg.ActionSpam
		default:
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		if err := b.backend.MailAction(ctx, actionName, ref); err != nil {
			if errors.Is(err, ErrNotBound) {
				_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.BindRequired)
				return b.sendBindRequired(ctx, botToken, chatID, msg)
			}
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.ActionFailed, err.Error()))
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, ackText)
		if msgID > 0 && strings.TrimSpace(cb.Message.Text) != "" {
			actionCode := parts[1]
			updatedText, doneActions := formatUpdatedMailActionCard(cb.Message.Text, actionCode, msg)
			updatedButtons := b.buildMailActionButtons(actionCode, ref, doneActions, msg)
			_ = b.telegram.EditMessageText(ctx, botToken, EditMessageRequest{
				ChatID:      chatID,
				MessageID:   msgID,
				Text:        updatedText,
				ParseMode:   parseModeHTML,
				Buttons:     updatedButtons,
				DisableLink: true,
			})
		}
		return nil

	case "mfa":
		if len(parts) < 3 {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		approved := parts[1] == "y"
		if err := b.backend.RespondLoginChallenge(ctx, LoginChallengeResponse{
			ChallengeID:    parts[2],
			TelegramChatID: chatID,
			Approved:       approved,
		}); err != nil {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.AuthFailed, err.Error()))
		}
		statusText := msg.AuthDenied
		if approved {
			statusText = msg.AuthApproved
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, statusText)
		if msgID > 0 && strings.TrimSpace(cb.Message.Text) != "" {
			_ = b.telegram.EditMessageText(ctx, botToken, EditMessageRequest{
				ChatID:      chatID,
				MessageID:   msgID,
				Text:        escHTML(cb.Message.Text) + "\n\n<b>" + escHTML(statusText) + "</b>",
				ParseMode:   parseModeHTML,
				DisableLink: true,
			})
		}
		return nil

	default:
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
	}
}

func actionBadgeFor(actionCode string, msg i18nBundle) string {
	switch actionCode {
	case "r":
		return "✓ " + msg.ActionMarkedRead
	case "s":
		return "⭐ " + msg.ActionStarred
	case "a":
		return "📥 " + msg.ActionArchived
	case "j":
		return "🚫 " + msg.ActionSpam
	default:
		return ""
	}
}

func badgeActionCode(badge string) (string, bool) {
	b := strings.TrimSpace(badge)
	for _, bundle := range []i18nBundle{bundleZH, bundleEN} {
		for _, code := range []string{"r", "s", "a", "j"} {
			if b == actionBadgeFor(code, bundle) {
				return code, true
			}
		}
	}
	return "", false
}

func splitActionBadgeFooter(text string) (body string, existingBadges []string, doneActions map[string]bool) {
	doneActions = make(map[string]bool)
	idx := strings.LastIndex(text, "\n\n")
	if idx < 0 {
		return text, nil, doneActions
	}
	footer := strings.TrimSpace(text[idx+2:])
	if footer == "" {
		return text, nil, doneActions
	}
	segs := strings.Split(footer, " · ")
	parsedCodes := make([]string, 0, len(segs))
	for _, seg := range segs {
		code, ok := badgeActionCode(seg)
		if !ok {
			return text, nil, make(map[string]bool)
		}
		parsedCodes = append(parsedCodes, code)
	}
	for _, code := range parsedCodes {
		doneActions[code] = true
	}
	return text[:idx], segs, doneActions
}

func formatUpdatedMailActionCard(existingText, actionCode string, msg i18nBundle) (string, map[string]bool) {
	body, existingBadges, doneActions := splitActionBadgeFooter(existingText)
	newBadge := actionBadgeFor(actionCode, msg)
	if actionCode == "a" || actionCode == "j" {
		doneActions = map[string]bool{actionCode: true}
		return escHTML(body) + "\n\n<i>" + escHTML(newBadge) + "</i>", doneActions
	}
	badges := make([]string, 0, len(existingBadges)+1)
	badges = append(badges, existingBadges...)
	if !doneActions[actionCode] && !slices.Contains(badges, newBadge) {
		badges = append(badges, newBadge)
	}
	doneActions[actionCode] = true
	return escHTML(body) + "\n\n<i>" + escHTML(strings.Join(badges, " · ")) + "</i>", doneActions
}

func (b *Bot) buildMailActionButtons(actionCode string, ref MailRef, doneActions map[string]bool, msg i18nBundle) [][]InlineButton {
	folder := fallbackStr(ref.Folder, "INBOX")

	if actionCode == "a" || actionCode == "j" {
		// The message was moved out of its original folder so its old UID is no longer valid.
		// Point the Mini App button directly to the destination folder instead of a dead UID.
		destFolder := "Archive"
		if actionCode == "j" {
			destFolder = "Spam"
		}
		movedQ := fmt.Sprintf("mb=%d&folder=%s", ref.MailboxID, url.QueryEscape(destFolder))
		if movedBtn := b.miniAppButton(msg.BtnOpenMiniApp, movedQ); movedBtn != nil {
			return [][]InlineButton{{*movedBtn}}
		}
		return [][]InlineButton{}
	}

	q := fmt.Sprintf("mb=%d&folder=%s&uid=%d", ref.MailboxID, url.QueryEscape(folder), ref.UID)
	openBtn := b.miniAppButton(msg.BtnOpenMsgMiniApp, q)

	var triage []InlineButton
	if !doneActions["r"] {
		triage = append(triage, InlineButton{
			Text:         msg.BtnMarkRead,
			CallbackData: b.buildMailCallback("ac:r", ref.MailboxID, folder, ref.UID, ref.UIDValidity),
		})
	}
	if !doneActions["s"] {
		triage = append(triage, InlineButton{
			Text:         msg.BtnStar,
			CallbackData: b.buildMailCallback("ac:s", ref.MailboxID, folder, ref.UID, ref.UIDValidity),
		})
	}
	triage = append(triage,
		InlineButton{
			Text:         msg.BtnArchive,
			CallbackData: b.buildMailCallback("ac:a", ref.MailboxID, folder, ref.UID, ref.UIDValidity),
		},
		InlineButton{
			Text:         msg.BtnSpam,
			CallbackData: b.buildMailCallback("ac:j", ref.MailboxID, folder, ref.UID, ref.UIDValidity),
		},
	)

	rows := [][]InlineButton{triage}
	if openBtn != nil {
		rows = append(rows, []InlineButton{*openBtn})
	}
	return rows
}

func (b *Bot) parseMailCallbackRef(chatID int64, args []string) (MailRef, bool) {
	if len(args) != 4 {
		return MailRef{}, false
	}
	mbID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return MailRef{}, false
	}
	uid, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil {
		return MailRef{}, false
	}
	uv, err := strconv.ParseInt(args[3], 10, 64)
	if err != nil {
		return MailRef{}, false
	}
	return MailRef{
		TelegramChatID: chatID,
		MailboxID:      mbID,
		Folder:         b.folders.Decode(args[1]),
		UID:            uid,
		UIDValidity:    uv,
	}, true
}

func fallbackStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func nonEmptySlice(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return []string{strings.TrimSpace(v)}
}

// HTTPTelegramClient implements TelegramClient against the Telegram Bot HTTP API.
type HTTPTelegramClient struct {
	mu         sync.RWMutex
	baseURL    string
	httpClient *http.Client
}

// NewHTTPTelegramClient creates a Telegram Bot API client.
func NewHTTPTelegramClient(baseURL string, client *http.Client) *HTTPTelegramClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.telegram.org"
	}
	if client == nil {
		client = &http.Client{Timeout: 35 * time.Second}
	}
	return &HTTPTelegramClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: client,
	}
}

// SetBaseURL dynamically updates the Telegram API base URL (e.g. on /internal/reload).
func (c *HTTPTelegramClient) SetBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.TrimSpace(baseURL) == "" {
		c.baseURL = "https://api.telegram.org"
		return
	}
	c.baseURL = strings.TrimRight(baseURL, "/")
}

func (c *HTTPTelegramClient) currentBaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *HTTPTelegramClient) SendMessage(ctx context.Context, botToken string, req SendMessageRequest) error {
	payload := map[string]any{
		"chat_id":                  req.ChatID,
		"text":                     req.Text,
		"disable_web_page_preview": req.DisableLink,
	}
	if strings.TrimSpace(req.ParseMode) != "" {
		payload["parse_mode"] = strings.TrimSpace(req.ParseMode)
	}
	if len(req.Buttons) > 0 {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	}
	return c.postJSON(ctx, botToken, "sendMessage", payload, nil)
}

func (c *HTTPTelegramClient) EditMessageText(ctx context.Context, botToken string, req EditMessageRequest) error {
	payload := map[string]any{
		"chat_id":                  req.ChatID,
		"message_id":               req.MessageID,
		"text":                     req.Text,
		"disable_web_page_preview": req.DisableLink,
	}
	if strings.TrimSpace(req.ParseMode) != "" {
		payload["parse_mode"] = strings.TrimSpace(req.ParseMode)
	}
	if req.Buttons != nil {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	} else {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": [][]InlineButton{},
		}
	}
	return c.postJSON(ctx, botToken, "editMessageText", payload, nil)
}

func (c *HTTPTelegramClient) DeleteMessage(ctx context.Context, botToken string, chatID, messageID int64) error {
	return c.postJSON(ctx, botToken, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}, nil)
}

func (c *HTTPTelegramClient) SetMyCommands(ctx context.Context, botToken, languageCode string, commands []BotCommand) error {
	payload := map[string]any{
		"commands": commands,
	}
	if strings.TrimSpace(languageCode) != "" {
		payload["language_code"] = strings.TrimSpace(languageCode)
	}
	return c.postJSON(ctx, botToken, "setMyCommands", payload, nil)
}

func (c *HTTPTelegramClient) SetChatCommands(ctx context.Context, botToken string, chatID int64, languageCode string, commands []BotCommand) error {
	payload := map[string]any{
		"commands": commands,
		"scope": map[string]any{
			"type":    "chat",
			"chat_id": chatID,
		},
	}
	if strings.TrimSpace(languageCode) != "" {
		payload["language_code"] = strings.TrimSpace(languageCode)
	}
	return c.postJSON(ctx, botToken, "setMyCommands", payload, nil)
}

func (c *HTTPTelegramClient) SetChatMenuButton(ctx context.Context, botToken, text, webAppURL string) error {
	trimmedURL := strings.TrimSpace(webAppURL)
	if trimmedURL == "" {
		return c.postJSON(ctx, botToken, "setChatMenuButton", map[string]any{
			"menu_button": map[string]any{
				"type": "commands",
			},
		}, nil)
	}
	return c.postJSON(ctx, botToken, "setChatMenuButton", map[string]any{
		"menu_button": map[string]any{
			"type": "web_app",
			"text": fallbackStr(text, "urMail"),
			"web_app": map[string]string{
				"url": trimmedURL,
			},
		},
	}, nil)
}

func (c *HTTPTelegramClient) AnswerCallbackQuery(ctx context.Context, botToken, callbackID, text string) error {
	return c.postJSON(ctx, botToken, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	}, nil)
}

func (c *HTTPTelegramClient) GetUpdates(ctx context.Context, botToken string, offset int64, timeoutSec int) ([]TelegramUpdate, error) {
	q := url.Values{}
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	if timeoutSec > 0 {
		q.Set("timeout", strconv.Itoa(timeoutSec))
	}
	endpoint := fmt.Sprintf("%s/bot%s/getUpdates?%s", c.currentBaseURL(), botToken, q.Encode())
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("telegram api getUpdates: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		OK     bool             `json:"ok"`
		Result []TelegramUpdate `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Result, nil
}

func (c *HTTPTelegramClient) postJSON(ctx context.Context, botToken, method string, payload, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/%s", c.currentBaseURL(), botToken, method)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("telegram api %s: status %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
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
