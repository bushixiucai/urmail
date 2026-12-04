package webhook

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

type memStore struct {
	mu         sync.Mutex
	endpoints  map[int64]*Endpoint
	deliveries map[int64]*Delivery
	payloads   map[int64][]byte
	nextDelID  int64
}

func newMemStore() *memStore {
	return &memStore{
		endpoints:  make(map[int64]*Endpoint),
		deliveries: make(map[int64]*Delivery),
		payloads:   make(map[int64][]byte),
	}
}

func (m *memStore) addEndpoint(ep Endpoint) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := ep
	m.endpoints[ep.ID] = &cp
}

func (m *memStore) ListEnabledEndpoints(_ context.Context, tenantID int64, _ string) ([]Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Endpoint
	for _, ep := range m.endpoints {
		if ep.TenantID == tenantID && ep.Enabled {
			out = append(out, *ep)
		}
	}
	return out, nil
}

func (m *memStore) GetEndpoint(_ context.Context, tenantID, endpointID int64) (Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep, ok := m.endpoints[endpointID]
	if !ok || ep.TenantID != tenantID {
		return Endpoint{}, ErrEndpointNotFound
	}
	return *ep, nil
}

func (m *memStore) CreateDelivery(_ context.Context, d Delivery) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextDelID++
	d.ID = m.nextDelID
	d.CreatedAt = time.Now()
	cp := d
	m.deliveries[d.ID] = &cp
	return d.ID, nil
}

func (m *memStore) GetDelivery(_ context.Context, tenantID, deliveryID int64) (Delivery, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[deliveryID]
	if !ok || d.TenantID != tenantID {
		return Delivery{}, nil, ErrDeliveryNotFound
	}
	return *d, m.payloads[d.EventID], nil
}

func (m *memStore) MarkDeliverySucceeded(_ context.Context, tenantID, deliveryID, endpointID int64, httpStatus int, deliveredAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deliveries[deliveryID]
	if d == nil || d.TenantID != tenantID {
		return ErrDeliveryNotFound
	}
	d.Status = StatusDelivered
	d.HTTPStatus = &httpStatus
	d.Error = nil
	d.NextRetryAt = nil
	d.DeliveredAt = &deliveredAt

	if ep := m.endpoints[endpointID]; ep != nil {
		ep.ConsecutiveFailures = 0
	}
	return nil
}

func (m *memStore) MarkDeliveryFailed(_ context.Context, tenantID, deliveryID, endpointID int64, attempt int, httpStatus *int, errMsg string, nextRetryAt *time.Time, firstFailedAt time.Time, disableEndpoint bool, disabledReason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deliveries[deliveryID]
	if d == nil || d.TenantID != tenantID {
		return ErrDeliveryNotFound
	}
	d.Status = StatusFailed
	d.Attempt = attempt
	d.HTTPStatus = httpStatus
	d.Error = &errMsg
	d.NextRetryAt = nextRetryAt
	d.FirstFailedAt = &firstFailedAt

	if ep := m.endpoints[endpointID]; ep != nil {
		ep.ConsecutiveFailures++
		if disableEndpoint {
			ep.Enabled = false
			ep.DisabledReason = disabledReason
		}
	}
	return nil
}

func mustLoopbackGuard() *ssrf.Guard {
	_, cidr, err := net.ParseCIDR("127.0.0.1/32")
	if err != nil {
		panic(err)
	}
	return &ssrf.Guard{
		AllowHTTP:  true,
		AllowCIDRs: []*net.IPNet{cidr},
	}
}

func TestDispatcher_StandardWebhooksSignatureAndDelivery(t *testing.T) {
	secret := []byte("whsec_super_secret")
	fixedNow := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)

	var (
		gotID  string
		gotTS  string
		gotSig string
		gotRaw []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotSig = r.Header.Get("webhook-signature")
		gotRaw, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store := newMemStore()
	store.addEndpoint(Endpoint{
		ID:         1,
		TenantID:   100,
		URL:        srv.URL,
		Secret:     secret,
		EventTypes: []string{"message.received"},
		Enabled:    true,
	})

	disp, err := NewDispatcher(store, Config{
		Guard: mustLoopbackGuard(),
		Now:   func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	payload := []byte(`{"event":"message.received","id":55}`)
	if err := disp.DispatchEvent(context.Background(), 100, 55, "message.received", payload); err != nil {
		t.Fatalf("DispatchEvent: %v", err)
	}

	if gotID == "" || gotTS == "" || gotSig == "" {
		t.Fatalf("missing webhook headers: id=%q ts=%q sig=%q", gotID, gotTS, gotSig)
	}
	tsSec, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil {
		t.Fatalf("invalid webhook-timestamp %q: %v", gotTS, err)
	}
	ts := time.Unix(tsSec, 0).UTC()
	if err := webhooks.VerifyAt(secret, gotID, ts, gotRaw, gotSig, 5*time.Minute, fixedNow); err != nil {
		t.Fatalf("Standard Webhooks signature verification failed: %v", err)
	}

	del := store.deliveries[1]
	if del.Status != StatusDelivered || del.HTTPStatus == nil || *del.HTTPStatus != 200 {
		t.Fatalf("expected delivered status 200, got %+v", del)
	}
}

func TestDispatcher_DefaultSSRFBlocksLoopbackAndMetadata(t *testing.T) {
	store := newMemStore()
	disp, err := NewDispatcher(store, Config{
		// Default Guard (nil) blocks HTTP and private/loopback/link-local IPs.
		Guard: &ssrf.Guard{AllowHTTP: true},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	for _, target := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
	} {
		ep := Endpoint{
			ID:       10,
			TenantID: 1,
			URL:      target,
			Secret:   []byte("secret"),
			Enabled:  true,
		}
		store.addEndpoint(ep)
		delID, _ := store.CreateDelivery(context.Background(), Delivery{
			TenantID:   1,
			EndpointID: 10,
			EventID:    77,
			EventType:  "test.ssrf",
			Status:     StatusPending,
		})
		err := disp.DeliverAttempt(context.Background(), ep, *store.deliveries[delID], []byte(`{}`))
		if !errors.Is(err, ssrf.ErrBlockedIP) {
			t.Fatalf("expected ssrf.ErrBlockedIP for %s, got %v", target, err)
		}
	}
}

func TestDispatcher_FailureBackoffAndAutoDisable72h(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	store := newMemStore()
	store.addEndpoint(Endpoint{
		ID:       2,
		TenantID: 20,
		URL:      srv.URL,
		Secret:   []byte("secret"),
		Enabled:  true,
	})

	disp, err := NewDispatcher(store, Config{
		Guard:                  mustLoopbackGuard(),
		MaxConsecutiveFailures: 100, // exercise 72h window specifically
		Now:                    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	// First failure: attempt 0 -> backoff 15s, endpoint remains enabled.
	err = disp.DispatchEvent(context.Background(), 20, 1001, "mail.bounced", []byte(`{"id":1001}`))
	if err == nil {
		t.Fatal("expected error on 500 response")
	}
	del := store.deliveries[1]
	if del.Status != StatusFailed || del.NextRetryAt == nil {
		t.Fatalf("expected failed delivery with next_retry_at, got %+v", del)
	}
	if !del.NextRetryAt.Equal(now.Add(15 * time.Second)) {
		t.Fatalf("expected 15s backoff, got %v", del.NextRetryAt.Sub(now))
	}
	if !store.endpoints[2].Enabled {
		t.Fatal("endpoint should still be enabled after first failure")
	}

	// Advance clock past 72h from firstFailedAt -> endpoint must auto-disable.
	now = now.Add(72 * time.Hour)
	ep := *store.endpoints[2]
	del2 := Delivery{
		ID:            del.ID,
		TenantID:      20,
		EndpointID:    2,
		EventID:       1001,
		EventType:     "mail.bounced",
		Attempt:       1,
		Status:        StatusPending,
		FirstFailedAt: del.FirstFailedAt,
	}
	if err := disp.DeliverAttempt(context.Background(), ep, del2, []byte(`{"id":1001}`)); err == nil {
		t.Fatal("expected error on 500 response")
	}
	if store.endpoints[2].Enabled {
		t.Fatal("expected endpoint to be auto-disabled after 72h")
	}
	if store.deliveries[1].NextRetryAt != nil {
		t.Fatal("expected no next_retry_at once endpoint is disabled")
	}
}

func TestDispatcher_Replay(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	store := newMemStore()
	payload := []byte(`{"event":"message.sent","id":888}`)
	store.payloads[888] = payload
	store.addEndpoint(Endpoint{
		ID:       3,
		TenantID: 30,
		URL:      srv.URL,
		Secret:   []byte("replay-secret"),
		Enabled:  true,
	})

	disp, err := NewDispatcher(store, Config{Guard: mustLoopbackGuard()})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	if err := disp.DispatchEvent(context.Background(), 30, 888, "message.sent", payload); err == nil {
		t.Fatal("expected initial delivery to fail with 503")
	}
	if store.deliveries[1].Status != StatusFailed {
		t.Fatalf("expected delivery 1 failed, got %s", store.deliveries[1].Status)
	}

	// Recover downstream and replay delivery 1.
	fail.Store(false)
	if err := disp.Replay(context.Background(), 30, 1); err != nil {
		t.Fatalf("Replay failed: %v", err)
	}

	replayed := store.deliveries[2]
	if replayed == nil || replayed.Status != StatusDelivered || replayed.Attempt != 1 {
		t.Fatalf("expected replayed delivery 2 to be delivered on attempt 1, got %+v", replayed)
	}
	if store.endpoints[3].ConsecutiveFailures != 0 {
		t.Fatalf("expected consecutive failures reset to 0, got %d", store.endpoints[3].ConsecutiveFailures)
	}
}
