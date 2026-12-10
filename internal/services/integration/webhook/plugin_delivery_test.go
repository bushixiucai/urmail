package webhook

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type memPluginDeliveryStore struct {
	mu         sync.Mutex
	subs       []PluginSubscription
	deliveries map[int64]PluginDelivery
	nextID     int64
}

func newMemPluginDeliveryStore(subs ...PluginSubscription) *memPluginDeliveryStore {
	return &memPluginDeliveryStore{
		subs:       subs,
		deliveries: make(map[int64]PluginDelivery),
		nextID:     1,
	}
}

func (s *memPluginDeliveryStore) ListSubscribedPlugins(_ context.Context, _ int64, eventType string) ([]PluginSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PluginSubscription
	for _, sub := range s.subs {
		if sub.EventType == eventType {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (s *memPluginDeliveryStore) GetPluginSubscription(_ context.Context, pluginID, eventType string) (PluginSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subs {
		if sub.PluginID == pluginID && sub.EventType == eventType {
			return sub, nil
		}
	}
	return PluginSubscription{}, ErrEndpointNotFound
}

func (s *memPluginDeliveryStore) CreatePluginDelivery(_ context.Context, d PluginDelivery) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	d.ID = id
	s.deliveries[id] = d
	return id, nil
}

func (s *memPluginDeliveryStore) GetPluginDelivery(_ context.Context, deliveryID int64) (PluginDelivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.deliveries[deliveryID]
	if !ok {
		return PluginDelivery{}, ErrPluginDeliveryNotFound
	}
	return d, nil
}

func (s *memPluginDeliveryStore) ClaimDuePluginDeliveries(_ context.Context, now, leaseUntil time.Time, limit int) ([]PluginDelivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PluginDelivery
	for _, d := range s.deliveries {
		if d.Status == PluginDeliveryStatusPending && d.NextRetryAt != nil && !d.NextRetryAt.After(now) && (d.LeaseUntil == nil || !d.LeaseUntil.After(now)) {
			d.Attempt++
			d.LeaseUntil = &leaseUntil
			s.deliveries[d.ID] = d
			out = append(out, d)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *memPluginDeliveryStore) MarkPluginDeliverySucceeded(_ context.Context, deliveryID int64, _ string, _, httpStatus int, deliveredAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.deliveries[deliveryID]
	if !ok {
		return ErrPluginDeliveryNotFound
	}
	d.Status = PluginDeliveryStatusDelivered
	d.HTTPStatus = &httpStatus
	d.DeliveredAt = &deliveredAt
	d.NextRetryAt = nil
	s.deliveries[deliveryID] = d
	return nil
}

func (s *memPluginDeliveryStore) MarkPluginDeliveryFailed(_ context.Context, deliveryID int64, _ string, attempt int, httpStatus *int, errMsg string, nextRetryAt *time.Time, firstFailedAt time.Time, deadLetter bool, deadLetterReason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.deliveries[deliveryID]
	if !ok {
		return ErrPluginDeliveryNotFound
	}
	d.Attempt = attempt
	d.HTTPStatus = httpStatus
	d.Error = &errMsg
	d.FirstFailedAt = &firstFailedAt
	d.LeaseUntil = nil
	d.NextRetryAt = nextRetryAt
	if deadLetter {
		d.Status = PluginDeliveryStatusDeadLetter
		now := time.Now().UTC()
		d.DeadLetteredAt = &now
		d.Error = &deadLetterReason
	} else {
		d.Status = PluginDeliveryStatusPending
	}
	s.deliveries[deliveryID] = d
	return nil
}

func (s *memPluginDeliveryStore) MarkPluginDeliveryAcked(_ context.Context, deliveryID int64, pluginID string, ackedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.deliveries[deliveryID]
	if !ok || d.PluginID != pluginID {
		return ErrPluginDeliveryNotFound
	}
	d.Status = PluginDeliveryStatusAcked
	d.AckedAt = &ackedAt
	s.deliveries[deliveryID] = d
	return nil
}

func TestPluginDispatcher_SignAndDeliver(t *testing.T) {
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	secret := []byte("plugin-hmac-secret-123")
	store := newMemPluginDeliveryStore(
		PluginSubscription{
			PluginID:      "telegram-bot",
			EventType:     "message.received.v1",
			Enabled:       true,
			SigningSecret: secret,
		},
		PluginSubscription{
			PluginID:      "disabled-bot",
			EventType:     "message.received.v1",
			Enabled:       false,
			SigningSecret: secret,
		},
	)

	var gotURL string
	var gotID, gotTS, gotSig string
	var gotBody []byte

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotURL = req.URL.String()
			gotID = req.Header.Get("webhook-id")
			gotTS = req.Header.Get("webhook-timestamp")
			gotSig = req.Header.Get("webhook-signature")
			var err error
			gotBody, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusAccepted,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			}, nil
		}),
	}

	disp, err := NewPluginDispatcher(store, PluginDeliveryConfig{
		PluginHostBaseURL: "http://urmail-plugin-host:18082",
		HTTPClient:        client,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewPluginDispatcher: %v", err)
	}

	payload := []byte(`{"mailbox_id":7,"uid":42}`)
	if err := disp.DispatchEvent(context.Background(), 1, 99, "message.received.v1", payload); err != nil {
		t.Fatalf("DispatchEvent: %v", err)
	}

	if gotURL != "http://urmail-plugin-host:18082/_internal/events/telegram-bot" {
		t.Fatalf("unexpected target URL: %q", gotURL)
	}
	if gotID != "evt_99_1" {
		t.Fatalf("unexpected webhook-id: %q", gotID)
	}
	tsInt, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil || tsInt != now.Unix() {
		t.Fatalf("unexpected webhook-timestamp: %q", gotTS)
	}
	if err := webhooks.VerifyAt(secret, gotID, time.Unix(tsInt, 0).UTC(), gotBody, gotSig, 5*time.Minute, now); err != nil {
		t.Fatalf("signature verification failed: %v", err)
	}

	del, err := store.GetPluginDelivery(context.Background(), 1)
	if err != nil {
		t.Fatalf("GetPluginDelivery: %v", err)
	}
	if del.Status != PluginDeliveryStatusDelivered {
		t.Fatalf("expected status delivered, got %q", del.Status)
	}
	if _, err := store.GetPluginDelivery(context.Background(), 2); !errors.Is(err, ErrPluginDeliveryNotFound) {
		t.Fatalf("disabled plugin should not create delivery, got err=%v", err)
	}

	if err := disp.AckDelivery(context.Background(), 1, "telegram-bot"); err != nil {
		t.Fatalf("AckDelivery: %v", err)
	}
	del, _ = store.GetPluginDelivery(context.Background(), 1)
	if del.Status != PluginDeliveryStatusAcked {
		t.Fatalf("expected status acked, got %q", del.Status)
	}
}

func TestPluginDispatcher_ExponentialBackoffAndDeadLetter(t *testing.T) {
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	store := newMemPluginDeliveryStore(PluginSubscription{
		PluginID:      "telegram-bot",
		EventType:     "auth.login_challenge.v1",
		Enabled:       true,
		SigningSecret: []byte("secret"),
	})

	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Body:       io.NopCloser(strings.NewReader("bad gateway")),
			}, nil
		}),
	}

	disp, err := NewPluginDispatcher(store, PluginDeliveryConfig{
		HTTPClient:  client,
		MaxAttempts: 3,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewPluginDispatcher: %v", err)
	}

	// Attempt 0 fails -> pending with 15s backoff.
	if err := disp.DispatchEvent(context.Background(), 1, 10, "auth.login_challenge.v1", []byte(`{"target_plugin_id":"telegram-bot"}`)); err == nil {
		t.Fatal("expected delivery error on 502")
	}
	del, _ := store.GetPluginDelivery(context.Background(), 1)
	if del.Status != PluginDeliveryStatusPending || del.NextRetryAt == nil {
		t.Fatalf("expected pending with next retry, got status=%q next=%v", del.Status, del.NextRetryAt)
	}
	if got := del.NextRetryAt.Sub(now); got != 15*time.Second {
		t.Fatalf("expected 15s backoff on attempt 0, got %v", got)
	}

	// Attempt 1 fails -> pending with 30s backoff.
	now = *del.NextRetryAt
	processed, err := disp.ProcessDueRetries(context.Background(), 10)
	if err != nil || processed != 1 {
		t.Fatalf("ProcessDueRetries attempt 1: processed=%d err=%v", processed, err)
	}
	del, _ = store.GetPluginDelivery(context.Background(), 1)
	if del.Status != PluginDeliveryStatusPending || del.Attempt != 1 {
		t.Fatalf("expected pending attempt 1, got status=%q attempt=%d", del.Status, del.Attempt)
	}
	if got := del.NextRetryAt.Sub(now); got != 30*time.Second {
		t.Fatalf("expected 30s backoff on attempt 1, got %v", got)
	}

	// Attempt 2 fails -> reaches MaxAttempts=3 -> dead_letter.
	now = *del.NextRetryAt
	processed, err = disp.ProcessDueRetries(context.Background(), 10)
	if err != nil || processed != 1 {
		t.Fatalf("ProcessDueRetries attempt 2: processed=%d err=%v", processed, err)
	}
	del, _ = store.GetPluginDelivery(context.Background(), 1)
	if del.Status != PluginDeliveryStatusDeadLetter {
		t.Fatalf("expected dead_letter after max attempts, got %q", del.Status)
	}
	if del.NextRetryAt != nil {
		t.Fatalf("dead_letter delivery must have nil NextRetryAt")
	}
}
