package external

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

const (
	// ExternalOAuthCallbackPath is the fixed OAuth callback path for all BYO
	// Google and Microsoft OAuth apps.
	ExternalOAuthCallbackPath = "/api/v1/oauth/external/callback"

	defaultGoogleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleTokenURL = "https://oauth2.googleapis.com/token" //nolint:gosec // G101: public Google OAuth2 token endpoint URL, not a credential
	defaultMSAuthURL      = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize"
	defaultMSTokenURL     = "https://login.microsoftonline.com/common/oauth2/v2.0/token" //nolint:gosec // G101: public Microsoft OAuth2 token endpoint URL, not a credential

	defaultOAuthStateTTL = 10 * time.Minute
)

var (
	// ErrInvalidRedirectURI is returned when a redirect URI violates scheme,
	// callback path, or allowed-domain rules.
	ErrInvalidRedirectURI = errors.New("external oauth: invalid redirect URI")
	// ErrOAuthAppDisabled is returned when an OAuth app is missing or disabled.
	ErrOAuthAppDisabled = errors.New("external oauth: app not configured or disabled")
	// ErrInvalidOAuthState is returned when the OAuth callback state is invalid or expired.
	ErrInvalidOAuthState = errors.New("external oauth: invalid or expired state")
	// ErrOAuthExchangeFailed is returned when the provider rejects token exchange.
	ErrOAuthExchangeFailed = errors.New("external oauth: token exchange failed")
)

// StoredOAuthApp mirrors mailbox.external_oauth_apps.
type StoredOAuthApp struct {
	ID                    int64     `json:"id"`
	TenantID              int64     `json:"tenant_id"`
	Provider              string    `json:"provider"`
	ClientID              string    `json:"client_id"`
	ClientSecretEncrypted []byte    `json:"-"`
	Enabled               bool      `json:"enabled"`
	RedirectURI           string    `json:"redirect_uri"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// OAuthAppSummary is the safe admin-facing representation (no secret).
type OAuthAppSummary struct {
	Provider    string    `json:"provider"`
	ClientID    string    `json:"client_id"`
	Enabled     bool      `json:"enabled"`
	RedirectURI string    `json:"redirect_uri"`
	HasSecret   bool      `json:"has_secret"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SaveOAuthAppRequest configures a BYO Google or Microsoft OAuth app.
type SaveOAuthAppRequest struct {
	Provider     string `json:"provider"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	RedirectURI  string `json:"redirect_uri"`
	Enabled      bool   `json:"enabled"`
}

// OAuthAppStore persists encrypted BYO OAuth app configurations.
type OAuthAppStore interface {
	UpsertOAuthApp(ctx context.Context, app StoredOAuthApp) error
	GetOAuthApp(ctx context.Context, tenantID int64, provider string) (*StoredOAuthApp, error)
	ListOAuthApps(ctx context.Context, tenantID int64) ([]StoredOAuthApp, error)
	DeleteOAuthApp(ctx context.Context, tenantID int64, provider string) error
}

// MemoryOAuthAppStore is an in-memory OAuthAppStore for tests and local wiring.
type MemoryOAuthAppStore struct {
	mu   sync.RWMutex
	apps map[string]StoredOAuthApp
	seq  int64
}

// NewMemoryOAuthAppStore constructs an empty MemoryOAuthAppStore.
func NewMemoryOAuthAppStore() *MemoryOAuthAppStore {
	return &MemoryOAuthAppStore{apps: make(map[string]StoredOAuthApp)}
}

func memAppKey(tenantID int64, prov string) string {
	return fmt.Sprintf("%d:%s", tenantID, prov)
}

// UpsertOAuthApp stores or updates an OAuth app configuration in memory.
func (s *MemoryOAuthAppStore) UpsertOAuthApp(_ context.Context, app StoredOAuthApp) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memAppKey(app.TenantID, app.Provider)
	if existing, ok := s.apps[k]; ok {
		app.ID = existing.ID
		app.CreatedAt = existing.CreatedAt
	} else {
		s.seq++
		app.ID = s.seq
		app.CreatedAt = time.Now().UTC()
	}
	app.UpdatedAt = time.Now().UTC()
	cp := app
	cp.ClientSecretEncrypted = append([]byte(nil), app.ClientSecretEncrypted...)
	s.apps[k] = cp
	return nil
}

// GetOAuthApp retrieves an OAuth app configuration by tenant and provider.
func (s *MemoryOAuthAppStore) GetOAuthApp(_ context.Context, tenantID int64, prov string) (*StoredOAuthApp, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	app, ok := s.apps[memAppKey(tenantID, prov)]
	if !ok {
		return nil, provider.ErrNotFound
	}
	cp := app
	cp.ClientSecretEncrypted = append([]byte(nil), app.ClientSecretEncrypted...)
	return &cp, nil
}

// ListOAuthApps lists all OAuth app configurations for a tenant.
func (s *MemoryOAuthAppStore) ListOAuthApps(_ context.Context, tenantID int64) ([]StoredOAuthApp, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []StoredOAuthApp
	for _, app := range s.apps {
		if app.TenantID == tenantID {
			cp := app
			cp.ClientSecretEncrypted = append([]byte(nil), app.ClientSecretEncrypted...)
			out = append(out, cp)
		}
	}
	return out, nil
}

// DeleteOAuthApp removes an OAuth app configuration by tenant and provider.
func (s *MemoryOAuthAppStore) DeleteOAuthApp(_ context.Context, tenantID int64, prov string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apps, memAppKey(tenantID, prov))
	return nil
}

// BYOOAuthConfig configures a BYOOAuthManager.
type BYOOAuthConfig struct {
	Store          OAuthAppStore
	Cipher         *EnvelopeCipher
	StateSecret    []byte
	AllowedDomains []string
	HTTPClient     *http.Client
	SSRFGuard      *ssrf.Guard
	GoogleAuthURL  string
	GoogleTokenURL string
	MSAuthURL      string
	MSTokenURL     string
	StateTTL       time.Duration
	Clock          func() time.Time
}

// BYOOAuthManager manages admin-supplied Google/Microsoft OAuth apps,
// authorization URL generation, and callback code exchange with envelope
// encryption.
type BYOOAuthManager struct {
	store          OAuthAppStore
	cipher         *EnvelopeCipher
	stateSecret    []byte
	allowedDomains []string
	httpClient     *http.Client
	googleAuthURL  string
	googleTokenURL string
	msAuthURL      string
	msTokenURL     string
	stateTTL       time.Duration
	now            func() time.Time
}

// NewBYOOAuthManager constructs a BYOOAuthManager.
func NewBYOOAuthManager(cfg BYOOAuthConfig) (*BYOOAuthManager, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: oauth app store required", provider.ErrInvalidInput)
	}
	if cfg.Cipher == nil {
		return nil, fmt.Errorf("%w: envelope cipher required", provider.ErrInvalidInput)
	}
	stateSecret := append([]byte(nil), cfg.StateSecret...)
	if len(stateSecret) == 0 {
		stateSecret = make([]byte, 32)
		if _, err := rand.Read(stateSecret); err != nil {
			return nil, fmt.Errorf("generate oauth state secret: %w", err)
		}
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		guard := cfg.SSRFGuard
		if guard == nil {
			guard = &ssrf.Guard{}
		}
		httpClient = guard.NewHTTPClient(20 * time.Second)
	}
	ttl := cfg.StateTTL
	if ttl <= 0 {
		ttl = defaultOAuthStateTTL
	}
	nowFn := cfg.Clock
	if nowFn == nil {
		nowFn = time.Now
	}
	return &BYOOAuthManager{
		store:          cfg.Store,
		cipher:         cfg.Cipher,
		stateSecret:    stateSecret,
		allowedDomains: append([]string(nil), cfg.AllowedDomains...),
		httpClient:     httpClient,
		googleAuthURL:  defaultIfEmpty(cfg.GoogleAuthURL, defaultGoogleAuthURL),
		googleTokenURL: defaultIfEmpty(cfg.GoogleTokenURL, defaultGoogleTokenURL),
		msAuthURL:      defaultIfEmpty(cfg.MSAuthURL, defaultMSAuthURL),
		msTokenURL:     defaultIfEmpty(cfg.MSTokenURL, defaultMSTokenURL),
		stateTTL:       ttl,
		now:            nowFn,
	}, nil
}

// ValidateRedirectURI verifies that rawURI is an HTTPS URL whose path is
// exactly ExternalOAuthCallbackPath and whose hostname matches allowedDomains
// (supporting exact domains and "*.example.com" wildcard patterns).
func ValidateRedirectURI(rawURI string, allowedDomains []string) (string, error) {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty redirect URI", ErrInvalidRedirectURI)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%w: malformed URL", ErrInvalidRedirectURI)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: https scheme required", ErrInvalidRedirectURI)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: userinfo, query, and fragment are not allowed", ErrInvalidRedirectURI)
	}
	if u.Path != ExternalOAuthCallbackPath {
		return "", fmt.Errorf("%w: path must be %s", ErrInvalidRedirectURI, ExternalOAuthCallbackPath)
	}
	if len(allowedDomains) > 0 && !matchesAllowedDomain(u.Hostname(), allowedDomains) {
		return "", fmt.Errorf("%w: domain %q is not in allowed domains", ErrInvalidRedirectURI, u.Hostname())
	}
	return u.String(), nil
}

func matchesAllowedDomain(host string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, pat := range patterns {
		pat = strings.ToLower(strings.TrimSpace(pat))
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
			continue
		}
		if host == pat {
			return true
		}
	}
	return false
}

func validateOAuthProvider(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case provider.ProviderKindGmail:
		return provider.ProviderKindGmail, nil
	case provider.ProviderKindMSGraph:
		return provider.ProviderKindMSGraph, nil
	default:
		return "", fmt.Errorf("%w: unsupported oauth provider %q", provider.ErrInvalidInput, p)
	}
}

// SaveApp validates and stores an admin BYO OAuth app with client_secret
// encrypted under the envelope cipher.
func (m *BYOOAuthManager) SaveApp(ctx context.Context, tenantID int64, req SaveOAuthAppRequest) (*OAuthAppSummary, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	prov, err := validateOAuthProvider(req.Provider)
	if err != nil {
		return nil, err
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		return nil, fmt.Errorf("%w: client_id required", provider.ErrInvalidInput)
	}
	redirectURI, err := ValidateRedirectURI(req.RedirectURI, m.allowedDomains)
	if err != nil {
		return nil, err
	}

	var encryptedSecret []byte
	if req.ClientSecret != "" {
		encryptedSecret, err = m.cipher.SealSecret([]byte(req.ClientSecret), oauthAppAAD(tenantID, prov))
		if err != nil {
			return nil, err
		}
	} else {
		existing, getErr := m.store.GetOAuthApp(ctx, tenantID, prov)
		if getErr != nil || len(existing.ClientSecretEncrypted) == 0 {
			return nil, fmt.Errorf("%w: client_secret required", provider.ErrInvalidInput)
		}
		encryptedSecret = existing.ClientSecretEncrypted
	}

	app := StoredOAuthApp{
		TenantID:              tenantID,
		Provider:              prov,
		ClientID:              clientID,
		ClientSecretEncrypted: encryptedSecret,
		Enabled:               req.Enabled,
		RedirectURI:           redirectURI,
	}
	if err := m.store.UpsertOAuthApp(ctx, app); err != nil {
		return nil, err
	}
	return &OAuthAppSummary{
		Provider:    prov,
		ClientID:    clientID,
		Enabled:     req.Enabled,
		RedirectURI: redirectURI,
		HasSecret:   len(encryptedSecret) > 0,
		UpdatedAt:   m.now().UTC(),
	}, nil
}

// GetApp returns the non-secret metadata for a configured OAuth app.
func (m *BYOOAuthManager) GetApp(ctx context.Context, tenantID int64, prov string) (*OAuthAppSummary, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	normProv, err := validateOAuthProvider(prov)
	if err != nil {
		return nil, err
	}
	app, err := m.store.GetOAuthApp(ctx, tenantID, normProv)
	if err != nil {
		return nil, err
	}
	return &OAuthAppSummary{
		Provider:    app.Provider,
		ClientID:    app.ClientID,
		Enabled:     app.Enabled,
		RedirectURI: app.RedirectURI,
		HasSecret:   len(app.ClientSecretEncrypted) > 0,
		UpdatedAt:   app.UpdatedAt,
	}, nil
}

// ListApps lists all configured BYO OAuth apps for tenantID without secrets.
func (m *BYOOAuthManager) ListApps(ctx context.Context, tenantID int64) ([]OAuthAppSummary, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	apps, err := m.store.ListOAuthApps(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]OAuthAppSummary, 0, len(apps))
	for _, app := range apps {
		out = append(out, OAuthAppSummary{
			Provider:    app.Provider,
			ClientID:    app.ClientID,
			Enabled:     app.Enabled,
			RedirectURI: app.RedirectURI,
			HasSecret:   len(app.ClientSecretEncrypted) > 0,
			UpdatedAt:   app.UpdatedAt,
		})
	}
	return out, nil
}

// DeleteApp removes a configured BYO OAuth app.
func (m *BYOOAuthManager) DeleteApp(ctx context.Context, tenantID int64, prov string) error {
	if tenantID <= 0 {
		tenantID = 1
	}
	normProv, err := validateOAuthProvider(prov)
	if err != nil {
		return err
	}
	return m.store.DeleteOAuthApp(ctx, tenantID, normProv)
}

// AuthorizationURLRequest requests an OAuth2 authorization redirect URL.
type AuthorizationURLRequest struct {
	Provider     string
	MailboxID    int64
	RedirectURI  string
	CodeVerifier string
	LoginHint    string
	Scopes       []string
}

// AuthorizationURLResult contains the redirect URL and signed state token.
type AuthorizationURLResult struct {
	URL   string `json:"url"`
	State string `json:"state"`
}

// BuildAuthorizationURL generates an OAuth2 authorization URL with a signed
// anti-CSRF state token and optional PKCE S256 challenge.
func (m *BYOOAuthManager) BuildAuthorizationURL(ctx context.Context, tenantID int64, req AuthorizationURLRequest) (*AuthorizationURLResult, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	if req.MailboxID <= 0 {
		return nil, fmt.Errorf("%w: mailbox_id required", provider.ErrInvalidInput)
	}
	prov, err := validateOAuthProvider(req.Provider)
	if err != nil {
		return nil, err
	}
	app, err := m.store.GetOAuthApp(ctx, tenantID, prov)
	if err != nil || !app.Enabled {
		return nil, ErrOAuthAppDisabled
	}

	redirectURI := app.RedirectURI
	if strings.TrimSpace(req.RedirectURI) != "" {
		redirectURI, err = ValidateRedirectURI(req.RedirectURI, m.allowedDomains)
		if err != nil {
			return nil, err
		}
	}

	state, err := m.signState(oauthStatePayload{
		TenantID:  tenantID,
		MailboxID: req.MailboxID,
		Provider:  prov,
		Nonce:     randomHex(12),
		ExpiresAt: m.now().UTC().Add(m.stateTTL).Unix(),
	})
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("client_id", app.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("state", state)
	if req.LoginHint != "" {
		q.Set("login_hint", req.LoginHint)
	}
	if req.CodeVerifier != "" {
		sum := sha256.Sum256([]byte(req.CodeVerifier))
		q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
		q.Set("code_challenge_method", "S256")
	}

	var baseAuth string
	scopes := req.Scopes
	switch prov {
	case provider.ProviderKindGmail:
		baseAuth = m.googleAuthURL
		if len(scopes) == 0 {
			scopes = []string{"https://mail.google.com/"}
		}
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	case provider.ProviderKindMSGraph:
		baseAuth = m.msAuthURL
		if len(scopes) == 0 {
			scopes = []string{
				"offline_access",
				"https://graph.microsoft.com/Mail.ReadWrite",
				"https://graph.microsoft.com/Mail.Send",
				"https://graph.microsoft.com/User.Read",
			}
		}
	}
	q.Set("scope", strings.Join(scopes, " "))

	return &AuthorizationURLResult{
		URL:   baseAuth + "?" + q.Encode(),
		State: state,
	}, nil
}

// CallbackRequest carries the OAuth2 callback parameters.
type CallbackRequest struct {
	Code         string
	State        string
	RedirectURI  string
	CodeVerifier string
	Error        string
	ErrorDesc    string
}

// OAuthTokenPayload is the plaintext token bundle sealed into the envelope.
type OAuthTokenPayload struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

// SealedOAuthCredentials is the result of Callback code exchange ready to
// persist into mailbox.linked_accounts.credentials_encrypted.
type SealedOAuthCredentials struct {
	TenantID      int64     `json:"tenant_id"`
	MailboxID     int64     `json:"mailbox_id"`
	Provider      string    `json:"provider"`
	EncryptedBlob []byte    `json:"encrypted_blob"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	Scope         string    `json:"scope,omitempty"`
}

// ExchangeCallback verifies state, decrypts the stored client_secret, exchanges
// the authorization code for tokens, and seals the resulting token bundle.
func (m *BYOOAuthManager) ExchangeCallback(ctx context.Context, tenantID int64, req CallbackRequest) (*SealedOAuthCredentials, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	if req.Error != "" {
		return nil, fmt.Errorf("%w: %s (%s)", ErrOAuthExchangeFailed, req.Error, req.ErrorDesc)
	}
	if strings.TrimSpace(req.Code) == "" {
		return nil, fmt.Errorf("%w: authorization code required", provider.ErrInvalidInput)
	}
	statePayload, err := m.verifyState(req.State)
	if err != nil {
		return nil, err
	}
	if statePayload.TenantID != tenantID {
		return nil, ErrInvalidOAuthState
	}

	app, err := m.store.GetOAuthApp(ctx, tenantID, statePayload.Provider)
	if err != nil || !app.Enabled {
		return nil, ErrOAuthAppDisabled
	}

	clientSecret, err := m.cipher.OpenSecret(app.ClientSecretEncrypted, oauthAppAAD(tenantID, statePayload.Provider))
	if err != nil {
		return nil, fmt.Errorf("decrypt oauth client_secret: %w", err)
	}

	redirectURI := app.RedirectURI
	if strings.TrimSpace(req.RedirectURI) != "" {
		redirectURI, err = ValidateRedirectURI(req.RedirectURI, m.allowedDomains)
		if err != nil {
			return nil, err
		}
	}

	form := url.Values{}
	form.Set("client_id", app.ClientID)
	form.Set("client_secret", string(clientSecret))
	form.Set("code", strings.TrimSpace(req.Code))
	form.Set("redirect_uri", redirectURI)
	form.Set("grant_type", "authorization_code")
	if req.CodeVerifier != "" {
		form.Set("code_verifier", req.CodeVerifier)
	}

	tokens, err := m.postTokenForm(ctx, m.tokenEndpoint(statePayload.Provider), form)
	if err != nil {
		return nil, err
	}

	sealed, err := m.cipher.SealJSON(tokens, linkedAccountAAD(tenantID, statePayload.MailboxID, statePayload.Provider))
	if err != nil {
		return nil, err
	}
	return &SealedOAuthCredentials{
		TenantID:      tenantID,
		MailboxID:     statePayload.MailboxID,
		Provider:      statePayload.Provider,
		EncryptedBlob: sealed,
		ExpiresAt:     tokens.ExpiresAt,
		Scope:         tokens.Scope,
	}, nil
}

// RefreshAccessToken decrypts encryptedBlob, exchanges the refresh_token for a
// fresh access_token, and returns the re-sealed credentials and access token.
func (m *BYOOAuthManager) RefreshAccessToken(ctx context.Context, tenantID, mailboxID int64, prov string, encryptedBlob []byte) (*SealedOAuthCredentials, string, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	normProv, err := validateOAuthProvider(prov)
	if err != nil {
		return nil, "", err
	}
	aad := linkedAccountAAD(tenantID, mailboxID, normProv)
	var prev OAuthTokenPayload
	if err := m.cipher.OpenJSON(encryptedBlob, aad, &prev); err != nil {
		return nil, "", err
	}
	if prev.RefreshToken == "" {
		return nil, "", fmt.Errorf("%w: refresh_token missing", provider.ErrUnauthorized)
	}

	app, err := m.store.GetOAuthApp(ctx, tenantID, normProv)
	if err != nil || !app.Enabled {
		return nil, "", ErrOAuthAppDisabled
	}
	clientSecret, err := m.cipher.OpenSecret(app.ClientSecretEncrypted, oauthAppAAD(tenantID, normProv))
	if err != nil {
		return nil, "", err
	}

	form := url.Values{}
	form.Set("client_id", app.ClientID)
	form.Set("client_secret", string(clientSecret))
	form.Set("refresh_token", prev.RefreshToken)
	form.Set("grant_type", "refresh_token")

	next, err := m.postTokenForm(ctx, m.tokenEndpoint(normProv), form)
	if err != nil {
		return nil, "", err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = prev.RefreshToken
	}

	sealed, err := m.cipher.SealJSON(next, aad)
	if err != nil {
		return nil, "", err
	}
	return &SealedOAuthCredentials{
		TenantID:      tenantID,
		MailboxID:     mailboxID,
		Provider:      normProv,
		EncryptedBlob: sealed,
		ExpiresAt:     next.ExpiresAt,
		Scope:         next.Scope,
	}, next.AccessToken, nil
}

func (m *BYOOAuthManager) tokenEndpoint(prov string) string {
	if prov == provider.ProviderKindMSGraph {
		return m.msTokenURL
	}
	return m.googleTokenURL
}

func (m *BYOOAuthManager) postTokenForm(ctx context.Context, endpoint string, form url.Values) (*OAuthTokenPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOAuthExchangeFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, fmt.Errorf("%w: read token response: %w", ErrOAuthExchangeFailed, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: status %d: %s", ErrOAuthExchangeFailed, resp.StatusCode, string(body))
	}

	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil {
		return nil, fmt.Errorf("%w: decode token response: %w", ErrOAuthExchangeFailed, err)
	}
	if tokResp.AccessToken == "" {
		return nil, fmt.Errorf("%w: empty access_token", ErrOAuthExchangeFailed)
	}
	var expiresAt time.Time
	if tokResp.ExpiresIn > 0 {
		expiresAt = m.now().UTC().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	}
	return &OAuthTokenPayload{
		AccessToken:  tokResp.AccessToken,
		RefreshToken: tokResp.RefreshToken,
		TokenType:    tokResp.TokenType,
		Scope:        tokResp.Scope,
		ExpiresAt:    expiresAt,
	}, nil
}

type oauthStatePayload struct {
	TenantID  int64  `json:"t"`
	MailboxID int64  `json:"m"`
	Provider  string `json:"p"`
	Nonce     string `json:"n"`
	ExpiresAt int64  `json:"exp"`
}

func (m *BYOOAuthManager) signState(p oauthStatePayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, m.stateSecret)
	mac.Write([]byte(payloadB64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sig, nil
}

func (m *BYOOAuthManager) verifyState(token string) (oauthStatePayload, error) {
	payloadB64, sigB64, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payloadB64 == "" || sigB64 == "" {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	mac := hmac.New(sha256.New, m.stateSecret)
	mac.Write([]byte(payloadB64))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	var p oauthStatePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	if p.ExpiresAt > 0 && m.now().UTC().Unix() > p.ExpiresAt {
		return oauthStatePayload{}, ErrInvalidOAuthState
	}
	return p, nil
}

func oauthAppAAD(tenantID int64, prov string) []byte {
	return []byte(fmt.Sprintf("oauth_app:%d:%s", tenantID, prov))
}

func linkedAccountAAD(tenantID, mailboxID int64, prov string) []byte {
	return []byte(fmt.Sprintf("linked_account:%d:%d:%s", tenantID, mailboxID, prov))
}

func defaultIfEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimRight(strings.TrimSpace(v), "/")
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
