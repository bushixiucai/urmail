package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestHTTPClient(fn roundTripFunc) *http.Client {
	return &http.Client{Transport: fn}
}

var forbiddenPrivacyKeys = []string{
	"subject", "from", "sender", "to", "cc", "bcc",
	"body", "snippet", "preview", "title", "html", "text",
	"folder", "message_id", "headers", "attachments",
}

func assertStrictWakeOnlyJSON(t *testing.T, raw []byte, expectedProfileID int64, expectedTS int64) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal wake JSON failed: %v", err)
	}
	if len(m) != 3 {
		t.Fatalf("expected exactly 3 keys in wake payload, got %d: %v", len(m), m)
	}
	if m["type"] != WakeEventType {
		t.Fatalf("expected type=%q, got %v", WakeEventType, m["type"])
	}
	if int64(m["account_profile_id"].(float64)) != expectedProfileID {
		t.Fatalf("expected account_profile_id=%d, got %v", expectedProfileID, m["account_profile_id"])
	}
	if int64(m["ts"].(float64)) != expectedTS {
		t.Fatalf("expected ts=%d, got %v", expectedTS, m["ts"])
	}
	for _, k := range forbiddenPrivacyKeys {
		if _, exists := m[k]; exists {
			t.Fatalf("privacy leak: forbidden key %q found in wake payload", k)
		}
	}
}

func TestRelayClient_DisabledByAdminRefusesSend(t *testing.T) {
	var hits atomic.Int32
	client := newTestHTTPClient(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody, Header: make(http.Header)}, nil
	})

	relay, err := NewRelayClient(Config{
		RelayEnabled:  false,
		RelayEndpoint: "https://relay.example.invalid/wake",
		HTTPClient:    client,
	})
	if err != nil {
		t.Fatalf("NewRelayClient failed: %v", err)
	}

	err = relay.SendWake(context.Background(), DeviceTarget{
		DeviceID:         "ios-1",
		Provider:         ProviderRelay,
		PushToken:        "tok-123",
		AccountProfileID: 55,
	}, WakePayload{
		Type:             WakeEventType,
		AccountProfileID: 55,
		TS:               1733500000,
	})
	if !errors.Is(err, ErrRelayDisabled) {
		t.Fatalf("expected ErrRelayDisabled, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests when relay is disabled, got %d", hits.Load())
	}
}

func TestRelayClient_EnabledSendsZeroContentWakeOnly(t *testing.T) {
	var captured []byte
	var gotToken string
	client := newTestHTTPClient(func(r *http.Request) (*http.Response, error) {
		gotToken = r.Header.Get("X-Push-Token")
		captured, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody, Header: make(http.Header)}, nil
	})

	relay, err := NewRelayClient(Config{
		RelayEnabled:  true,
		RelayEndpoint: "https://relay.example.invalid/wake",
		HTTPClient:    client,
	})
	if err != nil {
		t.Fatalf("NewRelayClient failed: %v", err)
	}

	err = relay.SendWake(context.Background(), DeviceTarget{
		DeviceID:         "ios-1",
		Provider:         ProviderRelay,
		PushToken:        "tok-abc",
		AccountProfileID: 88,
	}, WakePayload{
		Type:             WakeEventType,
		AccountProfileID: 88,
		TS:               1733500123,
	})
	if err != nil {
		t.Fatalf("SendWake failed: %v", err)
	}
	if gotToken != "tok-abc" {
		t.Fatalf("expected X-Push-Token=tok-abc, got %q", gotToken)
	}
	assertStrictWakeOnlyJSON(t, captured, 88, 1733500123)
}

func TestUnifiedPushAdapter_SendsWakeOnly(t *testing.T) {
	var captured []byte
	client := newTestHTTPClient(func(r *http.Request) (*http.Response, error) {
		captured, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody, Header: make(http.Header)}, nil
	})

	up := NewUnifiedPushAdapter(client)
	err := up.SendWake(context.Background(), DeviceTarget{
		DeviceID:         "android-up-1",
		Provider:         ProviderUnifiedPush,
		EndpointURL:      "https://up.example.invalid/UP/abc",
		AccountProfileID: 19,
	}, WakePayload{
		Type:             WakeEventType,
		AccountProfileID: 19,
		TS:               1733500200,
	})
	if err != nil {
		t.Fatalf("UnifiedPush SendWake failed: %v", err)
	}
	assertStrictWakeOnlyJSON(t, captured, 19, 1733500200)
}

type mockAPNsTransport struct {
	token string
	body  []byte
}

func (m *mockAPNsTransport) PushSilentWake(_ context.Context, deviceToken string, wakeJSON []byte) error {
	m.token = deviceToken
	m.body = append([]byte(nil), wakeJSON...)
	return nil
}

type mockFCMTransport struct {
	token string
	body  []byte
}

func (m *mockFCMTransport) SendDataWake(_ context.Context, registrationToken string, wakeJSON []byte) error {
	m.token = registrationToken
	m.body = append([]byte(nil), wakeJSON...)
	return nil
}

func TestDispatcher_BYOAdaptersZeroPrivacyLeak(t *testing.T) {
	now := time.Unix(1733500999, 0).UTC()
	apnsTransport := &mockAPNsTransport{}
	fcmTransport := &mockFCMTransport{}

	apnsAdapter, err := NewBYOAPNsAdapter(apnsTransport)
	if err != nil {
		t.Fatalf("NewBYOAPNsAdapter failed: %v", err)
	}
	fcmAdapter, err := NewBYOFCMAdapter(fcmTransport)
	if err != nil {
		t.Fatalf("NewBYOFCMAdapter failed: %v", err)
	}

	disp := NewDispatcher(func() time.Time { return now }, apnsAdapter, fcmAdapter)

	if err := disp.WakeProfile(context.Background(), DeviceTarget{
		DeviceID:         "mac-1",
		Provider:         ProviderAPNs,
		PushToken:        "apns-dev-tok",
		AccountProfileID: 301,
	}); err != nil {
		t.Fatalf("WakeProfile apns failed: %v", err)
	}
	assertStrictWakeOnlyJSON(t, apnsTransport.body, 301, 1733500999)

	if err := disp.WakeProfile(context.Background(), DeviceTarget{
		DeviceID:         "droid-1",
		Provider:         ProviderFCM,
		PushToken:        "fcm-reg-tok",
		AccountProfileID: 302,
	}); err != nil {
		t.Fatalf("WakeProfile fcm failed: %v", err)
	}
	assertStrictWakeOnlyJSON(t, fcmTransport.body, 302, 1733500999)

	if err := disp.WakeProfile(context.Background(), DeviceTarget{
		DeviceID:         "desktop-1",
		Provider:         ProviderNone,
		AccountProfileID: 303,
	}); err != nil {
		t.Fatalf("expected ProviderNone to be no-op, got %v", err)
	}
}

func TestValidateWakePayload_RejectsInvalid(t *testing.T) {
	if err := ValidateWakePayload(WakePayload{Type: "alert", AccountProfileID: 1, TS: 100}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("expected ErrInvalidPayload for non-wake type, got %v", err)
	}
	if err := ValidateWakePayload(WakePayload{Type: WakeEventType, AccountProfileID: 0, TS: 100}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("expected ErrInvalidPayload for profile=0, got %v", err)
	}
	if err := ValidateWakePayload(WakePayload{Type: WakeEventType, AccountProfileID: 1, TS: 0}); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("expected ErrInvalidPayload for ts=0, got %v", err)
	}
}
