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
	deviceCodes  map[string]*DeviceCodeRecord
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
		deviceCodes:  make(map[string]*DeviceCodeRecord),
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

func (f *fakeStore) ListClients(_ context.Context, _ *int64) ([]*ClientRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*ClientRecord, 0, len(f.clients))
	for _, rec := range f.clients {
		cp := *rec
		out = append(out, &cp)
	}
	return out, nil
}

func (f *fakeStore) SetClientApproved(_ context.Context, clientID string, approved bool) (*ClientRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.clients[clientID]
	if !ok {
		return nil, ErrNotFound
	}
	rec.Approved = approved
	if approved && (rec.TrustTier == TrustTierUnverified || rec.TrustTier == "") {
		rec.TrustTier = TrustTierApproved
	} else if !approved && rec.TrustTier == TrustTierApproved {
		rec.TrustTier = TrustTierUnverified
	}
	cp := *rec
	return &cp, nil
}

func (f *fakeStore) RevokeClient(_ context.Context, clientID string, revokedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.clients[clientID]
	if !ok {
		return ErrNotFound
	}
	t := revokedAt
	rec.RevokedAt = &t
	return nil
}

func (f *fakeStore) CreateDeviceCode(_ context.Context, rec *DeviceCodeRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	f.deviceCodes[cp.DeviceCodeHash] = &cp
	return nil
}

func (f *fakeStore) GetDeviceCodeByHash(_ context.Context, deviceCodeHash string) (*DeviceCodeRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.deviceCodes[deviceCodeHash]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	return &cp, nil
}

func (f *fakeStore) GetDeviceCodeByUserCode(_ context.Context, userCode string) (*DeviceCodeRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, rec := range f.deviceCodes {
		if rec.UserCode == userCode {
			cp := *rec
			cp.Scopes = append([]string(nil), rec.Scopes...)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) UpdateDeviceCode(_ context.Context, rec *DeviceCodeRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.deviceCodes[rec.DeviceCodeHash]; !ok {
		return ErrNotFound
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	f.deviceCodes[cp.DeviceCodeHash] = &cp
	return nil
}

func (f *fakeStore) ConsumeDeviceCode(_ context.Context, deviceCodeHash string) (*DeviceCodeRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.deviceCodes[deviceCodeHash]
	if !ok || rec.Status != DeviceStatusAuthorized {
		return nil, ErrInvalidGrant
	}
	rec.Status = DeviceStatusConsumed
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	return &cp, nil
}

func (f *fakeStore) ListTokensByDevice(_ context.Context, tenantID int64, deviceID string) ([]*TokenRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*TokenRecord
	for _, rec := range f.tokensByID {
		if rec.TenantID == tenantID && rec.DeviceID == deviceID && rec.RevokedAt == nil {
			cp := *rec
			cp.Scopes = append([]string(nil), rec.Scopes...)
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeStore) RevokeTokensByDevice(_ context.Context, tenantID int64, deviceID string, revokedAt time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	families := make(map[string]struct{})
	for _, rec := range f.tokensByID {
		if rec.TenantID == tenantID && rec.DeviceID == deviceID && rec.FamilyID != "" {
			families[rec.FamilyID] = struct{}{}
		}
	}
	t := revokedAt
	var count int64
	for _, rec := range f.tokensByID {
		if rec.TenantID != tenantID || rec.RevokedAt != nil {
			continue
		}
		_, inFamily := families[rec.FamilyID]
		if rec.DeviceID == deviceID || inFamily {
			rec.RevokedAt = &t
			count++
		}
	}
	return count, nil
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

	// Omitted TenantID and omitted Scopes should default to client's tenant and AllowedScopes.
	defaultPair, err := svc.ClientCredentials(context.Background(), ClientCredentialsRequest{
		ClientID:     reg.Client.ClientID,
		ClientSecret: reg.ClientSecret,
	})
	if err != nil {
		t.Fatalf("ClientCredentials with defaults: %v", err)
	}
	if defaultPair.TenantID != tenantID || len(defaultPair.Scopes) != 2 {
		t.Fatalf("unexpected default token pair: %+v", defaultPair)
	}

	// Client with empty AllowedScopes and omitted Scopes should default to ["plugin:host"] and tenant 1.
	emptyScopeReg, err := svc.RegisterInternalClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:              "plugin:external-mail",
		GrantTypes:              []string{GrantClientCredentials},
		TokenEndpointAuthMethod: TokenAuthMethodClientSecretBasic,
	})
	if err != nil {
		t.Fatalf("RegisterInternalClient: %v", err)
	}
	emptyScopePair, err := svc.ClientCredentials(context.Background(), ClientCredentialsRequest{
		ClientID:     emptyScopeReg.Client.ClientID,
		ClientSecret: emptyScopeReg.ClientSecret,
	})
	if err != nil {
		t.Fatalf("ClientCredentials empty AllowedScopes: %v", err)
	}
	if emptyScopePair.TenantID != 1 || len(emptyScopePair.Scopes) != 1 || emptyScopePair.Scopes[0] != "plugin:host" {
		t.Fatalf("unexpected empty-scope default pair: %+v", emptyScopePair)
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

func TestDualSubjectSeparation_MailboxAndAdmin(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "oauth-pepper", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	reg, err := svc.RegisterInternalClient(context.Background(), DynamicClientRegistrationRequest{
		ClientName:   "Dual Subject Client",
		RedirectURIs: []string{"https://app.example.com/cb"},
		GrantTypes:   []string{GrantAuthorizationCode, GrantRefreshToken},
	})
	if err != nil {
		t.Fatalf("RegisterInternalClient: %v", err)
	}

	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	challenge := s256Challenge(verifier)

	// 1. Mailbox subject: UserID=0 is allowed when AccountProfileID or MailboxID > 0.
	//    Admin scopes must be rejected.
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		SubType:             SubTypeMailbox,
		AccountProfileID:    700,
		DeviceID:            "dev-mb-1",
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"domains:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	}); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope for admin scope on mailbox subject, got %v", err)
	}

	mbAuth, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		SubType:             SubTypeMailbox,
		AccountProfileID:    700,
		DeviceID:            "dev-mb-1",
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"mail:read", "offline_access"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("mailbox Authorize: %v", err)
	}
	mbPair, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         mbAuth.Code,
		RedirectURI:  "https://app.example.com/cb",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("mailbox ExchangeAuthorizationCode: %v", err)
	}
	if mbPair.SubType != SubTypeMailbox || mbPair.AccountProfileID != 700 || mbPair.UserID != 0 || mbPair.DeviceID != "dev-mb-1" {
		t.Fatalf("unexpected mailbox token pair: %+v", mbPair)
	}

	// 2. Admin subject: MailboxID=0 is allowed when UserID > 0.
	//    Must reject scopes outside admin's RBAC permissions.
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		SubType:             SubTypeAdmin,
		UserID:              42,
		AdminPermissions:    []string{"domains:read"},
		DomainScope:         "selected",
		AllowedDomainIDs:    []int64{10, 20},
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"domains:write"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	}); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope when admin lacks RBAC permission, got %v", err)
	}

	admAuth, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            reg.Client.ClientID,
		TenantID:            1,
		SubType:             SubTypeAdmin,
		UserID:              42,
		DeviceID:            "dev-adm-1",
		IsSuperAdmin:        false,
		DomainScope:         "selected",
		AllowedDomainIDs:    []int64{10, 20},
		AdminPermissions:    []string{"domains:read"},
		RedirectURI:         "https://app.example.com/cb",
		Scopes:              []string{"domains:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("admin Authorize: %v", err)
	}
	admPair, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     reg.Client.ClientID,
		Code:         admAuth.Code,
		RedirectURI:  "https://app.example.com/cb",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("admin ExchangeAuthorizationCode: %v", err)
	}
	if admPair.SubType != SubTypeAdmin || admPair.UserID != 42 || admPair.MailboxID != 0 || admPair.DomainScope != "selected" || len(admPair.AllowedDomainIDs) != 2 {
		t.Fatalf("unexpected admin token pair: %+v", admPair)
	}
	info, err := svc.VerifyAccessToken(context.Background(), admPair.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken admin: %v", err)
	}
	if info.SubType != SubTypeAdmin || info.DomainScope != "selected" || len(info.AllowedDomainIDs) != 2 {
		t.Fatalf("unexpected admin access token info: %+v", info)
	}
}

func TestTieredClientRegistrationAndOfficialPublicClient(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// Disabled global self-registration blocks RegisterFromMetadataDocument.
	svcDisabled, _ := NewService(store, "pepper", WithClock(func() time.Time { return now }))
	if _, err := svcDisabled.RegisterFromMetadataDocument(context.Background(), MetadataDocumentRegistrationRequest{
		ClientMetadataURL: "https://client.example.com/oauth-meta.json",
		Document: &ClientMetadataDocument{
			ClientName:   "3rd Party Mail",
			RedirectURIs: []string{"https://client.example.com/cb"},
			Scopes:       []string{"mail:read"},
		},
	}); !errors.Is(err, ErrDynamicRegistrationDisabled) {
		t.Fatalf("expected ErrDynamicRegistrationDisabled, got %v", err)
	}

	svc, _ := NewService(store, "pepper",
		WithClock(func() time.Time { return now }),
		WithPolicy(Policy{DynamicRegistrationEnabled: true}),
	)

	// Unverified client requesting mail:send at registration must be rejected.
	if _, err := svc.RegisterFromMetadataDocument(context.Background(), MetadataDocumentRegistrationRequest{
		ClientMetadataURL: "https://client.example.com/oauth-meta.json",
		Document: &ClientMetadataDocument{
			ClientName:   "High Risk App",
			RedirectURIs: []string{"https://client.example.com/cb"},
			Scopes:       []string{"mail:read", "mail:send"},
		},
	}); !errors.Is(err, ErrScopeRequiresApproval) {
		t.Fatalf("expected ErrScopeRequiresApproval for mail:send on unverified client, got %v", err)
	}

	// Unverified client with low-risk scopes succeeds.
	unverified, err := svc.RegisterFromMetadataDocument(context.Background(), MetadataDocumentRegistrationRequest{
		ClientMetadataURL: "https://client.example.com/oauth-meta.json",
		Document: &ClientMetadataDocument{
			ClientName:   "Reader App",
			RedirectURIs: []string{"https://client.example.com/cb"},
			Scopes:       []string{"mail:read", "mail:draft", "offline_access"},
		},
	})
	if err != nil {
		t.Fatalf("RegisterFromMetadataDocument: %v", err)
	}
	if unverified.Client.TrustTier != TrustTierUnverified || unverified.Client.ClientMetadataURL != "https://client.example.com/oauth-meta.json" {
		t.Fatalf("unexpected unverified client: %+v", unverified.Client)
	}

	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	challenge := s256Challenge(verifier)

	// Unverified client can authorize mail:read.
	if _, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            unverified.Client.ClientID,
		TenantID:            1,
		MailboxID:           10,
		RedirectURI:         "https://client.example.com/cb",
		Scopes:              []string{"mail:read"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	}); err != nil {
		t.Fatalf("unverified Authorize mail:read failed: %v", err)
	}

	// Promote to approved -> TrustTier becomes approved.
	promoted, err := svc.SetClientApproved(context.Background(), unverified.Client.ClientID, true)
	if err != nil {
		t.Fatalf("SetClientApproved: %v", err)
	}
	if promoted.TrustTier != TrustTierApproved {
		t.Fatalf("expected TrustTierApproved after approval, got %q", promoted.TrustTier)
	}

	// Built-in official public client urmail-official-app.
	official, err := svc.EnsureOfficialPublicClient(context.Background())
	if err != nil {
		t.Fatalf("EnsureOfficialPublicClient: %v", err)
	}
	if official.ClientID != OfficialPublicClientID || !official.IsOfficialPublic || official.TrustTier != TrustTierOfficialPublic {
		t.Fatalf("unexpected official public client: %+v", official)
	}
	offAuth, err := svc.Authorize(context.Background(), AuthorizeRequest{
		ClientID:            OfficialPublicClientID,
		TenantID:            1,
		MailboxID:           99,
		DeviceID:            "ios-device-1",
		RedirectURI:         "urmail://oauth/callback",
		Scopes:              []string{"mail:read", "mail:send", "offline_access"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("official client Authorize with custom scheme: %v", err)
	}
	offPair, err := svc.ExchangeAuthorizationCode(context.Background(), AuthorizationCodeTokenRequest{
		ClientID:     OfficialPublicClientID,
		Code:         offAuth.Code,
		RedirectURI:  "urmail://oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("official client ExchangeAuthorizationCode: %v", err)
	}
	if offPair.DeviceID != "ios-device-1" || offPair.RefreshToken == "" {
		t.Fatalf("unexpected official client token pair: %+v", offPair)
	}
}

func TestRFC8414AndRFC9728Metadata(t *testing.T) {
	as := AuthorizationServerMetadata("https://mail.example.com/")
	if as.Issuer != "https://mail.example.com" {
		t.Fatalf("unexpected issuer: %q", as.Issuer)
	}
	if as.AuthorizationEndpoint != "https://mail.example.com/oauth/authorize" ||
		as.TokenEndpoint != "https://mail.example.com/oauth/token" ||
		as.DeviceAuthorizationEndpoint != "https://mail.example.com/oauth/device_authorization" ||
		!as.ClientIDMetadataDocumentSupported {
		t.Fatalf("unexpected AS metadata: %+v", as)
	}

	pr := ProtectedResourceMetadata("https://api.example.com/", "https://mail.example.com/")
	if pr.Resource != "https://api.example.com" || len(pr.AuthorizationServers) != 1 || pr.AuthorizationServers[0] != "https://mail.example.com" {
		t.Fatalf("unexpected PR metadata: %+v", pr)
	}
}

func TestDeviceFlowAndDeviceTokenRevocation(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(store, "oauth-pepper", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.EnsureOfficialPublicClient(context.Background()); err != nil {
		t.Fatalf("EnsureOfficialPublicClient: %v", err)
	}

	// Start device authorization.
	dc, err := svc.StartDeviceAuthorization(context.Background(), DeviceAuthorizationRequest{
		ClientID:        OfficialPublicClientID,
		Scopes:          []string{"mail:read", "offline_access"},
		SubType:         SubTypeMailbox,
		DeviceID:        "tv-client-1",
		VerificationURI: "https://mail.example.com/oauth/device",
	})
	if err != nil {
		t.Fatalf("StartDeviceAuthorization: %v", err)
	}
	if dc.DeviceCode == "" || dc.UserCode == "" || dc.Interval != 5 {
		t.Fatalf("unexpected device auth response: %+v", dc)
	}

	// First poll -> authorization_pending.
	if _, err := svc.PollDeviceToken(context.Background(), DeviceTokenRequest{
		ClientID:   OfficialPublicClientID,
		DeviceCode: dc.DeviceCode,
	}); !errors.Is(err, ErrAuthorizationPending) {
		t.Fatalf("expected ErrAuthorizationPending, got %v", err)
	}

	// Immediate second poll -> slow_down.
	now = now.Add(1 * time.Second)
	if _, err := svc.PollDeviceToken(context.Background(), DeviceTokenRequest{
		ClientID:   OfficialPublicClientID,
		DeviceCode: dc.DeviceCode,
	}); !errors.Is(err, ErrSlowDown) {
		t.Fatalf("expected ErrSlowDown, got %v", err)
	}

	// Approve device code.
	if err := svc.ApproveDeviceCode(context.Background(), ApproveDeviceCodeRequest{
		UserCode:  dc.UserCode,
		TenantID:  1,
		SubType:   SubTypeMailbox,
		MailboxID: 55,
	}); err != nil {
		t.Fatalf("ApproveDeviceCode: %v", err)
	}

	// Poll succeeds and issues token pair bound to device_id.
	pair, err := svc.PollDeviceToken(context.Background(), DeviceTokenRequest{
		ClientID:   OfficialPublicClientID,
		DeviceCode: dc.DeviceCode,
	})
	if err != nil {
		t.Fatalf("PollDeviceToken after approval: %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || pair.DeviceID != "tv-client-1" || pair.MailboxID != 55 {
		t.Fatalf("unexpected device token pair: %+v", pair)
	}

	// Rotate once, then revoke by device_id -> revokes entire family.
	pair2, err := svc.RefreshToken(context.Background(), RefreshTokenRequest{
		ClientID:     OfficialPublicClientID,
		RefreshToken: pair.RefreshToken,
	})
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}

	active, err := svc.ListDeviceTokens(context.Background(), 1, "tv-client-1")
	if err != nil || len(active) != 1 {
		t.Fatalf("expected 1 active device token, got len=%d err=%v", len(active), err)
	}

	revoked, err := svc.RevokeDeviceTokens(context.Background(), 1, "tv-client-1")
	if err != nil || revoked == 0 {
		t.Fatalf("RevokeDeviceTokens: count=%d err=%v", revoked, err)
	}
	if _, err := svc.VerifyAccessToken(context.Background(), pair2.AccessToken); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked after device revocation, got %v", err)
	}

	// Denied and expired device flow paths.
	dcDeny, _ := svc.StartDeviceAuthorization(context.Background(), DeviceAuthorizationRequest{
		ClientID: OfficialPublicClientID,
		Scopes:   []string{"mail:read"},
	})
	_ = svc.ApproveDeviceCode(context.Background(), ApproveDeviceCodeRequest{UserCode: dcDeny.UserCode, Deny: true})
	if _, err := svc.PollDeviceToken(context.Background(), DeviceTokenRequest{
		ClientID:   OfficialPublicClientID,
		DeviceCode: dcDeny.DeviceCode,
	}); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied, got %v", err)
	}

	dcExp, _ := svc.StartDeviceAuthorization(context.Background(), DeviceAuthorizationRequest{
		ClientID: OfficialPublicClientID,
		Scopes:   []string{"mail:read"},
	})
	now = now.Add(15 * time.Minute)
	if _, err := svc.PollDeviceToken(context.Background(), DeviceTokenRequest{
		ClientID:   OfficialPublicClientID,
		DeviceCode: dcExp.DeviceCode,
	}); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken, got %v", err)
	}
}
