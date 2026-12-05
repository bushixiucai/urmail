package telegrambridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/ai"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
	"github.com/bushixiucai/urmail/internal/webmail"
)

var (
	ErrPolicyDenied    = errors.New("telegrambridge: action denied by tenant content_policy")
	ErrSendDenied      = errors.New("telegrambridge: mailbox is not allowed to send")
	ErrQuotaExceeded   = errors.New("telegrambridge: AI quota exceeded")
	ErrAIUnavailable   = errors.New("telegrambridge: AI provider not configured or disabled")
	ErrInvalidAction   = errors.New("telegrambridge: invalid mail action")
	ErrSecretMissing   = errors.New("telegrambridge: mailbox credential unavailable")
	ErrExcludedFolder  = errors.New("telegrambridge: folder is excluded from monitoring")
)

// PolicyAllows checks whether a tenant content_policy permits an operation:
//   - read: requires full_body or allow_send
//   - summarize: requires summary, full_body, or allow_send
//   - action (read/star/archive/spam): allowed on any enabled binding
//   - send: requires allow_send
func PolicyAllows(policy, op string) bool {
	p := strings.TrimSpace(policy)
	if p == "" {
		p = ContentPolicyNotifyOnly
	}
	switch op {
	case "action":
		return p == ContentPolicyNotifyOnly || p == ContentPolicySummary || p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "summarize":
		return p == ContentPolicySummary || p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "read":
		return p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "send":
		return p == ContentPolicyAllowSend
	default:
		return false
	}
}

// IsExcludedFolder returns true for Junk, Spam, Trash, Deleted Items, Drafts,
// Sent, Sent Messages (case-insensitive) or SPECIAL-USE flags \Junk, \Trash, \Drafts, \Sent.
func IsExcludedFolder(name string, flags []string) bool {
	for _, f := range flags {
		switch strings.ToLower(strings.TrimSpace(f)) {
		case `\junk`, `\trash`, `\drafts`, `\sent`:
			return true
		}
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "junk", "spam", "trash", "deleted items", "drafts", "sent", "sent messages":
		return true
	}
	return false
}

// AttachmentMeta is the metadata-only attachment descriptor (no body bytes).
type AttachmentMeta struct {
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

// MailReadResult is returned by ReadMessage.
type MailReadResult struct {
	TenantID    int64            `json:"tenant_id"`
	MailboxID   int64            `json:"mailbox_id"`
	Folder      string           `json:"folder"`
	UID         uint32           `json:"uid"`
	UIDValidity uint32           `json:"uid_validity"`
	Subject     string           `json:"subject"`
	From        []webmail.Address `json:"from"`
	To          []webmail.Address `json:"to,omitempty"`
	Cc          []webmail.Address `json:"cc,omitempty"`
	Date        *time.Time       `json:"date,omitempty"`
	MessageID   string           `json:"message_id,omitempty"`
	Text        string           `json:"text"`
	HTML        string           `json:"html,omitempty"`
	Attachments []AttachmentMeta `json:"attachments,omitempty"`
}

// MailSummarizeResult is returned by SummarizeMessage.
type MailSummarizeResult struct {
	TenantID    int64           `json:"tenant_id"`
	MailboxID   int64           `json:"mailbox_id"`
	Folder      string          `json:"folder"`
	UID         uint32          `json:"uid"`
	Subject     string          `json:"subject"`
	Summary     json.RawMessage `json:"summary"`
	Model       string          `json:"model,omitempty"`
}

// MailOps executes real IMAP, SMTP, and AI operations on behalf of bound Telegram users.
type MailOps struct {
	Store             *Store
	Dialer            webmail.Dialer
	Submitter         webmail.Submitter
	MaySend           func(context.Context, int64, int64) (bool, error)
	Secrets           SecretsBox
	AICloudEndpoints  []string
	AILocalEndpoints  []string
	AIProviderFactory func(store.AiProviderConfigs) (ai.Provider, error)
}

func (m *MailOps) unsealSecret(sealed string) (string, error) {
	if strings.TrimSpace(sealed) == "" || m.Secrets == nil {
		return "", ErrSecretMissing
	}
	plain, err := m.Secrets.DecryptString(sealed)
	if err != nil || strings.TrimSpace(plain) == "" {
		return "", ErrSecretMissing
	}
	return plain, nil
}

func (m *MailOps) dialBinding(ctx context.Context, b *MailboxBinding) (webmail.Client, string, error) {
	if m.Dialer == nil {
		return nil, "", errors.New("telegrambridge: IMAP dialer not configured")
	}
	secret, err := m.unsealSecret(b.SealedMailSecret)
	if err != nil {
		return nil, "", err
	}
	client, err := m.Dialer.Dial(ctx, b.MailboxAddress, secret)
	if err != nil {
		return nil, "", err
	}
	return client, secret, nil
}

// ReadMessage fetches full message body + attachment metadata when content_policy allows.
func (m *MailOps) ReadMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailReadResult, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	if !PolicyAllows(b.ContentPolicy, "read") {
		return nil, ErrPolicyDenied
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	msg, err := client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}
	atts := make([]AttachmentMeta, 0, len(msg.Attachments))
	for _, a := range msg.Attachments {
		if a.Inline {
			continue
		}
		atts = append(atts, AttachmentMeta{
			Filename:  a.Filename,
			SizeBytes: a.Size,
		})
	}
	return &MailReadResult{
		TenantID:    b.TenantID,
		MailboxID:   b.MailboxID,
		Folder:      folder,
		UID:         msg.UID,
		UIDValidity: msg.UIDValidity,
		Subject:     msg.Subject,
		From:        msg.From,
		To:          msg.To,
		Cc:          msg.Cc,
		Date:        msg.Date,
		MessageID:   msg.MessageID,
		Text:        msg.Text,
		HTML:        msg.HTML,
		Attachments: atts,
	}, nil
}

// SummarizeMessage generates an AI summary for a message when content_policy and AI quota allow.
func (m *MailOps) SummarizeMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailSummarizeResult, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	if !PolicyAllows(b.ContentPolicy, "summarize") {
		return nil, ErrPolicyDenied
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}

	providerCfg, provider, err := m.resolveAIProvider(ctx, b.TenantID, b.MailboxID)
	if err != nil {
		return nil, err
	}

	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	msg, err := client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}

	body := strings.TrimSpace(msg.Text)
	if body == "" {
		body = strings.TrimSpace(msg.HTML)
	}
	if len(body) > 65536 {
		body = body[:65536]
	}
	if body == "" {
		body = msg.Subject
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("telegrambridge: message has no summarizable content")
	}

	fromStr := ""
	if len(msg.From) > 0 {
		fromStr = msg.From[0].Email
	}
	input := ai.OperationInput{
		Operation:   "summarize",
		Subject:     msg.Subject,
		From:        fromStr,
		Body:        body,
		LengthLimit: 3,
	}
	req, err := ai.StructuredRequest(input)
	if err != nil {
		return nil, err
	}
	req.Model = providerCfg.Model

	callCtx, cancel := context.WithTimeout(ctx, ai.OperationCallTimeout("summarize"))
	defer cancel()
	raw, _, _, err := ai.CompleteValidated(callCtx, provider, "summarize", req, ai.StructuredParams(input))
	if err != nil {
		return nil, err
	}

	return &MailSummarizeResult{
		TenantID:  b.TenantID,
		MailboxID: b.MailboxID,
		Folder:    folder,
		UID:       msg.UID,
		Subject:   msg.Subject,
		Summary:   raw,
		Model:     providerCfg.Model,
	}, nil
}

func (m *MailOps) resolveAIProvider(ctx context.Context, tenantID, mailboxID int64) (store.AiProviderConfigs, ai.Provider, error) {
	if m.Store == nil || m.Store.PlatformPool == nil {
		return store.AiProviderConfigs{}, nil, ErrAIUnavailable
	}
	pCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	q := db.Queries(m.Store.PlatformPool)
	cfg, err := q.PlatformGetAIProvider(pCtx, tenantID)
	if err != nil || !cfg.Enabled {
		return store.AiProviderConfigs{}, nil, ErrAIUnavailable
	}

	// Enforce tenant/mailbox AI call quota when limits are configured.
	now := m.Store.now()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	usage, uErr := q.PlatformAIQuotaUsage(pCtx, store.PlatformAIQuotaUsageParams{
		TenantID:          tenantID,
		MailboxID:         mailboxID,
		IndependentWindow: false,
		PeriodStart:       timeutil.Micro(start),
		PeriodEnd:         timeutil.Micro(end),
	})
	if uErr == nil {
		if cfg.NonplatformCallLimit > 0 && usage.CallsUsed >= cfg.NonplatformCallLimit {
			return cfg, nil, ErrQuotaExceeded
		}
		if cfg.NonplatformMailboxCallLimit > 0 && usage.MailboxCallsUsed >= cfg.NonplatformMailboxCallLimit {
			return cfg, nil, ErrQuotaExceeded
		}
	}

	if m.AIProviderFactory != nil {
		p, fErr := m.AIProviderFactory(cfg)
		return cfg, p, fErr
	}
	cred := ""
	if cfg.Provider != ai.ProviderOllama {
		if m.Secrets == nil {
			return cfg, nil, ErrAIUnavailable
		}
		cred, err = m.Secrets.DecryptString(cfg.EncryptedKey)
		if err != nil {
			return cfg, nil, ErrAIUnavailable
		}
	}
	p, err := ai.ConfiguredProvider(cfg.Provider, cfg.Endpoint, cfg.Model, cred, m.AICloudEndpoints, m.AILocalEndpoints)
	return cfg, p, err
}

// PerformAction executes read, star, archive, or spam on a bound mailbox message.
func (m *MailOps) PerformAction(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, action string) error {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !PolicyAllows(b.ContentPolicy, "action") {
		return ErrPolicyDenied
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	switch strings.ToLower(strings.TrimSpace(action)) {
	case "read":
		return client.SetFlags(ctx, folder, []uint32{uid}, []string{`\Seen`}, nil)
	case "star":
		return client.SetFlags(ctx, folder, []uint32{uid}, []string{`\Flagged`}, nil)
	case "archive":
		dest := findSpecialFolder(ctx, client, `\Archive`, "Archive")
		_, err = client.MoveMessages(ctx, folder, []uint32{uid}, dest)
		return err
	case "spam":
		dest := findSpecialFolder(ctx, client, `\Junk`, "Junk")
		_, err = client.MoveMessages(ctx, folder, []uint32{uid}, dest)
		return err
	default:
		return ErrInvalidAction
	}
}

func findSpecialFolder(ctx context.Context, client webmail.Client, flagName, fallback string) string {
	folders, err := client.ListFolders(ctx)
	if err != nil {
		return fallback
	}
	for _, f := range folders {
		for _, fl := range f.Flags {
			if strings.EqualFold(strings.TrimSpace(fl), flagName) {
				return f.Name
			}
		}
	}
	for _, f := range folders {
		if strings.EqualFold(f.Name, fallback) || (fallback == "Junk" && strings.EqualFold(f.Name, "Spam")) {
			return f.Name
		}
	}
	return fallback
}

// SendMessage submits an email via SMTP and saves a copy in Sent.
func (m *MailOps) SendMessage(ctx context.Context, chatID, tenantID, mailboxID int64, to []string, subject, text, inReplyTo string) error {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !PolicyAllows(b.ContentPolicy, "send") {
		return ErrPolicyDenied
	}
	if m.MaySend != nil {
		allowed, mErr := m.MaySend(ctx, b.TenantID, b.MailboxID)
		if mErr != nil {
			return mErr
		}
		if !allowed {
			return ErrSendDenied
		}
	}
	if m.Submitter == nil {
		return errors.New("telegrambridge: SMTP submitter not configured")
	}
	secret, err := m.unsealSecret(b.SealedMailSecret)
	if err != nil {
		return err
	}

	out := webmail.Outgoing{
		From:      b.MailboxAddress,
		To:        to,
		Subject:   subject,
		Text:      text,
		InReplyTo: inReplyTo,
		Date:      m.Store.now(),
	}
	sub, err := m.Submitter.Send(ctx, b.MailboxAddress, secret, out)
	if err != nil {
		return err
	}

	if m.Dialer != nil && len(sub.Raw) > 0 {
		if client, dErr := m.Dialer.Dial(ctx, b.MailboxAddress, secret); dErr == nil {
			defer func() { _ = client.Close() }()
			_, _ = client.SaveSentCopy(ctx, sub.Raw)
		}
	}
	return nil
}

// ExtractAttachmentMeta returns metadata-only descriptors (filename + size_bytes).
func ExtractAttachmentMeta(atts []webmail.AttachmentMeta) []AttachmentMeta {
	out := make([]AttachmentMeta, 0, len(atts))
	for _, a := range atts {
		if a.Inline {
			continue
		}
		out = append(out, AttachmentMeta{
			Filename:  a.Filename,
			SizeBytes: a.Size,
		})
	}
	return out
}

// BuildMessageReceivedPayload constructs the metadata-only message.received.v1
// outbox event payload (headers + attachment filename/size_bytes ONLY, no body).
func BuildMessageReceivedPayload(b MailboxBinding, folder string, msg *webmail.Message) map[string]any {
	fromAddr := ""
	fromName := ""
	if len(msg.From) > 0 {
		fromAddr = msg.From[0].Email
		fromName = msg.From[0].Name
	}
	payload := map[string]any{
		"tenant_id":       b.TenantID,
		"mailbox_id":      b.MailboxID,
		"mailbox_address": b.MailboxAddress,
		"telegram_chat_id": b.TelegramChatID,
		"locale":          b.Locale,
		"folder":          folder,
		"uid":             msg.UID,
		"uid_validity":    msg.UIDValidity,
		"from":            fromAddr,
		"from_name":       fromName,
		"subject":         msg.Subject,
		"message_id":      msg.MessageID,
		"content_policy":  b.ContentPolicy,
		"auto_summary":    b.AutoSummaryOnMatch,
		"attachments":     ExtractAttachmentMeta(msg.Attachments),
	}
	if msg.Date != nil {
		payload["date"] = msg.Date.UTC().Format(time.RFC3339)
	}
	return payload
}

// ValidateSafeSummaryText is a helper for formatting/logging without leaking raw bodies.
func ValidateSafeSummaryText(s string) string {
	return fmt.Sprintf("len=%d", len(s))
}
