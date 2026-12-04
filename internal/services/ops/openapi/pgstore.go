package openapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against PostgreSQL.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed ops Open API Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

var _ Store = (*PGStore)(nil)

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return ErrNilStore
	}
	return nil
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if tenantID <= 0 {
		return fmt.Errorf("%w: tenant_id must be positive", ErrInvalidInput)
	}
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

// GetHealthAndQueues queries PostgreSQL connectivity, core entity counts
// (tenants, domains, mailboxes), and integration.outbox_events queue metrics.
func (s *PGStore) GetHealthAndQueues(ctx context.Context) (HealthAndQueues, error) {
	if err := s.checkPool(); err != nil {
		return HealthAndQueues{}, err
	}

	start := time.Now()
	var tenantsCount, domainsCount, mailboxesCount int64
	if err := s.pool.QueryRow(ctx,
		`SELECT
			(SELECT COUNT(*) FROM tenants),
			(SELECT COUNT(*) FROM domains),
			(SELECT COUNT(*) FROM mailboxes)`,
	).Scan(&tenantsCount, &domainsCount, &mailboxesCount); err != nil {
		return HealthAndQueues{}, fmt.Errorf("ops/openapi: query entity counts: %w", err)
	}
	pgLatencyMS := time.Since(start).Milliseconds()

	var depth, inFlight, failed, oldestAgeSeconds int64
	if err := s.pool.QueryRow(ctx,
		`SELECT
			COUNT(*) FILTER (WHERE status = 'pending') AS depth,
			COUNT(*) FILTER (WHERE status = 'processing') AS in_flight,
			COUNT(*) FILTER (WHERE status = 'failed') AS failed,
			COALESCE(EXTRACT(EPOCH FROM (now() - MIN(created_at) FILTER (WHERE status = 'pending')))::bigint, 0) AS oldest_age_seconds
		 FROM integration.outbox_events`,
	).Scan(&depth, &inFlight, &failed, &oldestAgeSeconds); err != nil {
		return HealthAndQueues{}, fmt.Errorf("ops/openapi: query outbox metrics: %w", err)
	}

	return HealthAndQueues{
		Status:    "healthy",
		CheckedAt: time.Now().UTC(),
		Components: []ComponentHealth{
			{
				Name:      "postgres",
				Status:    "healthy",
				LatencyMS: pgLatencyMS,
				Message:   fmt.Sprintf("tenants=%d domains=%d mailboxes=%d", tenantsCount, domainsCount, mailboxesCount),
			},
		},
		Queues: []QueueMetrics{
			{
				Name:             "integration.outbox_events",
				Depth:            depth,
				InFlight:         inFlight,
				Failed:           failed,
				OldestAgeSeconds: oldestAgeSeconds,
			},
		},
	}, nil
}

// CreateBackup records a new backup run in public.backup_runs.
func (s *PGStore) CreateBackup(ctx context.Context, job BackupJob) (BackupJob, error) {
	if err := s.checkPool(); err != nil {
		return BackupJob{}, err
	}
	startedAt := job.CreatedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	runUID := fmt.Sprintf("api-%d", time.Now().UTC().UnixNano())

	var id int64
	var scope, state, offsiteURI, errMsg string
	var bytes int64
	var finishedAt *time.Time
	err := s.pool.QueryRow(ctx,
		`INSERT INTO backup_runs (run_uid, state, scope, started_at)
		 VALUES ($1, 'running', $2, $3)
		 RETURNING id, scope, state, bytes, offsite_uri, error, started_at, finished_at`,
		runUID, job.Target, startedAt,
	).Scan(&id, &scope, &state, &bytes, &offsiteURI, &errMsg, &startedAt, &finishedAt)
	if err != nil {
		return BackupJob{}, err
	}

	return BackupJob{
		ID:           id,
		Target:       scope,
		Status:       mapBackupRunState(state),
		Notes:        job.Notes,
		SizeBytes:    bytes,
		Location:     offsiteURI,
		ErrorMessage: errMsg,
		RequestedBy:  job.RequestedBy,
		CreatedAt:    startedAt,
		CompletedAt:  finishedAt,
	}, nil
}

// GetBackup retrieves a backup run from public.backup_runs by ID.
func (s *PGStore) GetBackup(ctx context.Context, backupID int64) (BackupJob, error) {
	if err := s.checkPool(); err != nil {
		return BackupJob{}, err
	}
	var id int64
	var scope, state, offsiteURI, errMsg string
	var bytes int64
	var startedAt time.Time
	var finishedAt *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT id, scope, state, bytes, offsite_uri, error, started_at, finished_at
		 FROM backup_runs
		 WHERE id = $1`,
		backupID,
	).Scan(&id, &scope, &state, &bytes, &offsiteURI, &errMsg, &startedAt, &finishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BackupJob{}, ErrNotFound
	}
	if err != nil {
		return BackupJob{}, err
	}

	return BackupJob{
		ID:           id,
		Target:       scope,
		Status:       mapBackupRunState(state),
		SizeBytes:    bytes,
		Location:     offsiteURI,
		ErrorMessage: errMsg,
		CreatedAt:    startedAt,
		CompletedAt:  finishedAt,
	}, nil
}

func mapBackupRunState(state string) BackupStatus {
	switch state {
	case "running", "verifying":
		return BackupStatusRunning
	case "success":
		return BackupStatusCompleted
	case "failed":
		return BackupStatusFailed
	default:
		return BackupStatusPending
	}
}

// ListAlerts queries operational_alerts with optional tenant_id, severity, and cursor pagination.
func (s *PGStore) ListAlerts(ctx context.Context, tenantID *int64, severity AlertSeverity, afterID int64, limit int) ([]Alert, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultPageLimit
	}

	runQuery := func(q interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	}) ([]Alert, error) {
		rows, err := q.Query(ctx,
			`WITH numbered AS (
				SELECT
					ROW_NUMBER() OVER (ORDER BY first_seen_at ASC, alert_key ASC) AS id,
					tenant_id,
					CASE WHEN state = 'firing' THEN 'warning' ELSE 'info' END AS severity,
					kind,
					alert_key,
					(resolved_at IS NOT NULL) AS acknowledged,
					first_seen_at
				FROM operational_alerts
				WHERE ($1::bigint IS NULL OR tenant_id = $1)
			)
			SELECT id, tenant_id, severity, kind, alert_key, acknowledged, first_seen_at
			FROM numbered
			WHERE id > $2
			  AND ($3 = '' OR severity = $3)
			ORDER BY id ASC
			LIMIT $4`,
			tenantID, afterID, string(severity), limit,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Alert
		for rows.Next() {
			var a Alert
			var sev string
			if err := rows.Scan(&a.ID, &a.TenantID, &sev, &a.Code, &a.Message, &a.Acknowledged, &a.CreatedAt); err != nil {
				return nil, err
			}
			a.Severity = AlertSeverity(sev)
			out = append(out, a)
		}
		return out, rows.Err()
	}

	if tenantID != nil && *tenantID > 0 {
		var out []Alert
		err := s.withTenantTx(ctx, *tenantID, func(tx pgx.Tx) error {
			var err error
			out, err = runQuery(tx)
			return err
		})
		return out, err
	}
	return runQuery(s.pool)
}

// CreateMigrationJob inserts a tenant-scoped migration job inside an RLS transaction.
func (s *PGStore) CreateMigrationJob(ctx context.Context, job MigrationJob) (MigrationJob, error) {
	var out MigrationJob
	err := s.withTenantTx(ctx, job.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO ops.migration_jobs
			 (tenant_id, mailbox_id, kind, direction, source_uri, target_uri, status,
			  total_items, processed_items, failed_items, error_message, created_by, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			 RETURNING id, tenant_id, mailbox_id, kind, direction, source_uri, target_uri, status,
			           total_items, processed_items, failed_items, error_message, created_by, created_at, updated_at, completed_at`,
			job.TenantID, job.MailboxID, string(job.Kind), string(job.Direction),
			job.SourceURI, job.TargetURI, string(job.Status),
			job.TotalItems, job.ProcessedItems, job.FailedItems, job.ErrorMessage,
			job.CreatedBy, job.CreatedAt, job.UpdatedAt,
		).Scan(
			&out.ID, &out.TenantID, &out.MailboxID, &out.Kind, &out.Direction,
			&out.SourceURI, &out.TargetURI, &out.Status,
			&out.TotalItems, &out.ProcessedItems, &out.FailedItems, &out.ErrorMessage,
			&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt, &out.CompletedAt,
		)
	})
	return out, err
}

// GetMigrationJob retrieves a tenant-scoped migration job inside an RLS transaction.
func (s *PGStore) GetMigrationJob(ctx context.Context, tenantID, jobID int64) (MigrationJob, error) {
	var out MigrationJob
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, mailbox_id, kind, direction, source_uri, target_uri, status,
			        total_items, processed_items, failed_items, error_message, created_by, created_at, updated_at, completed_at
			 FROM ops.migration_jobs
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, jobID,
		).Scan(
			&out.ID, &out.TenantID, &out.MailboxID, &out.Kind, &out.Direction,
			&out.SourceURI, &out.TargetURI, &out.Status,
			&out.TotalItems, &out.ProcessedItems, &out.FailedItems, &out.ErrorMessage,
			&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt, &out.CompletedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// UpdateMigrationJobStatus updates a tenant-scoped migration job's status inside an RLS transaction.
func (s *PGStore) UpdateMigrationJobStatus(ctx context.Context, tenantID, jobID int64, status MigrationStatus, now time.Time) (MigrationJob, error) {
	var out MigrationJob
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`UPDATE ops.migration_jobs
			 SET status = $3,
			     updated_at = $4,
			     completed_at = CASE
			       WHEN $3 IN ('completed', 'failed', 'cancelled') THEN $4
			       ELSE completed_at
			     END
			 WHERE tenant_id = $1 AND id = $2
			 RETURNING id, tenant_id, mailbox_id, kind, direction, source_uri, target_uri, status,
			           total_items, processed_items, failed_items, error_message, created_by, created_at, updated_at, completed_at`,
			tenantID, jobID, string(status), now.UTC(),
		).Scan(
			&out.ID, &out.TenantID, &out.MailboxID, &out.Kind, &out.Direction,
			&out.SourceURI, &out.TargetURI, &out.Status,
			&out.TotalItems, &out.ProcessedItems, &out.FailedItems, &out.ErrorMessage,
			&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt, &out.CompletedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}
