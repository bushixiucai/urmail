package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// SettingsStore 读写应用的管线设置。
type SettingsStore interface {
	Get(ctx context.Context, pluginID string) (Settings, error)
	Put(ctx context.Context, s Settings) (Settings, error)
	// ListWithStage 返回启用了 stage 的全部应用设置（到达入队时用）。
	ListWithStage(ctx context.Context, stage string) ([]Settings, error)
}

// ValidateSettings 校验设置与应用清单 / 已批准 scope 的一致性：
//   - 只能启用清单声明了的阶段；
//   - content_granted 只能授予「声明并被批准了 attachment:scan_content」的应用；
//   - 数值在限额内。
//
// 返回 ErrInvalid 包装的错误（文本可直接展示给管理员，不含载荷内容）。
func ValidateSettings(rec plugin.PluginRecord, s Settings) (Settings, error) {
	declared := DeclaredStages(rec.Manifest)
	out := s
	out.PluginID = rec.ID
	seen := map[string]struct{}{}
	out.Stages = []string{}
	for _, st := range s.Stages {
		if !slices.Contains(AllStages, st) {
			return Settings{}, fmt.Errorf("%w: unknown stage %q", ErrInvalid, st)
		}
		if !slices.Contains(declared, st) {
			return Settings{}, fmt.Errorf("%w: stage %q is not declared by the app", ErrInvalid, st)
		}
		if _, dup := seen[st]; dup {
			continue
		}
		seen[st] = struct{}{}
		out.Stages = append(out.Stages, st)
	}
	slices.SortFunc(out.Stages, func(a, b string) int { return slices.Index(AllStages, a) - slices.Index(AllStages, b) })
	if out.ScanFailMode == "" {
		out.ScanFailMode = FailOpen
	}
	if out.ScanFailMode != FailOpen && out.ScanFailMode != FailClosed {
		return Settings{}, fmt.Errorf("%w: scan_fail_mode must be open or closed", ErrInvalid)
	}
	if out.TimeoutMS < 0 || out.TimeoutMS > 30000 {
		return Settings{}, fmt.Errorf("%w: timeout_ms must be between 0 and 30000", ErrInvalid)
	}
	if out.MaxPerMinute == 0 {
		out.MaxPerMinute = 120
	}
	if out.DailyBudget == 0 {
		out.DailyBudget = 100000
	}
	if out.MaxPerMinute < 1 || out.MaxPerMinute > 6000 || out.DailyBudget < 1 || out.DailyBudget > 10_000_000 {
		return Settings{}, fmt.Errorf("%w: budget out of range", ErrInvalid)
	}
	if out.ContentGranted && !slices.Contains(rec.ApprovedScopes, contracts.ScopeAttachmentContent) {
		return Settings{}, fmt.Errorf("%w: scope %q must be approved before attachment content can be granted", ErrInvalid, contracts.ScopeAttachmentContent)
	}
	if out.ContentGranted && !slices.Contains(out.Stages, StageAttachmentScan) && !slices.Contains(out.Stages, StageArchiveExport) {
		return Settings{}, fmt.Errorf("%w: content access requires attachment_scan or archive_export to be enabled", ErrInvalid)
	}
	return out, nil
}

// PGSettingsStore 是 SettingsStore 的 PostgreSQL 实现。表没有租户列（实例级设置）。
type PGSettingsStore struct{ Pool *pgxpool.Pool }

// Get 返回设置；没有行时返回 DefaultSettings。
func (s *PGSettingsStore) Get(ctx context.Context, pluginID string) (Settings, error) {
	out := DefaultSettings(pluginID)
	err := s.Pool.QueryRow(ctx, `SELECT stages, timeout_ms, scan_fail_mode, content_granted, max_per_minute, daily_budget, updated_by, updated_at
		FROM integration.plugin_pipeline_settings WHERE plugin_id=$1`, pluginID).
		Scan(&out.Stages, &out.TimeoutMS, &out.ScanFailMode, &out.ContentGranted, &out.MaxPerMinute, &out.DailyBudget, &out.UpdatedBy, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if out.Stages == nil {
		out.Stages = []string{}
	}
	return out, err
}

// Put 保存（已校验的）设置。
func (s *PGSettingsStore) Put(ctx context.Context, in Settings) (Settings, error) {
	if in.Stages == nil {
		in.Stages = []string{} // 列是 NOT NULL；nil 切片会被编码成 NULL
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO integration.plugin_pipeline_settings
		(plugin_id, stages, timeout_ms, scan_fail_mode, content_granted, max_per_minute, daily_budget, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now())
		ON CONFLICT (plugin_id) DO UPDATE SET stages=EXCLUDED.stages, timeout_ms=EXCLUDED.timeout_ms,
			scan_fail_mode=EXCLUDED.scan_fail_mode, content_granted=EXCLUDED.content_granted,
			max_per_minute=EXCLUDED.max_per_minute, daily_budget=EXCLUDED.daily_budget,
			updated_by=EXCLUDED.updated_by, updated_at=now()`,
		in.PluginID, in.Stages, in.TimeoutMS, in.ScanFailMode, in.ContentGranted, in.MaxPerMinute, in.DailyBudget, in.UpdatedBy)
	if err != nil {
		return Settings{}, err
	}
	return s.Get(ctx, in.PluginID)
}

// ListWithStage 返回启用了 stage 的全部应用设置。
func (s *PGSettingsStore) ListWithStage(ctx context.Context, stage string) ([]Settings, error) {
	return queryAllSettings(ctx, s.Pool, stage)
}

type settingsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func queryAllSettings(ctx context.Context, q settingsQuerier, stage string) ([]Settings, error) {
	rows, err := q.Query(ctx, `SELECT s.plugin_id, s.stages, s.timeout_ms, s.scan_fail_mode, s.content_granted, s.max_per_minute, s.daily_budget, s.updated_by, s.updated_at
		FROM integration.plugin_pipeline_settings s
		JOIN integration.plugins p ON p.id = s.plugin_id AND p.enabled
		WHERE $1 = ANY(s.stages) ORDER BY s.plugin_id`, stage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Settings
	for rows.Next() {
		var st Settings
		if err := rows.Scan(&st.PluginID, &st.Stages, &st.TimeoutMS, &st.ScanFailMode, &st.ContentGranted, &st.MaxPerMinute, &st.DailyBudget, &st.UpdatedBy, &st.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// tenantTx 在事务内 set_config('urmail.tenant_id')（事务级，禁止 session 级 SET），让 RLS 对本租户生效。
func tenantTx(ctx context.Context, pool *pgxpool.Pool, tenantID int64, fn func(tx pgx.Tx) error) error {
	if tenantID <= 0 {
		return fmt.Errorf("%w: tenant is required", ErrInvalid)
	}
	tx, err := pool.Begin(ctx)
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
