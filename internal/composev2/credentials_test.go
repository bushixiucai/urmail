package composev2

// Tests for evidence-backed credential sources: lock-holding probe, hold
// sidecar, per-round TEMP-START file, and atomic sidecar writers.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func acquireTestFlock(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		t.Fatalf("flock %s: %v", path, err)
	}
	return f
}

func TestLockHeldObservationIsObservationOnly(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "operation.lock")

	// Nobody holds: observation false.
	if LockHeldObservation(lockPath) {
		t.Fatal("unheld lock must observe false")
	}

	// Someone else holds: observation true — but this is NOT a credential.
	held := acquireTestFlock(t, lockPath)
	defer func() { _ = syscall.Flock(int(held.Fd()), syscall.LOCK_UN); held.Close() }()
	if !LockHeldObservation(lockPath) {
		t.Fatal("held lock must observe true")
	}
	// The observation must NOT authorize writes: acquiring for THIS caller
	// must fail while another holder owns the lock.
	if _, _, err := AcquireOpLock(lockPath); err == nil {
		t.Fatal("AcquireOpLock must fail while another holder owns the lock (observation ≠ authorization)")
	}

	// Released again: observation false.
	_ = syscall.Flock(int(held.Fd()), syscall.LOCK_UN)
	held.Close()
	if LockHeldObservation(lockPath) {
		t.Fatal("released lock must observe false")
	}

	// Cannot open: observation false (no observation), acquire fails closed.
	if LockHeldObservation(filepath.Join(dir, "missing-dir", "operation.lock")) {
		t.Fatal("unopenable lock must observe false")
	}
	if _, _, err := AcquireOpLock(filepath.Join(dir, "missing-dir", "operation.lock")); err == nil {
		t.Fatal("unopenable lock must not yield a credential")
	}
}

func TestAcquireOpLockContinuousHoldWitness(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "operation.lock")

	// Unheld → THIS caller acquires and continuously holds.
	hasOpLock, release, err := AcquireOpLock(lockPath)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if !hasOpLock() {
		t.Fatal("witness must be true while the descriptor is held")
	}
	// The hold is exclusive: a second acquire in another description fails.
	if _, _, err := AcquireOpLock(lockPath); err == nil {
		t.Fatal("second acquire must fail while held")
	}
	// Release drops the credential exactly once.
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if hasOpLock() {
		t.Fatal("witness must be false after release")
	}
	if err := release(); err != nil {
		t.Fatalf("release must be idempotent, got %v", err)
	}

	// After release the lock is free again for the next caller.
	hasOpLock2, release2, err := AcquireOpLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire: %v", err)
	}
	if !hasOpLock2() {
		t.Fatal("re-acquired witness must be true")
	}
	_ = release2()
}

func TestBindOpLockWitness(t *testing.T) {
	if BindOpLockWitness(nil)() {
		t.Fatal("nil descriptor witness must be false")
	}
	dir := t.TempDir()
	f := acquireTestFlock(t, filepath.Join(dir, "operation.lock"))
	w := BindOpLockWitness(f)
	if !w() {
		t.Fatal("witness over held descriptor must be true")
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	f.Close()
	// Released descriptor: witness stays bound to the descriptor lifecycle;
	// a fresh acquire by another caller is now possible (observation false).
	if LockHeldObservation(filepath.Join(dir, "operation.lock")) {
		t.Fatal("released lock must be observable as unheld")
	}
}

func TestSidecarHoldSourceStates(t *testing.T) {
	dir := t.TempDir()
	src := NewSidecarHoldSource(dir)

	// Missing file → inactive (no hold ever established).
	if src.Active() {
		t.Fatal("missing hold-state must be inactive")
	}

	// Explicit inactive record.
	if err := WriteHoldState(dir, HoldState{HoldActive: false}); err != nil {
		t.Fatalf("write hold-state: %v", err)
	}
	if src.Active() {
		t.Fatal("explicit inactive hold-state must be inactive")
	}

	// Active record → active.
	if err := WriteHoldState(dir, HoldState{HoldActive: true, PID: 42, OpLockFingerprint: "ab12"}); err != nil {
		t.Fatalf("write hold-state: %v", err)
	}
	if !src.Active() {
		t.Fatal("active hold-state must be active")
	}

	// Active but expired → lapsed.
	expired := NewSidecarHoldSource(dir)
	expired.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := WriteHoldState(dir, HoldState{HoldActive: true, ExpiresAt: time.Now().Add(1 * time.Hour)}); err != nil {
		t.Fatalf("write hold-state: %v", err)
	}
	if expired.Active() {
		t.Fatal("expired hold must be inactive")
	}
	if !src.Active() {
		t.Fatal("unexpired hold must still be active for the default clock")
	}

	// Corrupt file → ACTIVE (fail-closed).
	if err := os.WriteFile(filepath.Join(dir, HoldStateFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write corrupt hold-state: %v", err)
	}
	if !src.Active() {
		t.Fatal("corrupt hold-state must latch ACTIVE (fail-closed)")
	}
}

func TestSidecarTempStartSourceStates(t *testing.T) {
	dir := t.TempDir()
	src := NewSidecarTempStartSource(dir, 7)

	if src.Allowed([]string{"urmaild"}) {
		t.Fatal("missing temp-start file must refuse")
	}
	if err := WriteTempStartState(dir, TempStartState{Generation: 6, Approved: []string{"urmaild"}}); err != nil {
		t.Fatalf("write temp-start: %v", err)
	}
	if src.Allowed([]string{"urmaild"}) {
		t.Fatal("generation mismatch must refuse")
	}
	if err := WriteTempStartState(dir, TempStartState{Generation: 7, Approved: []string{"urmaild"}}); err != nil {
		t.Fatalf("write temp-start: %v", err)
	}
	if !src.Allowed([]string{"urmaild"}) {
		t.Fatal("exact per-round set must authorize")
	}
	if src.Allowed([]string{"postfix"}) {
		t.Fatal("service outside the round set must refuse")
	}
	if src.Allowed([]string{"urmaild", "postfix"}) {
		t.Fatal("superset must refuse")
	}
	if src.Allowed(nil) {
		t.Fatal("empty request must refuse")
	}
	if err := os.WriteFile(filepath.Join(dir, TempStartFileName), []byte("]{bad"), 0o600); err != nil {
		t.Fatalf("write corrupt temp-start: %v", err)
	}
	if src.Allowed([]string{"urmaild"}) {
		t.Fatal("corrupt temp-start must refuse (fail-closed)")
	}
}

func TestEvidenceCredentialsWriteModeRequiresSidecar(t *testing.T) {
	creds := EvidenceCredentials{LockPath: "/tmp/operation.lock"}
	if err := creds.ValidateWriteMode(); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("empty sidecar err=%v want ErrSidecarRequired", err)
	}
	creds.SidecarDir = t.TempDir()
	if err := creds.ValidateWriteMode(); err != nil {
		t.Fatalf("with sidecar validate err=%v", err)
	}
}

func TestAtomicWriteFilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := atomicWriteFile(path, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatalf("atomic write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm=%v want 0600", info.Mode().Perm())
	}
	// Overwrite keeps atomicity (no temp files left behind).
	if err := atomicWriteFile(path, []byte(`{"ok":2}`), 0o600); err != nil {
		t.Fatalf("atomic rewrite: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".atomic-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}
