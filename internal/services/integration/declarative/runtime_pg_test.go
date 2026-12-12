package declarative_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
)

func code(err error) string {
	if err == nil {
		return ""
	}
	var de *declarative.Error
	if errors.As(err, &de) {
		return de.Code
	}
	return "NOT_A_DECLARATIVE_ERROR: " + err.Error()
}

func expect(t *testing.T, err error, want string) {
	t.Helper()
	if got := code(err); got != want {
		t.Fatalf("error code = %q (%v), want %q", got, err, want)
	}
}

func names(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, _ := it["name"].(string)
		out = append(out, s)
	}
	return out
}

func TestViewsAndAuthorizationPG(t *testing.T) {
	h := newHarness(t)
	v, err := h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	if err != nil {
		t.Fatalf("Views: %v", err)
	}
	if !v.App.Unsigned || v.App.Publisher != "local" || v.App.ID != appID || len(v.Views) != 1 || len(v.Nav) != 1 {
		t.Fatalf("views = %+v", v)
	}
	if !v.Granted.Read || !v.Granted.Write {
		t.Fatalf("m1 granted both scopes: %+v", v.Granted)
	}
	for _, op := range v.Operations {
		if op.ID == "add_customer" && (!slices.Equal(op.Fields, []string{"name", "amount"}) || op.Kind != "collection.insert") {
			t.Fatalf("operation info = %+v", op)
		}
	}
	raw, _ := json.Marshal(v)
	if string(raw) == "" || json.Valid(raw) == false {
		t.Fatal("views must serialize")
	}
	if contains := string(raw); contains != "" && (indexOf(contains, `"fixed"`) >= 0) {
		t.Fatalf("fixed values must never reach the client: %s", contains)
	}

	// 未授予 scope：能看到应用界面（带「未授权」标记），但不能查询或写入。
	v3, err := h.rt.Views(h.ctx, h.tenant, h.m3, appID)
	if err != nil || v3.Granted.Read || v3.Granted.Write {
		t.Fatalf("m3 views = %+v err=%v", v3, err)
	}
	_, err = h.rt.Query(h.ctx, h.tenant, h.m3, appID, declarative.QueryRequest{View: "customers", Source: "rows"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)
	_, err = h.rt.Action(h.ctx, h.tenant, h.m3, appID, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "x"}, RequestID: "r1"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)

	// 非法 / 不存在 / 非声明式的应用 ID。
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, "crm")
	expect(t, err, "INVALID_PLUGIN_ID")
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, "local.nope")
	expect(t, err, declarative.CodeAppDisabled)
	_, err = h.rt.Views(h.ctx, 0, h.m1, appID)
	expect(t, err, declarative.CodeAppDisabled)

	// 停用后一切数据面调用立即被拒。
	if _, err = h.svc.DisableDeclarative(h.ctx, appID); err != nil {
		t.Fatal(err)
	}
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	expect(t, err, declarative.CodeAppDisabled)
	_, err = h.rt.Query(h.ctx, h.tenant, h.m1, appID, declarative.QueryRequest{View: "customers", Source: "rows"})
	expect(t, err, declarative.CodeAppDisabled)
	_, err = h.rt.Action(h.ctx, h.tenant, h.m1, appID, declarative.ActionRequest{Operation: "go"})
	expect(t, err, declarative.CodeAppDisabled)
	if _, err = h.svc.EnableDeclarative(h.ctx, appID); err != nil {
		t.Fatal(err)
	}
	if _, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID); err != nil {
		t.Fatalf("re-enabled app must serve again: %v", err)
	}

	// 把某个成员移出应用的启用范围（拒绝名单 / 受众收窄）后，该成员立即被拒，其它成员不受影响。
	h.exec(`UPDATE integration.app_access_policies SET visibility_mode='domains', domain_ids=ARRAY[$2]::bigint[] WHERE app_kind='plugin' AND app_id=$1`, appID, h.d2)
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	expect(t, err, declarative.CodeAppDisabled)
	if _, err = h.rt.Views(h.ctx, h.tenant, h.m3, appID); err != nil {
		t.Fatalf("m3 is in the audience: %v", err)
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestQueryPG(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		m    int64
		data string
		vis  dc.Visibility
	}{
		{h.m1, `{"name":"A","stage":"lead","amount":10}`, dc.VisibilityOwner},
		{h.m1, `{"name":"B","stage":"lead","amount":30}`, dc.VisibilityOwner},
		{h.m1, `{"name":"C","stage":"lead","amount":20}`, dc.VisibilityOwner},
		{h.m1, `{"name":"D","stage":"won","amount":5}`, dc.VisibilityOwner},
		{h.m2, `{"name":"E","stage":"lead","amount":99}`, dc.VisibilityOwner},
		{h.m2, `{"name":"F","stage":"lead","amount":1}`, dc.VisibilityApp},
	} {
		h.insert(c.m, "customers", c.data, c.vis, nil)
	}
	q := func(m int64, req declarative.QueryRequest) (*declarative.QueryResponse, error) {
		return h.rt.Query(h.ctx, h.tenant, m, appID, req)
	}

	// 文档声明的过滤 / 排序 / 页大小；owner 记录只对所有者可见，app 记录对所有成员可见。
	res, err := q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res.Items), []string{"B", "C"}) || res.NextCursor == "" {
		t.Fatalf("page 1 = %v cursor=%q", names(res.Items), res.NextCursor)
	}
	if res.Items[0]["id"] == "" || res.Items[0]["_owner"] != h.m1 {
		t.Fatalf("row shape = %+v", res.Items[0])
	}
	res, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", Cursor: res.NextCursor})
	if err != nil || !slices.Equal(names(res.Items), []string{"A", "F"}) {
		t.Fatalf("page 2 = %v err=%v", names(res.Items), err)
	}
	res, err = q(h.m2, declarative.QueryRequest{View: "customers", Source: "rows"})
	if err != nil || !slices.Equal(names(res.Items), []string{"E", "F"}) {
		t.Fatalf("m2 sees only its own rows and app rows: %v err=%v", names(res.Items), err)
	}

	// state 覆盖（已声明的键）；客户端只能调小页大小。
	res, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", State: map[string]any{"stage": "won"}})
	if err != nil || !slices.Equal(names(res.Items), []string{"D"}) {
		t.Fatalf("state override = %v err=%v", names(res.Items), err)
	}
	res, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", Limit: 1})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("limit 1 = %v err=%v", names(res.Items), err)
	}
	res, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", Limit: 50})
	if err != nil || len(res.Items) != 2 {
		t.Fatalf("a client cannot raise the page size beyond the document: %v err=%v", names(res.Items), err)
	}

	// 聚合与静态数据源。
	agg, err := q(h.m1, declarative.QueryRequest{View: "customers", Source: "stats"})
	if err != nil || len(agg.Items) == 0 {
		t.Fatalf("aggregate = %+v err=%v", agg, err)
	}
	st, err := q(h.m1, declarative.QueryRequest{View: "customers", Source: "consts"})
	if err != nil || len(st.Items) != 1 || st.Items[0]["label"] != "x" {
		t.Fatalf("static = %+v err=%v", st, err)
	}

	// 拒绝清单：未声明的 state 键、非标量 state 值、未知视图 / 数据源、负页大小、被篡改的游标。
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", State: map[string]any{"owner": "x"}})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", State: map[string]any{"stage": map[string]any{"$ne": 1}}})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = q(h.m1, declarative.QueryRequest{View: "nope", Source: "rows"})
	expect(t, err, declarative.CodeUnknownView)
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "nope"})
	expect(t, err, declarative.CodeUnknownSource)
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", Limit: -1})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", Cursor: "garbage"})
	if err == nil {
		t.Fatal("a forged cursor must be rejected")
	}
	// 游标绑定查询指纹：把一个视图状态下的游标用于另一个状态必须失败。
	page, _ := q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows"})
	_, err = q(h.m1, declarative.QueryRequest{View: "customers", Source: "rows", State: map[string]any{"stage": "won"}, Cursor: page.NextCursor})
	if err == nil {
		t.Fatal("a cursor must not be replayable against a different filter")
	}
}

func TestActionPG(t *testing.T) {
	h := newHarness(t)
	act := func(m int64, req declarative.ActionRequest) (*declarative.ActionResponse, error) {
		return h.rt.Action(h.ctx, h.tenant, m, appID, req)
	}

	// ---- 操作：集合写入 ----
	_, err := act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Z"}})
	expect(t, err, declarative.CodeRequestIDRequired)
	_, err = act(h.m1, declarative.ActionRequest{Operation: "nope", RequestID: "r"})
	expect(t, err, declarative.CodeUnknownOperation)
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Z", "stage": "won"}, RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams) // fixed 字段客户端不得提供
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Z", "evil": 1}, RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams) // 未声明字段
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Z", "collection": "followups"}, RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams) // 客户端自述的集合
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": map[string]any{"x": 1}}, RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", View: "customers", Path: "/root", RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams) // 两种形式互斥
	_, err = act(h.m1, declarative.ActionRequest{RequestID: "r"})
	expect(t, err, declarative.CodeInvalidParams)

	res, err := act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Zed", "amount": 7}, RequestID: "ins-1"})
	if err != nil || res.Effect != "record" {
		t.Fatalf("add_customer: %+v err=%v", res, err)
	}
	var row map[string]any
	_ = json.Unmarshal(res.Data, &row)
	id, _ := row["id"].(string)
	if id == "" || row["stage"] != "lead" {
		t.Fatalf("fixed stage must be enforced by the server: %+v", row)
	}
	// 同一 request_id 幂等重放：不产生第二条记录。
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Zed", "amount": 7}, RequestID: "ins-1"}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	q, err := h.rt.Query(h.ctx, h.tenant, h.m1, appID, declarative.QueryRequest{View: "customers", Source: "rows"})
	if err != nil || len(q.Items) != 1 {
		t.Fatalf("exactly one record after a replayed insert: %+v err=%v", q, err)
	}

	// 审计：acting_app / on_behalf_of。
	var acting, onBehalf, action string
	if err = h.platform.Pool.QueryRow(h.ctx, `SELECT acting_app, on_behalf_of, action FROM compliance.plugin_audit_logs WHERE acting_app=$1 AND action LIKE 'declarative.%' ORDER BY id LIMIT 1`, appID).Scan(&acting, &onBehalf, &action); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	if acting != appID || onBehalf != "one@a.test" || action != "declarative.collection.insert" {
		t.Fatalf("audit = %q %q %q", acting, onBehalf, action)
	}

	// 更新：另一个成员看不到（owner 记录）→ 不存在，而不是越权成功。
	_, err = act(h.m2, declarative.ActionRequest{Operation: "rename_customer", Params: map[string]any{"id": id, "name": "Hijack"}, RequestID: "u-x"})
	expect(t, err, dc.CodeRecordNotFound)
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "rename_customer", Params: map[string]any{"id": id, "name": "Renamed"}, RequestID: "u-1"}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	_, err = act(h.m1, declarative.ActionRequest{Operation: "rename_customer", Params: map[string]any{"name": "No id"}, RequestID: "u-2"})
	expect(t, err, declarative.CodeInvalidParams)

	// 删除必须经确认。
	_, err = act(h.m1, declarative.ActionRequest{Operation: "drop_customer", Params: map[string]any{"id": id}, RequestID: "d-1"})
	expect(t, err, declarative.CodeConfirmationRequired)
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "drop_customer", Params: map[string]any{"id": id}, RequestID: "d-1", Confirmed: true}); err != nil {
		t.Fatalf("confirmed delete: %v", err)
	}

	// ---- DSL 视图里的 submit_form(collection) ----
	const (
		pathCreate = "/root/children/1/on_submit/0"
		pathUpdate = "/root/children/2/on_click/0"
		pathDelete = "/root/children/3/on_click/0"
	)
	res, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathCreate, Input: map[string]any{"name": "Via DSL", "amount": 3}, RequestID: "dsl-1"})
	if err != nil {
		t.Fatalf("dsl create: %v", err)
	}
	_ = json.Unmarshal(res.Data, &row)
	dslID, _ := row["id"].(string)
	if row["stage"] != "lead" || row["name"] != "Via DSL" {
		t.Fatalf("dsl create row = %+v", row)
	}
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathCreate, Input: map[string]any{"name": "x", "stage": "won"}, RequestID: "dsl-2"})
	expect(t, err, declarative.CodeInvalidParams) // 输入键不在表单字段内
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathUpdate, State: map[string]any{"sel": dslID}, RequestID: "dsl-3"})
	if err != nil {
		t.Fatalf("dsl update: %v", err)
	}
	got, _ := h.coll.Get(h.ctx, h.caller(h.m1), "customers", dslID)
	var gotData map[string]any
	if got != nil {
		_ = json.Unmarshal(got.Data, &gotData)
	}
	if gotData["stage"] != "won" || gotData["name"] != "Via DSL" {
		t.Fatalf("dsl update must set the document-defined value and keep the rest: %+v", got)
	}
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathUpdate, State: map[string]any{"sel": dslID, "extra": 1}, RequestID: "dsl-4"})
	expect(t, err, declarative.CodeInvalidParams) // 未声明的 state 键
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathUpdate, RequestID: "dsl-5"})
	expect(t, err, declarative.CodeInvalidParams) // sel 为空 → 没有目标 id
	_, err = act(h.m2, declarative.ActionRequest{View: "customers", Path: pathUpdate, State: map[string]any{"sel": dslID}, RequestID: "dsl-6"})
	expect(t, err, dc.CodeRecordNotFound)
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathDelete, State: map[string]any{"sel": dslID}, RequestID: "dsl-7"})
	expect(t, err, declarative.CodeConfirmationRequired)
	if _, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: pathDelete, State: map[string]any{"sel": dslID}, RequestID: "dsl-7", Confirmed: true}); err != nil {
		t.Fatalf("dsl delete: %v", err)
	}
	// 指针必须指向 /root 下的 submit_form 动作。
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: "/root/children/0", RequestID: "p1"})
	expect(t, err, declarative.CodeUnsupportedAction) // 表格节点不是动作
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: "/data/rows", RequestID: "p2"})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: "/root/children/99/on_click/0", RequestID: "p3"})
	expect(t, err, declarative.CodeUnsupportedAction)
	_, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: "/root/children/01/on_click/0", RequestID: "p4"})
	expect(t, err, declarative.CodeUnsupportedAction)
	_, err = act(h.m1, declarative.ActionRequest{View: "nope", Path: pathCreate, RequestID: "p5"})
	expect(t, err, declarative.CodeUnknownView)

	// ---- 工作台操作：委托主体、载荷受限 ----
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "add_task", Params: map[string]any{"title": "T", "due_at": "2026-12-20T00:00:00Z"}, RequestID: "w-1"}); err != nil {
		t.Fatalf("add_task: %v", err)
	}
	if len(h.ws.calls) != 1 {
		t.Fatalf("workspace calls = %d", len(h.ws.calls))
	}
	call := h.ws.calls[0]
	if call.op != "tasks.create" || call.caller.AppID != appID || call.caller.MailboxID != h.m1 || call.caller.TenantID != h.tenant || string(call.caller.Kind) != "delegated" {
		t.Fatalf("workspace call = %+v", call)
	}
	var payload map[string]any
	_ = json.Unmarshal(call.req.Payload, &payload)
	if len(payload) != 2 || payload["title"] != "T" {
		t.Fatalf("payload = %v", payload)
	}
	for _, bad := range []map[string]any{{"title": "T", "mailbox_id": h.m2}, {"title": "T", "assignee": "x"}, {"title": "T", "on_behalf_of": "x"}} {
		_, err = act(h.m1, declarative.ActionRequest{Operation: "add_task", Params: bad, RequestID: "w-2"})
		expect(t, err, declarative.CodeInvalidParams)
	}
	if len(h.ws.calls) != 1 {
		t.Fatal("rejected params must not reach the workspace API")
	}
	_, err = act(h.m3, declarative.ActionRequest{Operation: "add_task", Params: map[string]any{"title": "T"}, RequestID: "w-3"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)

	// ---- 通知本人 / 导航 / 打开写信窗口 ----
	for i := 0; i < 2; i++ { // 同一 request_id 只产生一条
		if res, err = act(h.m1, declarative.ActionRequest{Operation: "ping", RequestID: "n-1"}); err != nil || res.Effect != "notify" {
			t.Fatalf("ping: %+v err=%v", res, err)
		}
	}
	if got := h.notifications(h.m1); len(got) != 1 || got[0] != "你好" {
		t.Fatalf("notifications = %v", got)
	}
	if got := h.notifications(h.m2); len(got) != 0 {
		t.Fatalf("notify only reaches the actor: %v", got)
	}
	if res, err = act(h.m1, declarative.ActionRequest{Operation: "go"}); err != nil || res.Effect != "navigate" || res.Target != "customers" {
		t.Fatalf("navigate: %+v err=%v", res, err)
	}
	if res, err = act(h.m1, declarative.ActionRequest{Operation: "compose", Params: map[string]any{"to": "a@b.test", "subject": "Hi"}}); err != nil || res.Effect != "open_composer" || res.Prefill["subject"] != "Hi" {
		t.Fatalf("compose: %+v err=%v", res, err)
	}
	_, err = act(h.m1, declarative.ActionRequest{Operation: "compose", Params: map[string]any{"body": "x"}})
	expect(t, err, declarative.CodeInvalidParams)

	// ---- 撤销写入 scope：读仍可用，写被拒 ----
	h.exec(`UPDATE integration.mailbox_plugin_grants SET granted_scopes=ARRAY['collections:read'] WHERE mailbox_id=$1 AND plugin_id=$2`, h.m2, appID)
	if _, err = h.rt.Query(h.ctx, h.tenant, h.m2, appID, declarative.QueryRequest{View: "customers", Source: "rows"}); err != nil {
		t.Fatalf("read must still work: %v", err)
	}
	_, err = act(h.m2, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "Q"}, RequestID: "g-1"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)
}

func TestActionRateLimitPG(t *testing.T) {
	h := newHarness(t)
	h.rt.Limits = declarative.Limits{WritesPerMinute: 2, QueriesPerMinute: 2}
	for i := range 2 {
		if _, err := h.rt.Action(h.ctx, h.tenant, h.m1, appID, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": fmt.Sprint("n", i)}, RequestID: fmt.Sprint("rl-", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := h.rt.Action(h.ctx, h.tenant, h.m1, appID, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "n3"}, RequestID: "rl-3"})
	expect(t, err, declarative.CodeRateLimited)
	// 限速按（邮箱, 应用）隔离。
	if _, err = h.rt.Action(h.ctx, h.tenant, h.m2, appID, declarative.ActionRequest{Operation: "add_customer", Params: map[string]any{"name": "n4"}, RequestID: "rl-4"}); err != nil {
		t.Fatalf("another mailbox has its own budget: %v", err)
	}
	for range 2 {
		if _, err = h.rt.Query(h.ctx, h.tenant, h.m1, appID, declarative.QueryRequest{View: "customers", Source: "rows"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = h.rt.Query(h.ctx, h.tenant, h.m1, appID, declarative.QueryRequest{View: "customers", Source: "rows"})
	expect(t, err, declarative.CodeRateLimited)
}

// 集合变更事件属于应用命名空间（collection.local.<slug>.<集合>.<动作>），载荷只含标识符，不含记录内容。
func TestCollectionEventsStayInAppNamespacePG(t *testing.T) {
	h := newHarness(t)
	res, err := h.rt.Action(h.ctx, h.tenant, h.m1, appID, declarative.ActionRequest{
		Operation: "add_customer", Params: map[string]any{"name": "TopSecretName"}, RequestID: "ev-1"})
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	_ = json.Unmarshal(res.Data, &row)
	rows, err := h.platform.Pool.Query(h.ctx, `SELECT event_type, payload::text FROM integration.outbox_events WHERE event_type LIKE 'collection.%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var typ, payload string
		if err := rows.Scan(&typ, &payload); err != nil {
			t.Fatal(err)
		}
		n++
		if typ != "collection.local.crm.customers.created" {
			t.Fatalf("event type = %q", typ)
		}
		if indexOf(payload, "TopSecretName") >= 0 || indexOf(payload, row["id"].(string)) < 0 {
			t.Fatalf("event payload must carry identifiers only: %s", payload)
		}
	}
	if n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
}
