package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	syncengine "github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
)

func TestHelpListsSyncAndTrashCommands(t *testing.T) {
	for _, want := range []string{
		"urmailctl sync status|pause|resume|disable-writable",
		"--all|--plugin <id>|--mailbox <addr>|--scheduling",
		"urmailctl trash backfill status|pause|resume|abort",
	} {
		if !strings.Contains(usage, want) {
			t.Errorf("top-level usage is missing %q", want)
		}
	}
}

func TestHelpSyncSubcommandPrintsUsage(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}, {"status", "-h"}, {"pause", "--help"}} {
		var out bytes.Buffer
		if err := runSyncTo(context.Background(), &out, args); err != nil {
			t.Fatalf("sync %v: %v", args, err)
		}
		for _, want := range []string{"urmailctl sync status", "urmailctl sync pause", "urmailctl sync resume", "urmailctl sync disable-writable", envSyncWritableEnabled, envSyncContactsWrite} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("sync %v help missing %q", args, want)
			}
		}
	}
}

type fakeSyncCtl struct {
	status    syncengine.CtlStatus
	pauseArgs []string
	disabled  string
	err       error
}

func (f *fakeSyncCtl) CtlStatus(context.Context) (syncengine.CtlStatus, error) {
	return f.status, f.err
}

func (f *fakeSyncCtl) CtlPause(_ context.Context, scope syncengine.CtlScope, pause bool, reason string) (int, error) {
	f.pauseArgs = append(f.pauseArgs, fmt.Sprintf("%+v pause=%v reason=%q", scope, pause, reason))
	return 3, f.err
}

func (f *fakeSyncCtl) CtlDisableWritable(_ context.Context, dir string) (int, error) {
	f.disabled = dir
	return 2, f.err
}

func withFakeSyncCtl(t *testing.T, f *fakeSyncCtl) {
	t.Helper()
	old := syncOpenCtl
	syncOpenCtl = func(context.Context) (syncCtl, func(), error) { return f, func() {}, nil }
	t.Cleanup(func() { syncOpenCtl = old })
}

func TestSyncStatusPrintsAggregatesOnly(t *testing.T) {
	f := &fakeSyncCtl{status: syncengine.CtlStatus{
		WritableEnabled: true, LinksByState: map[string]int{"active": 4, "needs_attention": 1}, LinksByDirection: map[string]int{"pull": 2, "both": 5},
		OutboxByStatus: map[string]int{"pending": 7, "dead": 2}, DeadLetters: 2, UnresolvedConflicts: 3, SchedulingLocks: map[string]int{"ADMIN": 1}, OldestPendingSeconds: 42,
	}}
	withFakeSyncCtl(t, f)
	var out bytes.Buffer
	if err := runSyncTo(context.Background(), &out, []string{"status"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sync writable (URMAIL_SYNC_WRITABLE_ENABLED): on", "active=4 needs_attention=1", "dead letters: 2", "unresolved conflicts: 3", "ADMIN=1", "42s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runSyncTo(context.Background(), &out, []string{"status", "--json"}); err != nil {
		t.Fatal(err)
	}
	var back syncengine.CtlStatus
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || back.DeadLetters != 2 {
		t.Fatalf("json status: %v %+v", err, back)
	}
}

func TestSyncPauseResumePassScopeToEngine(t *testing.T) {
	f := &fakeSyncCtl{}
	withFakeSyncCtl(t, f)
	for _, args := range [][]string{
		{"pause", "--all"},
		{"pause", "--plugin", "calendar-sync", "--reason", "incident"},
		{"pause", "--mailbox", "a@example.com"},
		{"pause", "--scheduling"},
		{"resume", "--all"},
		{"resume", "--scheduling"},
	} {
		var out bytes.Buffer
		if err := runSyncTo(context.Background(), &out, args); err != nil {
			t.Fatalf("sync %v: %v", args, err)
		}
		if !strings.Contains(out.String(), "3 ") {
			t.Errorf("sync %v: output should report the affected count: %q", args, out.String())
		}
	}
	if len(f.pauseArgs) != 6 || !strings.Contains(f.pauseArgs[1], `Plugin:calendar-sync`) || !strings.Contains(f.pauseArgs[1], `reason="incident"`) ||
		!strings.Contains(f.pauseArgs[3], "Scheduling:true") || !strings.Contains(f.pauseArgs[4], "pause=false") {
		t.Fatalf("scope plumbing: %v", f.pauseArgs)
	}
}

func TestSyncDisableWritableRequiresConfirm(t *testing.T) {
	f := &fakeSyncCtl{}
	withFakeSyncCtl(t, f)
	if err := runSyncTo(context.Background(), &bytes.Buffer{}, []string{"disable-writable"}); err == nil || !strings.Contains(err.Error(), "--confirm") {
		t.Fatalf("must refuse without --confirm: %v", err)
	}
	if f.disabled != "" {
		t.Fatal("must not touch links without --confirm")
	}
	var out bytes.Buffer
	if err := runSyncTo(context.Background(), &out, []string{"disable-writable", "--export-dir", "/tmp/x", "--confirm"}); err != nil {
		t.Fatal(err)
	}
	if f.disabled != "/tmp/x" || !strings.Contains(out.String(), "2 links") {
		t.Fatalf("disabled=%q out=%q", f.disabled, out.String())
	}
}

func TestSyncEngineErrorsSurface(t *testing.T) {
	boom := errors.New("boom")
	withFakeSyncCtl(t, &fakeSyncCtl{err: boom})
	for _, args := range [][]string{{"status"}, {"pause", "--all"}, {"disable-writable", "--confirm"}} {
		if err := runSyncTo(context.Background(), &bytes.Buffer{}, args); !errors.Is(err, boom) {
			t.Errorf("sync %v: want engine error, got %v", args, err)
		}
	}
}

func TestSyncPauseResumeRequireExactlyOneScope(t *testing.T) {
	cases := [][]string{
		{"pause"},
		{"resume"},
		{"pause", "--all", "--scheduling"},
		{"pause", "--plugin", "x", "--mailbox", "a@example.com"},
		{"resume", "--plugin", "  "},
	}
	for _, args := range cases {
		err := runSyncTo(context.Background(), &bytes.Buffer{}, args)
		if err == nil || !strings.Contains(err.Error(), "exactly one of") {
			t.Errorf("sync %v: want scope validation error, got %v", args, err)
		}
	}
}

func TestSyncRejectsBadInput(t *testing.T) {
	cases := [][]string{
		nil,
		{"frobnicate"},
		{"status", "extra"},
		{"pause", "--all", "extra"},
		{"pause", "--unknown"},
		{"resume", "--all", "--reason", "nope"},
	}
	for _, args := range cases {
		err := runSyncTo(context.Background(), &bytes.Buffer{}, args)
		if err == nil {
			t.Errorf("sync %v: want validation error, got %v", args, err)
		}
	}
}

func TestSyncHonorsCanceledContext(t *testing.T) {
	withFakeSyncCtl(t, &fakeSyncCtl{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runSyncTo(ctx, &bytes.Buffer{}, []string{"status"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestSyncSwitchLinesDefaultOff(t *testing.T) {
	env := map[string]string{}
	lines := syncSwitchLines(func(k string) string { return env[k] })
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %v", lines)
	}
	if want := "sync writable (URMAIL_SYNC_WRITABLE_ENABLED): off"; lines[0] != want {
		t.Errorf("line 0 = %q, want %q", lines[0], want)
	}
	if want := "sync contacts writable (URMAIL_SYNC_CONTACTS_WRITABLE): off"; lines[1] != want {
		t.Errorf("line 1 = %q, want %q", lines[1], want)
	}
}

func TestSyncSwitchLinesParseAndFailClosed(t *testing.T) {
	env := map[string]string{
		envSyncWritableEnabled: "true",
		envSyncContactsWrite:   "garbage", // 无法解析 ⇒ 视为关闭
	}
	lines := syncSwitchLines(func(k string) string { return env[k] })
	if !strings.HasSuffix(lines[0], ": on") {
		t.Errorf("writable switch should be on, got %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], ": off") {
		t.Errorf("unparsable contacts switch must fail closed, got %q", lines[1])
	}
}
