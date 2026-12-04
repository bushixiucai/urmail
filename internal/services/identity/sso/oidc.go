package sso

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const oidcStateTTL = 10 * time.Minute

// OIDCConfig holds decrypted configuration for an OIDC provider.
type OIDCConfig struct {
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"client_id"`
	ClientSecret  string   `json:"client_secret"`
	AuthEndpoint  string   `json:"auth_endpoint"`
	TokenEndpoint string   `json:"token_endpoint"`
	RedirectURI   string   `json:"redirect_uri"`
	Scopes        []string `json:"scopes"`
}

// OIDCLoginStart contains the authorization redirect URL and PKCE/state/nonce parameters.
type OIDCLoginStart struct {
	AuthorizationURL    string
	State               string
	Nonce               string
	CodeVerifier        string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
}

// OIDCTokenClaims represents verified claims returned by OIDCExchanger.
type OIDCTokenClaims struct {
	Subject string
	Email   string
	Name    string
	Nonce   string
	Issuer  string
}

// OIDCExchanger exchanges an authorization code using PKCE and verifies the ID token.
type OIDCExchanger interface {
	ExchangeAndVerify(ctx context.Context, cfg OIDCConfig, code, codeVerifier, expectedNonce string) (*OIDCTokenClaims, error)
}

type oidcAuthState struct {
	TenantID     int64
	ProviderID   int64
	Nonce        string
	CodeVerifier string
	ExpiresAt    time.Time
	Consumed     bool
}

// StartOIDCLogin initiates an OIDC authorization code flow with state, nonce, and PKCE S256.
func (s *Service) StartOIDCLogin(ctx context.Context, tenantID, providerID int64) (*OIDCLoginStart, error) {
	p, err := s.requireProvider(ctx, tenantID, providerID, ProtocolOIDC, true)
	if err != nil {
		return nil, err
	}

	var cfg OIDCConfig
	if err := s.decryptConfig(p, &cfg); err != nil {
		return nil, err
	}
	if cfg.AuthEndpoint == "" || cfg.ClientID == "" || cfg.RedirectURI == "" {
		return nil, fmt.Errorf("%w: incomplete oidc provider config", ErrInvalidInput)
	}

	state, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	nonce, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	codeVerifier, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	expiresAt := s.now().UTC().Add(oidcStateTTL)

	s.mu.Lock()
	s.pruneExpiredOIDCStatesLocked(s.now().UTC())
	s.oidcStates[state] = &oidcAuthState{
		TenantID:     tenantID,
		ProviderID:   providerID,
		Nonce:        nonce,
		CodeVerifier: codeVerifier,
		ExpiresAt:    expiresAt,
	}
	s.mu.Unlock()

	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}

	authURL, err := url.Parse(cfg.AuthEndpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid auth_endpoint: %v", ErrInvalidInput, err)
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()

	return &OIDCLoginStart{
		AuthorizationURL:    authURL.String(),
		State:               state,
		Nonce:               nonce,
		CodeVerifier:        codeVerifier,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: "S256",
		ExpiresAt:           expiresAt,
	}, nil
}

// CompleteOIDCLogin verifies single-use state, exchanges the authorization code with PKCE,
// validates the nonce, and binds the external subject to the tenant.
func (s *Service) CompleteOIDCLogin(ctx context.Context, tenantID, providerID int64, state, code string) (*LoginResult, error) {
	if s.oidcExchanger == nil {
		return nil, fmt.Errorf("%w: oidc exchanger", ErrNilDependency)
	}
	if tenantID <= 0 || providerID <= 0 || state == "" || code == "" {
		return nil, fmt.Errorf("%w: tenant_id, provider_id, state, and code are required", ErrInvalidInput)
	}

	pending, err := s.consumeOIDCState(tenantID, providerID, state)
	if err != nil {
		return nil, err
	}

	p, err := s.requireProvider(ctx, tenantID, providerID, ProtocolOIDC, true)
	if err != nil {
		return nil, err
	}

	var cfg OIDCConfig
	if err := s.decryptConfig(p, &cfg); err != nil {
		return nil, err
	}

	claims, err := s.oidcExchanger.ExchangeAndVerify(ctx, cfg, code, pending.CodeVerifier, pending.Nonce)
	if err != nil {
		return nil, err
	}
	if claims == nil || claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing subject in oidc claims", ErrInvalidInput)
	}
	if claims.Nonce != pending.Nonce {
		return nil, ErrNonceMismatch
	}

	return s.resolveOrBindIdentity(ctx, tenantID, providerID, claims.Subject, claims.Email, claims.Name)
}

func (s *Service) consumeOIDCState(tenantID, providerID int64, state string) (*oidcAuthState, error) {
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.oidcStates[state]
	if !ok {
		return nil, ErrInvalidState
	}
	if entry.Consumed {
		return nil, ErrStateReplayed
	}
	if entry.TenantID != tenantID || entry.ProviderID != providerID {
		return nil, ErrTenantMismatch
	}
	// Mark consumed before checking expiry so expired states cannot be retried.
	entry.Consumed = true
	if now.After(entry.ExpiresAt) {
		return nil, ErrStateExpired
	}
	return entry, nil
}

func (s *Service) pruneExpiredOIDCStatesLocked(now time.Time) {
	for k, v := range s.oidcStates {
		if now.After(v.ExpiresAt.Add(oidcStateTTL)) {
			delete(s.oidcStates, k)
		}
	}
}
