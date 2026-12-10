// Package admin implements the v2 provisioning administration application service
// for platform and tenant lifecycle, domain onboarding, mailbox/alias CRUD, and
// HR/IdP bulk directory synchronization.
package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/platform/principal"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// Required Open API scopes for provisioning admin endpoints.
const (
	ScopeTenantsRead    = "tenants:read"
	ScopeTenantsWrite   = "tenants:write"
	ScopeDomainsRead    = "domains:read"
	ScopeDomainsWrite   = "domains:write"
	ScopeMailboxesRead  = "mailboxes:read"
	ScopeMailboxesWrite = "mailboxes:write"
	ScopeAliasesRead    = "aliases:read"
	ScopeAliasesWrite   = "aliases:write"
	ScopeDirectorySync  = "directory:sync"
)

// Provisioning admin sentinel errors.
var (
	ErrNilStore                 = errors.New("provisioning/admin: store must not be nil")
	ErrInvalidInput             = errors.New("provisioning/admin: invalid input")
	ErrNotFound                 = errors.New("provisioning/admin: not found")
	ErrConflict                 = errors.New("provisioning/admin: conflict")
	ErrETagMismatch             = errors.New("provisioning/admin: etag mismatch")
	ErrForbidden                = errors.New("provisioning/admin: forbidden")
	ErrForbiddenScope           = errors.New("provisioning/admin: missing required scope")
	ErrDNSVerifierNotConfigured = errors.New("provisioning/admin: dns verifier is not configured")
)

// TenantStatus represents the lifecycle state of a tenant.
type TenantStatus string

// Tenant lifecycle statuses.
const (
	TenantStatusPending   TenantStatus = "pending"
	TenantStatusActive    TenantStatus = "active"
	TenantStatusSuspended TenantStatus = "suspended"
	TenantStatusClosed    TenantStatus = "closed"
)

// DomainStatus represents the verification/operational state of a domain.
type DomainStatus string

// Domain verification statuses.
const (
	DomainStatusPendingDNS DomainStatus = "pending_dns"
	DomainStatusActive     DomainStatus = "active"
	DomainStatusFailed     DomainStatus = "failed"
	DomainStatusDisabled   DomainStatus = "disabled"
)

// MailboxStatus represents the operational state of a mailbox.
type MailboxStatus string

// Mailbox operational statuses.
const (
	MailboxStatusActive   MailboxStatus = "active"
	MailboxStatusDisabled MailboxStatus = "disabled"
	MailboxStatusLocked   MailboxStatus = "locked"
	MailboxStatusDeleted  MailboxStatus = "deleted"
)

// AliasKind represents the routing type of an alias.
type AliasKind string

// Alias routing kinds.
const (
	AliasKindAlias    AliasKind = "alias"
	AliasKindCatchall AliasKind = "catchall"
	AliasKindForward  AliasKind = "forward"
)

// PageRequest configures cursor-based pagination.
type PageRequest struct {
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// PageInfo describes pagination state for a list response.
type PageInfo struct {
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// Tenant represents an administrative view of a tenant.
type Tenant struct {
	ID         int64        `json:"id"`
	BrandID    int64        `json:"brand_id"`
	Name       string       `json:"name"`
	Slug       string       `json:"slug"`
	Status     TenantStatus `json:"status"`
	QuotaBytes int64        `json:"quota_bytes"`
	Version    int64        `json:"version"`
	ETag       string       `json:"etag"`
	CreatedAt  time.Time    `json:"created_at"`
	UpdatedAt  time.Time    `json:"updated_at"`
}

// Domain represents a tenant domain and its DNS verification state.
type Domain struct {
	ID                int64        `json:"id"`
	TenantID          int64        `json:"tenant_id"`
	FQDN              string       `json:"fqdn"`
	Mode              string       `json:"mode"`
	Status            DomainStatus `json:"status"`
	DNSProvider       string       `json:"dns_provider,omitempty"`
	VerificationToken string       `json:"verification_token,omitempty"`
	VerifiedAt        *time.Time   `json:"verified_at,omitempty"`
	Version           int64        `json:"version"`
	ETag              string       `json:"etag"`
	CreatedAt         time.Time    `json:"created_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
}

// Mailbox represents a provisioned mailbox.
type Mailbox struct {
	ID          int64         `json:"id"`
	TenantID    int64         `json:"tenant_id"`
	DomainID    int64         `json:"domain_id"`
	LocalPart   string        `json:"local_part"`
	Address     string        `json:"address"`
	DisplayName string        `json:"display_name,omitempty"`
	QuotaBytes  int64         `json:"quota_bytes"`
	Status      MailboxStatus `json:"status"`
	SendEnabled bool          `json:"send_enabled"`
	Version     int64         `json:"version"`
	ETag        string        `json:"etag"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

// Alias represents a mailbox alias, catch-all, or forwarder.
type Alias struct {
	ID           int64     `json:"id"`
	TenantID     int64     `json:"tenant_id"`
	DomainID     int64     `json:"domain_id"`
	LocalPart    string    `json:"local_part"`
	Target       string    `json:"target"`
	Kind         AliasKind `json:"kind"`
	Active       bool      `json:"active"`
	SenderLogins []string  `json:"sender_logins,omitempty"`
	Version      int64     `json:"version"`
	ETag         string    `json:"etag"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// CreateTenantInput holds parameters for creating a tenant.
type CreateTenantInput struct {
	BrandID    int64  `json:"brand_id"`
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	QuotaBytes int64  `json:"quota_bytes"`
}

// ListTenantsResult holds a page of tenants.
type ListTenantsResult struct {
	Items []Tenant `json:"items"`
	Page  PageInfo `json:"page"`
}

// UpdateTenantQuotaInput holds parameters for updating a tenant's quota.
type UpdateTenantQuotaInput struct {
	TenantID   int64  `json:"tenant_id"`
	QuotaBytes int64  `json:"quota_bytes"`
	ETag       string `json:"etag,omitempty"`
}

// TenantStateChangeInput holds parameters for suspending or resuming a tenant.
type TenantStateChangeInput struct {
	TenantID int64  `json:"tenant_id"`
	ETag     string `json:"etag,omitempty"`
}

// CreateDomainInput holds parameters for onboarding a domain.
type CreateDomainInput struct {
	TenantID          int64  `json:"tenant_id"`
	FQDN              string `json:"fqdn"`
	Mode              string `json:"mode"`
	DNSProvider       string `json:"dns_provider,omitempty"`
	VerificationToken string `json:"verification_token,omitempty"`
}

// ListDomainsResult holds a page of domains.
type ListDomainsResult struct {
	Items []Domain `json:"items"`
	Page  PageInfo `json:"page"`
}

// VerifyDomainInput holds parameters for verifying domain DNS status.
type VerifyDomainInput struct {
	TenantID int64  `json:"tenant_id"`
	DomainID int64  `json:"domain_id"`
	ETag     string `json:"etag,omitempty"`
}

// CreateMailboxInput holds parameters for creating a mailbox.
type CreateMailboxInput struct {
	TenantID    int64  `json:"tenant_id"`
	DomainID    int64  `json:"domain_id"`
	LocalPart   string `json:"local_part"`
	DisplayName string `json:"display_name,omitempty"`
	QuotaBytes  int64  `json:"quota_bytes"`
	SendEnabled bool   `json:"send_enabled"`
}

// ListMailboxesResult holds a page of mailboxes.
type ListMailboxesResult struct {
	Items []Mailbox `json:"items"`
	Page  PageInfo  `json:"page"`
}

// UpdateMailboxInput holds parameters for updating a mailbox with optimistic concurrency.
type UpdateMailboxInput struct {
	TenantID    int64          `json:"tenant_id"`
	MailboxID   int64          `json:"mailbox_id"`
	DisplayName *string        `json:"display_name,omitempty"`
	QuotaBytes  *int64         `json:"quota_bytes,omitempty"`
	Status      *MailboxStatus `json:"status,omitempty"`
	SendEnabled *bool          `json:"send_enabled,omitempty"`
	ETag        string         `json:"etag,omitempty"`
}

// CreateAliasInput holds parameters for creating an alias.
type CreateAliasInput struct {
	TenantID     int64     `json:"tenant_id"`
	DomainID     int64     `json:"domain_id"`
	LocalPart    string    `json:"local_part"`
	Target       string    `json:"target"`
	Kind         AliasKind `json:"kind"`
	Active       bool      `json:"active"`
	SenderLogins []string  `json:"sender_logins,omitempty"`
}

// ListAliasesResult holds a page of aliases.
type ListAliasesResult struct {
	Items []Alias  `json:"items"`
	Page  PageInfo `json:"page"`
}

// DirectoryEntry describes one user record from an HR/IdP directory sync.
type DirectoryEntry struct {
	LocalPart   string `json:"local_part"`
	DisplayName string `json:"display_name,omitempty"`
	QuotaBytes  int64  `json:"quota_bytes"`
	Active      bool   `json:"active"`
}

// SyncDirectoryInput holds parameters for bulk HR/IdP directory synchronization.
type SyncDirectoryInput struct {
	TenantID       int64            `json:"tenant_id"`
	DomainID       int64            `json:"domain_id"`
	Entries        []DirectoryEntry `json:"entries"`
	DisableMissing bool             `json:"disable_missing"`
}

// SyncDirectoryResult summarizes changes applied by SyncDirectory.
type SyncDirectoryResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Disabled  int `json:"disabled"`
	Unchanged int `json:"unchanged"`
}

// DNSVerifier checks whether a domain's verification token is published in DNS.
type DNSVerifier interface {
	VerifyDomainDNS(ctx context.Context, fqdn, token string) (bool, error)
}

// Store defines the persistence contract for provisioning administration.
type Store interface {
	CreateTenant(ctx context.Context, t Tenant) (Tenant, error)
	GetTenant(ctx context.Context, tenantID int64) (Tenant, error)
	ListTenants(ctx context.Context, afterID int64, limit int) ([]Tenant, error)
	UpdateTenant(ctx context.Context, t Tenant, expectedETag string) (Tenant, error)

	CreateDomain(ctx context.Context, d Domain) (Domain, error)
	GetDomain(ctx context.Context, tenantID, domainID int64) (Domain, error)
	ListDomains(ctx context.Context, tenantID, afterID int64, limit int) ([]Domain, error)
	UpdateDomain(ctx context.Context, d Domain, expectedETag string) (Domain, error)

	CreateMailbox(ctx context.Context, m Mailbox) (Mailbox, error)
	GetMailbox(ctx context.Context, tenantID, mailboxID int64) (Mailbox, error)
	ListMailboxes(ctx context.Context, tenantID, afterID int64, limit int) ([]Mailbox, error)
	UpdateMailbox(ctx context.Context, m Mailbox, expectedETag string) (Mailbox, error)
	DeleteMailbox(ctx context.Context, tenantID, mailboxID int64) error

	CreateAlias(ctx context.Context, a Alias) (Alias, error)
	ListAliases(ctx context.Context, tenantID, afterID int64, limit int) ([]Alias, error)
	DeleteAlias(ctx context.Context, tenantID, aliasID int64) error
}

// Option configures optional Service behavior.
type Option func(*Service)

// WithClock overrides the clock used for timestamps.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithDNSVerifier configures the DNS verifier used by VerifyDomain.
func WithDNSVerifier(v DNSVerifier) Option {
	return func(s *Service) {
		s.dnsVerifier = v
	}
}

// Service implements platform and tenant provisioning administration.
type Service struct {
	store       Store
	dnsVerifier DNSVerifier
	now         func() time.Time
}

// New constructs a provisioning admin Service.
func New(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	s := &Service{
		store: store,
		now:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// FormatETag builds a deterministic weak/opaque ETag from entity ID and version.
func FormatETag(kind string, id, version int64) string {
	return fmt.Sprintf(`"%s-%d-v%d"`, kind, id, version)
}

func requireScope(p principal.Principal, scopes ...string) error {
	for _, s := range scopes {
		if p.HasScope(s) {
			return nil
		}
	}
	return fmt.Errorf("%w: need one of %v", ErrForbiddenScope, scopes)
}

func requirePlatformOp(p principal.Principal, scopes ...string) error {
	if err := p.RequirePlatform(); err != nil {
		return err
	}
	return requireScope(p, scopes...)
}

func requireTenantOp(p principal.Principal, tenantID int64, scopes ...string) error {
	if err := p.RequireTenant(tenantID); err != nil {
		return err
	}
	return requireScope(p, scopes...)
}

func isSelectedDomainScope(p principal.Principal) bool {
	return !p.IsSuperAdmin && strings.EqualFold(strings.TrimSpace(p.DomainScope), "selected")
}

func isDomainAllowed(p principal.Principal, domainID int64) bool {
	if !isSelectedDomainScope(p) {
		return true
	}
	for _, id := range p.AllowedDomainIDs {
		if id == domainID {
			return true
		}
	}
	return false
}

func allowedDomainIDSet(p principal.Principal) map[int64]struct{} {
	set := make(map[int64]struct{}, len(p.AllowedDomainIDs))
	for _, id := range p.AllowedDomainIDs {
		if id > 0 {
			set[id] = struct{}{}
		}
	}
	return set
}

func normalizeLimit(limit int) (int, error) {
	if limit < 0 {
		return 0, fmt.Errorf("%w: limit must be non-negative", ErrInvalidInput)
	}
	if limit == 0 {
		return defaultPageLimit, nil
	}
	if limit > maxPageLimit {
		return maxPageLimit, nil
	}
	return limit, nil
}

func encodeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

func decodeCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
	}
	return id, nil
}

// CreateTenant creates a new tenant (platform operation).
func (s *Service) CreateTenant(ctx context.Context, p principal.Principal, in CreateTenantInput) (Tenant, error) {
	if err := requirePlatformOp(p, ScopeTenantsWrite); err != nil {
		return Tenant{}, err
	}
	name := strings.TrimSpace(in.Name)
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if in.BrandID <= 0 || name == "" || slug == "" || in.QuotaBytes < 0 {
		return Tenant{}, fmt.Errorf("%w: brand_id, name, slug, and non-negative quota_bytes are required", ErrInvalidInput)
	}
	now := s.now()
	return s.store.CreateTenant(ctx, Tenant{
		BrandID:    in.BrandID,
		Name:       name,
		Slug:       slug,
		Status:     TenantStatusActive,
		QuotaBytes: in.QuotaBytes,
		Version:    1,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
}

// GetTenant retrieves a tenant by ID (platform operation).
func (s *Service) GetTenant(ctx context.Context, p principal.Principal, tenantID int64) (Tenant, error) {
	if err := requirePlatformOp(p, ScopeTenantsRead, ScopeTenantsWrite); err != nil {
		return Tenant{}, err
	}
	if tenantID <= 0 {
		return Tenant{}, fmt.Errorf("%w: tenant_id must be positive", ErrInvalidInput)
	}
	return s.store.GetTenant(ctx, tenantID)
}

// ListTenants lists tenants with cursor pagination (platform operation).
func (s *Service) ListTenants(ctx context.Context, p principal.Principal, page PageRequest) (ListTenantsResult, error) {
	if err := requirePlatformOp(p, ScopeTenantsRead, ScopeTenantsWrite); err != nil {
		return ListTenantsResult{}, err
	}
	afterID, err := decodeCursor(page.Cursor)
	if err != nil {
		return ListTenantsResult{}, err
	}
	limit, err := normalizeLimit(page.Limit)
	if err != nil {
		return ListTenantsResult{}, err
	}
	rows, err := s.store.ListTenants(ctx, afterID, limit+1)
	if err != nil {
		return ListTenantsResult{}, err
	}
	var res ListTenantsResult
	if len(rows) > limit {
		res.Items = rows[:limit]
		res.Page = PageInfo{
			NextCursor: encodeCursor(rows[limit-1].ID),
			HasMore:    true,
		}
	} else {
		res.Items = rows
	}
	return res, nil
}

// UpdateTenantQuota updates a tenant's storage quota with ETag optimistic concurrency.
func (s *Service) UpdateTenantQuota(ctx context.Context, p principal.Principal, in UpdateTenantQuotaInput) (Tenant, error) {
	if err := requirePlatformOp(p, ScopeTenantsWrite); err != nil {
		return Tenant{}, err
	}
	if in.TenantID <= 0 || in.QuotaBytes < 0 || strings.TrimSpace(in.ETag) == "" {
		return Tenant{}, fmt.Errorf("%w: tenant_id, non-negative quota_bytes, and etag are required", ErrInvalidInput)
	}
	cur, err := s.store.GetTenant(ctx, in.TenantID)
	if err != nil {
		return Tenant{}, err
	}
	if cur.ETag != in.ETag {
		return Tenant{}, ErrETagMismatch
	}
	cur.QuotaBytes = in.QuotaBytes
	cur.Version++
	cur.UpdatedAt = s.now()
	return s.store.UpdateTenant(ctx, cur, in.ETag)
}

// SuspendTenant transitions a tenant to suspended with ETag optimistic concurrency.
func (s *Service) SuspendTenant(ctx context.Context, p principal.Principal, in TenantStateChangeInput) (Tenant, error) {
	return s.setTenantStatus(ctx, p, in, TenantStatusSuspended)
}

// ResumeTenant transitions a suspended tenant back to active with ETag optimistic concurrency.
func (s *Service) ResumeTenant(ctx context.Context, p principal.Principal, in TenantStateChangeInput) (Tenant, error) {
	return s.setTenantStatus(ctx, p, in, TenantStatusActive)
}

func (s *Service) setTenantStatus(ctx context.Context, p principal.Principal, in TenantStateChangeInput, target TenantStatus) (Tenant, error) {
	if err := requirePlatformOp(p, ScopeTenantsWrite); err != nil {
		return Tenant{}, err
	}
	if in.TenantID <= 0 || strings.TrimSpace(in.ETag) == "" {
		return Tenant{}, fmt.Errorf("%w: tenant_id and etag are required", ErrInvalidInput)
	}
	cur, err := s.store.GetTenant(ctx, in.TenantID)
	if err != nil {
		return Tenant{}, err
	}
	if cur.ETag != in.ETag {
		return Tenant{}, ErrETagMismatch
	}
	if cur.Status == TenantStatusClosed {
		return Tenant{}, fmt.Errorf("%w: closed tenant cannot change status", ErrConflict)
	}
	cur.Status = target
	cur.Version++
	cur.UpdatedAt = s.now()
	return s.store.UpdateTenant(ctx, cur, in.ETag)
}

// CreateDomain onboards a new domain for a tenant.
func (s *Service) CreateDomain(ctx context.Context, p principal.Principal, in CreateDomainInput) (Domain, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeDomainsWrite); err != nil {
		return Domain{}, err
	}
	if isSelectedDomainScope(p) {
		return Domain{}, fmt.Errorf("%w: domain_scope=selected cannot create domains", ErrForbidden)
	}
	fqdn, err := validation.NormalizeDomain(in.FQDN)
	if err != nil {
		return Domain{}, fmt.Errorf("%w: invalid fqdn: %w", ErrInvalidInput, err)
	}
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "delegated"
	}
	if mode != "managed" && mode != "delegated" {
		return Domain{}, fmt.Errorf("%w: valid fqdn and mode (managed|delegated) are required", ErrInvalidInput)
	}
	token := strings.TrimSpace(in.VerificationToken)
	if token == "" {
		var buf [16]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return Domain{}, fmt.Errorf("generate verification token: %w", err)
		}
		token = "urmail-verify=" + hex.EncodeToString(buf[:])
	}
	now := s.now()
	return s.store.CreateDomain(ctx, Domain{
		TenantID:          in.TenantID,
		FQDN:              fqdn,
		Mode:              mode,
		Status:            DomainStatusPendingDNS,
		DNSProvider:       strings.TrimSpace(in.DNSProvider),
		VerificationToken: token,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
}

// ListDomains lists domains for a tenant with cursor pagination.
func (s *Service) ListDomains(ctx context.Context, p principal.Principal, tenantID int64, page PageRequest) (ListDomainsResult, error) {
	if err := requireTenantOp(p, tenantID, ScopeDomainsRead, ScopeDomainsWrite); err != nil {
		return ListDomainsResult{}, err
	}
	afterID, err := decodeCursor(page.Cursor)
	if err != nil {
		return ListDomainsResult{}, err
	}
	limit, err := normalizeLimit(page.Limit)
	if err != nil {
		return ListDomainsResult{}, err
	}
	if isSelectedDomainScope(p) {
		allowed := allowedDomainIDSet(p)
		var matched []Domain
		curAfter := afterID
		for len(matched) <= limit {
			batch, err := s.store.ListDomains(ctx, tenantID, curAfter, maxPageLimit)
			if err != nil {
				return ListDomainsResult{}, err
			}
			if len(batch) == 0 {
				break
			}
			for _, d := range batch {
				if _, ok := allowed[d.ID]; ok {
					matched = append(matched, d)
					if len(matched) > limit {
						break
					}
				}
			}
			if len(batch) < maxPageLimit {
				break
			}
			curAfter = batch[len(batch)-1].ID
		}
		var res ListDomainsResult
		if len(matched) > limit {
			res.Items = matched[:limit]
			res.Page = PageInfo{
				NextCursor: encodeCursor(matched[limit-1].ID),
				HasMore:    true,
			}
		} else {
			res.Items = matched
		}
		return res, nil
	}
	rows, err := s.store.ListDomains(ctx, tenantID, afterID, limit+1)
	if err != nil {
		return ListDomainsResult{}, err
	}
	var res ListDomainsResult
	if len(rows) > limit {
		res.Items = rows[:limit]
		res.Page = PageInfo{
			NextCursor: encodeCursor(rows[limit-1].ID),
			HasMore:    true,
		}
	} else {
		res.Items = rows
	}
	return res, nil
}

// VerifyDomain checks DNS verification for a domain and activates it when verified.
func (s *Service) VerifyDomain(ctx context.Context, p principal.Principal, in VerifyDomainInput) (Domain, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeDomainsWrite); err != nil {
		return Domain{}, err
	}
	if in.DomainID <= 0 {
		return Domain{}, fmt.Errorf("%w: domain_id must be positive", ErrInvalidInput)
	}
	if !isDomainAllowed(p, in.DomainID) {
		return Domain{}, fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, in.DomainID)
	}
	cur, err := s.store.GetDomain(ctx, in.TenantID, in.DomainID)
	if err != nil {
		return Domain{}, err
	}
	if in.ETag != "" && cur.ETag != in.ETag {
		return Domain{}, ErrETagMismatch
	}
	if s.dnsVerifier == nil {
		return Domain{}, ErrDNSVerifierNotConfigured
	}
	verified, err := s.dnsVerifier.VerifyDomainDNS(ctx, cur.FQDN, cur.VerificationToken)
	if err != nil {
		return Domain{}, err
	}
	now := s.now()
	if verified {
		cur.Status = DomainStatusActive
		cur.VerifiedAt = &now
	} else {
		cur.Status = DomainStatusFailed
	}
	cur.Version++
	cur.UpdatedAt = now
	return s.store.UpdateDomain(ctx, cur, cur.ETag)
}

// CreateMailbox provisions a new mailbox under a tenant domain.
func (s *Service) CreateMailbox(ctx context.Context, p principal.Principal, in CreateMailboxInput) (Mailbox, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeMailboxesWrite); err != nil {
		return Mailbox{}, err
	}
	localPart := strings.ToLower(strings.TrimSpace(in.LocalPart))
	if in.DomainID <= 0 || localPart == "" || in.QuotaBytes < -1 {
		return Mailbox{}, fmt.Errorf("%w: domain_id, local_part, and quota_bytes >= -1 are required", ErrInvalidInput)
	}
	if !isDomainAllowed(p, in.DomainID) {
		return Mailbox{}, fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, in.DomainID)
	}
	dom, err := s.store.GetDomain(ctx, in.TenantID, in.DomainID)
	if err != nil {
		return Mailbox{}, err
	}
	now := s.now()
	return s.store.CreateMailbox(ctx, Mailbox{
		TenantID:    in.TenantID,
		DomainID:    in.DomainID,
		LocalPart:   localPart,
		Address:     localPart + "@" + dom.FQDN,
		DisplayName: strings.TrimSpace(in.DisplayName),
		QuotaBytes:  in.QuotaBytes,
		Status:      MailboxStatusActive,
		SendEnabled: in.SendEnabled,
		Version:     1,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// ListMailboxes lists mailboxes for a tenant with cursor pagination.
func (s *Service) ListMailboxes(ctx context.Context, p principal.Principal, tenantID int64, page PageRequest) (ListMailboxesResult, error) {
	if err := requireTenantOp(p, tenantID, ScopeMailboxesRead, ScopeMailboxesWrite); err != nil {
		return ListMailboxesResult{}, err
	}
	afterID, err := decodeCursor(page.Cursor)
	if err != nil {
		return ListMailboxesResult{}, err
	}
	limit, err := normalizeLimit(page.Limit)
	if err != nil {
		return ListMailboxesResult{}, err
	}
	if isSelectedDomainScope(p) {
		allowed := allowedDomainIDSet(p)
		var matched []Mailbox
		curAfter := afterID
		for len(matched) <= limit {
			batch, err := s.store.ListMailboxes(ctx, tenantID, curAfter, maxPageLimit)
			if err != nil {
				return ListMailboxesResult{}, err
			}
			if len(batch) == 0 {
				break
			}
			for _, m := range batch {
				if _, ok := allowed[m.DomainID]; ok {
					matched = append(matched, m)
					if len(matched) > limit {
						break
					}
				}
			}
			if len(batch) < maxPageLimit {
				break
			}
			curAfter = batch[len(batch)-1].ID
		}
		var res ListMailboxesResult
		if len(matched) > limit {
			res.Items = matched[:limit]
			res.Page = PageInfo{
				NextCursor: encodeCursor(matched[limit-1].ID),
				HasMore:    true,
			}
		} else {
			res.Items = matched
		}
		return res, nil
	}
	rows, err := s.store.ListMailboxes(ctx, tenantID, afterID, limit+1)
	if err != nil {
		return ListMailboxesResult{}, err
	}
	var res ListMailboxesResult
	if len(rows) > limit {
		res.Items = rows[:limit]
		res.Page = PageInfo{
			NextCursor: encodeCursor(rows[limit-1].ID),
			HasMore:    true,
		}
	} else {
		res.Items = rows
	}
	return res, nil
}

// UpdateMailbox updates mailbox attributes with ETag optimistic concurrency.
func (s *Service) UpdateMailbox(ctx context.Context, p principal.Principal, in UpdateMailboxInput) (Mailbox, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeMailboxesWrite); err != nil {
		return Mailbox{}, err
	}
	if in.MailboxID <= 0 || strings.TrimSpace(in.ETag) == "" {
		return Mailbox{}, fmt.Errorf("%w: mailbox_id and etag are required", ErrInvalidInput)
	}
	cur, err := s.store.GetMailbox(ctx, in.TenantID, in.MailboxID)
	if err != nil {
		return Mailbox{}, err
	}
	if !isDomainAllowed(p, cur.DomainID) {
		return Mailbox{}, fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, cur.DomainID)
	}
	if cur.ETag != in.ETag {
		return Mailbox{}, ErrETagMismatch
	}
	if in.DisplayName != nil {
		cur.DisplayName = strings.TrimSpace(*in.DisplayName)
	}
	if in.QuotaBytes != nil {
		if *in.QuotaBytes < -1 {
			return Mailbox{}, fmt.Errorf("%w: quota_bytes must be >= -1", ErrInvalidInput)
		}
		cur.QuotaBytes = *in.QuotaBytes
	}
	if in.Status != nil {
		switch *in.Status {
		case MailboxStatusActive, MailboxStatusDisabled, MailboxStatusLocked, MailboxStatusDeleted:
			cur.Status = *in.Status
		default:
			return Mailbox{}, fmt.Errorf("%w: invalid mailbox status", ErrInvalidInput)
		}
	}
	if in.SendEnabled != nil {
		cur.SendEnabled = *in.SendEnabled
	}
	cur.Version++
	cur.UpdatedAt = s.now()
	return s.store.UpdateMailbox(ctx, cur, in.ETag)
}

// DeleteMailbox deletes a mailbox for a tenant.
func (s *Service) DeleteMailbox(ctx context.Context, p principal.Principal, tenantID, mailboxID int64) error {
	if err := requireTenantOp(p, tenantID, ScopeMailboxesWrite); err != nil {
		return err
	}
	if mailboxID <= 0 {
		return fmt.Errorf("%w: mailbox_id must be positive", ErrInvalidInput)
	}
	cur, err := s.store.GetMailbox(ctx, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !isDomainAllowed(p, cur.DomainID) {
		return fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, cur.DomainID)
	}
	return s.store.DeleteMailbox(ctx, tenantID, mailboxID)
}

// CreateAlias creates a new alias, catch-all, or forwarder under a tenant domain.
func (s *Service) CreateAlias(ctx context.Context, p principal.Principal, in CreateAliasInput) (Alias, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeAliasesWrite); err != nil {
		return Alias{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = AliasKindAlias
	}
	switch kind {
	case AliasKindAlias, AliasKindCatchall, AliasKindForward:
	default:
		return Alias{}, fmt.Errorf("%w: invalid alias kind", ErrInvalidInput)
	}
	localPart := strings.ToLower(strings.TrimSpace(in.LocalPart))
	target := strings.ToLower(strings.TrimSpace(in.Target))
	if in.DomainID <= 0 || target == "" || (kind != AliasKindCatchall && localPart == "") {
		return Alias{}, fmt.Errorf("%w: domain_id, local_part, and target are required", ErrInvalidInput)
	}
	if !isDomainAllowed(p, in.DomainID) {
		return Alias{}, fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, in.DomainID)
	}
	dom, err := s.store.GetDomain(ctx, in.TenantID, in.DomainID)
	if err != nil {
		return Alias{}, err
	}
	if kind == AliasKindCatchall {
		if localPart != "" && localPart != "*" {
			return Alias{}, fmt.Errorf("%w: catch-all local_part must be empty or '*'", ErrInvalidInput)
		}
	} else if !validation.IsValidLocalPart(localPart) {
		return Alias{}, fmt.Errorf("%w: invalid alias local_part", ErrInvalidInput)
	}
	normTarget, err := validation.NormalizeEmail(target)
	if err != nil {
		return Alias{}, fmt.Errorf("%w: invalid target email", ErrInvalidInput)
	}
	target = strings.ToLower(normTarget)

	mailboxes, err := s.listAllMailboxes(ctx, in.TenantID)
	if err != nil {
		return Alias{}, err
	}
	mailboxAddrs := make(map[string]struct{}, len(mailboxes))
	for _, mb := range mailboxes {
		addr := strings.ToLower(strings.TrimSpace(mb.Address))
		if addr == "" && mb.DomainID == in.DomainID && mb.LocalPart != "" {
			addr = strings.ToLower(mb.LocalPart + "@" + dom.FQDN)
		}
		if addr != "" {
			mailboxAddrs[addr] = struct{}{}
		}
	}

	var sourceAddr string
	if kind != AliasKindCatchall {
		sourceAddr = strings.ToLower(localPart + "@" + dom.FQDN)
		if _, exists := mailboxAddrs[sourceAddr]; exists {
			return Alias{}, fmt.Errorf("%w: alias %s conflicts with an existing mailbox", ErrConflict, sourceAddr)
		}
		if strings.EqualFold(sourceAddr, target) {
			return Alias{}, fmt.Errorf("%w: alias routing cycle detected", ErrConflict)
		}
	}

	if err := s.checkAliasCycle(ctx, in.TenantID, dom.FQDN, kind, sourceAddr, target, mailboxAddrs); err != nil {
		return Alias{}, err
	}

	now := s.now()
	return s.store.CreateAlias(ctx, Alias{
		TenantID:     in.TenantID,
		DomainID:     in.DomainID,
		LocalPart:    localPart,
		Target:       target,
		Kind:         kind,
		Active:       in.Active,
		SenderLogins: append([]string(nil), in.SenderLogins...),
		Version:      1,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
}

func (s *Service) listAllMailboxes(ctx context.Context, tenantID int64) ([]Mailbox, error) {
	var all []Mailbox
	var afterID int64
	for {
		batch, err := s.store.ListMailboxes(ctx, tenantID, afterID, maxPageLimit)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return all, nil
		}
		all = append(all, batch...)
		if len(batch) < maxPageLimit {
			return all, nil
		}
		afterID = batch[len(batch)-1].ID
	}
}

func (s *Service) checkAliasCycle(ctx context.Context, tenantID int64, domainFQDN string, kind AliasKind, sourceAddr, target string, mailboxAddrs map[string]struct{}) error {
	domainsByID := make(map[int64]string)
	var domAfterID int64
	for {
		batch, err := s.store.ListDomains(ctx, tenantID, domAfterID, maxPageLimit)
		if err != nil {
			return err
		}
		for _, d := range batch {
			domainsByID[d.ID] = strings.ToLower(d.FQDN)
		}
		if len(batch) < maxPageLimit {
			break
		}
		domAfterID = batch[len(batch)-1].ID
	}

	adj := make(map[string][]string)
	var aliasAfterID int64
	for {
		batch, err := s.store.ListAliases(ctx, tenantID, aliasAfterID, maxPageLimit)
		if err != nil {
			return err
		}
		for _, a := range batch {
			if !a.Active || a.Kind == AliasKindCatchall {
				continue
			}
			fqdn := domainsByID[a.DomainID]
			if fqdn == "" {
				continue
			}
			src := strings.ToLower(strings.TrimSpace(a.LocalPart) + "@" + fqdn)
			dst := strings.ToLower(strings.TrimSpace(a.Target))
			if src != "" && dst != "" {
				adj[src] = append(adj[src], dst)
			}
		}
		if len(batch) < maxPageLimit {
			break
		}
		aliasAfterID = batch[len(batch)-1].ID
	}

	visited := make(map[string]struct{})
	queue := []string{strings.ToLower(target)}
	domainSuffix := "@" + strings.ToLower(domainFQDN)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if _, seen := visited[cur]; seen {
			continue
		}
		visited[cur] = struct{}{}
		if kind != AliasKindCatchall && cur == sourceAddr {
			return fmt.Errorf("%w: alias routing cycle detected", ErrConflict)
		}
		if kind == AliasKindCatchall && strings.HasSuffix(cur, domainSuffix) {
			_, isMailbox := mailboxAddrs[cur]
			_, isAlias := adj[cur]
			if !isMailbox && !isAlias {
				return fmt.Errorf("%w: catch-all routing cycle detected", ErrConflict)
			}
		}
		queue = append(queue, adj[cur]...)
	}
	return nil
}

// ListAliases lists aliases for a tenant with cursor pagination.
func (s *Service) ListAliases(ctx context.Context, p principal.Principal, tenantID int64, page PageRequest) (ListAliasesResult, error) {
	if err := requireTenantOp(p, tenantID, ScopeAliasesRead, ScopeAliasesWrite); err != nil {
		return ListAliasesResult{}, err
	}
	afterID, err := decodeCursor(page.Cursor)
	if err != nil {
		return ListAliasesResult{}, err
	}
	limit, err := normalizeLimit(page.Limit)
	if err != nil {
		return ListAliasesResult{}, err
	}
	if isSelectedDomainScope(p) {
		allowed := allowedDomainIDSet(p)
		var matched []Alias
		curAfter := afterID
		for len(matched) <= limit {
			batch, err := s.store.ListAliases(ctx, tenantID, curAfter, maxPageLimit)
			if err != nil {
				return ListAliasesResult{}, err
			}
			if len(batch) == 0 {
				break
			}
			for _, a := range batch {
				if _, ok := allowed[a.DomainID]; ok {
					matched = append(matched, a)
					if len(matched) > limit {
						break
					}
				}
			}
			if len(batch) < maxPageLimit {
				break
			}
			curAfter = batch[len(batch)-1].ID
		}
		var res ListAliasesResult
		if len(matched) > limit {
			res.Items = matched[:limit]
			res.Page = PageInfo{
				NextCursor: encodeCursor(matched[limit-1].ID),
				HasMore:    true,
			}
		} else {
			res.Items = matched
		}
		return res, nil
	}
	rows, err := s.store.ListAliases(ctx, tenantID, afterID, limit+1)
	if err != nil {
		return ListAliasesResult{}, err
	}
	var res ListAliasesResult
	if len(rows) > limit {
		res.Items = rows[:limit]
		res.Page = PageInfo{
			NextCursor: encodeCursor(rows[limit-1].ID),
			HasMore:    true,
		}
	} else {
		res.Items = rows
	}
	return res, nil
}

// DeleteAlias deletes an alias for a tenant.
func (s *Service) DeleteAlias(ctx context.Context, p principal.Principal, tenantID, aliasID int64) error {
	if err := requireTenantOp(p, tenantID, ScopeAliasesWrite); err != nil {
		return err
	}
	if aliasID <= 0 {
		return fmt.Errorf("%w: alias_id must be positive", ErrInvalidInput)
	}
	cur, err := s.findAlias(ctx, tenantID, aliasID)
	if err != nil {
		return err
	}
	if !isDomainAllowed(p, cur.DomainID) {
		return fmt.Errorf("%w: domain %d outside allowed domain scope", ErrForbidden, cur.DomainID)
	}
	return s.store.DeleteAlias(ctx, tenantID, aliasID)
}

func (s *Service) findAlias(ctx context.Context, tenantID, aliasID int64) (Alias, error) {
	var curAfter int64
	for {
		batch, err := s.store.ListAliases(ctx, tenantID, curAfter, maxPageLimit)
		if err != nil {
			return Alias{}, err
		}
		if len(batch) == 0 {
			return Alias{}, ErrNotFound
		}
		for _, a := range batch {
			if a.ID == aliasID {
				return a, nil
			}
		}
		if len(batch) < maxPageLimit {
			return Alias{}, ErrNotFound
		}
		curAfter = batch[len(batch)-1].ID
	}
}

// SyncDirectory reconciles HR/IdP directory entries against mailboxes in a tenant domain.
func (s *Service) SyncDirectory(ctx context.Context, p principal.Principal, in SyncDirectoryInput) (SyncDirectoryResult, error) {
	if err := requireTenantOp(p, in.TenantID, ScopeDirectorySync); err != nil {
		return SyncDirectoryResult{}, err
	}
	if isSelectedDomainScope(p) {
		return SyncDirectoryResult{}, fmt.Errorf("%w: domain_scope=selected cannot sync directory", ErrForbidden)
	}
	if in.DomainID <= 0 {
		return SyncDirectoryResult{}, fmt.Errorf("%w: domain_id must be positive", ErrInvalidInput)
	}
	dom, err := s.store.GetDomain(ctx, in.TenantID, in.DomainID)
	if err != nil {
		return SyncDirectoryResult{}, err
	}

	existingList, err := s.listAllDomainMailboxes(ctx, in.TenantID, in.DomainID)
	if err != nil {
		return SyncDirectoryResult{}, err
	}
	byLocal := make(map[string]Mailbox, len(existingList))
	for _, m := range existingList {
		byLocal[m.LocalPart] = m
	}

	seen := make(map[string]struct{}, len(in.Entries))
	var res SyncDirectoryResult
	now := s.now()

	for _, entry := range in.Entries {
		localPart := strings.ToLower(strings.TrimSpace(entry.LocalPart))
		if localPart == "" || entry.QuotaBytes < -1 {
			return SyncDirectoryResult{}, fmt.Errorf("%w: invalid directory entry", ErrInvalidInput)
		}
		if _, dup := seen[localPart]; dup {
			return SyncDirectoryResult{}, fmt.Errorf("%w: duplicate directory entry %q", ErrInvalidInput, localPart)
		}
		seen[localPart] = struct{}{}

		desiredStatus := MailboxStatusDisabled
		if entry.Active {
			desiredStatus = MailboxStatusActive
		}
		displayName := strings.TrimSpace(entry.DisplayName)

		cur, exists := byLocal[localPart]
		if !exists {
			if _, err := s.store.CreateMailbox(ctx, Mailbox{
				TenantID:    in.TenantID,
				DomainID:    in.DomainID,
				LocalPart:   localPart,
				Address:     localPart + "@" + dom.FQDN,
				DisplayName: displayName,
				QuotaBytes:  entry.QuotaBytes,
				Status:      desiredStatus,
				SendEnabled: entry.Active,
				Version:     1,
				CreatedAt:   now,
				UpdatedAt:   now,
			}); err != nil {
				return SyncDirectoryResult{}, err
			}
			res.Created++
			continue
		}

		if cur.DisplayName == displayName && cur.QuotaBytes == entry.QuotaBytes && cur.Status == desiredStatus {
			res.Unchanged++
			continue
		}

		cur.DisplayName = displayName
		cur.QuotaBytes = entry.QuotaBytes
		cur.Status = desiredStatus
		cur.SendEnabled = entry.Active
		cur.Version++
		cur.UpdatedAt = now
		if _, err := s.store.UpdateMailbox(ctx, cur, cur.ETag); err != nil {
			return SyncDirectoryResult{}, err
		}
		res.Updated++
	}

	if in.DisableMissing {
		for localPart, cur := range byLocal {
			if _, ok := seen[localPart]; ok || cur.Status == MailboxStatusDisabled {
				continue
			}
			cur.Status = MailboxStatusDisabled
			cur.SendEnabled = false
			cur.Version++
			cur.UpdatedAt = now
			if _, err := s.store.UpdateMailbox(ctx, cur, cur.ETag); err != nil {
				return SyncDirectoryResult{}, err
			}
			res.Disabled++
		}
	}

	return res, nil
}

func (s *Service) listAllDomainMailboxes(ctx context.Context, tenantID, domainID int64) ([]Mailbox, error) {
	var all []Mailbox
	var afterID int64
	for {
		batch, err := s.store.ListMailboxes(ctx, tenantID, afterID, maxPageLimit)
		if err != nil {
			return nil, err
		}
		for _, m := range batch {
			if m.DomainID == domainID {
				all = append(all, m)
			}
		}
		if len(batch) < maxPageLimit {
			break
		}
		afterID = batch[len(batch)-1].ID
	}
	return all, nil
}
