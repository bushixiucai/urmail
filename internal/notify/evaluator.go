// Package notify evaluates durable operational conditions and notification work.
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
)

var openAlerts = prometheus.NewGauge(prometheus.GaugeOpts{Name: "urmail_payment_manual_reviews_open", Help: "Verified receipts requiring manual resolution; never contains payment or tenant identifiers."})

var workStates = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "urmail_durable_work_items", Help: "Durable work count by bounded workflow and state; no tenant, content or provider identifiers."}, []string{"workflow", "state"})

// OPS-103 notification observability: monotonic enqueue and delivery counters
// per channel and kind, plus the durable outbox depth per state machine state.
var (
	notificationEnqueued   = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "urmail_notifications_enqueued_total", Help: "Lifecycle notifications appended to the durable outbox by channel and kind."}, []string{"channel", "kind"})
	notificationDeliveries = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "urmail_notifications_delivery_total", Help: "Email notification delivery attempts by channel, kind and outcome (sent, retrying, uncertain, unfinished)."}, []string{"channel", "kind", "outcome"})
	notificationOutbox     = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "urmail_notification_outbox_items", Help: "Durable notification count per channel, kind and delivery state; no tenant or content identifiers."}, []string{"channel", "kind", "state"})
)

// lastEnqueuedID tracks the outbox watermark so idempotent enqueues are
// counted exactly once even though the underlying rows are deduplicated.
var lastEnqueuedID int64

func init() {
	prometheus.MustRegister(openAlerts, workStates, notificationEnqueued, notificationDeliveries, notificationOutbox)
}

// Evaluate commits condition state and deduplicated notifications together.
func Evaluate(ctx context.Context, pool *db.Pool) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := pool.PlatformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.Queries(tx)
	if err = q.PlatformRefreshDNSOnboardingAlerts(ctx); err != nil {
		return err
	}
	if err = q.PlatformEnqueueDNSOnboardingAlerts(ctx); err != nil {
		return err
	}
	if err = q.PlatformRefreshAIAlerts(ctx); err != nil {
		return err
	}
	if err = q.PlatformEnqueueAIAlerts(ctx); err != nil {
		return err
	}
	states, err := q.PlatformOperationalStateCounts(ctx)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	openAlerts.Set(0)
	workStates.Reset()
	for _, row := range states {
		workStates.WithLabelValues(row.Kind, row.Status).Set(float64(row.Count))
	}
	if err = observeNotifications(ctx, pool); err != nil {
		return err
	}
	emitPluginOutboxAlerts(ctx, pool)
	return nil
}

// observeNotifications records the outbox watermark, monotonic enqueue counts
// and the durable per-state depth after the evaluation transaction commits.
func observeNotifications(ctx context.Context, pool *db.Pool) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	queries := db.Queries(pool)
	maxID, err := queries.PlatformMaxNotificationID(ctx)
	if err != nil {
		return err
	}
	if maxID > lastEnqueuedID {
		counts, err := queries.PlatformCountNewNotifications(ctx, lastEnqueuedID)
		if err != nil {
			return err
		}
		for _, entry := range counts {
			notificationEnqueued.WithLabelValues(entry.Channel, entry.Kind).Add(float64(entry.Count))
		}
		lastEnqueuedID = maxID
	}
	outbox, err := queries.PlatformNotificationOutboxCounts(ctx)
	if err != nil {
		return err
	}
	notificationOutbox.Reset()
	for _, entry := range outbox {
		notificationOutbox.WithLabelValues(entry.Channel, entry.Kind, entry.State).Set(float64(entry.Count))
	}
	return nil
}

// Run retains firing alerts until their source facts have been resolved.
func Run(ctx context.Context, pool *db.Pool, logger *zap.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := Evaluate(ctx, pool); err != nil {
			logger.Warn("operational alert evaluation failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var (
	pluginAlertMu     sync.Mutex
	activePluginAlert = make(map[string]bool)
)

type alertEventCandidate struct {
	Key       string
	TenantID  int64
	EventType string
	Payload   map[string]any
}

func mapOperationalAlertEvent(alertKey, kind string) (eventType string, ok bool) {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case strings.Contains(k, "dns"):
		return "domain.dns_error.v1", true
	case strings.Contains(k, "quota") || strings.Contains(k, "ai_"):
		return "quota.warning.v1", true
	case strings.Contains(k, "bounce"):
		return "bounce_rate.high.v1", true
	case strings.Contains(k, "backup"):
		return "backup.failed.v1", true
	default:
		return "", false
	}
}

// emitPluginOutboxAlerts detects firing operational_alerts and failed backup_runs
// and emits deduplicated transition events into integration.outbox_events.
func emitPluginOutboxAlerts(ctx context.Context, pool *db.Pool) {
	if pool == nil {
		return
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := pool.PlatformTx(ctx)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var current []alertEventCandidate
	rows, err := tx.Query(ctx,
		`SELECT alert_key, kind, state
		 FROM public.operational_alerts
		 WHERE state = 'firing'`,
	)
	if err == nil {
		for rows.Next() {
			var alertKey, kind, state string
			if rows.Scan(&alertKey, &kind, &state) == nil {
				if evType, ok := mapOperationalAlertEvent(alertKey, kind); ok {
					current = append(current, alertEventCandidate{
						Key:       "oa:" + alertKey,
						TenantID:  0,
						EventType: evType,
						Payload: map[string]any{
							"alert_key": alertKey,
							"kind":      kind,
							"state":     state,
						},
					})
				}
			}
		}
		rows.Close()
	}

	bRows, err := tx.Query(ctx,
		`SELECT run_uid, scope, error
		 FROM public.backup_runs
		 WHERE state = 'failed' AND started_at > now() - interval '24 hours'
		 ORDER BY id DESC LIMIT 10`,
	)
	if err == nil {
		for bRows.Next() {
			var runUID, scope, errMsg string
			if bRows.Scan(&runUID, &scope, &errMsg) == nil {
				current = append(current, alertEventCandidate{
					Key:       "backup:" + runUID,
					TenantID:  0,
					EventType: "backup.failed.v1",
					Payload: map[string]any{
						"run_uid": runUID,
						"scope":   scope,
						"error":   errMsg,
					},
				})
			}
		}
		bRows.Close()
	}

	toEmit := diffPluginAlerts(current)
	if len(toEmit) == 0 {
		return
	}
	for _, ev := range toEmit {
		_ = insertOutboxEventTx(ctx, tx, ev.TenantID, ev.EventType, ev.Payload)
	}
	_ = tx.Commit(ctx)
}

func diffPluginAlerts(current []alertEventCandidate) []alertEventCandidate {
	pluginAlertMu.Lock()
	defer pluginAlertMu.Unlock()

	present := make(map[string]bool, len(current))
	var toEmit []alertEventCandidate
	for _, c := range current {
		present[c.Key] = true
		if !activePluginAlert[c.Key] {
			activePluginAlert[c.Key] = true
			toEmit = append(toEmit, c)
		}
	}
	for k := range activePluginAlert {
		if !present[k] {
			delete(activePluginAlert, k)
		}
	}
	return toEmit
}

func insertOutboxEventTx(ctx context.Context, tx pgx.Tx, tenantID int64, eventType string, payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var id int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO integration.outbox_events (tenant_id, event_type, payload)
		 VALUES ($1, $2, $3::jsonb)
		 RETURNING id`,
		tenantID, eventType, string(raw),
	).Scan(&id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify('urmail_outbox', $1)`, fmt.Sprintf("%d", id))
	return err
}
