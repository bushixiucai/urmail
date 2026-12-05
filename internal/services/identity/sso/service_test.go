package sso

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"net/url"
	"sync"
	"testing"
	"time"
)

type memoryStore struct {
	mu          sync.Mutex
	nextID      int64
	providers   map[int64]Provider
	identities  map[string]Identity
	syncRuns    []LDAPSyncRun
	bypassCheck bool
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		nextID:     1,
		providers:  make(map[int64]Provider),
		identities: make(map[string]Identity),
	}
}

func identityKey(tenantID, providerID int64, subject string) string {
	return string(rune(tenantID)) + ":" + string(rune(providerID)) + ":" + subject
}

func (m *memoryStore) CreateProvider(_ context.Context, tenantID int64, p Provider) (*Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextID
	m.nextID++
	p.ID = id
	p.TenantID = tenantID
	m.providers[id] = p
	cp := p
	return &cp, nil
}

func (m *memoryStore) GetProvider(_ context.Context, tenantID, providerID int64) (*Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[providerID]
	if !ok {
		return nil, ErrNotFound
	}
	if !m.bypassCheck && p.TenantID != tenantID {
		return nil, ErrNotFound
	}
	cp := p
	return &cp, nil
}

func (m *memoryStore) ListProviders(_ context.Context, tenantID int64) ([]Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Provider
	for _, p := range m.providers {
		if p.TenantID == tenantID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memoryStore) UpdateProvider(_ context.Context, tenantID int64, p Provider) (*Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.providers[p.ID]
	if !ok || cur.TenantID != tenantID {
		return nil, ErrNotFound
	}
	p.TenantID = tenantID
	m.providers[p.ID] = p
	cp := p
	return &cp, nil
}

func (m *memoryStore) DeleteProvider(_ context.Context, tenantID, providerID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.providers[providerID]
	if !ok || cur.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.providers, providerID)
	return nil
}

func (m *memoryStore) BindIdentity(_ context.Context, tenantID, providerID int64, externalSubject string, userID int64, mailboxID *int64) (*Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextID
	m.nextID++
	rec := Identity{
		ID:              id,
		TenantID:        tenantID,
		ProviderID:      providerID,
		ExternalSubject: externalSubject,
		UserID:          userID,
		MailboxID:       mailboxID,
		CreatedAt:       time.Now().UTC(),
	}
	m.identities[identityKey(tenantID, providerID, externalSubject)] = rec
	cp := rec
	return &cp, nil
}

func (m *memoryStore) GetIdentity(_ context.Context, tenantID, providerID int64, externalSubject string) (*Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.identities[identityKey(tenantID, providerID, externalSubject)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := rec
	return &cp, nil
}

func (m *memoryStore) RecordLDAPSyncRun(_ context.Context, tenantID int64, run LDAPSyncRun) (*LDAPSyncRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run.ID = m.nextID
	m.nextID++
	run.TenantID = tenantID
	m.syncRuns = append(m.syncRuns, run)
	cp := run
	return &cp, nil
}

func (m *memoryStore) ListLDAPSyncRuns(_ context.Context, tenantID, providerID int64, limit int) ([]LDAPSyncRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []LDAPSyncRun
	for i := len(m.syncRuns) - 1; i >= 0; i-- {
		r := m.syncRuns[i]
		if r.TenantID == tenantID && r.ProviderID == providerID {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

type memoryUser struct {
	ID              int64
	TenantID        int64
	Email           string
	DisplayName     string
	MailboxID       int64
	Disabled        bool
	AppPasswordOnly bool
}

type memoryProvisioner struct {
	mu     sync.Mutex
	nextID int64
	users  map[int64]*memoryUser
}

func newMemoryProvisioner() *memoryProvisioner {
	return &memoryProvisioner{
		nextID: 100,
		users:  make(map[int64]*memoryUser),
	}
}

func (p *memoryProvisioner) ResolveOrProvisionUser(_ context.Context, tenantID int64, email, displayName string) (int64, *int64, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.users {
		if u.TenantID == tenantID && u.Email == email {
			mb := u.MailboxID
			return u.ID, &mb, false, nil
		}
	}
	id := p.nextID
	p.nextID++
	mb := id + 1000
	p.users[id] = &memoryUser{
		ID:          id,
		TenantID:    tenantID,
		Email:       email,
		DisplayName: displayName,
		MailboxID:   mb,
	}
	return id, &mb, true, nil
}

func (p *memoryProvisioner) DisableUser(_ context.Context, tenantID, userID int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[userID]
	if !ok || u.TenantID != tenantID {
		return ErrNotFound
	}
	u.Disabled = true
	return nil
}

func (p *memoryProvisioner) SetAppPasswordOnly(_ context.Context, tenantID, userID int64, enabled bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[userID]
	if !ok || u.TenantID != tenantID {
		return ErrNotFound
	}
	u.AppPasswordOnly = enabled
	return nil
}

type stubOIDCExchanger struct {
	fn func(ctx context.Context, cfg OIDCConfig, code, codeVerifier, expectedNonce string) (*OIDCTokenClaims, error)
}

func (s *stubOIDCExchanger) ExchangeAndVerify(ctx context.Context, cfg OIDCConfig, code, codeVerifier, expectedNonce string) (*OIDCTokenClaims, error) {
	return s.fn(ctx, cfg, code, codeVerifier, expectedNonce)
}

type stubSAMLVerifier struct {
	fn func(ctx context.Context, cfg SAMLConfig, samlResponseB64 string) (*SAMLAssertion, error)
}

func (s *stubSAMLVerifier) VerifyResponse(ctx context.Context, cfg SAMLConfig, samlResponseB64 string) (*SAMLAssertion, error) {
	return s.fn(ctx, cfg, samlResponseB64)
}

type stubLDAPClient struct {
	fn func(ctx context.Context, cfg LDAPConfig) ([]LDAPUser, error)
}

func (s *stubLDAPClient) ListUsers(ctx context.Context, cfg LDAPConfig) ([]LDAPUser, error) {
	return s.fn(ctx, cfg)
}

func newTestService(t *testing.T, optsModifier func(*Options)) (*Service, *memoryStore, *memoryProvisioner) {
	t.Helper()
	store := newMemoryStore()
	prov := newMemoryProvisioner()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := NewAESGCMCipher(key)
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	opts := Options{
		Store:       store,
		Provisioner: prov,
		Cipher:      cipher,
	}
	if optsModifier != nil {
		optsModifier(&opts)
	}
	svc, err := NewService(opts)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, store, prov
}

func TestOIDC_PKCEAndStateReplayRejection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	var seenVerifier string
	svc, _, _ := newTestService(t, func(o *Options) {
		o.Now = func() time.Time { return now }
		o.OIDCExchanger = &stubOIDCExchanger{
			fn: func(_ context.Context, cfg OIDCConfig, code, codeVerifier, expectedNonce string) (*OIDCTokenClaims, error) {
				seenVerifier = codeVerifier
				if code != "auth-code-1" {
					return nil, errors.New("bad code")
				}
				return &OIDCTokenClaims{
					Subject: "oidc-sub-123",
					Email:   "alice@tenant1.example",
					Name:    "Alice",
					Nonce:   expectedNonce,
					Issuer:  cfg.Issuer,
				}, nil
			},
		}
	})

	p, err := svc.RegisterProvider(ctx, 1, "Okta", ProtocolOIDC, true, OIDCConfig{
		Issuer:        "https://idp.example.com",
		ClientID:      "client-1",
		ClientSecret:  "secret-1",
		AuthEndpoint:  "https://idp.example.com/authorize",
		TokenEndpoint: "https://idp.example.com/token",
		RedirectURI:   "https://mail.example.com/sso/oidc/callback",
	})
	if err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	start, err := svc.StartOIDCLogin(ctx, 1, p.ID)
	if err != nil {
		t.Fatalf("StartOIDCLogin: %v", err)
	}
	if start.CodeChallengeMethod != "S256" {
		t.Fatalf("expected S256, got %q", start.CodeChallengeMethod)
	}
	sum := sha256.Sum256([]byte(start.CodeVerifier))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if start.CodeChallenge != wantChallenge {
		t.Fatalf("PKCE challenge mismatch: got %q, want %q", start.CodeChallenge, wantChallenge)
	}

	parsedURL, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatalf("parse AuthorizationURL: %v", err)
	}
	if parsedURL.Query().Get("state") != start.State || parsedURL.Query().Get("code_challenge") != wantChallenge {
		t.Fatalf("authorization URL missing expected PKCE/state params: %s", start.AuthorizationURL)
	}

	res, err := svc.CompleteOIDCLogin(ctx, 1, p.ID, start.State, "auth-code-1")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin: %v", err)
	}
	if seenVerifier != start.CodeVerifier {
		t.Fatalf("exchanger did not receive original code_verifier")
	}
	if !res.Created || res.TenantID != 1 || res.ExternalSubject != "oidc-sub-123" {
		t.Fatalf("unexpected login result: %+v", res)
	}

	// Replay the same state must be rejected.
	if _, err := svc.CompleteOIDCLogin(ctx, 1, p.ID, start.State, "auth-code-1"); !errors.Is(err, ErrStateReplayed) {
		t.Fatalf("expected ErrStateReplayed, got %v", err)
	}

	// Second login for same user should reuse existing identity (Created == false).
	start2, err := svc.StartOIDCLogin(ctx, 1, p.ID)
	if err != nil {
		t.Fatalf("StartOIDCLogin 2: %v", err)
	}
	res2, err := svc.CompleteOIDCLogin(ctx, 1, p.ID, start2.State, "auth-code-1")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin 2: %v", err)
	}
	if res2.Created || res2.UserID != res.UserID {
		t.Fatalf("expected existing user %d with Created=false, got %+v", res.UserID, res2)
	}
}

func TestSAML_MetadataAndAssertionReplayRejection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	svc, _, _ := newTestService(t, func(o *Options) {
		o.Now = func() time.Time { return now }
		o.SAMLVerifier = &stubSAMLVerifier{
			fn: func(_ context.Context, cfg SAMLConfig, _ string) (*SAMLAssertion, error) {
				return &SAMLAssertion{
					AssertionID:  "assert-xyz-999",
					Issuer:       cfg.IdPEntityID,
					Audience:     cfg.SPEntityID,
					Subject:      "saml-user-1",
					Email:        "bob@tenant1.example",
					DisplayName:  "Bob",
					NotBefore:    now.Add(-1 * time.Minute),
					NotOnOrAfter: now.Add(5 * time.Minute),
				}, nil
			},
		}
	})

	p, err := svc.RegisterProvider(ctx, 1, "AzureAD", ProtocolSAML, true, SAMLConfig{
		SPEntityID:           "https://mail.example.com/sso/saml/1",
		ACSURL:               "https://mail.example.com/sso/saml/1/acs",
		IdPEntityID:          "https://sts.windows.net/tenant1",
		IdPSSOURL:            "https://login.microsoftonline.com/tenant1/saml2",
		WantAssertionsSigned: true,
	})
	if err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	metaXML, err := svc.GenerateSPMetadata(ctx, 1, p.ID)
	if err != nil {
		t.Fatalf("GenerateSPMetadata: %v", err)
	}
	var parsed samlEntityDescriptor
	if err := xml.Unmarshal(metaXML, &parsed); err != nil {
		t.Fatalf("invalid SP metadata XML: %v\n%s", err, string(metaXML))
	}
	if parsed.EntityID != "https://mail.example.com/sso/saml/1" ||
		parsed.SPSSODescriptor.AssertionConsumerService.Location != "https://mail.example.com/sso/saml/1/acs" {
		t.Fatalf("unexpected SP metadata content: %+v", parsed)
	}

	res, err := svc.ValidateSAMLResponse(ctx, 1, p.ID, "base64-saml-response")
	if err != nil {
		t.Fatalf("ValidateSAMLResponse: %v", err)
	}
	if !res.Created || res.ExternalSubject != "saml-user-1" {
		t.Fatalf("unexpected SAML login result: %+v", res)
	}

	// Replaying the same assertion ID must fail.
	if _, err := svc.ValidateSAMLResponse(ctx, 1, p.ID, "base64-saml-response"); !errors.Is(err, ErrSAMLAssertionReplayed) {
		t.Fatalf("expected ErrSAMLAssertionReplayed, got %v", err)
	}
}

func TestLDAP_SyncCreateUpdateDisableAndAppPasswordOnly(t *testing.T) {
	ctx := context.Background()
	users := []LDAPUser{
		{ExternalSubject: "uid=alice", Email: "alice@tenant1.example", DisplayName: "Alice", Disabled: false},
		{ExternalSubject: "uid=bob", Email: "bob@tenant1.example", DisplayName: "Bob", Disabled: false},
	}

	svc, store, prov := newTestService(t, func(o *Options) {
		o.LDAPClient = &stubLDAPClient{
			fn: func(_ context.Context, _ LDAPConfig) ([]LDAPUser, error) {
				return users, nil
			},
		}
	})

	p, err := svc.RegisterProvider(ctx, 1, "CorpLDAP", ProtocolLDAP, true, LDAPConfig{
		Host:       "ldap.example.com",
		Port:       636,
		UseTLS:     true,
		BaseDN:     "dc=example,dc=com",
		UserFilter: "(objectClass=inetOrgPerson)",
	})
	if err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	run1, err := svc.SyncDirectory(ctx, 1, p.ID)
	if err != nil {
		t.Fatalf("SyncDirectory 1: %v", err)
	}
	if run1.Status != "succeeded" || run1.UsersCreated != 2 || run1.UsersUpdated != 0 || run1.UsersDisabled != 0 {
		t.Fatalf("unexpected sync run 1: %+v", run1)
	}

	for _, u := range prov.users {
		if !u.AppPasswordOnly {
			t.Fatalf("user %s must have AppPasswordOnly=true for IMAP/SMTP", u.Email)
		}
	}

	// Disable Bob in LDAP and sync again.
	users[1].Disabled = true
	run2, err := svc.SyncDirectory(ctx, 1, p.ID)
	if err != nil {
		t.Fatalf("SyncDirectory 2: %v", err)
	}
	if run2.Status != "succeeded" || run2.UsersCreated != 0 || run2.UsersUpdated != 1 || run2.UsersDisabled != 1 {
		t.Fatalf("unexpected sync run 2: %+v", run2)
	}

	bobIdentity, err := store.GetIdentity(ctx, 1, p.ID, "uid=bob")
	if err != nil {
		t.Fatalf("GetIdentity bob: %v", err)
	}
	if !prov.users[bobIdentity.UserID].Disabled {
		t.Fatalf("expected Bob to be disabled after LDAP sync")
	}
}

func TestCrossTenantIsolation(t *testing.T) {
	ctx := context.Background()
	svc, store, _ := newTestService(t, func(o *Options) {
		o.OIDCExchanger = &stubOIDCExchanger{
			fn: func(_ context.Context, _ OIDCConfig, _, _, expectedNonce string) (*OIDCTokenClaims, error) {
				return &OIDCTokenClaims{Subject: "sub-1", Email: "u@t1.example", Nonce: expectedNonce}, nil
			},
		}
		o.SAMLVerifier = &stubSAMLVerifier{
			fn: func(_ context.Context, cfg SAMLConfig, _ string) (*SAMLAssertion, error) {
				return &SAMLAssertion{
					AssertionID: "a-1",
					Audience:    cfg.SPEntityID,
					Subject:     "sub-1",
					Email:       "u@t1.example",
				}, nil
			},
		}
		o.LDAPClient = &stubLDAPClient{
			fn: func(_ context.Context, _ LDAPConfig) ([]LDAPUser, error) {
				return []LDAPUser{{ExternalSubject: "uid=u1", Email: "u1@t1.example"}}, nil
			},
		}
	})

	oidcProv, err := svc.RegisterProvider(ctx, 1, "T1 OIDC", ProtocolOIDC, true, OIDCConfig{
		AuthEndpoint: "https://idp.example.com/auth",
		ClientID:     "c1",
		RedirectURI:  "https://mail.example.com/cb",
	})
	if err != nil {
		t.Fatalf("RegisterProvider OIDC: %v", err)
	}
	samlProv, err := svc.RegisterProvider(ctx, 1, "T1 SAML", ProtocolSAML, true, SAMLConfig{
		SPEntityID: "https://mail.example.com/sp/1",
		ACSURL:     "https://mail.example.com/acs/1",
	})
	if err != nil {
		t.Fatalf("RegisterProvider SAML: %v", err)
	}
	ldapProv, err := svc.RegisterProvider(ctx, 1, "T1 LDAP", ProtocolLDAP, true, LDAPConfig{
		Host: "ldap.example.com",
	})
	if err != nil {
		t.Fatalf("RegisterProvider LDAP: %v", err)
	}

	// Tenant 2 cannot use Tenant 1's providers (store returns ErrNotFound).
	if _, err := svc.StartOIDCLogin(ctx, 2, oidcProv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant OIDC start, got %v", err)
	}
	if _, err := svc.GenerateSPMetadata(ctx, 2, samlProv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant SAML metadata, got %v", err)
	}
	if _, err := svc.SyncDirectory(ctx, 2, ldapProv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant LDAP sync, got %v", err)
	}

	// Even if a buggy store bypassed tenant filtering, Service enforces TenantID match.
	store.bypassCheck = true
	if _, err := svc.StartOIDCLogin(ctx, 2, oidcProv.ID); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for bypassed store OIDC, got %v", err)
	}
	if _, err := svc.ValidateSAMLResponse(ctx, 2, samlProv.ID, "resp"); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for bypassed store SAML, got %v", err)
	}
	if _, err := svc.SyncDirectory(ctx, 2, ldapProv.ID); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for bypassed store LDAP, got %v", err)
	}
	store.bypassCheck = false

	// State issued for Tenant 1 cannot be completed by Tenant 2.
	start, err := svc.StartOIDCLogin(ctx, 1, oidcProv.ID)
	if err != nil {
		t.Fatalf("StartOIDCLogin T1: %v", err)
	}
	if _, err := svc.CompleteOIDCLogin(ctx, 2, oidcProv.ID, start.State, "code"); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for cross-tenant OIDC state, got %v", err)
	}
}
