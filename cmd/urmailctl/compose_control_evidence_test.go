package main

// Evidence-mode assembly tests (PM r2 corrective matrix): the write
// credential is THIS caller CONTINUOUSLY HOLDING the operation lock —
// held-by-someone is observation only and must never authorize writes.
// Wrong project / bad config / held-elsewhere → ZERO control actions.
// Stalled heartbeat latches read-only. The default-built CLI cannot execute
// real Docker even with every path supplied (UnapprovedExecutor).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/composev2"
)

func evidenceTestEnv(t *testing.T) (root, sidecar string) {
	t.Helper()
	root = t.TempDir()
	sidecar = t.TempDir()
	t.Setenv("URMAIL_MAINTENANCE_ROOT", root)
	return root, sidecar
}

func writeFreshHeartbeat(t *testing.T, sidecar string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(sidecar, composev2.HeartbeatFileName), []byte(fmt.Sprintf("%d\n", time.Now().UnixMicro())), 0o600); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}
}

func writeStaleHeartbeat(t *testing.T, sidecar string) {
	t.Helper()
	stale := time.Now().Add(-2 * composev2.DefaultStallThreshold)
	if err := os.WriteFile(filepath.Join(sidecar, composev2.HeartbeatFileName), []byte(fmt.Sprintf("%d\n", stale.UnixMicro())), 0o600); err != nil {
		t.Fatalf("write stale heartbeat: %v", err)
	}
}

func writeActiveHold(t *testing.T, sidecar string) {
	t.Helper()
	if err := composev2.WriteHoldState(sidecar, composev2.HoldState{HoldActive: true, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("write hold state: %v", err)
	}
}

func writeTempStartRound(t *testing.T, sidecar string, generation uint64, approved []string) {
	t.Helper()
	if err := composev2.WriteTempStartState(sidecar, composev2.TempStartState{Generation: generation, Approved: approved}); err != nil {
		t.Fatalf("write temp-start: %v", err)
	}
}

// holdForeignLock takes the operation lock with a SEPARATE descriptor kept
// open — simulating ANOTHER holder (the fence flow ecosystem).
func holdForeignLock(t *testing.T, path string) *os.File {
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

func releaseForeignLock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func scanSafeComposeDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := `services:
  urmaild:
    image: probe
    restart: "no"
  postfix:
    image: probe
    restart: "no"
  dovecot:
    image: probe
    restart: "no"
`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	return dir
}

// recordingCmdExec records executions (never real Docker).
type recordingCmdExec struct {
	calls int
	argv  [][]string
}

func (e *recordingCmdExec) CombinedOutput(_ context.Context, name string, args ...string) ([]byte, error) {
	e.calls++
	full := append([]string{name}, args...)
	e.argv = append(e.argv, full)
	return []byte(`{"Service":"urmaild","State":"running"}` + "\n"), nil
}

func evidenceOpts() composeControlOptions {
	return composeControlOptions{
		Project:        composev2.SyntheticProject,
		AllowedProject: composev2.SyntheticProject,
	}
}

func TestEvidenceModeRefusesSyntheticFlags(t *testing.T) {
	evidenceTestEnv(t)
	for name, opts := range map[string]composeControlOptions{
		"lock_flag":     {Verb: "ps", LockHeld: true},
		"readonly_flag": {Verb: "ps", ReadOnly: true},
		"hold_flag":     {Verb: "ps", HoldActive: true},
		"temp_flag":     {Verb: "start", Services: []string{"urmaild"}, TempStartApproved: []string{"urmaild"}},
	} {
		t.Run(name, func(t *testing.T) {
			opts.AllowedProject = composev2.SyntheticProject
			opts.Project = composev2.SyntheticProject
			if _, _, err := assembleComposeControl(opts, &recordingCmdExec{}); !errors.Is(err, errSyntheticInjectionGated) {
				t.Fatalf("err=%v want errSyntheticInjectionGated", err)
			}
		})
	}
}

func TestEvidenceModeLockHeldElsewhereZeroActions(t *testing.T) {
	// P1 fix: the lock being held by ANOTHER holder is observation only —
	// THIS caller acquires nothing and every verb refuses with zero actions.
	root, sidecar := evidenceTestEnv(t)
	foreign := holdForeignLock(t, filepath.Join(root, "operation.lock"))
	defer releaseForeignLock(foreign)
	writeFreshHeartbeat(t, sidecar)

	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "stop"
	opts.Services = []string{"urmaild"}
	opts.SidecarDir = sidecar
	opts.ComposeDir = scanSafeComposeDir(t)

	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr := dispatchComposeControl(opts, entry)
	if !errors.Is(dErr, composev2.ErrNoOpLock) {
		t.Fatalf("lock-held-elsewhere stop err=%v want ErrNoOpLock", dErr)
	}
	if release != nil {
		_ = release()
	}
	if exec.calls != 0 {
		t.Fatalf("lock-held-elsewhere stop executed %d times", exec.calls)
	}
	// The transcript records the observation but the credential stayed false.
	if !strings.Contains(strings.Join(entry.Log.Events, "\n"), "held-by-anyone=true") {
		t.Fatalf("observation line missing: %v", entry.Log.Events)
	}
}

func TestEvidenceModeWrongProjectZeroControlActions(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeFreshHeartbeat(t, sidecar)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Project = "other-project" // ≠ fixed AllowedProject
	opts.Verb = "stop"
	opts.Services = []string{"urmaild"}
	opts.SidecarDir = sidecar
	opts.ComposeDir = scanSafeComposeDir(t)

	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if _, err := dispatchComposeControl(opts, entry); err == nil {
		t.Fatal("wrong project must be rejected")
	}
	if release != nil {
		_ = release()
	}
	if exec.calls != 0 {
		t.Fatalf("wrong project executed %d times", exec.calls)
	}
}

func TestEvidenceModeBadConfigZeroControlActions(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	exec := &recordingCmdExec{}
	badDir := t.TempDir()
	badCfg := `services:
  urmaild:
    image: probe
    restart: unless-stopped
  postfix:
    image: probe
    restart: "no"
  dovecot:
    image: probe
    restart: "no"
`
	if err := os.WriteFile(filepath.Join(badDir, "compose.yaml"), []byte(badCfg), 0o600); err != nil {
		t.Fatalf("write bad compose.yaml: %v", err)
	}
	opts := evidenceOpts()
	opts.Verb = "ps"
	opts.ComposeDir = badDir
	opts.SidecarDir = sidecar

	if _, _, err := assembleComposeControl(opts, exec); err == nil || !strings.Contains(err.Error(), "config scan") {
		t.Fatalf("bad config err=%v want config scan refusal", err)
	}
	if exec.calls != 0 {
		t.Fatalf("bad config executed %d times", exec.calls)
	}

	// Socket mount config also refuses.
	sockDir := t.TempDir()
	sockCfg := `services:
  urmaild:
    image: probe
    restart: "no"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
  postfix:
    image: probe
    restart: "no"
  dovecot:
    image: probe
    restart: "no"
`
	if err := os.WriteFile(filepath.Join(sockDir, "compose.yaml"), []byte(sockCfg), 0o600); err != nil {
		t.Fatalf("write socket compose.yaml: %v", err)
	}
	opts.ComposeDir = sockDir
	if _, _, err := assembleComposeControl(opts, exec); err == nil || !strings.Contains(err.Error(), "config scan") {
		t.Fatalf("socket config err=%v want config scan refusal", err)
	}
	if exec.calls != 0 {
		t.Fatalf("socket config executed %d times", exec.calls)
	}
}

func TestEvidenceModeStalledHeartbeatLatchesReadOnly(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeActiveHold(t, sidecar)
	writeStaleHeartbeat(t, sidecar)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "stop"
	opts.Services = []string{"urmaild"}
	opts.SidecarDir = sidecar
	opts.ComposeDir = scanSafeComposeDir(t)

	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr := dispatchComposeControl(opts, entry)
	if !errors.Is(dErr, composev2.ErrNotReadOnlyAllowed) {
		t.Fatalf("stalled heartbeat stop err=%v want ErrNotReadOnlyAllowed", dErr)
	}
	if release != nil {
		_ = release()
	}
	if exec.calls != 0 {
		t.Fatalf("read-only stop executed %d times", exec.calls)
	}

	// ps stays available in read-only mode (documented read-only verb);
	// via the injected recording executor it lists states without writes.
	opts.Verb = "ps"
	opts.Services = nil
	res, pErr := assembleAndDispatchComposeControl(opts, exec)
	if pErr != nil {
		t.Fatalf("read-only ps failed: %v", pErr)
	}
	if res.States["urmaild"] != "running" {
		t.Fatalf("read-only ps states=%v", res.States)
	}
	if exec.calls != 0 {
		// stop must still be zero; ps counted exactly one fake execution.
		if exec.calls != 1 {
			t.Fatalf("ps executor calls=%d want 1", exec.calls)
		}
	}
}

func TestEvidenceModeHoldStartRequiresTempStartRound(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeActiveHold(t, sidecar)
	writeFreshHeartbeat(t, sidecar)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "start"
	opts.Services = []string{"urmaild"}
	opts.SidecarDir = sidecar
	opts.ComposeDir = scanSafeComposeDir(t)
	opts.Generation = 7

	// No temp-start file → START-POLICY-VIOLATION, zero actions.
	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr := dispatchComposeControl(opts, entry)
	if release != nil {
		_ = release()
	}
	if !errors.Is(dErr, composev2.ErrStartPolicyViolation) {
		t.Fatalf("hold start without round err=%v want ErrStartPolicyViolation", dErr)
	}
	if exec.calls != 0 {
		t.Fatalf("rejected start executed %d times", exec.calls)
	}

	// Wrong generation → still refused.
	writeTempStartRound(t, sidecar, 6, []string{"urmaild"})
	entry, release, err = assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr = dispatchComposeControl(opts, entry)
	if release != nil {
		_ = release()
	}
	if !errors.Is(dErr, composev2.ErrStartPolicyViolation) {
		t.Fatalf("stale-generation start err=%v want ErrStartPolicyViolation", dErr)
	}
	if exec.calls != 0 {
		t.Fatalf("stale-generation start executed %d times", exec.calls)
	}

	// Exact per-round authorization + fresh heartbeat → the gate opens and
	// the pinned argv is recorded by the injected executor (never real Docker).
	writeTempStartRound(t, sidecar, 7, []string{"urmaild"})
	entry, release, err = assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr = dispatchComposeControl(opts, entry)
	if release != nil {
		_ = release()
	}
	if dErr != nil {
		t.Fatalf("approved round start failed: %v", dErr)
	}
	if exec.calls != 1 {
		t.Fatalf("approved start calls=%d want 1", exec.calls)
	}
	full := exec.argv[0]
	if full[0] != "docker" {
		t.Fatalf("binary=%q want docker", full[0])
	}
	joined := strings.Join(full, " ")
	for _, want := range []string{"compose", "--project-name", composev2.SyntheticProject, "--file", "compose.yaml", "start", "urmaild"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv %q missing %q", joined, want)
		}
	}
	for _, el := range full {
		switch el {
		case "exec", "logs", "rm", "restart", "-p":
			t.Fatalf("argv contains forbidden element %q (full: %v)", el, full)
		}
	}
}

func TestEvidenceModeWriteVerbRequiresSidecar(t *testing.T) {
	evidenceTestEnv(t)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "start"
	opts.Services = []string{"urmaild"}
	// no sidecar
	if _, _, err := assembleComposeControl(opts, exec); !errors.Is(err, composev2.ErrSidecarRequired) {
		t.Fatalf("sidecar-less start err=%v want ErrSidecarRequired", err)
	}
	if exec.calls != 0 {
		t.Fatalf("sidecar-less start executed %d times", exec.calls)
	}
}

func TestEvidenceModeUnwiredRunnerWithoutComposeDir(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeFreshHeartbeat(t, sidecar)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "ps"
	opts.SidecarDir = sidecar
	// no compose dir → unwired fail-closed runner → ps errors, exec untouched.
	entry, release, err := assembleComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, dErr := dispatchComposeControl(opts, entry)
	if release != nil {
		_ = release()
	}
	if dErr == nil || !strings.Contains(dErr.Error(), "runner not wired") {
		t.Fatalf("unwired ps err=%v want runner-not-wired", dErr)
	}
	if exec.calls != 0 {
		t.Fatalf("unwired runner executed %d times", exec.calls)
	}
}

func TestEvidenceModePSArgvRecorded(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeFreshHeartbeat(t, sidecar)
	exec := &recordingCmdExec{}
	opts := evidenceOpts()
	opts.Verb = "ps"
	opts.SidecarDir = sidecar
	opts.ComposeDir = scanSafeComposeDir(t)

	res, err := assembleAndDispatchComposeControl(opts, exec)
	if err != nil {
		t.Fatalf("evidence ps failed: %v", err)
	}
	if res.States["urmaild"] != "running" {
		t.Fatalf("ps states=%v", res.States)
	}
	if exec.calls != 1 {
		t.Fatalf("ps calls=%d want 1", exec.calls)
	}
	joined := strings.Join(exec.argv[0], " ")
	for _, want := range []string{"compose", "--project-name", composev2.SyntheticProject, "--file", "compose.yaml", "ps", "--format", "json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv %q missing %q", joined, want)
		}
	}
	for _, el := range exec.argv[0] {
		switch el {
		case "exec", "logs", "rm", "restart", "-p":
			t.Fatalf("argv contains forbidden element %q (full: %v)", el, exec.argv[0])
		}
	}
}

// TestCLIDefaultExecutorPhysicallyUnreachable: the ACTUAL CLI entry (runUpgrade),
// with every path supplied and every gate green, still cannot execute real
// Docker — the only reachable executor refuses with ErrRealExecutionNotReachable
// and no command runs (P1 fix regression).
func TestCLIDefaultExecutorPhysicallyUnreachable(t *testing.T) {
	_, sidecar := evidenceTestEnv(t)
	writeFreshHeartbeat(t, sidecar)
	writeActiveHold(t, sidecar) // hold active so ps-only needs no TEMP-START
	composeDir := scanSafeComposeDir(t)

	ctx := context.Background()
	for _, args := range [][]string{
		{"compose-control", "--verb", "ps", "--compose-dir", composeDir, "--sidecar-dir", sidecar},
		{"compose-control", "--verb", "stop", "--services", "urmaild", "--compose-dir", composeDir, "--sidecar-dir", sidecar},
	} {
		t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
			err := runUpgrade(ctx, args)
			if !errors.Is(err, composev2.ErrRealExecutionNotReachable) {
				t.Fatalf("CLI args=%v err=%v want ErrRealExecutionNotReachable", args, err)
			}
		})
	}
}
