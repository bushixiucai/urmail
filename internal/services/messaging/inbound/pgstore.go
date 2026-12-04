package inbound

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var _ RouteStore = (*PGStore)(nil)

// PGStore implements RouteStore against PostgreSQL messaging.inbound_routes
// with tenant RLS enforced via transaction-local SET LOCAL.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed inbound RouteStore.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("inbound: pgx pool must not be nil")
	}
	if tenantID <= 0 {
		return ErrInvalidMessage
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

// ListEnabledRoutes lists enabled inbound routes for tenantID ordered by id.
func (s *PGStore) ListEnabledRoutes(ctx context.Context, tenantID int64) ([]Route, error) {
	var out []Route
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, domain_id, pattern, action, webhook_url, enabled
			 FROM messaging.inbound_routes
			 WHERE tenant_id = $1 AND enabled = true
			 ORDER BY id ASC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var rt Route
			if err := rows.Scan(
				&rt.ID,
				&rt.TenantID,
				&rt.DomainID,
				&rt.Pattern,
				&rt.Action,
				&rt.WebhookURL,
				&rt.Enabled,
			); err != nil {
				return err
			}
			out = append(out, rt)
		}
		return rows.Err()
	})
	return out, err
}
