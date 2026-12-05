// Package oauth implements an OAuth 2.1 authorization server supporting
// Authorization Code + mandatory PKCE (S256), Client Credentials, Refresh Token
// rotation with reuse detection, RFC 7591 Dynamic Client Registration, and token revocation.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	GrantAuthorizationCode = "authorization_code"
	GrantRefreshToken      = "refresh_token"
	GrantClientCredentials = "client_credentials"

	CodeChallengeMethodS256 = "S256"

	TokenAuthMethodNone              = "none"
	TokenAuthMethodClientSecretBasic = "client_secret_basic"
	TokenAuthMethodClientSecretPost  = "client_secret_post"

	defaultAuthCodeTTL     = 10 * time.Minute
	defaultAccessTokenTTL  = 1 * time.Hour
	defaultRefreshTokenTTL = 30 * 24 * time.Hour

	tokenAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

var (
	ErrNilStore                      = errors.New("store must not be nil")
	ErrMissingPepper                 = errors.New("server pepper must not be empty")
	ErrInvalidInput                  = errors.New("invalid oauth input")
	ErrInvalidClient                 = errors.New("invalid oauth client")
	ErrClientNotApproved             = errors.New("oauth client is not approved")
	ErrClientRevoked                 = errors.New("oauth client is revoked")
	ErrUnsupportedGrantType          = errors.New("unsupported grant type")
	ErrInvalidRedirectURI            = errors.New("invalid redirect_uri")
	ErrInvalidScope                  = errors.New("invalid or unauthorized scope")
	ErrPKCERequired                   = errors.New("pkce code_challenge is required")
	ErrUnsupportedChallengeMethod    = errors.New("unsupported code_challenge_method; only S256 is permitted")
	ErrInvalidGrant                  = errors.New("invalid, expired, or already-used authorization grant")
	ErrRefreshTokenReuse             = errors.New("refresh token reuse detected; token family revoked")
	ErrTokenRevoked                  = errors.New("token has been revoked")
	ErrTokenExpired                  = errors.New("token has expired")
	ErrInvalidToken                  = errors.New("invalid token")
	ErrNotFound                      = errors.New("oauth record not found")
	ErrDynamicRegistrationDisabled   = errors.New("dynamic client registration is disabled")
)

// Policy controls operator-level OAuth 2.1 behavior.
type Policy struct {
	DynamicRegistrationEnabled bool
	RequireApproval            bool
	AuthCodeTTL                time.Duration
	AccessTokenTTL             time.Duration
	RefreshTokenTTL            time.Duration
}

// ClientRecord is the persisted representation of an OAuth 2.1 client.
type ClientRecord struct {
	ID                int64
	ClientID          string
	ClientSecretHash  string
	TenantID          *int64
	Name              string
	RedirectURIs      []string
	GrantTypes        []string
	AllowedScopes     []string
	DynamicRegistered bool
	Approved          bool
	RevokedAt         *time.Time
	CreatedAt         time.Time
}

// Client is the public view of an OAuth client (without ClientSecretHash).
type Client struct {
	ID                int64      `json:"id"`
	ClientID          string     `json:"client_id"`
	TenantID          *int64     `json:"tenant_id,omitempty"`
	Name              string     `json:"name"`
	RedirectURIs      []string   `json:"redirect_uris"`
	GrantTypes        []string   `json:"grant_types"`
	AllowedScopes     []string   `json:"allowed_scopes"`
	DynamicRegistered bool       `json:"dynamic_registered"`
	Approved          bool       `json:"approved"`
	Confidential      bool       `json:"confidential"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

// AuthCodeRecord is the persisted representation of a single-use authorization code.
type AuthCodeRecord struct {
	CodeHash            string
	ClientID            string
	TenantID            int64
	UserID              int64
	MailboxID           int64
	RedirectURI         string
	Scopes              []string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           time.Time
	ConsumedAt          *time.Time
	CreatedAt           time.Time
}

// TokenRecord is the persisted representation of issued OAuth access/refresh tokens.
type TokenRecord struct {
	ID               int64
	ClientID         string
	TenantID         int64
	UserID           int64
	MailboxID        int64
	AccessTokenHash  string
	RefreshTokenHash string
	FamilyID         string
	Scopes           []string
	ExpiresAt        time.Time
	RefreshExpiresAt *time.Time
	RotatedAt        *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
}

// TokenPair represents an OAuth 2.1 token endpoint response.
type TokenPair struct {
	TokenType    string   `json:"token_type"`
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	ExpiresIn    int64    `json:"expires_in"`
	Scopes       []string `json:"scopes"`
	TenantID     int64    `json:"tenant_id"`
	UserID       int64    `json:"user_id"`
	MailboxID    int64    `json:"mailbox_id"`
}

// AccessTokenInfo holds verified metadata for a bearer access token.
type AccessTokenInfo struct {
	ClientID  string    `json:"client_id"`
	TenantID  int64     `json:"tenant_id"`
	UserID    int64     `json:"user_id"`
	MailboxID int64     `json:"mailbox_id"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DynamicClientRegistrationRequest represents an RFC 7591 client registration request.
type DynamicClientRegistrationRequest struct {
	TenantID                *int64   `json:"tenant_id,omitempty"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	Scopes                  []string `json:"scopes,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
}

// DynamicClientRegistrationResponse contains the registered client and optional one-time secret.
type DynamicClientRegistrationResponse struct {
	Client       *Client `json:"client"`
	ClientSecret string  `json:"client_secret,omitempty"`
}

// AuthorizeRequest represents an OAuth 2.1 authorization code request.
type AuthorizeRequest struct {
	ClientID            string   `json:"client_id"`
	TenantID            int64    `json:"tenant_id"`
	UserID              int64    `json:"user_id"`
	MailboxID           int64    `json:"mailbox_id"`
	RedirectURI         string   `json:"redirect_uri"`
	Scopes              []string `json:"scopes"`
	CodeChallenge       string   `json:"code_challenge"`
	CodeChallengeMethod string   `json:"code_challenge_method"`
}

// AuthorizeResponse contains the issued authorization code.
type AuthorizeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AuthorizationCodeTokenRequest exchanges an authorization code + PKCE verifier for tokens.
type AuthorizationCodeTokenRequest struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	Code         string `json:"code"`
	RedirectURI  string `json:"redirect_uri"`
	CodeVerifier string `json:"code_verifier"`
}

// ClientCredentialsRequest requests an access token via the client_credentials grant.
type ClientCredentialsRequest struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	TenantID     int64    `json:"tenant_id"`
	Scopes       []string `json:"scopes,omitempty"`
}

// RefreshTokenRequest rotates a refresh token for a new token pair.
type RefreshTokenRequest struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"`
	RefreshToken string   `json:"refresh_token"`
	Scopes       []string `json:"scopes,omitempty"`
}

// Store defines the persistence contract for the OAuth 2.1 service.
type Store interface {
	CreateClient(ctx context.Context, rec *ClientRecord) (*ClientRecord, error)
	GetClientByID(ctx context.Context, clientID string) (*ClientRecord, error)
	CreateAuthCode(ctx context.Context, rec *AuthCodeRecord) error
	// ConsumeAuthCode must atomically mark an unconsumed, non-expired code as consumed
	// and return it. If already consumed or missing, it must return ErrInvalidGrant or ErrNotFound.
	ConsumeAuthCode(ctx context.Context, codeHash string, consumedAt time.Time) (*AuthCodeRecord, error)
	CreateToken(ctx context.Context, rec *TokenRecord) (*TokenRecord, error)
	GetTokenByAccessHash(ctx context.Context, accessHash string) (*TokenRecord, error)
	GetTokenByRefreshHash(ctx context.Context, refreshHash string) (*TokenRecord, error)
	MarkTokenRotated(ctx context.Context, id int64, rotatedAt time.Time) error
	RevokeTokenByHash(ctx context.Context, tokenHash string, revokedAt time.Time) error
	RevokeTokenFamily(ctx context.Context, familyID string, revokedAt time.Time) error
}

// Service implements OAuth 2.1 authorization, token issuance, rotation, registration, and revocation.
type Service struct {
	store  Store
	pepper string
	policy Policy
	now    func() time.Time
}

// Option configures optional Service behavior.
type Option func(*Service)

// WithClock overrides the clock used for expiration and timestamp checks.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithPolicy sets the operator OAuth policy.
func WithPolicy(policy Policy) Option {
	return func(s *Service) {
		s.policy = policy
	}
}

// NewService constructs an OAuth 2.1 Service.
func NewService(store Store, serverPepper string, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if serverPepper == "" {
		return nil, ErrMissingPepper
	}
	svc := &Service{
		store:  store,
		pepper: serverPepper,
		policy: Policy{
			AuthCodeTTL:     defaultAuthCodeTTL,
			AccessTokenTTL:  defaultAccessTokenTTL,
			RefreshTokenTTL: defaultRefreshTokenTTL,
		},
		now: func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	if svc.policy.AuthCodeTTL <= 0 {
		svc.policy.AuthCodeTTL = defaultAuthCodeTTL
	}
	if svc.policy.AccessTokenTTL <= 0 {
		svc.policy.AccessTokenTTL = defaultAccessTokenTTL
	}
	if svc.policy.RefreshTokenTTL <= 0 {
		svc.policy.RefreshTokenTTL = defaultRefreshTokenTTL
	}
	return svc, nil
}

// RegisterDynamicClient implements RFC 7591 Dynamic Client Registration gated by operator policy.
func (s *Service) RegisterDynamicClient(ctx context.Context, req DynamicClientRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	dynEnabled := s.policy.DynamicRegistrationEnabled
	requireApproval := s.policy.RequireApproval
	if ss, ok := s.store.(settingsStore); ok {
		if cfg, err := ss.GetSettings(ctx); err == nil {
			dynEnabled = cfg.DynamicRegistrationEnabled
			requireApproval = cfg.RequireOperatorApproval
		}
	}
	if !dynEnabled {
		return nil, ErrDynamicRegistrationDisabled
	}
	return s.registerClient(ctx, req, true, !requireApproval)
}

// RegisterInternalClient creates an approved internal/plugin OAuth client even when public dynamic registration is disabled.
func (s *Service) RegisterInternalClient(ctx context.Context, req DynamicClientRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	return s.registerClient(ctx, req, false, true)
}

func (s *Service) registerClient(ctx context.Context, req DynamicClientRegistrationRequest, dynamicRegistered, approved bool) (*DynamicClientRegistrationResponse, error) {
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		return nil, fmt.Errorf("%w: client_name is required", ErrInvalidInput)
	}
	if req.TenantID != nil && *req.TenantID <= 0 {
		return nil, fmt.Errorf("%w: tenant_id must be positive", ErrInvalidInput)
	}

	grants := normalizeList(req.GrantTypes)
	if len(grants) == 0 {
		grants = []string{GrantAuthorizationCode, GrantRefreshToken}
	}
	for _, g := range grants {
		if g != GrantAuthorizationCode && g != GrantRefreshToken && g != GrantClientCredentials {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedGrantType, g)
		}
	}

	redirects := normalizeList(req.RedirectURIs)
	if slices.Contains(grants, GrantAuthorizationCode) {
		if len(redirects) == 0 {
			return nil, fmt.Errorf("%w: redirect_uris required for authorization_code", ErrInvalidRedirectURI)
		}
		for _, u := range redirects {
			if !isValidRedirectURI(u) {
				return nil, fmt.Errorf("%w: %s", ErrInvalidRedirectURI, u)
			}
		}
	}

	scopes := normalizeList(req.Scopes)
	authMethod := strings.TrimSpace(req.TokenEndpointAuthMethod)
	if authMethod == "" {
		if slices.Contains(grants, GrantClientCredentials) {
			authMethod = TokenAuthMethodClientSecretBasic
		} else {
			authMethod = TokenAuthMethodNone
		}
	}
	if authMethod != TokenAuthMethodNone && authMethod != TokenAuthMethodClientSecretBasic && authMethod != TokenAuthMethodClientSecretPost {
		return nil, fmt.Errorf("%w: unsupported token_endpoint_auth_method %q", ErrInvalidInput, authMethod)
	}
	if slices.Contains(grants, GrantClientCredentials) && authMethod == TokenAuthMethodNone {
		return nil, fmt.Errorf("%w: client_credentials requires confidential client authentication", ErrInvalidInput)
	}

	clientIDSuffix, err := randomAlnum(24)
	if err != nil {
		return nil, fmt.Errorf("generate client_id: %w", err)
	}
	clientID := "urc_" + clientIDSuffix

	var secretPlaintext string
	var secretHash string
	if authMethod != TokenAuthMethodNone {
		sec, err := randomAlnum(40)
		if err != nil {
			return nil, fmt.Errorf("generate client_secret: %w", err)
		}
		secretPlaintext = "urs_" + sec
		secretHash = hashValue(secretPlaintext, s.pepper)
	}

	rec := &ClientRecord{
		ClientID:          clientID,
		ClientSecretHash:  secretHash,
		TenantID:          cloneInt64Ptr(req.TenantID),
		Name:              name,
		RedirectURIs:      redirects,
		GrantTypes:        grants,
		AllowedScopes:     scopes,
		DynamicRegistered: dynamicRegistered,
		Approved:          approved,
		CreatedAt:         s.now(),
	}

	created, err := s.store.CreateClient(ctx, rec)
	if err != nil {
		return nil, err
	}

	return &DynamicClientRegistrationResponse{
		Client:       toClient(created),
		ClientSecret: secretPlaintext,
	}, nil
}

// Authorize validates an OAuth 2.1 authorization request with mandatory S256 PKCE
// and exact redirect_uri matching, returning a single-use authorization code.
func (s *Service) Authorize(ctx context.Context, req AuthorizeRequest) (*AuthorizeResponse, error) {
	if req.ClientID == "" || req.TenantID <= 0 || req.UserID <= 0 || req.MailboxID <= 0 {
		return nil, ErrInvalidInput
	}

	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if client.TenantID != nil && *client.TenantID != req.TenantID {
		return nil, ErrInvalidClient
	}
	if !slices.Contains(client.GrantTypes, GrantAuthorizationCode) {
		return nil, ErrUnsupportedGrantType
	}
	if req.RedirectURI == "" || !slices.Contains(client.RedirectURIs, req.RedirectURI) {
		return nil, ErrInvalidRedirectURI
	}

	// OAuth 2.1 mandates PKCE with S256.
	if strings.TrimSpace(req.CodeChallenge) == "" {
		return nil, ErrPKCERequired
	}
	if req.CodeChallengeMethod != CodeChallengeMethodS256 {
		return nil, ErrUnsupportedChallengeMethod
	}

	scopes, err := validateRequestedScopes(req.Scopes, client.AllowedScopes)
	if err != nil {
		return nil, err
	}

	rawCode, err := randomAlnum(40)
	if err != nil {
		return nil, fmt.Errorf("generate authorization code: %w", err)
	}
	code := "uro_code_" + rawCode
	now := s.now()
	expiresAt := now.Add(s.policy.AuthCodeTTL)

	err = s.store.CreateAuthCode(ctx, &AuthCodeRecord{
		CodeHash:            hashValue(code, s.pepper),
		ClientID:            client.ClientID,
		TenantID:            req.TenantID,
		UserID:              req.UserID,
		MailboxID:           req.MailboxID,
		RedirectURI:         req.RedirectURI,
		Scopes:              scopes,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: CodeChallengeMethodS256,
		ExpiresAt:           expiresAt,
		CreatedAt:           now,
	})
	if err != nil {
		return nil, err
	}

	return &AuthorizeResponse{
		Code:      code,
		ExpiresAt: expiresAt,
	}, nil
}

// ExchangeAuthorizationCode exchanges a single-use authorization code for tokens
// after verifying exact redirect_uri match, PKCE S256 code_verifier, and client auth.
func (s *Service) ExchangeAuthorizationCode(ctx context.Context, req AuthorizationCodeTokenRequest) (*TokenPair, error) {
	if req.ClientID == "" || req.Code == "" || req.RedirectURI == "" || req.CodeVerifier == "" {
		return nil, ErrInvalidInput
	}
	if !isValidCodeVerifier(req.CodeVerifier) {
		return nil, ErrInvalidGrant
	}

	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(client.GrantTypes, GrantAuthorizationCode) {
		return nil, ErrUnsupportedGrantType
	}
	if err := verifyClientSecret(client, req.ClientSecret, s.pepper); err != nil {
		return nil, err
	}

	now := s.now()
	codeRec, err := s.store.ConsumeAuthCode(ctx, hashValue(req.Code, s.pepper), now)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidGrant
		}
		return nil, err
	}
	if !now.Before(codeRec.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	if codeRec.ClientID != client.ClientID || codeRec.RedirectURI != req.RedirectURI {
		return nil, ErrInvalidGrant
	}
	if codeRec.CodeChallengeMethod != CodeChallengeMethodS256 || !verifyPKCES256(req.CodeVerifier, codeRec.CodeChallenge) {
		return nil, ErrInvalidGrant
	}

	issueRefresh := slices.Contains(client.GrantTypes, GrantRefreshToken)
	return s.issueTokenPair(ctx, client.ClientID, codeRec.TenantID, codeRec.UserID, codeRec.MailboxID, codeRec.Scopes, "", issueRefresh)
}

// ClientCredentials issues an access token for confidential plugin × tenant bindings.
func (s *Service) ClientCredentials(ctx context.Context, req ClientCredentialsRequest) (*TokenPair, error) {
	if req.ClientID == "" || req.ClientSecret == "" || req.TenantID <= 0 {
		return nil, ErrInvalidInput
	}

	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(client.GrantTypes, GrantClientCredentials) {
		return nil, ErrUnsupportedGrantType
	}
	if client.ClientSecretHash == "" {
		return nil, ErrInvalidClient
	}
	if err := verifyClientSecret(client, req.ClientSecret, s.pepper); err != nil {
		return nil, err
	}
	if client.TenantID != nil && *client.TenantID != req.TenantID {
		return nil, ErrInvalidClient
	}

	scopes, err := validateRequestedScopes(req.Scopes, client.AllowedScopes)
	if err != nil {
		return nil, err
	}

	// OAuth 2.1: client_credentials MUST NOT issue a refresh token.
	return s.issueTokenPair(ctx, client.ClientID, req.TenantID, 0, 0, scopes, "", false)
}

// RefreshToken rotates a refresh token for a new token pair.
// If a previously rotated refresh token is presented again, the entire token family is revoked.
func (s *Service) RefreshToken(ctx context.Context, req RefreshTokenRequest) (*TokenPair, error) {
	if req.ClientID == "" || req.RefreshToken == "" {
		return nil, ErrInvalidInput
	}

	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(client.GrantTypes, GrantRefreshToken) {
		return nil, ErrUnsupportedGrantType
	}
	if err := verifyClientSecret(client, req.ClientSecret, s.pepper); err != nil {
		return nil, err
	}

	tok, err := s.store.GetTokenByRefreshHash(ctx, hashValue(req.RefreshToken, s.pepper))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidGrant
		}
		return nil, err
	}
	if tok.ClientID != client.ClientID {
		return nil, ErrInvalidGrant
	}

	now := s.now()
	// Reuse detection: if this refresh token was already rotated, revoke the entire family.
	if tok.RotatedAt != nil {
		if tok.FamilyID != "" {
			_ = s.store.RevokeTokenFamily(ctx, tok.FamilyID, now)
		}
		return nil, ErrRefreshTokenReuse
	}
	if tok.RevokedAt != nil {
		return nil, ErrTokenRevoked
	}
	if tok.RefreshExpiresAt != nil && !now.Before(*tok.RefreshExpiresAt) {
		return nil, ErrTokenExpired
	}

	scopes := tok.Scopes
	if len(req.Scopes) > 0 {
		scopes, err = validateRequestedScopes(req.Scopes, tok.Scopes)
		if err != nil {
			return nil, err
		}
	}

	if err := s.store.MarkTokenRotated(ctx, tok.ID, now); err != nil {
		return nil, err
	}

	return s.issueTokenPair(ctx, client.ClientID, tok.TenantID, tok.UserID, tok.MailboxID, scopes, tok.FamilyID, true)
}

// VerifyAccessToken validates a bearer access token and returns its metadata.
func (s *Service) VerifyAccessToken(ctx context.Context, rawAccessToken string) (*AccessTokenInfo, error) {
	if strings.TrimSpace(rawAccessToken) == "" {
		return nil, ErrInvalidToken
	}

	rec, err := s.store.GetTokenByAccessHash(ctx, hashValue(rawAccessToken, s.pepper))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}

	now := s.now()
	if rec.RevokedAt != nil {
		return nil, ErrTokenRevoked
	}
	if !now.Before(rec.ExpiresAt) {
		return nil, ErrTokenExpired
	}

	return &AccessTokenInfo{
		ClientID:  rec.ClientID,
		TenantID:  rec.TenantID,
		UserID:    rec.UserID,
		MailboxID: rec.MailboxID,
		Scopes:    append([]string(nil), rec.Scopes...),
		ExpiresAt: rec.ExpiresAt,
	}, nil
}

// RevokeToken revokes an access or refresh token (RFC 7009).
// If the token is a refresh token with a family, the entire family is revoked.
func (s *Service) RevokeToken(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return ErrInvalidInput
	}
	now := s.now()
	tokenHash := hashValue(rawToken, s.pepper)

	if tok, err := s.store.GetTokenByRefreshHash(ctx, tokenHash); err == nil {
		if tok.FamilyID != "" {
			return s.store.RevokeTokenFamily(ctx, tok.FamilyID, now)
		}
		return s.store.RevokeTokenByHash(ctx, tokenHash, now)
	}
	return s.store.RevokeTokenByHash(ctx, tokenHash, now)
}

func (s *Service) loadActiveClient(ctx context.Context, clientID string) (*ClientRecord, error) {
	client, err := s.store.GetClientByID(ctx, clientID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidClient
		}
		return nil, err
	}
	if client.RevokedAt != nil {
		return nil, ErrClientRevoked
	}
	if !client.Approved {
		return nil, ErrClientNotApproved
	}
	return client, nil
}

func (s *Service) issueTokenPair(
	ctx context.Context,
	clientID string,
	tenantID, userID, mailboxID int64,
	scopes []string,
	familyID string,
	withRefresh bool,
) (*TokenPair, error) {
	accessRaw, err := randomAlnum(40)
	if err != nil {
		return nil, fmt.Errorf("generate access token: %w", err)
	}
	accessToken := "uro_at_" + accessRaw

	var refreshToken string
	var refreshHash string
	var refreshExp *time.Time
	now := s.now()
	if withRefresh {
		refreshRaw, err := randomAlnum(48)
		if err != nil {
			return nil, fmt.Errorf("generate refresh token: %w", err)
		}
		refreshToken = "uro_rt_" + refreshRaw
		refreshHash = hashValue(refreshToken, s.pepper)
		exp := now.Add(s.policy.RefreshTokenTTL)
		refreshExp = &exp
		if familyID == "" {
			fam, err := randomAlnum(24)
			if err != nil {
				return nil, fmt.Errorf("generate family id: %w", err)
			}
			familyID = fam
		}
	}

	expiresAt := now.Add(s.policy.AccessTokenTTL)
	rec := &TokenRecord{
		ClientID:         clientID,
		TenantID:         tenantID,
		UserID:           userID,
		MailboxID:        mailboxID,
		AccessTokenHash:  hashValue(accessToken, s.pepper),
		RefreshTokenHash: refreshHash,
		FamilyID:         familyID,
		Scopes:           append([]string(nil), scopes...),
		ExpiresAt:        expiresAt,
		RefreshExpiresAt: refreshExp,
		CreatedAt:        now,
	}

	if _, err := s.store.CreateToken(ctx, rec); err != nil {
		return nil, err
	}

	return &TokenPair{
		TokenType:    "Bearer",
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int64(s.policy.AccessTokenTTL.Seconds()),
		Scopes:       append([]string(nil), scopes...),
		TenantID:     tenantID,
		UserID:       userID,
		MailboxID:    mailboxID,
	}, nil
}

func verifyClientSecret(client *ClientRecord, providedSecret, pepper string) error {
	if client.ClientSecretHash == "" {
		return nil
	}
	if providedSecret == "" {
		return ErrInvalidClient
	}
	expected := hashValue(providedSecret, pepper)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(client.ClientSecretHash)) != 1 {
		return ErrInvalidClient
	}
	return nil
}

func validateRequestedScopes(requested, allowed []string) ([]string, error) {
	normalized := normalizeList(requested)
	if len(normalized) == 0 {
		return nil, fmt.Errorf("%w: at least one scope is required", ErrInvalidScope)
	}
	if len(allowed) > 0 {
		for _, sc := range normalized {
			if !slices.Contains(allowed, sc) {
				return nil, fmt.Errorf("%w: %s", ErrInvalidScope, sc)
			}
		}
	}
	return normalized, nil
}

func isValidRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

func isValidCodeVerifier(verifier string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for i := 0; i < len(verifier); i++ {
		c := verifier[i]
		isUnreserved := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~'
		if !isUnreserved {
			return false
		}
	}
	return true
}

func verifyPKCES256(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func hashValue(value, pepper string) string {
	sum := sha256.Sum256([]byte(value + ":" + pepper))
	return hex.EncodeToString(sum[:])
}

func randomAlnum(length int) (string, error) {
	var b strings.Builder
	b.Grow(length)
	max := big.NewInt(int64(len(tokenAlphabet)))
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(tokenAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func normalizeList(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func toClient(rec *ClientRecord) *Client {
	if rec == nil {
		return nil
	}
	return &Client{
		ID:                rec.ID,
		ClientID:          rec.ClientID,
		TenantID:          cloneInt64Ptr(rec.TenantID),
		Name:              rec.Name,
		RedirectURIs:      append([]string(nil), rec.RedirectURIs...),
		GrantTypes:        append([]string(nil), rec.GrantTypes...),
		AllowedScopes:     append([]string(nil), rec.AllowedScopes...),
		DynamicRegistered: rec.DynamicRegistered,
		Approved:          rec.Approved,
		Confidential:      rec.ClientSecretHash != "",
		RevokedAt:         cloneTimePtr(rec.RevokedAt),
		CreatedAt:         rec.CreatedAt,
	}
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// OAuthSettings represents platform-level OAuth 2.1 dynamic registration policy.
type OAuthSettings struct {
	DynamicRegistrationEnabled bool      `json:"dynamic_registration_enabled"`
	RequireOperatorApproval    bool      `json:"require_operator_approval"`
	UpdatedAt                  time.Time `json:"updated_at"`
}

// AuthorizationSummary represents an authorized OAuth 2.1 application for a user/mailbox.
type AuthorizationSummary struct {
	ClientID     string    `json:"client_id"`
	ClientName   string    `json:"client_name"`
	TenantID     int64     `json:"tenant_id"`
	UserID       int64     `json:"user_id"`
	MailboxID    int64     `json:"mailbox_id"`
	Scopes       []string  `json:"scopes"`
	AuthorizedAt time.Time `json:"authorized_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type settingsStore interface {
	GetSettings(ctx context.Context) (OAuthSettings, error)
	UpdateSettings(ctx context.Context, dynamicRegEnabled, requireApproval bool) (OAuthSettings, error)
}

type clientAdminStore interface {
	ListClients(ctx context.Context, tenantID *int64) ([]*ClientRecord, error)
	SetClientApproved(ctx context.Context, clientID string, approved bool) (*ClientRecord, error)
	RevokeClient(ctx context.Context, clientID string, revokedAt time.Time) error
}

type authorizationStore interface {
	ListUserAuthorizations(ctx context.Context, tenantID, userID int64, mailboxID *int64) ([]*AuthorizationSummary, error)
	RevokeUserAuthorization(ctx context.Context, tenantID, userID int64, clientID string, revokedAt time.Time) error
}

// GetSettings returns the platform OAuth 2.1 policy settings.
func (s *Service) GetSettings(ctx context.Context) (OAuthSettings, error) {
	if ss, ok := s.store.(settingsStore); ok {
		return ss.GetSettings(ctx)
	}
	return OAuthSettings{
		DynamicRegistrationEnabled: s.policy.DynamicRegistrationEnabled,
		RequireOperatorApproval:    s.policy.RequireApproval,
		UpdatedAt:                  s.now().UTC(),
	}, nil
}

// UpdateSettings updates the platform OAuth 2.1 policy settings.
func (s *Service) UpdateSettings(ctx context.Context, dynamicRegEnabled, requireApproval bool) (OAuthSettings, error) {
	s.policy.DynamicRegistrationEnabled = dynamicRegEnabled
	s.policy.RequireApproval = requireApproval
	if ss, ok := s.store.(settingsStore); ok {
		return ss.UpdateSettings(ctx, dynamicRegEnabled, requireApproval)
	}
	return OAuthSettings{
		DynamicRegistrationEnabled: dynamicRegEnabled,
		RequireOperatorApproval:    requireApproval,
		UpdatedAt:                  s.now().UTC(),
	}, nil
}

// ListClients returns registered OAuth 2.1 clients, optionally filtered by tenantID.
func (s *Service) ListClients(ctx context.Context, tenantID *int64) ([]*Client, error) {
	cs, ok := s.store.(clientAdminStore)
	if !ok {
		return nil, nil
	}
	recs, err := cs.ListClients(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]*Client, 0, len(recs))
	for _, r := range recs {
		out = append(out, toClient(r))
	}
	return out, nil
}

// SetClientApproved approves or unapproves an OAuth 2.1 client.
func (s *Service) SetClientApproved(ctx context.Context, clientID string, approved bool) (*Client, error) {
	cs, ok := s.store.(clientAdminStore)
	if !ok {
		return nil, errors.New("oauth: client admin unsupported by store")
	}
	rec, err := cs.SetClientApproved(ctx, strings.TrimSpace(clientID), approved)
	if err != nil {
		return nil, err
	}
	return toClient(rec), nil
}

// RevokeClient revokes an OAuth 2.1 client.
func (s *Service) RevokeClient(ctx context.Context, clientID string) error {
	cs, ok := s.store.(clientAdminStore)
	if !ok {
		return errors.New("oauth: client admin unsupported by store")
	}
	return cs.RevokeClient(ctx, strings.TrimSpace(clientID), s.now().UTC())
}

// ListUserAuthorizations returns active OAuth 2.1 client authorizations for a user/mailbox.
func (s *Service) ListUserAuthorizations(ctx context.Context, tenantID, userID int64, mailboxID *int64) ([]*AuthorizationSummary, error) {
	as, ok := s.store.(authorizationStore)
	if !ok {
		return nil, nil
	}
	return as.ListUserAuthorizations(ctx, tenantID, userID, mailboxID)
}

// RevokeUserAuthorization revokes all active tokens for a user's authorized OAuth client.
func (s *Service) RevokeUserAuthorization(ctx context.Context, tenantID, userID int64, clientID string) error {
	as, ok := s.store.(authorizationStore)
	if !ok {
		return errors.New("oauth: user authorization management unsupported by store")
	}
	return as.RevokeUserAuthorization(ctx, tenantID, userID, strings.TrimSpace(clientID), s.now().UTC())
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
