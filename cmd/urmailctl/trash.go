package main

// M5 / 2.7.0 — `urmailctl trash backfill`：存量墓碑清理器（TrashBackfill）的运维入口（设计 §9.3.1，T4）。
//
// 命令面（冻结，见附录 C.1·T8-启动）：
//
//	urmailctl trash backfill status|pause|resume|abort
//
// status 只输出聚合（阶段 / 计数 / 涉及邮箱数 / 最早与最晚清理时刻），不包含日历或联系人内容。
// 状态变更都经 trash.Backfill 在同一事务里完成并写审计，操作者记为 "ctl"。

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// trashOpenBackfill 打开平台库并构造 Backfill；测试替换它以注入隔离的测试库。
var trashOpenBackfill = func(ctx context.Context) (*trash.Backfill, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("load configuration: %w", err)
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return nil, nil, fmt.Errorf("open platform database: %w", err)
	}
	return trash.NewBackfill(pool, cfg.TrashBackfillRowsPerSec), pool.Close, nil
}

const trashUsage = `urmailctl trash — trash / legacy tombstone maintenance (2.7.0)

Usage:
  urmailctl trash backfill status [--json]
      Show the TrashBackfill stage (stamp|wait|purge|done|paused|aborted),
      visible / to-purge counts, affected mailboxes and earliest / latest purge time.
  urmailctl trash backfill pause [--reason TEXT]
      Stop stamping and purging immediately (current batch commits first).
  urmailctl trash backfill resume
      Continue from the stage before the pause (required after an automatic
      pause caused by a backup restore or repeated batch errors).
  urmailctl trash backfill abort --confirm
      Stop for good: already stamped legacy_expired rows keep staying hidden
      but are never purged (back to the pre-upgrade "tombstones kept" state).
      Irreversible; --confirm is required.

Tuning (environment):
  URMAIL_TRASH_BACKFILL_ROWS_PER_SEC   stamp throughput cap (default 4000)
`

func runTrash(ctx context.Context, args []string) error {
	return runTrashTo(ctx, os.Stdout, args)
}

func runTrashTo(ctx context.Context, out io.Writer, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl trash backfill <status|pause|resume|abort> [OPTIONS] (see urmailctl trash --help)")
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, trashUsage)
		return err
	case "backfill":
		return runTrashBackfill(ctx, out, args[1:])
	default:
		return fmt.Errorf("unknown trash subcommand %q (expected backfill)", args[0])
	}
}

func runTrashBackfill(ctx context.Context, out io.Writer, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl trash backfill <status|pause|resume|abort> [OPTIONS]")
	}
	verb := args[0]
	switch verb {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, trashUsage)
		return err
	case "status", "pause", "resume", "abort":
	default:
		return fmt.Errorf("unknown trash backfill subcommand %q (expected status, pause, resume or abort)", verb)
	}

	fs := flag.NewFlagSet("trash backfill "+verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		asJSON  *bool
		reason  *string
		confirm *bool
	)
	switch verb {
	case "status":
		asJSON = fs.Bool("json", false, "output JSON")
	case "pause":
		reason = fs.String("reason", "", "reason recorded in the audit log")
	case "abort":
		confirm = fs.Bool("confirm", false, "confirm the irreversible abort (required)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, werr := io.WriteString(out, trashUsage)
			return werr
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if verb == "abort" && !*confirm {
		return errors.New("abort is irreversible: re-run with --confirm")
	}

	bf, closeFn, err := trashOpenBackfill(ctx)
	if err != nil {
		return err
	}
	if closeFn != nil {
		defer closeFn()
	}
	actorCtx := trash.WithActor(ctx, "ctl")
	switch verb {
	case "pause":
		why := ""
		if reason != nil {
			why = *reason
		}
		if err = bf.Pause(actorCtx, why); err != nil {
			return trashCtlError(err)
		}
	case "resume":
		if err = bf.Resume(actorCtx); err != nil {
			return trashCtlError(err)
		}
	case "abort":
		if err = bf.Abort(actorCtx); err != nil {
			return trashCtlError(err)
		}
	}
	st, err := bf.Status(ctx)
	if err != nil {
		return err
	}
	return printTrashStatus(out, st, asJSON != nil && *asJSON)
}

func trashCtlError(err error) error {
	switch {
	case errors.Is(err, trash.ErrNotStarted):
		return errors.New("trash backfill has not started yet (urmaild starts it after the upgrade)")
	case errors.Is(err, trash.ErrBadState):
		return errors.New("the requested action does not apply to the current trash backfill stage (see: urmailctl trash backfill status)")
	default:
		return err
	}
}

func printTrashStatus(out io.Writer, st trash.Status, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	if !st.Started {
		_, err := fmt.Fprintln(out, "stage: not started")
		return err
	}
	ts := func(t *time.Time) string {
		if t == nil || t.IsZero() {
			return "-"
		}
		return t.UTC().Format(time.RFC3339)
	}
	w := &errWriter{w: out}
	stage := string(st.Stage)
	if st.PauseReason != "" {
		stage += " (" + st.PauseReason + ", resumes at " + string(st.ResumeStage) + ")"
	}
	w.printf("stage: %s\n", stage)
	w.printf("started: %s  cutoff: %s  armed at: %s\n", ts(st.T0), ts(st.Cutoff), ts(st.ArmedAt))
	counts, _ := json.Marshal(st.Counts)
	w.printf("counts: %s\n", counts)
	var visible, toPurge, boxes int64
	var earliest, latest *time.Time
	for _, t := range st.Tenants {
		visible += t.Visible
		toPurge += t.ToPurge
		boxes += t.Mailboxes
		if t.EarliestPurge != nil && (earliest == nil || t.EarliestPurge.Before(*earliest)) {
			earliest = t.EarliestPurge
		}
		if t.LatestPurge != nil && (latest == nil || t.LatestPurge.After(*latest)) {
			latest = t.LatestPurge
		}
	}
	w.printf("visible in trash: %d  scheduled to purge: %d  mailboxes: %d  tenants: %d\npurge window: %s .. %s\n",
		visible, toPurge, boxes, len(st.Tenants), ts(earliest), ts(latest))
	return w.err
}
