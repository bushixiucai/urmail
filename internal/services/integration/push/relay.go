// Package push implements privacy-preserving wake-only push notification
// adapters for /api/client/v1: an opt-in stateless wake relay client, a
// UnifiedPush adapter, and BYO APNs/FCM adapter interfaces.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// WakeEventType is the only allowed event type in wake push payloads.
	WakeEventType = "wake"
)

// Supported push provider identifiers.
const (
	ProviderNone        = "none"
	ProviderRelay       = "relay"
	ProviderUnifiedPush = "unifiedpush"
	ProviderAPNs        = "apns"
	ProviderFCM         = "fcm"
)

// Sentinel errors returned by push relay and adapters.
var (
	ErrRelayDisabled       = errors.New("push: stateless wake relay is disabled by administrator")
	ErrInvalidConfig       = errors.New("push: invalid push configuration")
	ErrInvalidPayload      = errors.New("push: invalid wake payload")
	ErrInvalidTarget       = errors.New("push: invalid push target")
	ErrUnsupportedProvider = errors.New("push: unsupported push provider")
	ErrDeliveryFailed      = errors.New("push: wake delivery failed")
)

// WakePayload is the strictly minimal, zero-content wake signal permitted to
// leave the self-hosted instance. It MUST NEVER contain subject, sender,
// body, snippet, folder, or message identifiers.
type WakePayload struct {
	Type             string `json:"type"`
	AccountProfileID int64  `json:"account_profile_id"`
	TS               int64  `json:"ts"`
}

// ValidateWakePayload enforces that payload is a valid wake-only signal.
func ValidateWakePayload(p WakePayload) error {
	if p.Type != WakeEventType {
		return fmt.Errorf("%w: type must be %q", ErrInvalidPayload, WakeEventType)
	}
	if p.AccountProfileID <= 0 {
		return fmt.Errorf("%w: account_profile_id must be positive", ErrInvalidPayload)
	}
	if p.TS <= 0 {
		return fmt.Errorf("%w: ts must be positive", ErrInvalidPayload)
	}
	return nil
}

// MarshalWakePayload validates and serializes ONLY the three allowed fields
// (type, account_profile_id, ts) into JSON.
func MarshalWakePayload(p WakePayload) ([]byte, error) {
	if err := ValidateWakePayload(p); err != nil {
		return nil, err
	}
	// Construct a fresh struct literal to guarantee no extra fields can leak.
	clean := WakePayload{
		Type:             WakeEventType,
		AccountProfileID: p.AccountProfileID,
		TS:               p.TS,
	}
	return json.Marshal(clean)
}

// DeviceTarget describes a registered client device's push destination.
type DeviceTarget struct {
	DeviceID         string
	Provider         string
	PushToken        string
	EndpointURL      string
	AccountProfileID int64
}

// Config configures the stateless wake push relay.
type Config struct {
	// RelayEnabled is the explicit administrator opt-in switch. When false,
	// RelayClient refuses to send any request to the central relay.
	RelayEnabled   bool
	RelayEndpoint  string
	RelayAuthToken string
	HTTPClient     *http.Client
}

// Adapter delivers a zero-content wake signal to a specific push provider.
type Adapter interface {
	Name() string
	SendWake(ctx context.Context, target DeviceTarget, payload WakePayload) error
}

// RelayClient delivers wake-only signals through the stateless central relay
// when explicitly enabled by the instance administrator.
type RelayClient struct {
	enabled   bool
	endpoint  string
	authToken string
	client    *http.Client
}

// NewRelayClient constructs a stateless wake RelayClient.
func NewRelayClient(cfg Config) (*RelayClient, error) {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	endpoint := strings.TrimSpace(cfg.RelayEndpoint)
	if cfg.RelayEnabled {
		if err := validateHTTPURL(endpoint); err != nil {
			return nil, fmt.Errorf("%w: invalid relay endpoint: %w", ErrInvalidConfig, err)
		}
	}
	return &RelayClient{
		enabled:   cfg.RelayEnabled,
		endpoint:  endpoint,
		authToken: strings.TrimSpace(cfg.RelayAuthToken),
		client:    httpClient,
	}, nil
}

// Name returns the provider identifier.
func (c *RelayClient) Name() string {
	return ProviderRelay
}

// SendWake sends strictly {"type":"wake","account_profile_id":...,"ts":...}
// to the stateless relay if and only if RelayEnabled is true.
func (c *RelayClient) SendWake(ctx context.Context, target DeviceTarget, payload WakePayload) error {
	if c == nil || !c.enabled {
		return ErrRelayDisabled
	}
	if strings.TrimSpace(target.PushToken) == "" {
		return fmt.Errorf("%w: push_token is required for relay", ErrInvalidTarget)
	}
	if err := validateHTTPURL(c.endpoint); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	body, err := MarshalWakePayload(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: build request: %w", ErrDeliveryFailed, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Push-Token", target.PushToken)
	if target.DeviceID != "" {
		req.Header.Set("X-Device-Id", target.DeviceID)
	}
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	return doWakeHTTP(c.client, req)
}

// UnifiedPushAdapter delivers wake-only JSON signals to a user-provided
// UnifiedPush endpoint URL.
type UnifiedPushAdapter struct {
	client *http.Client
}

// NewUnifiedPushAdapter constructs a UnifiedPushAdapter.
func NewUnifiedPushAdapter(client *http.Client) *UnifiedPushAdapter {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &UnifiedPushAdapter{client: client}
}

// Name returns the provider identifier.
func (a *UnifiedPushAdapter) Name() string {
	return ProviderUnifiedPush
}

// SendWake POSTs the zero-content WakePayload directly to target.EndpointURL.
func (a *UnifiedPushAdapter) SendWake(ctx context.Context, target DeviceTarget, payload WakePayload) error {
	if err := validateHTTPURL(target.EndpointURL); err != nil {
		return fmt.Errorf("%w: invalid unifiedpush endpoint_url: %w", ErrInvalidTarget, err)
	}
	body, err := MarshalWakePayload(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.EndpointURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: build request: %w", ErrDeliveryFailed, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("TTL", "300")
	req.Header.Set("Urgency", "normal")

	return doWakeHTTP(a.client, req)
}

// APNsTransport abstracts a BYO APNs credentialed transport.
type APNsTransport interface {
	PushSilentWake(ctx context.Context, deviceToken string, wakeJSON []byte) error
}

// BYOAPNsAdapter sends zero-content wake signals through a self-hosted BYO APNs transport.
type BYOAPNsAdapter struct {
	transport APNsTransport
}

// NewBYOAPNsAdapter constructs a BYOAPNsAdapter.
func NewBYOAPNsAdapter(transport APNsTransport) (*BYOAPNsAdapter, error) {
	if transport == nil {
		return nil, fmt.Errorf("%w: nil APNs transport", ErrInvalidConfig)
	}
	return &BYOAPNsAdapter{transport: transport}, nil
}

// Name returns the provider identifier.
func (a *BYOAPNsAdapter) Name() string {
	return ProviderAPNs
}

// SendWake serializes the wake-only JSON payload and delegates to APNsTransport.
func (a *BYOAPNsAdapter) SendWake(ctx context.Context, target DeviceTarget, payload WakePayload) error {
	if strings.TrimSpace(target.PushToken) == "" {
		return fmt.Errorf("%w: push_token is required for apns", ErrInvalidTarget)
	}
	body, err := MarshalWakePayload(payload)
	if err != nil {
		return err
	}
	return a.transport.PushSilentWake(ctx, target.PushToken, body)
}

// FCMTransport abstracts a BYO FCM credentialed transport.
type FCMTransport interface {
	SendDataWake(ctx context.Context, registrationToken string, wakeJSON []byte) error
}

// BYOFCMAdapter sends zero-content wake signals through a self-hosted BYO FCM transport.
type BYOFCMAdapter struct {
	transport FCMTransport
}

// NewBYOFCMAdapter constructs a BYOFCMAdapter.
func NewBYOFCMAdapter(transport FCMTransport) (*BYOFCMAdapter, error) {
	if transport == nil {
		return nil, fmt.Errorf("%w: nil FCM transport", ErrInvalidConfig)
	}
	return &BYOFCMAdapter{transport: transport}, nil
}

// Name returns the provider identifier.
func (a *BYOFCMAdapter) Name() string {
	return ProviderFCM
}

// SendWake serializes the wake-only JSON payload and delegates to FCMTransport.
func (a *BYOFCMAdapter) SendWake(ctx context.Context, target DeviceTarget, payload WakePayload) error {
	if strings.TrimSpace(target.PushToken) == "" {
		return fmt.Errorf("%w: push_token is required for fcm", ErrInvalidTarget)
	}
	body, err := MarshalWakePayload(payload)
	if err != nil {
		return err
	}
	return a.transport.SendDataWake(ctx, target.PushToken, body)
}

// Dispatcher routes wake signals to the registered provider adapter.
type Dispatcher struct {
	adapters map[string]Adapter
	now      func() time.Time
}

// NewDispatcher constructs a wake Dispatcher with the given adapters.
func NewDispatcher(now func() time.Time, adapters ...Adapter) *Dispatcher {
	if now == nil {
		now = time.Now
	}
	m := make(map[string]Adapter, len(adapters))
	for _, a := range adapters {
		if a != nil {
			m[a.Name()] = a
		}
	}
	return &Dispatcher{adapters: m, now: now}
}

// WakeProfile dispatches a zero-content wake signal for target.
func (d *Dispatcher) WakeProfile(ctx context.Context, target DeviceTarget) error {
	if target.Provider == ProviderNone || target.Provider == "" {
		return nil
	}
	adapter, ok := d.adapters[target.Provider]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnsupportedProvider, target.Provider)
	}
	payload := WakePayload{
		Type:             WakeEventType,
		AccountProfileID: target.AccountProfileID,
		TS:               d.now().UTC().Unix(),
	}
	return adapter.SendWake(ctx, target, payload)
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return errors.New("malformed url")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("scheme must be http or https")
	}
	if u.Host == "" {
		return errors.New("host is required")
	}
	return nil
}

func doWakeHTTP(client *http.Client, req *http.Request) error {
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeliveryFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: status %d", ErrDeliveryFailed, resp.StatusCode)
	}
	return nil
}
