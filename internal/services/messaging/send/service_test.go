package send

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type stubDirectory struct {
	mailboxes map[string]MailboxRecord
	txSenders map[string]TransactionalSenderRecord
}

func (d *stubDirectory) LookupMailbox(_ context.Context, tenantID int64, address string) (*MailboxRecord, error) {
	mb, ok := d.mailboxes[address]
	if !ok || mb.TenantID != tenantID {
		return nil, nil //nolint:nilnil // LookupMailbox returns (nil, nil) when not found
	}
	cp := mb
	return &cp, nil
}

func (d *stubDirectory) LookupTransactionalSender(_ context.Context, tenantID int64, address string) (*TransactionalSenderRecord, error) {
	tx, ok := d.txSenders[address]
	if !ok || tx.TenantID != tenantID {
		return nil, nil //nolint:nilnil // LookupTransactionalSender returns (nil, nil) when not found
	}
	cp := tx
	return &cp, nil
}

type stubMailboxSender struct {
	mu    sync.Mutex
	calls []Request
}

func (s *stubMailboxSender) SendMailbox(_ context.Context, _ principal.Principal, _ MailboxRecord, req Request) (MailboxSendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, req)
	return MailboxSendResult{
		MessageID:       "mb-msg-1",
		SentCopyWritten: true,
		QuotaCounted:    true,
	}, nil
}

type stubTxSender struct {
	mu    sync.Mutex
	calls []Request
}

func (s *stubTxSender) SendTransactional(_ context.Context, _ principal.Principal, _ TransactionalSenderRecord, req Request) (TransactionalSendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, req)
	return TransactionalSendResult{
		MessageID:         "tx-msg-1",
		ProviderMessageID: "prov-123",
	}, nil
}

type stubSuppression struct {
	suppressed map[string]bool
	err        error
}

func (s stubSuppression) IsSuppressed(_ context.Context, _ int64, email string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return s.suppressed[email], nil
}

type recordedEvent struct {
	tenantID  int64
	eventType string
	payload   any
}

type stubOutbox struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (o *stubOutbox) Publish(_ context.Context, tenantID int64, eventType string, payload any) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, recordedEvent{tenantID: tenantID, eventType: eventType, payload: payload})
	return int64(len(o.events)), nil
}

func newTestService(t *testing.T, dir *stubDirectory, sup stubSuppression, now time.Time) (*Service, *stubMailboxSender, *stubTxSender, *stubOutbox) {
	t.Helper()
	mbSender := &stubMailboxSender{}
	txSender := &stubTxSender{}
	outbox := &stubOutbox{}
	svc, err := New(Options{
		Directory:           dir,
		MailboxSender:       mbSender,
		TransactionalSender: txSender,
		SuppressionChecker:  sup,
		Outbox:              outbox,
		Clock:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return svc, mbSender, txSender, outbox
}

func TestSend_MailboxMode(t *testing.T) {
	dir := &stubDirectory{
		mailboxes: map[string]MailboxRecord{
			"alice@example.com": {ID: 10, TenantID: 1, UserID: 100, Address: "alice@example.com", Active: true},
		},
	}
	svc, mbSender, txSender, outbox := newTestService(t, dir, stubSuppression{}, time.Unix(1700000000, 0))

	p := principal.Principal{TenantID: 1, UserID: 100, MailboxID: 10, AuthType: principal.AuthTypePAT, Scopes: []string{"mail:send"}}
	res, err := svc.Send(context.Background(), p, Request{
		From:    "Alice <alice@example.com>",
		To:      []string{"bob@example.org"},
		Subject: "Hello",
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if res.Mode != ModeMailbox {
		t.Fatalf("Mode = %q, want %q", res.Mode, ModeMailbox)
	}
	if !res.SentCopyWritten || !res.QuotaCounted {
		t.Fatalf("expected SentCopyWritten and QuotaCounted to be true, got %+v", res)
	}
	if len(mbSender.calls) != 1 || len(txSender.calls) != 0 || len(outbox.events) != 0 {
		t.Fatalf("unexpected call counts: mb=%d tx=%d outbox=%d", len(mbSender.calls), len(txSender.calls), len(outbox.events))
	}
}

func TestSend_MailboxUnauthorizedOtherMailbox(t *testing.T) {
	dir := &stubDirectory{
		mailboxes: map[string]MailboxRecord{
			"alice@example.com": {ID: 10, TenantID: 1, UserID: 100, Address: "alice@example.com", Active: true},
		},
	}
	svc, _, _, _ := newTestService(t, dir, stubSuppression{}, time.Unix(1700000000, 0))

	p := principal.Principal{TenantID: 1, UserID: 101, MailboxID: 11, AuthType: principal.AuthTypePAT, Scopes: []string{"mail:send"}}
	_, err := svc.Send(context.Background(), p, Request{
		From:    "alice@example.com",
		To:      []string{"bob@example.org"},
		Subject: "Spoof",
	})
	if !errors.Is(err, ErrUnauthorizedSender) {
		t.Fatalf("expected ErrUnauthorizedSender, got %v", err)
	}
}

func TestSend_TransactionalModeAndOutbox(t *testing.T) {
	dir := &stubDirectory{
		txSenders: map[string]TransactionalSenderRecord{
			"noreply@example.com": {
				ID:              5,
				TenantID:        1,
				DomainID:        2,
				Address:         "noreply@example.com",
				DomainVerified:  true,
				RateLimitPerMin: 10,
				DailyQuota:      100,
				Enabled:         true,
			},
		},
	}
	svc, mbSender, txSender, outbox := newTestService(t, dir, stubSuppression{}, time.Unix(1700000000, 0))

	p := principal.Principal{TenantID: 1, AuthType: principal.AuthTypeAPIKey, Scopes: []string{"transactional:send"}}
	res, err := svc.Send(context.Background(), p, Request{
		From:    "noreply@example.com",
		To:      []string{"user@example.org"},
		Subject: "Receipt",
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if res.Mode != ModeTransactional {
		t.Fatalf("Mode = %q, want %q", res.Mode, ModeTransactional)
	}
	if res.SentCopyWritten || res.QuotaCounted {
		t.Fatalf("expected SentCopyWritten=false and QuotaCounted=false, got %+v", res)
	}
	if res.OutboxEventID != 1 {
		t.Fatalf("OutboxEventID = %d, want 1", res.OutboxEventID)
	}
	if len(mbSender.calls) != 0 || len(txSender.calls) != 1 || len(outbox.events) != 1 {
		t.Fatalf("unexpected call counts: mb=%d tx=%d outbox=%d", len(mbSender.calls), len(txSender.calls), len(outbox.events))
	}
	if outbox.events[0].eventType != EventDeliverySentV1 {
		t.Fatalf("eventType = %q, want %q", outbox.events[0].eventType, EventDeliverySentV1)
	}
}

func TestSend_TransactionalRejectsUnverifiedAndSuppressedAndRateLimit(t *testing.T) {
	dir := &stubDirectory{
		txSenders: map[string]TransactionalSenderRecord{
			"unverified@example.com": {
				ID: 1, TenantID: 1, Address: "unverified@example.com", DomainVerified: false, Enabled: true,
			},
			"alerts@example.com": {
				ID: 2, TenantID: 1, Address: "alerts@example.com", DomainVerified: true, Enabled: true, RateLimitPerMin: 2, DailyQuota: 5,
			},
		},
	}
	sup := stubSuppression{suppressed: map[string]bool{"blocked@example.org": true}}
	svc, _, _, _ := newTestService(t, dir, sup, time.Unix(1700000000, 0))
	p := principal.Principal{TenantID: 1, AuthType: principal.AuthTypeAPIKey, Scopes: []string{"transactional:send"}}

	// Unverified domain rejected.
	if _, err := svc.Send(context.Background(), p, Request{
		From: "unverified@example.com", To: []string{"ok@example.org"}, Subject: "test",
	}); !errors.Is(err, ErrUnauthorizedSender) {
		t.Fatalf("expected ErrUnauthorizedSender for unverified domain, got %v", err)
	}

	// Suppressed recipient rejected.
	if _, err := svc.Send(context.Background(), p, Request{
		From: "alerts@example.com", To: []string{"blocked@example.org"}, Subject: "test",
	}); !errors.Is(err, ErrSuppressedRecipient) {
		t.Fatalf("expected ErrSuppressedRecipient, got %v", err)
	}

	// Rate limit enforced (limit = 2).
	for i := 0; i < 2; i++ {
		if _, err := svc.Send(context.Background(), p, Request{
			From: "alerts@example.com", To: []string{"ok@example.org"}, Subject: "test",
		}); err != nil {
			t.Fatalf("send %d unexpected error: %v", i, err)
		}
	}
	if _, err := svc.Send(context.Background(), p, Request{
		From: "alerts@example.com", To: []string{"ok@example.org"}, Subject: "test",
	}); !errors.Is(err, ErrRateLimitExceeded) {
		t.Fatalf("expected ErrRateLimitExceeded, got %v", err)
	}
}

func TestSend_ScopeAndSessionAuthorization(t *testing.T) {
	dir := &stubDirectory{
		mailboxes: map[string]MailboxRecord{
			"alice@example.com": {ID: 10, TenantID: 1, UserID: 100, Address: "alice@example.com", Active: true},
		},
		txSenders: map[string]TransactionalSenderRecord{
			"noreply@example.com": {
				ID:             5,
				TenantID:       1,
				DomainID:       2,
				Address:        "noreply@example.com",
				DomainVerified: true,
				Enabled:        true,
			},
		},
	}
	svc, _, _, _ := newTestService(t, dir, stubSuppression{}, time.Unix(1700000000, 0))
	ctx := context.Background()

	// PAT/OAuth without mail:send cannot send from own mailbox.
	for _, authType := range []string{principal.AuthTypePAT, principal.AuthTypeOAuth} {
		p := principal.Principal{TenantID: 1, UserID: 100, MailboxID: 10, AuthType: authType, Scopes: []string{"mail:read"}}
		if _, err := svc.Send(ctx, p, Request{From: "alice@example.com", To: []string{"bob@example.org"}, Subject: "Hi"}); !errors.Is(err, ErrUnauthorizedSender) {
			t.Fatalf("%s without mail:send expected ErrUnauthorizedSender, got %v", authType, err)
		}
	}

	// APIKey/PAT/OAuth without transactional:send cannot send transactional.
	for _, p := range []principal.Principal{
		{TenantID: 1, AuthType: principal.AuthTypeAPIKey, Scopes: []string{"domains:read"}},
		{TenantID: 1, MailboxID: 10, AuthType: principal.AuthTypePAT, Scopes: []string{"mail:send"}},
		{TenantID: 1, MailboxID: 10, AuthType: principal.AuthTypeOAuth, Scopes: []string{"mail:send"}},
	} {
		if _, err := svc.Send(ctx, p, Request{From: "noreply@example.com", To: []string{"bob@example.org"}, Subject: "Tx"}); !errors.Is(err, ErrUnauthorizedSender) {
			t.Fatalf("%s without transactional:send expected ErrUnauthorizedSender, got %v", p.AuthType, err)
		}
	}

	// Regular non-admin mailbox session cannot send transactional.
	mailboxSess := principal.Principal{TenantID: 1, MailboxID: 10, SubType: principal.SubTypeMailbox, Role: "mailbox_user", AuthType: principal.AuthTypeSession}
	if _, err := svc.Send(ctx, mailboxSess, Request{From: "noreply@example.com", To: []string{"bob@example.org"}, Subject: "Tx"}); !errors.Is(err, ErrUnauthorizedSender) {
		t.Fatalf("mailbox session expected ErrUnauthorizedSender for transactional, got %v", err)
	}

	// Admin session can send transactional.
	adminSess := principal.Principal{TenantID: 1, UserID: 1, SubType: principal.SubTypeAdmin, Role: "admin", AuthType: principal.AuthTypeSession}
	if res, err := svc.Send(ctx, adminSess, Request{From: "noreply@example.com", To: []string{"bob@example.org"}, Subject: "Tx"}); err != nil || res.Mode != ModeTransactional {
		t.Fatalf("admin session transactional send failed: res=%+v err=%v", res, err)
	}
}
