package collections_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 迁移 0223–0226 的 up / down / up 往返：down 不丢集合数据（挪到回滚 schema），再次 up 原样接回，
// 触发器、策略与函数一并重建，服务层仍能正常读写。
func TestMigrationRoundTripKeepsCollectionData(t *testing.T) {
	h, dsn := newHarnessAt(t, 226)
	h.mustDeclare(appA, 1, nil)
	rec := h.mustInsert(appA, h.m1, "rt-1", `{"title":"往返","status":"open","code":"RT-1"}`, dc.VisibilityApp, nil)
	h.mustInsert(appA, h.m1, "rt-2", taskOpen, dc.VisibilityOwner, nil)

	scalar := func(q string) int {
		t.Helper()
		var n int
		if err := h.platform.Pool.QueryRow(h.ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	admin, err := pgx.Connect(h.ctx, dsn) // 回滚 schema 只对迁移角色 / 超级用户可读
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(h.ctx) }()
	for round := 0; round < 2; round++ {
		testdb.MigrateTo(t, dsn, 222)
		if n := scalar(`SELECT count(*) FROM pg_class WHERE relname LIKE 'collection\_%' AND relnamespace = 'integration'::regnamespace`); n != 0 {
			t.Fatalf("round %d: %d collection relations remain in integration after down", round, n)
		}
		if n := scalar(`SELECT count(*) FROM pg_proc WHERE proname LIKE 'urmail\_collection\_%'`); n != 0 {
			t.Fatalf("round %d: functions remain after down", round)
		}
		if n := scalar(`SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'collection\_%' AND NOT tgisinternal`); n != 0 {
			t.Fatalf("round %d: triggers remain after down", round)
		}
		var parked int
		if err := admin.QueryRow(h.ctx, `SELECT count(*) FROM urmail_collections_rollback.collection_records`).Scan(&parked); err != nil || parked != 2 {
			t.Fatalf("round %d: rollback schema holds %d records, want 2 (%v)", round, parked, err)
		}
		testdb.MigrateTo(t, dsn, 226)
		if n := scalar(`SELECT count(*) FROM integration.collection_records`); n != 2 {
			t.Fatalf("round %d: %d records after re-up, want 2", round, n)
		}
		if n := scalar(`SELECT count(*) FROM pg_namespace WHERE nspname = 'urmail_collections_rollback'`); n != 0 {
			t.Fatalf("round %d: rollback schema should be dropped once empty", round)
		}
		if n := scalar(`SELECT record_count::int FROM integration.collection_usage`); n != 2 {
			t.Fatalf("round %d: usage = %d", round, n)
		}
	}
	// 往返之后：RLS、触发器、唯一键、幂等账本都仍然有效。
	if _, err := h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", rec.ID); err != nil {
		t.Fatalf("shared record must be readable after the round trip: %v", err)
	}
	_, err = h.insert(appA, h.m2, "rt-3", `{"title":"重复","status":"open","code":"RT-1"}`, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeUniqueViolation)
	again, err := h.insert(appA, h.m1, "rt-1", `{"title":"往返","status":"open","code":"RT-1"}`, dc.VisibilityApp, nil)
	if err != nil || !again.Replayed || again.ID != rec.ID {
		t.Fatalf("idempotency ledger must survive: %v %+v", err, again)
	}
	if n := scalar(`SELECT count(*) FROM pg_proc WHERE proname LIKE 'urmail\_collection\_%'`); n != 6 {
		t.Fatalf("collection functions after re-up: %d, want 6", n)
	}
}

// pg_dump → pg_restore 往返后，集合数据（jsonb、槽位列、唯一键、用量、定义）可读，
// 服务层查询、唯一约束与配额照常工作。
func TestPgDumpRestoreKeepsCollectionsReadable(t *testing.T) {
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("native database tools unavailable")
		}
	}
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	for i, doc := range []string{
		`{"title":"A","status":"open","amount":10,"code":"D-1"}`,
		`{"title":"B","status":"done","amount":20,"code":"D-2","due":"2026-03-01T00:00:00Z"}`,
	} {
		h.mustInsert(appA, h.m1, "dump-"+string(rune('a'+i)), doc, dc.VisibilityApp, nil)
	}
	h.mustInsert(appA, h.m1, "dump-owner", `{"title":"私有","status":"open"}`, dc.VisibilityOwner, nil)

	source := h.platform.Pool.Config().ConnString()
	archive := filepath.Join(t.TempDir(), "collections.dump")
	if out, err := nativeTool(t, "pg_dump", source, "--format=custom", "--file", archive).CombinedOutput(); err != nil {
		t.Skipf("pg_dump unavailable or incompatible: %v\n%s", err, out)
	}

	// 在同一个集群里建一个空库作为恢复目标。
	maintenance, err := url.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	name := "urmail_fixture_restore_" + hex.EncodeToString(suffix[:])
	maintenance.Path = "/postgres"
	admin, err := pgx.Connect(h.ctx, maintenance.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// t.Context() 在 Cleanup 运行前已取消，这里必须用独立的上下文。
		bg := context.Background()
		_, _ = admin.Exec(bg, `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()+` WITH (FORCE)`)
		_ = admin.Close(bg)
	})
	if _, err = admin.Exec(h.ctx, `CREATE DATABASE `+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	target := *maintenance
	target.Path = "/" + name
	if out, err := nativeTool(t, "pg_restore", target.String(), "--no-owner", "--exit-on-error", archive).CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v\n%s", err, out)
	}

	pool, err := pgxpool.New(h.ctx, target.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	svc := collections.NewService(pool)
	m2 := h.caller(appA, h.m2)
	n, err := svc.Count(h.ctx, m2, "tasks", nil)
	if err != nil || n != 2 {
		t.Fatalf("restored count (m2 must not see the owner record): %d %v", n, err)
	}
	res, err := svc.Query(h.ctx, m2, "tasks", dc.QuerySpec{
		Filter: []dc.FilterSpec{{Field: "status", Op: dc.OpEq, Value: json.RawMessage(`"done"`)}},
		Sort:   []dc.SortSpec{{Field: "due"}},
	})
	if err != nil || len(res.Records) != 1 {
		t.Fatalf("restored slot-indexed query: %v %+v", err, res)
	}
	var doc map[string]any
	if err = json.Unmarshal(res.Records[0].Data, &doc); err != nil || doc["title"] != "B" || doc["amount"] != float64(20) {
		t.Fatalf("restored jsonb: %v %s", err, res.Records[0].Data)
	}
	agg, err := svc.Aggregate(h.ctx, m2, "tasks", dc.AggregateSpec{Aggregates: []dc.AggregateItem{{Fn: dc.AggSum, Field: "amount", As: "total"}}})
	if err != nil || len(agg.Groups) != 1 || agg.Groups[0]["total"] == nil {
		t.Fatalf("restored aggregate: %v %+v", err, agg)
	}
	// 唯一键、配额计数与触发器在恢复后继续工作。
	_, err = svc.Insert(h.ctx, m2, collections.InsertInput{RequestID: "post-restore", Collection: "tasks", Visibility: dc.VisibilityApp,
		Data: json.RawMessage(`{"title":"C","status":"open","code":"D-1"}`)})
	expectCode(t, err, dc.CodeUniqueViolation)
	_, err = svc.Insert(h.ctx, m2, collections.InsertInput{RequestID: "post-restore-2", Collection: "tasks", Visibility: dc.VisibilityApp,
		Data: json.RawMessage(`{"title":"C","status":"open","code":"D-3"}`)})
	if err != nil {
		t.Fatalf("insert after restore: %v", err)
	}
	var count int64
	if err = pool.QueryRow(h.ctx, `SELECT record_count FROM integration.collection_usage WHERE app_id = $1`, appA).Scan(&count); err != nil || count != 4 {
		t.Fatalf("usage after restore = %d (%v), want 4", count, err)
	}
	// 变更事件在恢复后的库里仍写入 outbox。
	var events int
	if err = pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.outbox_events WHERE event_type = 'collection.notes-app.tasks.created'`).Scan(&events); err != nil || events != 4 {
		t.Fatalf("restored outbox events = %d (%v)", events, err)
	}
}

func nativeTool(t *testing.T, program, dsn string, args ...string) *exec.Cmd {
	t.Helper()
	uri, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	password := ""
	if uri.User != nil {
		password, _ = uri.User.Password()
		uri.User = url.User(uri.User.Username())
	}
	query := uri.Query()
	query.Del("role")
	query.Del("password")
	uri.RawQuery = query.Encode()
	var cmd *exec.Cmd
	if program == "pg_dump" {
		cmd = exec.CommandContext(t.Context(), program, append(args, "--dbname", uri.String())...)
	} else {
		cmd = exec.CommandContext(t.Context(), program, append([]string{"--dbname", uri.String()}, args...)...)
	}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "PGPASSWORD=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	if password != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
	}
	return cmd
}
