package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// 回收站与存量墓碑清理器指标（设计 §9.3.1 / §13）。标签均为低基数枚举，不含邮箱、租户或条目信息。
var (
	trashItems = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "urmail_trash_items",
		Help: "Trash items visible to members, by kind (event/contact); sampled by the purge worker.",
	}, []string{"kind"})
	trashPurged = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_trash_purged_total",
		Help: "Trash items permanently deleted by the purge worker, by kind.",
	}, []string{"kind"})
	trashBackfillRows = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_trash_backfill_rows",
		Help: "Legacy tombstones handled by TrashBackfill, by stage (stamped/purged) and kind.",
	}, []string{"stage", "kind"})
	trashBackfillState = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "urmail_trash_backfill_state",
		Help: "TrashBackfill stage (1 for the active stage, 0 otherwise).",
	}, []string{"stage"})
)

var trashBackfillStages = []string{"stamp", "wait", "purge", "done", "paused", "aborted"}

// TrashItems 记录回收站可见条目数（kind=event|contact）。
func TrashItems(kind string, n int64) { trashItems.WithLabelValues(kind).Set(float64(n)) }

// TrashPurged 累加清理器永久删除的条目数。
func TrashPurged(kind string, n int64) {
	if n > 0 {
		trashPurged.WithLabelValues(kind).Add(float64(n))
	}
}

// TrashBackfillRows 累加存量墓碑清理器处理的行数（stage=stamped|purged）。
func TrashBackfillRows(stage, kind string, n int64) {
	if n > 0 {
		trashBackfillRows.WithLabelValues(stage, kind).Add(float64(n))
	}
}

// SetTrashBackfillStage 把 urmail_trash_backfill_state 置为当前阶段（其余阶段置 0）。
func SetTrashBackfillStage(stage string) {
	for _, s := range trashBackfillStages {
		v := 0.0
		if s == stage {
			v = 1
		}
		trashBackfillState.WithLabelValues(s).Set(v)
	}
}
