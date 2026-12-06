// Package resourcetoken provides HMAC-SHA256 signed short-lived tokens for
// sandboxed resource URLs (inline images, large attachments) and one-time
// anti-replay WebSocket/SSE stream tickets bound to an Origin.
package resourcetoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultResourceTTL is the default lifetime for signed resource URL tokens.
	DefaultResourceTTL = 5 * time.Minute

	// DefaultTicketTTL is the default lifetime for one-time WS/SSE stream tickets.
	DefaultTicketTTL = 30 * time.Second
)

// ResourceType values for ResourceClaims.ResourceType.
const (
	ResourceTypeAttachment = "attachment"
	ResourceTypeInlineCID  = "inline_cid"
	ResourceTypeExport     = "export"

	tokenKindResource = "res"
	tokenKindTicket   = "wst"
)

// Sentinel errors returned by Signer and TicketStore.
var (
	ErrInvalidConfig    = errors.New("resourcetoken: invalid signer configuration")
	ErrInvalidToken     = errors.New("resourcetoken: invalid token")
	ErrInvalidSignature = errors.New("resourcetoken: invalid signature")
	ErrExpiredToken     = errors.New("resourcetoken: token expired")
	ErrNotYetValid      = errors.New("resourcetoken: token not yet valid")
	ErrResourceMismatch = errors.New("resourcetoken: resource mismatch")
	ErrOriginMismatch   = errors.New("resourcetoken: origin mismatch")
	ErrTicketReplayed   = errors.New("resourcetoken: stream ticket already consumed")
)

// ResourceClaims binds a short-lived resource URL token to a specific profile
// or mailbox and resource identifier.
type ResourceClaims struct {
	ProfileID    int64  `json:"profile_id,omitempty"`
	MailboxID    int64  `json:"mailbox_id,omitempty"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	IssuedAt     int64  `json:"iat"`
	ExpiresAt    int64  `json:"exp"`
}

// StreamTicket represents a one-time WS/SSE handshake ticket bound to an Origin
// and protected against replay via JTI.
type StreamTicket struct {
	JTI              string `json:"jti"`
	SubType          string `json:"sub_type"`
	UserID           int64  `json:"user_id,omitempty"`
	MailboxID        int64  `json:"mailbox_id,omitempty"`
	AccountProfileID int64  `json:"account_profile_id,omitempty"`
	Origin           string `json:"origin"`
	IssuedAt         int64  `json:"iat"`
	ExpiresAt        int64  `json:"exp"`
}

// ReplayStore tracks consumed stream ticket JTIs to enforce single-use semantics.
type ReplayStore interface {
	Consume(jti string, expiresAt time.Time, now time.Time) bool
}

// MemoryReplayStore is an in-memory, thread-safe ReplayStore with lazy expiry pruning.
type MemoryReplayStore struct {
	mu      sync.Mutex
	entries map[string]int64
}

// NewMemoryReplayStore constructs an empty MemoryReplayStore.
func NewMemoryReplayStore() *MemoryReplayStore {
	return &MemoryReplayStore{
		entries: make(map[string]int64),
	}
}

// Consume records jti until expiresAt. It returns true on first use and false
// if jti has already been consumed and has not yet expired.
func (s *MemoryReplayStore) Consume(jti string, expiresAt time.Time, now time.Time) bool {
	if s == nil || jti == "" {
		return false
	}
	nowUnix := now.Unix()
	expUnix := expiresAt.Unix()

	s.mu.Lock()
	defer s.mu.Unlock()

	for k, exp := range s.entries {
		if nowUnix >= exp {
			delete(s.entries, k)
		}
	}
	if _, exists := s.entries[jti]; exists {
		return false
	}
	s.entries[jti] = expUnix
	return true
}

type tokenHeader struct {
	Alg  string `json:"alg"`
	Kind string `json:"typ"`
}

// Signer issues and verifies signed resource URL tokens and one-time stream tickets.
type Signer struct {
	secret      []byte
	resourceTTL time.Duration
	ticketTTL   time.Duration
	replay      ReplayStore
	now         func() time.Time
}

// Option configures a Signer.
type Option func(*Signer)

// WithResourceTTL sets the default TTL for resource URL tokens.
func WithResourceTTL(ttl time.Duration) Option {
	return func(s *Signer) {
		if ttl > 0 {
			s.resourceTTL = ttl
		}
	}
}

// WithTicketTTL sets the default TTL for WS/SSE stream tickets.
func WithTicketTTL(ttl time.Duration) Option {
	return func(s *Signer) {
		if ttl > 0 {
			s.ticketTTL = ttl
		}
	}
}

// WithReplayStore overrides the ReplayStore used for stream ticket consumption.
func WithReplayStore(store ReplayStore) Option {
	return func(s *Signer) {
		if store != nil {
			s.replay = store
		}
	}
}

// WithClock overrides the clock used by Signer when issuing tokens.
func WithClock(now func() time.Time) Option {
	return func(s *Signer) {
		if now != nil {
			s.now = now
		}
	}
}

// NewSigner creates a new HMAC-SHA256 Signer.
func NewSigner(secret []byte, opts ...Option) (*Signer, error) {
	if len(secret) == 0 {
		return nil, fmt.Errorf("%w: empty secret", ErrInvalidConfig)
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)

	s := &Signer{
		secret:      cp,
		resourceTTL: DefaultResourceTTL,
		ticketTTL:   DefaultTicketTTL,
		replay:      NewMemoryReplayStore(),
		now:         time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// SignResource issues a short-lived signed token for a sandboxed resource URL.
func (s *Signer) SignResource(claims ResourceClaims) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrInvalidConfig
	}
	if claims.ResourceType == "" || claims.ResourceID == "" {
		return "", fmt.Errorf("%w: missing resource type or id", ErrInvalidToken)
	}
	if claims.ProfileID <= 0 && claims.MailboxID <= 0 {
		return "", fmt.Errorf("%w: missing profile_id or mailbox_id", ErrInvalidToken)
	}

	now := s.now().UTC()
	if claims.IssuedAt == 0 {
		claims.IssuedAt = now.Unix()
	}
	if claims.ExpiresAt == 0 {
		claims.ExpiresAt = claims.IssuedAt + int64(s.resourceTTL.Seconds())
	}

	return s.signPayload(tokenKindResource, claims)
}

// VerifyResource validates a signed resource URL token against now.
func (s *Signer) VerifyResource(token string, now time.Time) (ResourceClaims, error) {
	var claims ResourceClaims
	if err := s.verifyPayload(token, tokenKindResource, now, &claims); err != nil {
		return ResourceClaims{}, err
	}
	if claims.ResourceType == "" || claims.ResourceID == "" {
		return ResourceClaims{}, ErrInvalidToken
	}
	if claims.ProfileID <= 0 && claims.MailboxID <= 0 {
		return ResourceClaims{}, ErrInvalidToken
	}
	if err := validateTimestamps(claims.IssuedAt, claims.ExpiresAt, now); err != nil {
		return ResourceClaims{}, err
	}
	return claims, nil
}

// VerifyResourceTarget validates a resource token and asserts that it matches
// the expected resourceType and resourceID.
func (s *Signer) VerifyResourceTarget(token, resourceType, resourceID string, now time.Time) (ResourceClaims, error) {
	claims, err := s.VerifyResource(token, now)
	if err != nil {
		return ResourceClaims{}, err
	}
	if claims.ResourceType != resourceType || claims.ResourceID != resourceID {
		return ResourceClaims{}, ErrResourceMismatch
	}
	return claims, nil
}

// SignStreamTicket issues a short-lived, single-use WS/SSE stream ticket bound
// to ticket.Origin and ticket.SubType.
func (s *Signer) SignStreamTicket(ticket StreamTicket) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrInvalidConfig
	}
	if ticket.SubType == "" || strings.TrimSpace(ticket.Origin) == "" {
		return "", fmt.Errorf("%w: missing sub_type or origin", ErrInvalidToken)
	}

	ticket.Origin = normalizeOrigin(ticket.Origin)
	now := s.now().UTC()
	if ticket.IssuedAt == 0 {
		ticket.IssuedAt = now.Unix()
	}
	if ticket.ExpiresAt == 0 {
		ticket.ExpiresAt = ticket.IssuedAt + int64(s.ticketTTL.Seconds())
	}
	if ticket.JTI == "" {
		ticket.JTI = uuid.NewString()
	}

	return s.signPayload(tokenKindTicket, ticket)
}

// ConsumeStreamTicket validates a stream ticket's signature, timestamps,
// Origin binding, and single-use JTI replay protection.
func (s *Signer) ConsumeStreamTicket(token, requestOrigin string, now time.Time) (StreamTicket, error) {
	var ticket StreamTicket
	if err := s.verifyPayload(token, tokenKindTicket, now, &ticket); err != nil {
		return StreamTicket{}, err
	}
	if ticket.JTI == "" || ticket.SubType == "" || ticket.Origin == "" {
		return StreamTicket{}, ErrInvalidToken
	}
	if err := validateTimestamps(ticket.IssuedAt, ticket.ExpiresAt, now); err != nil {
		return StreamTicket{}, err
	}
	normReq := normalizeOrigin(requestOrigin)
	if normReq == "" || normReq != normalizeOrigin(ticket.Origin) {
		return StreamTicket{}, ErrOriginMismatch
	}
	if s.replay == nil || !s.replay.Consume(ticket.JTI, time.Unix(ticket.ExpiresAt, 0), now) {
		return StreamTicket{}, ErrTicketReplayed
	}
	return ticket, nil
}

func (s *Signer) signPayload(kind string, payload any) (string, error) {
	hdrBytes, err := json.Marshal(tokenHeader{Alg: "HS256", Kind: kind})
	if err != nil {
		return "", fmt.Errorf("resourcetoken: marshal header: %w", err)
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("resourcetoken: marshal payload: %w", err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := computeHMAC(s.secret, signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *Signer) verifyPayload(token, expectedKind string, _ time.Time, dst any) error {
	if s == nil || len(s.secret) == 0 {
		return ErrInvalidConfig
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return ErrInvalidToken
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrInvalidToken
	}
	var hdr tokenHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return ErrInvalidToken
	}
	if hdr.Alg != "HS256" || hdr.Kind != expectedKind {
		return ErrInvalidToken
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return ErrInvalidToken
	}
	expected := computeHMAC(s.secret, parts[0]+"."+parts[1])
	if !hmac.Equal(sigBytes, expected) {
		return ErrInvalidSignature
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrInvalidToken
	}
	if err := json.Unmarshal(payloadBytes, dst); err != nil {
		return ErrInvalidToken
	}
	return nil
}

func validateTimestamps(issuedAt, expiresAt int64, now time.Time) error {
	nowUnix := now.Unix()
	if issuedAt <= 0 || expiresAt <= 0 {
		return ErrInvalidToken
	}
	if issuedAt > nowUnix {
		return ErrNotYetValid
	}
	if nowUnix >= expiresAt {
		return ErrExpiredToken
	}
	return nil
}

func normalizeOrigin(origin string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
}

func computeHMAC(secret []byte, input string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(input))
	return mac.Sum(nil)
}
