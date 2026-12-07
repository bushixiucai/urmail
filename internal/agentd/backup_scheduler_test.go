package agentd

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/config"
)

func TestBackupSchedulerReadinessUsesHealthFileWithoutSystemd(t *testing.T) {
	stateRoot := t.TempDir()
	now := time.Now()

	manager := &ApplyManager{
		cfg:  &config.Config{},
		root: stateRoot,
		run: func(context.Context, string, ...string) error {
			t.Fatal("probeBackupScheduler must not invoke systemctl or external commands")
			return nil
		},
	}

	// Missing health file must fail closed.
	if err := manager.probeBackupScheduler(t.Context()); err == nil {
		t.Fatal("expected probeBackupScheduler to fail when health file is missing")
	}

	// Live scheduler writes health file; probe passes without systemd.
	var runs atomic.Int32
	sched := &BackupScheduler{
		StateRoot: stateRoot,
		Interval:  20 * time.Millisecond,
		Clock:     time.Now,
		RunBackup: func(context.Context) error {
			runs.Add(1)
			return nil
		},
	}
	stop := sched.Start(t.Context())
	defer stop()

	if err := manager.probeBackupScheduler(t.Context()); err != nil {
		t.Fatalf("expected live scheduler probe to pass without systemd, got: %v", err)
	}

	// Trigger manual run and wait for execution.
	sched.Trigger()
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runs.Load() < 1 {
		t.Fatal("expected BackupScheduler to execute triggered backup pass")
	}

	// Stale health file must fail closed.
	stop()
	staleSched := &BackupScheduler{
		StateRoot: stateRoot,
		Clock:     func() time.Time { return now.Add(-5 * time.Hour) },
		RunBackup: func(context.Context) error { return nil },
	}
	if err := staleSched.RunOnce(t.Context(), "timer"); err != nil {
		t.Fatal(err)
	}
	if err := manager.probeBackupScheduler(t.Context()); err == nil {
		t.Fatal("expected stale scheduler health file to fail probe")
	}

	// Held/dev/quarantined modes still skip scheduler probe.
	for _, cfg := range []*config.Config{nil, {WorkersHeld: true}, {DevMode: true}, {Quarantined: true}} {
		heldMgr := &ApplyManager{cfg: cfg, root: t.TempDir()}
		if err := heldMgr.probeBackupScheduler(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupSchedulerTriggerPassesForceOnlyForManualRuns(t *testing.T) {
	if got := backupAutoArgsForTrigger("timer"); !reflect.DeepEqual(got, []string{"backup-auto"}) {
		t.Fatalf("timer args = %v, want [backup-auto]", got)
	}
	if got := backupAutoArgsForTrigger("manual"); !reflect.DeepEqual(got, []string{"backup-auto", "--force"}) {
		t.Fatalf("manual args = %v, want [backup-auto --force]", got)
	}

	var triggers []string
	sched := &BackupScheduler{
		StateRoot: t.TempDir(),
		RunBackupWithTrigger: func(_ context.Context, trigger string) error {
			triggers = append(triggers, trigger)
			return nil
		},
	}
	if err := sched.RunOnce(t.Context(), "timer"); err != nil {
		t.Fatal(err)
	}
	if err := sched.RunOnce(t.Context(), "manual"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(triggers, []string{"timer", "manual"}) {
		t.Fatalf("triggers = %v, want [timer manual]", triggers)
	}
}

func TestBackupSchedulerStartupTriggerRespectsLastRunAt(t *testing.T) {
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)

	t.Run("overdue last_run_at triggers immediate startup run", func(t *testing.T) {
		stateRoot := t.TempDir()
		seed := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now.Add(-2 * time.Hour) },
			RunBackup: func(context.Context) error { return nil },
		}
		if err := seed.RunOnce(t.Context(), "timer"); err != nil {
			t.Fatal(err)
		}

		var startupRuns atomic.Int32
		sched := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now },
			RunBackupWithTrigger: func(_ context.Context, trigger string) error {
				if trigger == "startup" {
					startupRuns.Add(1)
				}
				return nil
			},
		}
		stop := sched.Start(t.Context())
		defer stop()

		deadline := time.Now().Add(2 * time.Second)
		for startupRuns.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if startupRuns.Load() != 1 {
			t.Fatalf("expected 1 startup run when overdue, got %d", startupRuns.Load())
		}
	})

	t.Run("recent last_run_at does not trigger immediate startup run", func(t *testing.T) {
		stateRoot := t.TempDir()
		seed := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now.Add(-10 * time.Minute) },
			RunBackup: func(context.Context) error { return nil },
		}
		if err := seed.RunOnce(t.Context(), "timer"); err != nil {
			t.Fatal(err)
		}

		var runs atomic.Int32
		sched := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now },
			RunBackupWithTrigger: func(_ context.Context, _ string) error {
				runs.Add(1)
				return nil
			},
		}
		stop := sched.Start(t.Context())
		time.Sleep(50 * time.Millisecond)
		stop()

		if runs.Load() != 0 {
			t.Fatalf("expected 0 startup runs when recent, got %d", runs.Load())
		}
		h, err := readBackupSchedulerHealth(stateRoot)
		if err != nil {
			t.Fatal(err)
		}
		if !h.LastRunAt.Equal(now.Add(-10 * time.Minute)) {
			t.Fatalf("LastRunAt = %v, want preserved %v", h.LastRunAt, now.Add(-10*time.Minute))
		}
	})

	t.Run("failed previous run triggers immediate startup retry", func(t *testing.T) {
		stateRoot := t.TempDir()
		seed := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now.Add(-10 * time.Minute) },
			RunBackup: func(context.Context) error { return errors.New("boom") },
		}
		if err := seed.RunOnce(t.Context(), "timer"); err == nil {
			t.Fatal("expected seed RunOnce to fail")
		}

		var startupRuns atomic.Int32
		sched := &BackupScheduler{
			StateRoot: stateRoot,
			Interval:  time.Hour,
			Clock:     func() time.Time { return now },
			RunBackupWithTrigger: func(_ context.Context, trigger string) error {
				if trigger == "startup" {
					startupRuns.Add(1)
				}
				return nil
			},
		}
		stop := sched.Start(t.Context())
		defer stop()

		deadline := time.Now().Add(2 * time.Second)
		for startupRuns.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if startupRuns.Load() != 1 {
			t.Fatalf("expected 1 startup retry after failed previous run, got %d", startupRuns.Load())
		}
	})
}

func TestBackupSchedulerSerializesConcurrentRunOnce(t *testing.T) {
	var active atomic.Int32
	var maxActive atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})

	sched := &BackupScheduler{
		StateRoot: t.TempDir(),
		RunBackupWithTrigger: func(ctx context.Context, _ string) error {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			active.Add(-1)
			return nil
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = sched.RunOnce(t.Context(), "timer")
	}()
	<-entered
	go func() {
		defer wg.Done()
		_ = sched.RunOnce(t.Context(), "manual")
	}()
	time.Sleep(30 * time.Millisecond)
	close(release)
	<-entered
	wg.Wait()

	if maxActive.Load() != 1 {
		t.Fatalf("expected serialized RunOnce (maxActive=1), got %d", maxActive.Load())
	}
}
