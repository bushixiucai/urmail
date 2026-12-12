package sched

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/testdb"
)

// 0269 up→down→up：down 还原 0268 的守卫函数（不再放行 partstat 覆盖键）、撤销 notify_plan 列与通知类型；
// 再次 up 恢复。整个过程在一个事务里，结束即回滚，不改动夹具。
func TestMigration0269RoundTripPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 269)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err = conn.Exec(ctx, `SET ROLE urmail_migrate`); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	run := func(file string) {
		t.Helper()
		raw, err := os.ReadFile("../../../../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	state := func() (guardHasPartstat, hasPlan bool, types int) {
		t.Helper()
		var src string
		if err := tx.QueryRow(ctx, `SELECT prosrc FROM pg_proc WHERE oid='workspace.sync_sched_guard()'::regprocedure`).Scan(&src); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='workspace' AND table_name='sync_confirmations' AND column_name='notify_plan')`).Scan(&hasPlan); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.notification_types WHERE source_app='core:calendar' AND type_id LIKE 'sync.%'`).Scan(&types); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(src, "partstat"), hasPlan, types
	}
	if g, p, n := state(); !g || !p || n != 4 {
		t.Fatalf("after up: partstat=%v plan=%v types=%d", g, p, n)
	}
	run("0269_workspace_sync_sched_instance_rsvp.down.sql")
	if g, p, n := state(); g || p || n != 0 {
		t.Fatalf("after down: partstat=%v plan=%v types=%d", g, p, n)
	}
	run("0269_workspace_sync_sched_instance_rsvp.up.sql")
	if g, p, n := state(); !g || !p || n != 4 {
		t.Fatalf("after re-up: partstat=%v plan=%v types=%d", g, p, n)
	}
}
