package collections_test

import (
	"encoding/json"
	"fmt"
	"testing"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const taskOpen = `{"title":"买牛奶","status":"open","amount":5}`

func TestCreateAndReadOwnRecord(t *testing.T) {
	h := newHarness(t)
	res, err := h.declare(appA, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 {
		t.Fatalf("reconcile result: %+v", res)
	}
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, "", nil)
	if rec.Visibility != dc.VisibilityOwner || rec.Version != 1 || rec.OwnerMailboxID != h.m1 {
		t.Fatalf("record: %+v", rec)
	}
	got, err := h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err = json.Unmarshal(got.Data, &data); err != nil || data["title"] != "买牛奶" {
		t.Fatalf("data: %s %v", got.Data, err)
	}
}

// owner 可见性：其它邮箱（同应用、同租户）读 / 改 / 删 / 查询 / 统计全部拒绝；跨租户、跨应用同样不可见。
func TestOwnerVisibilityDenyPaths(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	h.mustDeclare(appB, 1, nil)
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityOwner, nil)

	m2 := h.caller(appA, h.m2)
	_, err := h.svc.Get(h.ctx, m2, "tasks", rec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)
	_, err = h.svc.Update(h.ctx, m2, collections.UpdateInput{RequestID: "u1", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"x","status":"done"}`)})
	expectCode(t, err, dc.CodeRecordNotFound)
	_, err = h.svc.Delete(h.ctx, m2, collections.DeleteInput{RequestID: "d1", Collection: "tasks", ID: rec.ID})
	expectCode(t, err, dc.CodeRecordNotFound)
	page, err := h.svc.Query(h.ctx, m2, "tasks", dc.QuerySpec{})
	if err != nil || len(page.Records) != 0 {
		t.Fatalf("m2 must see nothing: %v %+v", err, page)
	}
	if n, err := h.svc.Count(h.ctx, m2, "tasks", nil); err != nil || n != 0 {
		t.Fatalf("count leaks: %d %v", n, err)
	}
	agg, err := h.svc.Aggregate(h.ctx, m2, "tasks", dc.AggregateSpec{Aggregates: []dc.AggregateItem{{Fn: dc.AggCount}}})
	if err != nil || len(agg.Groups) != 1 || agg.Groups[0]["count"] != int64(0) {
		t.Fatalf("aggregate leaks: %v %+v", err, agg)
	}
	// 另一个应用即使有同名集合，也读不到 appA 的数据（应用隔离）。
	_, err = h.svc.Get(h.ctx, h.caller(appB, h.m1), "tasks", rec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)
	// 其它租户的邮箱：应用定义在该租户下不存在 / 不可见。
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.other), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
	// 记录没有被动过。
	own, err := h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID)
	if err != nil || own.Version != 1 {
		t.Fatalf("record changed: %v %+v", err, own)
	}
}

// app 可见性：应用启用范围内的成员共享读写；范围外 / 停用的应用 / 其它租户拒绝。
func TestAppVisibilityRespectsEnablementScope(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityApp, nil)

	for _, m := range []int64{h.m1, h.m2, h.m3} {
		if _, err := h.svc.Get(h.ctx, h.caller(appA, m), "tasks", rec.ID); err != nil {
			t.Fatalf("mailbox %d should read an app record: %v", m, err)
		}
	}
	// 共享写：另一个成员可以更新。
	upd, err := h.svc.Update(h.ctx, h.caller(appA, h.m2), collections.UpdateInput{RequestID: "u1", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"改","status":"done"}`)})
	if err != nil || upd.Version != 2 {
		t.Fatalf("shared update: %v %+v", err, upd)
	}
	// 把应用的启用范围收窄到部门：m3 不在部门内，立即不可见；m1/m2 不受影响。
	access := plugin.NewPGWorkspaceAccessStore(h.platform.Pool)
	if _, err = access.SetAppPolicy(h.ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: appA, VisibilityMode: plugin.VisibilityDepartments, DepartmentIDs: []int64{h.dept}}); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
	_, err = h.insert(appA, h.m3, "r-m3", taskOpen, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeCollectionNotFound)
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", rec.ID); err != nil {
		t.Fatalf("m2 is still inside the scope: %v", err)
	}
	// 拒绝名单优先：拒绝 m1 所在群组后 m1 也不可见。
	if _, err = access.SetAppPolicy(h.ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: appA, VisibilityMode: plugin.VisibilityAll, DeniedGroupIDs: []int64{h.grp}}); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", rec.ID); err != nil {
		t.Fatalf("m3 is not denied: %v", err)
	}
	// 应用停用：所有成员不可见（数据保留）。
	h.exec(`UPDATE integration.plugins SET enabled=false WHERE id=$1`, appA)
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
	var n int
	h.exec(`UPDATE integration.plugins SET enabled=true WHERE id=$1`, appA)
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_records WHERE app_id=$1`, appA).Scan(&n); err != nil || n != 1 {
		t.Fatalf("data must survive disablement: %d %v", n, err)
	}
	// 其它租户的邮箱读不到。
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.other), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
}

// scoped 可见性：覆盖该范围的成员可读写；范围外成员拒绝；成员离开范围后立即失去访问（按当前范围重算）。
func TestScopedVisibilityFollowsCurrentMembership(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	scope := &collections.Scope{Kind: dc.ScopeDepartment, Ref: h.dept}
	rec := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityScoped, scope)
	if rec.Scope == nil || rec.Scope.Ref != h.dept {
		t.Fatalf("scope: %+v", rec)
	}
	if _, err := h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", rec.ID); err != nil {
		t.Fatalf("department member must read: %v", err)
	}
	_, err := h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", rec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)
	_, err = h.svc.Update(h.ctx, h.caller(appA, h.m3), collections.UpdateInput{RequestID: "u3", Collection: "tasks", ID: rec.ID, Data: json.RawMessage(`{"title":"x","status":"done"}`)})
	expectCode(t, err, dc.CodeRecordNotFound)
	// m3 不在部门内，不能创建属于该部门的 scoped 记录（RLS WITH CHECK）。
	_, err = h.insert(appA, h.m3, "r3", taskOpen, dc.VisibilityScoped, scope)
	expectCode(t, err, dc.CodeForbidden)
	// 域名范围：m1/m2 属于 d1，m3 属于 d2。
	domRec := h.mustInsert(appA, h.m1, "r-dom", `{"title":"域名","status":"open"}`, dc.VisibilityScoped, &collections.Scope{Kind: dc.ScopeDomain, Ref: h.d1})
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", domRec.ID); err != nil {
		t.Fatalf("domain member must read: %v", err)
	}
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", domRec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)
	// 群组范围：只有 m1 在群组内。
	grpRec := h.mustInsert(appA, h.m1, "r-grp", `{"title":"群组","status":"open"}`, dc.VisibilityScoped, &collections.Scope{Kind: dc.ScopeGroup, Ref: h.grp})
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", grpRec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)

	// m2 离开部门：不再能读（当前范围重算，而不是创建时的快照）。
	h.exec(`DELETE FROM identity.department_members WHERE department_id=$1 AND mailbox_id=$2`, h.dept, h.m2)
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", rec.ID)
	expectCode(t, err, dc.CodeRecordNotFound)
	// m3 加入部门：随即可读。
	h.exec(`INSERT INTO identity.department_members(department_id,mailbox_id) VALUES($1,$2)`, h.dept, h.m3)
	if _, err = h.svc.Get(h.ctx, h.caller(appA, h.m3), "tasks", rec.ID); err != nil {
		t.Fatalf("new member must read: %v", err)
	}
	// 其它租户读不到。
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.other), "tasks", rec.ID)
	expectCode(t, err, dc.CodeCollectionNotFound)
}

// 邮箱删除：owner 记录软删除（不再可读、释放配额），app / scoped 记录保留。
func TestMailboxDeletionSoftDeletesOwnerRecords(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	own := h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityOwner, nil)
	shared := h.mustInsert(appA, h.m1, "r2", `{"title":"共享","status":"open"}`, dc.VisibilityApp, nil)
	h.exec(`UPDATE mailboxes SET status='deleted' WHERE id=$1`, h.m1)

	var deleted, live int
	if err := h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FILTER (WHERE deleted_at IS NOT NULL), count(*) FILTER (WHERE deleted_at IS NULL) FROM integration.collection_records WHERE app_id=$1`, appA).Scan(&deleted, &live); err != nil {
		t.Fatal(err)
	}
	if deleted != 1 || live != 1 {
		t.Fatalf("deleted=%d live=%d", deleted, live)
	}
	if _, err := h.svc.Get(h.ctx, h.caller(appA, h.m2), "tasks", shared.ID); err != nil {
		t.Fatalf("shared record must survive the creator's deletion: %v", err)
	}
	var count int64
	if err := h.platform.Pool.QueryRow(h.ctx, `SELECT record_count FROM integration.collection_usage WHERE app_id=$1`, appA).Scan(&count); err != nil || count != 1 {
		t.Fatalf("usage should have been released: %d %v", count, err)
	}
	_ = own
	// 保留期后物理清除。
	h.exec(`UPDATE integration.collection_records SET deleted_at = now() - interval '40 days' WHERE app_id=$1 AND deleted_at IS NOT NULL`, appA)
	n, err := h.svc.PurgeExpired(h.ctx)
	if err != nil || n != 1 {
		t.Fatalf("PurgeExpired: %d %v", n, err)
	}
}

func TestQueryRequiresIndexedFields(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityApp, nil)
	c := h.caller(appA, h.m1)
	_, err := h.svc.Query(h.ctx, c, "tasks", dc.QuerySpec{Filter: []dc.FilterSpec{{Field: "title", Op: dc.OpEq, Value: json.RawMessage(`"买牛奶"`)}}})
	expectCode(t, err, dc.CodeFieldNotIndexed)
	_, err = h.svc.Query(h.ctx, c, "tasks", dc.QuerySpec{Sort: []dc.SortSpec{{Field: "note"}}})
	expectCode(t, err, dc.CodeFieldNotIndexed)
	_, err = h.svc.Count(h.ctx, c, "tasks", []dc.FilterSpec{{Field: "nope", Op: dc.OpEq, Value: json.RawMessage(`1`)}})
	expectCode(t, err, dc.CodeFieldNotIndexed)
	_, err = h.svc.Aggregate(h.ctx, c, "tasks", dc.AggregateSpec{GroupBy: []string{"title"}, Aggregates: []dc.AggregateItem{{Fn: dc.AggCount}}})
	expectCode(t, err, dc.CodeFieldNotIndexed)
	// 没有声明的集合。
	_, err = h.svc.Query(h.ctx, c, "ghost", dc.QuerySpec{})
	expectCode(t, err, dc.CodeCollectionNotFound)
}

func TestSchemaValidationOnWrite(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, nil)
	for i, bad := range []string{`{"title":"x"}`, `{"title":"x","status":"nope"}`, `{"title":"x","status":"open","zzz":1}`, `{"title":"x","status":"open","amount":-3}`, `not json`} {
		_, err := h.insert(appA, h.m1, fmt.Sprintf("bad-%d", i), bad, "", nil)
		expectCode(t, err, dc.CodeSchemaViolation)
	}
	// 集合未允许的可见性。
	h.mustDeclare(appB, 1, func(d *dc.Declaration) { d.Visibility = []dc.Visibility{dc.VisibilityOwner} })
	_, err := h.insert(appB, h.m1, "vis", taskOpen, dc.VisibilityApp, nil)
	expectCode(t, err, dc.CodeVisibilityNotAllowed)
	// scoped 缺 scope。
	_, err = h.insert(appA, h.m1, "noscope", taskOpen, dc.VisibilityScoped, nil)
	expectCode(t, err, dc.CodeInvalidRequest)
	// 缺 request_id。
	_, err = h.insert(appA, h.m1, "", taskOpen, "", nil)
	expectCode(t, err, dc.CodeInvalidRequest)
}
