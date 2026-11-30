package composev2

// Hold-watch heartbeat and stall detection (contract r3 R1.5): the watcher
// writes a heartbeat timestamp into the hold sidecar every reconciliation
// round; the control entry's read-only mode engages when the heartbeat is
// stalled (watcher dead) — ps stays available, start/stop are rejected until
// the operator restores the watcher.
//
// The heartbeat file is written atomically (temp+rename) so a reader never
// observes a torn timestamp.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultHeartbeatInterval is the reconciliation cadence (r3 R1.3).
	DefaultHeartbeatInterval = 10 * time.Second
	// DefaultStallThreshold is how long a missing/stale heartbeat may run
	// before the control entry flips to read-only.
	DefaultStallThreshold = 30 * time.Second
	heartbeatFileName     = "hold-heartbeat.txt"
)

// HeartbeatWriter is the watcher side: one Write() per reconciliation round.
type HeartbeatWriter struct {
	path string
	mu   sync.Mutex
}

// NewHeartbeatWriter binds the heartbeat sidecar file.
func NewHeartbeatWriter(sidecarDir string) *HeartbeatWriter {
	return &HeartbeatWriter{path: filepath.Join(sidecarDir, heartbeatFileName)}
}

// Write stamps the current time atomically.
func (h *HeartbeatWriter) Write() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	dir := filepath.Dir(h.path)
	tmp, tmpErr := os.CreateTemp(dir, ".heartbeat-*.tmp")
	if tmpErr != nil {
		return tmpErr
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, writeErr := fmt.Fprintf(tmp, "%d\n", time.Now().UnixMicro()); writeErr != nil {
		_ = tmp.Close()
		return writeErr
	}
	if syncErr := tmp.Sync(); syncErr != nil {
		_ = tmp.Close()
		return syncErr
	}
	if closeErr := tmp.Close(); closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), h.path)
}

// HeartbeatReader is the control-entry side: reads the last heartbeat.
type HeartbeatReader struct {
	path string
}

// NewHeartbeatReader binds the heartbeat sidecar file.
func NewHeartbeatReader(sidecarDir string) *HeartbeatReader {
	return &HeartbeatReader{path: filepath.Join(sidecarDir, heartbeatFileName)}
}

// Last returns the heartbeat timestamp; a missing file yields the zero time
// (the caller decides whether that means stalled — e.g. after the hold was
// known to be active).
func (r *HeartbeatReader) Last() (time.Time, error) {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	var micro int64
	if _, err := fmt.Sscanf(string(raw), "%d", &micro); err != nil {
		return time.Time{}, err
	}
	return time.UnixMicro(micro), nil
}

// StallWatchdog converts heartbeat staleness into the read-only decision
// consumed by ControlEntry.ReadOnly. A heartbeat older than threshold (or a
// missing heartbeat while the hold is active) means the watcher is dead →
// read-only mode engages until the operator restores the watcher.
type StallWatchdog struct {
	reader     *HeartbeatReader
	threshold  time.Duration
	holdActive func() bool
	now        func() time.Time
	mu         sync.Mutex
	stalled    *bool // latched state: once stalled, stays stalled until Reset
}

// NewStallWatchdog latches the round failed when the heartbeat stays stale.
func NewStallWatchdog(reader *HeartbeatReader, threshold time.Duration) *StallWatchdog {
	f := false
	return &StallWatchdog{reader: reader, threshold: threshold, now: time.Now, stalled: &f}
}

// NewStallWatchdogWithHold additionally verifies the live hold credential.
func NewStallWatchdogWithHold(reader *HeartbeatReader, threshold time.Duration, holdActive func() bool) *StallWatchdog {
	f := false
	return &StallWatchdog{reader: reader, threshold: threshold, now: time.Now, holdActive: holdActive, stalled: &f}
}

// Stalled reports the latched read-only decision (r3 R1.5: once the watcher
// death is observed, the control entry stays read-only until the operator
// explicitly restores the watcher — automatic un-stall would defeat the
// double defense).
func (w *StallWatchdog) Stalled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stalled == nil {
		f := false
		w.stalled = &f
	}
	last, err := w.reader.Last()
	if err != nil {
		// Fail-closed: corrupt or unreadable heartbeat latches stalled=true.
		*w.stalled = true
		return *w.stalled
	}
	if last.IsZero() {
		// Missing heartbeat while hold is active latches stalled=true;
		// only when hold is inactive (or nil) does a missing file stay false.
		if w.holdActive != nil && w.holdActive() {
			*w.stalled = true
		}
		return *w.stalled
	}
	if w.now().Sub(last) > w.threshold {
		*w.stalled = true
	}
	return *w.stalled
}

// Reset clears the latched stall (operator explicitly restored the watcher —
// r3 failure table: 恢复需操作者显式指令，无自动复原).
func (w *StallWatchdog) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := false
	w.stalled = &f
}
