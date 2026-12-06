// Package profile implements unified account profiles, external-only user
// invitations, multi-provider linked accounts, and admin governance policies.
package profile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

// Profile and linked account statuses.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusLocked   = "locked"
	StatusDeleted  = "deleted"
	StatusError    = "error"
	StatusRevoked  = "revoked"

	// DefaultSyncWindowDays is the default initial sync window for linked accounts.
	DefaultSyncWindowDays = 90
)

// Sentinel errors returned by the profile service and stores.
var (
	ErrUnauthorized                  = errors.New("profile: unauthorized principal")
	ErrAdminRequired                 = errors.New("profile: administrator authority required")
	ErrForbiddenCrossProfile         = errors.New("profile: forbidden cross-profile access")
	ErrInvalidInput                  = errors.New("profile: invalid input")
	ErrNotFound                      = errors.New("profile: resource not found")
	ErrConflict                      = errors.New("profile: resource already exists")
	ErrExternalOnlyInviteDisabled    = errors.New("profile: external-only user invitation disabled by policy")
	ErrExternalLinkingDisabled       = errors.New("profile: external account linking disabled by policy")
	ErrDomainExternalLinkingDisabled = errors.New("profile: external account linking disabled for domain")
	ErrProviderNotAllowed            = errors.New("profile: mail provider not allowed by policy")
	ErrCannotUnlinkLocalAccount      = errors.New("profile: cannot unlink local_dovecot account")
	ErrWeakExternalOnlyAuth          = errors.New("profile: external-only user requires password hash with MFA or SSO binding")
)

// AccountProfile represents a unified webmail/client identity across local and
// external mail accounts.
type AccountProfile struct {
	ID                 int64     `json:"id"`
	TenantID           int64     `json:"tenant_id"`
	PrimaryMailboxID   *int64    `json:"primary_mailbox_id,omitempty"`
	EmailIdentifier    string    `json:"email_identifier"`
	DisplayName        string    `json:"display_name,omitempty"`
	IsExternalOnly     bool      `json:"is_external_only"`
	PasswordHash       string    `json:"-"`
	MFAEnabled         bool      `json:"mfa_enabled"`
	MFASecretEncrypted []byte    `json:"-"`
	SSOBound           bool      `json:"sso_bound,omitempty"`
	Status             string    `json:"status"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// LinkedAccount represents a connected local Dovecot or external mail account.
type LinkedAccount struct {
	ID                   int64      `json:"id"`
	TenantID             int64      `json:"tenant_id"`
	AccountProfileID     int64      `json:"account_profile_id"`
	Provider             string     `json:"provider"`
	EmailAddress         string     `json:"email_address"`
	LocalMailboxID       *int64     `json:"local_mailbox_id,omitempty"`
	IMAPHost             string     `json:"imap_host,omitempty"`
	IMAPPort             int        `json:"imap_port,omitempty"`
	SMTPHost             string     `json:"smtp_host,omitempty"`
	SMTPPort             int        `json:"smtp_port,omitempty"`
	CredentialsEncrypted []byte     `json:"-"`
	OAuthAppID           *int64     `json:"oauth_app_id,omitempty"`
	SyncWindowDays       int        `json:"sync_window_days"`
	SyncCursorJSON       []byte     `json:"sync_cursor_json,omitempty"`
	AIConsentGranted     bool       `json:"ai_consent_granted"`
	AdminDisabled        bool       `json:"admin_disabled"`
	Status               string     `json:"status"`
	LastSyncAt           *time.Time `json:"last_sync_at,omitempty"`
	LastError            string     `json:"last_error,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// AdminLinkedAccountSummary exposes strictly metadata for administrator
// governance. It never includes email content, passwords, or encrypted credentials.
type AdminLinkedAccountSummary struct {
	ID               int64      `json:"id"`
	TenantID         int64      `json:"tenant_id"`
	AccountProfileID int64      `json:"account_profile_id"`
	UserEmail        string     `json:"user_email"`
	PrimaryMailboxID *int64     `json:"primary_mailbox_id,omitempty"`
	Provider         string     `json:"provider"`
	EmailAddress     string     `json:"email_address"`
	Status           string     `json:"status"`
	AdminDisabled    bool       `json:"admin_disabled"`
	AIConsentGranted bool       `json:"ai_consent_granted"`
	LastSyncAt       *time.Time `json:"last_sync_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// GovernancePolicy controls external account linking, external-only user
// invitations, allowed providers, and the tenant-wide cloud AI master switch.
type GovernancePolicy struct {
	GlobalExternalLinkingDisabled bool     `json:"global_external_linking_disabled"`
	DisabledDomains               []string `json:"disabled_domains,omitempty"`
	AllowedProviders              []string `json:"allowed_providers,omitempty"`
	AllowExternalOnlyInvite       bool     `json:"allow_external_only_invite"`
	CloudAIEnabled                bool     `json:"cloud_ai_enabled"`
}

// DefaultGovernancePolicy returns the default governance policy permitting
// external linking for standard external providers, admin-invited external-only
// users, and cloud AI (still gated per-account by user AI consent).
func DefaultGovernancePolicy() GovernancePolicy {
	return GovernancePolicy{
		GlobalExternalLinkingDisabled: false,
		DisabledDomains:               nil,
		AllowedProviders: []string{
			provider.ProviderKindGmail,
			provider.ProviderKindMSGraph,
			provider.ProviderKindGenericIMAPSMTP,
		},
		AllowExternalOnlyInvite: true,
		CloudAIEnabled:          true,
	}
}

// IsDomainDisabled reports whether external linking is disabled for domain.
func (p GovernancePolicy) IsDomainDisabled(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return false
	}
	for _, disabled := range p.DisabledDomains {
		if strings.ToLower(strings.TrimSpace(disabled)) == d {
			return true
		}
	}
	return false
}

// IsProviderAllowed reports whether the external mail provider is on the whitelist.
func (p GovernancePolicy) IsProviderAllowed(prov string) bool {
	target := strings.TrimSpace(prov)
	if target == "" {
		return false
	}
	for _, allowed := range p.AllowedProviders {
		if strings.TrimSpace(allowed) == target {
			return true
		}
	}
	return false
}

// EnsureMailboxProfileInput describes a local mailbox to map 1:1 to a profile.
type EnsureMailboxProfileInput struct {
	MailboxID    int64
	EmailAddress string
	DisplayName  string
	PasswordHash string
	Status       string
}

// InviteExternalOnlyUserInput describes an admin-initiated invitation for an
// external-only user (O-22).
type InviteExternalOnlyUserInput struct {
	EmailIdentifier    string
	DisplayName        string
	PasswordHash       string
	MFAEnabled         bool
	MFASecretEncrypted []byte
	SSOBound           bool
	InitialProvider    string
}

// LinkExternalAccountInput describes a user request to link an external mailbox.
type LinkExternalAccountInput struct {
	AccountProfileID     int64
	Provider             string
	EmailAddress         string
	IMAPHost             string
	IMAPPort             int
	SMTPHost             string
	SMTPPort             int
	CredentialsEncrypted []byte
	OAuthAppID           *int64
	SyncWindowDays       int
}

// AdminListFilter filters admin metadata queries for linked accounts.
type AdminListFilter struct {
	AccountProfileID int64
	Provider         string
	Status           string
	Limit            int
	Offset           int
}

// Store defines persistence operations for account profiles and linked accounts.
type Store interface {
	EnsureProfileForMailbox(ctx context.Context, tenantID int64, in EnsureMailboxProfileInput) (*AccountProfile, *LinkedAccount, error)
	CreateExternalOnlyProfile(ctx context.Context, tenantID int64, in InviteExternalOnlyUserInput) (*AccountProfile, error)
	GetProfile(ctx context.Context, tenantID, profileID int64) (*AccountProfile, error)
	CreateLinkedAccount(ctx context.Context, tenantID, profileID int64, in LinkExternalAccountInput) (*LinkedAccount, error)
	GetLinkedAccount(ctx context.Context, tenantID, profileID, linkedAccountID int64) (*LinkedAccount, error)
	ListLinkedAccountsForProfile(ctx context.Context, tenantID, profileID int64) ([]LinkedAccount, error)
	DeleteLinkedAccount(ctx context.Context, tenantID, profileID, linkedAccountID int64) error
	SetAIConsent(ctx context.Context, tenantID, profileID, linkedAccountID int64, granted bool) error
	AdminListLinkedAccounts(ctx context.Context, tenantID int64, filter AdminListFilter) ([]AdminLinkedAccountSummary, error)
	AdminSetAccountDisabled(ctx context.Context, tenantID, linkedAccountID int64, disabled bool) error
	AdminForceUnbind(ctx context.Context, tenantID, linkedAccountID int64) error
}

// Service implements profile lifecycle, external-only user invitations,
// cross-profile isolation, and external mailbox governance.
type Service struct {
	store    Store
	policyMu sync.RWMutex
	policy   GovernancePolicy
}

// NewService constructs a profile Service with the given Store and initial policy.
func NewService(store Store, initialPolicy *GovernancePolicy) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: store must not be nil", ErrInvalidInput)
	}
	pol := DefaultGovernancePolicy()
	if initialPolicy != nil {
		pol = clonePolicy(*initialPolicy)
	}
	return &Service{
		store:  store,
		policy: pol,
	}, nil
}

// GetGovernancePolicy returns a copy of the active governance policy.
func (s *Service) GetGovernancePolicy() GovernancePolicy {
	s.policyMu.RLock()
	defer s.policyMu.RUnlock()
	return clonePolicy(s.policy)
}

// SetGovernancePolicy updates the governance policy. Admin authority is required.
func (s *Service) SetGovernancePolicy(p principal.Principal, policy GovernancePolicy) error {
	if err := requireTenant(p); err != nil {
		return err
	}
	if !isAdmin(p) {
		return ErrAdminRequired
	}
	s.policyMu.Lock()
	s.policy = clonePolicy(policy)
	s.policyMu.Unlock()
	return nil
}

// EnsureProfileForMailbox ensures a 1:1 AccountProfile and local_dovecot
// LinkedAccount exist for a local mailbox.
func (s *Service) EnsureProfileForMailbox(ctx context.Context, p principal.Principal, in EnsureMailboxProfileInput) (*AccountProfile, *LinkedAccount, error) {
	if err := requireTenant(p); err != nil {
		return nil, nil, err
	}
	if in.MailboxID <= 0 {
		return nil, nil, fmt.Errorf("%w: mailbox_id must be positive", ErrInvalidInput)
	}
	email := strings.TrimSpace(in.EmailAddress)
	if _, ok := extractEmailDomain(email); !ok {
		return nil, nil, fmt.Errorf("%w: invalid email_address", ErrInvalidInput)
	}
	in.EmailAddress = email
	if in.Status == "" {
		in.Status = StatusActive
	}
	return s.store.EnsureProfileForMailbox(ctx, p.TenantID, in)
}

// InviteExternalOnlyUser creates an external-only AccountProfile (O-22).
// Only administrators may call this method; self-registration is intentionally absent.
func (s *Service) InviteExternalOnlyUser(ctx context.Context, p principal.Principal, in InviteExternalOnlyUserInput) (*AccountProfile, error) {
	if err := requireTenant(p); err != nil {
		return nil, err
	}
	if !isAdmin(p) {
		return nil, ErrAdminRequired
	}
	email := strings.TrimSpace(in.EmailIdentifier)
	domain, ok := extractEmailDomain(email)
	if !ok {
		return nil, fmt.Errorf("%w: invalid email_identifier", ErrInvalidInput)
	}
	in.EmailIdentifier = email

	hasPassword := strings.TrimSpace(in.PasswordHash) != ""
	hasMFA := in.MFAEnabled && len(in.MFASecretEncrypted) > 0
	if !in.SSOBound && (!hasPassword || !hasMFA) {
		return nil, ErrWeakExternalOnlyAuth
	}

	pol := s.GetGovernancePolicy()
	if !pol.AllowExternalOnlyInvite {
		return nil, ErrExternalOnlyInviteDisabled
	}
	if pol.GlobalExternalLinkingDisabled {
		return nil, ErrExternalLinkingDisabled
	}
	if pol.IsDomainDisabled(domain) {
		return nil, ErrDomainExternalLinkingDisabled
	}
	if prov := strings.TrimSpace(in.InitialProvider); prov != "" {
		if !isExternalProvider(prov) || !pol.IsProviderAllowed(prov) {
			return nil, ErrProviderNotAllowed
		}
	}

	return s.store.CreateExternalOnlyProfile(ctx, p.TenantID, in)
}

// LinkExternalAccount links an external mail account to the caller's profile.
func (s *Service) LinkExternalAccount(ctx context.Context, p principal.Principal, in LinkExternalAccountInput) (*LinkedAccount, error) {
	profileID, err := requireOwnProfile(p, in.AccountProfileID)
	if err != nil {
		return nil, err
	}
	prov := strings.TrimSpace(in.Provider)
	if !isExternalProvider(prov) {
		return nil, fmt.Errorf("%w: unsupported external provider %q", ErrInvalidInput, in.Provider)
	}
	email := strings.TrimSpace(in.EmailAddress)
	domain, ok := extractEmailDomain(email)
	if !ok {
		return nil, fmt.Errorf("%w: invalid email_address", ErrInvalidInput)
	}
	in.Provider = prov
	in.EmailAddress = email
	in.AccountProfileID = profileID
	if in.SyncWindowDays <= 0 {
		in.SyncWindowDays = DefaultSyncWindowDays
	}

	pol := s.GetGovernancePolicy()
	if pol.GlobalExternalLinkingDisabled {
		return nil, ErrExternalLinkingDisabled
	}
	if pol.IsDomainDisabled(domain) {
		return nil, ErrDomainExternalLinkingDisabled
	}
	if !pol.IsProviderAllowed(prov) {
		return nil, ErrProviderNotAllowed
	}

	return s.store.CreateLinkedAccount(ctx, p.TenantID, profileID, in)
}

// UnlinkAccount removes an external linked account owned by the caller's profile.
func (s *Service) UnlinkAccount(ctx context.Context, p principal.Principal, profileID, linkedAccountID int64) error {
	ownProfileID, err := requireOwnProfile(p, profileID)
	if err != nil {
		return err
	}
	if linkedAccountID <= 0 {
		return fmt.Errorf("%w: linked_account_id must be positive", ErrInvalidInput)
	}
	acct, err := s.store.GetLinkedAccount(ctx, p.TenantID, ownProfileID, linkedAccountID)
	if err != nil {
		return err
	}
	if acct.Provider == provider.ProviderKindLocalDovecot {
		return ErrCannotUnlinkLocalAccount
	}
	return s.store.DeleteLinkedAccount(ctx, p.TenantID, ownProfileID, linkedAccountID)
}

// ListLinkedAccountsForProfile lists all linked accounts belonging to the caller's profile.
func (s *Service) ListLinkedAccountsForProfile(ctx context.Context, p principal.Principal, profileID int64) ([]LinkedAccount, error) {
	ownProfileID, err := requireOwnProfile(p, profileID)
	if err != nil {
		return nil, err
	}
	return s.store.ListLinkedAccountsForProfile(ctx, p.TenantID, ownProfileID)
}

// SetAIConsent updates the user's per-account AI consent flag.
func (s *Service) SetAIConsent(ctx context.Context, p principal.Principal, profileID, linkedAccountID int64, granted bool) error {
	ownProfileID, err := requireOwnProfile(p, profileID)
	if err != nil {
		return err
	}
	if linkedAccountID <= 0 {
		return fmt.Errorf("%w: linked_account_id must be positive", ErrInvalidInput)
	}
	return s.store.SetAIConsent(ctx, p.TenantID, ownProfileID, linkedAccountID, granted)
}

// CheckAIAllowed verifies that AI operations (summary, search, MCP) are allowed
// for the linked account: both user ai_consent_granted and the admin cloud AI
// master switch must be true, and the account must be active and not admin-disabled.
func (s *Service) CheckAIAllowed(ctx context.Context, p principal.Principal, profileID, linkedAccountID int64) (bool, error) {
	ownProfileID, err := requireOwnProfile(p, profileID)
	if err != nil {
		return false, err
	}
	if linkedAccountID <= 0 {
		return false, fmt.Errorf("%w: linked_account_id must be positive", ErrInvalidInput)
	}
	acct, err := s.store.GetLinkedAccount(ctx, p.TenantID, ownProfileID, linkedAccountID)
	if err != nil {
		return false, err
	}
	pol := s.GetGovernancePolicy()
	if !pol.CloudAIEnabled {
		return false, nil
	}
	if acct.AdminDisabled || acct.Status != StatusActive {
		return false, nil
	}
	return acct.AIConsentGranted, nil
}

// AdminListLinkedAccounts returns linked-account metadata for governance (O-23).
// It never returns email content or encrypted credentials.
func (s *Service) AdminListLinkedAccounts(ctx context.Context, p principal.Principal, filter AdminListFilter) ([]AdminLinkedAccountSummary, error) {
	if err := requireTenant(p); err != nil {
		return nil, err
	}
	if !isAdmin(p) {
		return nil, ErrAdminRequired
	}
	return s.store.AdminListLinkedAccounts(ctx, p.TenantID, filter)
}

// AdminSetAccountDisabled enables or disables a linked account as an administrator.
func (s *Service) AdminSetAccountDisabled(ctx context.Context, p principal.Principal, linkedAccountID int64, disabled bool) error {
	if err := requireTenant(p); err != nil {
		return err
	}
	if !isAdmin(p) {
		return ErrAdminRequired
	}
	if linkedAccountID <= 0 {
		return fmt.Errorf("%w: linked_account_id must be positive", ErrInvalidInput)
	}
	return s.store.AdminSetAccountDisabled(ctx, p.TenantID, linkedAccountID, disabled)
}

// AdminForceUnbind forcibly unbinds an external linked account as an administrator.
func (s *Service) AdminForceUnbind(ctx context.Context, p principal.Principal, linkedAccountID int64) error {
	if err := requireTenant(p); err != nil {
		return err
	}
	if !isAdmin(p) {
		return ErrAdminRequired
	}
	if linkedAccountID <= 0 {
		return fmt.Errorf("%w: linked_account_id must be positive", ErrInvalidInput)
	}
	return s.store.AdminForceUnbind(ctx, p.TenantID, linkedAccountID)
}

func requireTenant(p principal.Principal) error {
	if p.TenantID <= 0 {
		return ErrUnauthorized
	}
	return nil
}

func requireOwnProfile(p principal.Principal, requestedProfileID int64) (int64, error) {
	if err := requireTenant(p); err != nil {
		return 0, err
	}
	if p.AccountProfileID <= 0 {
		return 0, ErrForbiddenCrossProfile
	}
	if requestedProfileID > 0 && requestedProfileID != p.AccountProfileID {
		return 0, ErrForbiddenCrossProfile
	}
	return p.AccountProfileID, nil
}

func isAdmin(p principal.Principal) bool {
	if p.TenantID <= 0 {
		return false
	}
	return p.SubType == principal.SubTypeAdmin ||
		p.IsSuperAdmin ||
		p.Role == principal.RolePlatformAdmin ||
		p.HasScope("platform:*")
}

func isExternalProvider(prov string) bool {
	switch prov {
	case provider.ProviderKindGmail, provider.ProviderKindMSGraph, provider.ProviderKindGenericIMAPSMTP:
		return true
	default:
		return false
	}
}

func extractEmailDomain(email string) (string, bool) {
	at := strings.LastIndex(email, "@")
	if at <= 0 || at >= len(email)-1 {
		return "", false
	}
	domain := strings.ToLower(strings.TrimSpace(email[at+1:]))
	if domain == "" || strings.ContainsAny(domain, " \t\r\n") {
		return "", false
	}
	return domain, true
}

func clonePolicy(p GovernancePolicy) GovernancePolicy {
	return GovernancePolicy{
		GlobalExternalLinkingDisabled: p.GlobalExternalLinkingDisabled,
		DisabledDomains:               slices.Clone(p.DisabledDomains),
		AllowedProviders:              slices.Clone(p.AllowedProviders),
		AllowExternalOnlyInvite:       p.AllowExternalOnlyInvite,
		CloudAIEnabled:                p.CloudAIEnabled,
	}
}

// MemoryStore is a thread-safe in-memory Store implementation for unit tests.
type MemoryStore struct {
	mu           sync.RWMutex
	nextProfID   int64
	nextLinkedID int64
	profiles     map[int64]*AccountProfile
	linked       map[int64]*LinkedAccount
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore constructs an initialized in-memory Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		nextProfID:   1,
		nextLinkedID: 1,
		profiles:     make(map[int64]*AccountProfile),
		linked:       make(map[int64]*LinkedAccount),
	}
}

// EnsureProfileForMailbox ensures an AccountProfile and local_dovecot LinkedAccount exist for a local mailbox.
func (m *MemoryStore) EnsureProfileForMailbox(_ context.Context, tenantID int64, in EnsureMailboxProfileInput) (*AccountProfile, *LinkedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	var existingProf *AccountProfile
	for _, prof := range m.profiles {
		if prof.TenantID == tenantID && prof.PrimaryMailboxID != nil && *prof.PrimaryMailboxID == in.MailboxID {
			existingProf = prof
			break
		}
	}
	if existingProf == nil {
		for _, prof := range m.profiles {
			if prof.TenantID == tenantID && strings.EqualFold(prof.EmailIdentifier, in.EmailAddress) {
				return nil, nil, ErrConflict
			}
		}
		mbID := in.MailboxID
		existingProf = &AccountProfile{
			ID:               m.nextProfID,
			TenantID:         tenantID,
			PrimaryMailboxID: &mbID,
			EmailIdentifier:  in.EmailAddress,
			DisplayName:      in.DisplayName,
			IsExternalOnly:   false,
			PasswordHash:     in.PasswordHash,
			Status:           in.Status,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		m.nextProfID++
		m.profiles[existingProf.ID] = existingProf
	}

	var existingLinked *LinkedAccount
	for _, acct := range m.linked {
		if acct.TenantID == tenantID &&
			acct.AccountProfileID == existingProf.ID &&
			acct.Provider == provider.ProviderKindLocalDovecot &&
			acct.LocalMailboxID != nil && *acct.LocalMailboxID == in.MailboxID {
			existingLinked = acct
			break
		}
	}
	if existingLinked == nil {
		mbID := in.MailboxID
		linkedStatus := StatusActive
		if existingProf.Status != StatusActive {
			linkedStatus = StatusDisabled
		}
		existingLinked = &LinkedAccount{
			ID:               m.nextLinkedID,
			TenantID:         tenantID,
			AccountProfileID: existingProf.ID,
			Provider:         provider.ProviderKindLocalDovecot,
			EmailAddress:     existingProf.EmailIdentifier,
			LocalMailboxID:   &mbID,
			SyncWindowDays:   DefaultSyncWindowDays,
			Status:           linkedStatus,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		m.nextLinkedID++
		m.linked[existingLinked.ID] = existingLinked
	}

	return cloneProfile(existingProf), cloneLinked(existingLinked), nil
}

// CreateExternalOnlyProfile creates an AccountProfile for an external-only user without a local mailbox.
func (m *MemoryStore) CreateExternalOnlyProfile(_ context.Context, tenantID int64, in InviteExternalOnlyUserInput) (*AccountProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, prof := range m.profiles {
		if prof.TenantID == tenantID && strings.EqualFold(prof.EmailIdentifier, in.EmailIdentifier) {
			return nil, ErrConflict
		}
	}
	now := time.Now().UTC()
	prof := &AccountProfile{
		ID:                 m.nextProfID,
		TenantID:           tenantID,
		EmailIdentifier:    in.EmailIdentifier,
		DisplayName:        in.DisplayName,
		IsExternalOnly:     true,
		PasswordHash:       in.PasswordHash,
		MFAEnabled:         in.MFAEnabled,
		MFASecretEncrypted: slices.Clone(in.MFASecretEncrypted),
		SSOBound:           in.SSOBound,
		Status:             StatusActive,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	m.nextProfID++
	m.profiles[prof.ID] = prof
	return cloneProfile(prof), nil
}

// GetProfile retrieves an AccountProfile by ID within the tenant.
func (m *MemoryStore) GetProfile(_ context.Context, tenantID, profileID int64) (*AccountProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prof, ok := m.profiles[profileID]
	if !ok || prof.TenantID != tenantID {
		return nil, ErrNotFound
	}
	return cloneProfile(prof), nil
}

// CreateLinkedAccount persists a new external LinkedAccount under the given profile.
func (m *MemoryStore) CreateLinkedAccount(_ context.Context, tenantID, profileID int64, in LinkExternalAccountInput) (*LinkedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prof, ok := m.profiles[profileID]
	if !ok || prof.TenantID != tenantID {
		return nil, ErrNotFound
	}
	now := time.Now().UTC()
	acct := &LinkedAccount{
		ID:                   m.nextLinkedID,
		TenantID:             tenantID,
		AccountProfileID:     profileID,
		Provider:             in.Provider,
		EmailAddress:         in.EmailAddress,
		IMAPHost:             in.IMAPHost,
		IMAPPort:             in.IMAPPort,
		SMTPHost:             in.SMTPHost,
		SMTPPort:             in.SMTPPort,
		CredentialsEncrypted: slices.Clone(in.CredentialsEncrypted),
		OAuthAppID:           cloneInt64Ptr(in.OAuthAppID),
		SyncWindowDays:       in.SyncWindowDays,
		Status:               StatusActive,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	m.nextLinkedID++
	m.linked[acct.ID] = acct
	return cloneLinked(acct), nil
}

// GetLinkedAccount retrieves a LinkedAccount belonging to profileID within the tenant.
func (m *MemoryStore) GetLinkedAccount(_ context.Context, tenantID, profileID, linkedAccountID int64) (*LinkedAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	acct, ok := m.linked[linkedAccountID]
	if !ok || acct.TenantID != tenantID || acct.AccountProfileID != profileID {
		return nil, ErrNotFound
	}
	return cloneLinked(acct), nil
}

// ListLinkedAccountsForProfile returns all linked accounts owned by profileID ordered by ID.
func (m *MemoryStore) ListLinkedAccountsForProfile(_ context.Context, tenantID, profileID int64) ([]LinkedAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []LinkedAccount
	for _, acct := range m.linked {
		if acct.TenantID == tenantID && acct.AccountProfileID == profileID {
			out = append(out, *cloneLinked(acct))
		}
	}
	slices.SortFunc(out, func(a, b LinkedAccount) int {
		return int(a.ID - b.ID)
	})
	return out, nil
}

// DeleteLinkedAccount removes a linked account belonging to profileID.
func (m *MemoryStore) DeleteLinkedAccount(_ context.Context, tenantID, profileID, linkedAccountID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.linked[linkedAccountID]
	if !ok || acct.TenantID != tenantID || acct.AccountProfileID != profileID {
		return ErrNotFound
	}
	delete(m.linked, linkedAccountID)
	return nil
}

// SetAIConsent updates the AI consent flag on a linked account.
func (m *MemoryStore) SetAIConsent(_ context.Context, tenantID, profileID, linkedAccountID int64, granted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.linked[linkedAccountID]
	if !ok || acct.TenantID != tenantID || acct.AccountProfileID != profileID {
		return ErrNotFound
	}
	acct.AIConsentGranted = granted
	acct.UpdatedAt = time.Now().UTC()
	return nil
}

// AdminListLinkedAccounts lists linked accounts across the tenant matching filter.
func (m *MemoryStore) AdminListLinkedAccounts(_ context.Context, tenantID int64, filter AdminListFilter) ([]AdminLinkedAccountSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []AdminLinkedAccountSummary
	for _, acct := range m.linked {
		if acct.TenantID != tenantID {
			continue
		}
		if filter.AccountProfileID > 0 && acct.AccountProfileID != filter.AccountProfileID {
			continue
		}
		if filter.Provider != "" && acct.Provider != filter.Provider {
			continue
		}
		if filter.Status != "" && acct.Status != filter.Status {
			continue
		}
		var userEmail string
		var primaryMailboxID *int64
		if prof, ok := m.profiles[acct.AccountProfileID]; ok {
			userEmail = prof.EmailIdentifier
			primaryMailboxID = cloneInt64Ptr(prof.PrimaryMailboxID)
		}
		out = append(out, AdminLinkedAccountSummary{
			ID:               acct.ID,
			TenantID:         acct.TenantID,
			AccountProfileID: acct.AccountProfileID,
			UserEmail:        userEmail,
			PrimaryMailboxID: primaryMailboxID,
			Provider:         acct.Provider,
			EmailAddress:     acct.EmailAddress,
			Status:           acct.Status,
			AdminDisabled:    acct.AdminDisabled,
			AIConsentGranted: acct.AIConsentGranted,
			LastSyncAt:       cloneTimePtr(acct.LastSyncAt),
			CreatedAt:        acct.CreatedAt,
			UpdatedAt:        acct.UpdatedAt,
		})
	}
	slices.SortFunc(out, func(a, b AdminLinkedAccountSummary) int {
		return int(a.ID - b.ID)
	})
	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return nil, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && filter.Limit < len(out) {
		out = out[:filter.Limit]
	}
	return out, nil
}

// AdminSetAccountDisabled enables or disables a linked account as an administrator.
func (m *MemoryStore) AdminSetAccountDisabled(_ context.Context, tenantID, linkedAccountID int64, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.linked[linkedAccountID]
	if !ok || acct.TenantID != tenantID {
		return ErrNotFound
	}
	acct.AdminDisabled = disabled
	if disabled {
		acct.Status = StatusDisabled
	} else {
		acct.Status = StatusActive
	}
	acct.UpdatedAt = time.Now().UTC()
	return nil
}

// AdminForceUnbind forcefully removes a non-local linked account as an administrator.
func (m *MemoryStore) AdminForceUnbind(_ context.Context, tenantID, linkedAccountID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.linked[linkedAccountID]
	if !ok || acct.TenantID != tenantID {
		return ErrNotFound
	}
	if acct.Provider == provider.ProviderKindLocalDovecot {
		return ErrCannotUnlinkLocalAccount
	}
	delete(m.linked, linkedAccountID)
	return nil
}

func cloneProfile(p *AccountProfile) *AccountProfile {
	if p == nil {
		return nil
	}
	cp := *p
	cp.PrimaryMailboxID = cloneInt64Ptr(p.PrimaryMailboxID)
	cp.MFASecretEncrypted = slices.Clone(p.MFASecretEncrypted)
	return &cp
}

func cloneLinked(a *LinkedAccount) *LinkedAccount {
	if a == nil {
		return nil
	}
	cp := *a
	cp.LocalMailboxID = cloneInt64Ptr(a.LocalMailboxID)
	cp.OAuthAppID = cloneInt64Ptr(a.OAuthAppID)
	cp.CredentialsEncrypted = slices.Clone(a.CredentialsEncrypted)
	cp.SyncCursorJSON = slices.Clone(a.SyncCursorJSON)
	cp.LastSyncAt = cloneTimePtr(a.LastSyncAt)
	return &cp
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}
