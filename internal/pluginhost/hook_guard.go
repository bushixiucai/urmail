package pluginhost

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// Reject-rate breaker tuning (decision D5): when a plugin's hook at one stage
// issues terminal decisions for at least rateMinTerminal calls AND for at
// least ratePercent percent of that stage's calls inside rateWindow, the hook
// is bypassed (treated as allow) for rateBypassFor.
//
// Scope (see breakerExempt): approved security_critical hooks on SMTP ingestion
// stages are NOT subject to this breaker; auth.*, console.* and login.* stages
// are.
const (
	rateWindow      = 60 * time.Second
	rateBuckets     = 60 // one bucket per second of rateWindow
	rateMinTerminal = 20
	ratePercent     = 90
	rateBypassFor   = 5 * time.Minute
)

var (
	hookTerminalDowngraded = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_plugin_hook_terminal_downgraded_total",
		Help: "Terminal hook actions downgraded to allow because the hook is not an approved security_critical hook.",
	}, []string{"plugin_id", "stage", "action"})
	hookGuardTrips = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_plugin_hook_reject_breaker_trips_total",
		Help: "Times the reject-rate breaker bypassed a plugin hook stage.",
	}, []string{"plugin_id", "stage"})
	hookGuardBypassed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "urmail_plugin_hook_reject_breaker_bypassed_total",
		Help: "Hook invocations skipped while the reject-rate breaker was open.",
	}, []string{"plugin_id", "stage"})
)

type hookKey struct {
	pluginID string
	stage    string
}

type rateBucket struct {
	sec      int64
	total    int
	terminal int
}

type rateEntry struct {
	buckets     [rateBuckets]rateBucket
	bypassUntil time.Time
}

// hookGuard implements the per-(plugin, stage) sliding-window reject-rate
// breaker. The clock is injectable for tests.
type hookGuard struct {
	now func() time.Time

	mu      sync.Mutex
	entries map[hookKey]*rateEntry
}

func newHookGuard(now func() time.Time) *hookGuard {
	if now == nil {
		now = time.Now
	}
	return &hookGuard{now: now, entries: make(map[hookKey]*rateEntry)}
}

// guard returns the manager's reject-rate breaker, creating it on first use.
func (m *HostManager) guard() *hookGuard {
	m.mu.RLock()
	g := m.hookGuardV
	m.mu.RUnlock()
	if g != nil {
		return g
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hookGuardV == nil {
		m.hookGuardV = newHookGuard(nil)
	}
	return m.hookGuardV
}

// SetHookGuardClock replaces the reject-rate breaker with one driven by now
// (intended for tests).
func (m *HostManager) SetHookGuardClock(now func() time.Time) {
	m.mu.Lock()
	m.hookGuardV = newHookGuard(now)
	m.mu.Unlock()
}

// checkBypass reports whether key is currently bypassed. recovered is true
// exactly once when a bypass window has just expired.
func (g *hookGuard) checkBypass(key hookKey) (bypassed, recovered bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.entries[key]
	if e == nil || e.bypassUntil.IsZero() {
		return false, false
	}
	if g.now().Before(e.bypassUntil) {
		return true, false
	}
	e.bypassUntil = time.Time{}
	return false, true
}

// record accounts one invocation of key and reports whether it tripped the
// breaker. terminal says whether the invocation produced a terminal decision.
func (g *hookGuard) record(key hookKey, terminal bool) (tripped bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	e := g.entries[key]
	if e == nil {
		e = &rateEntry{}
		g.entries[key] = e
	}
	if now.Before(e.bypassUntil) {
		return false
	}
	sec := now.Unix()
	b := &e.buckets[int(sec%rateBuckets)]
	if b.sec != sec {
		*b = rateBucket{sec: sec}
	}
	b.total++
	if terminal {
		b.terminal++
	}

	var total, term int
	for i := range e.buckets {
		bb := e.buckets[i]
		if age := sec - bb.sec; age >= 0 && age < rateBuckets {
			total += bb.total
			term += bb.terminal
		}
	}
	if term >= rateMinTerminal && term*100 >= total*ratePercent {
		e.bypassUntil = now.Add(rateBypassFor)
		e.buckets = [rateBuckets]rateBucket{}
		return true
	}
	return false
}

// forgetPlugin drops all breaker state for a plugin (for example on reload).
func (g *hookGuard) forgetPlugin(pluginID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k := range g.entries {
		if k.pluginID == pluginID {
			delete(g.entries, k)
		}
	}
}

// StageFailClosed reports whether stage has at least one enabled, admin-approved
// security_critical hook with a fail-closed policy. The core caches this value
// per stage so it can still fail closed (SMTP: defer / 451) when the plugin
// host itself is unreachable.
func (m *HostManager) StageFailClosed(stage string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, rt := range m.plugins {
		for _, hook := range rt.spec.ApprovedHooks {
			if hook.Stage == stage && hook.Enabled && hook.Approved && isFailClosed(hook) {
				return true
			}
		}
	}
	return false
}

// FailClosedStages returns, sorted, every stage for which StageFailClosed is
// true. The core and the milters poll it through GET /_internal/stage-policy so
// they know which stages must defer even before they ever completed a hook
// call (cold start) or while this host is down.
//
// Like StageFailClosed it ignores a plugin's domain scope: the core caches the
// answer per stage, not per mail domain, so a domain-scoped fail-closed hook
// protects the stage for every domain while the host is unreachable (see
// StageFailClosed).
func (m *HostManager) FailClosedStages() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]struct{})
	for _, rt := range m.plugins {
		for _, hook := range rt.spec.ApprovedHooks {
			if hook.Stage != "" && hook.Enabled && hook.Approved && isFailClosed(hook) {
				seen[hook.Stage] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for stage := range seen {
		out = append(out, stage)
	}
	sort.Strings(out)
	return out
}

// hookResponseWithFailClosed renders resp with an explicit fail_closed member
// (always present, true or false) so the core can tell "known false" from
// "host too old to say".
func hookResponseWithFailClosed(resp plugingo.HookPipelineResponse, failClosed bool) map[string]any {
	resp.FailClosed = failClosed
	out := map[string]any{}
	if raw, err := json.Marshal(resp); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	out["fail_closed"] = failClosed
	return out
}

// SafeModeReporter is optionally implemented by plugin sources that can
// activate integration.hook_stage_safe_mode for a stage. The host calls it
// when a plugin that owns security-critical fail-closed hooks is disabled
// by the crash-loop protection, so SMTP defers (451) instead of silently
// delivering mail the missing filter would have rejected.
type SafeModeReporter interface {
	ReportHookStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error
}

// StatusDrivenSafeMode is implemented by plugin sources whose control plane
// activates hook-stage safe mode itself while handling a disabled_crashloop
// status report (the gateway does this in the same transaction that disables
// the plugin's hooks). For such sources the host needs no separate
// SafeModeReporter: reporting the status is the notification.
type StatusDrivenSafeMode interface {
	ControlPlaneActivatesSafeMode() bool
}

// SetSafeModeStatusDriven records that the control plane activates safe mode
// from the crash-loop status report, so a missing SafeModeReporter is expected.
func (m *HostManager) SetSafeModeStatusDriven(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.safeModeStatusDriven = v
}

// SetSafeModeReporter configures the reporter used by crash-loop safe-mode notification.
func (m *HostManager) SetSafeModeReporter(r SafeModeReporter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.safeModeReporter = r
}

// criticalFailClosedStages lists stages of pluginID that are protected by a
// security_critical fail-closed hook.
func (m *HostManager) criticalFailClosedStages(pluginID string) []string {
	m.mu.RLock()
	rt := m.plugins[pluginID]
	m.mu.RUnlock()
	if rt == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var stages []string
	for _, list := range [][]ApprovedHookSpec{rt.spec.ApprovedHooks, rt.spec.ApprovedBackendHooks} {
		for _, h := range list {
			if h.Stage == "" || !h.Enabled || !h.Approved || !isFailClosed(h) {
				continue
			}
			if _, dup := seen[h.Stage]; dup {
				continue
			}
			seen[h.Stage] = struct{}{}
			stages = append(stages, h.Stage)
		}
	}
	return stages
}

// notifySafeMode asks the control plane to place every security-critical
// fail-closed stage of pluginID into safe mode. cause is a short machine
// reason such as "crash_loop" or "publisher_revoked". It never blocks the
// caller: reporting runs in its own goroutine with a bounded timeout.
func (m *HostManager) notifySafeMode(pluginID, cause, detail string) {
	stages := m.criticalFailClosedStages(pluginID)
	if len(stages) == 0 {
		m.logger.Warn("plugin disabled; no security-critical fail-closed stage affected",
			"plugin_id", pluginID, "cause", cause)
		return
	}
	m.mu.RLock()
	reporter := m.safeModeReporter
	statusDriven := m.safeModeStatusDriven
	m.mu.RUnlock()
	if reporter == nil && statusDriven {
		m.logger.Warn("plugin with security-critical hooks disabled; the control plane activates safe mode while processing the status report",
			"plugin_id", pluginID, "cause", cause, "stages", strings.Join(stages, ","), "detail", detail)
		return
	}
	if reporter == nil {
		m.logger.Error("plugin with security-critical hooks disabled but no safe-mode reporter is configured; "+
			"the control plane must activate safe mode for these stages",
			"plugin_id", pluginID, "cause", cause, "stages", strings.Join(stages, ","), "detail", detail)
		return
	}
	reason, err := json.Marshal(map[string]any{
		"plugin_id": pluginID,
		"cause":     cause,
		"detail":    detail,
		"source":    "plugin_host",
	})
	if err != nil {
		reason = json.RawMessage(`{"source":"plugin_host"}`)
	}
	m.logger.Error("plugin with security-critical hooks disabled; requesting safe mode for its stages",
		"plugin_id", pluginID, "cause", cause, "stages", strings.Join(stages, ","))
	m.safeModeWG.Add(1)
	go func() {
		defer m.safeModeWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, stage := range stages {
			if repErr := reporter.ReportHookStageSafeMode(ctx, stage, reason); repErr != nil {
				m.logger.Error("failed to activate hook stage safe mode",
					"plugin_id", pluginID, "stage", stage, "error", repErr)
			}
		}
	}()
}

// WaitSafeModeReports blocks until in-flight safe-mode reports finish (tests and shutdown).
func (m *HostManager) WaitSafeModeReports() {
	m.safeModeWG.Wait()
}

// runtimeStatusCallback wraps the configured status callback so a crash-loop
// disable also triggers the safe-mode notification.
func (m *HostManager) runtimeStatusCallback(pluginID, status, lastError string) {
	if m.onStatusChange != nil {
		m.onStatusChange(pluginID, status, lastError)
	}
	if status == StatusDisabledCrashLoop {
		m.notifySafeMode(pluginID, "crash_loop", lastError)
	}
}
