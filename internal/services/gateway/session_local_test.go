package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type stubSessionLookup struct {
	admins    map[string]*AdminSessionRecord
	mailboxes map[string]*MailboxSessionRecord
}

func (s *stubSessionLookup) LookupAdminSession(_ context.Context, tokenHash string) (*AdminSessionRecord, error) {
	rec, ok := s.admins[tokenHash]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return rec, nil
}

func (s *stubSessionLookup) LookupMailboxSession(_ context.Context, tokenHash string) (*MailboxSessionRecord, error) {
	rec, ok := s.mailboxes[tokenHash]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return rec, nil
}

func TestLocalSessionResolver_AdminCookieAndSign(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer, err := principal.NewHMACSigner("v1", []byte("local-session-secret"), principal.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	rawToken := "admin-secret-token"
	lookup := &stubSessionLookup{
		admins: map[string]*AdminSessionRecord{
			HashSessionToken(rawToken): {
				TenantID:         1,
				UserID:           42,
				AccountProfileID: 9001,
				IsSuperAdmin:     true,
				DomainScope:      "all",
				OriginHost:       "mail.example.com",
				ExpiresAt:        now.Add(time.Hour),
			},
		},
	}
	resolver := NewLocalSessionResolver(lookup, signer, WithSessionClock(func() time.Time { return now }))

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/meta", nil)
	req.Host = "mail.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.AddCookie(&http.Cookie{Name: CookieAdminSIDHost, Value: rawToken})

	p, signed, err := resolver.ResolveAndSign(context.Background(), req)
	if err != nil {
		t.Fatalf("ResolveAndSign: %v", err)
	}
	if p.SubType != principal.SubTypeAdmin || p.UserID != 42 || p.AccountProfileID != 9001 || !p.IsSuperAdmin || p.DomainScope != "all" {
		t.Fatalf("unexpected principal: %+v", p)
	}

	verified, err := signer.Verify(signed, now)
	if err != nil {
		t.Fatalf("Verify signed token: %v", err)
	}
	if verified.AccountProfileID != 9001 || !verified.IsSuperAdmin || verified.SubType != principal.SubTypeAdmin {
		t.Fatalf("unexpected verified principal: %+v", verified)
	}
}

func TestLocalSessionResolver_MailboxCookieAndBearer(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	rawMailToken := "mail-secret-token"
	lookup := &stubSessionLookup{
		admins: map[string]*AdminSessionRecord{},
		mailboxes: map[string]*MailboxSessionRecord{
			HashSessionToken(rawMailToken): {
				TenantID:         1,
				MailboxID:        77,
				Address:          "alice@example.com",
				AccountProfileID: 3003,
				ExpiresAt:        now.Add(time.Hour),
			},
		},
	}
	resolver := NewLocalSessionResolver(lookup, nil, WithSessionClock(func() time.Time { return now }))

	// __Host-urmail_mail_sid must be rejected over plain HTTP.
	reqHTTP := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/meta", nil)
	reqHTTP.AddCookie(&http.Cookie{Name: CookieMailSIDHost, Value: rawMailToken})
	if _, err := resolver.Resolve(context.Background(), reqHTTP); !errors.Is(err, ErrMissingSessionCredentials) {
		t.Fatalf("expected ErrMissingSessionCredentials for __Host- cookie over HTTP, got %v", err)
	}

	// Via __Host-urmail_mail_sid cookie over HTTPS
	reqCookie := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/meta", nil)
	reqCookie.Header.Set("X-Forwarded-Proto", "https")
	reqCookie.AddCookie(&http.Cookie{Name: CookieMailSIDHost, Value: rawMailToken})
	p, err := resolver.Resolve(context.Background(), reqCookie)
	if err != nil {
		t.Fatalf("Resolve cookie: %v", err)
	}
	if p.SubType != principal.SubTypeMailbox || p.MailboxID != 77 || p.AccountProfileID != 3003 || p.Role != "mailbox_user" {
		t.Fatalf("unexpected mailbox principal: %+v", p)
	}

	// Via Bearer fallback
	reqBearer := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/meta", nil)
	reqBearer.Header.Set("Authorization", "Bearer "+rawMailToken)
	p2, err := resolver.Resolve(context.Background(), reqBearer)
	if err != nil {
		t.Fatalf("Resolve bearer: %v", err)
	}
	if p2.MailboxID != 77 || p2.SubType != principal.SubTypeMailbox {
		t.Fatalf("unexpected bearer principal: %+v", p2)
	}
}

func TestLocalSessionResolver_ExpiredAndOriginMismatch(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	expiredToken := "expired-token"
	boundToken := "bound-token"
	lookup := &stubSessionLookup{
		admins: map[string]*AdminSessionRecord{
			HashSessionToken(expiredToken): {
				TenantID:  1,
				UserID:    10,
				ExpiresAt: now.Add(-time.Minute),
			},
			HashSessionToken(boundToken): {
				TenantID:   1,
				UserID:     11,
				OriginHost: "admin.example.com",
				ExpiresAt:  now.Add(time.Hour),
			},
		},
	}
	resolver := NewLocalSessionResolver(lookup, nil, WithSessionClock(func() time.Time { return now }))

	reqExpired := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	reqExpired.AddCookie(&http.Cookie{Name: CookieAdminSID, Value: expiredToken})
	if _, err := resolver.Resolve(context.Background(), reqExpired); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expired error = %v, want ErrSessionExpired", err)
	}

	reqMismatch := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	reqMismatch.Host = "evil.example.com"
	reqMismatch.AddCookie(&http.Cookie{Name: CookieAdminSID, Value: boundToken})
	if _, err := resolver.Resolve(context.Background(), reqMismatch); !errors.Is(err, ErrSessionOriginMismatch) {
		t.Fatalf("origin mismatch error = %v, want ErrSessionOriginMismatch", err)
	}
}

func TestLocalSessionResolver_EnforceConsoleMFA(t *testing.T) {
	now := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	unverifiedToken := "admin-no-mfa"
	verifiedToken := "admin-with-mfa"

	lookup := &stubSessionLookup{
		admins: map[string]*AdminSessionRecord{
			HashSessionToken(unverifiedToken): {
				TenantID:      1,
				UserID:        10,
				IsSuperAdmin:  true,
				ExpiresAt:     now.Add(time.Hour),
				MfaVerifiedAt: 0,
			},
			HashSessionToken(verifiedToken): {
				TenantID:      1,
				UserID:        10,
				IsSuperAdmin:  true,
				ExpiresAt:     now.Add(time.Hour),
				MfaVerifiedAt: now.Unix(),
			},
		},
	}

	resolver := NewLocalSessionResolver(lookup, nil, WithSessionClock(func() time.Time { return now }), WithEnforceConsoleMFA(true))

	reqNoMFA := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	reqNoMFA.Header.Set("X-Forwarded-Proto", "https")
	reqNoMFA.AddCookie(&http.Cookie{Name: CookieAdminSIDHost, Value: unverifiedToken})
	if _, err := resolver.Resolve(context.Background(), reqNoMFA); !errors.Is(err, ErrSessionMFARequired) {
		t.Fatalf("unverified admin session error = %v, want ErrSessionMFARequired", err)
	}

	reqMFA := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	reqMFA.Header.Set("X-Forwarded-Proto", "https")
	reqMFA.AddCookie(&http.Cookie{Name: CookieAdminSIDHost, Value: verifiedToken})
	p, err := resolver.Resolve(context.Background(), reqMFA)
	if err != nil || p == nil || p.UserID != 10 {
		t.Fatalf("verified admin session failed: p=%+v err=%v", p, err)
	}
}
