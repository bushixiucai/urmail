package collections_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
)

func TestQuotaRecordsAndBytes(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, func(d *dc.Declaration) { d.Quota = &dc.Quota{MaxRecords: 3, MaxBytes: 4096} })
	var ids []string
	for i := 0; i < 3; i++ {
		rec := h.mustInsert(appA, h.m1, fmt.Sprintf("q%d", i), fmt.Sprintf(`{"title":"t%d","status":"open","code":"c%d"}`, i, i), dc.VisibilityApp, nil)
		ids = append(ids, rec.ID)
	}
	_, err := h.insert(appA, h.m1, "q-over", `{"title":"t","status":"open"}`, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeQuotaRecords)
	// 软删除释放记录配额。
	if _, err = h.svc.Delete(h.ctx, h.caller(appA, h.m1), collections.DeleteInput{RequestID: "qd", Collection: "tasks", ID: ids[0]}); err != nil {
		t.Fatal(err)
	}
	h.mustInsert(appA, h.m1, "q-again", `{"title":"t","status":"open"}`, dc.VisibilityApp, nil)

	// 字节配额：更新为更大的内容触顶（软删除记录的字节在保留期内仍占用）。
	big := fmt.Sprintf(`{"title":"t","status":"open","note":%q}`, strings.Repeat("x", 4000))
	_, err = h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "qb", Collection: "tasks", ID: ids[1], Data: json.RawMessage(big)})
	expectCode(t, err, dc.CodeQuotaBytes)

	// 管理员调高配额后恢复可写，恢复声明值后再次触顶。
	if err = h.svc.SetQuotaOverride(h.ctx, h.tenant, appA, "tasks", 100, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "qb2", Collection: "tasks", ID: ids[1], Data: json.RawMessage(big)}); err != nil {
		t.Fatalf("after raising the quota: %v", err)
	}
	// 同一份声明再次 reconcile 不会冲掉管理员覆盖。
	h.mustDeclare(appA, 1, func(d *dc.Declaration) { d.Quota = &dc.Quota{MaxRecords: 3, MaxBytes: 4096} })
	infos, err := h.svc.Describe(h.ctx, h.caller(appA, h.m1))
	if err != nil || len(infos) != 1 || infos[0].Usage.MaxRecords != 100 || !infos[0].Usage.QuotaOverriden {
		t.Fatalf("describe: %v %+v", err, infos)
	}
}

func TestBreakingSchemaChangeIsRejected(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityApp, nil)

	// 删除字段 + 提升版本：破坏性。
	_, err := h.declare(appA, 2, func(d *dc.Declaration) {
		d.Schema = json.RawMessage(strings.Replace(tasksSchema, `"note":   {"type": "string"}`, `"extra": {"type": "string"}`, 1))
	})
	expectCode(t, err, dc.CodeBreakingChange)
	if !strings.Contains(err.Error(), "note") {
		t.Fatalf("error should name the offending field: %v", err)
	}
	// 收紧约束。
	_, err = h.declare(appA, 2, func(d *dc.Declaration) {
		d.Schema = json.RawMessage(strings.Replace(tasksSchema, `["open", "done", "later"]`, `["open"]`, 1))
	})
	expectCode(t, err, dc.CodeBreakingChange)
	// 内容变了却没提升版本。
	_, err = h.declare(appA, 1, func(d *dc.Declaration) {
		d.Schema = json.RawMessage(strings.Replace(tasksSchema, `"note":   {"type": "string"}`, `"note": {"type": "string"}, "extra": {"type": "string"}`, 1))
	})
	expectCode(t, err, dc.CodeBreakingChange)
	// 失败的 reconcile 不留半成品：定义仍是 v1。
	var v int
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT schema_version FROM integration.collection_defs WHERE app_id=$1`, appA).Scan(&v); err != nil || v != 1 {
		t.Fatalf("definition changed: %d %v", v, err)
	}
	// 纯增量（新增可选字段 + 提升版本）通过，并保持既有记录可读。
	if _, err = h.declare(appA, 2, func(d *dc.Declaration) {
		d.Schema = json.RawMessage(strings.Replace(tasksSchema, `"note":   {"type": "string"}`, `"note": {"type": "string"}, "extra": {"type": "string"}`, 1))
	}); err != nil {
		t.Fatalf("additive change rejected: %v", err)
	}
	if _, err = h.svc.Query(h.ctx, h.caller(appA, h.m1), "tasks", dc.QuerySpec{}); err != nil {
		t.Fatal(err)
	}
}

func TestDowngradeMakesCollectionReadOnly(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 2, nil)
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityApp, nil)
	if rec.SchemaVersion != 2 {
		t.Fatalf("schema_version = %d", rec.SchemaVersion)
	}
	res, err := h.declare(appA, 1, nil) // 应用回退到旧版本
	if err != nil {
		t.Fatalf("downgrade reconcile: %v", err)
	}
	if len(res.ReadOnly) != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "read-only") {
		t.Fatalf("expected a read-only warning: %+v", res)
	}
	// 读仍然可用，写被拒绝（服务层与数据库触发器双重保证）。
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID); err != nil {
		t.Fatalf("reads must keep working: %v", err)
	}
	_, err = h.insert(appA, h.m1, "r2", taskOpen, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeReadOnly)
	_, err = h.svc.Delete(h.ctx, h.caller(appA, h.m1), collections.DeleteInput{RequestID: "d", Collection: "tasks", ID: rec.ID})
	expectCode(t, err, dc.CodeReadOnly)
	h.asMember(h.tenant, h.m1, func(tx pgx.Tx) {
		_, err := tx.Exec(h.ctx, `UPDATE integration.collection_records SET data = data, version = version + 1 WHERE app_id = $1`, appA)
		if e := pgCode(err); e != "UR004" {
			t.Fatalf("the trigger must enforce read-only, got %v", err)
		}
	})
	// 回到 v2 后恢复读写。
	if _, err = h.declare(appA, 2, nil); err != nil {
		t.Fatal(err)
	}
	h.mustInsert(appA, h.m1, "r3", taskOpen, dc.VisibilityApp, nil)
}

func TestRetiredCollectionIsInaccessibleButKept(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityApp, nil)
	res, err := h.svc.Reconcile(h.ctx, h.tenant, appA, "2.0.0", nil)
	if err != nil || len(res.Retired) != 1 {
		t.Fatalf("retire: %v %+v", err, res)
	}
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID)
	expectCode(t, err, dc.CodeRetired)
	_, err = h.insert(appA, h.m1, "r2", taskOpen, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeRetired)
	h.mustDeclare(appA, 1, nil) // 重新声明后恢复
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID); err != nil {
		t.Fatalf("data must come back: %v", err)
	}
}

func TestIdempotentWriteConcurrent(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	const workers = 12
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)
	replayed := make([]bool, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, err := h.insert(appA, h.m1, "same-request", `{"title":"并发","status":"open","code":"uniq-1"}`, dc.VisibilityApp, nil)
			errs[i] = err
			if rec != nil {
				ids[i], replayed[i] = rec.ID, rec.Replayed
			}
		}()
	}
	wg.Wait()
	first := ""
	fresh := 0
	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if first == "" {
			first = ids[i]
		}
		if ids[i] != first {
			t.Fatalf("workers got different records: %s vs %s", ids[i], first)
		}
		if !replayed[i] {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("exactly one execution expected, got %d", fresh)
	}
	var n int
	if err := h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_records WHERE app_id=$1`, appA).Scan(&n); err != nil || n != 1 {
		t.Fatalf("records = %d (%v)", n, err)
	}
	// 同一个 request_id 换内容：拒绝。
	_, err := h.insert(appA, h.m1, "same-request", `{"title":"不同","status":"open"}`, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeRequestReused)
	// 不同邮箱可以复用同一个 request_id 字面值（账本按邮箱隔离）。
	if _, err = h.insert(appA, h.m2, "same-request", `{"title":"m2","status":"open"}`, dc.VisibilityApp, nil); err != nil {
		t.Fatalf("request ids are per mailbox: %v", err)
	}
	// update / delete 的重放。
	upd := collections.UpdateInput{RequestID: "u-once", Collection: "tasks", ID: first, Data: json.RawMessage(`{"title":"改","status":"done","code":"uniq-1"}`)}
	r1, err := h.svc.Update(h.ctx, h.caller(appA, h.m1), upd)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := h.svc.Update(h.ctx, h.caller(appA, h.m1), upd)
	if err != nil || !r2.Replayed || r2.Version != r1.Version {
		t.Fatalf("update replay: %v %+v", err, r2)
	}
	del := collections.DeleteInput{RequestID: "d-once", Collection: "tasks", ID: first}
	if _, err = h.svc.Delete(h.ctx, h.caller(appA, h.m1), del); err != nil {
		t.Fatal(err)
	}
	d2, err := h.svc.Delete(h.ctx, h.caller(appA, h.m1), del)
	if err != nil || !d2.Replayed || !d2.Deleted {
		t.Fatalf("delete replay: %v %+v", err, d2)
	}
}

func TestUniqueIndexAndOptimisticVersion(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	a := h.mustInsert(appA, h.m1, "u1", `{"title":"a","status":"open","code":"X-1"}`, dc.VisibilityApp, nil)
	_, err := h.insert(appA, h.m2, "u2", `{"title":"b","status":"open","code":"X-1"}`, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeUniqueViolation)
	// owner 记录的唯一域是各自的所有者：不同邮箱可以各有一个，也不会泄漏对方的存在。
	if _, err = h.insert(appA, h.m1, "u3", `{"title":"c","status":"open","code":"P-1"}`, dc.VisibilityOwner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = h.insert(appA, h.m2, "u4", `{"title":"d","status":"open","code":"P-1"}`, dc.VisibilityOwner, nil); err != nil {
		t.Fatalf("owner-scoped uniqueness must not collide across mailboxes: %v", err)
	}
	_, err = h.insert(appA, h.m1, "u5", `{"title":"e","status":"open","code":"P-1"}`, dc.VisibilityOwner, nil)
	expectCode(t, err, dc.CodeUniqueViolation)
	// 删除后释放唯一值。
	if _, err = h.svc.Delete(h.ctx, h.caller(appA, h.m1), collections.DeleteInput{RequestID: "ud", Collection: "tasks", ID: a.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.insert(appA, h.m2, "u6", `{"title":"f","status":"open","code":"X-1"}`, dc.VisibilityApp, nil); err != nil {
		t.Fatalf("unique value must be reusable after deletion: %v", err)
	}
	// 乐观并发。
	rec := h.mustInsert(appA, h.m1, "v1", `{"title":"v","status":"open"}`, dc.VisibilityApp, nil)
	stale := 99
	_, err = h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "v2", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"w","status":"open"}`), IfVersion: &stale})
	expectCode(t, err, dc.CodeVersionConflict)
	cur := 1
	if _, err = h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "v3", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"w","status":"open"}`), IfVersion: &cur}); err != nil {
		t.Fatal(err)
	}
	// 合并更新：null 移除键。
	merged, err := h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "v4", Collection: "tasks", ID: rec.ID, Merge: true, Data: json.RawMessage(`{"amount":7,"title":null}`)})
	expectCode(t, err, dc.CodeSchemaViolation) // title 是必填，被移除应当被拒绝
	_ = merged
	merged, err = h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "v5", Collection: "tasks", ID: rec.ID, Merge: true, Data: json.RawMessage(`{"amount":7}`)})
	var doc map[string]any
	if err != nil || json.Unmarshal(merged.Data, &doc) != nil || doc["amount"] != float64(7) || doc["title"] != "w" {
		t.Fatalf("merge: %v %s", err, merged.Data)
	}
}

func TestChangeEventsGoToOutboxWithoutContent(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	rec := h.mustInsert(appA, h.m1, "e1", `{"title":"机密标题","status":"open"}`, dc.VisibilityApp, nil)
	if _, err := h.svc.Update(h.ctx, h.caller(appA, h.m1), collections.UpdateInput{RequestID: "e2", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"机密标题2","status":"done"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Delete(h.ctx, h.caller(appA, h.m1), collections.DeleteInput{RequestID: "e3", Collection: "tasks", ID: rec.ID}); err != nil {
		t.Fatal(err)
	}
	rows, err := h.platform.Pool.Query(h.ctx, `SELECT event_type, payload::text FROM integration.outbox_events WHERE event_type LIKE 'collection.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var types []string
	for rows.Next() {
		var typ, payload string
		if err = rows.Scan(&typ, &payload); err != nil {
			t.Fatal(err)
		}
		types = append(types, typ)
		if strings.Contains(payload, "机密") || strings.Contains(payload, "open") {
			t.Fatalf("event payload leaks record content: %s", payload)
		}
	}
	want := []string{"collection.notes-app.tasks.created", "collection.notes-app.tasks.updated", "collection.notes-app.tasks.deleted"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", types, want)
	}
}

func TestAdditiveIndexBackfill(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, func(d *dc.Declaration) { d.Indexes = []dc.IndexDecl{{Name: "by_status", Fields: []string{"status"}}} })
	for i := 0; i < 5; i++ {
		h.mustInsert(appA, h.m1, fmt.Sprintf("b%d", i), fmt.Sprintf(`{"title":"t%d","status":"open","amount":%d}`, i, i*10), dc.VisibilityApp, nil)
	}
	// v1：amount 未建索引 → 不能查询。
	_, err := h.svc.Count(h.ctx, h.caller(appA, h.m1), "tasks", []dc.FilterSpec{{Field: "amount", Op: dc.OpRange, Gte: json.RawMessage(`20`)}})
	expectCode(t, err, dc.CodeFieldNotIndexed)
	// v2：新增 amount 索引（纯增量）→ 存量记录回填，随后可查询。
	h.mustDeclare(appA, 2, func(d *dc.Declaration) {
		d.Indexes = []dc.IndexDecl{{Name: "by_status", Fields: []string{"status"}}, {Name: "by_amount", Fields: []string{"amount"}}}
	})
	n, err := h.svc.Count(h.ctx, h.caller(appA, h.m1), "tasks", []dc.FilterSpec{{Field: "amount", Op: dc.OpRange, Gte: json.RawMessage(`20`)}})
	if err != nil || n != 3 {
		t.Fatalf("backfilled count = %d (%v)", n, err)
	}
	var pending []string
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT pending_fields FROM integration.collection_defs WHERE app_id=$1`, appA).Scan(&pending); err != nil || len(pending) != 0 {
		t.Fatalf("pending should be cleared: %v %v", pending, err)
	}
}

func TestPurgeRequiresSuperAdminAndStepUp(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	h.mustInsert(appA, h.m1, "p1", taskOpen, dc.VisibilityApp, nil)
	for _, auth := range []collections.PurgeAuthorization{
		{},
		{ActorUserID: 1, SuperAdmin: true},
		{ActorUserID: 1, StepUpVerified: true},
		{SuperAdmin: true, StepUpVerified: true},
	} {
		_, err := h.svc.PurgeApp(h.ctx, auth, h.tenant, appA)
		expectCode(t, err, dc.CodeForbidden)
	}
	// 卸载 / 停用路径只保留数据：数据仍在。
	var n int
	if err := h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_records WHERE app_id=$1`, appA).Scan(&n); err != nil || n != 1 {
		t.Fatalf("data must still exist: %d %v", n, err)
	}
	res, err := h.svc.PurgeApp(h.ctx, collections.PurgeAuthorization{ActorUserID: 1, SuperAdmin: true, StepUpVerified: true}, h.tenant, appA)
	if err != nil || res.Records != 1 || res.Collections != 1 {
		t.Fatalf("purge: %v %+v", err, res)
	}
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_records WHERE app_id=$1`, appA).Scan(&n); err != nil || n != 0 {
		t.Fatalf("records remain: %d %v", n, err)
	}
}

func TestSearchRespectsVisibilityAndScopes(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	h.mustInsert(appA, h.m1, "s1", `{"title":"季度预算报告","status":"open"}`, dc.VisibilityOwner, nil)
	h.mustInsert(appA, h.m1, "s2", `{"title":"共享预算模板","status":"open"}`, dc.VisibilityApp, nil)
	h.mustInsert(appA, h.m1, "s3", `{"title":"无关内容","status":"open"}`, dc.VisibilityApp, nil)
	hits, err := h.svc.SearchAll(h.ctx, h.tenant, h.m1, "预算", 10, nil)
	if err != nil || len(hits) != 2 {
		t.Fatalf("m1 hits: %v %+v", err, hits)
	}
	hits, err = h.svc.SearchAll(h.ctx, h.tenant, h.m2, "预算", 10, nil)
	if err != nil || len(hits) != 1 || hits[0].Title != "共享预算模板" {
		t.Fatalf("m2 must only see the shared record: %v %+v", err, hits)
	}
	// 没有授予 collections:read 的应用整体被跳过。
	hits, err = h.svc.SearchAll(h.ctx, h.tenant, h.m1, "预算", 10, func(_ context.Context, app string) bool { return false })
	if err != nil || len(hits) != 0 {
		t.Fatalf("scope gate: %v %+v", err, hits)
	}
	// LIKE 通配符被转义：% 不应匹配全部。
	hits, err = h.svc.SearchAll(h.ctx, h.tenant, h.m1, "%", 10, nil)
	if err != nil || len(hits) != 0 {
		t.Fatalf("wildcards must be escaped: %v %+v", err, hits)
	}
	// 其它租户的邮箱搜不到。
	hits, err = h.svc.SearchAll(h.ctx, h.tenant2, h.other, "预算", 10, nil)
	if err != nil || len(hits) != 0 {
		t.Fatalf("cross-tenant search: %v %+v", err, hits)
	}
}

func TestPurgeExpiredHonorsRetention(t *testing.T) {
	now := time.Now()
	h := newHarness(t)
	h.svc = collections.NewService(h.platform.Pool, collections.WithClock(func() time.Time { return now }))
	h.mustDeclare(appA, 1, func(d *dc.Declaration) { days := 10; d.Retention = &dc.Retention{SoftDeleteDays: &days} })
	rec := h.mustInsert(appA, h.m1, "k1", taskOpen, dc.VisibilityApp, nil)
	if _, err := h.svc.Delete(h.ctx, h.caller(appA, h.m1), collections.DeleteInput{RequestID: "kd", Collection: "tasks", ID: rec.ID}); err != nil {
		t.Fatal(err)
	}
	n, err := h.svc.PurgeExpired(h.ctx)
	if err != nil || n != 0 {
		t.Fatalf("still within retention: %d %v", n, err)
	}
	h.svc = collections.NewService(h.platform.Pool, collections.WithClock(func() time.Time { return now.Add(11 * 24 * time.Hour) }))
	n, err = h.svc.PurgeExpired(h.ctx)
	if err != nil || n != 1 {
		t.Fatalf("expired: %d %v", n, err)
	}
	var bytes int64
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT byte_count FROM integration.collection_usage WHERE app_id=$1`, appA).Scan(&bytes); err != nil || bytes != 0 {
		t.Fatalf("bytes must be released after purge: %d %v", bytes, err)
	}
}
