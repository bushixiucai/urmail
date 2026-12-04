package pat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"
)

type fakeStore struct {
	mu       sync.Mutex
	nextID   int64
	byID     map[int64]*Record
	byPrefix map[string]*Record
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		nextID:   1,
		byID:     make(map[int64]*Record),
		byPrefix: make(map[string]*Record),
	}
}

func (f *fakeStore) Create(_ context.Context, rec *Record) (*Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := *rec
	cp.ID = f.nextID
	f.nextID++
	cp.Scopes = append([]string(nil), rec.Scopes...)
	cp.ExpiresAt = cloneTimePtr(rec.ExpiresAt)
	f.byID[cp.ID] = &cp
	f.byPrefix[cp.Prefix] = &cp

	ret := cp
	return &ret, nil
}

func (f *fakeStore) GetByPrefix(_ context.Context, prefix string) (*Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.byPrefix[prefix]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	cp.ExpiresAt = cloneTimePtr(rec.ExpiresAt)
	cp.RevokedAt = cloneTimePtr(rec.RevokedAt)
	cp.LastUsedAt = cloneTimePtr(rec.LastUsedAt)
	return &cp, nil
}

func (f *fakeStore) Revoke(_ context.Context, id int64, revokedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.byID[id]
	if !ok {
		return ErrNotFound
	}
	t := revokedAt
	rec.RevokedAt = &t
	return nil
}

func (f *fakeStore) TouchLastUsed(_ context.Context, id int64, usedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.byID[id]
	if !ok {
		return ErrNotFound
	}
	t := usedAt
	rec.LastUsedAt = &t
	return nil
}

func TestNewServiceValidation(t *testing.T) {
	if _, err := NewService(nil, "pepper"); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if _, err := NewService(newFakeStore(), ""); !errors.Is(err, ErrMissingPepper) {
		t.Fatalf("expected ErrMissingPepper, got %v", err)
	}
}

func TestCreateAndOneTimePlaintext(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "pat-pepper-secret", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.Create(context.Background(), CreateParams{
		TenantID:  10,
		MailboxID: 200,
		UserID:    30,
		Name:      "IMAP sync client",
		Scopes:    []string{"mail:read", "mail:send", "mail:read"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	tokenPattern := regexp.MustCompile(`^urp_[0-9A-Za-z]{10}_[0-9A-Za-z]{32}$`)
	if !tokenPattern.MatchString(res.Plaintext) {
		t.Fatalf("unexpected token format: %q", res.Plaintext)
	}
	if res.Token == nil || res.Token.ID != 1 {
		t.Fatalf("unexpected token metadata: %+v", res.Token)
	}
	if len(res.Token.Scopes) != 2 || !res.Token.HasScope("mail:read") || !res.Token.HasScope("mail:send") {
		t.Fatalf("unexpected deduplicated scopes: %v", res.Token.Scopes)
	}

	stored, err := store.GetByPrefix(context.Background(), res.Token.Prefix)
	if err != nil {
		t.Fatalf("GetByPrefix: %v", err)
	}
	expected := sha256.Sum256([]byte(res.Plaintext + ":pat-pepper-secret"))
	if stored.TokenHash != hex.EncodeToString(expected[:]) {
		t.Fatalf("unexpected stored hash: got %q, want %q", stored.TokenHash, hex.EncodeToString(expected[:]))
	}
	if stored.TokenHash == res.Plaintext {
		t.Fatal("stored hash must not equal plaintext")
	}
}

func TestCreateValidationErrors(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, _ := NewService(store, "pepper", WithClock(func() time.Time { return now }))

	past := now.Add(-time.Minute)
	cases := []CreateParams{
		{TenantID: 0, MailboxID: 1, UserID: 1, Name: "bad tenant"},
		{TenantID: 1, MailboxID: 0, UserID: 1, Name: "bad mailbox"},
		{TenantID: 1, MailboxID: 1, UserID: 0, Name: "bad user"},
		{TenantID: 1, MailboxID: 1, UserID: 1, Name: "   "},
		{TenantID: 1, MailboxID: 1, UserID: 1, Name: "empty scope", Scopes: []string{"mail:read", " "}},
		{TenantID: 1, MailboxID: 1, UserID: 1, Name: "expired", ExpiresAt: &past},
	}
	for _, tc := range cases {
		if _, err := svc.Create(context.Background(), tc); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %+v, got %v", tc, err)
		}
	}
}

func TestVerifyAndMailboxBinding(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, _ := NewService(store, "pepper-1", WithClock(func() time.Time { return now }))

	res, err := svc.Create(context.Background(), CreateParams{
		TenantID:  10,
		MailboxID: 200,
		UserID:    30,
		Name:      "CLI token",
		Scopes:    []string{"mail:read"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.VerifyForMailbox(context.Background(), res.Plaintext, 10, 200)
	if err != nil {
		t.Fatalf("VerifyForMailbox: %v", err)
	}
	if !got.BelongsTo(10, 200) || got.BelongsTo(10, 201) || got.BelongsTo(11, 200) {
		t.Fatalf("unexpected BelongsTo behavior for %+v", got)
	}
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(now) {
		t.Fatalf("expected LastUsedAt=%v, got %v", now, got.LastUsedAt)
	}

	// Cross-mailbox and cross-tenant attempts must fail with ErrOwnerMismatch.
	if _, err := svc.VerifyForMailbox(context.Background(), res.Plaintext, 10, 201); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("expected ErrOwnerMismatch for wrong mailbox, got %v", err)
	}
	if _, err := svc.VerifyForMailbox(context.Background(), res.Plaintext, 11, 200); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("expected ErrOwnerMismatch for wrong tenant, got %v", err)
	}

	// Wrong secret with valid prefix must fail.
	badToken := "urp_" + res.Token.Prefix + "_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := svc.Verify(context.Background(), badToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong secret, got %v", err)
	}

	// Wrong token prefix (e.g. urk_) must fail.
	if _, err := svc.Verify(context.Background(), "urk_"+res.Token.Prefix+"_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong prefix, got %v", err)
	}
}

func TestRevokeAndExpiry(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, _ := NewService(store, "pepper-1", WithClock(func() time.Time { return now }))

	exp := now.Add(time.Hour)
	res, err := svc.Create(context.Background(), CreateParams{
		TenantID:  1,
		MailboxID: 2,
		UserID:    3,
		Name:      "expiring",
		ExpiresAt: &exp,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Advance clock past expiry.
	now = exp
	if _, err := svc.Verify(context.Background(), res.Plaintext); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired at boundary, got %v", err)
	}

	// Create non-expiring token and revoke it.
	res2, err := svc.Create(context.Background(), CreateParams{
		TenantID:  1,
		MailboxID: 2,
		UserID:    3,
		Name:      "revocable",
	})
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}
	if err := svc.Revoke(context.Background(), res2.Token.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := svc.Verify(context.Background(), res2.Plaintext); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked, got %v", err)
	}
}
