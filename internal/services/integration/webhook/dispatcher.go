// Package webhook implements Standard Webhooks delivery, SSRF-guarded HTTP
// dispatch, exponential backoff up to 72 hours, endpoint auto-disable, and replay.
package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

// Webhook delivery statuses.
const (
	StatusPending   = "pending"
	StatusDelivered = "delivered"
	StatusFailed    = "failed"

	defaultRequestTimeout         = 10 * time.Second
	defaultMaxConsecutiveFailures = 10
)

// Webhook dispatcher sentinel errors.
var (
	ErrNilStore         = errors.New("webhook: nil store")
	ErrDeliveryNotFound = errors.New("webhook: delivery not found")
	ErrEndpointNotFound = errors.New("webhook: endpoint not found")
)

// Endpoint represents a tenant webhook subscription in integration.webhook_endpoints.
type Endpoint struct {
	ID                  int64
	TenantID            int64
	URL                 string
	Secret              []byte
	SecretEncrypted     string
	EventTypes          []string
	Enabled             bool
	ConsecutiveFailures int
	DisabledReason      string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// Delivery represents a webhook delivery attempt in integration.webhook_deliveries.
type Delivery struct {
	ID            int64
	TenantID      int64
	EndpointID    int64
	EventID       int64
	EventType     string
	Attempt       int
	Status        string
	HTTPStatus    *int
	Error         *string
	NextRetryAt   *time.Time
	FirstFailedAt *time.Time
	CreatedAt     time.Time
	DeliveredAt   *time.Time
}

// Store abstracts persistence for webhook endpoints and deliveries.
type Store interface {
	ListEnabledEndpoints(ctx context.Context, tenantID int64, eventType string) ([]Endpoint, error)
	GetEndpoint(ctx context.Context, tenantID, endpointID int64) (Endpoint, error)
	CreateDelivery(ctx context.Context, d Delivery) (int64, error)
	GetDelivery(ctx context.Context, tenantID, deliveryID int64) (Delivery, []byte, error)
	MarkDeliverySucceeded(ctx context.Context, tenantID, deliveryID, endpointID int64, httpStatus int, deliveredAt time.Time) error
	MarkDeliveryFailed(ctx context.Context, tenantID, deliveryID, endpointID int64, attempt int, httpStatus *int, errMsg string, nextRetryAt *time.Time, firstFailedAt time.Time, disableEndpoint bool, disabledReason string) error
}

// Config configures a webhook Dispatcher.
type Config struct {
	Guard                  *ssrf.Guard
	HTTPClient             *http.Client
	RequestTimeout         time.Duration
	MaxConsecutiveFailures int
	SecretEncryptor        func(ctx context.Context, plaintext string) (string, error)
	SecretDecryptor        func(ctx context.Context, encrypted string) ([]byte, error)
	Now                    func() time.Time
}

// Dispatcher signs and delivers webhook events using Standard Webhooks and SSRF guards.
type Dispatcher struct {
	store                  Store
	guard                  *ssrf.Guard
	client                 *http.Client
	maxConsecutiveFailures int
	encryptSecret          func(ctx context.Context, plaintext string) (string, error)
	decryptSecret          func(ctx context.Context, encrypted string) ([]byte, error)
	now                    func() time.Time
}

// NewDispatcher constructs a webhook Dispatcher.
func NewDispatcher(store Store, cfg Config) (*Dispatcher, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	guard := cfg.Guard
	if guard == nil {
		guard = &ssrf.Guard{}
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	client := cfg.HTTPClient
	if client == nil {
		client = guard.NewHTTPClient(timeout)
	}
	maxFailures := cfg.MaxConsecutiveFailures
	if maxFailures <= 0 {
		maxFailures = defaultMaxConsecutiveFailures
	}
	encrypt := cfg.SecretEncryptor
	if encrypt == nil {
		encrypt = func(_ context.Context, plaintext string) (string, error) {
			return plaintext, nil
		}
	}
	decrypt := cfg.SecretDecryptor
	if decrypt == nil {
		decrypt = func(_ context.Context, encrypted string) ([]byte, error) {
			return []byte(encrypted), nil
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Dispatcher{
		store:                  store,
		guard:                  guard,
		client:                 client,
		maxConsecutiveFailures: maxFailures,
		encryptSecret:          encrypt,
		decryptSecret:          decrypt,
		now:                    nowFn,
	}, nil
}

// DispatchEvent fans out an outbox event to all enabled tenant endpoints subscribed
// to eventType.
func (d *Dispatcher) DispatchEvent(ctx context.Context, tenantID, eventID int64, eventType string, payload []byte) error {
	if eventType == "auth.login_challenge.v1" {
		// Security-sensitive login challenge tokens must never be sent to external HTTP webhooks.
		return nil
	}
	endpoints, err := d.store.ListEnabledEndpoints(ctx, tenantID, eventType)
	if err != nil {
		return fmt.Errorf("webhook: list endpoints: %w", err)
	}

	var firstErr error
	for _, ep := range endpoints {
		if !ep.Enabled {
			continue
		}
		if len(ep.EventTypes) > 0 && !slices.Contains(ep.EventTypes, eventType) {
			continue
		}

		del := Delivery{
			TenantID:   tenantID,
			EndpointID: ep.ID,
			EventID:    eventID,
			EventType:  eventType,
			Attempt:    0,
			Status:     StatusPending,
		}
		id, err := d.store.CreateDelivery(ctx, del)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("webhook: create delivery: %w", err)
			}
			continue
		}
		del.ID = id

		if err := d.DeliverAttempt(ctx, ep, del, payload); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Replay re-attempts delivery of a previously recorded webhook delivery.
func (d *Dispatcher) Replay(ctx context.Context, tenantID, deliveryID int64) error {
	prev, payload, err := d.store.GetDelivery(ctx, tenantID, deliveryID)
	if err != nil {
		return fmt.Errorf("webhook: get delivery: %w", err)
	}
	ep, err := d.store.GetEndpoint(ctx, tenantID, prev.EndpointID)
	if err != nil {
		return fmt.Errorf("webhook: get endpoint: %w", err)
	}

	replayDel := Delivery{
		TenantID:      tenantID,
		EndpointID:    ep.ID,
		EventID:       prev.EventID,
		EventType:     prev.EventType,
		Attempt:       prev.Attempt + 1,
		Status:        StatusPending,
		FirstFailedAt: prev.FirstFailedAt,
	}
	id, err := d.store.CreateDelivery(ctx, replayDel)
	if err != nil {
		return fmt.Errorf("webhook: create replay delivery: %w", err)
	}
	replayDel.ID = id

	return d.DeliverAttempt(ctx, ep, replayDel, payload)
}

// DeliverAttempt validates the endpoint URL with the SSRF guard, signs the
// payload using Standard Webhooks, sends the HTTP POST request, and records the outcome.
func (d *Dispatcher) DeliverAttempt(ctx context.Context, ep Endpoint, del Delivery, payload []byte) error {
	now := d.now().UTC()

	if err := d.guard.ValidateURL(ctx, ep.URL); err != nil {
		return d.recordFailure(ctx, ep, del, now, nil, err)
	}

	secret := ep.Secret
	if len(secret) == 0 {
		var err error
		secret, err = d.decryptSecret(ctx, ep.SecretEncrypted)
		if err != nil {
			return d.recordFailure(ctx, ep, del, now, nil, fmt.Errorf("decrypt secret: %w", err))
		}
	}

	msgID := fmt.Sprintf("msg_%d_%d", del.EventID, del.ID)
	sig, err := webhooks.Sign(secret, msgID, now, payload)
	if err != nil {
		return d.recordFailure(ctx, ep, del, now, nil, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(payload))
	if err != nil {
		return d.recordFailure(ctx, ep, del, now, nil, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "urMail-Webhooks/1.0")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)

	resp, err := d.client.Do(req)
	if err != nil {
		return d.recordFailure(ctx, ep, del, now, nil, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := d.store.MarkDeliverySucceeded(ctx, ep.TenantID, del.ID, ep.ID, resp.StatusCode, now); err != nil {
			return fmt.Errorf("webhook: mark delivered: %w", err)
		}
		return nil
	}

	status := resp.StatusCode
	return d.recordFailure(ctx, ep, del, now, &status, fmt.Errorf("webhook: remote returned HTTP %d", status))
}

func (d *Dispatcher) recordFailure(ctx context.Context, ep Endpoint, del Delivery, now time.Time, httpStatus *int, cause error) error {
	firstFailedAt := now
	if del.FirstFailedAt != nil && !del.FirstFailedAt.IsZero() {
		firstFailedAt = *del.FirstFailedAt
	}

	newFailures := ep.ConsecutiveFailures + 1
	var disable bool
	var disabledReason string

	if webhooks.ShouldDisable(firstFailedAt, now) {
		disable = true
		disabledReason = "disabled after 72h retry window exceeded"
	} else if d.maxConsecutiveFailures > 0 && newFailures >= d.maxConsecutiveFailures {
		disable = true
		disabledReason = fmt.Sprintf("disabled after %d consecutive failures", newFailures)
	}

	var nextRetryAt *time.Time
	if !disable {
		next := now.Add(webhooks.NextBackoff(del.Attempt))
		nextRetryAt = &next
	}

	if err := d.store.MarkDeliveryFailed(
		ctx,
		ep.TenantID,
		del.ID,
		ep.ID,
		del.Attempt,
		httpStatus,
		cause.Error(),
		nextRetryAt,
		firstFailedAt,
		disable,
		disabledReason,
	); err != nil {
		return fmt.Errorf("webhook: mark failed (%w): %w", cause, err)
	}

	return cause
}

// PGStore implements Store against PostgreSQL integration.webhook_endpoints
// and integration.webhook_deliveries with tenant RLS via SET LOCAL.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed webhook Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListEnabledEndpoints returns enabled webhook endpoints subscribed to eventType.
func (s *PGStore) ListEnabledEndpoints(ctx context.Context, tenantID int64, eventType string) ([]Endpoint, error) {
	var out []Endpoint
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, url, secret_encrypted, event_types, enabled,
			        consecutive_failures, COALESCE(disabled_reason, ''), created_at, updated_at
			 FROM integration.webhook_endpoints
			 WHERE tenant_id = $1
			   AND enabled = true
			   AND (cardinality(event_types) = 0 OR $2 = ANY(event_types))
			 ORDER BY id ASC`,
			tenantID, eventType,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var ep Endpoint
			if err := rows.Scan(
				&ep.ID, &ep.TenantID, &ep.URL, &ep.SecretEncrypted, &ep.EventTypes,
				&ep.Enabled, &ep.ConsecutiveFailures, &ep.DisabledReason, &ep.CreatedAt, &ep.UpdatedAt,
			); err != nil {
				return err
			}
			out = append(out, ep)
		}
		return rows.Err()
	})
	return out, err
}

// GetEndpoint fetches a webhook endpoint by tenantID and endpointID.
func (s *PGStore) GetEndpoint(ctx context.Context, tenantID, endpointID int64) (Endpoint, error) {
	var ep Endpoint
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, url, secret_encrypted, event_types, enabled,
			        consecutive_failures, COALESCE(disabled_reason, ''), created_at, updated_at
			 FROM integration.webhook_endpoints
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, endpointID,
		).Scan(
			&ep.ID, &ep.TenantID, &ep.URL, &ep.SecretEncrypted, &ep.EventTypes,
			&ep.Enabled, &ep.ConsecutiveFailures, &ep.DisabledReason, &ep.CreatedAt, &ep.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEndpointNotFound
		}
		return err
	})
	return ep, err
}

// CreateDelivery inserts a new webhook delivery record and returns its ID.
func (s *PGStore) CreateDelivery(ctx context.Context, d Delivery) (int64, error) {
	var id int64
	err := s.withTenantTx(ctx, d.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO integration.webhook_deliveries
			 (tenant_id, endpoint_id, event_id, event_type, attempt, status, first_failed_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 RETURNING id`,
			d.TenantID, d.EndpointID, d.EventID, d.EventType, d.Attempt, d.Status, d.FirstFailedAt,
		).Scan(&id)
	})
	return id, err
}

// GetDelivery fetches a webhook delivery and its outbox event payload.
func (s *PGStore) GetDelivery(ctx context.Context, tenantID, deliveryID int64) (Delivery, []byte, error) {
	var d Delivery
	var payload []byte
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT wd.id, wd.tenant_id, wd.endpoint_id, wd.event_id, wd.event_type,
			        wd.attempt, wd.status, wd.http_status, wd.error, wd.next_retry_at,
			        wd.first_failed_at, wd.created_at, wd.delivered_at, oe.payload
			 FROM integration.webhook_deliveries wd
			 JOIN integration.outbox_events oe ON oe.id = wd.event_id
			 WHERE wd.tenant_id = $1 AND wd.id = $2`,
			tenantID, deliveryID,
		).Scan(
			&d.ID, &d.TenantID, &d.EndpointID, &d.EventID, &d.EventType,
			&d.Attempt, &d.Status, &d.HTTPStatus, &d.Error, &d.NextRetryAt,
			&d.FirstFailedAt, &d.CreatedAt, &d.DeliveredAt, &payload,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDeliveryNotFound
		}
		return err
	})
	return d, payload, err
}

// MarkDeliverySucceeded marks a webhook delivery as delivered and resets failure count.
func (s *PGStore) MarkDeliverySucceeded(ctx context.Context, tenantID, deliveryID, endpointID int64, httpStatus int, deliveredAt time.Time) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.webhook_deliveries
			 SET status = 'delivered',
			     http_status = $3,
			     error = NULL,
			     next_retry_at = NULL,
			     delivered_at = $4
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, deliveryID, httpStatus, deliveredAt,
		); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE integration.webhook_endpoints
			 SET consecutive_failures = 0,
			     updated_at = now()
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, endpointID,
		)
		return err
	})
}

// MarkDeliveryFailed records a failed delivery attempt and optionally disables the endpoint.
func (s *PGStore) MarkDeliveryFailed(ctx context.Context, tenantID, deliveryID, endpointID int64, attempt int, httpStatus *int, errMsg string, nextRetryAt *time.Time, firstFailedAt time.Time, disableEndpoint bool, disabledReason string) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.webhook_deliveries
			 SET status = 'failed',
			     attempt = $3,
			     http_status = $4,
			     error = $5,
			     next_retry_at = $6,
			     first_failed_at = $7
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, deliveryID, attempt, httpStatus, errMsg, nextRetryAt, firstFailedAt,
		); err != nil {
			return err
		}

		if disableEndpoint {
			_, err := tx.Exec(ctx,
				`UPDATE integration.webhook_endpoints
				 SET consecutive_failures = consecutive_failures + 1,
				     enabled = false,
				     disabled_reason = $3,
				     updated_at = now()
				 WHERE tenant_id = $1 AND id = $2`,
				tenantID, endpointID, disabledReason,
			)
			return err
		}

		_, err := tx.Exec(ctx,
			`UPDATE integration.webhook_endpoints
			 SET consecutive_failures = consecutive_failures + 1,
			     updated_at = now()
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, endpointID,
		)
		return err
	})
}

type endpointManager interface {
	ListEndpoints(ctx context.Context, tenantID int64) ([]Endpoint, error)
	CreateEndpoint(ctx context.Context, tenantID int64, targetURL string, eventTypes []string, secret string) (Endpoint, error)
	DeleteEndpoint(ctx context.Context, tenantID, endpointID int64) error
}

type endpointUpdater interface {
	UpdateEndpointEnabled(ctx context.Context, tenantID, endpointID int64, enabled bool) (Endpoint, error)
}

type deliveryLister interface {
	ListDeliveries(ctx context.Context, tenantID, endpointID int64, cursor string, limit int) ([]Delivery, string, bool, error)
}

// ListEndpoints returns all webhook endpoints configured for tenantID.
func (d *Dispatcher) ListEndpoints(ctx context.Context, tenantID int64) ([]Endpoint, error) {
	mgr, ok := d.store.(endpointManager)
	if !ok {
		return nil, nil
	}
	return mgr.ListEndpoints(ctx, tenantID)
}

// CreateEndpoint creates a tenant webhook endpoint after validating its URL against SSRF rules.
func (d *Dispatcher) CreateEndpoint(ctx context.Context, tenantID int64, targetURL string, eventTypes []string, secret string) (Endpoint, error) {
	for _, ev := range eventTypes {
		if strings.TrimSpace(ev) == "auth.login_challenge.v1" {
			return Endpoint{}, errors.New("webhook: auth.login_challenge.v1 cannot be subscribed by external webhooks")
		}
	}
	mgr, ok := d.store.(endpointManager)
	if !ok {
		return Endpoint{}, errors.New("webhook: endpoint creation unsupported by store")
	}
	if err := d.guard.ValidateURL(ctx, targetURL); err != nil {
		return Endpoint{}, err
	}
	storedSecret, err := d.encryptSecret(ctx, secret)
	if err != nil {
		return Endpoint{}, fmt.Errorf("webhook: encrypt secret: %w", err)
	}
	return mgr.CreateEndpoint(ctx, tenantID, targetURL, eventTypes, storedSecret)
}

// ListDeliveries returns cursor-paginated delivery attempts for an endpoint.
func (d *Dispatcher) ListDeliveries(ctx context.Context, tenantID, endpointID int64, cursor string, limit int) ([]Delivery, string, bool, error) {
	lister, ok := d.store.(deliveryLister)
	if !ok {
		return nil, "", false, nil
	}
	return lister.ListDeliveries(ctx, tenantID, endpointID, cursor, limit)
}

// DeleteEndpoint deletes a tenant webhook endpoint by ID.
func (d *Dispatcher) DeleteEndpoint(ctx context.Context, tenantID, endpointID int64) error {
	mgr, ok := d.store.(endpointManager)
	if !ok {
		return errors.New("webhook: endpoint deletion unsupported by store")
	}
	return mgr.DeleteEndpoint(ctx, tenantID, endpointID)
}

// UpdateEndpointEnabled updates the enabled state of a tenant webhook endpoint.
func (d *Dispatcher) UpdateEndpointEnabled(ctx context.Context, tenantID, endpointID int64, enabled bool) (Endpoint, error) {
	upd, ok := d.store.(endpointUpdater)
	if !ok {
		return Endpoint{}, errors.New("webhook: endpoint update unsupported by store")
	}
	return upd.UpdateEndpointEnabled(ctx, tenantID, endpointID, enabled)
}

// ListEndpoints lists all webhook endpoints for tenantID.
func (s *PGStore) ListEndpoints(ctx context.Context, tenantID int64) ([]Endpoint, error) {
	var out []Endpoint
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, url, event_types, enabled,
			        consecutive_failures, COALESCE(disabled_reason, ''), created_at, updated_at
			 FROM integration.webhook_endpoints
			 WHERE tenant_id = $1
			 ORDER BY id DESC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ep Endpoint
			if err := rows.Scan(
				&ep.ID, &ep.TenantID, &ep.URL, &ep.EventTypes, &ep.Enabled,
				&ep.ConsecutiveFailures, &ep.DisabledReason, &ep.CreatedAt, &ep.UpdatedAt,
			); err != nil {
				return err
			}
			out = append(out, ep)
		}
		return rows.Err()
	})
	return out, err
}

// CreateEndpoint inserts a webhook endpoint for tenantID.
func (s *PGStore) CreateEndpoint(ctx context.Context, tenantID int64, targetURL string, eventTypes []string, secret string) (Endpoint, error) {
	if eventTypes == nil {
		eventTypes = []string{}
	}
	var ep Endpoint
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO integration.webhook_endpoints (tenant_id, url, secret_encrypted, event_types, enabled)
			 VALUES ($1, $2, $3, $4, true)
			 RETURNING id, tenant_id, url, event_types, enabled, consecutive_failures,
			           COALESCE(disabled_reason, ''), created_at, updated_at`,
			tenantID, targetURL, secret, eventTypes,
		).Scan(
			&ep.ID, &ep.TenantID, &ep.URL, &ep.EventTypes, &ep.Enabled,
			&ep.ConsecutiveFailures, &ep.DisabledReason, &ep.CreatedAt, &ep.UpdatedAt,
		)
	})
	return ep, err
}

// DeleteEndpoint deletes a webhook endpoint for tenantID.
func (s *PGStore) DeleteEndpoint(ctx context.Context, tenantID, endpointID int64) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM integration.webhook_endpoints WHERE tenant_id = $1 AND id = $2`,
			tenantID, endpointID,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrEndpointNotFound
		}
		return nil
	})
}

// UpdateEndpointEnabled updates the enabled status of a webhook endpoint for tenantID.
func (s *PGStore) UpdateEndpointEnabled(ctx context.Context, tenantID, endpointID int64, enabled bool) (Endpoint, error) {
	var ep Endpoint
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`UPDATE integration.webhook_endpoints
			 SET enabled = $3,
			     disabled_reason = CASE WHEN $3 THEN '' ELSE disabled_reason END,
			     consecutive_failures = CASE WHEN $3 THEN 0 ELSE consecutive_failures END,
			     updated_at = now()
			 WHERE tenant_id = $1 AND id = $2
			 RETURNING id, tenant_id, url, event_types, enabled, consecutive_failures,
			           COALESCE(disabled_reason, ''), created_at, updated_at`,
			tenantID, endpointID, enabled,
		).Scan(
			&ep.ID, &ep.TenantID, &ep.URL, &ep.EventTypes, &ep.Enabled,
			&ep.ConsecutiveFailures, &ep.DisabledReason, &ep.CreatedAt, &ep.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEndpointNotFound
		}
		return err
	})
	return ep, err
}

// ListDeliveries lists cursor-paginated delivery attempts for an endpoint belonging to tenantID.
func (s *PGStore) ListDeliveries(ctx context.Context, tenantID, endpointID int64, cursor string, limit int) ([]Delivery, string, bool, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var cursorID int64
	if cursor != "" {
		parsed, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || parsed <= 0 {
			return nil, "", false, errors.New("webhook: invalid cursor")
		}
		cursorID = parsed
	}
	var items []Delivery
	var nextCursor string
	var hasMore bool
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM integration.webhook_endpoints WHERE tenant_id = $1 AND id = $2)`,
			tenantID, endpointID,
		).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrEndpointNotFound
		}
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, endpoint_id, event_id, event_type, attempt, status,
			        http_status, error, next_retry_at, first_failed_at, created_at, delivered_at
			 FROM integration.webhook_deliveries
			 WHERE tenant_id = $1
			   AND endpoint_id = $2
			   AND ($3::bigint = 0 OR id < $3)
			 ORDER BY id DESC
			 LIMIT $4`,
			tenantID, endpointID, cursorID, limit+1,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Delivery
			if err := rows.Scan(
				&d.ID, &d.TenantID, &d.EndpointID, &d.EventID, &d.EventType, &d.Attempt, &d.Status,
				&d.HTTPStatus, &d.Error, &d.NextRetryAt, &d.FirstFailedAt, &d.CreatedAt, &d.DeliveredAt,
			); err != nil {
				return err
			}
			items = append(items, d)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) > limit {
			hasMore = true
			items = items[:limit]
			nextCursor = strconv.FormatInt(items[len(items)-1].ID, 10)
		}
		return nil
	})
	return items, nextCursor, hasMore, err
}
