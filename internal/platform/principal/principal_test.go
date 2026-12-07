package principal

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHMACSigner_SignAndVerifyRoundtrip(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	signer, err := NewHMACSigner("kid-1", []byte("super-secret-key"), WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	in := Principal{
		TenantID:          42,
		UserID:            1001,
		MailboxID:         7,
		Role:              "admin",
		Scopes:            []string{"mailboxes:read", "domains:*"},
		AuthType:          AuthTypePAT,
		CredentialVersion: 3,
	}

	token, err := signer.Sign(in)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	got, err := signer.Verify(token, fixedNow.Add(30*time.Second))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}

	if got.TenantID != in.TenantID || got.UserID != in.UserID || got.MailboxID != in.MailboxID {
		t.Fatalf("unexpected identity fields: %+v", got)
	}
	if got.Role != in.Role || got.AuthType != in.AuthType || got.CredentialVersion != in.CredentialVersion {
		t.Fatalf("unexpected metadata fields: %+v", got)
	}
	if got.IssuedAt != fixedNow.Unix() {
		t.Fatalf("expected iat=%d, got %d", fixedNow.Unix(), got.IssuedAt)
	}
	if got.ExpiresAt != fixedNow.Add(DefaultTTL).Unix() {
		t.Fatalf("expected exp=%d, got %d", fixedNow.Add(DefaultTTL).Unix(), got.ExpiresAt)
	}
	if got.JTI == "" {
		t.Fatal("expected non-empty JTI")
	}
}

func TestHMACSigner_ExpiryAndNotYetValid(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	signer, err := NewHMACSigner("kid-1", []byte("super-secret-key"), WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	token, err := signer.Sign(Principal{TenantID: 1, UserID: 2})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if _, err := signer.Verify(token, fixedNow.Add(DefaultTTL)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken at exact expiry, got %v", err)
	}
	if _, err := signer.Verify(token, fixedNow.Add(DefaultTTL+time.Second)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken after expiry, got %v", err)
	}
	if _, err := signer.Verify(token, fixedNow.Add(-time.Second)); !errors.Is(err, ErrNotYetValid) {
		t.Fatalf("expected ErrNotYetValid before IssuedAt, got %v", err)
	}
}

func TestHMACSigner_TamperedAndMalformed(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	signer, err := NewHMACSigner("kid-1", []byte("super-secret-key"), WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	token, err := signer.Sign(Principal{TenantID: 1, UserID: 2})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	parts := strings.Split(token, ".")
	// Tamper with payload
	tamperedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"tenant_id":999,"user_id":2,"iat":1,"exp":9999999999,"jti":"x"}`))
	if _, err := signer.Verify(parts[0]+"."+tamperedPayload+"."+parts[2], fixedNow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on tampered payload, got %v", err)
	}

	// Tamper with signature
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sigBytes[0] ^= 0xff
	tamperedSig := base64.RawURLEncoding.EncodeToString(sigBytes)
	if _, err := signer.Verify(parts[0]+"."+parts[1]+"."+tamperedSig, fixedNow); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on tampered signature, got %v", err)
	}

	for _, bad := range []string{"", "abc", "a.b", "a.b.c", "!!!.b.c"} {
		if _, err := signer.Verify(bad, fixedNow); err == nil {
			t.Fatalf("expected error for malformed token %q", bad)
		}
	}
}

func TestHMACSigner_FallbackKeyRotation(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	oldSigner, err := NewHMACSigner("kid-old", []byte("old-secret"), WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner old: %v", err)
	}
	token, err := oldSigner.Sign(Principal{TenantID: 5, UserID: 10})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	newSigner, err := NewHMACSigner(
		"kid-new",
		[]byte("new-secret"),
		WithFallbackKeys(map[string][]byte{"kid-old": []byte("old-secret")}),
	)
	if err != nil {
		t.Fatalf("NewHMACSigner new: %v", err)
	}

	got, err := newSigner.Verify(token, fixedNow.Add(5*time.Second))
	if err != nil {
		t.Fatalf("Verify with fallback key: %v", err)
	}
	if got.TenantID != 5 {
		t.Fatalf("expected tenant 5, got %d", got.TenantID)
	}
}

func TestPrincipal_ContextAndAuthorization(t *testing.T) {
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("expected no principal in empty context")
	}
	if _, ok := FromContext(nil); ok { //nolint:staticcheck // intentionally testing nil context
		t.Fatal("expected no principal in nil context")
	}

	p := Principal{
		TenantID: 10,
		UserID:   20,
		Role:     "member",
		Scopes:   []string{"mailboxes:read", "messages:*"},
	}
	ctx := WithContext(context.Background(), p)
	got, ok := FromContext(ctx)
	if !ok || got.TenantID != 10 {
		t.Fatalf("FromContext mismatch: ok=%v got=%+v", ok, got)
	}

	// Scope matching
	if !p.HasScope("mailboxes:read") {
		t.Fatal("expected exact scope match")
	}
	if p.HasScope("mailboxes:write") {
		t.Fatal("did not expect mailboxes:write")
	}
	if !p.HasScope("messages:send") || !p.HasScope("messages:read") {
		t.Fatal("expected messages:* wildcard match")
	}
	if p.HasScope("") {
		t.Fatal("empty scope must not match")
	}

	wildcard := Principal{Scopes: []string{"*"}}
	if !wildcard.HasScope("anything:here") {
		t.Fatal("expected * wildcard to match")
	}

	// Tenant checks
	if err := p.RequireTenant(10); err != nil {
		t.Fatalf("RequireTenant(10): %v", err)
	}
	if err := p.RequireTenant(11); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}
	if err := (Principal{}).RequireTenant(10); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for zero principal, got %v", err)
	}

	// Platform checks
	if err := p.RequirePlatform(); !errors.Is(err, ErrPlatformRequired) {
		t.Fatalf("expected ErrPlatformRequired, got %v", err)
	}
	if err := (Principal{Role: RolePlatformAdmin}).RequirePlatform(); err != nil {
		t.Fatalf("expected platform_admin to pass: %v", err)
	}
	if err := (Principal{Scopes: []string{"platform:*"}}).RequirePlatform(); err != nil {
		t.Fatalf("expected platform:* scope to pass: %v", err)
	}
}

func TestHMACSigner_ExtendedPrincipalFieldsAndBackwardCompat(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	signer, err := NewHMACSigner("kid-1", []byte("super-secret-key"), WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	in := Principal{
		TenantID:          1,
		UserID:            10,
		MailboxID:         200,
		SubType:           SubTypeMailbox,
		AccountProfileID:  55,
		IsSuperAdmin:      false,
		DomainScope:       "selected",
		AllowedDomainIDs:  []int64{3, 7, 9},
		Role:              "member",
		Scopes:            []string{"mailboxes:read"},
		AuthType:          AuthTypeSession,
		CredentialVersion: 2,
	}

	token, err := signer.Sign(in)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	got, err := signer.Verify(token, fixedNow.Add(10*time.Second))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.SubType != SubTypeMailbox || got.AccountProfileID != 55 || got.IsSuperAdmin {
		t.Fatalf("unexpected extended fields: %+v", got)
	}
	if got.DomainScope != "selected" || len(got.AllowedDomainIDs) != 3 ||
		got.AllowedDomainIDs[0] != 3 || got.AllowedDomainIDs[1] != 7 || got.AllowedDomainIDs[2] != 9 {
		t.Fatalf("unexpected domain scope fields: %+v", got)
	}

	adminIn := Principal{
		TenantID:     1,
		UserID:       1,
		SubType:      SubTypeAdmin,
		IsSuperAdmin: true,
		DomainScope:  "all",
		Role:         RolePlatformAdmin,
		Scopes:       []string{"*"},
	}
	adminTok, err := signer.Sign(adminIn)
	if err != nil {
		t.Fatalf("Sign admin: %v", err)
	}
	adminGot, err := signer.Verify(adminTok, fixedNow.Add(10*time.Second))
	if err != nil {
		t.Fatalf("Verify admin: %v", err)
	}
	if adminGot.SubType != SubTypeAdmin || !adminGot.IsSuperAdmin || adminGot.DomainScope != "all" {
		t.Fatalf("unexpected admin extended fields: %+v", adminGot)
	}
}
