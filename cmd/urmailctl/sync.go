package main

// M5 / 2.7.0 — `urmailctl sync`：可写来源同步引擎的运维入口（T8 骨架 + T2 实现）。
//
// 冻结的命令面见 docs/urmailcn-m5-writable-sources-sync-design.md 附录 C.0.5 / C.1·T8-启动。
// 输出只含聚合计数（链路状态分布、出站队列深度、死信数、调度锁），不含日历 / 联系人内容。
//
//	urmailctl sync status
//	urmailctl sync pause  --all | --plugin <id> | --mailbox <addr> | --scheduling
//	urmailctl sync resume --all | --plugin <id> | --mailbox <addr> | --scheduling
//	urmailctl sync disable-writable

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	syncengine "github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
)

// 实例级开关的环境变量名（冻结，见设计文档 C.0.5 / §22）。实际读取集中在 internal/config
// （`urmailctl status` 与 `sync status` 经 config.Load 展示）；这里的名字只用于帮助文本与回退展示，默认均为关闭。
const (
	envSyncWritableEnabled = "URMAIL_SYNC_WRITABLE_ENABLED"
	envSyncContactsWrite   = "URMAIL_SYNC_CONTACTS_WRITABLE"
)

// syncCtl 是 sync 子命令依赖的引擎运维面（测试注入假实现）。
type syncCtl interface {
	CtlStatus(ctx context.Context) (syncengine.CtlStatus, error)
	CtlPause(ctx context.Context, scope syncengine.CtlScope, pause bool, reason string) (int, error)
	CtlDisableWritable(ctx context.Context, exportDir string) (int, error)
}

// syncOpenCtl 打开平台库并构造只用于运维的引擎实例；测试替换它。
var syncOpenCtl = func(ctx context.Context) (syncCtl, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("load configuration: %w", err)
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return nil, nil, fmt.Errorf("open platform database: %w", err)
	}
	eng, err := syncengine.New(syncengine.Config{
		Pool:    pool,
		Factory: syncengine.UnavailableFactory{},
		Audit:   syncengine.PGAuditor{Pool: pool},
		Notify:  syncengine.PGNotifier{Pool: pool},
		Switches: func() syncengine.Switches {
			return syncengine.Switches{Writable: cfg.SyncWritableEnabled, ContactsWritable: cfg.SyncContactsWritable}
		},
	})
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	return eng, pool.Close, nil
}

const syncUsage = `urmailctl sync — writable sources & two-way sync operations (2.7.0)

Usage:
  urmailctl sync status [--json]
      Show instance switches, link state distribution, outbox depth, dead letters
      and scheduling locks.
  urmailctl sync pause  (--all | --plugin <id> | --mailbox <addr> | --scheduling) [--reason TEXT]
      Stop outbound writes for the selected scope. --scheduling pauses only
      scheduling-class (attendee-bearing) edits; personal events keep syncing.
  urmailctl sync resume (--all | --plugin <id> | --mailbox <addr> | --scheduling)
      Undo a previous pause for the same scope.
  urmailctl sync disable-writable [--export-dir DIR] [--confirm]
      Rollback preparation: set every link to direction=pull and export the
      outbox / conflict area before downgrading the binary.

Switches (environment, default off):
  ` + envSyncWritableEnabled + `   instance-level master switch (L0)
  ` + envSyncContactsWrite + `   allow contacts links to become writable
`

// syncSwitchLines 返回 `urmailctl status` / `sync status` 展示的两个开关行。
// getenv 可注入以便测试；未设置或无法解析一律视为关闭（fail-closed）。
func syncSwitchLines(getenv func(string) string) []string {
	return []string{
		fmt.Sprintf("sync writable (%s): %s", envSyncWritableEnabled, onOff(parseSwitch(getenv(envSyncWritableEnabled)))),
		fmt.Sprintf("sync contacts writable (%s): %s", envSyncContactsWrite, onOff(parseSwitch(getenv(envSyncContactsWrite)))),
	}
}

// syncSwitchLinesFor 是按已加载配置展示开关的版本（`urmailctl status` 使用，来源是 internal/config）。
func syncSwitchLinesFor(writable, contacts bool) []string {
	return []string{
		fmt.Sprintf("sync writable (%s): %s", envSyncWritableEnabled, onOff(writable)),
		fmt.Sprintf("sync contacts writable (%s): %s", envSyncContactsWrite, onOff(contacts)),
	}
}

func parseSwitch(raw string) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	return err == nil && v
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func runSync(ctx context.Context, args []string) error {
	return runSyncTo(ctx, os.Stdout, args)
}

func runSyncTo(ctx context.Context, out io.Writer, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl sync <status|pause|resume|disable-writable> [OPTIONS] (see urmailctl sync --help)")
	}

	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, syncUsage)
		return err
	case "status":
		return runSyncStatus(ctx, out, args[1:])
	case "pause":
		return runSyncPauseResume(ctx, out, "pause", args[1:])
	case "resume":
		return runSyncPauseResume(ctx, out, "resume", args[1:])
	case "disable-writable":
		return runSyncDisableWritable(ctx, out, args[1:])
	default:
		return fmt.Errorf("unknown sync subcommand %q (expected status, pause, resume or disable-writable)", args[0])
	}
}

func newSyncFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// parseSyncFlags 解析标志；-h/--help 打印帮助并返回 (true, nil)。
func parseSyncFlags(fs *flag.FlagSet, out io.Writer, args []string) (helped bool, err error) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, werr := io.WriteString(out, syncUsage)
			return true, werr
		}
		return false, err
	}
	if fs.NArg() > 0 {
		return false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return false, nil
}

func runSyncStatus(ctx context.Context, out io.Writer, args []string) error {
	fs := newSyncFlagSet("sync status")
	asJSON := fs.Bool("json", false, "output JSON")
	if helped, err := parseSyncFlags(fs, out, args); helped || err != nil {
		return err
	}
	ctl, closeFn, err := syncOpenCtl(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	st, err := ctl.CtlStatus(ctx)
	if err != nil {
		return fmt.Errorf("read sync status: %w", err)
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	w := &errWriter{w: out}
	for _, line := range syncSwitchLinesFor(st.WritableEnabled, st.ContactsWritableEnabled) {
		w.printf("%s\n", line)
	}
	printCounts := func(title string, m map[string]int) {
		if len(m) == 0 {
			w.printf("%s: none\n", title)
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
		}
		w.printf("%s: %s\n", title, strings.Join(parts, " "))
	}
	printCounts("links (writable) by state", st.LinksByState)
	printCounts("links by direction", st.LinksByDirection)
	printCounts("outbox by status", st.OutboxByStatus)
	w.printf("dead letters: %d\n", st.DeadLetters)
	w.printf("unresolved conflicts: %d\n", st.UnresolvedConflicts)
	printCounts("scheduling locks", st.SchedulingLocks)
	w.printf("oldest pending outbox age: %ds\n", st.OldestPendingSeconds)
	return w.err
}

// errWriter 记住第一次写入错误（之后的写入变为空操作），让逐行输出的命令在结尾统一返回写入错误。
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, a ...any) {
	if e.err != nil {
		return
	}
	_, e.err = fmt.Fprintf(e.w, format, a...)
}

// syncScope 是 pause / resume 的目标范围，四选一。
type syncScope struct {
	All        bool
	Plugin     string
	Mailbox    string
	Scheduling bool
}

func (s syncScope) count() int {
	n := 0
	if s.All {
		n++
	}
	if s.Plugin != "" {
		n++
	}
	if s.Mailbox != "" {
		n++
	}
	if s.Scheduling {
		n++
	}
	return n
}

func runSyncPauseResume(ctx context.Context, out io.Writer, verb string, args []string) error {
	fs := newSyncFlagSet("sync " + verb)
	var scope syncScope
	fs.BoolVar(&scope.All, "all", false, "apply to every writable link on this instance")
	fs.StringVar(&scope.Plugin, "plugin", "", "apply to every link bound to this plugin id")
	fs.StringVar(&scope.Mailbox, "mailbox", "", "apply to every link of this mailbox address")
	fs.BoolVar(&scope.Scheduling, "scheduling", false, "apply to scheduling-class (attendee-bearing) edits only")
	reason := fs.String("reason", "", "reason recorded in the audit log")
	if helped, err := parseSyncFlags(fs, out, args); helped || err != nil {
		return err
	}
	scope.Plugin = strings.TrimSpace(scope.Plugin)
	scope.Mailbox = strings.TrimSpace(scope.Mailbox)
	if n := scope.count(); n != 1 {
		return fmt.Errorf("sync %s requires exactly one of --all, --plugin <id>, --mailbox <addr>, --scheduling (got %d)", verb, n)
	}
	if verb == "resume" && strings.TrimSpace(*reason) != "" {
		return fmt.Errorf("sync resume does not take --reason")
	}
	ctl, closeFn, err := syncOpenCtl(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	n, err := ctl.CtlPause(ctx, syncengine.CtlScope{All: scope.All, Plugin: scope.Plugin, Mailbox: scope.Mailbox, Scheduling: scope.Scheduling}, verb == "pause", *reason)
	if err != nil {
		return fmt.Errorf("sync %s: %w", verb, err)
	}
	what := "links"
	if scope.Scheduling {
		what = "links (scheduling lock)"
	}
	_, err = fmt.Fprintf(out, "sync %s: %d %s affected\n", verb, n, what)
	return err
}

func runSyncDisableWritable(ctx context.Context, out io.Writer, args []string) error {
	fs := newSyncFlagSet("sync disable-writable")
	exportDir := fs.String("export-dir", "", "private directory to export the outbox and conflict area to before disabling")
	confirm := fs.Bool("confirm", false, "confirm the rollback preparation (required)")
	if helped, err := parseSyncFlags(fs, out, args); helped || err != nil {
		return err
	}
	if !*confirm {
		return errors.New("sync disable-writable switches every writable link back to read-only (direction=pull) and drops pending outbound edits; re-run with --confirm")
	}
	ctl, closeFn, err := syncOpenCtl(ctx)
	if err != nil {
		return err
	}
	defer closeFn()
	n, err := ctl.CtlDisableWritable(ctx, strings.TrimSpace(*exportDir))
	if err != nil {
		return fmt.Errorf("sync disable-writable: %w", err)
	}
	_, err = fmt.Fprintf(out, "sync disable-writable: %d links switched to direction=pull\n", n)
	return err
}
