// Package apikey implements lifecycle management and verification for urk_ admin API keys.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"strings"
	"time"
)

const (
	// TokenPrefix is the fixed prefix for all admin API keys.
	TokenPrefix = "urk"
	// PrefixLen is the length of the public key identifier segment.
	PrefixLen = 10
	// SecretLen is the length of the random secret segment.
	SecretLen = 32

	tokenAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// ScopeLevel identifies whether an API key is platform-wide or tenant-scoped.
type ScopeLevel string

// Scope levels for API keys.
const (
	ScopeLevelPlatform ScopeLevel = "platform"
	ScopeLevelTenant   ScopeLevel = "tenant"
)

// API key service sentinel errors.
var (
	ErrInvalidInput   = errors.New("invalid api key input")
	ErrInvalidToken   = errors.New("invalid api key")
	ErrKeyRevoked     = errors.New("api key revoked")
	ErrKeyExpired     = errors.New("api key expired")
	ErrForbiddenScope = errors.New("api key cannot request mailbox body read scopes")
	ErrNotFound       = errors.New("api key not found")
	ErrMissingPepper  = errors.New("server pepper must not be empty")
	ErrNilStore       = errors.New("store must not be nil")
)

// forbiddenBodyReadScopes lists scopes that grant mailbox body/attachment read access.
// Admin API keys (urk_) are prohibited from holding these scopes.
var forbiddenBodyReadScopes = map[string]struct{}{
	"mail:read":        {},
	"messages:read":    {},
	"messages:raw":     {},
	"attachments:read": {},
}

// Record is the persisted representation of an API key.
type Record struct {
	ID              int64
	TenantID        *int64
	CreatedByUserID int64
	Name            string
	Prefix          string
	KeyHash         string
	ScopeLevel      ScopeLevel
	Scopes          []string
	IPAllowlist     []netip.Prefix
	ExpiresAt       *time.Time
	RevokedAt       *time.Time
	LastUsedAt      *time.Time
	CreatedAt       time.Time
}

// APIKey is the verified public view of an API key (without KeyHash).
type APIKey struct {
	ID              int64
	TenantID        *int64
	CreatedByUserID int64
	Name            string
	Prefix          string
	ScopeLevel      ScopeLevel
	Scopes          []string
	IPAllowlist     []netip.Prefix
	ExpiresAt       *time.Time
	RevokedAt       *time.Time
	LastUsedAt      *time.Time
	CreatedAt       time.Time
}

// IsIPAllowed reports whether ip is permitted by the key's IP allowlist.
// An empty allowlist permits any valid IP address.
func (k *APIKey) IsIPAllowed(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	if len(k.IPAllowlist) == 0 {
		return true
	}
	unmapped := ip.Unmap()
	for _, p := range k.IPAllowlist {
		if p.Contains(unmapped) {
			return true
		}
	}
	return false
}

// HasScope reports whether the key has the given scope.
func (k *APIKey) HasScope(scope string) bool {
	for _, s := range k.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// CreateParams holds the parameters for creating a new API key.
type CreateParams struct {
	TenantID        *int64
	CreatedByUserID int64
	Name            string
	ScopeLevel      ScopeLevel
	Scopes          []string
	IPAllowlist     []netip.Prefix
	ExpiresAt       *time.Time
}

// CreateResult contains the created key metadata and the one-time plaintext token.
type CreateResult struct {
	Key       *APIKey
	Plaintext string
}

// Store defines the persistence contract for API keys.
type Store interface {
	Create(ctx context.Context, rec *Record) (*Record, error)
	GetByPrefix(ctx context.Context, prefix string) (*Record, error)
	Revoke(ctx context.Context, id int64, revokedAt time.Time) error
	TouchLastUsed(ctx context.Context, id int64, usedAt time.Time) error
}

// Service manages urk_ API key creation, verification, and revocation.
type Service struct {
	store  Store
	pepper string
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

// NewService constructs an API key Service with the given Store and server pepper.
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
		now:    func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc, nil
}

// Create validates parameters, generates a urk_<10-char-prefix>_<32-char-random> token,
// persists its SHA-256 hash, and returns the plaintext token once.
func (s *Service) Create(ctx context.Context, params CreateParams) (*CreateResult, error) {
	if err := validateCreateParams(params); err != nil {
		return nil, err
	}

	prefix, err := randomAlnum(PrefixLen)
	if err != nil {
		return nil, fmt.Errorf("generate prefix: %w", err)
	}
	secret, err := randomAlnum(SecretLen)
	if err != nil {
		return nil, fmt.Errorf("generate secret: %w", err)
	}

	plaintext := fmt.Sprintf("%s_%s_%s", TokenPrefix, prefix, secret)
	keyHash := hashToken(plaintext, s.pepper)

	now := s.now()
	rec := &Record{
		TenantID:        cloneInt64Ptr(params.TenantID),
		CreatedByUserID: params.CreatedByUserID,
		Name:            strings.TrimSpace(params.Name),
		Prefix:          prefix,
		KeyHash:         keyHash,
		ScopeLevel:      params.ScopeLevel,
		Scopes:          normalizeScopes(params.Scopes),
		IPAllowlist:     clonePrefixes(params.IPAllowlist),
		ExpiresAt:       cloneTimePtr(params.ExpiresAt),
		CreatedAt:       now,
	}

	created, err := s.store.Create(ctx, rec)
	if err != nil {
		return nil, err
	}

	return &CreateResult{
		Key:       toAPIKey(created),
		Plaintext: plaintext,
	}, nil
}

// Verify validates the raw token format, checks revocation and expiration,
// and verifies the salted SHA-256 hash in constant time.
func (s *Service) Verify(ctx context.Context, rawToken string) (*APIKey, error) {
	prefix, ok := parseTokenPrefix(rawToken)
	if !ok {
		return nil, ErrInvalidToken
	}

	rec, err := s.store.GetByPrefix(ctx, prefix)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}

	expectedHash := hashToken(rawToken, s.pepper)
	if subtle.ConstantTimeCompare([]byte(expectedHash), []byte(rec.KeyHash)) != 1 {
		return nil, ErrInvalidToken
	}

	now := s.now()
	if rec.RevokedAt != nil {
		return nil, ErrKeyRevoked
	}
	if rec.ExpiresAt != nil && !now.Before(*rec.ExpiresAt) {
		return nil, ErrKeyExpired
	}

	_ = s.store.TouchLastUsed(ctx, rec.ID, now)
	return toAPIKey(rec), nil
}

// Revoke marks an API key as revoked at the current time.
func (s *Service) Revoke(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalidInput
	}
	return s.store.Revoke(ctx, id, s.now())
}

type keyTenantRevoker interface {
	RevokeForTenant(ctx context.Context, tenantID, id int64, revokedAt time.Time) error
}

type keyGetter interface {
	GetByID(ctx context.Context, id int64) (*Record, error)
}

// RevokeForTenant revokes an API key only if it belongs to tenantID.
func (s *Service) RevokeForTenant(ctx context.Context, tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return ErrInvalidInput
	}
	if tr, ok := s.store.(keyTenantRevoker); ok {
		return tr.RevokeForTenant(ctx, tenantID, id, s.now())
	}
	if getter, ok := s.store.(keyGetter); ok {
		rec, err := getter.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if rec == nil || rec.TenantID == nil || *rec.TenantID != tenantID {
			return ErrNotFound
		}
		return s.store.Revoke(ctx, id, s.now())
	}
	if lister, ok := s.store.(keyLister); ok {
		recs, err := lister.List(ctx, &tenantID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r != nil && r.ID == id && r.TenantID != nil && *r.TenantID == tenantID {
				return s.store.Revoke(ctx, id, s.now())
			}
		}
		return ErrNotFound
	}
	return ErrNotFound
}

type keyLister interface {
	List(ctx context.Context, tenantID *int64) ([]*Record, error)
}

// List returns API keys optionally filtered by tenantID when supported by the backing store.
func (s *Service) List(ctx context.Context, tenantID *int64) ([]*APIKey, error) {
	lister, ok := s.store.(keyLister)
	if !ok {
		return nil, nil
	}
	recs, err := lister.List(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]*APIKey, 0, len(recs))
	for _, r := range recs {
		out = append(out, toAPIKey(r))
	}
	return out, nil
}

func validateCreateParams(p CreateParams) error {
	if strings.TrimSpace(p.Name) == "" || p.CreatedByUserID <= 0 {
		return ErrInvalidInput
	}
	switch p.ScopeLevel {
	case ScopeLevelPlatform:
		if p.TenantID != nil {
			return fmt.Errorf("%w: platform key must not specify tenant_id", ErrInvalidInput)
		}
	case ScopeLevelTenant:
		if p.TenantID == nil || *p.TenantID <= 0 {
			return fmt.Errorf("%w: tenant key requires positive tenant_id", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: invalid scope_level %q", ErrInvalidInput, p.ScopeLevel)
	}

	for _, raw := range p.Scopes {
		scope := strings.TrimSpace(raw)
		if scope == "" {
			return fmt.Errorf("%w: empty scope", ErrInvalidInput)
		}
		if _, forbidden := forbiddenBodyReadScopes[strings.ToLower(scope)]; forbidden {
			return fmt.Errorf("%w: %s", ErrForbiddenScope, scope)
		}
	}

	for _, cidr := range p.IPAllowlist {
		if !cidr.IsValid() {
			return fmt.Errorf("%w: invalid CIDR in ip_allowlist", ErrInvalidInput)
		}
	}
	return nil
}

func parseTokenPrefix(raw string) (string, bool) {
	parts := strings.Split(raw, "_")
	if len(parts) != 3 {
		return "", false
	}
	if parts[0] != TokenPrefix {
		return "", false
	}
	if len(parts[1]) != PrefixLen || len(parts[2]) != SecretLen {
		return "", false
	}
	if !isAlnum(parts[1]) || !isAlnum(parts[2]) {
		return "", false
	}
	return parts[1], true
}

func isAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

func hashToken(token, pepper string) string {
	sum := sha256.Sum256([]byte(token + ":" + pepper))
	return hex.EncodeToString(sum[:])
}

func randomAlnum(length int) (string, error) {
	var b strings.Builder
	b.Grow(length)
	alphabetLen := big.NewInt(int64(len(tokenAlphabet)))
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, alphabetLen)
		if err != nil {
			return "", err
		}
		b.WriteByte(tokenAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func normalizeScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		trimmed := strings.TrimSpace(s)
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func toAPIKey(rec *Record) *APIKey {
	if rec == nil {
		return nil
	}
	return &APIKey{
		ID:              rec.ID,
		TenantID:        cloneInt64Ptr(rec.TenantID),
		CreatedByUserID: rec.CreatedByUserID,
		Name:            rec.Name,
		Prefix:          rec.Prefix,
		ScopeLevel:      rec.ScopeLevel,
		Scopes:          append([]string(nil), rec.Scopes...),
		IPAllowlist:     clonePrefixes(rec.IPAllowlist),
		ExpiresAt:       cloneTimePtr(rec.ExpiresAt),
		RevokedAt:       cloneTimePtr(rec.RevokedAt),
		LastUsedAt:      cloneTimePtr(rec.LastUsedAt),
		CreatedAt:       rec.CreatedAt,
	}
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func clonePrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return []netip.Prefix{}
	}
	out := make([]netip.Prefix, len(in))
	copy(out, in)
	return out
}
