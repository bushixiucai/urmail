// Package inbound implements tenant-scoped inbound route matching, parsed
// webhook payload generation, and short-lived HMAC-signed raw MIME URLs.
package inbound

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	netmail "net/mail"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Inbound route actions, event types, and token defaults.
const (
	ActionWebhookOnly       = "webhook_only"
	ActionWebhookAndDeliver = "webhook_and_deliver"

	EventInboundMessageReceivedV1 = "inbound.message.received.v1"

	DefaultRawURLTTL = 15 * time.Minute
)

// Inbound routing sentinel errors.
var (
	ErrMissingStore     = errors.New("inbound: route store must not be nil")
	ErrEmptySigningKey  = errors.New("inbound: raw url signing key must not be empty")
	ErrInvalidMessage   = errors.New("inbound: invalid inbound message")
	ErrInvalidToken     = errors.New("inbound: invalid raw mime token")
	ErrExpiredToken     = errors.New("inbound: expired raw mime token")
	ErrInvalidSignature = errors.New("inbound: invalid raw mime token signature")
)

// Route represents an enabled row in messaging.inbound_routes.
type Route struct {
	ID         int64
	TenantID   int64
	DomainID   int64
	Pattern    string
	Action     string
	WebhookURL string
	Enabled    bool
}

// RouteStore lists active inbound routes for a tenant.
type RouteStore interface {
	ListEnabledRoutes(ctx context.Context, tenantID int64) ([]Route, error)
}

// InboundMessage represents a parsed inbound email awaiting route evaluation.
type InboundMessage struct { //nolint:revive // public API type name kept for compatibility
	TenantID     int64
	MessageID    string
	From         string
	To           string
	Subject      string
	TextBody     string
	HTMLBody     string
	Headers      map[string]string
	RawObjectKey string
	ReceivedAt   time.Time
}

// WebhookPayload is the JSON body delivered to a matched route's webhook URL.
type WebhookPayload struct {
	EventType           string            `json:"event_type"`
	RouteID             int64             `json:"route_id"`
	TenantID            int64             `json:"tenant_id"`
	MessageID           string            `json:"message_id"`
	From                string            `json:"from"`
	To                  string            `json:"to"`
	Subject             string            `json:"subject"`
	TextBody            string            `json:"text_body,omitempty"`
	HTMLBody            string            `json:"html_body,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	RawMIMEURL          string            `json:"raw_mime_url,omitempty"`
	RawMIMEURLExpiresAt time.Time         `json:"raw_mime_url_expires_at,omitempty"`
	ReceivedAt          time.Time         `json:"received_at"`
}

// RawMIMETokenClaims represents the signed claims inside a short-lived raw
// MIME download token.
type RawMIMETokenClaims struct {
	TenantID     int64  `json:"tid"`
	MessageID    string `json:"mid"`
	RawObjectKey string `json:"key"`
	ExpiresAt    int64  `json:"exp"`
}

// RouteResult is the outcome of evaluating an inbound message against tenant routes.
type RouteResult struct {
	Matched          bool
	Route            *Route
	WebhookURL       string
	Payload          WebhookPayload
	PayloadJSON      []byte
	RawMIMEURL       string
	RawMIMEToken     string
	DeliverToMailbox bool
}

// Options configures an inbound Router.
type Options struct {
	Store         RouteStore
	SigningSecret []byte
	RawBaseURL    string
	RawURLTTL     time.Duration
	Clock         func() time.Time
}

// Router matches inbound recipients against tenant routes and builds signed
// webhook payloads.
type Router struct {
	store      RouteStore
	secret     []byte
	rawBaseURL string
	rawURLTTL  time.Duration
	now        func() time.Time
}

// NewRouter constructs an inbound Router.
func NewRouter(opts Options) (*Router, error) {
	if opts.Store == nil {
		return nil, ErrMissingStore
	}
	if len(opts.SigningSecret) == 0 {
		return nil, ErrEmptySigningKey
	}
	secretCopy := make([]byte, len(opts.SigningSecret))
	copy(secretCopy, opts.SigningSecret)

	ttl := opts.RawURLTTL
	if ttl <= 0 {
		ttl = DefaultRawURLTTL
	}
	now := opts.Clock
	if now == nil {
		now = time.Now
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.RawBaseURL), "/")
	if baseURL == "" {
		baseURL = "https://localhost"
	}

	return &Router{
		store:      opts.Store,
		secret:     secretCopy,
		rawBaseURL: baseURL,
		rawURLTTL:  ttl,
		now:        now,
	}, nil
}

// Route evaluates msg against the tenant's enabled inbound_routes.
// If no route matches, Matched is false and DeliverToMailbox is true.
func (r *Router) Route(ctx context.Context, msg InboundMessage) (RouteResult, error) {
	if msg.TenantID <= 0 {
		return RouteResult{}, fmt.Errorf("%w: tenant_id must be positive", ErrInvalidMessage)
	}
	recipient, err := normalizeRecipient(msg.To)
	if err != nil {
		return RouteResult{}, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}

	routes, err := r.store.ListEnabledRoutes(ctx, msg.TenantID)
	if err != nil {
		return RouteResult{}, fmt.Errorf("inbound: list routes: %w", err)
	}

	matched := selectBestRoute(recipient, routes)
	if matched == nil {
		return RouteResult{
			Matched:          false,
			DeliverToMailbox: true,
		}, nil
	}

	now := r.now().UTC()
	receivedAt := msg.ReceivedAt.UTC()
	if receivedAt.IsZero() {
		receivedAt = now
	}
	expiresAt := now.Add(r.rawURLTTL)

	token, err := r.SignRawMIMEToken(RawMIMETokenClaims{
		TenantID:     msg.TenantID,
		MessageID:    msg.MessageID,
		RawObjectKey: msg.RawObjectKey,
		ExpiresAt:    expiresAt.Unix(),
	})
	if err != nil {
		return RouteResult{}, fmt.Errorf("inbound: sign raw mime token: %w", err)
	}

	rawURL := fmt.Sprintf("%s/api/open/v1/inbound/raw?token=%s", r.rawBaseURL, url.QueryEscape(token))
	payload := WebhookPayload{
		EventType:           EventInboundMessageReceivedV1,
		RouteID:             matched.ID,
		TenantID:            msg.TenantID,
		MessageID:           msg.MessageID,
		From:                msg.From,
		To:                  recipient,
		Subject:             msg.Subject,
		TextBody:            msg.TextBody,
		HTMLBody:            msg.HTMLBody,
		Headers:             msg.Headers,
		RawMIMEURL:          rawURL,
		RawMIMEURLExpiresAt: expiresAt,
		ReceivedAt:          receivedAt,
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return RouteResult{}, fmt.Errorf("inbound: marshal payload: %w", err)
	}

	routeCopy := *matched
	return RouteResult{
		Matched:          true,
		Route:            &routeCopy,
		WebhookURL:       matched.WebhookURL,
		Payload:          payload,
		PayloadJSON:      payloadJSON,
		RawMIMEURL:       rawURL,
		RawMIMEToken:     token,
		DeliverToMailbox: matched.Action == ActionWebhookAndDeliver,
	}, nil
}

// SignRawMIMEToken creates an HMAC-SHA256 signed token for downloading raw MIME.
func (r *Router) SignRawMIMEToken(claims RawMIMETokenClaims) (string, error) {
	if len(r.secret) == 0 {
		return "", ErrEmptySigningKey
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := computeHMAC(r.secret, payloadB64)
	return payloadB64 + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyRawMIMEToken verifies signature and expiration of a raw MIME token.
func (r *Router) VerifyRawMIMEToken(token string, now time.Time) (RawMIMETokenClaims, error) {
	if len(r.secret) == 0 {
		return RawMIMETokenClaims{}, ErrEmptySigningKey
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return RawMIMETokenClaims{}, ErrInvalidToken
	}

	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return RawMIMETokenClaims{}, ErrInvalidToken
	}
	expectedSig := computeHMAC(r.secret, parts[0])
	if !hmac.Equal(gotSig, expectedSig) {
		return RawMIMETokenClaims{}, ErrInvalidSignature
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return RawMIMETokenClaims{}, ErrInvalidToken
	}
	var claims RawMIMETokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return RawMIMETokenClaims{}, ErrInvalidToken
	}
	if claims.ExpiresAt <= now.UTC().Unix() {
		return RawMIMETokenClaims{}, ErrExpiredToken
	}
	return claims, nil
}

func computeHMAC(secret []byte, data string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

type routeMatch struct {
	route       Route
	specificity int
	literalLen  int
}

func selectBestRoute(recipient string, routes []Route) *Route {
	var matches []routeMatch
	for _, rt := range routes {
		if !rt.Enabled {
			continue
		}
		spec, litLen, ok := matchPattern(recipient, rt.Pattern)
		if ok {
			matches = append(matches, routeMatch{
				route:       rt,
				specificity: spec,
				literalLen:  litLen,
			})
		}
	}
	if len(matches) == 0 {
		return nil
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].specificity != matches[j].specificity {
			return matches[i].specificity > matches[j].specificity
		}
		if matches[i].literalLen != matches[j].literalLen {
			return matches[i].literalLen > matches[j].literalLen
		}
		return matches[i].route.ID < matches[j].route.ID
	})
	best := matches[0].route
	return &best
}

// matchPattern matches recipient against pattern and returns specificity rank:
// 4 = exact, 3 = prefix*@domain, 2 = *@domain, 1 = general wildcard.
func matchPattern(recipient, rawPattern string) (int, int, bool) {
	pattern := strings.ToLower(strings.TrimSpace(rawPattern))
	if pattern == "" {
		return 0, 0, false
	}

	if !strings.Contains(pattern, "*") {
		return 4, len(pattern), recipient == pattern
	}

	literalLen := len(strings.ReplaceAll(pattern, "*", ""))

	// Check *@domain or prefix*@domain
	if atIdx := strings.IndexByte(pattern, '@'); atIdx >= 0 {
		patLocal := pattern[:atIdx]
		patDomain := pattern[atIdx+1:]
		recAt := strings.IndexByte(recipient, '@')
		if recAt < 0 {
			return 0, 0, false
		}
		recLocal := recipient[:recAt]
		recDomain := recipient[recAt+1:]

		if !strings.Contains(patDomain, "*") && recDomain == patDomain {
			if patLocal == "*" {
				return 2, literalLen, true
			}
			if strings.HasSuffix(patLocal, "*") && strings.Count(patLocal, "*") == 1 {
				prefix := strings.TrimSuffix(patLocal, "*")
				if strings.HasPrefix(recLocal, prefix) {
					return 3, literalLen, true
				}
				return 0, 0, false
			}
		}
	}

	if wildcardMatch(pattern, recipient) {
		return 1, literalLen, true
	}
	return 0, 0, false
}

// wildcardMatch performs glob matching where '*' matches zero or more characters.
func wildcardMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		idx := strings.Index(s, parts[i])
		if idx < 0 {
			return false
		}
		s = s[idx+len(parts[i]):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}

func normalizeRecipient(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty recipient")
	}
	parsed, err := netmail.ParseAddress(trimmed)
	if err != nil {
		return "", err
	}
	addr := strings.ToLower(strings.TrimSpace(parsed.Address))
	if !strings.Contains(addr, "@") {
		return "", errors.New("missing @")
	}
	return addr, nil
}
