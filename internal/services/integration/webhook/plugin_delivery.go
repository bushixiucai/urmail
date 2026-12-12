package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

const (
	// PluginDeliveryStatusPending indicates an event delivery awaiting attempt or retry.
	PluginDeliveryStatusPending = "pending"
	// PluginDeliveryStatusDelivered indicates the plugin host accepted the event (2xx).
	PluginDeliveryStatusDelivered = "delivered"
	// PluginDeliveryStatusAcked indicates the plugin explicitly acknowledged processing.
	PluginDeliveryStatusAcked = "acked"
	// PluginDeliveryStatusDeadLetter indicates retries were exhausted and the delivery was dead-lettered.
	PluginDeliveryStatusDeadLetter = "dead_letter"

	defaultPluginHostBaseURL = "http://urmail-plugin-host:18082"
	defaultPluginMaxAttempts = 10
)

var (
	// ErrNilPluginDeliveryStore is returned when NewPluginDispatcher receives a nil store.
	ErrNilPluginDeliveryStore = errors.New("webhook: nil plugin delivery store")
	// ErrPluginDeliveryNotFound is returned when a plugin delivery record does not exist.
	ErrPluginDeliveryNotFound = errors.New("webhook: plugin delivery not found")
	errPluginResultNotStored  = errors.New("webhook: plugin delivery result not recorded")
)

// PluginSubscription represents an enabled plugin's subscription to a core event type
// in integration.plugin_event_subscriptions.
type PluginSubscription struct {
	PluginID            string
	EventType           string
	Enabled             bool
	SigningSecret       []byte
	TargetURL           string
	ConsecutiveFailures int
	DisabledReason      string
}

// PluginDelivery tracks a single event delivery attempt to urmail-plugin-host.
type PluginDelivery struct {
	ID             int64
	TenantID       int64
	PluginID       string
	EventID        int64
	EventType      string
	ProviderOnly   bool
	Payload        []byte
	Attempt        int
	Status         string
	HTTPStatus     *int
	Error          *string
	NextRetryAt    *time.Time
	LeaseUntil     *time.Time
	FirstFailedAt  *time.Time
	CreatedAt      time.Time
	DeliveredAt    *time.Time
	AckedAt        *time.Time
	DeadLetteredAt *time.Time
}

// PluginDeliveryStore abstracts persistence for plugin event subscriptions, deliveries, and dead-letters.
type PluginDeliveryStore interface {
	ListSubscribedPlugins(ctx context.Context, tenantID int64, eventType string) ([]PluginSubscription, error)
	GetPluginSubscription(ctx context.Context, pluginID, eventType string) (PluginSubscription, error)
	CreatePluginDelivery(ctx context.Context, d PluginDelivery) (int64, error)
	GetPluginDelivery(ctx context.Context, deliveryID int64) (PluginDelivery, error)
	ClaimDuePluginDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]PluginDelivery, error)
	MarkPluginDeliverySucceeded(ctx context.Context, deliveryID int64, pluginID string, attempt, httpStatus int, deliveredAt time.Time) error
	MarkPluginDeliveryFailed(ctx context.Context, deliveryID int64, pluginID string, attempt int, httpStatus *int, errMsg string, nextRetryAt *time.Time, firstFailedAt time.Time, deadLetter bool, deadLetterReason string) error
	MarkPluginDeliveryAcked(ctx context.Context, deliveryID int64, pluginID string, ackedAt time.Time) error
}

// PluginDeliveryConfig configures a PluginDispatcher.
type PluginDeliveryConfig struct {
	PluginHostBaseURL string
	HTTPClient        *http.Client
	RequestTimeout    time.Duration
	MaxAttempts       int
	Now               func() time.Time
	Authorize         func(context.Context, PluginDelivery) (bool, error)
	// OnAttempt（可选）在每次投递尝试结束后调用，只带结果元数据（不含载荷）；
	// 网关用它为自定义事件写运行记录（event_deliver）。回调失败不得影响投递，且不得阻塞。
	OnAttempt func(context.Context, PluginDelivery, PluginDeliveryAttempt)
}

// PluginDeliveryAttempt 描述一次投递尝试的结果元数据。
type PluginDeliveryAttempt struct {
	// Outcome 是稳定结果码：ok、authorization_denied、authorization_unavailable、transport_error、
	// http_<状态码>、subscription_revoked 等；长度 ≤ 64。
	Outcome    string
	HTTPStatus *int
	Duration   time.Duration
}

// PluginDispatcher delivers core outbox events to subscribed WASM plugins via urmail-plugin-host
// using Standard Webhooks HMAC signatures, exponential backoff retries, and dead-letter tracking.
type PluginDispatcher struct {
	store       PluginDeliveryStore
	baseURL     string
	client      *http.Client
	maxAttempts int
	timeout     time.Duration
	now         func() time.Time
	authorize   func(context.Context, PluginDelivery) (bool, error)
	onAttempt   func(context.Context, PluginDelivery, PluginDeliveryAttempt)
}

// NewPluginDispatcher constructs a PluginDispatcher.
func NewPluginDispatcher(store PluginDeliveryStore, cfg PluginDeliveryConfig) (*PluginDispatcher, error) {
	if store == nil {
		return nil, ErrNilPluginDeliveryStore
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.PluginHostBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultPluginHostBaseURL
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	maxAttempts := cfg.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultPluginMaxAttempts
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &PluginDispatcher{
		store:       store,
		baseURL:     baseURL,
		client:      client,
		maxAttempts: maxAttempts,
		timeout:     timeout,
		now:         nowFn,
		authorize:   cfg.Authorize,
		onAttempt:   cfg.OnAttempt,
	}, nil
}

// DispatchEvent fans out an outbox event to all enabled plugins subscribed to eventType.
func (d *PluginDispatcher) DispatchEvent(ctx context.Context, tenantID, eventID int64, eventType string, payload []byte) error {
	return d.dispatch(ctx, tenantID, eventID, eventType, payload, true, false)
}

// EnqueueEvent durably records the fan-out without waiting for any plugin host.
func (d *PluginDispatcher) EnqueueEvent(ctx context.Context, tenantID, eventID int64, eventType string, payload []byte) error {
	return d.dispatch(ctx, tenantID, eventID, eventType, payload, false, false)
}

// EnqueueProviderEvent restricts a private member event to currently consented v5 subscriptions.
func (d *PluginDispatcher) EnqueueProviderEvent(ctx context.Context, tenantID, eventID int64, eventType string, payload []byte) error {
	if d.authorize == nil {
		return errors.New("webhook: provider event authorizer unavailable")
	}
	return d.dispatch(ctx, tenantID, eventID, eventType, payload, false, true)
}

func (d *PluginDispatcher) dispatch(ctx context.Context, tenantID, eventID int64, eventType string, payload []byte, immediate, providerOnly bool) error {
	subs, err := d.store.ListSubscribedPlugins(ctx, tenantID, eventType)
	if err != nil {
		return fmt.Errorf("webhook: list subscribed plugins: %w", err)
	}

	var targetPluginID string
	if eventType == "auth.login_challenge.v1" {
		var meta struct {
			TargetPluginID string `json:"target_plugin_id"`
		}
		if err := json.Unmarshal(payload, &meta); err != nil || strings.TrimSpace(meta.TargetPluginID) == "" {
			// Never broadcast login challenges without an explicit target_plugin_id.
			return nil
		}
		targetPluginID = strings.TrimSpace(meta.TargetPluginID)
	}

	var firstErr error
	for _, sub := range subs {
		if !sub.Enabled {
			continue
		}
		if sub.EventType != "" && sub.EventType != eventType {
			continue
		}
		if targetPluginID != "" && sub.PluginID != targetPluginID {
			continue
		}

		del := PluginDelivery{
			TenantID:     tenantID,
			PluginID:     sub.PluginID,
			EventID:      eventID,
			EventType:    eventType,
			Payload:      payload,
			ProviderOnly: providerOnly,
			Attempt:      -1,
			Status:       PluginDeliveryStatusPending,
			CreatedAt:    d.now().UTC(),
		}
		if d.authorize != nil {
			allowed, err := d.authorize(ctx, del)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("webhook: check plugin subscription: %w", err)
				}
				continue
			}
			if !allowed {
				continue
			}
		}
		del.NextRetryAt = &del.CreatedAt
		if immediate {
			del.Attempt = 0
			until := del.CreatedAt.Add(d.timeout + 30*time.Second)
			del.LeaseUntil = &until
		}
		id, err := d.store.CreatePluginDelivery(ctx, del)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("webhook: create plugin delivery: %w", err)
			}
			continue
		}
		if id == 0 || !immediate {
			continue
		}
		del.ID = id

		if err := d.DeliverAttempt(ctx, sub, del); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ProcessDueRetries retries pending plugin deliveries whose next_retry_at <= now.
func (d *PluginDispatcher) ProcessDueRetries(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	processed := 0
	for processed < limit && ctx.Err() == nil {
		now := d.now().UTC()
		// Claim only work we can start immediately, so a slow host cannot let
		// the remainder of a preclaimed batch expire behind it.
		due, err := d.store.ClaimDuePluginDeliveries(ctx, now, now.Add(d.timeout+30*time.Second), 1)
		if err != nil {
			return processed, fmt.Errorf("webhook: claim due plugin deliveries: %w", err)
		}
		if len(due) == 0 {
			break
		}
		del := due[0]
		sub, err := d.store.GetPluginSubscription(ctx, del.PluginID, del.EventType)
		switch {
		case errors.Is(err, ErrPluginDeliveryNotFound), err == nil && !sub.Enabled:
			err = d.store.MarkPluginDeliveryFailed(ctx, del.ID, del.PluginID, del.Attempt, nil, "subscription revoked", nil, now, true, "subscription revoked")
			d.report(ctx, del, PluginDeliveryAttempt{Outcome: "subscription_revoked"})
			if err != nil {
				return processed, err
			}
		case err != nil:
			err = d.recordFailure(ctx, PluginSubscription{PluginID: del.PluginID}, del, now, nil, fmt.Errorf("subscription lookup failed: %w", err))
			d.report(ctx, del, PluginDeliveryAttempt{Outcome: "subscription_unavailable"})
		default:
			err = d.DeliverAttempt(ctx, sub, del)
		}
		if errors.Is(err, errPluginResultNotStored) {
			return processed, err
		}
		processed++
	}
	return processed, ctx.Err()
}

// AckDelivery records an explicit acknowledgement from a plugin for a delivered event.
func (d *PluginDispatcher) AckDelivery(ctx context.Context, deliveryID int64, pluginID string) error {
	if deliveryID <= 0 {
		return ErrPluginDeliveryNotFound
	}
	return d.store.MarkPluginDeliveryAcked(ctx, deliveryID, strings.TrimSpace(pluginID), d.now().UTC())
}

// DeliverAttempt signs the payload with Standard Webhooks HMAC headers and POSTs it to
// urmail-plugin-host /_internal/events/:plugin_id, recording success, retry backoff, or dead-letter.
func (d *PluginDispatcher) DeliverAttempt(ctx context.Context, sub PluginSubscription, del PluginDelivery) error {
	started := time.Now()
	res := PluginDeliveryAttempt{Outcome: "delivery_failed"}
	err := d.deliverAttempt(ctx, sub, del, &res)
	res.Duration = time.Since(started)
	d.report(ctx, del, res)
	return err
}

// report 把一次尝试的结果元数据交给 OnAttempt；未配置时什么也不做。
func (d *PluginDispatcher) report(ctx context.Context, del PluginDelivery, res PluginDeliveryAttempt) {
	if d.onAttempt != nil {
		d.onAttempt(ctx, del, res)
	}
}

func (d *PluginDispatcher) deliverAttempt(ctx context.Context, sub PluginSubscription, del PluginDelivery, res *PluginDeliveryAttempt) error {
	now := d.now().UTC()
	requestCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	if d.authorize != nil {
		allowed, err := d.authorize(requestCtx, del)
		if err != nil {
			res.Outcome = "authorization_unavailable"
			return d.recordFailure(ctx, sub, del, now, nil, fmt.Errorf("event authorization unavailable: %w", err))
		}
		if !allowed {
			res.Outcome = "authorization_denied"
			err = d.store.MarkPluginDeliveryFailed(ctx, del.ID, sub.PluginID, del.Attempt, nil,
				"event authorization denied", nil, now, true, "event authorization denied")
			if err != nil {
				return errors.Join(errPluginResultNotStored, err)
			}
			return nil
		}
	}

	targetURL := strings.TrimSpace(sub.TargetURL)
	if targetURL == "" {
		targetURL = fmt.Sprintf("%s/_internal/events/%s", d.baseURL, url.PathEscape(sub.PluginID))
	}

	msgID := fmt.Sprintf("evt_%d_%d", del.EventID, del.ID)
	sig, err := webhooks.Sign(sub.SigningSecret, msgID, now, del.Payload)
	if err != nil {
		res.Outcome = "sign_failed"
		return d.recordFailure(ctx, sub, del, now, nil, err)
	}

	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, targetURL, bytes.NewReader(del.Payload))
	if err != nil {
		res.Outcome = "request_failed"
		return d.recordFailure(ctx, sub, del, now, nil, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "urMail-Plugin-Events/1.0")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)
	if del.EventType != "" {
		req.Header.Set("webhook-event-type", del.EventType)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		res.Outcome = "transport_error"
		return d.recordFailure(ctx, sub, del, now, nil, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	code := resp.StatusCode
	res.HTTPStatus = &code
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.Outcome = "ok"
		if err := d.store.MarkPluginDeliverySucceeded(ctx, del.ID, sub.PluginID, del.Attempt, resp.StatusCode, now); err != nil {
			return fmt.Errorf("%w: %w", errPluginResultNotStored, err)
		}
		return nil
	}

	status := resp.StatusCode
	res.Outcome = "http_" + strconv.Itoa(status)
	return d.recordFailure(ctx, sub, del, now, &status, fmt.Errorf("webhook: plugin host returned HTTP %d", status))
}

func (d *PluginDispatcher) recordFailure(ctx context.Context, sub PluginSubscription, del PluginDelivery, now time.Time, httpStatus *int, cause error) error {
	firstFailedAt := now
	if del.FirstFailedAt != nil && !del.FirstFailedAt.IsZero() {
		firstFailedAt = *del.FirstFailedAt
	}

	deadLetter := false
	deadLetterReason := ""
	if webhooks.ShouldDisable(firstFailedAt, now) {
		deadLetter = true
		deadLetterReason = "dead-lettered after 72h retry window exceeded"
	} else if d.maxAttempts > 0 && del.Attempt+1 >= d.maxAttempts {
		deadLetter = true
		deadLetterReason = fmt.Sprintf("dead-lettered after %d failed attempts", del.Attempt+1)
	}

	var nextRetryAt *time.Time
	if !deadLetter {
		next := now.Add(webhooks.NextBackoff(del.Attempt))
		nextRetryAt = &next
	}

	if err := d.store.MarkPluginDeliveryFailed(
		ctx,
		del.ID,
		sub.PluginID,
		del.Attempt,
		httpStatus,
		cause.Error(),
		nextRetryAt,
		firstFailedAt,
		deadLetter,
		deadLetterReason,
	); err != nil {
		return fmt.Errorf("%w: %w", errPluginResultNotStored, err)
	}

	return cause
}
