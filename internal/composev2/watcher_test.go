package composev2

// Watcher lifecycle tests: heartbeat per round, hold reconciliation,
// single-instance exclusive lock, fail-stop on round errors, ctx exit.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newWatcherTestEntry(t *testing.T) (*ControlEntry, *spyRunner, string) {
	t.Helper()
	dir := t.TempDir()
	spy := &spyRunner{state: map[string]string{"urmaild": "running", "postgres": "running"}}
	entry := &ControlEntry{
		Runner:         spy,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},
		HasOpLock:      func() bool { return true },
		Log:            &ControlLog{},
	}
	return entry, spy, dir
}

func TestWatcherRunOnceHeartbeatAndHoldReconcile(t *testing.T) {
	entry, spy, dir := newWatcherTestEntry(t)
	// Hold active with TEMP-START round covering the currently running
	// non-writer: writers get hold-stopped, approved temp service kept.
	w := &Watcher{
		Entry:        entry,
		SidecarDir:   dir,
		Interval:     10 * time.Millisecond,
		HoldSrc:      func() bool { return true },
		TempApproved: []string{"postgres"},
	}
	res, err := w.RunOnce()
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	hb, err := os.ReadFile(filepath.Join(dir, HeartbeatFileName))
	if err != nil || len(hb) == 0 {
		t.Fatalf("heartbeat missing after RunOnce: %v", err)
	}
	var micro int64
	if _, perr := fmt.Sscanf(strings.TrimSpace(string(hb)), "%d", &micro); perr != nil || micro <= 0 {
		t.Fatalf("heartbeat not a timestamp: %v (%q)", perr, string(hb))
	}
	if len(res.HeldWriters) != 1 || res.HeldWriters[0] != "urmaild" {
		t.Fatalf("held writers=%v want [urmaild]", res.HeldWriters)
	}
	if len(res.TempApproved) != 1 || res.TempApproved[0] != "postgres" {
		t.Fatalf("temp approved=%v want [postgres]", res.TempApproved)
	}
	if spy.stopCalls.Load() != 1 {
		t.Fatalf("stopCalls=%d want 1 (writer hold-stop)", spy.stopCalls.Load())
	}
}

func TestWatcherRunOnceNoHoldWritesHeartbeatOnly(t *testing.T) {
	entry, spy, dir := newWatcherTestEntry(t)
	w := &Watcher{Entry: entry, SidecarDir: dir, HoldSrc: func() bool { return false }}
	if _, err := w.RunOnce(); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, HeartbeatFileName)); err != nil {
		t.Fatalf("heartbeat missing: %v", err)
	}
	if spy.totalCalls() != 0 {
		t.Fatalf("no-hold round touched runner %d times", spy.totalCalls())
	}
}

func TestWatcherRunSingleInstanceAndCtxExit(t *testing.T) {
	entry, _, dir := newWatcherTestEntry(t)
	w := &Watcher{Entry: entry, SidecarDir: dir, Interval: 5 * time.Millisecond, HoldSrc: func() bool { return false }}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	// Wait until the watcher state file proves the lock is held.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, WatcherStateFileName)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher state file never appeared")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Second instance must be refused while the first holds the lock.
	second := &Watcher{Entry: entry, SidecarDir: dir, HoldSrc: func() bool { return false }}
	if err := second.Run(context.Background()); !errors.Is(err, ErrWatcherAlreadyRunning) {
		t.Fatalf("second watcher err=%v want ErrWatcherAlreadyRunning", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("first watcher exited with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not exit after ctx cancel")
	}
}

func TestWatcherRunFailsStopOnHeartbeatError(t *testing.T) {
	entry, _, dir := newWatcherTestEntry(t)
	// Sidecar dir replaced by a FILE → heartbeat CreateTemp fails → Run
	// must return immediately (fail-stop: stale heartbeat latches read-only).
	blocked := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	w := &Watcher{Entry: entry, SidecarDir: blocked, Interval: 5 * time.Millisecond, HoldSrc: func() bool { return false }}
	if err := w.Run(context.Background()); err == nil {
		t.Fatal("watcher over unusable sidecar must fail-stop")
	}
}

func TestWatcherStateFileRecordsIdentity(t *testing.T) {
	entry, _, dir := newWatcherTestEntry(t)
	w := &Watcher{Entry: entry, SidecarDir: dir, Interval: 5 * time.Millisecond, HoldSrc: func() bool { return false }, OpLockFingerprint: "fp-123"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	var raw []byte
	var err error
	for {
		raw, err = os.ReadFile(filepath.Join(dir, WatcherStateFileName))
		if err == nil && len(raw) > 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher state never written")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(string(raw), "fp-123") {
		t.Fatalf("state file missing fingerprint: %s", string(raw))
	}
}
