package composev2

// ControlEntry fail-closed + per-round TEMP-START tests (PM 84335817):
// nil HasOpLock → all verbs rejected; hold-active Start requires per-round
// TEMP-START authorization (same lock does NOT substitute); stay-online
// non-write services are never stopped by HoldReconcile.
import (
	"strings"
	"testing"
)

func TestControlEntryNilHasOpLockFailClosed(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{"urmaild": "running"}}
	e := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},

		ReadOnly: nil,

		HasOpLock: nil, // nil = no credential possible → fail-closed
		Log:       &ControlLog{},
	}
	if _, err := e.PS(); err == nil {
		t.Fatal("nil HasOpLock PS must be rejected")
	}
	if err := e.Stop([]string{"urmaild"}); err == nil {
		t.Fatal("nil HasOpLock Stop must be rejected")
	}
	if err := e.Start([]string{"urmaild"}); err == nil {
		t.Fatal("nil HasOpLock Start must be rejected")
	}
	if !strings.Contains(e.Log.Events[len(e.Log.Events)-1], "REJECTED") {
		t.Fatal("nil HasOpLock rejections must be logged")
	}
}

func TestControlEntryHoldActivePerRoundTempStart(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{
		"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped",
	}}
	var roundApproved []string
	e := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},

		ReadOnly: func() bool { return false },

		HasOpLock:  func() bool { return true },
		HoldActive: func() bool { return true },
		TempStartAllowed: func(services []string) bool {
			approved := map[string]bool{}
			for _, s := range roundApproved {
				approved[strings.TrimSpace(s)] = true
			}
			if len(services) == 0 {
				return false
			}
			for _, s := range services {
				if !approved[s] {
					return false
				}
			}
			return true
		},
		Log: &ControlLog{},
	}
	// hold 期间：同锁但无 TEMP-START 授权 → start 拒（同锁不替代每轮授权）
	if err := e.Start([]string{"urmaild"}); err == nil {
		t.Fatal("hold active start without TEMP-START auth must be rejected")
	}
	if !strings.Contains(e.Log.Events[len(e.Log.Events)-1], "START-POLICY-VIOLATION") {
		t.Fatal("hold active start rejection must log START-POLICY-VIOLATION")
	}
	// 授予本轮 TEMP-START 后 → start 放行
	roundApproved = []string{"urmaild"}
	if err := e.Start([]string{"urmaild"}); err != nil {
		t.Fatalf("hold active start with TEMP-START auth should succeed: %v", err)
	}
	// 同轮内启动未授权服务 → 拒
	if err := e.Start([]string{"postfix"}); err == nil {
		t.Fatal("hold active start of unauthorized service must be rejected")
	}
}

func TestControlEntryPSAllowedInReadOnly(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{"urmaild": "running"}}
	e := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},

		ReadOnly: func() bool { return true },

		HasOpLock: func() bool { return true },
		Log:       &ControlLog{},
	}
	if _, err := e.PS(); err != nil {
		t.Fatalf("PS in read-only should be allowed: %v", err)
	}
	if err := e.Stop([]string{"urmaild"}); err == nil {
		t.Fatal("Stop in read-only must be rejected")
	}
	if err := e.Start([]string{"urmaild"}); err == nil {
		t.Fatal("Start in read-only must be rejected")
	}
}
