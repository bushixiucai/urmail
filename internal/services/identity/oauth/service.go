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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/principal"
)

// OAuth 2.1 grant types, PKCE methods, token auth methods, trust tiers, and device flow statuses.
const (
	GrantAuthorizationCode = "authorization_code"
	GrantRefreshToken      = "refresh_token"
	GrantClientCredentials = "client_credentials"
	GrantDeviceCode        = "urn:ietf:params:oauth:grant-type:device_code"

	CodeChallengeMethodS256 = "S256"

	TokenAuthMethodNone              = "none"
	TokenAuthMethodClientSecretBasic = "client_secret_basic"
	TokenAuthMethodClientSecretPost  = "client_secret_post"

	SubTypeMailbox = principal.SubTypeMailbox
	SubTypeAdmin   = principal.SubTypeAdmin

	TrustTierOfficialPublic = "official_public"
	TrustTierApproved       = "approved"
	TrustTierUnverified     = "unverified"

	OfficialPublicClientID = "urmail-official-app"

	DeviceStatusPending    = "pending"
	DeviceStatusAuthorized = "authorized"
	DeviceStatusDenied     = "denied"
	DeviceStatusExpired    = "expired"
	DeviceStatusConsumed   = "consumed"

	defaultAuthCodeTTL     = 10 * time.Minute
	defaultAccessTokenTTL  = 1 * time.Hour
	defaultRefreshTokenTTL = 30 * 24 * time.Hour
	defaultDeviceCodeTTL   = 10 * time.Minute
	defaultDeviceInterval  = 5

	tokenAlphabet    = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	userCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

// Sentinel errors returned by the OAuth 2.1 service.
var (
	ErrNilStore                    = errors.New("store must not be nil")
	ErrMissingPepper               = errors.New("server pepper must not be empty")
	ErrInvalidInput                = errors.New("invalid oauth input")
	ErrInvalidClient               = errors.New("invalid oauth client")
	ErrClientNotApproved           = errors.New("oauth client is not approved")
	ErrClientRevoked               = errors.New("oauth client is revoked")
	ErrUnsupportedGrantType        = errors.New("unsupported grant type")
	ErrInvalidRedirectURI          = errors.New("invalid redirect_uri")
	ErrInvalidScope                = errors.New("invalid or unauthorized scope")
	ErrPKCERequired                = errors.New("pkce code_challenge is required")
	ErrUnsupportedChallengeMethod  = errors.New("unsupported code_challenge_method; only S256 is permitted")
	ErrInvalidGrant                = errors.New("invalid, expired, or already-used authorization grant")
	ErrRefreshTokenReuse           = errors.New("refresh token reuse detected; token family revoked")
	ErrTokenRevoked                = errors.New("token has been revoked")
	ErrTokenExpired                = errors.New("token has expired")
	ErrInvalidToken                = errors.New("invalid token")
	ErrNotFound                    = errors.New("oauth record not found")
	ErrDynamicRegistrationDisabled = errors.New("dynamic client registration is disabled")
	ErrScopeRequiresApproval       = fmt.Errorf("%w: requested scope requires an admin-approved client", ErrClientNotApproved)
	ErrAuthorizationPending        = errors.New("authorization_pending")
	ErrSlowDown                    = errors.New("slow_down")
	ErrExpiredToken                = errors.New("expired_token")
	ErrAccessDenied                = errors.New("access_denied")
)

// Policy controls operator-level OAuth 2.1 behavior.
type Policy struct {
	DynamicRegistrationEnabled bool
	RequireApproval            bool
	AuthCodeTTL                time.Duration
	AccessTokenTTL             time.Duration
	RefreshTokenTTL            time.Duration
	DeviceCodeTTL              time.Duration
	DeviceIntervalSeconds      int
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
	TrustTier         string
	IsOfficialPublic  bool
	ClientMetadataURL string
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
	TrustTier         string     `json:"trust_tier"`
	IsOfficialPublic  bool       `json:"is_official_public"`
	ClientMetadataURL string     `json:"client_metadata_url,omitempty"`
	Confidential      bool       `json:"confidential"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

// AuthCodeRecord is the persisted representation of a single-use authorization code.
type AuthCodeRecord struct {
	CodeHash            string
	ClientID            string
	TenantID            int64
	SubType             string
	UserID              int64
	MailboxID           int64
	AccountProfileID    int64
	DeviceID            string
	IsSuperAdmin        bool
	DomainScope         string
	AllowedDomainIDs    []int64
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
	SubType          string
	UserID           int64
	MailboxID        int64
	AccountProfileID int64
	DeviceID         string
	IsSuperAdmin     bool
	DomainScope      string
	AllowedDomainIDs []int64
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
	TokenType        string   `json:"token_type"`
	AccessToken      string   `json:"access_token"`
	RefreshToken     string   `json:"refresh_token,omitempty"`
	ExpiresIn        int64    `json:"expires_in"`
	Scopes           []string `json:"scopes"`
	TenantID         int64    `json:"tenant_id"`
	SubType          string   `json:"sub_type"`
	UserID           int64    `json:"user_id,omitempty"`
	MailboxID        int64    `json:"mailbox_id,omitempty"`
	AccountProfileID int64    `json:"account_profile_id,omitempty"`
	DeviceID         string   `json:"device_id,omitempty"`
	IsSuperAdmin     bool     `json:"is_super_admin,omitempty"`
	DomainScope      string   `json:"domain_scope,omitempty"`
	AllowedDomainIDs []int64  `json:"allowed_domain_ids,omitempty"`
}

// AccessTokenInfo holds verified metadata for a bearer access token.
type AccessTokenInfo struct {
	ClientID         string    `json:"client_id"`
	TenantID         int64     `json:"tenant_id"`
	SubType          string    `json:"sub_type"`
	UserID           int64     `json:"user_id,omitempty"`
	MailboxID        int64     `json:"mailbox_id,omitempty"`
	AccountProfileID int64     `json:"account_profile_id,omitempty"`
	DeviceID         string    `json:"device_id,omitempty"`
	IsSuperAdmin     bool      `json:"is_super_admin,omitempty"`
	DomainScope      string    `json:"domain_scope,omitempty"`
	AllowedDomainIDs []int64   `json:"allowed_domain_ids,omitempty"`
	Scopes           []string  `json:"scopes"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// DynamicClientRegistrationRequest represents an RFC 7591 client registration request.
type DynamicClientRegistrationRequest struct {
	TenantID                *int64   `json:"tenant_id,omitempty"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	Scopes                  []string `json:"scopes,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	ClientMetadataURL       string   `json:"client_metadata_url,omitempty"`
}

// ClientMetadataDocument represents an OAuth Client ID Metadata Document (draft-ietf-oauth-client-id-metadata-document).
type ClientMetadataDocument struct {
	ClientID                string   `json:"client_id,omitempty"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
	Scopes                  []string `json:"scopes,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
}

// MetadataDocumentRegistrationRequest registers a client from a metadata document URL and/or payload.
type MetadataDocumentRegistrationRequest struct {
	TenantID          *int64                  `json:"tenant_id,omitempty"`
	ClientMetadataURL string                  `json:"client_metadata_url"`
	Document          *ClientMetadataDocument `json:"document,omitempty"`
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
	SubType             string   `json:"sub_type,omitempty"`
	UserID              int64    `json:"user_id,omitempty"`
	MailboxID           int64    `json:"mailbox_id,omitempty"`
	AccountProfileID    int64    `json:"account_profile_id,omitempty"`
	DeviceID            string   `json:"device_id,omitempty"`
	IsSuperAdmin        bool     `json:"is_super_admin,omitempty"`
	DomainScope         string   `json:"domain_scope,omitempty"`
	AllowedDomainIDs    []int64  `json:"allowed_domain_ids,omitempty"`
	AdminPermissions    []string `json:"admin_permissions,omitempty"`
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

// MetadataFetcher fetches a Client ID Metadata Document from an HTTPS URL.
type MetadataFetcher func(ctx context.Context, metadataURL string) (*ClientMetadataDocument, error)

// AdminProfileSnapshot represents the live RBAC status of an admin user.
type AdminProfileSnapshot struct {
	Active           bool
	IsSuperAdmin     bool
	DomainScope      string
	AllowedDomainIDs []int64
	Permissions      []string
}

// AdminProfileResolver resolves live admin RBAC status for a user ID.
type AdminProfileResolver interface {
	ResolveAdminProfile(ctx context.Context, userID int64) (AdminProfileSnapshot, error)
}

// Service implements OAuth 2.1 authorization, token issuance, rotation, registration, and revocation.
type Service struct {
	store           Store
	pepper          string
	policy          Policy
	now             func() time.Time
	metadataFetcher MetadataFetcher
	adminResolver   AdminProfileResolver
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

// WithMetadataFetcher overrides the HTTP fetcher used by RegisterFromMetadataDocument.
func WithMetadataFetcher(fetcher MetadataFetcher) Option {
	return func(s *Service) {
		if fetcher != nil {
			s.metadataFetcher = fetcher
		}
	}
}

// WithAdminProfileResolver configures live admin status/scope re-resolution
// during VerifyAccessToken and RefreshToken.
func WithAdminProfileResolver(resolver AdminProfileResolver) Option {
	return func(s *Service) {
		if resolver != nil {
			s.adminResolver = resolver
		}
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
			AuthCodeTTL:           defaultAuthCodeTTL,
			AccessTokenTTL:        defaultAccessTokenTTL,
			RefreshTokenTTL:       defaultRefreshTokenTTL,
			DeviceCodeTTL:         defaultDeviceCodeTTL,
			DeviceIntervalSeconds: defaultDeviceInterval,
		},
		now:             func() time.Time { return time.Now().UTC() },
		metadataFetcher: defaultMetadataFetcher,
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
	if svc.policy.DeviceCodeTTL <= 0 {
		svc.policy.DeviceCodeTTL = defaultDeviceCodeTTL
	}
	if svc.policy.DeviceIntervalSeconds <= 0 {
		svc.policy.DeviceIntervalSeconds = defaultDeviceInterval
	}
	return svc, nil
}

// RegisterDynamicClient implements RFC 7591 Dynamic Client Registration gated by operator policy.
func (s *Service) RegisterDynamicClient(ctx context.Context, req DynamicClientRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	dynEnabled, requireApproval := s.effectiveRegistrationPolicy(ctx)
	if !dynEnabled {
		return nil, ErrDynamicRegistrationDisabled
	}
	tier := TrustTierApproved
	if requireApproval {
		tier = TrustTierUnverified
	}
	return s.registerClient(ctx, req, true, !requireApproval, tier, false)
}

// RegisterInternalClient creates an approved internal/plugin OAuth client even when public dynamic registration is disabled.
func (s *Service) RegisterInternalClient(ctx context.Context, req DynamicClientRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	return s.registerClient(ctx, req, false, true, TrustTierApproved, false)
}

// RegisterFromMetadataDocument registers a self-service client from a Client ID Metadata Document.
// Unverified clients are restricted to low-risk scopes (mail:read, mail:draft, offline_access)
// until an administrator approves them.
func (s *Service) RegisterFromMetadataDocument(ctx context.Context, req MetadataDocumentRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	dynEnabled, _ := s.effectiveRegistrationPolicy(ctx)
	if !dynEnabled {
		return nil, ErrDynamicRegistrationDisabled
	}
	metaURL := strings.TrimSpace(req.ClientMetadataURL)
	if !isValidMetadataURL(metaURL) {
		return nil, fmt.Errorf("%w: client_metadata_url must be a valid https URL", ErrInvalidInput)
	}

	doc := req.Document
	if doc == nil {
		fetched, err := s.metadataFetcher(ctx, metaURL)
		if err != nil {
			return nil, fmt.Errorf("%w: fetch metadata document: %w", ErrInvalidInput, err)
		}
		doc = fetched
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: metadata document is required", ErrInvalidInput)
	}

	scopes := normalizeList(doc.Scopes)
	if len(scopes) == 0 && strings.TrimSpace(doc.Scope) != "" {
		scopes = normalizeList(strings.Fields(doc.Scope))
	}
	if err := validateUnverifiedClientScopes(scopes); err != nil {
		return nil, err
	}

	regReq := DynamicClientRegistrationRequest{
		TenantID:                req.TenantID,
		ClientName:              doc.ClientName,
		RedirectURIs:            doc.RedirectURIs,
		GrantTypes:              doc.GrantTypes,
		Scopes:                  scopes,
		TokenEndpointAuthMethod: doc.TokenEndpointAuthMethod,
		ClientMetadataURL:       metaURL,
	}
	return s.registerClient(ctx, regReq, true, true, TrustTierUnverified, false)
}

// OfficialPublicClientRecord returns the canonical record for the built-in urmail-official-app public client.
func OfficialPublicClientRecord(now time.Time) *ClientRecord {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return &ClientRecord{
		ClientID: OfficialPublicClientID,
		Name:     "urMail Official App",
		RedirectURIs: []string{
			"urmail://oauth/callback",
			"http://127.0.0.1/callback",
		},
		GrantTypes: []string{
			GrantAuthorizationCode,
			GrantRefreshToken,
			GrantDeviceCode,
		},
		AllowedScopes: []string{
			"mail:read",
			"mail:draft",
			"mail:send",
			"mail:delete",
			"contacts:read",
			"contacts:write",
			"calendar:read",
			"calendar:write",
			"offline_access",
		},
		DynamicRegistered: false,
		Approved:          true,
		TrustTier:         TrustTierOfficialPublic,
		IsOfficialPublic:  true,
		CreatedAt:         now,
	}
}

// EnsureOfficialPublicClient ensures the built-in official public client exists in the store.
func (s *Service) EnsureOfficialPublicClient(ctx context.Context) (*Client, error) {
	existing, err := s.store.GetClientByID(ctx, OfficialPublicClientID)
	if err == nil {
		return toClient(existing), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	created, err := s.store.CreateClient(ctx, OfficialPublicClientRecord(s.now()))
	if err != nil {
		return nil, err
	}
	return toClient(created), nil
}

func (s *Service) effectiveRegistrationPolicy(ctx context.Context) (dynEnabled bool, requireApproval bool) {
	dynEnabled = s.policy.DynamicRegistrationEnabled
	requireApproval = s.policy.RequireApproval
	if ss, ok := s.store.(settingsStore); ok {
		if cfg, err := ss.GetSettings(ctx); err == nil {
			dynEnabled = cfg.DynamicRegistrationEnabled
			requireApproval = cfg.RequireOperatorApproval
		}
	}
	return dynEnabled, requireApproval
}

func (s *Service) registerClient(ctx context.Context, req DynamicClientRegistrationRequest, dynamicRegistered, approved bool, trustTier string, isOfficialPublic bool) (*DynamicClientRegistrationResponse, error) {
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
		if g != GrantAuthorizationCode && g != GrantRefreshToken && g != GrantClientCredentials && g != GrantDeviceCode {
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

	if trustTier == "" {
		switch {
		case isOfficialPublic:
			trustTier = TrustTierOfficialPublic
		case approved:
			trustTier = TrustTierApproved
		default:
			trustTier = TrustTierUnverified
		}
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
		TrustTier:         trustTier,
		IsOfficialPublic:  isOfficialPublic,
		ClientMetadataURL: strings.TrimSpace(req.ClientMetadataURL),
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
	subType, err := normalizeSubType(req.SubType)
	if err != nil {
		return nil, err
	}
	if req.ClientID == "" || req.TenantID <= 0 {
		return nil, ErrInvalidInput
	}
	if err := validateSubjectIdentity(subType, req.UserID, req.MailboxID, req.AccountProfileID); err != nil {
		return nil, err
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
	if err := enforceTierAndSubjectScopes(client, subType, scopes, req.IsSuperAdmin, req.AdminPermissions); err != nil {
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
		SubType:             subType,
		UserID:              req.UserID,
		MailboxID:           req.MailboxID,
		AccountProfileID:    req.AccountProfileID,
		DeviceID:            strings.TrimSpace(req.DeviceID),
		IsSuperAdmin:        subType == SubTypeAdmin && req.IsSuperAdmin,
		DomainScope:         normalizeAdminDomainScope(subType, req.IsSuperAdmin, req.DomainScope),
		AllowedDomainIDs:    append([]int64(nil), req.AllowedDomainIDs...),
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
	subType, _ := normalizeSubType(codeRec.SubType)
	return s.issueTokenPair(ctx, tokenIssueParams{
		ClientID:         client.ClientID,
		TenantID:         codeRec.TenantID,
		SubType:          subType,
		UserID:           codeRec.UserID,
		MailboxID:        codeRec.MailboxID,
		AccountProfileID: codeRec.AccountProfileID,
		DeviceID:         codeRec.DeviceID,
		IsSuperAdmin:     codeRec.IsSuperAdmin,
		DomainScope:      codeRec.DomainScope,
		AllowedDomainIDs: codeRec.AllowedDomainIDs,
		Scopes:           codeRec.Scopes,
		WithRefresh:      issueRefresh,
	})
}

// ClientCredentials issues an access token for confidential plugin × tenant bindings.
func (s *Service) ClientCredentials(ctx context.Context, req ClientCredentialsRequest) (*TokenPair, error) {
	if req.ClientID == "" || req.ClientSecret == "" {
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

	tenantID := req.TenantID
	if tenantID <= 0 {
		if client.TenantID != nil && *client.TenantID > 0 {
			tenantID = *client.TenantID
		} else {
			tenantID = 1
		}
	}
	if client.TenantID != nil && *client.TenantID != tenantID {
		return nil, ErrInvalidClient
	}

	requestedScopes := req.Scopes
	if len(requestedScopes) == 0 {
		if len(client.AllowedScopes) > 0 {
			requestedScopes = client.AllowedScopes
		} else {
			requestedScopes = []string{"plugin:host"}
		}
	}

	scopes, err := validateRequestedScopes(requestedScopes, client.AllowedScopes)
	if err != nil {
		return nil, err
	}

	// OAuth 2.1: client_credentials MUST NOT issue a refresh token.
	return s.issueTokenPair(ctx, tokenIssueParams{
		ClientID: client.ClientID,
		TenantID: tenantID,
		SubType:  SubTypeAdmin,
		Scopes:   scopes,
	})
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

	subType, _ := normalizeSubType(tok.SubType)
	isSuperAdmin := tok.IsSuperAdmin
	domainScope := tok.DomainScope
	allowedDomainIDs := tok.AllowedDomainIDs
	if subType == SubTypeAdmin && tok.UserID > 0 && s.adminResolver != nil {
		snap, err := s.adminResolver.ResolveAdminProfile(ctx, tok.UserID)
		if err != nil {
			return nil, err
		}
		if !snap.Active {
			return nil, ErrInvalidGrant
		}
		isSuperAdmin = snap.IsSuperAdmin
		domainScope = normalizeAdminDomainScope(subType, snap.IsSuperAdmin, snap.DomainScope)
		allowedDomainIDs = slices.Clone(snap.AllowedDomainIDs)
		scopes = filterScopesByAllowedSet(scopes, allowedAdminScopeSet(snap.IsSuperAdmin, snap.Permissions))
		if len(scopes) == 0 && len(tok.Scopes) > 0 {
			return nil, ErrInvalidScope
		}
	}

	if err := s.store.MarkTokenRotated(ctx, tok.ID, now); err != nil {
		return nil, err
	}

	return s.issueTokenPair(ctx, tokenIssueParams{
		ClientID:         client.ClientID,
		TenantID:         tok.TenantID,
		SubType:          subType,
		UserID:           tok.UserID,
		MailboxID:        tok.MailboxID,
		AccountProfileID: tok.AccountProfileID,
		DeviceID:         tok.DeviceID,
		IsSuperAdmin:     isSuperAdmin,
		DomainScope:      domainScope,
		AllowedDomainIDs: allowedDomainIDs,
		Scopes:           scopes,
		FamilyID:         tok.FamilyID,
		WithRefresh:      true,
	})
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
	if _, err := s.loadActiveClient(ctx, rec.ClientID); err != nil {
		return nil, err
	}

	subType, _ := normalizeSubType(rec.SubType)
	isSuperAdmin := rec.IsSuperAdmin
	domainScope := rec.DomainScope
	allowedDomainIDs := append([]int64(nil), rec.AllowedDomainIDs...)
	scopes := append([]string(nil), rec.Scopes...)
	if subType == SubTypeAdmin && rec.UserID > 0 && s.adminResolver != nil {
		snap, err := s.adminResolver.ResolveAdminProfile(ctx, rec.UserID)
		if err != nil {
			return nil, err
		}
		if !snap.Active {
			return nil, ErrTokenRevoked
		}
		isSuperAdmin = snap.IsSuperAdmin
		domainScope = normalizeAdminDomainScope(subType, snap.IsSuperAdmin, snap.DomainScope)
		allowedDomainIDs = slices.Clone(snap.AllowedDomainIDs)
		scopes = filterScopesByAllowedSet(scopes, allowedAdminScopeSet(snap.IsSuperAdmin, snap.Permissions))
	}

	return &AccessTokenInfo{
		ClientID:         rec.ClientID,
		TenantID:         rec.TenantID,
		SubType:          subType,
		UserID:           rec.UserID,
		MailboxID:        rec.MailboxID,
		AccountProfileID: rec.AccountProfileID,
		DeviceID:         rec.DeviceID,
		IsSuperAdmin:     isSuperAdmin,
		DomainScope:      domainScope,
		AllowedDomainIDs: allowedDomainIDs,
		Scopes:           scopes,
		ExpiresAt:        rec.ExpiresAt,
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

func filterScopesByAllowedSet(scopes []string, allowed map[string]struct{}) []string {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		if _, ok := allowed[sc]; ok {
			out = append(out, sc)
		}
	}
	return out
}

func (s *Service) loadActiveClient(ctx context.Context, clientID string) (*ClientRecord, error) {
	client, err := s.store.GetClientByID(ctx, clientID)
	if err != nil {
		if errors.Is(err, ErrNotFound) && clientID == OfficialPublicClientID {
			return OfficialPublicClientRecord(s.now()), nil
		}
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

type tokenIssueParams struct {
	ClientID         string
	TenantID         int64
	SubType          string
	UserID           int64
	MailboxID        int64
	AccountProfileID int64
	DeviceID         string
	IsSuperAdmin     bool
	DomainScope      string
	AllowedDomainIDs []int64
	Scopes           []string
	FamilyID         string
	WithRefresh      bool
}

func (s *Service) issueTokenPair(ctx context.Context, params tokenIssueParams) (*TokenPair, error) {
	subType, err := normalizeSubType(params.SubType)
	if err != nil {
		return nil, err
	}
	accessRaw, err := randomAlnum(40)
	if err != nil {
		return nil, fmt.Errorf("generate access token: %w", err)
	}
	accessToken := "uro_at_" + accessRaw

	var refreshToken string
	var refreshHash string
	var refreshExp *time.Time
	now := s.now()
	familyID := params.FamilyID
	if params.WithRefresh {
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
		ClientID:         params.ClientID,
		TenantID:         params.TenantID,
		SubType:          subType,
		UserID:           params.UserID,
		MailboxID:        params.MailboxID,
		AccountProfileID: params.AccountProfileID,
		DeviceID:         strings.TrimSpace(params.DeviceID),
		IsSuperAdmin:     params.IsSuperAdmin,
		DomainScope:      params.DomainScope,
		AllowedDomainIDs: append([]int64(nil), params.AllowedDomainIDs...),
		AccessTokenHash:  hashValue(accessToken, s.pepper),
		RefreshTokenHash: refreshHash,
		FamilyID:         familyID,
		Scopes:           append([]string(nil), params.Scopes...),
		ExpiresAt:        expiresAt,
		RefreshExpiresAt: refreshExp,
		CreatedAt:        now,
	}

	if _, err := s.store.CreateToken(ctx, rec); err != nil {
		return nil, err
	}

	return &TokenPair{
		TokenType:        "Bearer",
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		ExpiresIn:        int64(s.policy.AccessTokenTTL.Seconds()),
		Scopes:           append([]string(nil), params.Scopes...),
		TenantID:         params.TenantID,
		SubType:          subType,
		UserID:           params.UserID,
		MailboxID:        params.MailboxID,
		AccountProfileID: params.AccountProfileID,
		DeviceID:         rec.DeviceID,
		IsSuperAdmin:     params.IsSuperAdmin,
		DomainScope:      params.DomainScope,
		AllowedDomainIDs: append([]int64(nil), params.AllowedDomainIDs...),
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
	if err != nil || !u.IsAbs() || u.Fragment != "" {
		return false
	}
	switch u.Scheme {
	case "https", "http":
		return u.Host != ""
	case "urmail":
		return u.Host != "" || u.Path != ""
	default:
		return false
	}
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
	maxVal := big.NewInt(int64(len(tokenAlphabet)))
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, maxVal)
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
	trustTier := rec.TrustTier
	if trustTier == "" || trustTier == "standard" {
		switch {
		case rec.IsOfficialPublic:
			trustTier = TrustTierOfficialPublic
		case rec.Approved:
			trustTier = TrustTierApproved
		default:
			trustTier = TrustTierUnverified
		}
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
		TrustTier:         trustTier,
		IsOfficialPublic:  rec.IsOfficialPublic,
		ClientMetadataURL: rec.ClientMetadataURL,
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
type OAuthSettings struct { //nolint:revive // exported: OAuthSettings is part of the existing oauth package API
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

// --- O-13 Dual-subject & O-21 Tiered scope helpers ---

func normalizeSubType(subType string) (string, error) {
	st := strings.TrimSpace(subType)
	if st == "" {
		return SubTypeMailbox, nil
	}
	if st != SubTypeMailbox && st != SubTypeAdmin {
		return "", fmt.Errorf("%w: unsupported sub_type %q", ErrInvalidInput, subType)
	}
	return st, nil
}

func validateSubjectIdentity(subType string, userID, mailboxID, accountProfileID int64) error {
	switch subType {
	case SubTypeMailbox:
		if mailboxID <= 0 && accountProfileID <= 0 {
			return fmt.Errorf("%w: mailbox_id or account_profile_id is required for mailbox subject", ErrInvalidInput)
		}
		return nil
	case SubTypeAdmin:
		if userID <= 0 {
			return fmt.Errorf("%w: user_id is required for admin subject", ErrInvalidInput)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported sub_type %q", ErrInvalidInput, subType)
	}
}

func normalizeAdminDomainScope(subType string, isSuperAdmin bool, domainScope string) string {
	if subType != SubTypeAdmin {
		return ""
	}
	if isSuperAdmin || strings.TrimSpace(domainScope) == "" {
		return rbac.DomainScopeAll
	}
	return strings.TrimSpace(domainScope)
}

var unverifiedAllowedScopes = []string{
	"mail:read",
	"mail:draft",
	"offline_access",
}

func validateUnverifiedClientScopes(scopes []string) error {
	for _, sc := range scopes {
		if !slices.Contains(unverifiedAllowedScopes, sc) {
			return fmt.Errorf("%w: %s", ErrScopeRequiresApproval, sc)
		}
	}
	return nil
}

func enforceTierAndSubjectScopes(client *ClientRecord, subType string, scopes []string, isSuperAdmin bool, adminPerms []string) error {
	tier := client.TrustTier
	if tier == "" || tier == "standard" {
		switch {
		case client.IsOfficialPublic:
			tier = TrustTierOfficialPublic
		case client.Approved:
			tier = TrustTierApproved
		default:
			tier = TrustTierUnverified
		}
	}
	if tier == TrustTierUnverified {
		if err := validateUnverifiedClientScopes(scopes); err != nil {
			return err
		}
	}

	switch subType {
	case SubTypeMailbox:
		for _, sc := range scopes {
			if isAdminScope(sc) {
				return fmt.Errorf("%w: admin scope %q is not permitted for mailbox subject", ErrInvalidScope, sc)
			}
		}
	case SubTypeAdmin:
		allowedSet := allowedAdminScopeSet(isSuperAdmin, adminPerms)
		for _, sc := range scopes {
			if sc == "offline_access" || sc == "openid" || sc == "profile" || sc == "email" {
				continue
			}
			if _, ok := allowedSet[sc]; !ok {
				return fmt.Errorf("%w: admin lacks RBAC permission for scope %q", ErrInvalidScope, sc)
			}
		}
	}
	return nil
}

func allowedAdminScopeSet(isSuperAdmin bool, adminPerms []string) map[string]struct{} {
	effective := rbac.EffectivePermissions(isSuperAdmin, adminPerms)
	openAPIScopes := rbac.AllowedOpenAPIScopes(isSuperAdmin, adminPerms)
	set := make(map[string]struct{}, len(effective)+len(openAPIScopes))
	for _, p := range effective {
		set[p] = struct{}{}
	}
	for _, s := range openAPIScopes {
		set[s] = struct{}{}
	}
	return set
}

func isAdminScope(scope string) bool {
	if scope == "*" || scope == "admin" {
		return true
	}
	adminPrefixes := []string{
		"admin:",
		"admins:",
		"domains:",
		"system:",
		"mailboxes:",
		"aliases:",
		"delivery:",
		"audit:",
		"open_api:",
		"api_keys:",
		"webhooks:",
		"pats:",
		"oauth:",
		"plugins:",
		"sso:",
		"notifications:",
		"backup:",
		"monitoring:",
		"compliance:",
		"ops:",
		"directory:",
		"platform:",
	}
	for _, p := range adminPrefixes {
		if strings.HasPrefix(scope, p) {
			return true
		}
	}
	return false
}

func isValidMetadataURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https"
}

func defaultMetadataFetcher(ctx context.Context, metadataURL string) (*ClientMetadataDocument, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	var doc ClientMetadataDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

// --- RFC 8414 & RFC 9728 Metadata ---

// ASMetadata represents RFC 8414 OAuth 2.0 Authorization Server Metadata.
type ASMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	DeviceAuthorizationEndpoint       string   `json:"device_authorization_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	IntrospectionEndpoint             string   `json:"introspection_endpoint,omitempty"`
	RegistrationEndpoint              string   `json:"registration_endpoint,omitempty"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	ClientIDMetadataDocumentSupported bool     `json:"client_id_metadata_document_supported"`
}

// PRMetadata represents RFC 9728 OAuth 2.0 Protected Resource Metadata.
type PRMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ScopesSupported        []string `json:"scopes_supported"`
}

var defaultSupportedScopes = []string{
	"mail:read",
	"mail:draft",
	"mail:send",
	"mail:delete",
	"contacts:read",
	"contacts:write",
	"calendar:read",
	"calendar:write",
	"apps:read",
	"apps:write",
	"apps:destructive",
	"offline_access",
}

// AuthorizationServerMetadata constructs RFC 8414 metadata for the given issuer URL.
func AuthorizationServerMetadata(issuer string) *ASMetadata {
	base := strings.TrimRight(strings.TrimSpace(issuer), "/")
	return &ASMetadata{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/oauth/authorize",
		TokenEndpoint:                     base + "/oauth/token",
		DeviceAuthorizationEndpoint:       base + "/oauth/device_authorization",
		RevocationEndpoint:                base + "/oauth/revoke",
		IntrospectionEndpoint:             base + "/oauth/introspect",
		RegistrationEndpoint:              base + "/oauth/register",
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{GrantAuthorizationCode, GrantRefreshToken, GrantClientCredentials, GrantDeviceCode},
		CodeChallengeMethodsSupported:     []string{CodeChallengeMethodS256},
		TokenEndpointAuthMethodsSupported: []string{TokenAuthMethodNone, TokenAuthMethodClientSecretBasic, TokenAuthMethodClientSecretPost},
		ScopesSupported:                   append([]string(nil), defaultSupportedScopes...),
		ClientIDMetadataDocumentSupported: true,
	}
}

// ProtectedResourceMetadata constructs RFC 9728 metadata for the given resource and authorization server URLs.
func ProtectedResourceMetadata(resourceURL, authServerURL string) *PRMetadata {
	res := strings.TrimRight(strings.TrimSpace(resourceURL), "/")
	auth := strings.TrimRight(strings.TrimSpace(authServerURL), "/")
	return &PRMetadata{
		Resource:               res,
		AuthorizationServers:   []string{auth},
		BearerMethodsSupported: []string{"header"},
		ScopesSupported:        append([]string(nil), defaultSupportedScopes...),
	}
}

// --- RFC 8628 Device Authorization Grant ---

// DeviceCodeRecord is the persisted representation of an RFC 8628 device authorization code.
type DeviceCodeRecord struct {
	DeviceCodeHash   string
	UserCode         string
	ClientID         string
	SubType          string
	Scopes           []string
	Status           string
	TenantID         int64
	UserID           int64
	MailboxID        int64
	AccountProfileID int64
	DeviceID         string
	IsSuperAdmin     bool
	DomainScope      string
	AllowedDomainIDs []int64
	ExpiresAt        time.Time
	IntervalSeconds  int
	LastPolledAt     *time.Time
	CreatedAt        time.Time
}

// DeviceAuthorizationRequest initiates an RFC 8628 device authorization flow.
type DeviceAuthorizationRequest struct {
	ClientID        string   `json:"client_id"`
	Scopes          []string `json:"scopes"`
	SubType         string   `json:"sub_type,omitempty"`
	DeviceID        string   `json:"device_id,omitempty"`
	VerificationURI string   `json:"verification_uri,omitempty"`
}

// DeviceAuthorizationResponse is returned to the device client from StartDeviceAuthorization.
type DeviceAuthorizationResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// ApproveDeviceCodeRequest approves or denies a pending device authorization by user_code.
type ApproveDeviceCodeRequest struct {
	UserCode         string   `json:"user_code"`
	TenantID         int64    `json:"tenant_id"`
	SubType          string   `json:"sub_type,omitempty"`
	UserID           int64    `json:"user_id,omitempty"`
	MailboxID        int64    `json:"mailbox_id,omitempty"`
	AccountProfileID int64    `json:"account_profile_id,omitempty"`
	DeviceID         string   `json:"device_id,omitempty"`
	IsSuperAdmin     bool     `json:"is_super_admin,omitempty"`
	DomainScope      string   `json:"domain_scope,omitempty"`
	AllowedDomainIDs []int64  `json:"allowed_domain_ids,omitempty"`
	AdminPermissions []string `json:"admin_permissions,omitempty"`
	Deny             bool     `json:"deny,omitempty"`
}

// DeviceTokenRequest polls the token endpoint using a device_code.
type DeviceTokenRequest struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	DeviceCode   string `json:"device_code"`
	DeviceID     string `json:"device_id,omitempty"`
}

type deviceFlowStore interface {
	CreateDeviceCode(ctx context.Context, rec *DeviceCodeRecord) error
	GetDeviceCodeByHash(ctx context.Context, deviceCodeHash string) (*DeviceCodeRecord, error)
	GetDeviceCodeByUserCode(ctx context.Context, userCode string) (*DeviceCodeRecord, error)
	UpdateDeviceCode(ctx context.Context, rec *DeviceCodeRecord) error
	ConsumeDeviceCode(ctx context.Context, deviceCodeHash string) (*DeviceCodeRecord, error)
}

// StartDeviceAuthorization creates a pending RFC 8628 device authorization challenge.
func (s *Service) StartDeviceAuthorization(ctx context.Context, req DeviceAuthorizationRequest) (*DeviceAuthorizationResponse, error) {
	ds, ok := s.store.(deviceFlowStore)
	if !ok {
		return nil, errors.New("oauth: device flow unsupported by store")
	}
	if strings.TrimSpace(req.ClientID) == "" {
		return nil, ErrInvalidInput
	}
	subType, err := normalizeSubType(req.SubType)
	if err != nil {
		return nil, err
	}

	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(client.GrantTypes, GrantDeviceCode) {
		return nil, ErrUnsupportedGrantType
	}
	scopes, err := validateRequestedScopes(req.Scopes, client.AllowedScopes)
	if err != nil {
		return nil, err
	}
	// Check client tier & mailbox admin-scope restriction up front.
	if client.TrustTier == TrustTierUnverified {
		if err := validateUnverifiedClientScopes(scopes); err != nil {
			return nil, err
		}
	}
	if subType == SubTypeMailbox {
		for _, sc := range scopes {
			if isAdminScope(sc) {
				return nil, fmt.Errorf("%w: admin scope %q is not permitted for mailbox subject", ErrInvalidScope, sc)
			}
		}
	}

	rawDeviceCode, err := randomAlnum(40)
	if err != nil {
		return nil, fmt.Errorf("generate device code: %w", err)
	}
	deviceCode := "uro_dc_" + rawDeviceCode
	userCode, err := generateUserCode()
	if err != nil {
		return nil, fmt.Errorf("generate user code: %w", err)
	}

	now := s.now()
	expiresAt := now.Add(s.policy.DeviceCodeTTL)
	rec := &DeviceCodeRecord{
		DeviceCodeHash:  hashValue(deviceCode, s.pepper),
		UserCode:        userCode,
		ClientID:        client.ClientID,
		SubType:         subType,
		Scopes:          scopes,
		Status:          DeviceStatusPending,
		TenantID:        1,
		DeviceID:        strings.TrimSpace(req.DeviceID),
		ExpiresAt:       expiresAt,
		IntervalSeconds: s.policy.DeviceIntervalSeconds,
		CreatedAt:       now,
	}
	if err := ds.CreateDeviceCode(ctx, rec); err != nil {
		return nil, err
	}

	verURI := strings.TrimSpace(req.VerificationURI)
	if verURI == "" {
		verURI = "/oauth/device"
	}
	verComplete := verURI + "?user_code=" + url.QueryEscape(userCode)

	return &DeviceAuthorizationResponse{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verURI,
		VerificationURIComplete: verComplete,
		ExpiresIn:               int64(s.policy.DeviceCodeTTL.Seconds()),
		Interval:                s.policy.DeviceIntervalSeconds,
	}, nil
}

// ApproveDeviceCode approves or denies a pending device authorization request.
func (s *Service) ApproveDeviceCode(ctx context.Context, req ApproveDeviceCodeRequest) error {
	ds, ok := s.store.(deviceFlowStore)
	if !ok {
		return errors.New("oauth: device flow unsupported by store")
	}
	userCode := strings.ToUpper(strings.TrimSpace(req.UserCode))
	if userCode == "" {
		return ErrInvalidInput
	}
	rec, err := ds.GetDeviceCodeByUserCode(ctx, userCode)
	if err != nil {
		return err
	}
	now := s.now()
	if !now.Before(rec.ExpiresAt) {
		rec.Status = DeviceStatusExpired
		_ = ds.UpdateDeviceCode(ctx, rec)
		return ErrExpiredToken
	}
	if rec.Status != DeviceStatusPending {
		return ErrInvalidGrant
	}
	if req.Deny {
		rec.Status = DeviceStatusDenied
		return ds.UpdateDeviceCode(ctx, rec)
	}

	tenantID := req.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	subType := rec.SubType
	if strings.TrimSpace(req.SubType) != "" {
		subType, err = normalizeSubType(req.SubType)
		if err != nil {
			return err
		}
	}
	if err := validateSubjectIdentity(subType, req.UserID, req.MailboxID, req.AccountProfileID); err != nil {
		return err
	}

	client, err := s.loadActiveClient(ctx, rec.ClientID)
	if err != nil {
		return err
	}
	if err := enforceTierAndSubjectScopes(client, subType, rec.Scopes, req.IsSuperAdmin, req.AdminPermissions); err != nil {
		return err
	}

	rec.Status = DeviceStatusAuthorized
	rec.TenantID = tenantID
	rec.SubType = subType
	rec.UserID = req.UserID
	rec.MailboxID = req.MailboxID
	rec.AccountProfileID = req.AccountProfileID
	if strings.TrimSpace(req.DeviceID) != "" {
		rec.DeviceID = strings.TrimSpace(req.DeviceID)
	}
	rec.IsSuperAdmin = subType == SubTypeAdmin && req.IsSuperAdmin
	rec.DomainScope = normalizeAdminDomainScope(subType, req.IsSuperAdmin, req.DomainScope)
	rec.AllowedDomainIDs = append([]int64(nil), req.AllowedDomainIDs...)

	return ds.UpdateDeviceCode(ctx, rec)
}

// PollDeviceToken exchanges an authorized device_code for a TokenPair or returns RFC 8628 polling errors.
func (s *Service) PollDeviceToken(ctx context.Context, req DeviceTokenRequest) (*TokenPair, error) {
	ds, ok := s.store.(deviceFlowStore)
	if !ok {
		return nil, errors.New("oauth: device flow unsupported by store")
	}
	if req.ClientID == "" || req.DeviceCode == "" {
		return nil, ErrInvalidInput
	}
	client, err := s.loadActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(client.GrantTypes, GrantDeviceCode) {
		return nil, ErrUnsupportedGrantType
	}
	if err := verifyClientSecret(client, req.ClientSecret, s.pepper); err != nil {
		return nil, err
	}

	codeHash := hashValue(req.DeviceCode, s.pepper)
	rec, err := ds.GetDeviceCodeByHash(ctx, codeHash)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidGrant
		}
		return nil, err
	}
	if rec.ClientID != client.ClientID {
		return nil, ErrInvalidGrant
	}

	now := s.now()
	if !now.Before(rec.ExpiresAt) || rec.Status == DeviceStatusExpired {
		if rec.Status != DeviceStatusExpired {
			rec.Status = DeviceStatusExpired
			_ = ds.UpdateDeviceCode(ctx, rec)
		}
		return nil, ErrExpiredToken
	}

	switch rec.Status {
	case DeviceStatusDenied:
		return nil, ErrAccessDenied
	case DeviceStatusConsumed:
		return nil, ErrInvalidGrant
	case DeviceStatusPending:
		interval := time.Duration(rec.IntervalSeconds) * time.Second
		if interval <= 0 {
			interval = defaultDeviceInterval * time.Second
		}
		if rec.LastPolledAt != nil && now.Sub(*rec.LastPolledAt) < interval {
			t := now
			rec.LastPolledAt = &t
			rec.IntervalSeconds += 5
			_ = ds.UpdateDeviceCode(ctx, rec)
			return nil, ErrSlowDown
		}
		t := now
		rec.LastPolledAt = &t
		_ = ds.UpdateDeviceCode(ctx, rec)
		return nil, ErrAuthorizationPending
	case DeviceStatusAuthorized:
		consumed, err := ds.ConsumeDeviceCode(ctx, codeHash)
		if err != nil {
			return nil, err
		}
		deviceID := strings.TrimSpace(req.DeviceID)
		if deviceID == "" {
			deviceID = consumed.DeviceID
		}
		issueRefresh := slices.Contains(client.GrantTypes, GrantRefreshToken)
		return s.issueTokenPair(ctx, tokenIssueParams{
			ClientID:         client.ClientID,
			TenantID:         consumed.TenantID,
			SubType:          consumed.SubType,
			UserID:           consumed.UserID,
			MailboxID:        consumed.MailboxID,
			AccountProfileID: consumed.AccountProfileID,
			DeviceID:         deviceID,
			IsSuperAdmin:     consumed.IsSuperAdmin,
			DomainScope:      consumed.DomainScope,
			AllowedDomainIDs: consumed.AllowedDomainIDs,
			Scopes:           consumed.Scopes,
			WithRefresh:      issueRefresh,
		})
	default:
		return nil, ErrInvalidGrant
	}
}

func generateUserCode() (string, error) {
	var b strings.Builder
	b.Grow(9)
	maxVal := big.NewInt(int64(len(userCodeAlphabet)))
	for i := 0; i < 8; i++ {
		if i == 4 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, maxVal)
		if err != nil {
			return "", err
		}
		b.WriteByte(userCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// --- Device Token Listing & Family Revocation ---

type deviceTokenStore interface {
	ListTokensByDevice(ctx context.Context, tenantID int64, deviceID string) ([]*TokenRecord, error)
	RevokeTokensByDevice(ctx context.Context, tenantID int64, deviceID string, revokedAt time.Time) (int64, error)
}

// ListDeviceTokens returns active (non-revoked, non-expired) tokens bound to deviceID.
func (s *Service) ListDeviceTokens(ctx context.Context, tenantID int64, deviceID string) ([]*TokenRecord, error) {
	ds, ok := s.store.(deviceTokenStore)
	if !ok {
		return nil, errors.New("oauth: device token management unsupported by store")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, ErrInvalidInput
	}
	return ds.ListTokensByDevice(ctx, tenantID, deviceID)
}

// RevokeDeviceTokens revokes all tokens and their refresh token families bound to deviceID.
func (s *Service) RevokeDeviceTokens(ctx context.Context, tenantID int64, deviceID string) (int64, error) {
	ds, ok := s.store.(deviceTokenStore)
	if !ok {
		return 0, errors.New("oauth: device token management unsupported by store")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return 0, ErrInvalidInput
	}
	return ds.RevokeTokensByDevice(ctx, tenantID, deviceID, s.now())
}
