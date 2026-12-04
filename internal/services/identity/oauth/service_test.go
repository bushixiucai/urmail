package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeStore struct {
	mu           sync.Mutex
	nextClientID int64
	nextTokenID  int64
	clients      map[string]*ClientRecord
	authCodes    map[string]*AuthCodeRecord
	tokensByID   map[int64]*TokenRecord
	byAccess     map[string]*TokenRecord
	byRefresh    map[string]*TokenRecord
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		nextClientID: 1,
		nextTokenID:  1,
		clients:      make(map[string]*ClientRecord),
		authCodes:    make(map[string]*AuthCodeRecord),
		tokensByID:   make(map[int64]*TokenRecord),
		byAccess:     make(map[string]*TokenRecord),
		byRefresh:    make(map[string]*TokenRecord),
	}
}

func (f *fakeStore) CreateClient(_ context.Context, rec *ClientRecord) (*ClientRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := *rec
	cp.ID = f.nextClientID
	f.nextClientID++
	cp.RedirectURIs = append([]string(nil), rec.RedirectURIs...)
	cp.GrantTypes = append([]string(nil), rec.GrantTypes...)
	cp.AllowedScopes = append([]string(nil), rec.AllowedScopes...)
	f.clients[cp.ClientID] = &cp

	ret := cp
	return &ret, nil
}

func (f *fakeStore) GetClientByID(_ context.Context, clientID string) (*ClientRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.clients[clientID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec
	cp.RedirectURIs = append([]string(nil), rec.RedirectURIs...)
	cp.GrantTypes = append([]string(nil), rec.GrantTypes...)
	cp.AllowedScopes = append([]string(nil), rec.AllowedScopes...)
	return &cp, nil
}

func (f *fakeStore) CreateAuthCode(_ context.Context, rec *AuthCodeRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	f.authCodes[cp.CodeHash] = &cp
	return nil
}

func (f *fakeStore) ConsumeAuthCode(_ context.Context, codeHash string, consumedAt time.Time) (*AuthCodeRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.authCodes[codeHash]
	if !ok {
		return nil, ErrNotFound
	}
	if rec.ConsumedAt != nil {
		return nil, ErrInvalidGrant
	}
	t := consumedAt
	rec.ConsumedAt = &t
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	return &cp, nil
}

func (f *fakeStore) CreateToken(_ context.Context, rec *TokenRecord) (*TokenRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := *rec
	cp.ID = f.nextTokenID
	f.nextTokenID++
	cp.Scopes = append([]string(nil), rec.Scopes...)
	f.tokensByID[cp.ID] = &cp
	f.byAccess[cp.AccessTokenHash] = &cp
	if cp.RefreshTokenHash != "" {
		f.byRefresh[cp.RefreshTokenHash] = &cp
	}
	ret := cp
	return &ret, nil
}

func (f *fakeStore) GetTokenByAccessHash(_ context.Context, accessHash string) (*TokenRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.byAccess[accessHash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	return &cp, nil
}

func (f *fakeStore) GetTokenByRefreshHash(_ context.Context, refreshHash string) (*TokenRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.byRefresh[refreshHash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	return &cp, nil
}

func (f *fakeStore) MarkTokenRotated(_ context.Context, id int64, rotatedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.tokensByID[id]
	if !ok {
		return ErrNotFound
	}
	t := rotatedAt
	rec.RotatedAt = &t
	rec.RevokedAt = &t
	return nil
}

func (f *fakeStore) RevokeTokenByHash(_ context.Context, tokenHash string, revokedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := revokedAt
	if rec, ok := f.byAccess[tokenHash]; ok {
		rec.RevokedAt = &t
	}
	if rec, ok := f.byRefresh[tokenHash]; ok {
		rec.RevokedAt = &t
	}
	return nil
}

func (f *fakeStore) RevokeTokenFamily(_ context.Context, familyID string, revokedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	t := revokedAt
	for _, rec := range f.tokensByID {
		if rec.FamilyID == familyID {
			rec.RevokedAt = &t
		}
	}
	return nil
}

func s256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestAuthorizationCodePKCEAndSingleUse(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "oauth-pepper",
		WithClock(func() time.Time { return now }),
		WithPolicy(Policy{DynamicRegistrationEnabled: true}),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	reg, err := svc.RegisterDynamicClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:              "Desktop Mail",
		RedirectURIs:            []string{"https://app.example.com/callback"},
		GrantTypes:              []string{GrantAuthorizationCode, GrantRefreshToken},
		Scopes:                  []string{"mail:read", "mail:send"},
		TokenEndpointAuthMethod: TokenAuthMethodNone,
	})
	if err != nil {
		t.Fatalf("RegisterDynamicClient: %v", err)
	}
	if reg.ClientSecret != "" || reg.Client.Confidential {
		t.Fatal("expected public client with no secret")
	}

	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	challenge := s256Challenge(verifier)

	// Missing PKCE or plain method must fail.
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:    reg.Client.ClientID,
		TenantID:    1,
		UserID:      10,
		MailboxID:   100,
		RedirectURI: "https://app.example.com/callback",
		Scopes:      []string{"mail:read"},
	}); !errors.Is(err, ErrPKCERequired) {
		t.Fatalf("expected ErrPKCERequired, got %v", err)
	}
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		UserID:              10,
		MailboxID:           100,
		RedirectURI:         "https://app.example.com/callback",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       verifier,
		CodeChallengeMethod: "plain",
	}); !errors.Is(err, ErrUnsupportedChallengeMethod) {
		t.Fatalf("expected ErrUnsupportedChallengeMethod, got %v", err)
	}

	// Redirect URI mismatch must fail.
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		UserID:              10,
		MailboxID:           100,
		RedirectURI:         "https://app.example.com/callback?extra=1",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	}); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("expected ErrInvalidRedirectURI, got %v", err)
	}

	authResp, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		UserID:              10,
		MailboxID:           100,
		RedirectURI:         "https://app.example.com/callback",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}

	// Wrong verifier fails and consumes the single-use code.
	if _, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         authResp.Code,
		RedirectURI:  "https://app.example.com/callback",
		CodeVerifier: "wrong-verifier-that-is-at-least-43-characters-long-12345",
	}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for wrong verifier, got %v", err)
	}

	// Reusing the same code even with the right verifier must fail (single-use).
	if _, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         authResp.Code,
		RedirectURI:  "https://app.example.com/callback",
		CodeVerifier: verifier,
	}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant on code reuse, got %v", err)
	}

	// Fresh code succeeds and issues verifiable access + refresh tokens.
	authResp2, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		UserID:              10,
		MailboxID:           100,
		RedirectURI:         "https://app.example.com/callback",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("Authorize 2: %v", err)
	}

	pair, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         authResp2.Code,
		RedirectURI:  "https://app.example.com/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeAuthorizationCode: %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || pair.TokenType != "Bearer" {
		t.Fatalf("unexpected token pair: %+v", pair)
	}

	info, err := svc.VerifyAccessToken(context.Background(), pair.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if info.TenantID != 1 || info.UserID != 10 || info.MailboxID != 100 {
		t.Fatalf("unexpected access token info: %+v", info)
	}
}

func TestRefreshTokenRotationAndReuseDetection(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, _ := NewService(store, "oauth-pepper",
		WithClock(func() time.Time { return now }),
		WithPolicy(Policy{DynamicRegistrationEnabled: true}),
	)

	reg, err := svc.RegisterDynamicClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:   "Mobile",
		RedirectURIs: []string{"https://app.example.com/cb"},
		GrantTypes:   []string{GrantAuthorizationCode, GrantRefreshToken},
		Scopes:       []string{"mail:read", "mail:send"},
	})
	if err != nil {
		t.Fatalf("RegisterDynamicClient: %v", err)
	}

	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	authResp, _ := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            5,
		UserID:              50,
		MailboxID:           500,
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"mail:read", "mail:send"},
		CodeChallenge:       s256Challenge(verifier),
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	pair1, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         authResp.Code,
		RedirectURI:  "https://app.example.com/cb",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeAuthorizationCode: %v", err)
	}

	// Rotate refresh token -> succeeds and returns pair2.
	pair2, err := svc.RefreshToken(context.Background(), RefreshTokenRequest{
		ClientID:     reg.Client.ClientID,
		RefreshToken: pair1.RefreshToken,
		Scopes:       []string{"mail:read"},
	})
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if pair2.RefreshToken == pair1.RefreshToken || pair2.AccessToken == pair1.AccessToken {
		t.Fatal("expected rotated tokens to differ from original")
	}

	// Reuse of rotated pair1.RefreshToken must trigger family revocation!
	if _, err := svc.RefreshToken(context.Background(), RefreshTokenRequest{
		ClientID:     reg.Client.ClientID,
		RefreshToken: pair1.RefreshToken,
	}); !errors.Is(err, ErrRefreshTokenReuse) {
		t.Fatalf("expected ErrRefreshTokenReuse, got %v", err)
	}

	// Subsequent use of pair2.AccessToken and pair2.RefreshToken must fail because family was revoked.
	if _, err := svc.VerifyAccessToken(context.Background(), pair2.AccessToken); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected pair2 access token to be revoked, got %v", err)
	}
	if _, err := svc.RefreshToken(context.Background(), RefreshTokenRequest{
		ClientID:     reg.Client.ClientID,
		RefreshToken: pair2.RefreshToken,
	}); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected pair2 refresh token to be revoked, got %v", err)
	}
}

func TestClientCredentialsAndRevokeToken(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	svc, _ := NewService(store, "oauth-pepper",
		WithClock(func() time.Time { return now }),
		WithPolicy(Policy{DynamicRegistrationEnabled: true}),
	)

	tenantID := int64(77)
	reg, err := svc.RegisterDynamicClient(context.Background(), DynamicClientRegistrationRequest{
		TenantID:                &tenantID,
		ClientName:              "CRM Sync Plugin",
		GrantTypes:              []string{GrantClientCredentials},
		Scopes:                  []string{"contacts:read", "contacts:write"},
		TokenEndpointAuthMethod: TokenAuthMethodClientSecretBasic,
	})
	if err != nil {
		t.Fatalf("RegisterDynamicClient: %v", err)
	}
	if reg.ClientSecret == "" || !reg.Client.Confidential {
		t.Fatal("expected confidential client with secret")
	}

	// Wrong tenant must fail.
	if _, err := svc.ClientCredentials(context.Background(), ClientCredentialsRequest{
		ClientID:     reg.Client.ClientID,
		ClientSecret: reg.ClientSecret,
		TenantID:     88,
		Scopes:       []string{"contacts:read"},
	}); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("expected ErrInvalidClient for wrong tenant, got %v", err)
	}

	pair, err := svc.ClientCredentials(context.Background(), ClientCredentialsRequest{
		ClientID:     reg.Client.ClientID,
		ClientSecret: reg.ClientSecret,
		TenantID:     tenantID,
		Scopes:       []string{"contacts:read"},
	})
	if err != nil {
		t.Fatalf("ClientCredentials: %v", err)
	}
	if pair.RefreshToken != "" {
		t.Fatal("client_credentials must not issue refresh token")
	}

	if _, err := svc.VerifyAccessToken(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}

	if err := svc.RevokeToken(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, err := svc.VerifyAccessToken(context.Background(), pair.AccessToken); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked after RevokeToken, got %v", err)
	}
}

func TestDynamicRegistrationPolicyGates(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	// Disabled by default.
	svcDisabled, _ := NewService(store, "pepper", WithClock(func() time.Time { return now }))
	if _, err := svcDisabled.RegisterDynamicClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:   "Blocked",
		RedirectURIs: []string{"https://app.example.com/cb"},
	}); !errors.Is(err, ErrDynamicRegistrationDisabled) {
		t.Fatalf("expected ErrDynamicRegistrationDisabled, got %v", err)
	}

	// Enabled with RequireApproval=true: client is created unapproved and cannot authorize.
	svcApproval, _ := NewService(store, "pepper",
		WithClock(func() time.Time { return now }),
		WithPolicy(Policy{DynamicRegistrationEnabled: true, RequireApproval: true}),
	)
	reg, err := svcApproval.RegisterDynamicClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:   "Pending Client",
		RedirectURIs: []string{"https://app.example.com/cb"},
		Scopes:       []string{"mail:read"},
	})
	if err != nil {
		t.Fatalf("RegisterDynamicClient: %v", err)
	}
	if reg.Client.Approved {
		t.Fatal("expected Approved=false when RequireApproval=true")
	}

	if _, err := svcApproval.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		UserID:              2,
		MailboxID:           3,
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       s256Challenge("abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"),
		CodeChallengeMethod: CodeChallengeMethodS256,
	}); !errors.Is(err, ErrClientNotApproved) {
		t.Fatalf("expected ErrClientNotApproved, got %v", err)
	}
}
