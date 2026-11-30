package composev2

// Synthetic control-entry and reconcile tests: whitelist boundary, lock
// credential, read-only mode, and the hold reconciliation that force-stops
// unauthorized running services while recording enforcement events.

import (
	"errors"
	"strings"
	"testing"
)

type fakeRunner struct {
	state map[string]string // service -> running/stopped
}

func (f *fakeRunner) PS(project string) (map[string]string, error) { return f.state, nil }
func (f *fakeRunner) Stop(project string, services []string) error {
	for _, s := range services {
		f.state[s] = "stopped"
	}
	return nil
}
func (f *fakeRunner) Start(project string, services []string) error {
	for _, s := range services {
		f.state[s] = "running"
	}
	return nil
}

func newTestEntry(runner *fakeRunner, readOnly, hasLock bool) *ControlEntry {
	return &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},
		ReadOnly:       func() bool { return readOnly },
		HasOpLock:      func() bool { return hasLock },
		Log:            &ControlLog{},
	}
}

func TestControlEntryBoundaries(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{
		"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped", "rogue": "running",
	}}

	// missing op lock: everything write-shaped is rejected
	e := newTestEntry(runner, false, false)
	if err := e.Stop([]string{"urmaild"}); !errors.Is(err, ErrNoOpLock) {
		t.Fatalf("stop without lock = %v, want ErrNoOpLock", err)
	}

	// read-only mode: stop/start rejected, ps allowed
	e = newTestEntry(runner, true, true)
	if err := e.Stop([]string{"urmaild"}); !errors.Is(err, ErrNotReadOnlyAllowed) {
		t.Fatalf("stop in read-only = %v, want ErrNotReadOnlyAllowed", err)
	}
	if err := e.Start([]string{"urmaild"}); !errors.Is(err, ErrNotReadOnlyAllowed) {
		t.Fatalf("start in read-only = %v, want ErrNotReadOnlyAllowed", err)
	}
	if _, err := e.PS(); err != nil {
		t.Fatalf("ps in read-only must work: %v", err)
	}

	// whitelist: unknown service rejected even with lock and read-write mode
	e = newTestEntry(runner, false, true)
	if err := e.Start([]string{"rogue"}); !errors.Is(err, ErrUnknownService) {
		t.Fatalf("start rogue = %v, want ErrUnknownService", err)
	}
	if runner.state["rogue"] != "running" {
		t.Fatal("rogue must stay untouched by rejected calls")
	}

	// whitelisted start with lock works
	if err := e.Start([]string{"urmaild"}); err != nil {
		t.Fatalf("whitelisted start: %v", err)
	}
	if runner.state["urmaild"] != "running" {
		t.Fatalf("urmaild = %s, want running", runner.state["urmaild"])
	}
}

func TestHoldReconcileEnforcesUnauthorizedRunners(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{
		"urmaild":  "running", // 配置写者：hold-stop
		"postgres": "running", // 获准保持在线的非写服务（拓扑依赖面）：绝不停
		"rogue":    "running", // 未知/越权：保守留证（不盲停）
	}}
	e := newTestEntry(runner, false, true)
	res, err := HoldReconcile(e, runner, SyntheticProject,
		[]string{"urmaild", "postfix", "dovecot"}, // 写者清单
		[]string{"postgres"},                      // 获准保持在线（冻结拓扑 PG 面）
		nil)                                       // 本轮无 TEMP-START 获准集
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if runner.state["urmaild"] != "stopped" {
		t.Fatalf("configured running writer not held: %s", runner.state["urmaild"])
	}
	if runner.state["postgres"] != "running" {
		t.Fatalf("approved stay-online non-write service must stay running (PM 84335817): %s", runner.state["postgres"])
	}
	if runner.state["rogue"] != "running" {
		t.Fatalf("unknown service must NOT be blindly stopped (conservative): %s", runner.state["rogue"])
	}
	if len(res.HeldWriters) != 1 || res.HeldWriters[0] != "urmaild" {
		t.Fatalf("HeldWriters = %v, want [urmaild]", res.HeldWriters)
	}
	if len(res.KeptOnline) != 1 || res.KeptOnline[0] != "postgres" {
		t.Fatalf("KeptOnline = %v, want [postgres]", res.KeptOnline)
	}
	if len(res.BlockedUnknwn) != 1 || res.BlockedUnknwn[0] != "rogue" {
		t.Fatalf("BlockedUnknwn = %v, want [rogue]", res.BlockedUnknwn)
	}
	found := false
	for _, ev := range e.Log.Events {
		if strings.Contains(ev, "BLOCKED-UNKNOWN") && strings.Contains(ev, "rogue") {
			found = true
		}
	}
	if !found {
		t.Fatal("BLOCKED-UNKNOWN evidence missing from control log")
	}
}

func TestHoldReconcileTempStartApprovedAndEntryPSAuth(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{
		"urmaild":  "running", // TEMP-START 获准写者：不被 hold 误停
		"postfix":  "running", // 未获准写者：经 e.Stop 停
		"postgres": "running", // 非写服务：保留
		"rogue":    "running", // 未知服务：记 BlockedUnknwn
	}}
	e := newTestEntry(runner, false, true)
	res, err := HoldReconcile(e, runner, SyntheticProject,
		[]string{"urmaild", "postfix", "dovecot"},
		[]string{"postgres"},
		[]string{"urmaild"},
	)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if runner.state["urmaild"] != "running" {
		t.Fatalf("TEMP-START approved writer must stay running, got %s", runner.state["urmaild"])
	}
	if runner.state["postfix"] != "stopped" {
		t.Fatalf("unapproved writer must be stopped via e.Stop, got %s", runner.state["postfix"])
	}
	if runner.state["postgres"] != "running" {
		t.Fatalf("stay-online service must stay running, got %s", runner.state["postgres"])
	}
	if runner.state["rogue"] != "running" {
		t.Fatalf("unknown service must not be blindly stopped, got %s", runner.state["rogue"])
	}
	if len(res.TempApproved) != 1 || res.TempApproved[0] != "urmaild" {
		t.Fatalf("TempApproved = %v, want [urmaild]", res.TempApproved)
	}
	if len(res.HeldWriters) != 1 || res.HeldWriters[0] != "postfix" {
		t.Fatalf("HeldWriters = %v, want [postfix]", res.HeldWriters)
	}
	if len(res.KeptOnline) != 1 || res.KeptOnline[0] != "postgres" {
		t.Fatalf("KeptOnline = %v, want [postgres]", res.KeptOnline)
	}
	if len(res.BlockedUnknwn) != 1 || res.BlockedUnknwn[0] != "rogue" {
		t.Fatalf("BlockedUnknwn = %v, want [rogue]", res.BlockedUnknwn)
	}

	// Verify HoldReconcile authenticates PS via e.PS() (no lock -> rejected before runner).
	spy := &spyRunner{state: map[string]string{"urmaild": "running"}}
	noLockEntry := &ControlEntry{
		Runner:         spy,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},
		HasOpLock:      func() bool { return false },
		Log:            &ControlLog{},
	}
	if _, err := HoldReconcile(noLockEntry, spy, SyntheticProject, []string{"urmaild"}, nil, nil); !errors.Is(err, ErrNoOpLock) {
		t.Fatalf("HoldReconcile without op lock = %v, want ErrNoOpLock", err)
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("HoldReconcile without op lock touched runner %d times", spy.totalCalls())
	}
}

func TestControlEntryAllowedProjectRejectBeforeRunner(t *testing.T) {
	for _, tc := range []struct {
		name           string
		project        string
		allowedProject string
	}{
		{name: "empty AllowedProject", project: SyntheticProject, allowedProject: ""},
		{name: "mismatch Project", project: "wrong", allowedProject: SyntheticProject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyRunner{state: map[string]string{"urmaild": "stopped"}}
			e := &ControlEntry{
				Runner:         spy,
				Project:        tc.project,
				AllowedProject: tc.allowedProject,
				Writers:        []string{"urmaild"},
				ReadOnly:       func() bool { return false },
				HasOpLock:      func() bool { return true },
				Log:            &ControlLog{},
			}
			if _, err := e.PS(); err == nil {
				t.Fatal("PS must fail")
			}
			if err := e.Stop([]string{"urmaild"}); err == nil {
				t.Fatal("Stop must fail")
			}
			if err := e.Start([]string{"urmaild"}); err == nil {
				t.Fatal("Start must fail")
			}
			if spy.totalCalls() != 0 {
				t.Fatalf("runner touched %d times, want 0", spy.totalCalls())
			}
		})
	}
}
