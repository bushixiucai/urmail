// Package pat implements lifecycle management and verification for urp_ Personal Access Tokens.
package pat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	// TokenPrefix is the fixed prefix for all Personal Access Tokens.
	TokenPrefix = "urp"
	// PrefixLen is the length of the public token identifier segment.
	PrefixLen = 10
	// SecretLen is the length of the random secret segment.
	SecretLen = 32

	tokenAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// Personal access token service sentinel errors.
var (
	ErrInvalidInput  = errors.New("invalid personal access token input")
	ErrInvalidToken  = errors.New("invalid personal access token")
	ErrTokenRevoked  = errors.New("personal access token revoked")
	ErrTokenExpired  = errors.New("personal access token expired")
	ErrOwnerMismatch = errors.New("personal access token does not belong to target tenant/mailbox")
	ErrNotFound      = errors.New("personal access token not found")
	ErrMissingPepper = errors.New("server pepper must not be empty")
	ErrNilStore      = errors.New("store must not be nil")
)

// Record is the persisted representation of a Personal Access Token.
type Record struct {
	ID         int64
	TenantID   int64
	MailboxID  int64
	UserID     int64
	Name       string
	Prefix     string
	TokenHash  string
	Scopes     []string
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// PAT is the verified public view of a Personal Access Token (without TokenHash).
type PAT struct {
	ID         int64
	TenantID   int64
	MailboxID  int64
	UserID     int64
	Name       string
	Prefix     string
	Scopes     []string
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// BelongsTo reports whether this PAT is strictly bound to the given tenant and mailbox.
func (p *PAT) BelongsTo(tenantID, mailboxID int64) bool {
	if p == nil || tenantID <= 0 || mailboxID <= 0 {
		return false
	}
	return p.TenantID == tenantID && p.MailboxID == mailboxID
}

// HasScope reports whether the PAT has the given scope.
func (p *PAT) HasScope(scope string) bool {
	if p == nil {
		return false
	}
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// CreateParams holds the parameters for creating a new Personal Access Token.
type CreateParams struct {
	TenantID  int64
	MailboxID int64
	UserID    int64
	Name      string
	Scopes    []string
	ExpiresAt *time.Time
}

// CreateResult contains the created PAT metadata and the one-time plaintext token.
type CreateResult struct {
	Token     *PAT
	Plaintext string
}

// Store defines the persistence contract for Personal Access Tokens.
type Store interface {
	Create(ctx context.Context, rec *Record) (*Record, error)
	GetByPrefix(ctx context.Context, prefix string) (*Record, error)
	Revoke(ctx context.Context, id int64, revokedAt time.Time) error
	TouchLastUsed(ctx context.Context, id int64, usedAt time.Time) error
}

// Service manages urp_ Personal Access Token creation, verification, and revocation.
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

// NewService constructs a PAT Service with the given Store and server pepper.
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

// Create validates parameters, generates a urp_<10-char-prefix>_<32-char-random> token,
// persists its salted SHA-256 hash, and returns the plaintext token once.
func (s *Service) Create(ctx context.Context, params CreateParams) (*CreateResult, error) {
	if err := validateCreateParams(params, s.now()); err != nil {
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
	tokenHash := hashToken(plaintext, s.pepper)

	now := s.now()
	rec := &Record{
		TenantID:  params.TenantID,
		MailboxID: params.MailboxID,
		UserID:    params.UserID,
		Name:      strings.TrimSpace(params.Name),
		Prefix:    prefix,
		TokenHash: tokenHash,
		Scopes:    normalizeScopes(params.Scopes),
		ExpiresAt: cloneTimePtr(params.ExpiresAt),
		CreatedAt: now,
	}

	created, err := s.store.Create(ctx, rec)
	if err != nil {
		return nil, err
	}

	return &CreateResult{
		Token:     toPAT(created),
		Plaintext: plaintext,
	}, nil
}

// Verify validates the raw token format, checks revocation and expiration,
// and verifies the salted SHA-256 hash in constant time.
func (s *Service) Verify(ctx context.Context, rawToken string) (*PAT, error) {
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
	if subtle.ConstantTimeCompare([]byte(expectedHash), []byte(rec.TokenHash)) != 1 {
		return nil, ErrInvalidToken
	}

	now := s.now()
	if rec.RevokedAt != nil {
		return nil, ErrTokenRevoked
	}
	if rec.ExpiresAt != nil && !now.Before(*rec.ExpiresAt) {
		return nil, ErrTokenExpired
	}

	if err := s.store.TouchLastUsed(ctx, rec.ID, now); err == nil {
		t := now
		rec.LastUsedAt = &t
	}
	return toPAT(rec), nil
}

// VerifyForMailbox verifies the token and enforces that it is bound to the given tenant and mailbox.
func (s *Service) VerifyForMailbox(ctx context.Context, rawToken string, tenantID, mailboxID int64) (*PAT, error) {
	if tenantID <= 0 || mailboxID <= 0 {
		return nil, ErrInvalidInput
	}
	tok, err := s.Verify(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	if !tok.BelongsTo(tenantID, mailboxID) {
		return nil, ErrOwnerMismatch
	}
	return tok, nil
}

// Revoke marks a Personal Access Token as revoked at the current time.
func (s *Service) Revoke(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalidInput
	}
	return s.store.Revoke(ctx, id, s.now())
}

type patTenantRevoker interface {
	RevokeForTenant(ctx context.Context, tenantID, id int64, revokedAt time.Time) error
}

type patMailboxRevoker interface {
	RevokeForMailbox(ctx context.Context, tenantID, mailboxID, id int64, revokedAt time.Time) error
}

// RevokeForTenant revokes a PAT only if it belongs to tenantID.
func (s *Service) RevokeForTenant(ctx context.Context, tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return ErrInvalidInput
	}
	if tr, ok := s.store.(patTenantRevoker); ok {
		return tr.RevokeForTenant(ctx, tenantID, id, s.now())
	}
	if lister, ok := s.store.(patLister); ok {
		recs, err := lister.List(ctx, tenantID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r != nil && r.ID == id && r.TenantID == tenantID {
				return s.store.Revoke(ctx, id, s.now())
			}
		}
		return ErrNotFound
	}
	return ErrNotFound
}

// RevokeForMailbox revokes a PAT only if it belongs to tenantID and mailboxID.
func (s *Service) RevokeForMailbox(ctx context.Context, tenantID, mailboxID, id int64) error {
	if tenantID <= 0 || mailboxID <= 0 || id <= 0 {
		return ErrInvalidInput
	}
	if mr, ok := s.store.(patMailboxRevoker); ok {
		return mr.RevokeForMailbox(ctx, tenantID, mailboxID, id, s.now())
	}
	if lister, ok := s.store.(patLister); ok {
		recs, err := lister.List(ctx, tenantID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r != nil && r.ID == id && r.TenantID == tenantID && r.MailboxID == mailboxID {
				return s.store.Revoke(ctx, id, s.now())
			}
		}
		return ErrNotFound
	}
	return ErrNotFound
}

type patLister interface {
	List(ctx context.Context, tenantID int64) ([]*Record, error)
}

// List returns Personal Access Tokens for tenantID when supported by the backing store.
func (s *Service) List(ctx context.Context, tenantID int64) ([]*PAT, error) {
	lister, ok := s.store.(patLister)
	if !ok {
		return nil, nil
	}
	recs, err := lister.List(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]*PAT, 0, len(recs))
	for _, r := range recs {
		out = append(out, toPAT(r))
	}
	return out, nil
}

func validateCreateParams(p CreateParams, now time.Time) error {
	if p.TenantID <= 0 || p.MailboxID <= 0 || p.UserID <= 0 || strings.TrimSpace(p.Name) == "" {
		return ErrInvalidInput
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}
	for _, raw := range p.Scopes {
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("%w: empty scope", ErrInvalidInput)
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

func toPAT(rec *Record) *PAT {
	if rec == nil {
		return nil
	}
	return &PAT{
		ID:         rec.ID,
		TenantID:   rec.TenantID,
		MailboxID:  rec.MailboxID,
		UserID:     rec.UserID,
		Name:       rec.Name,
		Prefix:     rec.Prefix,
		Scopes:     append([]string(nil), rec.Scopes...),
		ExpiresAt:  cloneTimePtr(rec.ExpiresAt),
		RevokedAt:  cloneTimePtr(rec.RevokedAt),
		LastUsedAt: cloneTimePtr(rec.LastUsedAt),
		CreatedAt:  rec.CreatedAt,
	}
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
