package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type hookTestClock struct {
	mu sync.Mutex
	t  time.Time
}

func newHookTestClock() *hookTestClock { return &hookTestClock{t: time.Unix(1_800_000_000, 0)} }

func (c *hookTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *hookTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

var terminalActions = []string{"reject", "defer", "deny", "require_challenge", "quarantine"}

// --- D5: terminal action permission -------------------------------------

func TestTerminalActionDowngradedForOrdinaryPlugin(t *testing.T) {
	for _, action := range terminalActions {
		t.Run(action, func(t *testing.T) {
			m := NewHostManager(quietLogger(), nil)
			registerTestRuntime(t, m, PluginSpec{
				PluginID: "ordinary",
				ApprovedHooks: []ApprovedHookSpec{
					{Approved: true, Stage: "auth.before_login@1", Priority: 10, TimeoutMS: 100, FailPolicy: "fail-open", Enabled: true},
				},
			})
			registerTestRuntime(t, m, PluginSpec{
				PluginID: "after",
				ApprovedHooks: []ApprovedHookSpec{
					{Approved: true, Stage: "auth.before_login@1", Priority: 20, TimeoutMS: 100, FailPolicy: "fail-open", Enabled: true},
				},
			})
			var called []string
			m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
				called = append(called, rt.spec.PluginID)
				if rt.spec.PluginID == "ordinary" {
					return plugingo.HookResponse{
						Action: action, Reason: "nope", ChallengeID: "c1",
						Tags: []string{"seen"}, Folder: "Quarantine",
						Headers: [][2]string{{"X-Plugin", "1"}},
					}, nil
				}
				return plugingo.HookResponse{Action: "allow"}, nil
			})

			resp := m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{Domain: "example.com"})
			if resp.Action != "allow" || resp.Reason != "" || resp.ShortCircuitedBy != "" || resp.ChallengeID != "" {
				t.Fatalf("ordinary plugin %s must be downgraded to allow, got %+v", action, resp)
			}
			if len(called) != 2 {
				t.Fatalf("pipeline must continue after a downgraded decision, called=%v", called)
			}
			// M1: a hook that tried to terminate without the right has its whole
			// response discarded, including the non-terminal side effects, so a
			// downgraded hook cannot still tag, file or add headers.
			if len(resp.Tags) != 0 || resp.Folder != "" || len(resp.AddHeaders) != 0 || len(resp.SetHeaders) != 0 {
				t.Fatalf("side effects of a downgraded hook must be discarded, got %+v", resp)
			}
		})
	}
}

func TestTerminalActionHonoredForSecurityCriticalPlugin(t *testing.T) {
	for _, action := range terminalActions {
		t.Run(action, func(t *testing.T) {
			m := NewHostManager(quietLogger(), nil)
			registerTestRuntime(t, m, PluginSpec{
				PluginID: "critical",
				ApprovedHooks: []ApprovedHookSpec{
					{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 100, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
				},
			})
			registerTestRuntime(t, m, PluginSpec{
				PluginID: "after",
				ApprovedHooks: []ApprovedHookSpec{
					{Approved: true, Stage: "smtp.inbound@1", Priority: 20, Enabled: true},
				},
			})
			afterCalled := false
			m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
				if rt.spec.PluginID == "after" {
					afterCalled = true
					return plugingo.HookResponse{Action: "allow"}, nil
				}
				return plugingo.HookResponse{Action: action, Reason: "policy", ChallengeID: "c1"}, nil
			})

			resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
			if resp.Action != action || resp.Reason != "policy" || resp.ShortCircuitedBy != "critical" {
				t.Fatalf("security_critical %s must take effect, got %+v", action, resp)
			}
			if afterCalled {
				t.Fatal("terminal decision must short-circuit the pipeline")
			}
		})
	}
}

func TestFailClosedPathUnchangedByTerminalGating(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "critical",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 50, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", Priority: 10, TimeoutMS: 50, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		return plugingo.HookResponse{}, errors.New("plugin crashed")
	})
	if r := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); r.Action != "defer" || !strings.Contains(r.Reason, "451") {
		t.Fatalf("smtp fail-closed = %+v, want defer 451", r)
	}
	if r := m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{}); r.Action != "deny" {
		t.Fatalf("auth fail-closed = %+v, want deny", r)
	}
}

func TestUnapprovedHooksAreNotLoadedOrAllowedToTerminate(t *testing.T) {
	var specs []ApprovedHookSpec
	raw := `[
		{"stage":"smtp.inbound@1","enabled":true,"security_critical":true,"approved":false},
		{"stage":"smtp.inbound@1","enabled":true,"security_critical":true,"approved":true},
		{"stage":"smtp.inbound@1","enabled":true,"security_critical":true}
	]`
	if err := json.Unmarshal([]byte(raw), &specs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	// M10: only an explicit "approved": true approves; false and an absent
	// member are both unapproved.
	if specs[0].Approved || !specs[1].Approved || specs[2].Approved {
		t.Fatalf("approved flag mapping wrong: %+v", specs)
	}
	if !specs[1].SecurityCritical || specs[0].canTerminate() || !specs[1].canTerminate() || specs[2].canTerminate() {
		t.Fatalf("canTerminate wrong: %+v", specs)
	}

	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "unapproved", ApprovedHooks: []ApprovedHookSpec{specs[0], specs[2]}})
	invoked := false
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		invoked = true
		return plugingo.HookResponse{Action: "reject"}, nil
	})
	resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if invoked || resp.Action != "allow" {
		t.Fatalf("unapproved hook must not run (invoked=%v resp=%+v)", invoked, resp)
	}
	if m.StageFailClosed("smtp.inbound@1") {
		t.Fatal("an unapproved hook must not make a stage fail-closed")
	}
}

func TestFilterCancelRequiresApprovedSecurityCritical(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "plain",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 1, FailPolicy: "fail-open", Enabled: true},
		},
	})
	m.SetFilterInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookInvocation, _ time.Duration) (plugingo.FilterResult, error) {
		return plugingo.FilterResult{Cancel: true, Reason: "no"}, nil
	})
	res, err := m.ExecuteFilterPipeline(context.Background(), "mail.compose.subject", "x", nil, plugingo.HookContext{})
	if err != nil || res.Canceled {
		t.Fatalf("ordinary filter must not cancel: res=%+v err=%v", res, err)
	}
}

// --- reject-rate breaker --------------------------------------------------

func TestRejectRateBreakerBypassesAndRecovers(t *testing.T) {
	clk := newHookTestClock()
	m := NewHostManager(quietLogger(), nil)
	m.SetHookGuardClock(clk.Now)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "noisy",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "auth.before_login@1", Priority: 10, TimeoutMS: 100, FailPolicy: "fail-open", SecurityCritical: true, Enabled: true},
		},
	})
	var calls int
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		calls++
		return plugingo.HookResponse{Action: "deny", Reason: "no"}, nil
	})
	run := func() plugingo.HookPipelineResponse {
		return m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{})
	}

	for i := 0; i < rateMinTerminal-1; i++ {
		if r := run(); r.Action != "deny" {
			t.Fatalf("call %d: want deny before the breaker trips, got %+v", i, r)
		}
		clk.Advance(100 * time.Millisecond)
	}
	// The 20th terminal decision trips the breaker and is itself bypassed.
	if r := run(); r.Action != "allow" {
		t.Fatalf("tripping call must be bypassed to allow, got %+v", r)
	}
	before := calls
	for i := 0; i < 5; i++ {
		if r := run(); r.Action != "allow" {
			t.Fatalf("bypassed hook must allow, got %+v", r)
		}
	}
	if calls != before {
		t.Fatalf("plugin must not be invoked while bypassed (calls %d -> %d)", before, calls)
	}

	clk.Advance(rateBypassFor + time.Second)
	if r := run(); r.Action != "deny" {
		t.Fatalf("breaker must close after the bypass window, got %+v", r)
	}
	if calls != before+1 {
		t.Fatalf("plugin must be invoked again after recovery (calls=%d)", calls)
	}
}

func TestRejectRateBreakerRatioAndWindow(t *testing.T) {
	key := hookKey{pluginID: "p", stage: "smtp.inbound@1"}

	t.Run("below 90 percent never trips", func(t *testing.T) {
		clk := newHookTestClock()
		g := newHookGuard(clk.Now)
		for i := 0; i < 100; i++ {
			// 80% terminal.
			if g.record(key, i%5 != 0) {
				t.Fatalf("tripped at call %d with an 80%% terminal rate", i)
			}
			clk.Advance(100 * time.Millisecond)
		}
	})

	t.Run("fewer than 20 terminal decisions never trips", func(t *testing.T) {
		clk := newHookTestClock()
		g := newHookGuard(clk.Now)
		for i := 0; i < rateMinTerminal-1; i++ {
			if g.record(key, true) {
				t.Fatal("tripped below the minimum terminal count")
			}
		}
	})

	t.Run("old decisions slide out of the window", func(t *testing.T) {
		clk := newHookTestClock()
		g := newHookGuard(clk.Now)
		for i := 0; i < rateMinTerminal-1; i++ {
			g.record(key, true)
		}
		clk.Advance(rateWindow + time.Second)
		if g.record(key, true) {
			t.Fatal("decisions older than the window must not count")
		}
	})

	t.Run("stages and plugins are independent", func(t *testing.T) {
		clk := newHookTestClock()
		g := newHookGuard(clk.Now)
		for i := 0; i < rateMinTerminal; i++ {
			g.record(key, true)
		}
		if bypassed, _ := g.checkBypass(key); !bypassed {
			t.Fatal("expected key to be bypassed")
		}
		if bypassed, _ := g.checkBypass(hookKey{pluginID: "p", stage: "auth.before_login@1"}); bypassed {
			t.Fatal("other stage must not be bypassed")
		}
		if bypassed, _ := g.checkBypass(hookKey{pluginID: "q", stage: "smtp.inbound@1"}); bypassed {
			t.Fatal("other plugin must not be bypassed")
		}
	})
}

// --- failure accounting ---------------------------------------------------

func TestPipelineBudgetExhaustionIsNotChargedToHealthyPlugins(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "slow",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 1000, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "healthy",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 20, TimeoutMS: 100, FailPolicy: "fail-open", Enabled: true},
		},
	})
	healthyCalled := false
	m.SetHookInvoker(func(ctx context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		if rt.spec.PluginID == "slow" {
			<-ctx.Done()
			return plugingo.HookResponse{}, ctx.Err()
		}
		healthyCalled = true
		return plugingo.HookResponse{Action: "allow"}, nil
	})

	// The caller's budget ends while "slow" is running.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	resp := m.ExecuteHookPipeline(ctx, "smtp.inbound@1", plugingo.HookRequest{})
	if resp.Action != "allow" {
		t.Fatalf("fail-open pipeline must allow, got %+v", resp)
	}
	if len(resp.DegradedPlugins) != 0 {
		t.Fatalf("budget exhaustion must not mark anyone degraded, got %v", resp.DegradedPlugins)
	}
	if healthyCalled {
		t.Fatal("healthy plugin must be skipped, not run with an expired budget")
	}
}

func TestPipelineBudgetExhaustionStillFailsClosedForCriticalHooks(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "slow",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 1000, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "guard",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 20, TimeoutMS: 100, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})
	m.SetHookInvoker(func(ctx context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		<-ctx.Done()
		return plugingo.HookResponse{}, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	resp := m.ExecuteHookPipeline(ctx, "smtp.inbound@1", plugingo.HookRequest{})
	if resp.Action != "defer" {
		t.Fatalf("unevaluated fail-closed hook must defer, got %+v", resp)
	}
}

func newLiteralRuntime(id string, cb StatusChangeCallback, clk *hookTestClock) *PluginRuntime {
	rt := &PluginRuntime{
		spec:           PluginSpec{PluginID: id},
		status:         StatusRunning,
		logger:         quietLogger(),
		onStatusChange: cb,
		callTimeout:    defaultCallTimeout,
	}
	if clk != nil {
		rt.now = clk.Now
	}
	return rt
}

func callScope(rt *PluginRuntime, scope string) error {
	ctx, cancel := context.WithTimeout(WithFailureScope(context.Background(), scope), 20*time.Millisecond)
	defer cancel()
	_, err := rt.Call(ctx, "on_hook", nil, 20*time.Millisecond)
	return err
}

func TestPoisonHookOnlyBacksOffThatHook(t *testing.T) {
	clk := newHookTestClock()
	var statuses []string
	rt := newLiteralRuntime("p", func(_, status, _ string) { statuses = append(statuses, status) }, clk)

	poison := errors.New("poison input trap")
	for i := 0; i < defaultDegradeThreshold+3; i++ {
		rt.recordFailure("hook:smtp.inbound@1", poison)
		clk.Advance(2 * time.Minute) // let per-scope backoff elapse between attempts
	}
	rt.recordFailure("hook:smtp.inbound@1", poison)

	if err := callScope(rt, "hook:smtp.inbound@1"); !errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("poisoned hook must be in backoff, got %v", err)
	}
	if err := callScope(rt, "hook:message.before_store@1"); errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("a different hook must not be in backoff, got %v", err)
	}
	if err := callScope(rt, ""); errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("unscoped calls (routes, ticks) must not be in backoff, got %v", err)
	}
	if st := rt.Status(); st.Status != StatusRunning || st.ConsecutiveFailures != 0 {
		t.Fatalf("one poisoned hook must not degrade the plugin: %+v", st)
	}
	if rt.IsInBackoff() {
		t.Fatal("plugin-level backoff must not be set by a single hook scope")
	}
	if len(statuses) != 0 {
		t.Fatalf("no status transitions expected, got %v", statuses)
	}
}

func TestPluginEscalatesWhenSeveralHooksFailPersistently(t *testing.T) {
	clk := newHookTestClock()
	var statuses []string
	rt := newLiteralRuntime("p", func(_, status, _ string) { statuses = append(statuses, status) }, clk)
	boom := errors.New("wasm trap")

	for i := 0; i < scopeFailureThreshold; i++ {
		rt.recordFailure("hook:a", boom)
	}
	if st := rt.Status().Status; st != StatusRunning {
		t.Fatalf("one failing scope must not degrade the plugin, status=%s", st)
	}
	for i := 0; i < scopeFailureThreshold; i++ {
		rt.recordFailure("hook:b", boom)
	}
	if st := rt.Status().Status; st != StatusDegraded {
		t.Fatalf("two persistently failing scopes must degrade the plugin, status=%s", st)
	}
	if err := callScope(rt, "hook:c"); !errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("a degraded plugin backs off every hook, got %v", err)
	}

	// Continued failures eventually trip crash-loop protection.
	for i := 0; i < crashLoopDisableThreshold+1; i++ {
		clk.Advance(2 * time.Minute)
		rt.recordFailure("hook:a", boom)
	}
	if st := rt.Status().Status; st != StatusDisabledCrashLoop {
		t.Fatalf("persistent multi-hook failure must crash-loop disable, status=%s", st)
	}
	if len(statuses) < 2 || statuses[0] != StatusDegraded || statuses[len(statuses)-1] != StatusDisabledCrashLoop {
		t.Fatalf("unexpected status transitions: %v", statuses)
	}
}

func TestScopedSuccessResetsOnlyThatScope(t *testing.T) {
	clk := newHookTestClock()
	rt := newLiteralRuntime("p", nil, clk)
	boom := errors.New("trap")
	rt.recordFailure("hook:a", boom)
	rt.recordFailure("hook:b", boom)
	rt.recordSuccess("hook:a")
	rt.mu.Lock()
	_, aOK := rt.scopes["hook:a"]
	_, bOK := rt.scopes["hook:b"]
	rt.mu.Unlock()
	if aOK || !bOK {
		t.Fatalf("success must clear only its own scope (a=%v b=%v)", aOK, bOK)
	}

	// Recovery of a degraded plugin: failing scopes recover one by one.
	for i := 0; i < scopeFailureThreshold; i++ {
		rt.recordFailure("hook:a", boom)
		rt.recordFailure("hook:b", boom)
	}
	if rt.Status().Status != StatusDegraded {
		t.Fatal("expected degraded plugin")
	}
	rt.recordSuccess("hook:a")
	// Only hook:b still fails: that is a single poisoned hook, not a sick plugin.
	if st := rt.Status().Status; st != StatusRunning {
		t.Fatalf("plugin must recover once fewer than two scopes fail persistently, status=%s", st)
	}
	if err := callScope(rt, "hook:b"); !errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("the poisoned hook keeps its own backoff, got %v", err)
	}
}

func TestUnscopedFailuresKeepPluginLevelAccounting(t *testing.T) {
	rt := newLiteralRuntime("p", nil, nil)
	for i := 0; i < defaultDegradeThreshold; i++ {
		rt.recordFailure("", errors.New("route trap"))
	}
	if st := rt.Status(); st.Status != StatusDegraded || st.ConsecutiveFailures != defaultDegradeThreshold {
		t.Fatalf("plugin-level accounting changed: %+v", st)
	}
}

// --- safe-mode notification on crash loop --------------------------------

type recordingSafeModeReporter struct {
	mu     sync.Mutex
	stages []string
	reason []json.RawMessage
}

func (r *recordingSafeModeReporter) ReportHookStageSafeMode(_ context.Context, stage string, reason json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stages = append(r.stages, stage)
	r.reason = append(r.reason, reason)
	return nil
}

func TestCrashLoopDisableNotifiesSafeModeForCriticalStages(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	reporter := &recordingSafeModeReporter{}
	m.SetSafeModeReporter(reporter)

	registerTestRuntime(t, m, PluginSpec{
		PluginID: "guardian",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "cosmetic",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.message.render_meta@1", FailPolicy: "fail-open", Enabled: true},
		},
	})

	for _, id := range []string{"guardian", "cosmetic"} {
		rt, _ := m.Get(id)
		rt.onStatusChange = m.runtimeStatusCallback
		// Drive plugin-level accounting until the crash-loop disable.
		for i := 0; i < defaultDegradeThreshold+crashLoopDisableThreshold; i++ {
			rt.recordFailure("", errors.New("instance crash"))
		}
		if st := rt.Status().Status; st != StatusDisabledCrashLoop {
			t.Fatalf("%s: status=%s, want disabled_crashloop", id, st)
		}
	}
	m.WaitSafeModeReports()

	reporter.mu.Lock()
	defer reporter.mu.Unlock()
	if len(reporter.stages) != 1 || reporter.stages[0] != "smtp.inbound@1" {
		t.Fatalf("safe mode must be requested exactly for the guardian's fail-closed stage, got %v", reporter.stages)
	}
	if !strings.Contains(string(reporter.reason[0]), `"plugin_id":"guardian"`) || !strings.Contains(string(reporter.reason[0]), `"cause":"crash_loop"`) {
		t.Fatalf("unexpected safe-mode reason: %s", reporter.reason[0])
	}
}

func TestCrashLoopWithoutReporterOnlyLogs(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "guardian",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})
	rt, _ := m.Get("guardian")
	rt.onStatusChange = m.runtimeStatusCallback
	for i := 0; i < defaultDegradeThreshold+crashLoopDisableThreshold; i++ {
		rt.recordFailure("", errors.New("instance crash"))
	}
	m.WaitSafeModeReports() // must not hang or panic
}

// --- fail_closed in the host response ------------------------------------

func TestInternalHookResponseCarriesFailClosed(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "guardian",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", FailPolicy: "fail-open", Enabled: true},
			{Approved: true, Stage: "message.before_store@1", FailPolicy: "fail-closed", SecurityCritical: false, Enabled: true},
		},
	})
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		return plugingo.HookResponse{Action: "allow"}, nil
	})
	secret := []byte("s3cret")
	srv := NewServer(m, ServerConfig{InternalSecret: secret, Logger: quietLogger()})

	post := func(stage string) map[string]any {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/hooks/"+stage, strings.NewReader(`{}`))
		req.Header.Set("X-Internal-Secret", string(secret))
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d body=%s", stage, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	cases := []struct {
		stage string
		want  bool
	}{
		{"smtp.inbound@1", true},
		{"auth.before_login@1", false},
		{"message.before_store@1", false}, // fail-closed policy without security_critical does not count
		{"smtp.submission@1", false},
	}
	for _, tc := range cases {
		out := post(tc.stage)
		got, present := out["fail_closed"]
		if !present {
			t.Fatalf("%s: fail_closed must always be present (explicit false included): %v", tc.stage, out)
		}
		if got != tc.want {
			t.Fatalf("%s: fail_closed=%v, want %v", tc.stage, got, tc.want)
		}
	}
}

// --- safe mode / recovery mode semantics ---------------------------------

func TestSafeModeSemanticsPerStageFamily(t *testing.T) {
	stages := map[string]string{
		"smtp.inbound@1":             "defer",
		"smtp.submission@1":          "defer",
		"message.before_store@1":     "defer",
		"auth.before_login@1":        "allow",
		"auth.after_login@1":         "allow",
		"console.before_login@1":     "allow",
		"login.challenge@1":          "allow",
		"mail.compose.before_send@1": "allow",
	}
	checker := &stubSafeModeChecker{stages: map[string]string{}}
	for stage := range stages {
		checker.stages[stage] = "operator safe-mode"
	}
	m := NewHostManager(quietLogger(), nil)
	m.SetSafeModeChecker(checker)
	invoked := false
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		invoked = true
		return plugingo.HookResponse{Action: "reject"}, nil
	})
	for stage, want := range stages {
		registerTestRuntime(t, m, PluginSpec{
			PluginID:      "p-" + stage,
			ApprovedHooks: []ApprovedHookSpec{{Approved: true, Stage: stage, SecurityCritical: true, Enabled: true}},
		})
		resp := m.ExecuteHookPipeline(context.Background(), stage, plugingo.HookRequest{})
		if resp.Action != want {
			t.Fatalf("%s: safe mode action=%q, want %q", stage, resp.Action, want)
		}
		if want == "defer" && !strings.HasPrefix(resp.Reason, "451 ") {
			t.Fatalf("%s: safe mode defer must be an SMTP 451 reason, got %q", stage, resp.Reason)
		}
	}
	if invoked {
		t.Fatal("no plugin may run while a stage is in safe mode")
	}
}

func TestRecoveryModeBypassesOnlyAuthConsoleLoginStages(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	m.SetRecoveryModeChecker(&stubRecoveryChecker{active: true, reason: "maintenance"})
	var invoked []string
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, req plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		invoked = append(invoked, req.Stage)
		return plugingo.HookResponse{Action: "allow"}, nil
	})
	for _, stage := range []string{"auth.before_login@1", "console.before_login@1", "login.challenge@1", "smtp.inbound@1"} {
		registerTestRuntime(t, m, PluginSpec{
			PluginID:      "p-" + stage,
			ApprovedHooks: []ApprovedHookSpec{{Approved: true, Stage: stage, SecurityCritical: true, Enabled: true}},
		})
		resp := m.ExecuteHookPipeline(context.Background(), stage, plugingo.HookRequest{})
		if resp.Action != "allow" {
			t.Fatalf("%s: action=%q", stage, resp.Action)
		}
	}
	if len(invoked) != 1 || invoked[0] != "smtp.inbound@1" {
		t.Fatalf("recovery mode must skip auth/console/login hooks only, invoked=%v", invoked)
	}
}
