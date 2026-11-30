package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/bushixiucai/urmail/internal/composev2"
)

type spyCLIComposeRunner struct {
	state      map[string]string
	psCalls    atomic.Int32
	stopCalls  atomic.Int32
	startCalls atomic.Int32
}

func (s *spyCLIComposeRunner) PS(string) (map[string]string, error) {
	s.psCalls.Add(1)
	cp := make(map[string]string, len(s.state))
	for k, v := range s.state {
		cp[k] = v
	}
	return cp, nil
}

func (s *spyCLIComposeRunner) Stop(_ string, services []string) error {
	s.stopCalls.Add(1)
	for _, svc := range services {
		s.state[svc] = "stopped"
	}
	return nil
}

func (s *spyCLIComposeRunner) Start(_ string, services []string) error {
	s.startCalls.Add(1)
	for _, svc := range services {
		s.state[svc] = "running"
	}
	return nil
}

func (s *spyCLIComposeRunner) totalCalls() int32 {
	return s.psCalls.Load() + s.stopCalls.Load() + s.startCalls.Load()
}

func setComposeControlRunnerForTest(t *testing.T, r composev2.Runner) {
	t.Helper()
	prev := activeComposeControlRunner
	activeComposeControlRunner = r
	t.Cleanup(func() { activeComposeControlRunner = prev })
}

func TestComposeControlCLIPSStopStartPositive(t *testing.T) {
	spy := &spyCLIComposeRunner{
		state: map[string]string{"urmaild": "running", "postfix": "stopped", "dovecot": "stopped"},
	}
	setComposeControlRunnerForTest(t, spy)

	ctx := context.Background()
	// Synthetic-injection gate open (tests only): the three verbs below use
	// caller-asserted credentials. Evidence mode (default) refuses them.
	if err := runUpgrade(ctx, []string{"compose-control", "--verb", "ps", "--lock-held", "--json", "--allow-synthetic-injections"}); err != nil {
		t.Fatalf("compose-control ps failed: %v", err)
	}
	if err := runUpgrade(ctx, []string{"compose-control", "--verb", "stop", "--services", "urmaild", "--lock-held", "--allow-synthetic-injections"}); err != nil {
		t.Fatalf("compose-control stop failed: %v", err)
	}
	if spy.state["urmaild"] != "stopped" {
		t.Fatalf("urmaild state=%s, want stopped", spy.state["urmaild"])
	}
	if err := runUpgrade(ctx, []string{"compose-control", "--verb", "start", "--services", "urmaild", "--lock-held", "--allow-synthetic-injections"}); err != nil {
		t.Fatalf("compose-control start failed: %v", err)
	}
	if spy.state["urmaild"] != "running" {
		t.Fatalf("urmaild state=%s, want running", spy.state["urmaild"])
	}
	if spy.psCalls.Load() != 1 || spy.stopCalls.Load() != 1 || spy.startCalls.Load() != 1 {
		t.Fatalf("unexpected runner calls: ps=%d stop=%d start=%d", spy.psCalls.Load(), spy.stopCalls.Load(), spy.startCalls.Load())
	}
}

func TestComposeControlCLIForbiddenVerbsRejected(t *testing.T) {
	for _, verb := range []string{"exec", "logs", "rm", "restart", ""} {
		t.Run("verb_"+verb, func(t *testing.T) {
			spy := &spyCLIComposeRunner{state: map[string]string{"urmaild": "running"}}
			res, err := executeComposeControl(composeControlOptions{
				Project:        composev2.SyntheticProject,
				AllowedProject: composev2.SyntheticProject,
				Verb:           verb,
				Services:       []string{"urmaild"},
				LockHeld:       true,
			}, spy)
			if !errors.Is(err, composev2.ErrUnsupportedVerb) {
				t.Fatalf("verb=%q err=%v, want ErrUnsupportedVerb", verb, err)
			}
			if spy.totalCalls() != 0 {
				t.Fatalf("forbidden verb %q touched runner %d times", verb, spy.totalCalls())
			}
			if len(res.Log) == 0 {
				t.Fatalf("forbidden verb %q must be recorded in control log", verb)
			}
		})
	}
}

func TestComposeControlCLIOutOfWhitelistServiceRejected(t *testing.T) {
	spy := &spyCLIComposeRunner{state: map[string]string{"rogue": "running", "postgres": "running"}}
	for _, svc := range []string{"rogue", "postgres"} {
		res, err := executeComposeControl(composeControlOptions{
			Project:        composev2.SyntheticProject,
			AllowedProject: composev2.SyntheticProject,
			Verb:           "stop",
			Services:       []string{svc},
			LockHeld:       true,
		}, spy)
		if !errors.Is(err, composev2.ErrUnknownService) {
			t.Fatalf("service=%q err=%v, want ErrUnknownService", svc, err)
		}
		if len(res.Log) == 0 {
			t.Fatalf("out-of-whitelist rejection for %q must be logged", svc)
		}
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("out-of-whitelist service touched runner %d times", spy.totalCalls())
	}
}

func TestComposeControlCLINoLockRejected(t *testing.T) {
	spy := &spyCLIComposeRunner{state: map[string]string{"urmaild": "running"}}
	for _, verb := range []string{"ps", "stop", "start"} {
		err := func() error {
			_, e := executeComposeControl(composeControlOptions{
				Project:        composev2.SyntheticProject,
				AllowedProject: composev2.SyntheticProject,
				Verb:           verb,
				Services:       []string{"urmaild"},
				LockHeld:       false,
			}, spy)
			return e
		}()
		if !errors.Is(err, composev2.ErrNoOpLock) {
			t.Fatalf("verb=%s without lock err=%v, want ErrNoOpLock", verb, err)
		}
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("no-lock call touched runner %d times", spy.totalCalls())
	}
}

func TestComposeControlCLIWrongProjectRejectedBeforeRunner(t *testing.T) {
	spy := &spyCLIComposeRunner{state: map[string]string{"urmaild": "running"}}
	for _, tc := range []struct {
		name           string
		project        string
		allowedProject string
	}{
		{name: "wrong_project", project: "other-project", allowedProject: composev2.SyntheticProject},
		{name: "empty_allowed_project", project: composev2.SyntheticProject, allowedProject: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verb := range []string{"ps", "stop", "start"} {
				_, err := executeComposeControl(composeControlOptions{
					Project:        tc.project,
					AllowedProject: tc.allowedProject,
					Verb:           verb,
					Services:       []string{"urmaild"},
					LockHeld:       true,
				}, spy)
				if err == nil {
					t.Fatalf("%s verb=%s must be rejected", tc.name, verb)
				}
			}
		})
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("wrong project touched runner %d times", spy.totalCalls())
	}
}

func TestComposeControlCLIReadOnlyMode(t *testing.T) {
	spy := &spyCLIComposeRunner{state: map[string]string{"urmaild": "running"}}
	res, err := executeComposeControl(composeControlOptions{
		Project:        composev2.SyntheticProject,
		AllowedProject: composev2.SyntheticProject,
		Verb:           "ps",
		LockHeld:       true,
		ReadOnly:       true,
	}, spy)
	if err != nil {
		t.Fatalf("ps in read-only mode failed: %v", err)
	}
	if res.States["urmaild"] != "running" {
		t.Fatalf("unexpected ps state: %+v", res.States)
	}
	for _, verb := range []string{"start", "stop"} {
		_, err := executeComposeControl(composeControlOptions{
			Project:        composev2.SyntheticProject,
			AllowedProject: composev2.SyntheticProject,
			Verb:           verb,
			Services:       []string{"urmaild"},
			LockHeld:       true,
			ReadOnly:       true,
		}, spy)
		if !errors.Is(err, composev2.ErrNotReadOnlyAllowed) {
			t.Fatalf("%s in read-only mode err=%v, want ErrNotReadOnlyAllowed", verb, err)
		}
	}
	if spy.stopCalls.Load() != 0 || spy.startCalls.Load() != 0 {
		t.Fatalf("read-only mode allowed write calls: stop=%d start=%d", spy.stopCalls.Load(), spy.startCalls.Load())
	}
}

func TestComposeControlCLIHoldActiveRequiresTempStart(t *testing.T) {
	spy := &spyCLIComposeRunner{state: map[string]string{"urmaild": "stopped"}}
	// Hold active without TEMP-START approval: start must be rejected.
	_, err := executeComposeControl(composeControlOptions{
		Project:        composev2.SyntheticProject,
		AllowedProject: composev2.SyntheticProject,
		Verb:           "start",
		Services:       []string{"urmaild"},
		LockHeld:       true,
		HoldActive:     true,
	}, spy)
	if !errors.Is(err, composev2.ErrStartPolicyViolation) {
		t.Fatalf("hold-active start without TEMP-START err=%v, want ErrStartPolicyViolation", err)
	}
	if spy.startCalls.Load() != 0 {
		t.Fatalf("rejected hold-active start touched runner %d times", spy.startCalls.Load())
	}

	// Hold active WITH TEMP-START approval: start succeeds.
	_, err = executeComposeControl(composeControlOptions{
		Project:           composev2.SyntheticProject,
		AllowedProject:    composev2.SyntheticProject,
		Verb:              "start",
		Services:          []string{"urmaild"},
		LockHeld:          true,
		HoldActive:        true,
		TempStartApproved: []string{"urmaild"},
	}, spy)
	if err != nil {
		t.Fatalf("hold-active start with TEMP-START approval failed: %v", err)
	}
	if spy.startCalls.Load() != 1 {
		t.Fatalf("startCalls=%d, want 1", spy.startCalls.Load())
	}
}
