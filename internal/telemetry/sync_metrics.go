package telemetry

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// 双向同步引擎指标（设计 §13）。标签均为低基数枚举：禁止出现邮箱 / 主机名 / 条目键 / 收件人。
var (
	syncRuns = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_runs_total",
		Help: "Sync engine runs, by trigger kind, adapter and result.",
	}, []string{"kind", "adapter", "result"})
	syncRunDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "urmail_sync_run_duration_seconds",
		Help:    "Sync engine run duration, by trigger kind and adapter.",
		Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 90},
	}, []string{"kind", "adapter"})
	syncItems = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_items_total",
		Help: "Items handled by the sync engine, by op (pull_create/pull_update/pull_delete/push_create/push_update/push_delete) and result.",
	}, []string{"op", "result"})
	syncConflicts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_conflicts_total",
		Help: "Conflicts resolved by the sync engine, by policy and winner (local/remote).",
	}, []string{"policy", "winner"})
	syncOutboxDepth = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "urmail_sync_outbox_depth",
		Help: "Outbox rows by state (pending/inflight/retry/held/dead); sampled by the engine worker.",
	}, []string{"state"})
	syncOutboxOldest = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "urmail_sync_outbox_oldest_age_seconds",
		Help: "Age of the oldest not-yet-pushed outbox row.",
	})
	syncLinks = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "urmail_sync_links",
		Help: "Writable links by sync_state; sampled by the engine worker.",
	}, []string{"state"})
	syncBreakerTrips = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_breaker_trips_total",
		Help: "Sync breakers tripped, by kind (host/mass_delete_outbound/mass_delete_inbound).",
	}, []string{"kind"})
	syncBackoff = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "urmail_sync_backoff_seconds",
		Help:    "Link backoff applied after a failed run.",
		Buckets: []float64{30, 60, 120, 300, 900, 1800, 3600, 7200, 21600},
	})
	syncEcho = promauto.NewCounter(prometheus.CounterOpts{
		Name: "urmail_sync_echo_suppressed_total",
		Help: "Server read-backs recognized as echoes of our own writes (no local write made).",
	})
	syncPingPong = promauto.NewCounter(prometheus.CounterOpts{
		Name: "urmail_sync_ping_pong_total",
		Help: "Items blocked by the ping-pong guard.",
	})
	syncClockAnomaly = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_clock_anomaly_total",
		Help: "Remote timestamps more than 24h away from the observation time, by adapter.",
	}, []string{"adapter"})
	syncRemoteRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_sync_remote_requests_total",
		Help: "Upstream requests made by the sync engine, by adapter and status class.",
	}, []string{"adapter", "code_class"})
)

// SyncMetrics 是同步引擎指标的 Prometheus 实现（结构上满足 engine.Metrics，telemetry 不依赖 engine）。
type SyncMetrics struct{}

// Run records a sync run result and duration.
func (SyncMetrics) Run(kind, adapter, result string, d time.Duration) {
	syncRuns.WithLabelValues(kind, adapter, result).Inc()
	syncRunDuration.WithLabelValues(kind, adapter).Observe(d.Seconds())
}

// Items records the count of processed sync items for an operation and result.
func (SyncMetrics) Items(op, result string, n int) {
	if n > 0 {
		syncItems.WithLabelValues(op, result).Add(float64(n))
	}
}

// Conflict records a sync conflict resolution outcome.
func (SyncMetrics) Conflict(policy, winner string) {
	syncConflicts.WithLabelValues(policy, winner).Inc()
}

// OutboxDepth sets the current sync outbox depth for a given state.
func (SyncMetrics) OutboxDepth(state string, n int) {
	syncOutboxDepth.WithLabelValues(state).Set(float64(n))
}

// OutboxOldestAge sets the age in seconds of the oldest pending outbox item.
func (SyncMetrics) OutboxOldestAge(seconds float64) { syncOutboxOldest.Set(seconds) }

// Links sets the count of sync links in a given state.
func (SyncMetrics) Links(state string, n int) { syncLinks.WithLabelValues(state).Set(float64(n)) }

// BreakerTrip increments the circuit breaker trip counter for a link kind.
func (SyncMetrics) BreakerTrip(kind string) { syncBreakerTrips.WithLabelValues(kind).Inc() }

// Backoff observes a sync backoff duration.
func (SyncMetrics) Backoff(d time.Duration) { syncBackoff.Observe(d.Seconds()) }

// EchoSuppressed increments the suppressed echo event counter.
func (SyncMetrics) EchoSuppressed() { syncEcho.Inc() }

// PingPong increments the detected sync ping-pong counter.
func (SyncMetrics) PingPong() { syncPingPong.Inc() }

// ClockAnomaly increments the clock anomaly counter for an adapter.
func (SyncMetrics) ClockAnomaly(adapter string) { syncClockAnomaly.WithLabelValues(adapter).Inc() }

// RemoteRequest increments the remote request counter for an adapter and status class.
func (SyncMetrics) RemoteRequest(adapter, codeClass string) {
	syncRemoteRequests.WithLabelValues(adapter, codeClass).Inc()
}
