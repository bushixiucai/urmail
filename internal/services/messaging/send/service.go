// Package send implements unified dual-mode mail sending, routing between
// authenticated real mailboxes and verified transactional senders.
package send

import (
	"context"
	"errors"
	"fmt"
	netmail "net/mail"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

const (
	// EventDeliverySentV1 is the outbox event type emitted after a
	// transactional message is accepted for delivery.
	EventDeliverySentV1 = "delivery.sent.v1"
)

// Mode identifies which sending pipeline handled a request.
type Mode string

// Supported outbound send modes.
const (
	ModeMailbox       Mode = "mailbox"
	ModeTransactional Mode = "transactional"
)

// Send service sentinel errors.
var (
	ErrInvalidRequest             = errors.New("send: invalid send request")
	ErrUnauthorized               = errors.New("send: unauthorized principal")
	ErrUnauthorizedSender         = errors.New("send: unauthorized or unverified sender address")
	ErrSuppressedRecipient        = errors.New("send: recipient is suppressed")
	ErrSuppressionCheckerRequired = errors.New("send: suppression checker is required")
	ErrRateLimitExceeded          = errors.New("send: transactional per-minute rate limit exceeded")
	ErrDailyQuotaExceeded         = errors.New("send: transactional daily quota exceeded")
	ErrMissingDependency          = errors.New("send: missing required service dependency")
)

// Request describes an outbound email send request.
type Request struct {
	From     string            `json:"from"`
	To       []string          `json:"to"`
	CC       []string          `json:"cc,omitempty"`
	BCC      []string          `json:"bcc,omitempty"`
	Subject  string            `json:"subject"`
	TextBody string            `json:"text_body,omitempty"`
	HTMLBody string            `json:"html_body,omitempty"`
	ReplyTo  string            `json:"reply_to,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// Result describes the outcome of a unified Send call.
type Result struct {
	Mode              Mode   `json:"mode"`
	MessageID         string `json:"message_id"`
	ProviderMessageID string `json:"provider_message_id,omitempty"`
	SentCopyWritten   bool   `json:"sent_copy_written"`
	QuotaCounted      bool   `json:"quota_counted"`
	OutboxEventID     int64  `json:"outbox_event_id,omitempty"`
}

// MailboxRecord represents a tenant's active real mailbox.
type MailboxRecord struct {
	ID       int64
	TenantID int64
	UserID   int64
	Address  string
	Active   bool
}

// TransactionalSenderRecord represents an authorized transactional sender
// under a verified domain.
type TransactionalSenderRecord struct {
	ID              int64
	TenantID        int64
	DomainID        int64
	Address         string
	DomainVerified  bool
	RateLimitPerMin int
	DailyQuota      int
	Enabled         bool
}

// MailboxSendResult is returned by MailboxSender.
type MailboxSendResult struct {
	MessageID       string
	SentCopyWritten bool
	QuotaCounted    bool
}

// TransactionalSendResult is returned by TransactionalSender.
type TransactionalSendResult struct {
	MessageID         string
	ProviderMessageID string
}

// DeliverySentEvent is the payload emitted to the outbox as delivery.sent.v1.
type DeliverySentEvent struct {
	TenantID          int64    `json:"tenant_id"`
	SenderAddress     string   `json:"sender_address"`
	Recipients        []string `json:"recipients"`
	Subject           string   `json:"subject"`
	MessageID         string   `json:"message_id"`
	ProviderMessageID string   `json:"provider_message_id,omitempty"`
	Mode              Mode     `json:"mode"`
}

// Directory resolves sender addresses within a tenant.
type Directory interface {
	LookupMailbox(ctx context.Context, tenantID int64, address string) (*MailboxRecord, error)
	LookupTransactionalSender(ctx context.Context, tenantID int64, address string) (*TransactionalSenderRecord, error)
}

// MailboxSender sends mail through a real mailbox, writing a Sent copy and
// accounting against mailbox quota.
type MailboxSender interface {
	SendMailbox(ctx context.Context, p principal.Principal, mb MailboxRecord, req Request) (MailboxSendResult, error)
}

// TransactionalSender sends mail through the transactional pipeline without
// writing a Sent copy or consuming mailbox quota.
type TransactionalSender interface {
	SendTransactional(ctx context.Context, p principal.Principal, sender TransactionalSenderRecord, req Request) (TransactionalSendResult, error)
}

// RateQuotaLimiter enforces independent per-minute rate limits and daily
// quotas for transactional senders.
type RateQuotaLimiter interface {
	AllowAndConsume(ctx context.Context, sender TransactionalSenderRecord, recipientCount int) error
}

// OutboxPublisher publishes domain events into integration.outbox_events.
type OutboxPublisher interface {
	Publish(ctx context.Context, tenantID int64, eventType string, payload any) (int64, error)
}

// SuppressionChecker reports whether a recipient address is suppressed.
type SuppressionChecker interface {
	IsSuppressed(ctx context.Context, tenantID int64, address string) (bool, error)
}

// Options configures a unified send Service.
type Options struct {
	Directory           Directory
	MailboxSender       MailboxSender
	TransactionalSender TransactionalSender
	SuppressionChecker  SuppressionChecker
	RateQuotaLimiter    RateQuotaLimiter
	Outbox              OutboxPublisher
	Clock               func() time.Time
}

// Service routes outbound messages to either MailboxSender or
// TransactionalSender based on sender identity and authorization.
type Service struct {
	directory     Directory
	mailboxSender MailboxSender
	txSender      TransactionalSender
	suppression   SuppressionChecker
	rateQuota     RateQuotaLimiter
	outbox        OutboxPublisher
	now           func() time.Time
}

// New constructs a unified send Service.
func New(opts Options) (*Service, error) {
	if opts.Directory == nil {
		return nil, fmt.Errorf("%w: directory", ErrMissingDependency)
	}
	if opts.MailboxSender == nil {
		return nil, fmt.Errorf("%w: mailbox sender", ErrMissingDependency)
	}
	if opts.TransactionalSender == nil {
		return nil, fmt.Errorf("%w: transactional sender", ErrMissingDependency)
	}
	if opts.Outbox == nil {
		return nil, fmt.Errorf("%w: outbox publisher", ErrMissingDependency)
	}
	now := opts.Clock
	if now == nil {
		now = time.Now
	}
	rq := opts.RateQuotaLimiter
	if rq == nil {
		rq = NewMemoryRateQuotaLimiter(now)
	}
	return &Service{
		directory:     opts.Directory,
		mailboxSender: opts.MailboxSender,
		txSender:      opts.TransactionalSender,
		suppression:   opts.SuppressionChecker,
		rateQuota:     rq,
		outbox:        opts.Outbox,
		now:           now,
	}, nil
}

// Send routes req to MailboxSender or TransactionalSender depending on whether
// req.From resolves to an active mailbox owned/authorized by p, or an
// enabled transactional sender under a verified domain.
func (s *Service) Send(ctx context.Context, p principal.Principal, req Request) (Result, error) {
	if p.TenantID <= 0 {
		return Result{}, ErrUnauthorized
	}

	normalized, allRecipients, err := normalizeAndValidateRequest(req)
	if err != nil {
		return Result{}, err
	}

	mb, err := s.directory.LookupMailbox(ctx, p.TenantID, normalized.From)
	if err == nil && mb != nil && mb.Active {
		if mb.TenantID != p.TenantID || !isAuthorizedForMailbox(p, *mb) {
			return Result{}, ErrUnauthorizedSender
		}
		if s.suppression != nil {
			if err := s.checkSuppressions(ctx, p.TenantID, allRecipients); err != nil {
				return Result{}, err
			}
		}
		res, err := s.mailboxSender.SendMailbox(ctx, p, *mb, normalized)
		if err != nil {
			return Result{}, err
		}
		return Result{
			Mode:            ModeMailbox,
			MessageID:       res.MessageID,
			SentCopyWritten: res.SentCopyWritten,
			QuotaCounted:    res.QuotaCounted,
		}, nil
	}

	txSender, err := s.directory.LookupTransactionalSender(ctx, p.TenantID, normalized.From)
	if err != nil || txSender == nil {
		return Result{}, ErrUnauthorizedSender
	}
	if txSender.TenantID != p.TenantID || !txSender.Enabled || !txSender.DomainVerified {
		return Result{}, ErrUnauthorizedSender
	}
	if !isAuthorizedForTransactional(p) {
		return Result{}, ErrUnauthorizedSender
	}
	if s.suppression == nil {
		return Result{}, ErrSuppressionCheckerRequired
	}
	if err := s.checkSuppressions(ctx, p.TenantID, allRecipients); err != nil {
		return Result{}, err
	}
	if err := s.rateQuota.AllowAndConsume(ctx, *txSender, len(allRecipients)); err != nil {
		return Result{}, err
	}

	txRes, err := s.txSender.SendTransactional(ctx, p, *txSender, normalized)
	if err != nil {
		return Result{}, err
	}

	eventID, err := s.outbox.Publish(ctx, p.TenantID, EventDeliverySentV1, DeliverySentEvent{
		TenantID:          p.TenantID,
		SenderAddress:     txSender.Address,
		Recipients:        allRecipients,
		Subject:           normalized.Subject,
		MessageID:         txRes.MessageID,
		ProviderMessageID: txRes.ProviderMessageID,
		Mode:              ModeTransactional,
	})
	if err != nil {
		return Result{}, fmt.Errorf("send: publish delivery.sent.v1: %w", err)
	}

	return Result{
		Mode:              ModeTransactional,
		MessageID:         txRes.MessageID,
		ProviderMessageID: txRes.ProviderMessageID,
		SentCopyWritten:   false,
		QuotaCounted:      false,
		OutboxEventID:     eventID,
	}, nil
}

func (s *Service) checkSuppressions(ctx context.Context, tenantID int64, recipients []string) error {
	for _, rcpt := range recipients {
		suppressed, err := s.suppression.IsSuppressed(ctx, tenantID, rcpt)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSuppressedRecipient, err)
		}
		if suppressed {
			return fmt.Errorf("%w: %s", ErrSuppressedRecipient, rcpt)
		}
	}
	return nil
}

func isAuthorizedForMailbox(p principal.Principal, mb MailboxRecord) bool {
	if p.AuthType == principal.AuthTypePAT || p.AuthType == principal.AuthTypeOAuth {
		if !p.HasScope("mail:send") {
			return false
		}
	}
	if p.MailboxID > 0 {
		return p.MailboxID == mb.ID
	}
	if p.UserID > 0 && mb.UserID == p.UserID {
		return true
	}
	return false
}

func isAuthorizedForTransactional(p principal.Principal) bool {
	switch p.AuthType {
	case principal.AuthTypeAPIKey, principal.AuthTypePAT, principal.AuthTypeOAuth:
		return p.HasScope("transactional:send")
	case principal.AuthTypeSession:
		return p.SubType == principal.SubTypeAdmin ||
			p.IsSuperAdmin ||
			p.Role == "admin" ||
			p.Role == principal.RolePlatformAdmin
	default:
		return false
	}
}

func normalizeAndValidateRequest(req Request) (Request, []string, error) {
	from, err := normalizeEmail(req.From)
	if err != nil {
		return Request{}, nil, fmt.Errorf("%w: invalid from address", ErrInvalidRequest)
	}
	if len(req.To) == 0 {
		return Request{}, nil, fmt.Errorf("%w: at least one recipient is required", ErrInvalidRequest)
	}

	normalizeList := func(addrs []string) ([]string, error) {
		if len(addrs) == 0 {
			return nil, nil
		}
		out := make([]string, 0, len(addrs))
		for _, a := range addrs {
			norm, err := normalizeEmail(a)
			if err != nil {
				return nil, err
			}
			out = append(out, norm)
		}
		return out, nil
	}

	to, err := normalizeList(req.To)
	if err != nil {
		return Request{}, nil, fmt.Errorf("%w: invalid to address", ErrInvalidRequest)
	}
	cc, err := normalizeList(req.CC)
	if err != nil {
		return Request{}, nil, fmt.Errorf("%w: invalid cc address", ErrInvalidRequest)
	}
	bcc, err := normalizeList(req.BCC)
	if err != nil {
		return Request{}, nil, fmt.Errorf("%w: invalid bcc address", ErrInvalidRequest)
	}

	all := make([]string, 0, len(to)+len(cc)+len(bcc))
	all = append(all, to...)
	all = append(all, cc...)
	all = append(all, bcc...)

	req.From = from
	req.To = to
	req.CC = cc
	req.BCC = bcc
	return req, all, nil
}

func normalizeEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty email")
	}
	parsed, err := netmail.ParseAddress(trimmed)
	if err != nil {
		return "", err
	}
	addr := strings.ToLower(strings.TrimSpace(parsed.Address))
	if !strings.Contains(addr, "@") {
		return "", errors.New("missing @")
	}
	return addr, nil
}

// MemoryRateQuotaLimiter is an in-memory implementation of RateQuotaLimiter
// enforcing per-minute sliding-window rate limits and UTC daily quotas per
// transactional sender.
type MemoryRateQuotaLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	windows map[int64][]time.Time
	daily   map[int64]dailyUsage
}

type dailyUsage struct {
	day   string
	count int
}

// NewMemoryRateQuotaLimiter constructs a MemoryRateQuotaLimiter.
func NewMemoryRateQuotaLimiter(clock func() time.Time) *MemoryRateQuotaLimiter {
	if clock == nil {
		clock = time.Now
	}
	return &MemoryRateQuotaLimiter{
		now:     clock,
		windows: make(map[int64][]time.Time),
		daily:   make(map[int64]dailyUsage),
	}
}

// AllowAndConsume checks and records usage for sender across recipientCount messages.
func (l *MemoryRateQuotaLimiter) AllowAndConsume(_ context.Context, sender TransactionalSenderRecord, recipientCount int) error {
	if recipientCount <= 0 {
		recipientCount = 1
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now().UTC()
	cutoff := now.Add(-time.Minute)

	// Prune timestamps older than 1 minute.
	prev := l.windows[sender.ID]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}

	if sender.RateLimitPerMin > 0 && len(kept)+recipientCount > sender.RateLimitPerMin {
		l.windows[sender.ID] = kept
		return ErrRateLimitExceeded
	}

	today := now.Format("2006-01-02")
	usage := l.daily[sender.ID]
	if usage.day != today {
		usage = dailyUsage{day: today, count: 0}
	}
	if sender.DailyQuota > 0 && usage.count+recipientCount > sender.DailyQuota {
		l.windows[sender.ID] = kept
		return ErrDailyQuotaExceeded
	}

	for i := 0; i < recipientCount; i++ {
		kept = append(kept, now)
	}
	l.windows[sender.ID] = kept
	usage.count += recipientCount
	l.daily[sender.ID] = usage
	return nil
}
