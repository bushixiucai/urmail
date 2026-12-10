package gateway

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
)

const pluginDeliveryColumns = `d.id, d.tenant_id, d.plugin_id, d.event_id, d.event_type, d.provider_only, d.payload,
	d.attempt, d.status, d.http_status, d.last_error, d.next_retry_at, d.lease_until,
	d.first_failed_at, d.created_at, d.delivered_at, d.acked_at, d.dead_lettered_at`

func scanPluginDelivery(row pgx.Row) (webhook.PluginDelivery, error) {
	var d webhook.PluginDelivery
	err := row.Scan(&d.ID, &d.TenantID, &d.PluginID, &d.EventID, &d.EventType, &d.ProviderOnly, &d.Payload,
		&d.Attempt, &d.Status, &d.HTTPStatus, &d.Error, &d.NextRetryAt, &d.LeaseUntil,
		&d.FirstFailedAt, &d.CreatedAt, &d.DeliveredAt, &d.AckedAt, &d.DeadLetteredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, webhook.ErrPluginDeliveryNotFound
	}
	return d, err
}

func (s *pgPluginDeliveryStore) CreatePluginDelivery(ctx context.Context, d webhook.PluginDelivery) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO integration.plugin_event_deliveries
		(tenant_id, plugin_id, event_id, event_type, provider_only, payload, attempt, created_at, next_retry_at, lease_until)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8,$9)
		ON CONFLICT (tenant_id,event_id,plugin_id) DO NOTHING RETURNING id`,
		d.TenantID, d.PluginID, d.EventID, d.EventType, d.ProviderOnly, d.Payload, d.Attempt, d.CreatedAt, d.LeaseUntil).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *pgPluginDeliveryStore) GetPluginDelivery(ctx context.Context, id int64) (webhook.PluginDelivery, error) {
	return scanPluginDelivery(s.pool.QueryRow(ctx, `SELECT `+pluginDeliveryColumns+`
		FROM integration.plugin_event_deliveries d WHERE d.id = $1`, id))
}

func (s *pgPluginDeliveryStore) ClaimDuePluginDeliveries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]webhook.PluginDelivery, error) {
	rows, err := s.pool.Query(ctx, `WITH due AS (
		SELECT id FROM integration.plugin_event_deliveries
		WHERE status='pending' AND GREATEST(next_retry_at, lease_until) <= $1
		AND NOT public.urmail_restore_quarantine_active()
		ORDER BY GREATEST(next_retry_at, lease_until), id
		LIMIT $3 FOR UPDATE SKIP LOCKED
	) UPDATE integration.plugin_event_deliveries AS d
	  SET attempt = d.attempt + 1, lease_until = $2
	  FROM due WHERE d.id = due.id RETURNING `+pluginDeliveryColumns, now, leaseUntil, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []webhook.PluginDelivery
	for rows.Next() {
		d, err := scanPluginDelivery(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

// The claim's attempt number fences completions arriving after lease takeover.
func (s *pgPluginDeliveryStore) MarkPluginDeliverySucceeded(ctx context.Context, id int64, pluginID string, attempt, status int, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE integration.plugin_event_deliveries
		SET status='delivered', http_status=$4, delivered_at=$5, next_retry_at=NULL, lease_until=NULL, last_error=NULL
		WHERE id=$1 AND plugin_id=$2 AND attempt=$3 AND status='pending' AND lease_until IS NOT NULL`, id, pluginID, attempt, status, at)
	return err
}

func (s *pgPluginDeliveryStore) MarkPluginDeliveryFailed(ctx context.Context, id int64, pluginID string, attempt int, httpStatus *int, message string, next *time.Time, first time.Time, terminal bool, reason string) error {
	_, err := s.pool.Exec(ctx, `UPDATE integration.plugin_event_deliveries
		SET status=CASE WHEN $8 THEN 'dead_letter' ELSE 'pending' END,
		http_status=$4, last_error=left($5,2048), next_retry_at=$6, lease_until=NULL,
		first_failed_at=COALESCE(first_failed_at,$7),
		dead_lettered_at=CASE WHEN $8 THEN now() END, dead_letter_reason=NULLIF($9,'')
		WHERE id=$1 AND plugin_id=$2 AND attempt=$3 AND status='pending' AND lease_until IS NOT NULL`,
		id, pluginID, attempt, httpStatus, message, next, first, terminal, reason)
	return err
}

func (s *pgPluginDeliveryStore) MarkPluginDeliveryAcked(ctx context.Context, id int64, pluginID string, at time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE integration.plugin_event_deliveries
		SET status='acked', acked_at=COALESCE(acked_at,$3), next_retry_at=NULL, lease_until=NULL
		WHERE id=$1 AND plugin_id=$2 AND status IN ('delivered','acked')`, id, pluginID, at)
	if err == nil && tag.RowsAffected() == 0 {
		return webhook.ErrPluginDeliveryNotFound
	}
	return err
}

func (s *Service) runPluginEventDeliveries(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		if !config.RestoreQuarantined() {
			count, err := s.openAPI.pluginEvents.ProcessDueRetries(ctx, 1)
			if err != nil && ctx.Err() == nil {
				s.logger.Warn("plugin event queue unavailable", zap.Error(err))
			}
			if count > 0 && err == nil {
				continue
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
