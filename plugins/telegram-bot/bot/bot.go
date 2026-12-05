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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxCallbackDataBytes = 64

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
	PlatformOpsChatIDs []int64

	Telegram TelegramClient
	Backend  BackendClient
	Now      func() time.Time
}

// Bot implements the urMail.cn Telegram Bot command, callback, and event handlers.
type Bot struct {
	mu            sync.RWMutex
	botToken      string
	mode          string
	webhookSecret string
	opsSet        map[int64]struct{}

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
		opsSet:        opsSet,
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

// ApplyRuntimeConfig updates the bot's active token, mode, webhook secret, and ops chat IDs.
func (b *Bot) ApplyRuntimeConfig(rc RuntimeConfig) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.botToken = strings.TrimSpace(rc.BotToken)
	b.mode = normalizeMode(rc.Mode)
	b.webhookSecret = strings.TrimSpace(rc.WebhookSecret)
	if rc.OpsChatIDs != nil {
		opsSet := make(map[int64]struct{}, len(rc.OpsChatIDs))
		for _, id := range rc.OpsChatIDs {
			opsSet[id] = struct{}{}
		}
		b.opsSet = opsSet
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

	dc, err := b.backend.GetDispatchContext(ctx, ev.Type, ev.TenantID, ev.UserID, mailboxID)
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

		var lines []string
		lines = append(lines, msg.NewEmailTitle)
		if toAddr != "" {
			lines = append(lines, fmt.Sprintf("%s: %s", msg.LabelTo, toAddr))
		}
		lines = append(lines, fmt.Sprintf("%s: %s", msg.LabelFrom, data.From))
		lines = append(lines, fmt.Sprintf("%s: %s", msg.LabelSubject, data.Subject))
		lines = append(lines, fmt.Sprintf("%s: %s", msg.LabelFolder, folder))

		if len(data.Attachments) > 0 {
			attParts := make([]string, 0, len(data.Attachments))
			for _, att := range data.Attachments {
				attParts = append(attParts, fmt.Sprintf("%s (%s)", att.Filename, formatBytesHuman(att.SizeBytes)))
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
				lines = append(lines, "", msg.LabelAISummary+": "+res.Summary)
			} else if errors.Is(err, ErrQuotaExceeded) {
				lines = append(lines, "", msg.AISummaryQuotaExceed)
			}
		}

		var buttons [][]InlineButton
		var row1 []InlineButton
		if policy.AllowsSummary() {
			row1 = append(row1, InlineButton{
				Text:         msg.BtnAISummary,
				CallbackData: b.buildMailCallback("sum", binding.MailboxID, folder, data.UID, data.UIDValidity),
			})
		}
		if policy.AllowsFullBody() {
			row1 = append(row1, InlineButton{
				Text:         msg.BtnRead,
				CallbackData: b.buildMailCallback("rd", binding.MailboxID, folder, data.UID, data.UIDValidity),
			})
		}
		if policy.AllowsSend() {
			row1 = append(row1, InlineButton{
				Text:         msg.BtnReply,
				CallbackData: b.buildMailCallback("rp", binding.MailboxID, folder, data.UID, data.UIDValidity),
			})
		}
		if len(row1) > 0 {
			buttons = append(buttons, row1)
		}

		buttons = append(buttons, []InlineButton{
			{Text: msg.BtnMarkRead, CallbackData: b.buildMailCallback("ac:r", binding.MailboxID, folder, data.UID, data.UIDValidity)},
			{Text: msg.BtnArchive, CallbackData: b.buildMailCallback("ac:a", binding.MailboxID, folder, data.UID, data.UIDValidity)},
			{Text: msg.BtnStar, CallbackData: b.buildMailCallback("ac:s", binding.MailboxID, folder, data.UID, data.UIDValidity)},
			{Text: msg.BtnSpam, CallbackData: b.buildMailCallback("ac:j", binding.MailboxID, folder, data.UID, data.UIDValidity)},
		})

		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID:      binding.TelegramChatID,
			Text:        strings.Join(lines, "\n"),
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
			"%s\n%s: %s\n%s: %s\n%s: %s\n%s: %d\n%s: %s",
			msg.LoginAnomalyTitle,
			msg.LabelAccount, data.Email,
			msg.LabelIP, data.IP,
			msg.LabelLocation, fallbackStr(data.Location, msg.UnknownValue),
			msg.LabelAttempts, data.Attempts,
			msg.LabelReason, data.Reason,
		)
		_ = b.telegram.SendMessage(ctx, botToken, SendMessageRequest{ChatID: chatID, Text: text})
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
			"%s\n%s: %s\n%s: %s\n%s: %s\n%s: %s",
			msg.LoginChallengeTitle,
			msg.LabelAccount, data.Email,
			msg.LabelIP, data.IP,
			msg.LabelLocation, fallbackStr(data.Location, msg.UnknownValue),
			msg.LabelDevice, fallbackStr(data.UserAgent, msg.UnknownValue),
		)
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{
			ChatID: pb.TelegramChatID,
			Text:   text,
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
			return fmt.Sprintf("%s\n%s: %s\n%s: %s\n%s: %s",
				msg.TenantDNSAlert, msg.LabelDomain, d.Domain, msg.LabelRecord, d.RecordType, msg.LabelError, d.Error), nil
		case EventQuotaWarning:
			var d QuotaWarningData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return "", fmt.Errorf("decode %s: %w", ev.Type, err)
			}
			return strings.TrimSpace(fmt.Sprintf("%s\n%s: %s\n%s: %.1f%%\n%s",
				msg.TenantQuotaAlert, msg.LabelResource, d.Resource, msg.LabelUsage, d.UsedPercent, d.Detail)), nil
		case EventBounceRateHigh:
			var d BounceRateHighData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return "", fmt.Errorf("decode %s: %w", ev.Type, err)
			}
			return fmt.Sprintf("%s\n%s: %s\n%s: %.2f%% (%s)",
				msg.TenantBounceAlert, msg.LabelDomain, d.Domain, msg.LabelRate, d.BounceRate, d.Window), nil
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
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{ChatID: pb.TelegramChatID, Text: text}); err != nil && firstErr == nil {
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
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{ChatID: chatID, Text: text}); err != nil && firstErr == nil {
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
		text := fmt.Sprintf("%s\n%s: %s\n%s: %s",
			msg.PlatformBackupAlert, msg.LabelTarget, data.Target, msg.LabelError, data.Error)
		if err := b.telegram.SendMessage(ctx, botToken, SendMessageRequest{ChatID: chatID, Text: text}); err != nil && firstErr == nil {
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

func (b *Bot) handleMessage(ctx context.Context, msgObj *TelegramMessage) error {
	text := strings.TrimSpace(msgObj.Text)
	if text == "" {
		return nil
	}
	botToken := b.currentBotToken()
	chatID := msgObj.Chat.ID
	var tgUserID int64
	var tgUsername string
	if msgObj.From != nil {
		tgUserID = msgObj.From.ID
		tgUsername = msgObj.From.Username
	}
	locale := b.resolveChatLocale(ctx, chatID, msgObj.From)
	msg := msgBundle(locale)

	// Non-command text: check if there is an active conversational reply session.
	if !strings.HasPrefix(text, "/") {
		sess, err := b.backend.GetSession(ctx, chatID)
		if err == nil && sess != nil && sess.Mode == "reply" {
			return b.handleConversationalReply(ctx, botToken, chatID, locale, sess, text)
		}
		return nil
	}

	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	if idx := strings.IndexByte(cmd, '@'); idx > 0 {
		cmd = cmd[:idx]
	}

	switch cmd {
	case "/start":
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "bind_") {
			token := strings.TrimPrefix(fields[1], "bind_")
			return b.handleBind(ctx, botToken, chatID, tgUserID, tgUsername, locale, token)
		}
		return b.reply(ctx, botToken, chatID, msg.HelpText)

	case "/help":
		return b.reply(ctx, botToken, chatID, msg.HelpText)

	case "/bind":
		if len(fields) < 2 {
			return b.reply(ctx, botToken, chatID, msg.BindUsage)
		}
		return b.handleBind(ctx, botToken, chatID, tgUserID, tgUsername, locale, fields[1])

	case "/mailboxes":
		boxes, err := b.backend.ListMailboxes(ctx, chatID)
		if err != nil {
			return b.reply(ctx, botToken, chatID, msg.MailboxesEmpty)
		}
		if len(boxes) == 0 {
			return b.reply(ctx, botToken, chatID, msg.MailboxesEmpty)
		}
		var sb strings.Builder
		sb.WriteString(msg.MailboxesHeader)
		for _, mb := range boxes {
			sb.WriteString("\n- " + mb.MailboxAddress)
			if mb.IsDefault {
				sb.WriteString(msg.MailboxDefaultTag)
			}
			if !mb.NotifyEnabled {
				sb.WriteString(msg.MailboxNotifyOff)
			}
		}
		return b.reply(ctx, botToken, chatID, sb.String())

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

	case "/unbind":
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
		outMsg := msgBundle(fallbackStr(res.Locale, locale))
		if res.RemovedCount == 0 {
			return b.reply(ctx, botToken, chatID, outMsg.UnbindNone)
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(outMsg.UnbindSuccess, res.RemovedCount))

	case "/cancel":
		if err := b.backend.DeleteSession(ctx, chatID); err != nil {
			return b.reply(ctx, botToken, chatID, msg.CancelNone)
		}
		return b.reply(ctx, botToken, chatID, msg.CancelSuccess)

	case "/ops", "/status":
		st, err := b.backend.GetOpsStatus(ctx, chatID)
		if err != nil {
			if errors.Is(err, ErrUnauthorizedOps) || !b.isOpsChat(chatID) {
				return b.reply(ctx, botToken, chatID, msg.OpsUnauthorized)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.OpsFailed, err.Error()))
		}
		var sb strings.Builder
		sb.WriteString(msg.OpsStatusHeader)
		sb.WriteString("\n" + fmt.Sprintf(msg.OpsQueueDepth, st.QueueDepth, st.DeferredCount))
		sb.WriteString("\n" + fmt.Sprintf(msg.OpsLastBackup, st.LastBackupStatus))
		if !st.LastBackupAt.IsZero() {
			sb.WriteString(" (" + st.LastBackupAt.UTC().Format(time.RFC3339) + ")")
		}
		if len(st.ServiceHealth) > 0 {
			sb.WriteString("\n" + msg.OpsServices)
			names := make([]string, 0, len(st.ServiceHealth))
			for svc := range st.ServiceHealth {
				names = append(names, svc)
			}
			sort.Strings(names)
			for _, svc := range names {
				sb.WriteString(fmt.Sprintf("\n- %s: %s", svc, st.ServiceHealth[svc]))
			}
		}
		return b.reply(ctx, botToken, chatID, sb.String())

	case "/compose", "/send":
		raw := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
		parts := strings.SplitN(raw, "|", 3)
		if len(parts) != 3 {
			return b.reply(ctx, botToken, chatID, msg.ComposeUsage)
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
				return b.reply(ctx, botToken, chatID, msg.BindRequired)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.SendFailed, err.Error()))
		}
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.SendSuccess, res.MessageID))

	default:
		return b.reply(ctx, botToken, chatID, msg.UnknownCommand)
	}
}

func (b *Bot) handleBind(ctx context.Context, botToken string, chatID, tgUserID int64, tgUsername, fallbackLocale, token string) error {
	res, err := b.backend.ConsumeBindToken(ctx, BindConsumeRequest{
		Token:            strings.TrimSpace(token),
		TelegramChatID:   chatID,
		TelegramUserID:   tgUserID,
		TelegramUsername: tgUsername,
	})
	msg := msgBundle(fallbackStr(res.Locale, fallbackLocale))
	if err != nil {
		return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.BindFailed, err.Error()))
	}
	if res.Kind == "panel" {
		return b.reply(ctx, botToken, chatID, msg.BindPanelSuccess)
	}
	return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.BindMailboxSuccess, res.MailboxAddress))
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
	locale := b.resolveChatLocale(ctx, chatID, &cb.From)
	msg := msgBundle(locale)

	parts := strings.Split(cb.Data, ":")
	if len(parts) < 2 {
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
	}

	switch parts[0] {
	case "sum":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.FetchingSummary)
		res, err := b.backend.SummarizeMail(ctx, ref)
		if err != nil {
			switch {
			case errors.Is(err, ErrPolicyDenied):
				return b.reply(ctx, botToken, chatID, msg.AISummaryDisabled)
			case errors.Is(err, ErrQuotaExceeded):
				return b.reply(ctx, botToken, chatID, msg.AISummaryQuotaExceed)
			default:
				return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.AISummaryFailed, err.Error()))
			}
		}
		return b.reply(ctx, botToken, chatID, msg.LabelAISummary+":\n"+res.Summary)

	case "rd":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		_ = b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.FetchingMessage)
		m, err := b.backend.ReadMail(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrPolicyDenied) {
				return b.reply(ctx, botToken, chatID, msg.ReadDisabled)
			}
			return b.reply(ctx, botToken, chatID, fmt.Sprintf(msg.ReadFailed, err.Error()))
		}
		text := fmt.Sprintf("%s: %s\n%s: %s\n\n%s", msg.LabelFrom, m.From, msg.LabelSubject, m.Subject, m.BodyText)
		return b.reply(ctx, botToken, chatID, text)

	case "rp":
		ref, ok := b.parseMailCallbackRef(chatID, parts[1:])
		if !ok {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
		}
		m, err := b.backend.ReadMail(ctx, ref)
		if err != nil {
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
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, fmt.Sprintf(msg.ActionFailed, err.Error()))
		}
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, ackText)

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
		if approved {
			return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.AuthApproved)
		}
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.AuthDenied)

	default:
		return b.telegram.AnswerCallbackQuery(ctx, botToken, cb.ID, msg.InvalidAction)
	}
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
	if len(req.Buttons) > 0 {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	}
	return c.postJSON(ctx, botToken, "sendMessage", payload, nil)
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
