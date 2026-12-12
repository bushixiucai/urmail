package declarative_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/gateway"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
)

// CRM 参考应用的端到端测试：真实 PG（迁移、RLS、集合服务、任务队列、通知）+ 网关管理 API。
//
//	预览 → 导入 → 批准 → 启用/停用 → 成员数据面（视图 / 查询 / 操作 / 看板拖动 / 插槽上下文）
//	→ 提醒到期扫描 → 升级（暂存 + 批准）→ 回滚 → 卸载（保留数据）→ 重装 → 物理清除。

func crmManifestRaw(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "sdk", "examples", "declarative-crm", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// crmVersion 返回改了版本号（并可选追加字段）的清单副本。
func crmVersion(t *testing.T, version string, mutate func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(crmManifestRaw(t), &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = version
	if mutate != nil {
		mutate(m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// findAction 在视图 DSL 里查找第一个 submit_form(collection, mode) 动作，返回指向它的 JSON Pointer。
func findAction(t *testing.T, manifest []byte, viewID, collection, mode string) string {
	t.Helper()
	var m struct {
		Views []struct {
			ID  string         `json:"id"`
			DSL map[string]any `json:"dsl"`
		} `json:"views"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	esc := func(s string) string { return strings.NewReplacer("~", "~0", "/", "~1").Replace(s) }
	var walk func(v any, path string) string
	walk = func(v any, path string) string {
		switch x := v.(type) {
		case map[string]any:
			if x["type"] == "submit_form" {
				if tg, ok := x["target"].(map[string]any); ok && tg["collection"] == collection && tg["mode"] == mode {
					return path
				}
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if p := walk(x[k], path+"/"+esc(k)); p != "" {
					return p
				}
			}
		case []any:
			for i, e := range x {
				if p := walk(e, fmt.Sprintf("%s/%d", path, i)); p != "" {
					return p
				}
			}
		}
		return ""
	}
	for _, v := range m.Views {
		if v.ID == viewID {
			if p := walk(v.DSL["root"], "/root"); p != "" {
				return p
			}
		}
	}
	t.Fatalf("no submit_form(%s,%s) in view %s", collection, mode, viewID)
	return ""
}

// adminDo 通过网关管理 API 发请求（超级管理员会话；Step-Up 令牌 "ok" 有效）。
type adminDo func(method, path, body string, stepUp bool) (int, map[string]any)

func newAdminDo(t *testing.T, h *harness) adminDo {
	t.Helper()
	svc, err := gateway.New(gateway.Options{CoreVersion: "2.7.0", OpenAPI: &gateway.OpenAPIDeps{
		Plugins: h.svc,
		SessionResolver: func(context.Context, *http.Request) (*principal.Principal, error) {
			return &principal.Principal{UserID: 1, TenantID: h.tenant, Role: "platform_admin", IsSuperAdmin: true,
				AuthType: principal.AuthTypeSession, Scopes: []string{"plugins:read", "plugins:write"}}, nil
		},
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "ok" {
				return "", context.Canceled
			}
			return "totp", nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return func(method, path, body string, stepUp bool) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/open/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		if stepUp {
			req.Header.Set("X-UrMail-Step-Up", "ok")
		}
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
}

func envelope(t *testing.T, manifest []byte, digest string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"manifest": json.RawMessage(manifest), "digest": digest})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func str(m map[string]any, key string) string { s, _ := m[key].(string); return s }

func TestCRMReferenceAppEndToEndPG(t *testing.T) {
	h := newBaseHarness(t)
	admin := newAdminDo(t, h)
	v1 := crmManifestRaw(t)

	// ---- 1. 预览：有效、未签名；摘要稳定。
	code, out := admin(http.MethodPost, "/declarative-apps/preview", envelope(t, v1, ""), false)
	prev, _ := out["preview"].(map[string]any)
	if code != http.StatusOK || prev["valid"] != true || prev["unsigned"] != true {
		t.Fatalf("preview = %d %v", code, out)
	}
	digest := str(prev, "digest")
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("digest = %q", digest)
	}
	t.Logf("preview keys: %v", keys(prev))

	// ---- 2. 导入：未批准、未启用；批准（Step-Up + 摘要）后启用。
	if code, out = admin(http.MethodPost, "/declarative-apps", envelope(t, v1, digest), false); code != http.StatusCreated {
		t.Fatalf("import = %d %v", code, out)
	}
	if rec, _ := out["plugin"].(map[string]any); rec["enabled"] == true || rec["approved_by_operator"] == true {
		t.Fatalf("imported app must be inert: %v", rec)
	}
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/approve", `{"digest":"`+digest+`"}`, false); code != http.StatusUnauthorized {
		t.Fatalf("approve without step-up = %d", code)
	}
	if code, out = admin(http.MethodPost, "/declarative-apps/"+appID+"/approve", `{"digest":"`+digest+`"}`, true); code != http.StatusOK {
		t.Fatalf("approve = %d %v", code, out)
	}
	if rec, _ := out["plugin"].(map[string]any); rec["enabled"] != true {
		t.Fatalf("approved app must be enabled: %v", rec)
	}
	// 停用再启用。
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/disable", ``, false); code != http.StatusOK {
		t.Fatalf("disable = %d", code)
	}
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/enable", ``, true); code != http.StatusOK {
		t.Fatalf("enable = %d", code)
	}

	// 开放受众并让成员授权（成员在应用中心「添加」并授予 scope 后的状态）。
	h.exec(`INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode) VALUES('plugin',$1,'all')
	        ON CONFLICT (app_kind, app_id) DO UPDATE SET visibility_mode='all'`, appID)
	grant := []string{"collections:read", "collections:write", "workspace.tasks:write"}
	for _, m := range []int64{h.m1, h.m2} {
		h.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES($1,$2,$3,true,$4)`, h.tenant, m, appID, grant)
	}
	h.buildRuntime()

	// ---- 3. 成员数据面：视图。
	vr, err := h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	if err != nil {
		t.Fatalf("Views: %v", err)
	}
	if len(vr.Views) != 9 || len(vr.Nav) != 4 || len(vr.Widgets) != 1 || len(vr.Operations) != 10 || len(vr.Forms) != 2 ||
		!vr.App.Unsigned || !vr.Granted.Read || !vr.Granted.Write {
		t.Fatalf("views = %d nav=%d widgets=%d ops=%d forms=%d granted=%+v", len(vr.Views), len(vr.Nav), len(vr.Widgets), len(vr.Operations), len(vr.Forms), vr.Granted)
	}
	if _, err = h.rt.Views(h.ctx, h.tenant, h.m3, appID); err != nil {
		t.Fatalf("a member without grants still sees the (unauthorized) shell: %v", err)
	}

	act := func(mailbox int64, req declarative.ActionRequest) (*declarative.ActionResponse, error) {
		return h.rt.Action(h.ctx, h.tenant, mailbox, appID, req)
	}
	query := func(mailbox int64, view, source string, ctx map[string]any, state map[string]any) *declarative.QueryResponse {
		t.Helper()
		res, qerr := h.rt.Query(h.ctx, h.tenant, mailbox, appID, declarative.QueryRequest{View: view, Source: source, Ctx: ctx, State: state})
		if qerr != nil {
			t.Fatalf("Query %s/%s: %v", view, source, qerr)
		}
		return res
	}

	// ---- 4. 新建客户（白名单操作）：fixed.status 由服务端强制，客户端不能改。
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", RequestID: "c1",
		Params: map[string]any{"name": "Acme", "domain": "acme.com", "industry": "software", "size": 120}}); err != nil {
		t.Fatalf("add_customer: %v", err)
	}
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_customer", RequestID: "c2",
		Params: map[string]any{"name": "Evil", "status": "active"}})
	expect(t, err, declarative.CodeInvalidParams)
	cust := query(h.m1, "customers", "customers", nil, nil)
	if cust.Count != 1 || cust.Items[0]["status"] != "prospect" || cust.Items[0]["name"] != "Acme" {
		t.Fatalf("customers = %+v", cust.Items)
	}
	acmeID := str(cust.Items[0], "id")

	// ---- 5. 客户详情对话框里「添加联系人」：values 里的 row.id / row.name 取自点击的行。
	manifest := v1
	addContact := findAction(t, manifest, "customers", "contacts", "create")
	if _, err = act(h.m1, declarative.ActionRequest{View: "customers", Path: addContact, RequestID: "ct1",
		Input: map[string]any{"name": "Bob", "email": "bob@acme.com", "title": "CTO"},
		Row:   map[string]any{"id": acmeID, "name": "Acme"}}); err != nil {
		t.Fatalf("add contact via DSL: %v", err)
	}
	sel := query(h.m1, "customers", "sel_contacts", nil, map[string]any{"sel": "Acme"})
	if sel.Count != 1 || sel.Items[0]["customer_name"] != "Acme" || sel.Items[0]["customer_id"] != acmeID {
		t.Fatalf("contacts of Acme = %+v", sel.Items)
	}

	// ---- 6. 从邮件创建商机（mail.message.toolbar 插槽）：插槽 ctx 写入来源邮件关联。
	fromMail := findAction(t, manifest, "deal_from_mail", "deals", "create")
	mailCtx := map[string]any{"folder": "INBOX", "uid": 42, "uid_validity": 7, "from_email": "bob@acme.com", "from_name": "Bob", "subject": "续约报价"}
	if _, err = act(h.m1, declarative.ActionRequest{View: "deal_from_mail", Path: fromMail, RequestID: "d1", Ctx: mailCtx,
		Input: map[string]any{"title": "Acme 续约", "customer_name": "Acme", "amount": 50000, "next_followup": "2026-12-12"}}); err != nil {
		t.Fatalf("deal from mail: %v", err)
	}
	// 幂等：同一 request_id 重放不会再建一条。
	if _, rerr := act(h.m1, declarative.ActionRequest{View: "deal_from_mail", Path: fromMail, RequestID: "d1", Ctx: mailCtx,
		Input: map[string]any{"title": "Acme 续约", "customer_name": "Acme", "amount": 50000, "next_followup": "2026-12-12"}}); rerr != nil {
		t.Fatalf("replay: %v", rerr)
	}
	deals := query(h.m1, "deals", "deals", nil, nil)
	if deals.Count != 1 {
		t.Fatalf("deals = %+v", deals.Items)
	}
	d := deals.Items[0]
	if d["stage"] != "lead" || d["contact_email"] != "bob@acme.com" || d["source_folder"] != "INBOX" ||
		fmt.Sprint(d["source_uid"]) != "42" || fmt.Sprint(d["source_uid_validity"]) != "7" {
		t.Fatalf("deal from mail = %+v", d)
	}
	dealID := str(d, "id")

	// 同一操作的 API 形态（operations[]）：params 里不能夹带 stage（fixed）。
	_, err = act(h.m1, declarative.ActionRequest{Operation: "add_deal_from_mail", RequestID: "d2",
		Params: map[string]any{"title": "x", "stage": "won"}})
	expect(t, err, declarative.CodeInvalidParams)

	// ---- 7. 邮件侧栏卡片按发件人匹配：同域共享（visibility=app），无授权的成员被拒。
	card := query(h.m2, "mail_card", "sender", map[string]any{"from_email": "bob@acme.com"}, nil)
	if card.Count != 1 || card.Items[0]["name"] != "Bob" {
		t.Fatalf("sidebar match = %+v", card.Items)
	}
	if got := query(h.m2, "mail_card", "deals", map[string]any{"from_email": "bob@acme.com"}, nil); got.Count != 1 {
		t.Fatalf("sidebar deals = %+v", got.Items)
	}
	if got := query(h.m1, "mail_card", "sender", map[string]any{"from_email": "nobody@x.test"}, nil); got.Count != 0 {
		t.Fatalf("unknown sender must match nothing: %+v", got.Items)
	}
	if got := query(h.m1, "mail_card", "sender", nil, nil); got.Count != 0 {
		t.Fatalf("missing ctx must match nothing (never everything): %+v", got.Items)
	}
	if got := query(h.m1, "contact_card", "person", map[string]any{"email": "bob@acme.com"}, nil); got.Count != 1 {
		t.Fatalf("contacts.card = %+v", got.Items)
	}
	_, err = h.rt.Query(h.ctx, h.tenant, h.m3, appID, declarative.QueryRequest{View: "mail_card", Source: "sender"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)

	// ---- 8. 看板拖动换阶段（on_move）：非法阶段被集合 schema 拒绝。
	move := findAction(t, manifest, "pipeline", "deals", "update")
	if _, err = act(h.m2, declarative.ActionRequest{View: "pipeline", Path: move, RequestID: "mv1",
		Input: map[string]any{"id": dealID, "to": "qualified"}}); err != nil {
		t.Fatalf("board move: %v", err)
	}
	if got := query(h.m1, "deals", "deals", nil, nil); got.Items[0]["stage"] != "qualified" {
		t.Fatalf("stage after move = %v", got.Items[0]["stage"])
	}
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: move, RequestID: "mv2",
		Input: map[string]any{"id": dealID, "to": "bogus"}})
	if err == nil {
		t.Fatal("an unknown stage must be rejected by the collection schema")
	}

	// ---- 9. 概览聚合与逾期统计。
	st := query(h.m1, "overview", "by_stage", nil, nil)
	if st.Count != 1 || st.Items[0]["stage"] != "qualified" || fmt.Sprint(st.Items[0]["total"]) != "50000" {
		t.Fatalf("by_stage = %+v", st.Items)
	}
	if got := query(h.m1, "overview", "cust_total", nil, nil); fmt.Sprint(got.Items[0]["n"]) != "1" {
		t.Fatalf("cust_total = %+v", got.Items)
	}
	if got := query(h.m1, "overview", "overdue", nil, nil); got.Count != 1 {
		t.Fatalf("overdue aggregate = %+v", got.Items)
	}

	// ---- 10. 删除类操作必须经确认框；任务操作只调用工作台 API（不存本地）。
	_, err = act(h.m1, declarative.ActionRequest{Operation: "delete_deal", RequestID: "x1", Params: map[string]any{"id": "00000000-0000-0000-0000-000000000000"}})
	expect(t, err, declarative.CodeConfirmationRequired)
	if _, err = act(h.m1, declarative.ActionRequest{Operation: "create_followup_task", RequestID: "t1",
		Params: map[string]any{"title": "回访 Acme", "due_at": "2026-12-12T01:00:00Z"}}); err != nil {
		t.Fatalf("create_followup_task: %v", err)
	}
	if len(h.ws.calls) != 1 || h.ws.calls[0].caller.MailboxID != h.m1 {
		t.Fatalf("workspace calls = %+v", h.ws.calls)
	}

	// ---- 11. 提醒：下次跟进前 1 天通知所有者（owner）；到点后复核仍有效才发出。
	remNow := remNow
	n, err := h.scheduler(remNow).Tick(h.ctx)
	if err != nil || n != 1 {
		t.Fatalf("reminder scan = %d err=%v", n, err)
	}
	if again, terr := h.scheduler(remNow).Tick(h.ctx); terr != nil || again != 0 {
		t.Fatalf("scan must be idempotent: %d err=%v", again, terr)
	}
	runner := h.jobsRunner(remNow.Add(7 * time.Minute))
	if processed := h.drain(runner); processed != 1 {
		t.Fatalf("processed = %d", processed)
	}
	if got := h.notifications(h.m1); !slices.Equal(got, []string{"商机跟进到期 Deal follow-up due: Acme 续约"}) {
		t.Fatalf("m1 notifications = %v", got)
	}
	if got := h.notifications(h.m2); len(got) != 0 {
		t.Fatalf("only the owner is notified: %v", got)
	}

	// ---- 12. 升级：新版本暂存，旧版本继续服务；批准后生效，数据不丢。
	v2 := crmVersion(t, "1.1.0", func(m map[string]any) {
		colls := m["collections"].([]any)
		deals := colls[2].(map[string]any)
		deals["schema_version"] = 2
		props := deals["schema"].(map[string]any)["properties"].(map[string]any)
		props["priority"] = map[string]any{"type": "string", "enum": []any{"low", "normal", "high"}}
	})
	code, out = admin(http.MethodPost, "/declarative-apps/preview", envelope(t, v2, ""), false)
	prev2, _ := out["preview"].(map[string]any)
	if code != http.StatusOK || prev2["valid"] != true {
		t.Fatalf("preview v2 = %d %v", code, out)
	}
	digest2 := str(prev2, "digest")
	if code, out = admin(http.MethodPost, "/declarative-apps", envelope(t, v2, digest2), false); code != http.StatusCreated || out["staged"] != true {
		t.Fatalf("stage v2 = %d %v", code, out)
	}
	if vr, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID); err != nil || vr.App.Version != "1.0.0" {
		t.Fatalf("running version while staged = %+v err=%v", vr, err)
	}
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/approve", `{"digest":"`+digest2+`"}`, true); code != http.StatusOK {
		t.Fatalf("approve v2 = %d", code)
	}
	if vr, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID); err != nil || vr.App.Version != "1.1.0" {
		t.Fatalf("running version after approve = %+v err=%v", vr, err)
	}
	if got := query(h.m1, "deals", "deals", nil, nil); got.Count != 1 || got.Items[0]["title"] != "Acme 续约" {
		t.Fatalf("data must survive the upgrade: %+v", got.Items)
	}

	// ---- 13. 回滚到 1.0.0：数据仍在、界面仍可用。
	if code, out = admin(http.MethodPost, "/declarative-apps/"+appID+"/rollback", `{"version":"1.0.0"}`, true); code != http.StatusOK {
		t.Fatalf("rollback = %d %v", code, out)
	}
	if vr, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID); err != nil || vr.App.Version != "1.0.0" {
		t.Fatalf("running version after rollback = %+v err=%v", vr, err)
	}
	if got := query(h.m1, "deals", "deals", nil, nil); got.Count != 1 {
		t.Fatalf("data must survive the rollback: %+v", got.Items)
	}

	// ---- 14. 停用：数据面立即拒绝，提醒不触发；再启用恢复。
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/disable", ``, false); code != http.StatusOK {
		t.Fatalf("disable = %d", code)
	}
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	expect(t, err, declarative.CodeAppDisabled)
	_, err = h.rt.Query(h.ctx, h.tenant, h.m1, appID, declarative.QueryRequest{View: "deals", Source: "deals"})
	expect(t, err, declarative.CodeAppDisabled)
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/enable", ``, true); code != http.StatusOK {
		t.Fatalf("re-enable = %d", code)
	}
	if _, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID); err != nil {
		t.Fatalf("re-enabled app must serve: %v", err)
	}

	// ---- 15. 卸载保留数据：数据面拒绝，但记录仍在库里；重新安装同一应用后数据回来。
	if code, out = admin(http.MethodDelete, "/declarative-apps/"+appID, ``, true); code != http.StatusOK || out["data_kept"] != true {
		t.Fatalf("uninstall = %d %v", code, out)
	}
	_, err = h.rt.Views(h.ctx, h.tenant, h.m1, appID)
	expect(t, err, declarative.CodeAppDisabled)
	records := func() int64 {
		return h.id(`SELECT count(*) FROM integration.collection_records WHERE tenant_id=$1 AND app_id=$2`, h.tenant, appID)
	}
	if got := records(); got != 3 {
		t.Fatalf("records kept after uninstall = %d, want 3 (customer, contact, deal)", got)
	}

	// 重新安装同一应用：保留的数据重新出现（成员授权随之恢复）。
	if code, out = admin(http.MethodPost, "/declarative-apps", envelope(t, v1, digest), false); code != http.StatusCreated {
		t.Fatalf("reinstall import = %d %v", code, out)
	}
	if code, out = admin(http.MethodPost, "/declarative-apps/"+appID+"/approve", `{"digest":"`+digest+`"}`, true); code != http.StatusOK {
		t.Fatalf("reinstall approve = %d %v", code, out)
	}
	// 受众策略 / 成员授权属于「安装」而不是「数据」：重装后重新开放与授权（幂等写入）。
	h.exec(`INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode) VALUES('plugin',$1,'all')
	        ON CONFLICT (app_kind, app_id) DO UPDATE SET visibility_mode='all'`, appID)
	for _, m := range []int64{h.m1, h.m2} {
		h.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES($1,$2,$3,true,$4)
		        ON CONFLICT DO NOTHING`, h.tenant, m, appID, grant)
	}
	h.buildRuntime()
	if got := query(h.m1, "customers", "customers", nil, nil); got.Count != 1 || got.Items[0]["name"] != "Acme" {
		t.Fatalf("kept data must reappear after reinstall: %+v", got.Items)
	}
	if code, _ = admin(http.MethodPost, "/declarative-apps/"+appID+"/disable", ``, false); code != http.StatusOK {
		t.Fatalf("disable = %d", code)
	}
	if code, _ = admin(http.MethodDelete, "/declarative-apps/"+appID, ``, true); code != http.StatusOK {
		t.Fatalf("second uninstall = %d", code)
	}

	// ---- 16. 物理清除：需要超管 + Step-Up；清除后没有任何残留。
	_, err = h.coll.PurgeApp(h.ctx, collectionsvc.PurgeAuthorization{ActorUserID: 1, SuperAdmin: true}, h.tenant, appID)
	if err == nil {
		t.Fatal("purge without step-up must be refused")
	}
	if got := records(); got != 3 {
		t.Fatalf("a refused purge must delete nothing, have %d", got)
	}
	res, err := h.coll.PurgeApp(h.ctx, collectionsvc.PurgeAuthorization{ActorUserID: 1, SuperAdmin: true, StepUpVerified: true}, h.tenant, appID)
	if err != nil || res.Records != 3 || res.Collections != 3 {
		t.Fatalf("purge = %+v err=%v", res, err)
	}
	if got := records(); got != 0 {
		t.Fatalf("records after purge = %d", got)
	}
	if got := h.id(`SELECT count(*) FROM integration.collection_defs WHERE tenant_id=$1 AND app_id=$2`, h.tenant, appID); got != 0 {
		t.Fatalf("collection defs after purge = %d", got)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
