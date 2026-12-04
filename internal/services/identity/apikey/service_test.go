package apikey

import (
	"context"
	"errors"
	"net/netip"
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
	cp.IPAllowlist = clonePrefixes(rec.IPAllowlist)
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
	cp.IPAllowlist = clonePrefixes(rec.IPAllowlist)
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

func TestCreateAndOneTimePlaintext(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "test-pepper-secret", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	tenantID := int64(42)
	res, err := svc.Create(context.Background(), CreateParams{
		TenantID:        &tenantID,
		CreatedByUserID: 7,
		Name:            "CI provisioning key",
		ScopeLevel:      ScopeLevelTenant,
		Scopes:          []string{"domains:write", "mailboxes:write"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	tokenPattern := regexp.MustCompile(`^urk_[0-9A-Za-z]{10}_[0-9A-Za-z]{32}$`)
	if !tokenPattern.MatchString(res.Plaintext) {
		t.Fatalf("unexpected token format: %q", res.Plaintext)
	}
	if res.Key == nil || res.Key.ID != 1 {
		t.Fatalf("unexpected key metadata: %+v", res.Key)
	}

	stored, err := store.GetByPrefix(context.Background(), res.Key.Prefix)
	if err != nil {
		t.Fatalf("GetByPrefix: %v", err)
	}
	if stored.KeyHash == "" || stored.KeyHash == res.Plaintext {
		t.Fatalf("stored key hash must be hashed, got %q", stored.KeyHash)
	}
	if len(stored.KeyHash) != 64 {
		t.Fatalf("expected SHA-256 hex digest length 64, got %d", len(stored.KeyHash))
	}
}

func TestVerifySuccessAndFailures(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "pepper-1", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.Create(context.Background(), CreateParams{
		CreatedByUserID: 1,
		Name:            "platform key",
		ScopeLevel:      ScopeLevelPlatform,
		Scopes:          []string{"tenants:read"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Verify(context.Background(), res.Plaintext)
	if err != nil {
		t.Fatalf("Verify valid token: %v", err)
	}
	if got.ID != res.Key.ID || got.ScopeLevel != ScopeLevelPlatform {
		t.Fatalf("unexpected verified key: %+v", got)
	}

	// Wrong secret with valid prefix must fail.
	badToken := "urk_" + res.Key.Prefix + "_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := svc.Verify(context.Background(), badToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong secret, got %v", err)
	}

	// Malformed token must fail.
	if _, err := svc.Verify(context.Background(), "urp_short_bad"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for malformed token, got %v", err)
	}

	// Different server pepper must fail.
	otherPepperSvc, err := NewService(store, "pepper-2", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService(pepper-2): %v", err)
	}
	if _, err := otherPepperSvc.Verify(context.Background(), res.Plaintext); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong pepper, got %v", err)
	}
}

func TestRevokedAndExpiredRejection(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "pepper", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	exp := now.Add(1 * time.Hour)
	tenantID := int64(9)
	res1, err := svc.Create(context.Background(), CreateParams{
		TenantID:        &tenantID,
		CreatedByUserID: 2,
		Name:            "expiring key",
		ScopeLevel:      ScopeLevelTenant,
		ExpiresAt:       &exp,
	})
	if err != nil {
		t.Fatalf("Create res1: %v", err)
	}

	res2, err := svc.Create(context.Background(), CreateParams{
		TenantID:        &tenantID,
		CreatedByUserID: 2,
		Name:            "revokable key",
		ScopeLevel:      ScopeLevelTenant,
	})
	if err != nil {
		t.Fatalf("Create res2: %v", err)
	}

	// Revoke res2.
	if err := svc.Revoke(context.Background(), res2.Key.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := svc.Verify(context.Background(), res2.Plaintext); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked, got %v", err)
	}

	// Advance clock past res1 expiration.
	now = exp
	if _, err := svc.Verify(context.Background(), res1.Plaintext); !errors.Is(err, ErrKeyExpired) {
		t.Fatalf("expected ErrKeyExpired, got %v", err)
	}
}

func TestBodyReadScopeRejection(t *testing.T) {
	store := newFakeStore()
	svc, err := NewService(store, "pepper")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	tenantID := int64(5)
	forbidden := []string{"mail:read", "messages:read", "messages:raw", "attachments:read"}
	for _, scope := range forbidden {
		_, err := svc.Create(context.Background(), CreateParams{
			TenantID:        &tenantID,
			CreatedByUserID: 1,
			Name:            "bad scope key",
			ScopeLevel:      ScopeLevelTenant,
			Scopes:          []string{"domains:read", scope},
		})
		if !errors.Is(err, ErrForbiddenScope) {
			t.Fatalf("scope %q: expected ErrForbiddenScope, got %v", scope, err)
		}
	}
}

func TestIPAllowlistEnforcement(t *testing.T) {
	unrestricted := &APIKey{}
	if !unrestricted.IsIPAllowed(netip.MustParseAddr("192.0.2.10")) {
		t.Fatal("empty allowlist should allow valid IP")
	}
	if unrestricted.IsIPAllowed(netip.Addr{}) {
		t.Fatal("invalid IP must be rejected")
	}

	restricted := &APIKey{
		IPAllowlist: []netip.Prefix{
			netip.MustParsePrefix("10.20.0.0/16"),
			netip.MustParsePrefix("2001:db8:abcd::/48"),
		},
	}

	cases := []struct {
		ip      string
		allowed bool
	}{
		{"10.20.1.5", true},
		{"::ffff:10.20.1.5", true},
		{"10.21.0.1", false},
		{"2001:db8:abcd::1", true},
		{"2001:db8:ffff::1", false},
	}

	for _, tc := range cases {
		addr := netip.MustParseAddr(tc.ip)
		if got := restricted.IsIPAllowed(addr); got != tc.allowed {
			t.Errorf("IsIPAllowed(%s) = %v, want %v", tc.ip, got, tc.allowed)
		}
	}
}
