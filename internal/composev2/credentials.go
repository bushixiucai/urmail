package composev2

// Evidence-backed credential sources for the control entry (wiring item 2,
// CV2-R3-LIVE-WIRING-GAP §1 line 2/3): the four CLI-asserted synthetic flags
// are replaced at assembly time by runtime state取证 — real lock-holding
// evidence, a real stall watchdog, the hold sidecar, and the per-round
// TEMP-START authorization file. Tests keep the injection seams.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Sidecar file layout (topology ③: the fence flow hosts the watcher; no
// systemd unit required). All files live in one sidecar directory.
const (
	// HoldStateFileName records the active hold fence (writer, expiry, pid,
	// operation-lock fingerprint). Missing = no hold was ever established.
	HoldStateFileName = "hold-state.json"
	// TempStartFileName records the CURRENT round's TEMP-START approved set
	// and the generation it belongs to. Missing = no authorization.
	TempStartFileName = "temp-start.json"
	// WatcherStateFileName records the watcher's identity: pid, lock
	// fingerprint, start time (topology ③ "pid＋锁指纹入 hold sidecar").
	WatcherStateFileName = "hold-watch.json"
	// WatcherLockFileName is the watcher single-instance exclusive flock.
	WatcherLockFileName = "hold-watch.lock"
	// HeartbeatFileName mirrors heartbeat.go's heartbeatFileName (exported
	// for assembly that must agree on the exact path).
	HeartbeatFileName = "hold-heartbeat.txt"
)

// ---- lock observation vs. write credential (P1 fix) ----

// LockHeldObservation OBSERVES whether the operation lock at lockPath is
// held by anyone (probe acquires and immediately releases; EWOULDBLOCK =
// held-by-someone). Observation ONLY: the result feeds transcripts/logs and
// must NEVER grant write authorization — being held by someone else proves
// nothing about THIS caller.
func LockHeldObservation(lockPath string) bool {
	f, err := os.OpenFile(filepath.Clean(lockPath), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false // cannot even open: report unheld (no observation)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true // EWOULDBLOCK: held by someone (observation only)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// lockWitness binds the write credential to ONE continuously-held
// descriptor: kernel flock + open fd from Acquire until Release; Release
// drops the credential exactly once.
type lockWitness struct {
	mu       sync.Mutex
	f        *os.File
	released bool
}

func (w *lockWitness) held() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.released && w.f != nil
}

func (w *lockWitness) release() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.released {
		return nil // idempotent
	}
	w.released = true
	_ = syscall.Flock(int(w.f.Fd()), syscall.LOCK_UN)
	return w.f.Close()
}

// AcquireOpLock takes the exclusive flock on a DEDICATED descriptor kept
// open for the lifetime of the closure — the returned witness reports true
// exactly while THIS process continuously holds that descriptor (release
// drops the credential). This is the write credential: it cannot be granted
// by someone else's lock state.
//   - lock held by anyone else (EWOULDBLOCK) → error ErrNoOpLock (this
//     caller does not hold it and must not take over);
//   - cannot open → error (fail-closed).
func AcquireOpLock(lockPath string) (hasOpLock func() bool, release func() error, err error) {
	f, err := os.OpenFile(filepath.Clean(lockPath), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: open %s: %w", ErrNoOpLock, lockPath, err)
	}
	if ferr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); ferr != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: operation lock held by another holder (%w)", ErrNoOpLock, ferr)
	}
	w := &lockWitness{f: f}
	return w.held, w.release, nil
}

// BindOpLockWitness builds the same continuous-hold credential over a
// descriptor the SAME process already holds (fence flow reusing its own
// maintenance lock handle — in-process reuse, no takeover of foreign locks).
func BindOpLockWitness(file *os.File) func() bool {
	if file == nil {
		return func() bool { return false }
	}
	w := &lockWitness{f: file}
	return w.held
}

// ---- hold sidecar evidence ----

// HoldState is the durable evidence that an upgrade hold is actively held.
type HoldState struct {
	HoldActive        bool      `json:"hold_active"`
	ExpiresAt         time.Time `json:"expires_at"`
	PID               int       `json:"pid"`
	OpLockFingerprint string    `json:"op_lock_fingerprint"`
	Reason            string    `json:"reason,omitempty"`
}

// SidecarHoldSource reads hold-state.json from the sidecar directory.
// Missing → inactive (no hold ever established — legal first use).
// Malformed → ACTIVE (fail-closed: a corrupt hold mask must not silently
// release starts from the per-round TEMP-START gate). Explicit expiry that
// has passed → inactive (documented hold timeout).
type SidecarHoldSource struct {
	Dir string
	Now func() time.Time
}

// NewSidecarHoldSource binds a sidecar directory.
func NewSidecarHoldSource(dir string) *SidecarHoldSource {
	return &SidecarHoldSource{Dir: dir, Now: time.Now}
}

func (s *SidecarHoldSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Active reports whether a hold fence is currently in force.
func (s *SidecarHoldSource) Active() bool {
	raw, err := os.ReadFile(filepath.Join(s.Dir, HoldStateFileName))
	if err != nil {
		return false // missing = no hold (legal)
	}
	var h HoldState
	if err := json.Unmarshal(raw, &h); err != nil {
		return true // corrupt mask → treat hold as active (fail-closed)
	}
	if !h.HoldActive {
		return false
	}
	if !h.ExpiresAt.IsZero() && s.now().After(h.ExpiresAt) {
		return false // hold lapsed by its own explicit expiry
	}
	return true
}

// ---- per-round TEMP-START authorization evidence ----

// TempStartState is one bounded TEMP-START round's persisted state.
type TempStartState struct {
	Generation uint64   `json:"generation"`
	Approved   []string `json:"approved"`
}

// SidecarTempStartSource reads temp-start.json and authorizes ONLY the exact
// per-round service set bound to the expected generation. Missing, malformed,
// generation-mismatch or non-exact sets all refuse (fail-closed).
type SidecarTempStartSource struct {
	Dir        string
	Generation uint64
}

// NewSidecarTempStartSource binds a sidecar directory and expected generation.
func NewSidecarTempStartSource(dir string, generation uint64) *SidecarTempStartSource {
	return &SidecarTempStartSource{Dir: dir, Generation: generation}
}

// Allowed implements the ControlEntry.TempStartAllowed seam.
func (s *SidecarTempStartSource) Allowed(services []string) bool {
	raw, err := os.ReadFile(filepath.Join(s.Dir, TempStartFileName))
	if err != nil {
		return false
	}
	var f TempStartState
	if err := json.Unmarshal(raw, &f); err != nil {
		return false
	}
	if f.Generation != s.Generation {
		return false
	}
	if len(services) == 0 || len(f.Approved) == 0 || len(services) != len(f.Approved) {
		return false
	}
	approved := map[string]bool{}
	for _, a := range f.Approved {
		approved[strings.TrimSpace(a)] = true
	}
	for _, svc := range services {
		if !approved[strings.TrimSpace(svc)] {
			return false
		}
	}
	return true
}

// ---- assembly errors ----

var (
	// ErrSidecarRequired is returned when a write verb runs in evidence mode
	// without a sidecar directory (hold/temp-start state unknowable).
	ErrSidecarRequired = errors.New("composev2 evidence credentials: sidecar directory required for write verbs")
)

// EvidenceCredentials assembles the four ControlEntry seams from runtime
// state. Synthetic flag injection must go through the CLI's explicit
// --allow-synthetic-injections gate instead — this constructor never reads
// caller-asserted booleans.
type EvidenceCredentials struct {
	// LockPath is the operation lock file (maintenance.DefaultLockName
	// under the maintenance root).
	LockPath string
	// SidecarDir is the hold sidecar directory (required for write verbs).
	SidecarDir string
	// Generation is the expected TEMP-START round generation.
	Generation uint64
	// StallThreshold defaults to DefaultStallThreshold when zero.
	StallThreshold time.Duration
}

// AcquireOpLock takes the operation lock for THIS process and returns the
// continuous-hold write credential plus its release. Error (held elsewhere
// or unopenable) → the caller gets NO credential (P1 fix: lock observation
// by others no longer authorizes writes).
func (e EvidenceCredentials) AcquireOpLock() (func() bool, func() error, error) {
	return AcquireOpLock(e.LockPath)
}

// HoldActive returns the sidecar hold closure.
func (e EvidenceCredentials) HoldActive() func() bool {
	src := NewSidecarHoldSource(e.SidecarDir)
	return src.Active
}

// TempStartAllowed returns the sidecar per-round authorization closure.
func (e EvidenceCredentials) TempStartAllowed() func([]string) bool {
	src := NewSidecarTempStartSource(e.SidecarDir, e.Generation)
	return src.Allowed
}

// ReadOnly returns the real watchdog closure over the sidecar heartbeat
// (fail-closed latched stall → read-only until an operator Reset).
func (e EvidenceCredentials) ReadOnly() func() bool {
	threshold := e.StallThreshold
	if threshold <= 0 {
		threshold = DefaultStallThreshold
	}
	wd := NewStallWatchdogWithHold(NewHeartbeatReader(e.SidecarDir), threshold, NewSidecarHoldSource(e.SidecarDir).Active)
	return wd.Stalled
}

// ValidateWriteMode refuses write verbs in evidence mode without a sidecar
// directory (hold/temp-start state must be knowable, not assumed absent).
func (e EvidenceCredentials) ValidateWriteMode() error {
	if strings.TrimSpace(e.SidecarDir) == "" {
		return ErrSidecarRequired
	}
	return nil
}

// WriteHoldState atomically records the hold fence in the sidecar.
func WriteHoldState(dir string, h HoldState) error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, HoldStateFileName), b, 0o600)
}

// WriteTempStartState atomically records the per-round TEMP-START set.
func WriteTempStartState(dir string, f TempStartState) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, TempStartFileName), b, 0o600)
}

// atomicWriteFile = CreateTemp + write + chmod + sync + rename (same
// discipline as consumption.go saveLocked).
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".atomic-*.tmp")
	if err != nil {
		return fmt.Errorf("atomic write %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
