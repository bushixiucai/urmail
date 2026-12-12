package appext

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 运行记录的种类。
const (
	ActivityCapabilityCall = "capability_call"
	ActivityEventPublish   = "event_publish"
	ActivityEventDeliver   = "event_deliver"
	ActivityJobRun         = "job_run"
)

// Activity 是一条运行记录：只含元数据（谁、对谁、什么、结果码、耗时、字节数），
// 绝不含请求 / 响应 / 事件 / 任务载荷的任何内容。
type Activity struct {
	TenantID       int64
	Kind           string
	PluginID       string
	TargetPluginID string
	// Subject 是能力 ID / 事件 ID / 任务处理器名。
	Subject   string
	MailboxID int64
	Depth     int
	// Outcome 是稳定结果码（ok / 错误码）。
	Outcome  string
	Duration time.Duration
	Bytes    int
}

// ActivityRecorder 记录运行元数据；失败只影响记录，不影响业务。
type ActivityRecorder interface {
	Record(ctx context.Context, a Activity)
}

// PGActivityRecorder 把运行记录写入 integration.plugin_broker_activity。
type PGActivityRecorder struct {
	Pool *pgxpool.Pool
	// OnError 可选：写入失败时回调（网关用来写 warn 日志）。
	OnError func(error)
}

// Record 实现 ActivityRecorder。
func (r *PGActivityRecorder) Record(ctx context.Context, a Activity) {
	if r == nil || r.Pool == nil {
		return
	}
	tenant := max(a.TenantID, 1)
	var target, mailbox any
	if a.TargetPluginID != "" {
		target = a.TargetPluginID
	}
	if a.MailboxID > 0 {
		mailbox = a.MailboxID
	}
	// 记录不能因为请求 ctx 已取消而丢失；但也不能无限等待。
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err := func() error {
		tx, err := r.Pool.Begin(wctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(wctx) }()
		if _, err := tx.Exec(wctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenant, 10)); err != nil {
			return err
		}
		if _, err := tx.Exec(wctx, `INSERT INTO integration.plugin_broker_activity
			(tenant_id, kind, plugin_id, target_plugin_id, subject, mailbox_id, depth, outcome, duration_ms, bytes)
			VALUES ($1,$2,$3,$4,left($5,128),$6,$7,left($8,64),$9,$10)`,
			tenant, a.Kind, a.PluginID, target, a.Subject, mailbox, a.Depth, a.Outcome, int(a.Duration/time.Millisecond), a.Bytes); err != nil {
			return err
		}
		return tx.Commit(wctx)
	}()
	if err != nil && r.OnError != nil {
		r.OnError(err)
	}
}

// NopActivity 丢弃所有记录（测试 / 未配置数据库时）。
type NopActivity struct{}

// Record 实现 ActivityRecorder。
func (NopActivity) Record(context.Context, Activity) {}
