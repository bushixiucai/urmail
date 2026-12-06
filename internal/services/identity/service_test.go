package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/identity"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
)

type memOAuthStore struct {
	mu         sync.Mutex
	nextID     int64
	clients    map[string]*oauth.ClientRecord
	authCodes  map[string]*oauth.AuthCodeRecord
	tokensByID map[int64]*oauth.TokenRecord
	byAccess   map[string]*oauth.TokenRecord
	byRefresh  map[string]*oauth.TokenRecord
}

func newMemOAuthStore() *memOAuthStore {
	return &memOAuthStore{
		nextID:     1,
		clients:    make(map[string]*oauth.ClientRecord),
		authCodes:  make(map[string]*oauth.AuthCodeRecord),
		tokensByID: make(map[int64]*oauth.TokenRecord),
		byAccess:   make(map[string]*oauth.TokenRecord),
		byRefresh:  make(map[string]*oauth.TokenRecord),
	}
}

func (m *memOAuthStore) CreateClient(_ context.Context, rec *oauth.ClientRecord) (*oauth.ClientRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	cp.ID = m.nextID
	m.nextID++
	m.clients[cp.ClientID] = &cp
	ret := cp
	return &ret, nil
}

func (m *memOAuthStore) GetClientByID(_ context.Context, clientID string) (*oauth.ClientRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.clients[clientID]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (m *memOAuthStore) CreateAuthCode(_ context.Context, rec *oauth.AuthCodeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	m.authCodes[cp.CodeHash] = &cp
	return nil
}

func (m *memOAuthStore) ConsumeAuthCode(_ context.Context, codeHash string, consumedAt time.Time) (*oauth.AuthCodeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.authCodes[codeHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	if rec.ConsumedAt != nil {
		return nil, oauth.ErrInvalidGrant
	}
	t := consumedAt
	rec.ConsumedAt = &t
	cp := *rec
	return &cp, nil
}

func (m *memOAuthStore) CreateToken(_ context.Context, rec *oauth.TokenRecord) (*oauth.TokenRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *rec
	cp.ID = m.nextID
	m.nextID++
	m.tokensByID[cp.ID] = &cp
	m.byAccess[cp.AccessTokenHash] = &cp
	if cp.RefreshTokenHash != "" {
		m.byRefresh[cp.RefreshTokenHash] = &cp
	}
	ret := cp
	return &ret, nil
}

func (m *memOAuthStore) GetTokenByAccessHash(_ context.Context, accessHash string) (*oauth.TokenRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.byAccess[accessHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (m *memOAuthStore) GetTokenByRefreshHash(_ context.Context, refreshHash string) (*oauth.TokenRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.byRefresh[refreshHash]
	if !ok {
		return nil, oauth.ErrNotFound
	}
	cp := *rec
	return &cp, nil
}

func (m *memOAuthStore) MarkTokenRotated(_ context.Context, id int64, rotatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.tokensByID[id]
	if !ok {
		return oauth.ErrNotFound
	}
	t := rotatedAt
	rec.RotatedAt = &t
	rec.RevokedAt = &t
	return nil
}

func (m *memOAuthStore) RevokeTokenByHash(_ context.Context, tokenHash string, revokedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := revokedAt
	if rec, ok := m.byAccess[tokenHash]; ok {
		rec.RevokedAt = &t
	}
	if rec, ok := m.byRefresh[tokenHash]; ok {
		rec.RevokedAt = &t
	}
	return nil
}

func (m *memOAuthStore) RevokeTokenFamily(_ context.Context, familyID string, revokedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := revokedAt
	for _, rec := range m.tokensByID {
		if rec.FamilyID == familyID {
			rec.RevokedAt = &t
		}
	}
	return nil
}

func (m *memOAuthStore) ListTokensByDevice(_ context.Context, tenantID int64, deviceID string) ([]*oauth.TokenRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*oauth.TokenRecord
	for _, rec := range m.tokensByID {
		if rec.TenantID == tenantID && rec.DeviceID == deviceID && rec.RevokedAt == nil {
			cp := *rec
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *memOAuthStore) RevokeTokensByDevice(_ context.Context, tenantID int64, deviceID string, revokedAt time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	families := make(map[string]struct{})
	for _, rec := range m.tokensByID {
		if rec.TenantID == tenantID && rec.DeviceID == deviceID && rec.FamilyID != "" {
			families[rec.FamilyID] = struct{}{}
		}
	}
	t := revokedAt
	var count int64
	for _, rec := range m.tokensByID {
		if rec.TenantID != tenantID || rec.RevokedAt != nil {
			continue
		}
		_, inFam := families[rec.FamilyID]
		if rec.DeviceID == deviceID || inFam {
			rec.RevokedAt = &t
			count++
		}
	}
	return count, nil
}

func TestIdentityGRPC_BufconnLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	oauthStore := newMemOAuthStore()
	oauthSvc, err := oauth.NewService(oauthStore, "grpc-pepper", oauth.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("oauth.NewService: %v", err)
	}
	if _, err := oauthSvc.EnsureOfficialPublicClient(context.Background()); err != nil {
		t.Fatalf("EnsureOfficialPublicClient: %v", err)
	}

	signer, err := principal.NewHMACSigner("kid-1", []byte("super-secret-key"), principal.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	svc, err := identity.New(identity.Options{
		OAuth:  oauthSvc,
		Signer: signer,
	})
	if err != nil {
		t.Fatalf("identity.New: %v", err)
	}

	// Issue an OAuth token bound to a device and admin subject.
	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authResp, err := oauthSvc.Authorize(context.Background(), oauth.AuthorizeRequest{
		ClientID:            oauth.OfficialPublicClientID,
		TenantID:            1,
		SubType:             oauth.SubTypeMailbox,
		AccountProfileID:    888,
		DeviceID:            "mac-app-1",
		RedirectURI:         "urmail://oauth/callback",
		Scopes:              []string{"mail:read", "offline_access"},
		CodeChallenge:       challenge,
		CodeChallengeMethod: oauth.CodeChallengeMethodS256,
	})
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	pair, err := oauthSvc.ExchangeAuthorizationCode(context.Background(), oauth.AuthorizationCodeTokenRequest{
		ClientID:     oauth.OfficialPublicClientID,
		Code:         authResp.Code,
		RedirectURI:  "urmail://oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeAuthorizationCode: %v", err)
	}

	lis := grpcx.ListenBufconn(0)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(
			signer,
			grpcx.WithAllowAnonymous(true),
			grpcx.WithClock(func() time.Time { return now }),
		)),
	)
	svc.RegisterGRPC(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpcx.DialBufconn(lis, grpc.WithUnaryInterceptor(grpcx.UnaryClientInterceptor(signer)))
	if err != nil {
		t.Fatalf("DialBufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client := identity.NewClient(conn)

	// 1. Health
	hResp, err := client.Health(context.Background(), &identity.HealthRequest{})
	if err != nil || hResp.Status != "ok" || hResp.Service != "identity" {
		t.Fatalf("Health failed: resp=%+v err=%v", hResp, err)
	}

	// 2. IntrospectToken
	inResp, err := client.IntrospectToken(context.Background(), &identity.IntrospectTokenRequest{Token: pair.AccessToken})
	if err != nil {
		t.Fatalf("IntrospectToken: %v", err)
	}
	if !inResp.Active || inResp.SubType != oauth.SubTypeMailbox || inResp.AccountProfileID != 888 || inResp.DeviceID != "mac-app-1" {
		t.Fatalf("unexpected IntrospectToken response: %+v", inResp)
	}

	// 3. ResolvePrincipal
	rpResp, err := client.ResolvePrincipal(context.Background(), &identity.ResolvePrincipalRequest{Token: pair.AccessToken})
	if err != nil {
		t.Fatalf("ResolvePrincipal: %v", err)
	}
	if rpResp.Principal.SubType != principal.SubTypeMailbox || rpResp.Principal.AccountProfileID != 888 || rpResp.PrincipalToken == "" {
		t.Fatalf("unexpected ResolvePrincipal response: %+v", rpResp)
	}
	verifiedPrincipal, err := signer.Verify(rpResp.PrincipalToken, now)
	if err != nil || verifiedPrincipal.AccountProfileID != 888 {
		t.Fatalf("failed to verify returned PrincipalToken: p=%+v err=%v", verifiedPrincipal, err)
	}

	// 4. RevokeDeviceTokens -> IntrospectToken becomes inactive, ResolvePrincipal returns Unauthenticated.
	revResp, err := client.RevokeDeviceTokens(context.Background(), &identity.RevokeDeviceTokensRequest{
		TenantID: 1,
		DeviceID: "mac-app-1",
	})
	if err != nil || revResp.RevokedCount == 0 {
		t.Fatalf("RevokeDeviceTokens failed: resp=%+v err=%v", revResp, err)
	}

	inAfter, err := client.IntrospectToken(context.Background(), &identity.IntrospectTokenRequest{Token: pair.AccessToken})
	if err != nil || inAfter.Active {
		t.Fatalf("expected inactive token after device revocation, got resp=%+v err=%v", inAfter, err)
	}
	if _, err := client.ResolvePrincipal(context.Background(), &identity.ResolvePrincipalRequest{Token: pair.AccessToken}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after device revocation, got %v", err)
	}
}
