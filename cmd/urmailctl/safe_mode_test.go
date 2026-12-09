package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type memorySafeModeStore struct {
	state recoveryModeState
	calls int
}

func (m *memorySafeModeStore) GetState(_ context.Context) (recoveryModeState, error) {
	return m.state, nil
}

func (m *memorySafeModeStore) SetState(_ context.Context, enabled bool, reason string) (recoveryModeState, error) {
	m.calls++
	now := time.Now().UTC()
	m.state = recoveryModeState{
		Enabled:   enabled,
		Reason:    reason,
		UpdatedAt: &now,
	}
	return m.state, nil
}

func TestRunSafeMode_EnableStatusDisable(t *testing.T) {
	ctx := context.Background()
	st := &memorySafeModeStore{}

	// 1. Initial status is disabled.
	var buf bytes.Buffer
	if err := runSafeModeWithStore(ctx, st, []string{"status"}, &buf); err != nil {
		t.Fatalf("status error: %v", err)
	}
	if !strings.Contains(buf.String(), "safe-mode: disabled") {
		t.Fatalf("unexpected status output: %q", buf.String())
	}

	// 2. Enable without --reason fails.
	if err := runSafeModeWithStore(ctx, st, []string{"enable"}, &buf); err == nil {
		t.Fatal("expected error when --reason is missing")
	}
	if st.calls != 0 {
		t.Fatalf("expected 0 store writes on validation failure, got %d", st.calls)
	}

	// 3. Enable with --reason succeeds and updates state.
	buf.Reset()
	if err := runSafeModeWithStore(ctx, st, []string{"enable", "--reason", "broken auth hook"}, &buf); err != nil {
		t.Fatalf("enable error: %v", err)
	}
	if !strings.Contains(buf.String(), "safe-mode: enabled (reason: broken auth hook)") {
		t.Fatalf("unexpected enable output: %q", buf.String())
	}
	if !st.state.Enabled || st.state.Reason != "broken auth hook" {
		t.Fatalf("unexpected state after enable: %+v", st.state)
	}

	// 4. Status --json reports enabled state.
	buf.Reset()
	if err := runSafeModeWithStore(ctx, st, []string{"status", "--json"}, &buf); err != nil {
		t.Fatalf("status --json error: %v", err)
	}
	var decoded recoveryModeState
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON status: %v", err)
	}
	if !decoded.Enabled || decoded.Reason != "broken auth hook" || decoded.UpdatedAt == nil {
		t.Fatalf("unexpected JSON status: %+v", decoded)
	}

	// 5. Disable clears enabled state.
	buf.Reset()
	if err := runSafeModeWithStore(ctx, st, []string{"disable", "--reason", "recovered"}, &buf); err != nil {
		t.Fatalf("disable error: %v", err)
	}
	if !strings.Contains(buf.String(), "safe-mode: disabled (reason: recovered)") {
		t.Fatalf("unexpected disable output: %q", buf.String())
	}
	if st.state.Enabled {
		t.Fatalf("expected disabled state, got %+v", st.state)
	}

	// 6. Unknown subcommand returns error.
	if err := runSafeModeWithStore(ctx, st, []string{"bogus"}, &buf); err == nil {
		t.Fatal("expected error for unknown subcommand")
	}
}
