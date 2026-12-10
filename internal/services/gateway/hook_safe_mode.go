package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/hookapproval"
)

// hookSafeModeDB is the subset of pgx.Tx / *pgxpool.Pool the safe-mode helpers need.
type hookSafeModeDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// criticalFailClosedHooksSQL selects (plugin_id, stage) pairs protected by an
// enabled, operator-approved security_critical fail-closed hook. The approval
// check is hookapproval.ApprovedPredicate, the same rule the host control
// listing and the host watcher apply: a declared-but-unapproved (or elevated)
// hook is never loaded by the host, so losing it must not put a stage into
// safe mode.
const criticalFailClosedHooksSQL = `
	SELECT DISTINCT h.plugin_id, h.stage
	FROM integration.plugin_hooks h
	JOIN integration.plugins p ON p.id = h.plugin_id
	WHERE %s
	  AND h.enabled = true
	  AND h.security_critical = true
	  AND ` + hookapproval.RowFailClosedSQL + `
	  AND ` + hookapproval.ApprovedPredicate + `
	ORDER BY h.plugin_id, h.stage`

// criticalFailClosedStagesFor returns, per plugin, the stages protected by an
// approved security_critical fail-closed hook. byPublisher selects plugins by
// publisher instead of by id.
func criticalFailClosedStagesFor(ctx context.Context, db hookSafeModeDB, byPublisher bool, key any) (map[string][]string, error) {
	where := `h.plugin_id = ANY($1::text[])`
	if byPublisher {
		where = `p.publisher = $1 AND p.enabled = true`
	}
	rows, err := db.Query(ctx, fmt.Sprintf(criticalFailClosedHooksSQL, where), key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var pluginID, stage string
		if err := rows.Scan(&pluginID, &stage); err != nil {
			return nil, err
		}
		if stage != "" {
			out[pluginID] = append(out[pluginID], stage)
		}
	}
	return out, rows.Err()
}

// activateHookStageSafeMode (re)activates integration.hook_stage_safe_mode for
// stage and raises the critical operational alert, exactly like the
// incompatibility path. While the row is unacknowledged SMTP stages answer 451
// (senders retry, no mail is lost) and auth/console stages answer allow.
func activateHookStageSafeMode(ctx context.Context, db hookSafeModeDB, stage string, reason json.RawMessage) error {
	if len(reason) == 0 {
		reason = json.RawMessage(`{}`)
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO integration.hook_stage_safe_mode (stage, reason, entered_at, acked_by, acked_at)
		 VALUES ($1, $2, now(), NULL, NULL)
		 ON CONFLICT (stage) DO UPDATE
		 SET reason = EXCLUDED.reason,
		     entered_at = now(),
		     acked_by = NULL,
		     acked_at = NULL`,
		stage, []byte(reason),
	); err != nil {
		return err
	}
	_, err := db.Exec(ctx,
		`INSERT INTO public.operational_alerts (alert_key, kind, state)
		 VALUES ($1, 'critical', 'firing')
		 ON CONFLICT (alert_key) DO UPDATE
		 SET kind = EXCLUDED.kind,
		     state = 'firing',
		     first_seen_at = CASE WHEN public.operational_alerts.state = 'resolved' THEN now() ELSE public.operational_alerts.first_seen_at END,
		     last_seen_at = now(),
		     resolved_at = NULL`,
		"hook_stage_safe_mode:"+stage,
	)
	return err
}

func safeModeReason(pluginID, cause, detail string) json.RawMessage {
	raw, err := json.Marshal(map[string]any{
		"plugin_id": pluginID,
		"cause":     cause,
		"detail":    detail,
		"source":    "control_plane",
	})
	if err != nil {
		return json.RawMessage(`{"source":"control_plane"}`)
	}
	return raw
}

// PluginHookSafeModeStore lets admin flows that disable plugins outside the
// plugin host (trusted publisher revocation) place the stages protected by the
// disabled plugins' security_critical fail-closed hooks into safe mode.
type PluginHookSafeModeStore interface {
	// CriticalStagesByPublisher must be called BEFORE the plugins are disabled:
	// disabling clears hook rows. It returns plugin_id -> protected stages.
	CriticalStagesByPublisher(ctx context.Context, publisher string) (map[string][]string, error)
	ActivateStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error
}

type pgPluginHookSafeModeStore struct {
	pool *pgxpool.Pool
}

func (s *pgPluginHookSafeModeStore) CriticalStagesByPublisher(ctx context.Context, publisher string) (map[string][]string, error) {
	if s == nil || s.pool == nil {
		return map[string][]string{}, nil
	}
	return criticalFailClosedStagesFor(ctx, s.pool, true, publisher)
}

func (s *pgPluginHookSafeModeStore) ActivateStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error {
	if s == nil || s.pool == nil {
		return nil
	}
	return activateHookStageSafeMode(ctx, s.pool, stage, reason)
}

// activatePublisherRevocationSafeMode puts every stage protected by one of the
// disabled plugins into safe mode. It is best effort by design: revocation
// itself already succeeded and must not be reported as failed. The activated
// stages are returned for the response.
func activatePublisherRevocationSafeMode(ctx context.Context, store PluginHookSafeModeStore, logger *zap.Logger, publisher string, disabled []string, critical map[string][]string) []string {
	if store == nil || len(critical) == 0 {
		return nil
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	seen := map[string]struct{}{}
	var activated []string
	for _, pluginID := range disabled {
		for _, stage := range critical[pluginID] {
			if _, dup := seen[stage]; dup {
				continue
			}
			seen[stage] = struct{}{}
			reason := safeModeReason(pluginID, "publisher_revoked", publisher)
			if err := store.ActivateStageSafeMode(ctx, stage, reason); err != nil {
				logger.Error("failed to activate hook stage safe mode after publisher revocation",
					zap.String("publisher", publisher), zap.String("plugin_id", pluginID), zap.String("stage", stage), zap.Error(err))
				continue
			}
			activated = append(activated, stage)
		}
	}
	sort.Strings(activated)
	return activated
}
