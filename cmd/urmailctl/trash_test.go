package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestHelpTrashSubcommandPrintsUsage(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"backfill", "--help"}, {"backfill", "status", "-h"}} {
		var out bytes.Buffer
		if err := runTrashTo(context.Background(), &out, args); err != nil {
			t.Fatalf("trash %v: %v", args, err)
		}
		for _, want := range []string{"urmailctl trash backfill status", "pause", "resume", "abort", "URMAIL_TRASH_BACKFILL_ROWS_PER_SEC"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("trash %v help missing %q", args, want)
			}
		}
	}
}

func TestTrashRejectsBadInput(t *testing.T) {
	cases := [][]string{
		nil,
		{"purge"},
		{"backfill"},
		{"backfill", "restart"},
		{"backfill", "status", "extra"},
		{"backfill", "resume", "--json"},
		{"backfill", "abort"}, // 缺 --confirm
	}
	for _, args := range cases {
		err := runTrashTo(context.Background(), &bytes.Buffer{}, args)
		if err == nil {
			t.Errorf("trash %v: want validation error, got %v", args, err)
		}
	}
}

func TestTrashHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runTrashTo(ctx, &bytes.Buffer{}, []string{"backfill", "status"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func useTrashTestPool(t *testing.T) *db.Pool {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	prev := trashOpenBackfill
	trashOpenBackfill = func(context.Context) (*trash.Backfill, func(), error) {
		return trash.NewBackfill(platform, 4000), nil, nil
	}
	t.Cleanup(func() { trashOpenBackfill = prev })
	return platform
}

func runTrashCtl(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runTrashTo(t.Context(), &out, args)
	return out.String(), err
}

func TestTrashBackfillControlPlane(t *testing.T) {
	platform := useTrashTestPool(t)

	// 未启动：status 给出明确提示；控制动作返回可读错误而不是 panic。
	out, err := runTrashCtl(t, "backfill", "status")
	if err != nil || !strings.Contains(out, "not started") {
		t.Fatalf("status before start = %q, %v", out, err)
	}
	if _, err = runTrashCtl(t, "backfill", "pause"); err == nil || !strings.Contains(err.Error(), "not started") {
		t.Fatalf("pause before start = %v", err)
	}

	// 让清理器启动一次（无存量墓碑也会建立状态）。
	if _, err = trash.NewBackfill(platform, 4000).Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	out, err = runTrashCtl(t, "backfill", "status", "--json")
	var st trash.Status
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || !st.Started {
		t.Fatalf("status --json = %q, %v", out, err)
	}

	out, err = runTrashCtl(t, "backfill", "pause", "--reason", "restore check")
	if err != nil || !strings.Contains(out, "paused") {
		t.Fatalf("pause = %q, %v", out, err)
	}
	if _, err = runTrashCtl(t, "backfill", "pause"); err != nil {
		t.Fatalf("pausing twice must be idempotent: %v", err)
	}
	if out, err = runTrashCtl(t, "backfill", "resume"); err != nil || strings.Contains(out, "stage: paused") {
		t.Fatalf("resume = %q, %v", out, err)
	}
	if _, err = runTrashCtl(t, "backfill", "resume"); err == nil {
		t.Fatal("resume while running must be rejected")
	}
	if _, err = runTrashCtl(t, "backfill", "abort"); err == nil || !strings.Contains(err.Error(), "--confirm") {
		t.Fatalf("abort without --confirm = %v", err)
	}
	if out, err = runTrashCtl(t, "backfill", "abort", "--confirm"); err != nil || !strings.Contains(out, "aborted") {
		t.Fatalf("abort = %q, %v", out, err)
	}
	var by string
	if err = platform.QueryRow(t.Context(), `SELECT detail->>'by' FROM audit_logs WHERE action='trash.backfill.aborted'`).Scan(&by); err != nil || by != "ctl" {
		t.Fatalf("audit actor = %q, %v", by, err)
	}
}
