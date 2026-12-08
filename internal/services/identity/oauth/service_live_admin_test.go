package oauth

import (
	"context"
	"errors"
	"testing"
	"time"
)

type stubAdminResolver struct {
	snap AdminProfileSnapshot
	err  error
}

func (s *stubAdminResolver) ResolveAdminProfile(_ context.Context, _ int64) (AdminProfileSnapshot, error) {
	return s.snap, s.err
}

func TestVerifyAndRefresh_LiveAdminAndClientRevocation(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	resolver := &stubAdminResolver{
		snap: AdminProfileSnapshot{
			Active:       true,
			IsSuperAdmin: false,
			DomainScope:  "selected",
			AllowedDomainIDs: []int64{10},
			Permissions:  []string{"domains:read"},
		},
	}

	svc, err := NewService(st, "test-pepper-1234",
		WithClock(func() time.Time { return now }),
		WithAdminProfileResolver(resolver),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	client, err := st.CreateClient(ctx, &ClientRecord{
		ClientID:                "cli-admin",
		GrantTypes:              []string{GrantAuthorizationCode, GrantRefreshToken},
		RedirectURIs:            []string{"https://app.example.com/cb"},
		Approved:                true,
		AllowedScopes:           []string{"domains:read", "domains:write"},
		TrustTier:               TrustTierApproved,
	})
	if err != nil {
		t.Fatalf("CreateClient: %v", err)
	}

	pair, err := svc.issueTokenPair(ctx, tokenIssueParams{
		ClientID:     client.ClientID,
		TenantID:     1,
		SubType:      SubTypeAdmin,
		UserID:       7,
		IsSuperAdmin: true,
		DomainScope:  "all",
		Scopes:       []string{"domains:read", "domains:write"},
		FamilyID:     "fam-1",
		WithRefresh:  true,
	})
	if err != nil {
		t.Fatalf("issueTokenPair: %v", err)
	}

	// VerifyAccessToken must re-resolve live admin scope/status (downgraded from super_admin).
	info, err := svc.VerifyAccessToken(ctx, pair.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if info.IsSuperAdmin || info.DomainScope != "selected" {
		t.Fatalf("expected live downgraded admin info, got %+v", info)
	}
	if len(info.Scopes) != 1 || info.Scopes[0] != "domains:read" {
		t.Fatalf("expected narrowed scopes [domains:read], got %v", info.Scopes)
	}

	// RefreshToken must also reflect live admin scope.
	refreshed, err := svc.RefreshToken(ctx, RefreshTokenRequest{
		ClientID:     client.ClientID,
		RefreshToken: pair.RefreshToken,
	})
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if len(refreshed.Scopes) != 1 || refreshed.Scopes[0] != "domains:read" {
		t.Fatalf("expected refreshed scopes [domains:read], got %v", refreshed.Scopes)
	}

	// Deactivated admin must fail both VerifyAccessToken and RefreshToken.
	resolver.snap.Active = false
	if _, err := svc.VerifyAccessToken(ctx, refreshed.AccessToken); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("deactivated admin VerifyAccessToken = %v, want ErrTokenRevoked", err)
	}
	if _, err := svc.RefreshToken(ctx, RefreshTokenRequest{ClientID: client.ClientID, RefreshToken: refreshed.RefreshToken}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("deactivated admin RefreshToken = %v, want ErrInvalidGrant", err)
	}

	// Client revocation must fail VerifyAccessToken.
	resolver.snap.Active = true
	revTime := now
	st.clients[client.ClientID].RevokedAt = &revTime
	if _, err := svc.VerifyAccessToken(ctx, refreshed.AccessToken); !errors.Is(err, ErrClientRevoked) {
		t.Fatalf("revoked client VerifyAccessToken = %v, want ErrClientRevoked", err)
	}
}
