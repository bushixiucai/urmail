package composev2

// Hold-watch lifecycle (wiring item 3, CV2-R3-LIVE-WIRING-GAP §1 line 3):
// the single-instance watcher loop writes the heartbeat every round and, if
// a hold fence is in force, runs one HoldReconcile pass. Watcher death =
// heartbeat goes stale = the control entry latches read-only (R1.5
// fail-closed; no auto-restart — recovery is an explicit operator action).
// Topology ③: hosted by the fence flow itself; no systemd unit needed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// DefaultWatcherInterval is the reconciliation cadence; it must be shorter
// than DefaultStallThreshold so a live watcher never appears stalled.
const DefaultWatcherInterval = DefaultHeartbeatInterval

// ErrWatcherAlreadyRunning is returned when the watcher lock is already held.
var ErrWatcherAlreadyRunning = errors.New("composev2 watcher: another watcher holds the single-instance lock")

// Watcher is the hold-watch loop over a ControlEntry and sidecar directory.
type Watcher struct {
	Entry      *ControlEntry
	SidecarDir string
	// Interval is the heartbeat cadence (default DefaultWatcherInterval).
	Interval time.Duration
	// HoldSrc reports whether a hold fence is in force (nil = never hold).
	HoldSrc func() bool
	// StayOnline lists approved non-write services HoldReconcile must keep.
	StayOnline []string
	// TempApproved is the current bounded TEMP-START round set.
	TempApproved []string
	// OpLockFingerprint is recorded into the watcher state file.
	OpLockFingerprint string
	// Now overrides the clock (tests).
	Now func() time.Time
	// Log receives the reconciliation events (nil = Entry.Log).
	Log *ControlLog
}

func (w *Watcher) log() *ControlLog {
	if w.Log != nil {
		return w.Log
	}
	return w.Entry.Log
}

func (w *Watcher) interval() time.Duration {
	if w.Interval > 0 {
		return w.Interval
	}
	return DefaultWatcherInterval
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// watcherStateFile is the hold-watch.json identity record (topology ③).
type watcherStateFile struct {
	PID               int       `json:"pid"`
	OpLockFingerprint string    `json:"op_lock_fingerprint"`
	StartedAt         time.Time `json:"started_at"`
}

// RunOnce performs one reconciliation round: write the heartbeat, then (if a
// hold is in force) run one HoldReconcile pass. A returned error means the
// caller should STOP the watcher (fail-stop): a dead watcher leaves a stale
// heartbeat, which latches the control entry read-only — the conservative
// direction.
func (w *Watcher) RunOnce() (HoldWatchPassResult, error) {
	var res HoldWatchPassResult
	hb := NewHeartbeatWriter(w.SidecarDir)
	if err := hb.Write(); err != nil {
		return res, fmt.Errorf("watcher heartbeat: %w", err)
	}
	if w.HoldSrc != nil && w.HoldSrc() {
		return HoldReconcile(w.Entry, w.Entry.Runner, w.Entry.Project, w.Entry.Writers, w.StayOnline, w.TempApproved)
	}
	return res, nil
}

// Run is the single-instance loop: exclusive flock on the sidecar watch lock
// (second instance → ErrWatcherAlreadyRunning), then rounds until ctx is
// canceled or a round errors (fail-stop).
func (w *Watcher) Run(ctx context.Context) error {
	lockPath := filepath.Join(w.SidecarDir, WatcherLockFileName)
	lockFile, err := os.OpenFile(filepath.Clean(lockPath), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("watcher lock open: %w", err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return ErrWatcherAlreadyRunning
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	if err := atomicWriteFile(filepath.Join(w.SidecarDir, WatcherStateFileName), encodeWatcherState(watcherStateFile{
		PID:               os.Getpid(),
		OpLockFingerprint: w.OpLockFingerprint,
		StartedAt:         w.now(),
	}), 0o600); err != nil {
		return fmt.Errorf("watcher state: %w", err)
	}

	ticker := time.NewTicker(w.interval())
	defer ticker.Stop()
	for {
		res, roundErr := w.RunOnce()
		for _, ev := range res.HeldWriters {
			w.log().Add("watcher hold-stop writer: %s", ev)
		}
		for _, ev := range res.BlockedUnknwn {
			w.log().Add("watcher BLOCKED-UNKNOWN: %s", ev)
		}
		if roundErr != nil {
			return roundErr
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func encodeWatcherState(v watcherStateFile) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		// deterministic struct — unreachable in practice; keep fail-closed
		// by writing an empty document rather than a partial one.
		return []byte("{}")
	}
	return b
}
