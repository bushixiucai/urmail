// Package principal implements signed internal principal tokens and
// authorization helpers for service-to-service identity propagation.
package principal

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultTTL is the default lifetime of a signed internal principal token.
	DefaultTTL = 60 * time.Second

	// AuthType values carried in Principal.AuthType.

	// AuthTypeSession identifies a cookie-based session principal.
	AuthTypeSession = "session"
	// AuthTypeAPIKey identifies an API key principal.
	AuthTypeAPIKey = "api_key"
	// AuthTypePAT identifies a personal access token principal.
	AuthTypePAT = "pat"
	// AuthTypeOAuth identifies an OAuth 2.1 access token principal.
	AuthTypeOAuth = "oauth"

	// SubTypeAdmin identifies an admin console principal.
	SubTypeAdmin = "admin"
	// SubTypeMailbox identifies a mailbox user principal.
	SubTypeMailbox = "mailbox"

	// RolePlatformAdmin identifies a platform-level administrator principal.
	RolePlatformAdmin = "platform_admin"
)

// Sentinel errors returned during principal token signing and verification.
var (
	ErrInvalidToken     = errors.New("principal: invalid token")
	ErrExpiredToken     = errors.New("principal: token expired")
	ErrNotYetValid      = errors.New("principal: token not yet valid")
	ErrInvalidSignature = errors.New("principal: invalid signature")
	ErrUnknownKeyID     = errors.New("principal: unknown key id")
	ErrInvalidSigner    = errors.New("principal: invalid signer configuration")
	ErrTenantMismatch   = errors.New("principal: tenant mismatch")
	ErrPlatformRequired = errors.New("principal: platform role required")
)

// Principal represents the authenticated identity propagated from the gateway
// to downstream services.
type Principal struct {
	TenantID          int64    `json:"tenant_id,omitempty"`
	UserID            int64    `json:"user_id,omitempty"`
	MailboxID         int64    `json:"mailbox_id,omitempty"`
	SubType           string   `json:"sub_type,omitempty"`
	AccountProfileID  int64    `json:"account_profile_id,omitempty"`
	IsSuperAdmin      bool     `json:"is_super_admin,omitempty"`
	DomainScope       string   `json:"domain_scope,omitempty"`
	AllowedDomainIDs  []int64  `json:"allowed_domain_ids,omitempty"`
	Role              string   `json:"role,omitempty"`
	Scopes            []string `json:"scopes,omitempty"`
	AuthType          string   `json:"auth_type,omitempty"`
	CredentialVersion int64    `json:"credential_version,omitempty"`
	IssuedAt          int64    `json:"iat"`
	ExpiresAt         int64    `json:"exp"`
	JTI               string   `json:"jti"`
}

// Signer signs and verifies internal principal tokens.
type Signer interface {
	Sign(p Principal) (string, error)
	Verify(token string, now time.Time) (Principal, error)
}

type tokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid,omitempty"`
}

// HMACSigner signs and verifies Principal tokens using HMAC-SHA256.
type HMACSigner struct {
	keyID        string
	secret       []byte
	fallbackKeys map[string][]byte
	ttl          time.Duration
	now          func() time.Time
}

// HMACSignerOption configures an HMACSigner.
type HMACSignerOption func(*HMACSigner)

// WithTTL sets the default token TTL used when Principal.ExpiresAt is zero.
func WithTTL(ttl time.Duration) HMACSignerOption {
	return func(s *HMACSigner) {
		if ttl > 0 {
			s.ttl = ttl
		}
	}
}

// WithClock overrides the clock used by Sign when Principal.IssuedAt is zero.
func WithClock(now func() time.Time) HMACSignerOption {
	return func(s *HMACSigner) {
		if now != nil {
			s.now = now
		}
	}
}

// WithFallbackKeys registers additional verification-only keys by key ID to
// support zero-downtime key rotation.
func WithFallbackKeys(keys map[string][]byte) HMACSignerOption {
	return func(s *HMACSigner) {
		if len(keys) == 0 {
			return
		}
		s.fallbackKeys = make(map[string][]byte, len(keys))
		for k, v := range keys {
			cp := make([]byte, len(v))
			copy(cp, v)
			s.fallbackKeys[k] = cp
		}
	}
}

// NewHMACSigner constructs an HMAC-SHA256 Signer with the given key ID and secret.
func NewHMACSigner(keyID string, secret []byte, opts ...HMACSignerOption) (*HMACSigner, error) {
	if len(secret) == 0 {
		return nil, fmt.Errorf("%w: empty secret", ErrInvalidSigner)
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)

	s := &HMACSigner{
		keyID:  keyID,
		secret: cp,
		ttl:    DefaultTTL,
		now:    time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Sign serializes and signs p into a compact token.
func (s *HMACSigner) Sign(p Principal) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrInvalidSigner
	}
	now := s.now().UTC()
	if p.IssuedAt == 0 {
		p.IssuedAt = now.Unix()
	}
	if p.ExpiresAt == 0 {
		p.ExpiresAt = p.IssuedAt + int64(s.ttl.Seconds())
	}
	if p.JTI == "" {
		p.JTI = uuid.NewString()
	}

	hdrBytes, err := json.Marshal(tokenHeader{Alg: "HS256", Kid: s.keyID})
	if err != nil {
		return "", fmt.Errorf("principal: marshal header: %w", err)
	}
	payloadBytes, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("principal: marshal payload: %w", err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes)

	sig := computeHMAC(s.secret, signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Verify validates the token signature, key ID, and timestamps against now.
func (s *HMACSigner) Verify(token string, now time.Time) (Principal, error) {
	if s == nil || len(s.secret) == 0 {
		return Principal{}, ErrInvalidSigner
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return Principal{}, ErrInvalidToken
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Principal{}, ErrInvalidToken
	}
	var hdr tokenHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return Principal{}, ErrInvalidToken
	}
	if hdr.Alg != "HS256" {
		return Principal{}, ErrInvalidToken
	}

	key, ok := s.lookupKey(hdr.Kid)
	if !ok {
		return Principal{}, ErrUnknownKeyID
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Principal{}, ErrInvalidToken
	}
	expected := computeHMAC(key, parts[0]+"."+parts[1])
	if !hmac.Equal(sigBytes, expected) {
		return Principal{}, ErrInvalidSignature
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Principal{}, ErrInvalidToken
	}
	var p Principal
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return Principal{}, ErrInvalidToken
	}

	nowUnix := now.Unix()
	if p.IssuedAt <= 0 || p.ExpiresAt <= 0 {
		return Principal{}, ErrInvalidToken
	}
	if p.IssuedAt > nowUnix {
		return Principal{}, ErrNotYetValid
	}
	if nowUnix >= p.ExpiresAt {
		return Principal{}, ErrExpiredToken
	}

	return p, nil
}

func (s *HMACSigner) lookupKey(kid string) ([]byte, bool) {
	if kid == s.keyID {
		return s.secret, true
	}
	if s.fallbackKeys != nil {
		if k, ok := s.fallbackKeys[kid]; ok && len(k) > 0 {
			return k, true
		}
	}
	return nil, false
}

func computeHMAC(secret []byte, input string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(input))
	return mac.Sum(nil)
}

type contextKey struct{}

// WithContext returns a child context carrying p.
func WithContext(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, p)
}

// FromContext extracts the Principal from ctx, if present.
func FromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(contextKey{}).(Principal)
	return p, ok
}

// HasScope reports whether p grants the requested scope, supporting exact
// matches, "*" global wildcard, and "resource:*" prefix wildcards.
func (p Principal) HasScope(scope string) bool {
	if scope == "" {
		return false
	}
	for _, granted := range p.Scopes {
		if granted == "*" || granted == scope {
			return true
		}
		if strings.HasSuffix(granted, ":*") {
			prefix := strings.TrimSuffix(granted, "*")
			if strings.HasPrefix(scope, prefix) {
				return true
			}
		}
	}
	return false
}

// RequireTenant verifies that p is bound to tenantID.
func (p Principal) RequireTenant(tenantID int64) error {
	if tenantID <= 0 || p.TenantID <= 0 || p.TenantID != tenantID {
		return ErrTenantMismatch
	}
	return nil
}

// RequirePlatform verifies that p holds platform-level authority.
func (p Principal) RequirePlatform() error {
	if p.Role == RolePlatformAdmin || p.HasScope("platform:*") {
		return nil
	}
	return ErrPlatformRequired
}
