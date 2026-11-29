package main

import (
	"os"
	"strings"
	"testing"
)

// TestSpamProfileGuard: the retired standalone spam entry must refuse to
// start in BOTH cases — with the receive-auth key set (mutual exclusion) and
// without it (subcommand not available in this build).
func TestSpamProfileGuard(t *testing.T) {
	err := spamProfileGuardError("127.0.0.1:11339")
	if err == nil || !strings.Contains(err.Error(), "mutual exclusion") {
		t.Fatalf("key-set case must refuse with mutual-exclusion reason, got %v", err)
	}
	err = spamProfileGuardError("")
	if err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("key-unset case must refuse with not-available reason, got %v", err)
	}
}

// TestComposeSpamPassthroughWiring is the static half of the compose-level
// mutual exclusion: the urmail-spam service must receive the receive-auth key
// so the guard can observe the deployment setting at its startup entry.
func TestComposeSpamPassthroughWiring(t *testing.T) {
	data, err := os.ReadFile("../../compose.yaml")
	if err != nil {
		t.Skipf("compose.yaml not reachable from test cwd: %v", err)
	}
	if !strings.Contains(string(data), "URMAIL_RECEIVE_AUTH_MILTER_LISTEN: ${URMAIL_RECEIVE_AUTH_MILTER_LISTEN:-}") {
		t.Fatal("compose.yaml urmail-spam passthrough for URMAIL_RECEIVE_AUTH_MILTER_LISTEN is missing")
	}
}
