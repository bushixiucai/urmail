// Package sso implements core built-in SSO (OIDC, SAML 2.0) and LDAP directory
// sync for the v2 identity service with strict tenant isolation.
package sso

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Protocol identifies an SSO or directory provider protocol.
type Protocol string

// Supported SSO and directory protocols.
const (
	ProtocolOIDC Protocol = "oidc"
	ProtocolSAML Protocol = "saml"
	ProtocolLDAP Protocol = "ldap"
)

// SSO service sentinel errors.
var (
	ErrInvalidInput          = errors.New("invalid sso input")
	ErrNotFound              = errors.New("sso resource not found")
	ErrTenantMismatch        = errors.New("sso tenant mismatch")
	ErrProviderDisabled      = errors.New("sso provider is disabled")
	ErrProtocolMismatch      = errors.New("sso provider protocol mismatch")
	ErrInvalidState          = errors.New("invalid or unknown oidc state")
	ErrStateExpired          = errors.New("oidc state expired")
	ErrStateReplayed         = errors.New("oidc state already consumed")
	ErrNonceMismatch         = errors.New("oidc nonce mismatch")
	ErrInvalidSAMLResponse   = errors.New("invalid saml response")
	ErrSAMLAssertionReplayed = errors.New("saml assertion already consumed")
	ErrSAMLAudienceMismatch  = errors.New("saml assertion audience mismatch")
	ErrSAMLAssertionExpired  = errors.New("saml assertion expired or not yet valid")
	ErrNilDependency         = errors.New("required sso dependency is nil")
)

// Provider is the persisted tenant-scoped SSO/LDAP provider configuration.
type Provider struct {
	ID              int64
	TenantID        int64
	Name            string
	Protocol        Protocol
	Enabled         bool
	ConfigEncrypted string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Identity binds an external SSO/LDAP subject to a local tenant user and optional mailbox.
type Identity struct {
	ID              int64
	TenantID        int64
	ProviderID      int64
	ExternalSubject string
	UserID          int64
	MailboxID       *int64
	CreatedAt       time.Time
}

// LDAPSyncRun records the outcome of an LDAP directory synchronization run.
type LDAPSyncRun struct {
	ID            int64
	TenantID      int64
	ProviderID    int64
	Status        string
	UsersCreated  int
	UsersUpdated  int
	UsersDisabled int
	Error         string
	StartedAt     time.Time
	FinishedAt    *time.Time
}

// LoginResult is returned after a successful OIDC or SAML authentication.
type LoginResult struct {
	TenantID        int64
	ProviderID      int64
	UserID          int64
	MailboxID       *int64
	ExternalSubject string
	Email           string
	Created         bool
}

// Store defines tenant-scoped persistence for SSO providers, identities, and LDAP sync runs.
type Store interface {
	CreateProvider(ctx context.Context, tenantID int64, p Provider) (*Provider, error)
	GetProvider(ctx context.Context, tenantID, providerID int64) (*Provider, error)
	ListProviders(ctx context.Context, tenantID int64) ([]Provider, error)
	UpdateProvider(ctx context.Context, tenantID int64, p Provider) (*Provider, error)
	DeleteProvider(ctx context.Context, tenantID, providerID int64) error
	BindIdentity(ctx context.Context, tenantID, providerID int64, externalSubject string, userID int64, mailboxID *int64) (*Identity, error)
	GetIdentity(ctx context.Context, tenantID, providerID int64, externalSubject string) (*Identity, error)
	RecordLDAPSyncRun(ctx context.Context, tenantID int64, run LDAPSyncRun) (*LDAPSyncRun, error)
	ListLDAPSyncRuns(ctx context.Context, tenantID, providerID int64, limit int) ([]LDAPSyncRun, error)
}

// UserProvisioner resolves, provisions, or disables tenant-scoped users.
type UserProvisioner interface {
	ResolveOrProvisionUser(ctx context.Context, tenantID int64, email, displayName string) (userID int64, mailboxID *int64, created bool, err error)
	DisableUser(ctx context.Context, tenantID, userID int64) error
	// SetAppPasswordOnly enforces that IMAP/SMTP authentication for the user
	// uses app-specific passwords rather than external SSO/LDAP credentials.
	SetAppPasswordOnly(ctx context.Context, tenantID, userID int64, enabled bool) error
}

// ConfigCipher encrypts and decrypts serialized provider configuration payloads.
type ConfigCipher interface {
	Encrypt(plaintext []byte) (string, error)
	Decrypt(ciphertext string) ([]byte, error)
}

// AESGCMCipher implements ConfigCipher using AES-256-GCM.
type AESGCMCipher struct {
	key []byte
}

// NewAESGCMCipher constructs an AES-GCM cipher from a 32-byte key.
func NewAESGCMCipher(key []byte) (*AESGCMCipher, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: aes-256 key must be 32 bytes", ErrInvalidInput)
	}
	cp := make([]byte, 32)
	copy(cp, key)
	return &AESGCMCipher{key: cp}, nil
}

// Encrypt encrypts plaintext and returns a base64-encoded nonce+ciphertext string.
func (c *AESGCMCipher) Encrypt(plaintext []byte) (string, error) {
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt decodes and decrypts a base64-encoded nonce+ciphertext string.
func (c *AESGCMCipher) Decrypt(ciphertext string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ciphertext encoding", ErrInvalidInput)
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, fmt.Errorf("%w: ciphertext too short", ErrInvalidInput)
	}
	nonce, data := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, data, nil)
}

// Options configures a Service instance.
type Options struct {
	Store         Store
	Provisioner   UserProvisioner
	Cipher        ConfigCipher
	OIDCExchanger OIDCExchanger
	SAMLVerifier  SAMLAssertionVerifier
	LDAPClient    LDAPDirectoryClient
	Now           func() time.Time
}

// Service manages tenant-scoped OIDC, SAML 2.0, and LDAP providers.
type Service struct {
	store         Store
	provisioner   UserProvisioner
	cipher        ConfigCipher
	oidcExchanger OIDCExchanger
	samlVerifier  SAMLAssertionVerifier
	ldapClient    LDAPDirectoryClient
	now           func() time.Time

	mu                 sync.Mutex
	oidcStates         map[string]*oidcAuthState
	seenSAMLAssertions map[string]time.Time
}

// NewService constructs a Service after validating required dependencies.
func NewService(opts Options) (*Service, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("%w: store", ErrNilDependency)
	}
	if opts.Provisioner == nil {
		return nil, fmt.Errorf("%w: provisioner", ErrNilDependency)
	}
	if opts.Cipher == nil {
		return nil, fmt.Errorf("%w: cipher", ErrNilDependency)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		store:              opts.Store,
		provisioner:        opts.Provisioner,
		cipher:             opts.Cipher,
		oidcExchanger:      opts.OIDCExchanger,
		samlVerifier:       opts.SAMLVerifier,
		ldapClient:         opts.LDAPClient,
		now:                nowFn,
		oidcStates:         make(map[string]*oidcAuthState),
		seenSAMLAssertions: make(map[string]time.Time),
	}, nil
}

// RegisterProvider encrypts cfg and creates a tenant-scoped SSO/LDAP provider.
func (s *Service) RegisterProvider(ctx context.Context, tenantID int64, name string, protocol Protocol, enabled bool, cfg any) (*Provider, error) {
	if tenantID <= 0 || name == "" {
		return nil, fmt.Errorf("%w: tenant_id and name are required", ErrInvalidInput)
	}
	switch protocol {
	case ProtocolOIDC, ProtocolSAML, ProtocolLDAP:
	default:
		return nil, fmt.Errorf("%w: unsupported protocol %q", ErrInvalidInput, protocol)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal config: %w", ErrInvalidInput, err)
	}
	enc, err := s.cipher.Encrypt(raw)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	return s.store.CreateProvider(ctx, tenantID, Provider{
		TenantID:        tenantID,
		Name:            name,
		Protocol:        protocol,
		Enabled:         enabled,
		ConfigEncrypted: enc,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
}

func (s *Service) requireProvider(ctx context.Context, tenantID, providerID int64, expected Protocol, requireEnabled bool) (*Provider, error) {
	if tenantID <= 0 || providerID <= 0 {
		return nil, fmt.Errorf("%w: tenant_id and provider_id must be positive", ErrInvalidInput)
	}
	p, err := s.store.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrNotFound
	}
	if p.TenantID != tenantID {
		return nil, ErrTenantMismatch
	}
	if p.Protocol != expected {
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrProtocolMismatch, expected, p.Protocol)
	}
	if requireEnabled && !p.Enabled {
		return nil, ErrProviderDisabled
	}
	return p, nil
}

func (s *Service) decryptConfig(p *Provider, dst any) error {
	raw, err := s.cipher.Decrypt(p.ConfigEncrypted)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: decode provider config: %w", ErrInvalidInput, err)
	}
	return nil
}

func (s *Service) resolveOrBindIdentity(ctx context.Context, tenantID, providerID int64, subject, email, displayName string) (*LoginResult, error) {
	if subject == "" {
		return nil, fmt.Errorf("%w: external subject is required", ErrInvalidInput)
	}
	existing, err := s.store.GetIdentity(ctx, tenantID, providerID, subject)
	if err == nil && existing != nil {
		if existing.TenantID != tenantID {
			return nil, ErrTenantMismatch
		}
		return &LoginResult{
			TenantID:        tenantID,
			ProviderID:      providerID,
			UserID:          existing.UserID,
			MailboxID:       existing.MailboxID,
			ExternalSubject: subject,
			Email:           email,
			Created:         false,
		}, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	userID, mailboxID, created, err := s.provisioner.ResolveOrProvisionUser(ctx, tenantID, email, displayName)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.BindIdentity(ctx, tenantID, providerID, subject, userID, mailboxID); err != nil {
		return nil, err
	}
	return &LoginResult{
		TenantID:        tenantID,
		ProviderID:      providerID,
		UserID:          userID,
		MailboxID:       mailboxID,
		ExternalSubject: subject,
		Email:           email,
		Created:         created,
	}, nil
}

func randomBase64URL(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// ListProviders returns all SSO/LDAP providers configured for tenantID.
func (s *Service) ListProviders(ctx context.Context, tenantID int64) ([]Provider, error) {
	if tenantID <= 0 {
		return nil, fmt.Errorf("%w: tenant_id must be positive", ErrInvalidInput)
	}
	return s.store.ListProviders(ctx, tenantID)
}

// UpdateProviderConfig updates a provider's name, enabled flag, and optional configuration payload.
func (s *Service) UpdateProviderConfig(ctx context.Context, tenantID, providerID int64, name string, enabled *bool, cfg any) (*Provider, error) {
	if tenantID <= 0 || providerID <= 0 {
		return nil, fmt.Errorf("%w: tenant_id and provider_id must be positive", ErrInvalidInput)
	}
	cur, err := s.store.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, ErrNotFound
	}
	if name != "" {
		cur.Name = name
	}
	if enabled != nil {
		cur.Enabled = *enabled
	}
	if cfg != nil {
		raw, err := json.Marshal(cfg)
		if err != nil {
			return nil, fmt.Errorf("%w: marshal config: %w", ErrInvalidInput, err)
		}
		enc, err := s.cipher.Encrypt(raw)
		if err != nil {
			return nil, err
		}
		cur.ConfigEncrypted = enc
	}
	cur.UpdatedAt = s.now().UTC()
	return s.store.UpdateProvider(ctx, tenantID, *cur)
}

// DeleteProvider deletes a tenant-scoped SSO/LDAP provider.
func (s *Service) DeleteProvider(ctx context.Context, tenantID, providerID int64) error {
	if tenantID <= 0 || providerID <= 0 {
		return fmt.Errorf("%w: tenant_id and provider_id must be positive", ErrInvalidInput)
	}
	return s.store.DeleteProvider(ctx, tenantID, providerID)
}

// ListLDAPSyncRuns returns recent LDAP sync runs for a tenant's provider.
func (s *Service) ListLDAPSyncRuns(ctx context.Context, tenantID, providerID int64, limit int) ([]LDAPSyncRun, error) {
	if tenantID <= 0 || providerID <= 0 {
		return nil, fmt.Errorf("%w: tenant_id and provider_id must be positive", ErrInvalidInput)
	}
	return s.store.ListLDAPSyncRuns(ctx, tenantID, providerID, limit)
}
