package composev2

// Heartbeat stall → read-only mode tests (r3 R1.5, PM 0b05876e):
// watcher writes heartbeat → control entry allows start/stop;
// heartbeat stalls → control entry flips read-only (start/stop rejected);
// operator Reset → read-only lifts.
import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHeartbeatNormalFlow(t *testing.T) {
	dir := t.TempDir()
	writer := NewHeartbeatWriter(dir)
	reader := NewHeartbeatReader(dir)
	wd := NewStallWatchdog(reader, DefaultStallThreshold)

	if err := writer.Write(); err != nil {
		t.Fatalf("heartbeat write: %v", err)
	}
	if wd.Stalled() {
		t.Fatal("fresh heartbeat must not be stalled")
	}
}

func TestHeartbeatStallDetection(t *testing.T) {
	dir := t.TempDir()
	writer := NewHeartbeatWriter(dir)
	reader := NewHeartbeatReader(dir)
	// 短阈值（10ms）——心跳写入后等待 50ms，必然停滞
	wd := NewStallWatchdog(reader, 10*time.Millisecond)

	if err := writer.Write(); err != nil {
		t.Fatalf("heartbeat write: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if !wd.Stalled() {
		t.Fatal("stale heartbeat must be stalled")
	}
}

func TestHeartbeatMissingNoHeartbeat(t *testing.T) {
	dir := t.TempDir()
	reader := NewHeartbeatReader(dir)
	wd := NewStallWatchdog(reader, DefaultStallThreshold)
	// 心跳文件不存在时＝not stalled（hold sidecar 负责标识 hold 身份）
	if wd.Stalled() {
		t.Fatal("missing heartbeat file (no hold) must not be stalled")
	}
}

func TestHeartbeatStallLatchedUntilReset(t *testing.T) {
	dir := t.TempDir()
	writer := NewHeartbeatWriter(dir)
	reader := NewHeartbeatReader(dir)
	wd := NewStallWatchdog(reader, time.Minute)

	if err := writer.Write(); err != nil {
		t.Fatal(err)
	}
	wd.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if !wd.Stalled() {
		t.Fatal("expected stalled after stale heartbeat")
	}
	// latch 后即使写入新心跳也保持停滞（r3 R1.5: 无自动复原）
	if err := writer.Write(); err != nil {
		t.Fatal(err)
	}
	wd.now = time.Now
	if !wd.Stalled() {
		t.Fatal("latched stall must stay stalled until Reset")
	}
	wd.Reset()
	if wd.Stalled() {
		t.Fatal("after Reset must not be stalled")
	}
}

func TestControlEntryReadOnlyViaWatchdog(t *testing.T) {
	dir := t.TempDir()
	writer := NewHeartbeatWriter(dir)
	reader := NewHeartbeatReader(dir)
	wd := NewStallWatchdog(reader, time.Minute)
	runner := &fakeRunner{state: map[string]string{"urmaild": "stopped"}}

	// 心跳写入 → 只读解除
	if err := writer.Write(); err != nil {
		t.Fatal(err)
	}
	e := &ControlEntry{
		Runner:         runner,
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},
		ReadOnly:       wd.Stalled,
		HasOpLock:      func() bool { return true },
		Log:            &ControlLog{},
	}
	if err := e.Start([]string{"urmaild"}); err != nil {
		t.Fatalf("start with fresh heartbeat should succeed: %v", err)
	}
	// 心跳停滞 → 只读
	wd.mu.Lock()
	f := true
	wd.stalled = &f
	wd.mu.Unlock()
	if !wd.Stalled() {
		t.Fatal("expected stalled")
	}
	if err := e.Stop([]string{"urmaild"}); err == nil {
		t.Fatal("stop in read-only mode must be rejected")
	}
}

func TestHeartbeatCorruptFileLatchesStalled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, heartbeatFileName), []byte("not-a-timestamp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wd := NewStallWatchdog(NewHeartbeatReader(dir), DefaultStallThreshold)
	if !wd.Stalled() {
		t.Fatal("corrupt heartbeat file must fail-closed stalled=true")
	}
	// Latched even if file is later fixed until Reset.
	if err := NewHeartbeatWriter(dir).Write(); err != nil {
		t.Fatal(err)
	}
	if !wd.Stalled() {
		t.Fatal("latched stall from corrupt file must stay stalled until Reset")
	}
	wd.Reset()
	if wd.Stalled() {
		t.Fatal("after Reset with valid heartbeat must not be stalled")
	}
}

func TestHeartbeatMissingWithHoldActiveLatchesStalled(t *testing.T) {
	dir := t.TempDir()
	wd := NewStallWatchdogWithHold(NewHeartbeatReader(dir), DefaultStallThreshold, func() bool { return true })
	if !wd.Stalled() {
		t.Fatal("missing heartbeat while holdActive=true must latch stalled=true")
	}
	// Stays latched even if heartbeat appears later, until Reset.
	if err := NewHeartbeatWriter(dir).Write(); err != nil {
		t.Fatal(err)
	}
	if !wd.Stalled() {
		t.Fatal("latched stall must stay stalled until Reset")
	}
}

func TestHeartbeatMissingWithHoldInactiveNotStalled(t *testing.T) {
	dir := t.TempDir()
	wd := NewStallWatchdogWithHold(NewHeartbeatReader(dir), DefaultStallThreshold, func() bool { return false })
	if wd.Stalled() {
		t.Fatal("missing heartbeat while holdActive=false must not be stalled")
	}
}
