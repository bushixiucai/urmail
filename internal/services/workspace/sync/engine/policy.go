package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// DefaultPolicy 是缺行时的策略（与 0265 的列默认值一致；writable_enabled 缺省关闭）。
func DefaultPolicy() synctypes.Policy {
	return synctypes.Policy{
		DirectDAVWritable: "off", MaxItemsPerLink: 10000, MaxPendingPerLink: 5000,
		MassDeletePercent: 20, MassDeleteFloor: 10, DailyDeleteCap: 50, DeleteGraceSeconds: 600, PollIntervalSeconds: 300,
		SchedulingEditEnabled: true, NotifyGraceSeconds: 120, NotifyDailyRecipientsMailbox: 100, NotifyDailyRecipientsTenant: 2000,
		NotifyColdRecipientsDaily: 20, NotifyBurstRecipients10m: 30, NotifyBreakerRecipients1h: 200, NotifyBatchMaxEvents: 20,
	}
}

// PolicyStore 经 public.urmail_workspace_sync_policy(tenant) 读取租户策略（SECURITY DEFINER，不受调用者 GUC 影响）。
type PolicyStore struct{ Pool *db.Pool }

var _ synctypes.PolicyReader = PolicyStore{}

// Get 实现 synctypes.PolicyReader；缺行返回默认策略。
func (s PolicyStore) Get(ctx context.Context, tenantID int64) (synctypes.Policy, error) {
	p := DefaultPolicy()
	if s.Pool == nil {
		return p, db.ErrNilPool
	}
	var found bool
	err := s.Pool.QueryRow(ctx, `SELECT tenant_id IS NOT NULL, coalesce(writable_enabled,false), coalesce(direct_dav_writable,'off'),
		coalesce(direct_dav_hosts,'{}'::text[]), coalesce(max_items_per_link,10000), coalesce(max_pending_per_link,5000),
		coalesce(mass_delete_percent,20), coalesce(mass_delete_floor,10), coalesce(daily_delete_cap,50),
		coalesce(delete_grace_seconds,600), coalesce(poll_interval_seconds,300), coalesce(scheduling_edit_enabled,true),
		coalesce(notify_grace_seconds,120), coalesce(notify_daily_recipients_mailbox,100), coalesce(notify_daily_recipients_tenant,2000),
		coalesce(notify_cold_recipients_daily,20), coalesce(notify_burst_recipients_10m,30), coalesce(notify_breaker_recipients_1h,200),
		coalesce(notify_batch_max_events,20)
		FROM public.urmail_workspace_sync_policy($1)`, tenantID).Scan(&found, &p.WritableEnabled, &p.DirectDAVWritable,
		&p.DirectDAVHosts, &p.MaxItemsPerLink, &p.MaxPendingPerLink, &p.MassDeletePercent, &p.MassDeleteFloor, &p.DailyDeleteCap,
		&p.DeleteGraceSeconds, &p.PollIntervalSeconds, &p.SchedulingEditEnabled, &p.NotifyGraceSeconds,
		&p.NotifyDailyRecipientsMailbox, &p.NotifyDailyRecipientsTenant, &p.NotifyColdRecipientsDaily,
		&p.NotifyBurstRecipients10m, &p.NotifyBreakerRecipients1h, &p.NotifyBatchMaxEvents)
	if err != nil {
		return DefaultPolicy(), err
	}
	if !found {
		return DefaultPolicy(), nil
	}
	return p, nil
}

// MassDeleteOf 取出策略里的熔断阈值。
func MassDeleteOf(p synctypes.Policy) MassDelete {
	return MassDelete{Percent: p.MassDeletePercent, Floor: p.MassDeleteFloor, DailyCap: p.DailyDeleteCap}
}

// PGAuditor 把审计事件写入 audit_logs。写失败只记日志（不使业务路径失败）；detail 只含标识 / 计数 / 码。
type PGAuditor struct{ Pool *db.Pool }

// Record 实现 Auditor。
func (a PGAuditor) Record(ctx context.Context, e AuditEvent) {
	if a.Pool == nil {
		return
	}
	detail := map[string]any{}
	for k, v := range e.Detail {
		detail[k] = v
	}
	if e.MailboxID != 0 {
		detail["mailbox_id"] = e.MailboxID
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return
	}
	if _, err := a.Pool.Exec(context.WithoutCancel(ctx), `INSERT INTO audit_logs(tenant_id, action, target_type, target_id, detail)
		VALUES(NULLIF($1,0), $2, $3, $4, $5::jsonb)`, e.TenantID, e.Action, e.TargetType, e.TargetID, string(raw)); err != nil {
		slog.Warn("sync audit write failed", "action", e.Action, "err", err.Error())
	}
}

// PGNotifier 向通知中心写入同步通知。通知参数只含 source_id / 原因码 / 计数；类型按需登记（幂等）。
type PGNotifier struct{ Pool *db.Pool }

// Notify 实现 Notifier。
func (n PGNotifier) Notify(ctx context.Context, note Notification) {
	if n.Pool == nil || note.TenantID == 0 || note.MailboxID == 0 {
		return
	}
	typeID := note.Type
	if typeID == "" {
		return
	}
	source := "core:calendar"
	if note.Kind == "contacts" {
		source = "core:contacts"
	}
	params, _ := json.Marshal(map[string]any{"source_id": note.SourceID, "reason": note.Reason, "count": note.Count})
	day := time.Now().UTC().Format("20060102")
	eventKey := fmt.Sprintf("%s:%d:%s:%s", typeID, note.SourceID, note.Reason, day)
	title := "notification." + typeID + ".title"
	body := "notification." + typeID + ".body"
	c := context.WithoutCancel(ctx)
	if _, err := n.Pool.Exec(c, `INSERT INTO workspace.notification_types(source_app,type_id,default_inapp) VALUES($1,$2,true) ON CONFLICT DO NOTHING`, source, typeID); err != nil {
		slog.Warn("sync notification type register failed", "type", typeID, "err", err.Error())
		return
	}
	if _, err := n.Pool.Exec(c, `INSERT INTO workspace.notifications(tenant_id,mailbox_id,source_app,type_id,event_key,title_key,body_key,params,link,inapp)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,'',true)
		ON CONFLICT (tenant_id,mailbox_id,source_app,type_id,event_key) DO NOTHING`,
		note.TenantID, note.MailboxID, source, typeID, eventKey, title, body, string(params)); err != nil {
		slog.Warn("sync notification write failed", "type", typeID, "err", err.Error())
	}
}

// NoopGate 是 T2b 调度闸接入前的内置闸：organizer / attendee 类一律 held（对应 C.0.3 的约定）。
type NoopGate struct{}

var _ synctypes.SchedulingGate = NoopGate{}

// NewNoopGate 返回内置的保守调度闸。
func NewNoopGate() NoopGate { return NoopGate{} }

// PreparePush 对 organizer / attendee 类给出 SCHED_DISABLED 保留；其余类放行（Mode=none，不带通知意图）。
func (NoopGate) PreparePush(_ context.Context, req synctypes.PushRequest) (synctypes.PushPlan, error) {
	if req.Class == "organizer" || req.Class == "attendee" {
		return synctypes.PushPlan{Mode: "none", HoldReason: "SCHED_DISABLED"}, nil
	}
	return synctypes.PushPlan{Mode: "none"}, nil
}

// AfterUpstream 无需处理。
func (NoopGate) AfterUpstream(context.Context, synctypes.AfterRequest) (synctypes.NotifyOutcome, error) {
	return synctypes.NotifyOutcome{Status: "unknown"}, nil
}

// LateGate 允许在引擎构造之后再接入调度闸（urmaild 先建引擎，调度服务在路由装配时才可用）。
// 未接入时按 NoopGate 的保守语义运行（organizer / attendee 类一律 held）。
type LateGate struct {
	p atomic.Pointer[synctypes.SchedulingGate]
}

var _ synctypes.SchedulingGate = (*LateGate)(nil)

// Set 接入真实调度闸（并发安全）。
func (g *LateGate) Set(x synctypes.SchedulingGate) {
	if x == nil {
		g.p.Store(nil)
		return
	}
	g.p.Store(&x)
}

func (g *LateGate) cur() synctypes.SchedulingGate {
	if p := g.p.Load(); p != nil {
		return *p
	}
	return NoopGate{}
}

// PreparePush 实现 synctypes.SchedulingGate。
func (g *LateGate) PreparePush(ctx context.Context, req synctypes.PushRequest) (synctypes.PushPlan, error) {
	return g.cur().PreparePush(ctx, req)
}

// AfterUpstream 实现 synctypes.SchedulingGate。
func (g *LateGate) AfterUpstream(ctx context.Context, req synctypes.AfterRequest) (synctypes.NotifyOutcome, error) {
	return g.cur().AfterUpstream(ctx, req)
}

// NotificationCanceller 是调度闸的可选能力：撤销窗口内撤销删除时，在撤销事务里把仍处于 planned 的外发通知账本行转为 cancelled，
// 并擦除暂存的收件人 / 凭据。sched.Gate 实现它；NoopGate 没有账本，无需实现。
type NotificationCanceller interface {
	CancelNotifications(ctx context.Context, tx pgx.Tx, owner synctypes.Owner, confirmIDs []int64) (int, error)
}

// CancelNotifications 实现 NotificationCanceller：委托给已接入的调度闸；未接入 / 闸不支持时无事可做。
func (g *LateGate) CancelNotifications(ctx context.Context, tx pgx.Tx, owner synctypes.Owner, confirmIDs []int64) (int, error) {
	if c, ok := g.cur().(NotificationCanceller); ok {
		return c.CancelNotifications(ctx, tx, owner, confirmIDs)
	}
	return 0, nil
}

// SetGate 把调度闸接入引擎（仅当引擎使用 LateGate 构造时有效；否则返回 false）。
func (e *Engine) SetGate(g synctypes.SchedulingGate) bool {
	lg, ok := e.gate.(*LateGate)
	if ok {
		lg.Set(g)
	}
	return ok
}
