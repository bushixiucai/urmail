package resourcetoken

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestResourceToken_SignAndVerify(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer, err := NewSigner(
		[]byte("resource-secret-key"),
		WithResourceTTL(2*time.Minute),
		WithClock(func() time.Time { return fixedNow }),
	)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	tok, err := signer.SignResource(ResourceClaims{
		ProfileID:    11,
		MailboxID:    42,
		ResourceType: ResourceTypeAttachment,
		ResourceID:   "msg-99/att-3",
	})
	if err != nil {
		t.Fatalf("SignResource: %v", err)
	}

	got, err := signer.VerifyResourceTarget(tok, ResourceTypeAttachment, "msg-99/att-3", fixedNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("VerifyResourceTarget: %v", err)
	}
	if got.ProfileID != 11 || got.MailboxID != 42 || got.ResourceID != "msg-99/att-3" {
		t.Fatalf("unexpected claims: %+v", got)
	}

	// Mismatched resource target must fail.
	if _, err := signer.VerifyResourceTarget(tok, ResourceTypeInlineCID, "msg-99/att-3", fixedNow.Add(time.Minute)); !errors.Is(err, ErrResourceMismatch) {
		t.Fatalf("expected ErrResourceMismatch, got %v", err)
	}
	if _, err := signer.VerifyResourceTarget(tok, ResourceTypeAttachment, "msg-99/att-4", fixedNow.Add(time.Minute)); !errors.Is(err, ErrResourceMismatch) {
		t.Fatalf("expected ErrResourceMismatch, got %v", err)
	}

	// Expired token must fail.
	if _, err := signer.VerifyResource(tok, fixedNow.Add(2*time.Minute)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken, got %v", err)
	}

	// Not-yet-valid token must fail.
	if _, err := signer.VerifyResource(tok, fixedNow.Add(-time.Second)); !errors.Is(err, ErrNotYetValid) {
		t.Fatalf("expected ErrNotYetValid, got %v", err)
	}

	// Tampered signature must fail.
	parts := strings.Split(tok, ".")
	parts[2] = "AAAA" + parts[2][4:]
	if _, err := signer.VerifyResource(strings.Join(parts, "."), fixedNow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}

func TestStreamTicket_OriginAndAntiReplay(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer, err := NewSigner(
		[]byte("ticket-secret-key"),
		WithTicketTTL(30*time.Second),
		WithClock(func() time.Time { return fixedNow }),
	)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	tok, err := signer.SignStreamTicket(StreamTicket{
		SubType:          "mailbox",
		MailboxID:        77,
		AccountProfileID: 9,
		Origin:           "https://Mail.Example.com/",
	})
	if err != nil {
		t.Fatalf("SignStreamTicket: %v", err)
	}

	// Wrong origin must fail and must NOT consume the JTI.
	if _, err := signer.ConsumeStreamTicket(tok, "https://evil.example.com", fixedNow.Add(5*time.Second)); !errors.Is(err, ErrOriginMismatch) {
		t.Fatalf("expected ErrOriginMismatch, got %v", err)
	}
	if _, err := signer.ConsumeStreamTicket(tok, "", fixedNow.Add(5*time.Second)); !errors.Is(err, ErrOriginMismatch) {
		t.Fatalf("expected ErrOriginMismatch for empty origin, got %v", err)
	}

	// First valid consumption succeeds.
	got, err := signer.ConsumeStreamTicket(tok, "https://mail.example.com", fixedNow.Add(5*time.Second))
	if err != nil {
		t.Fatalf("ConsumeStreamTicket: %v", err)
	}
	if got.SubType != "mailbox" || got.MailboxID != 77 || got.AccountProfileID != 9 || got.JTI == "" {
		t.Fatalf("unexpected ticket: %+v", got)
	}

	// Replay with same token must fail.
	if _, err := signer.ConsumeStreamTicket(tok, "https://mail.example.com", fixedNow.Add(6*time.Second)); !errors.Is(err, ErrTicketReplayed) {
		t.Fatalf("expected ErrTicketReplayed, got %v", err)
	}

	// Cross-type token confusion must fail (resource token used as stream ticket).
	resTok, err := signer.SignResource(ResourceClaims{
		MailboxID:    77,
		ResourceType: ResourceTypeExport,
		ResourceID:   "exp-1",
	})
	if err != nil {
		t.Fatalf("SignResource: %v", err)
	}
	if _, err := signer.ConsumeStreamTicket(resTok, "https://mail.example.com", fixedNow); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken when passing resource token as ticket, got %v", err)
	}
}
