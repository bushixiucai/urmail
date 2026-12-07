// Package outbox implements a PostgreSQL-backed transactional outbox
// publisher and lease-based relay with LISTEN/NOTIFY wakeup.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// NotifyChannel is the PostgreSQL LISTEN/NOTIFY channel used to wake relays.
	NotifyChannel = "urmail_outbox"
)

// Outbox event dispatch statuses.
const (
	StatusPending    = "pending"
	StatusProcessing = "processing"
	StatusDispatched = "dispatched"
	StatusFailed     = "failed"
)

const (
	defaultBatchSize     = 50
	defaultLeaseDuration = 30 * time.Second
	defaultPollInterval  = 5 * time.Second
	defaultMaxAttempts   = 10
)

// Outbox service sentinel errors.
var (
	ErrNilTx          = errors.New("outbox: nil transaction")
	ErrEmptyEventType = errors.New("outbox: empty event type")
	ErrNilStore       = errors.New("outbox: nil store")
	ErrNilHandler     = errors.New("outbox: nil handler")
)

// Event represents a row in integration.outbox_events.
type Event struct {
	ID            int64
	TenantID      int64
	EventType     string
	Payload       json.RawMessage
	Status        string
	Attempts      int
	NextAttemptAt time.Time
	LockedUntil   *time.Time
	LockedBy      *string
	LastError     *string
	CreatedAt     time.Time
	DispatchedAt  *time.Time
}

// Publisher writes outbox events inside the caller's database transaction and
// notifies relays via PostgreSQL NOTIFY.
type Publisher struct{}

// NewPublisher returns a new transactional outbox Publisher.
func NewPublisher() *Publisher {
	return &Publisher{}
}

// PublishTx inserts an outbox event into integration.outbox_events within tx
// and emits SELECT pg_notify('urmail_outbox', $1) with the new event ID.
func (p *Publisher) PublishTx(ctx context.Context, tx pgx.Tx, tenantID int64, eventType string, payload any) (int64, error) {
	if tx == nil {
		return 0, ErrNilTx
	}
	if eventType == "" {
		return 0, ErrEmptyEventType
	}

	rawPayload, err := marshalPayload(payload)
	if err != nil {
		return 0, fmt.Errorf("outbox: marshal payload: %w", err)
	}

	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO integration.outbox_events (tenant_id, event_type, payload)
		 VALUES ($1, $2, $3)
		 RETURNING id`,
		tenantID, eventType, rawPayload,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("outbox: insert event: %w", err)
	}

	if _, err := tx.Exec(ctx, `SELECT pg_notify('urmail_outbox', $1)`, strconv.FormatInt(id, 10)); err != nil {
		return 0, fmt.Errorf("outbox: notify: %w", err)
	}

	return id, nil
}

func marshalPayload(payload any) ([]byte, error) {
	switch v := payload.(type) {
	case nil:
		return []byte("{}"), nil
	case json.RawMessage:
		if len(v) == 0 {
			return []byte("{}"), nil
		}
		return v, nil
	case []byte:
		if len(v) == 0 {
			return []byte("{}"), nil
		}
		return v, nil
	default:
		return json.Marshal(v)
	}
}

// Store abstracts outbox persistence operations for Relay.
type Store interface {
	LeaseClaim(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Event, error)
	MarkDispatched(ctx context.Context, id int64, workerID string) error
	ScheduleRetry(ctx context.Context, id int64, workerID string, attempts int, nextAttemptAt time.Time, lastError string) error
	MarkFailed(ctx context.Context, id int64, workerID string, attempts int, lastError string) error
}

// WakeupSource blocks until a new notification arrives or ctx is canceled.
type WakeupSource interface {
	WaitForNotification(ctx context.Context) error
}

// Handler processes a single claimed outbox event.
type Handler func(ctx context.Context, ev Event) error

// RelayConfig configures an outbox Relay.
type RelayConfig struct {
	WorkerID      string
	BatchSize     int
	LeaseDuration time.Duration
	PollInterval  time.Duration
	MaxAttempts   int
	Backoff       func(attempt int) time.Duration
	Now           func() time.Time
	Wakeup        WakeupSource
}

// Relay claims leased outbox events and dispatches them to a Handler.
type Relay struct {
	store   Store
	handler Handler
	cfg     RelayConfig
}

// NewRelay constructs a Relay with sensible defaults.
func NewRelay(store Store, handler Handler, cfg RelayConfig) (*Relay, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if handler == nil {
		return nil, ErrNilHandler
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = "outbox-relay"
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = defaultBatchSize
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = defaultLeaseDuration
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultMaxAttempts
	}
	if cfg.Backoff == nil {
		cfg.Backoff = defaultBackoff
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Relay{
		store:   store,
		handler: handler,
		cfg:     cfg,
	}, nil
}

func defaultBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return 5 * time.Second
	}
	if attempt > 10 {
		return 15 * time.Minute
	}
	d := 5 * time.Second << (attempt - 1)
	if d > 15*time.Minute {
		return 15 * time.Minute
	}
	return d
}

// Run runs the relay loop until ctx is canceled, waking up on both pg_notify
// events (if Wakeup is configured) and the fallback poll ticker.
func (r *Relay) Run(ctx context.Context) error {
	if err := r.drain(ctx); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	wakeCh := make(chan struct{}, 1)
	if r.cfg.Wakeup != nil {
		go r.listenLoop(ctx, wakeCh)
	}

	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wakeCh:
		case <-ticker.C:
		}
		if err := r.drain(ctx); err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (r *Relay) listenLoop(ctx context.Context, wakeCh chan<- struct{}) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := r.cfg.Wakeup.WaitForNotification(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
}

func (r *Relay) drain(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := r.ProcessBatch(ctx)
		if err != nil {
			return err
		}
		if n < r.cfg.BatchSize {
			return nil
		}
	}
}

// ProcessBatch claims up to BatchSize events and dispatches each one.
func (r *Relay) ProcessBatch(ctx context.Context) (int, error) {
	events, err := r.store.LeaseClaim(ctx, r.cfg.WorkerID, r.cfg.BatchSize, r.cfg.LeaseDuration)
	if err != nil {
		return 0, fmt.Errorf("outbox: lease claim: %w", err)
	}

	for _, ev := range events {
		if err := r.handler(ctx, ev); err != nil {
			attempts := ev.Attempts + 1
			if attempts >= r.cfg.MaxAttempts {
				if markErr := r.store.MarkFailed(ctx, ev.ID, r.cfg.WorkerID, attempts, err.Error()); markErr != nil {
					return len(events), fmt.Errorf("outbox: mark failed: %w", markErr)
				}
				continue
			}
			nextAttempt := r.cfg.Now().Add(r.cfg.Backoff(attempts))
			if retryErr := r.store.ScheduleRetry(ctx, ev.ID, r.cfg.WorkerID, attempts, nextAttempt, err.Error()); retryErr != nil {
				return len(events), fmt.Errorf("outbox: schedule retry: %w", retryErr)
			}
			continue
		}

		if err := r.store.MarkDispatched(ctx, ev.ID, r.cfg.WorkerID); err != nil {
			return len(events), fmt.Errorf("outbox: mark dispatched: %w", err)
		}
	}

	return len(events), nil
}

// PGStore implements Store against PostgreSQL integration.outbox_events.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed outbox Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// LeaseClaim atomically claims due outbox events using FOR UPDATE SKIP LOCKED.
func (s *PGStore) LeaseClaim(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Event, error) {
	rows, err := s.pool.Query(ctx,
		`WITH claimed AS (
			SELECT id
			FROM integration.outbox_events
			WHERE status IN ('pending', 'processing')
			  AND next_attempt_at <= now()
			  AND (locked_until IS NULL OR locked_until < now())
			ORDER BY next_attempt_at ASC, id ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE integration.outbox_events e
		SET status = 'processing',
		    locked_until = now() + ($2 * interval '1 millisecond'),
		    locked_by = $3
		FROM claimed
		WHERE e.id = claimed.id
		RETURNING e.id, e.tenant_id, e.event_type, e.payload, e.status, e.attempts,
		          e.next_attempt_at, e.locked_until, e.locked_by, e.last_error,
		          e.created_at, e.dispatched_at`,
		limit, leaseDuration.Milliseconds(), workerID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(
			&ev.ID, &ev.TenantID, &ev.EventType, &ev.Payload, &ev.Status, &ev.Attempts,
			&ev.NextAttemptAt, &ev.LockedUntil, &ev.LockedBy, &ev.LastError,
			&ev.CreatedAt, &ev.DispatchedAt,
		); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

// MarkDispatched marks an event as dispatched and releases its lease.
func (s *PGStore) MarkDispatched(ctx context.Context, id int64, workerID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE integration.outbox_events
		 SET status = 'dispatched',
		     dispatched_at = now(),
		     locked_until = NULL,
		     locked_by = NULL,
		     last_error = NULL
		 WHERE id = $1 AND locked_by = $2`,
		id, workerID,
	)
	return err
}

// ScheduleRetry records a failed attempt and schedules the next retry.
func (s *PGStore) ScheduleRetry(ctx context.Context, id int64, workerID string, attempts int, nextAttemptAt time.Time, lastError string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE integration.outbox_events
		 SET status = 'pending',
		     attempts = $3,
		     next_attempt_at = $4,
		     last_error = $5,
		     locked_until = NULL,
		     locked_by = NULL
		 WHERE id = $1 AND locked_by = $2`,
		id, workerID, attempts, nextAttemptAt, lastError,
	)
	return err
}

// MarkFailed marks an event as permanently failed after exhausting retries.
func (s *PGStore) MarkFailed(ctx context.Context, id int64, workerID string, attempts int, lastError string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE integration.outbox_events
		 SET status = 'failed',
		     attempts = $3,
		     last_error = $4,
		     locked_until = NULL,
		     locked_by = NULL
		 WHERE id = $1 AND locked_by = $2`,
		id, workerID, attempts, lastError,
	)
	return err
}

// PGWakeupSource listens on the urmail_outbox PostgreSQL channel.
type PGWakeupSource struct {
	pool *pgxpool.Pool
}

// NewPGWakeupSource returns a WakeupSource backed by PostgreSQL LISTEN/NOTIFY.
func NewPGWakeupSource(pool *pgxpool.Pool) *PGWakeupSource {
	return &PGWakeupSource{pool: pool}
}

// WaitForNotification acquires a connection, executes LISTEN urmail_outbox, and
// waits for a notification until ctx is canceled.
func (w *PGWakeupSource) WaitForNotification(ctx context.Context) error {
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+NotifyChannel); err != nil {
		return err
	}
	_, err = conn.Conn().WaitForNotification(ctx)
	return err
}
