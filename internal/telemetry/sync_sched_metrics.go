package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// 调度确认与单一发送方指标（M5 T2b，设计 §15.2 / §13）。
//
// 标签一律是低基数枚举（先过白名单，未知值归为 other）：不含租户、邮箱、收件人地址、令牌、事件内容。
var (
	syncSchedPreview = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_preview_total",
		Help: "Scheduling confirmation previews, by op and outcome.",
	}, []string{"op", "outcome"})
	syncSchedConfirm = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_confirm_total",
		Help: "Scheduling confirmation token consumption attempts, by result.",
	}, []string{"result"})
	syncSchedNotify = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_notify_total",
		Help: "Attendee notifications handled by urMail or the upstream server, by sender mode and status (counted per recipient).",
	}, []string{"mode", "status"})
	syncSchedLimited = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_limited_total",
		Help: "Scheduling edits refused by notification limits, by reason.",
	}, []string{"reason"})
	syncSchedLinkLocks = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_link_locks_total",
		Help: "Writable-link scheduling locks raised, by reason.",
	}, []string{"reason"})
	syncSchedGuardDenied = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_sched_guard_denied_total",
		Help: "Writes rejected by the sync_sched_guard database trigger (the last line of defense), by constraint.",
	}, []string{"constraint"})
	syncSchedEvidenceMiss = promauto.NewCounter(prometheus.CounterOpts{
		Name: "urmail_sync_sched_evidence_miss_total",
		Help: "Upstream SCHEDULE-STATUS evidence missing after a server-scheduled write.",
	})
)

func allowed(v string, set ...string) string {
	for _, s := range set {
		if v == s {
			return v
		}
	}
	return "other"
}

// SyncSchedMetrics 实现 sched.Observer（结构化满足接口，避免 telemetry 反向依赖业务包）。
type SyncSchedMetrics struct{}

// Preview 记录一次预览的结果。
func (SyncSchedMetrics) Preview(op, outcome string) {
	syncSchedPreview.WithLabelValues(
		allowed(op, "create", "update", "delete", "rsvp", "resend", "batch"),
		allowed(outcome, "required", "not_required", "locked", "limited", "too_large", "error"),
	).Inc()
}

// Confirm 记录一次令牌消费尝试的结果。
func (SyncSchedMetrics) Confirm(result string) {
	syncSchedConfirm.WithLabelValues(allowed(result,
		"consumed", "missing", "stale", "used", "expired", "too_early", "ack_required", "limited", "locked")).Inc()
}

// Notify 记录通知的处理结果（n = 收件人数）。
func (SyncSchedMetrics) Notify(mode, status string, n int) {
	if n <= 0 {
		return
	}
	syncSchedNotify.WithLabelValues(
		allowed(mode, "server", "client", "none", "any"),
		allowed(status, "sent", "sent_server", "sent_client", "failed", "uncertain", "cancelled", "planned", "unknown", "none"),
	).Add(float64(n))
}

// Limited 记录一次被限额拒绝的编辑。
func (SyncSchedMetrics) Limited(reason string) {
	syncSchedLimited.WithLabelValues(allowed(reason,
		"breaker", "burst", "daily_mailbox", "daily_tenant", "cold", "preview_rate", "cooldown")).Inc()
}

// LinkLocked 记录链路被锁定。
func (SyncSchedMetrics) LinkLocked(reason string) {
	syncSchedLinkLocks.WithLabelValues(allowed(reason, "NOTIFY_BREAKER", "DOUBLE_SEND_SUSPECTED", "ADMIN")).Inc()
}

// GuardDenied 记录数据库守卫拦下的写入（说明有写入越过了服务层）。
func (SyncSchedMetrics) GuardDenied(constraint string) {
	syncSchedGuardDenied.WithLabelValues(allowed(constraint,
		"SYNC_CONFIRM_REQUIRED", "SYNC_ITEM_LOCKED", "SYNC_SCHEDULING_LOCKED")).Inc()
}

// EvidenceMiss 记录一次 SCHEDULE-STATUS 证据缺失。
func (SyncSchedMetrics) EvidenceMiss() { syncSchedEvidenceMiss.Inc() }
