package handlers

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
)

// WorkspaceEventPublisher publishes best-effort domain events to integration.outbox_events.
type WorkspaceEventPublisher interface {
	PublishEvent(ctx context.Context, tenantID int64, eventType string, payload map[string]any) error
}

type pgWorkspaceEventPublisher struct {
	pool *db.Pool
}

func newWorkspaceEventPublisher(pool *db.Pool) WorkspaceEventPublisher {
	if pool == nil || pool.Pool == nil {
		return nil
	}
	return &pgWorkspaceEventPublisher{pool: pool}
}

func (p *pgWorkspaceEventPublisher) PublishEvent(ctx context.Context, tenantID int64, eventType string, payload map[string]any) error {
	if p == nil || p.pool == nil || p.pool.Pool == nil || strings.TrimSpace(eventType) == "" {
		return nil
	}
	if tenantID <= 0 {
		tenantID = 1
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var id int64
	if err := p.pool.QueryRow(pctx,
		`INSERT INTO integration.outbox_events (tenant_id, event_type, payload)
		 VALUES ($1, $2, $3)
		 RETURNING id`,
		tenantID, eventType, rawPayload,
	).Scan(&id); err != nil {
		return err
	}
	_, _ = p.pool.Exec(pctx, `SELECT pg_notify('urmail_outbox', $1)`, strconv.FormatInt(id, 10))
	return nil
}

func publishBestEffortWorkspaceEvent(ctx context.Context, pub WorkspaceEventPublisher, pool *db.Pool, tenantID int64, eventType string, payload map[string]any) {
	if pub == nil {
		pub = newWorkspaceEventPublisher(pool)
	}
	if pub == nil {
		return
	}
	_ = pub.PublishEvent(ctx, tenantID, eventType, payload)
}
