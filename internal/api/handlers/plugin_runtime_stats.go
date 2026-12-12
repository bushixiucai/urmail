package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginRuntimeStatsHandler 提供应用详情页「运行状态」区块的只读数据（M1-D）：
// 每应用 jobs 队列深度 / 失败数，以及近 24 小时事件与能力调用量（broker_activity）。
//
// 只返回计数、状态与稳定错误码，不返回任务 payload、事件载荷或任何自由文本错误信息
// （审计与运行记录一律不含内容明文，EX-14）。
type PluginRuntimeStatsHandler struct {
	PlatformPool *db.Pool
}

// runtimeStatsWindow 是活动统计的时间窗口。
const runtimeStatsWindow = 24 * time.Hour

// recentFailureLimit 是返回的最近失败条数上限。
const recentFailureLimit = 5

type runtimeJobFailure struct {
	ID          int64      `json:"id"`
	Export      string     `json:"export"`
	Attempt     int        `json:"attempt"`
	MaxAttempts int        `json:"max_attempts"`
	ErrorCode   string     `json:"error_code,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type runtimeJobs struct {
	Queued         int                 `json:"queued"`
	Running        int                 `json:"running"`
	Failed         int                 `json:"failed"`
	Failed24h      int                 `json:"failed_24h"`
	Succeeded24h   int                 `json:"succeeded_24h"`
	OldestQueuedAt *time.Time          `json:"oldest_queued_at,omitempty"`
	RecentFailures []runtimeJobFailure `json:"recent_failures"`
}

// runtimeActivityRow 是某一种运行记录在窗口内的汇总。
type runtimeActivityRow struct {
	Kind string `json:"kind"`
	// Direction：outgoing 表示本应用发起（调用方 / 发布方 / 任务主体），incoming 表示本应用是目标（提供方）。
	Direction  string     `json:"direction"`
	Total      int        `json:"total"`
	Failed     int        `json:"failed"`
	AvgMS      int        `json:"avg_ms"`
	LastAt     *time.Time `json:"last_at,omitempty"`
	LastFailed *time.Time `json:"last_failed_at,omitempty"`
}

type runtimeStatsResponse struct {
	PluginID    string               `json:"plugin_id"`
	WindowHours int                  `json:"window_hours"`
	GeneratedAt time.Time            `json:"generated_at"`
	Jobs        runtimeJobs          `json:"jobs"`
	Activity    []runtimeActivityRow `json:"activity"`
}

// RegisterConsoleRoutes 挂载 GET /plugins/:id/runtime-stats（plugins:read 即可，只读）。
func (h *PluginRuntimeStatsHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/plugins/:id/runtime-stats", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.Get)
}

// Get 返回应用的运行状态汇总。
func (h *PluginRuntimeStatsHandler) Get(c *gin.Context) {
	if h == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if _, err := plugin.NewPGStore(h.PlatformPool.Pool).GetPlugin(ctx, pluginID); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}
	resp, err := h.load(ctx, serviceGrantTenant(c), pluginID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load runtime stats"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *PluginRuntimeStatsHandler) load(ctx context.Context, tenantID int64, pluginID string) (*runtimeStatsResponse, error) {
	tx, err := h.PlatformPool.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// 事务级 SET LOCAL（严禁 session 级 SET）。
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	since := now.Add(-runtimeStatsWindow)
	out := &runtimeStatsResponse{
		PluginID: pluginID, WindowHours: int(runtimeStatsWindow / time.Hour), GeneratedAt: now,
		Jobs:     runtimeJobs{RecentFailures: []runtimeJobFailure{}},
		Activity: []runtimeActivityRow{},
	}

	if err := tx.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status = 'queued'),
			count(*) FILTER (WHERE status = 'running'),
			count(*) FILTER (WHERE status = 'failed'),
			count(*) FILTER (WHERE status = 'failed' AND finished_at >= $2),
			count(*) FILTER (WHERE status = 'succeeded' AND finished_at >= $2),
			min(run_at) FILTER (WHERE status = 'queued')
		FROM integration.plugin_jobs WHERE plugin_id = $1`, pluginID, since).Scan(
		&out.Jobs.Queued, &out.Jobs.Running, &out.Jobs.Failed, &out.Jobs.Failed24h, &out.Jobs.Succeeded24h, &out.Jobs.OldestQueuedAt,
	); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `SELECT id, export_name, attempt, max_attempts, coalesce(last_error_code, ''), finished_at
		FROM integration.plugin_jobs WHERE plugin_id = $1 AND status = 'failed'
		ORDER BY coalesce(finished_at, updated_at) DESC, id DESC LIMIT $2`, pluginID, recentFailureLimit)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f runtimeJobFailure
		if err := rows.Scan(&f.ID, &f.Export, &f.Attempt, &f.MaxAttempts, &f.ErrorCode, &f.FinishedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out.Jobs.RecentFailures = append(out.Jobs.RecentFailures, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	actRows, err := tx.Query(ctx, `SELECT kind,
			CASE WHEN plugin_id = $1 THEN 'outgoing' ELSE 'incoming' END AS direction,
			count(*),
			count(*) FILTER (WHERE outcome <> 'ok'),
			coalesce(avg(duration_ms), 0)::int,
			max(occurred_at),
			max(occurred_at) FILTER (WHERE outcome <> 'ok')
		FROM integration.plugin_broker_activity
		WHERE (plugin_id = $1 OR target_plugin_id = $1) AND occurred_at >= $2
		GROUP BY 1, 2 ORDER BY 1, 2`, pluginID, since)
	if err != nil {
		return nil, err
	}
	for actRows.Next() {
		var r runtimeActivityRow
		if err := actRows.Scan(&r.Kind, &r.Direction, &r.Total, &r.Failed, &r.AvgMS, &r.LastAt, &r.LastFailed); err != nil {
			actRows.Close()
			return nil, err
		}
		out.Activity = append(out.Activity, r)
	}
	actRows.Close()
	if err := actRows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return nil, err
	}
	return out, nil
}
