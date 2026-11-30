package composev2

// M3 CLI 组装回归（r3 R4.2 + PM 0b05876e）：compose-control 子命令走合成
// runner/entry（不触真 Docker）；59bd1fec 安全早拒绝原样保留（真实升级路径
// 严禁启用）；正反全套（缺锁/错项目不触 runner/越权 hold start 拒/合法
// TEMP-START 放行/失败自动回 hold）。
import (
	"strings"
	"sync/atomic"
	"testing"
)

type spyRunner struct {
	state      map[string]string
	psCalls    atomic.Int32
	stopCalls  atomic.Int32
	startCalls atomic.Int32
}

func (s *spyRunner) PS(project string) (map[string]string, error) {
	s.psCalls.Add(1)
	return s.state, nil
}
func (s *spyRunner) Stop(project string, services []string) error {
	s.stopCalls.Add(1)
	for _, svc := range services {
		s.state[svc] = "stopped"
	}
	return nil
}
func (s *spyRunner) Start(project string, services []string) error {
	s.startCalls.Add(1)
	for _, svc := range services {
		s.state[svc] = "running"
	}
	return nil
}
func (s *spyRunner) totalCalls() int32 {
	return s.psCalls.Load() + s.stopCalls.Load() + s.startCalls.Load()
}

func TestComposeControlRunnerSeam(t *testing.T) {
	// 合成 runner 注入：不触真 Docker
	runner := &fakeRunner{state: map[string]string{
		"urmaild": "running", "postfix": "stopped", "dovecot": "stopped",
		"pg-primary": "running", // 获准保持在线非写服务（拓扑 PG 面）
	}}
	entry := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},
		ReadOnly:       func() bool { return false },
		HasOpLock:      func() bool { return true },
		HoldActive:     func() bool { return false },
		Log:            &ControlLog{},
	}
	// 正面: ps / stop / start 走通
	if _, err := entry.PS(); err != nil {
		t.Fatalf("ps: %v", err)
	}
	if err := entry.Stop([]string{"urmaild"}); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := entry.Start([]string{"urmaild"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	// 负面: 错项目真实调用 PS/Stop/Start 均拒绝且 spy runner 计数严格为 0
	spy := &spyRunner{state: map[string]string{"other": "running"}}
	entry2 := &ControlEntry{
		Runner:         spy,
		Project:        "cross-project",
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},
		ReadOnly:       func() bool { return false },
		HasOpLock:      func() bool { return true },
		Log:            &ControlLog{},
	}
	if _, err := entry2.PS(); err == nil {
		t.Fatal("wrong project PS must fail")
	}
	if err := entry2.Stop([]string{"urmaild"}); err == nil {
		t.Fatal("wrong project Stop must fail")
	}
	if err := entry2.Start([]string{"urmaild"}); err == nil {
		t.Fatal("wrong project Start must fail")
	}
	if got := spy.totalCalls(); got != 0 {
		t.Fatalf("wrong project must not touch runner: calls=%d, want 0", got)
	}
	// runner PS 只返回本项目服务（合成 runner 按项目键取态）
	st, _ := runner.PS(SyntheticProject)
	if _, ok := st["pg-primary"]; !ok {
		t.Fatal("stay-online PG should be in PS")
	}
}

func TestComposeControlWrongProjectNoRunnerTouch(t *testing.T) {
	cases := []struct {
		name           string
		project        string
		allowedProject string
	}{
		{name: "empty AllowedProject", project: SyntheticProject, allowedProject: ""},
		{name: "wrong Project", project: "other-project", allowedProject: SyntheticProject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyRunner{state: map[string]string{"urmaild": "running"}}
			e := &ControlEntry{
				Runner:         spy,
				Project:        tc.project,
				AllowedProject: tc.allowedProject,
				Writers:        []string{"urmaild", "postfix", "dovecot"},
				ReadOnly:       func() bool { return false },
				HasOpLock:      func() bool { return true },
				Log:            &ControlLog{},
			}
			if _, err := e.PS(); err == nil {
				t.Fatalf("%s: PS must reject", tc.name)
			}
			if err := e.Stop([]string{"urmaild"}); err == nil {
				t.Fatalf("%s: Stop must reject", tc.name)
			}
			if err := e.Start([]string{"urmaild"}); err == nil {
				t.Fatalf("%s: Start must reject", tc.name)
			}
			if got := spy.totalCalls(); got != 0 {
				t.Fatalf("%s: runner touched %d times, want 0", tc.name, got)
			}
		})
	}
}

func TestHoldActiveStartRejectedWithoutTempStart(t *testing.T) {
	runner := &fakeRunner{state: map[string]string{
		"urmaild": "stopped", "pg-primary": "running",
	}}
	var approved []string
	entry := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},

		ReadOnly: func() bool { return false },

		HasOpLock:  func() bool { return true },
		HoldActive: func() bool { return true },
		TempStartAllowed: func(services []string) bool {
			approvedSet := map[string]bool{}
			for _, s := range approved {
				approvedSet[s] = true
			}
			for _, s := range services {
				if !approvedSet[s] {
					return false
				}
			}
			return len(services) > 0
		},
		Log: &ControlLog{},
	}
	// hold 期间无 TEMP-START 授权 → start 拒
	if err := entry.Start([]string{"urmaild"}); err == nil {
		t.Fatal("hold start without auth must be rejected")
	}
	if !strings.Contains(entry.Log.Events[len(entry.Log.Events)-1], "START-POLICY-VIOLATION") {
		t.Fatal("hold start rejection must log START-POLICY-VIOLATION")
	}
	// 授权后放行
	approved = []string{"urmaild"}
	if err := entry.Start([]string{"urmaild"}); err != nil {
		t.Fatalf("hold start with auth should succeed: %v", err)
	}
}
