package agentd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/config"
)

func TestHostCountersRejectMissingAndKeepFixedUnits(t *testing.T) {
	value, err := parseHostCounters("cpu 1 2 3 80 10 4 0 0 7 0\n", "MemTotal: 100 kB\nMemAvailable: 40 kB\n")
	if err != nil || value.CPUTotal != 100 || value.CPUIdle != 90 || value.MemoryTotal != 102400 || value.MemoryAvailable != 40960 {
		t.Fatalf("bad counters: %+v %v", value, err)
	}
	for _, cpu := range []string{"", "cpu nope 0 0 0", "notcpu 1 2 3 4"} {
		if _, err = parseHostCounters(cpu, "MemTotal: 100 kB"); err == nil {
			t.Fatal("invalid host data accepted")
		}
	}
}

func TestHostObservationRejectsCallerPathsBeforeAnyProbe(t *testing.T) {
	var manager *ApplyManager
	for _, raw := range []string{`{"path":"/etc/shadow"}`, `{"unit":"bad.service"}`, `{} {}`, `{"command":"id"}`} {
		if _, _, err := manager.ObserveHost([]byte(raw)); err == nil {
			t.Fatal("untrusted probe input accepted")
		}
	}
}

func TestComposeDaemonChecksDoNotRequireSystemctl(t *testing.T) {
	renderDir := t.TempDir()
	mgr := &ApplyManager{cfg: &config.Config{RenderedConfigDir: renderDir}}
	if !mgr.isComposeRendered() {
		t.Fatal("expected isComposeRendered() == true when RenderedConfigDir is set")
	}
	missing := filepath.Join(renderDir, "missing.pid")
	present := filepath.Join(renderDir, "present.pid")
	if err := os.WriteFile(present, []byte("123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pathExistsAny(missing) {
		t.Fatal("missing file reported present")
	}
	if !pathExistsAny(missing, present) {
		t.Fatal("present file reported missing")
	}
}
