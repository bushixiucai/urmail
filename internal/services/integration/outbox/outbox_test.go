package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type mockRow struct {
	scan func(dest ...any) error
}

func (r mockRow) Scan(dest ...any) error {
	return r.scan(dest...)
}

type mockTx struct {
	pgx.Tx
	insertID   int64
	insertErr  error
	notifyErr  error
	queries    []string
	queryArgs  [][]any
	execs      []string
	execArgs   [][]any
}

func (m *mockTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	m.queries = append(m.queries, sql)
	m.queryArgs = append(m.queryArgs, args)
	return mockRow{scan: func(dest ...any) error {
		if m.insertErr != nil {
			return m.insertErr
		}
		*(dest[0].(*int64)) = m.insertID
		return nil
	}}
}

func (m *mockTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.execs = append(m.execs, sql)
	m.execArgs = append(m.execArgs, args)
	if m.notifyErr != nil {
		return pgconn.CommandTag{}, m.notifyErr
	}
	return pgconn.NewCommandTag("SELECT 1"), nil
}

func TestPublisher_PublishTx(t *testing.T) {
	pub := NewPublisher()
	tx := &mockTx{insertID: 42}

	payload := map[string]any{"message_id": "m-1", "count": 2}
	id, err := pub.PublishTx(context.Background(), tx, 7, "message.received", payload)
	if err != nil {
		t.Fatalf("PublishTx unexpected error: %v", err)
	}
	if id != 42 {
		t.Fatalf("expected id 42, got %d", id)
	}
	if len(tx.queries) != 1 || !strings.Contains(tx.queries[0], "INSERT INTO integration.outbox_events") {
		t.Fatalf("unexpected insert query: %v", tx.queries)
	}
	if len(tx.queryArgs[0]) != 3 || tx.queryArgs[0][0] != int64(7) || tx.queryArgs[0][1] != "message.received" {
		t.Fatalf("unexpected insert args: %v", tx.queryArgs[0])
	}
	var decoded map[string]any
	if err := json.Unmarshal(tx.queryArgs[0][2].([]byte), &decoded); err != nil {
		t.Fatalf("payload was not valid JSON: %v", err)
	}
	if decoded["message_id"] != "m-1" {
		t.Fatalf("unexpected decoded payload: %v", decoded)
	}

	if len(tx.execs) != 1 || !strings.Contains(tx.execs[0], "pg_notify('urmail_outbox'") {
		t.Fatalf("expected pg_notify exec, got: %v", tx.execs)
	}
	if len(tx.execArgs[0]) != 1 || tx.execArgs[0][0] != "42" {
		t.Fatalf("expected notify payload '42', got: %v", tx.execArgs[0])
	}
}

func TestPublisher_PublishTx_ValidationErrors(t *testing.T) {
	pub := NewPublisher()
	if _, err := pub.PublishTx(context.Background(), nil, 1, "x", nil); !errors.Is(err, ErrNilTx) {
		t.Fatalf("expected ErrNilTx, got %v", err)
	}
	tx := &mockTx{insertID: 1}
	if _, err := pub.PublishTx(context.Background(), tx, 1, "", nil); !errors.Is(err, ErrEmptyEventType) {
		t.Fatalf("expected ErrEmptyEventType, got %v", err)
	}
}

type mockStore struct {
	mu         sync.Mutex
	events     map[int64]*Event
	order      []int64
	dispatched []int64
	retried    []int64
	failed     []int64
}

func newMockStore(events ...Event) *mockStore {
	m := &mockStore{
		events: make(map[int64]*Event, len(events)),
	}
	for _, ev := range events {
		cp := ev
		m.events[cp.ID] = &cp
		m.order = append(m.order, cp.ID)
	}
	return m
}

func (m *mockStore) LeaseClaim(_ context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	var claimed []Event
	for _, id := range m.order {
		if len(claimed) >= limit {
			break
		}
		ev := m.events[id]
		if ev.Status != StatusPending && ev.Status != StatusProcessing {
			continue
		}
		if ev.NextAttemptAt.After(now) {
			continue
		}
		if ev.LockedUntil != nil && ev.LockedUntil.After(now) {
			continue
		}
		until := now.Add(leaseDuration)
		ev.Status = StatusProcessing
		ev.LockedUntil = &until
		ev.LockedBy = &workerID
		claimed = append(claimed, *ev)
	}
	return claimed, nil
}

func (m *mockStore) MarkDispatched(_ context.Context, id int64, workerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev := m.events[id]
	if ev == nil || ev.LockedBy == nil || *ev.LockedBy != workerID {
		return errors.New("not locked by worker")
	}
	now := time.Now()
	ev.Status = StatusDispatched
	ev.DispatchedAt = &now
	ev.LockedUntil = nil
	ev.LockedBy = nil
	m.dispatched = append(m.dispatched, id)
	return nil
}

func (m *mockStore) ScheduleRetry(_ context.Context, id int64, workerID string, attempts int, nextAttemptAt time.Time, lastError string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev := m.events[id]
	if ev == nil || ev.LockedBy == nil || *ev.LockedBy != workerID {
		return errors.New("not locked by worker")
	}
	ev.Status = StatusPending
	ev.Attempts = attempts
	ev.NextAttemptAt = nextAttemptAt
	ev.LastError = &lastError
	ev.LockedUntil = nil
	ev.LockedBy = nil
	m.retried = append(m.retried, id)
	return nil
}

func (m *mockStore) MarkFailed(_ context.Context, id int64, workerID string, attempts int, lastError string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev := m.events[id]
	if ev == nil || ev.LockedBy == nil || *ev.LockedBy != workerID {
		return errors.New("not locked by worker")
	}
	ev.Status = StatusFailed
	ev.Attempts = attempts
	ev.LastError = &lastError
	ev.LockedUntil = nil
	ev.LockedBy = nil
	m.failed = append(m.failed, id)
	return nil
}

func TestRelay_ProcessBatch_ClaimRetryAndComplete(t *testing.T) {
	fixedNow := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	past := time.Now().Add(-time.Minute)

	store := newMockStore(
		Event{ID: 1, TenantID: 10, EventType: "a.ok", Status: StatusPending, NextAttemptAt: past},
		Event{ID: 2, TenantID: 10, EventType: "b.retry", Status: StatusPending, Attempts: 0, NextAttemptAt: past},
		Event{ID: 3, TenantID: 10, EventType: "c.fail", Status: StatusPending, Attempts: 2, NextAttemptAt: past},
	)

	relay, err := NewRelay(store, func(_ context.Context, ev Event) error {
		if ev.ID == 1 {
			return nil
		}
		return errors.New("downstream unavailable")
	}, RelayConfig{
		WorkerID:    "worker-1",
		BatchSize:   10,
		MaxAttempts: 3,
		Backoff:     func(attempt int) time.Duration { return time.Duration(attempt) * 10 * time.Second },
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}

	n, err := relay.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if n != 3 {
		t.Fatalf("expected 3 claimed events, got %d", n)
	}

	if store.events[1].Status != StatusDispatched || store.events[1].DispatchedAt == nil {
		t.Fatalf("expected event 1 dispatched, got %+v", store.events[1])
	}
	if store.events[2].Status != StatusPending || store.events[2].Attempts != 1 {
		t.Fatalf("expected event 2 pending with attempts=1, got %+v", store.events[2])
	}
	if !store.events[2].NextAttemptAt.Equal(fixedNow.Add(10 * time.Second)) {
		t.Fatalf("expected event 2 next_attempt_at %v, got %v", fixedNow.Add(10*time.Second), store.events[2].NextAttemptAt)
	}
	if store.events[3].Status != StatusFailed || store.events[3].Attempts != 3 {
		t.Fatalf("expected event 3 failed with attempts=3, got %+v", store.events[3])
	}
}

type chanWakeup chan struct{}

func (c chanWakeup) WaitForNotification(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c:
		return nil
	}
}

func TestRelay_Run_WakeupLoop(t *testing.T) {
	store := newMockStore()
	wakeup := make(chanWakeup, 1)
	handled := make(chan int64, 1)

	relay, err := NewRelay(store, func(_ context.Context, ev Event) error {
		handled <- ev.ID
		return nil
	}, RelayConfig{
		WorkerID:     "worker-wake",
		PollInterval: 1 * time.Hour, // ensures wakeup, not poll, triggers dispatch
		Wakeup:       wakeup,
	})
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- relay.Run(ctx)
	}()

	// Add an event after Run has started, then send pg_notify wakeup.
	store.mu.Lock()
	store.events[99] = &Event{
		ID:            99,
		TenantID:      5,
		EventType:     "user.created",
		Status:        StatusPending,
		NextAttemptAt: time.Now().Add(-time.Second),
	}
	store.order = append(store.order, 99)
	store.mu.Unlock()

	wakeup <- struct{}{}

	select {
	case id := <-handled:
		if id != 99 {
			t.Fatalf("expected event 99, got %d", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for wakeup dispatch")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
