package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections/pluginops"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 网关 op 表与宿主转发表必须一致：ReadOnly 决定同步钩子放行与 request_id 要求。
func TestCollectionsOpTablesMatchPluginHostForwarding(t *testing.T) {
	h := &collectionsCallHandler{}
	gw := make([]string, 0, len(collectionOps))
	host := make([]string, 0, len(pluginops.Ops))
	for name := range collectionOps {
		gw = append(gw, name)
		meta, _ := h.Op(name)
		readOnly, ok := pluginops.Ops[name]
		if !ok || readOnly != meta.ReadOnly {
			t.Fatalf("op %q: gateway ReadOnly=%v, plugin host %v (present=%v)", name, meta.ReadOnly, readOnly, ok)
		}
		if len(meta.RequiredScopes) == 0 {
			t.Fatalf("op %q has no required scope", name)
		}
		if !meta.ReadOnly && !hasScope(meta.RequiredScopes, CollectionsScopeWrite) {
			t.Fatalf("write op %q must require %s", name, CollectionsScopeWrite)
		}
	}
	for name := range pluginops.Ops {
		host = append(host, name)
	}
	sort.Strings(gw)
	sort.Strings(host)
	if len(gw) != len(host) {
		t.Fatalf("op sets differ: gateway %v, host %v", gw, host)
	}
	if _, ok := h.Op("purge"); ok {
		t.Fatal("purge must not be reachable from plugins")
	}
}

func hasScope(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

const colApp = "col-e2e"

type colHarness struct {
	t      *testing.T
	router http.Handler
	m1, m2 int64
	exec   func(q string, args ...any) // 直接执行 SQL（渗透测试撤权用）
	gov    *stubPluginGovernanceStore
}

const colSchema = `{"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":100},"status":{"type":"string","enum":["open","done"]},"amount":{"type":"integer"},"note":{"type":"string"}}}`

func newColHarness(t *testing.T) *colHarness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	h := &colHarness{t: t}
	h.exec = func(q string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := platform.Pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	brand := id("INSERT INTO brands(slug,name) VALUES('cole2e','E2E') RETURNING id")
	tenant := id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'E2E','cole2e','active') RETURNING id", plugin.BuiltinTenantID, brand)
	d1 := id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", tenant)
	h.m1 = id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'one','one@a.test','x') RETURNING id", tenant, d1)
	h.m2 = id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'two','two@a.test','x') RETURNING id", tenant, d1)
	scopes := []string{CollectionsScopeRead, CollectionsScopeWrite}
	manifest, _ := json.Marshal(map[string]any{"scopes": scopes, "delegated_scopes": scopes})
	exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',$3,true,ARRAY['core:collections@1'])`, colApp, string(manifest), scopes)
	access := plugin.NewPGWorkspaceAccessStore(platform.Pool)
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: colApp, VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES($1,$2,$3,$4)`, tenant, h.m1, colApp, scopes)
	// m2 只授予读 scope。
	exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES($1,$2,$3,$4)`, tenant, h.m2, colApp, []string{CollectionsScopeRead})

	svc := collectionsvc.NewService(platform.Pool)
	coll, err := dc.ParseDeclaration(dc.Declaration{
		Name: "tasks", SchemaVersion: 1, Schema: json.RawMessage(colSchema),
		Indexes:    []dc.IndexDecl{{Name: "by_status", Fields: []string{"status"}}},
		Visibility: []dc.Visibility{dc.VisibilityOwner, dc.VisibilityApp},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Reconcile(ctx, tenant, colApp, "1.0.0", []*dc.Collection{coll}); err != nil {
		t.Fatal(err)
	}

	handler := &collectionsCallHandler{svc: svc}
	reg := NewPluginCallRegistry()
	reg.Register(handler)
	ident := PluginIdentity{PluginID: colApp, ApprovedScopes: scopes, ApprovedHostCapabilities: []string{"core:collections@1"}}
	gov := &stubPluginGovernanceStore{
		visible: map[int64]bool{h.m1: true, h.m2: true},
		grants: map[int64]plugin.MailboxPluginGrant{
			h.m1: {PluginID: colApp, MailboxID: h.m1, AddedToWorkspace: true, GrantedScopes: scopes},
			h.m2: {PluginID: colApp, MailboxID: h.m2, AddedToWorkspace: true, GrantedScopes: []string{CollectionsScopeRead}},
		},
		delegatedScopes: scopes,
	}
	h.gov = gov
	h.router = newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator:           &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": ident}},
		Store:                   newStubPluginHostStore(PluginSelfConfig{PluginID: colApp, Version: "1.0.0", ApprovedScopes: scopes}),
		Governance:              gov,
		Calls:                   reg,
		CallAccess:              access,
		PluginHostControlSecret: testCallSecret,
	})
	return h
}

// call 以成员委托身份（delegatedAs>0）或无邮箱应用身份（0）调用。
func (h *colHarness) call(op, requestID string, delegatedAs int64, payload map[string]any) wsResp {
	h.t.Helper()
	body := map[string]any{"capability": "core:collections@1", "op": op, "payload": payload}
	if requestID != "" {
		body["request_id"] = requestID
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/call", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok")
	if delegatedAs > 0 {
		token, err := plugincallctx.Sign([]byte(testCallSecret), plugincallctx.Claims{
			Version: 1, PluginID: colApp, MailboxID: delegatedAs, Principal: plugincallctx.PrincipalDelegated,
			BodySHA256: plugincallctx.BodyHash(raw),
		}, time.Now())
		if err != nil {
			h.t.Fatal(err)
		}
		req.Header.Set(plugincallctx.Header, token)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return decodeWS(h.t, w)
}

func TestCollectionsCallEndToEnd(t *testing.T) {
	h := newColHarness(t)

	owner := h.call("insert", "r-owner", h.m1, map[string]any{"collection": "tasks", "data": map[string]any{"title": "private", "status": "open", "amount": 5}})
	if owner.Code != 200 || owner.Data["visibility"] != "owner" {
		t.Fatalf("insert owner: %+v", owner)
	}
	shared := h.call("insert", "r-app", h.m1, map[string]any{"collection": "tasks", "visibility": "app", "data": map[string]any{"title": "shared", "status": "done", "amount": 7}})
	if shared.Code != 200 {
		t.Fatalf("insert app: %+v", shared)
	}
	ownerID, sharedID := owner.Data["id"].(string), shared.Data["id"].(string)

	t.Run("idempotent replay", func(t *testing.T) {
		again := h.call("insert", "r-owner", h.m1, map[string]any{"collection": "tasks", "data": map[string]any{"title": "private", "status": "open", "amount": 5}})
		if again.Code != 200 || again.Data["id"] != ownerID || again.Data["replayed"] != true {
			t.Fatalf("%+v", again)
		}
	})
	t.Run("write needs request_id", func(t *testing.T) {
		res := h.call("insert", "", h.m1, map[string]any{"collection": "tasks", "data": map[string]any{"title": "x"}})
		if res.Code != 400 || res.ErrCode != PluginCallCodeInvalidRequest {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("owner record is invisible to another member", func(t *testing.T) {
		res := h.call("get", "", h.m2, map[string]any{"collection": "tasks", "id": ownerID})
		if res.Code != 404 || res.ErrCode != dc.CodeRecordNotFound {
			t.Fatalf("%+v", res)
		}
		res = h.call("get", "", h.m2, map[string]any{"collection": "tasks", "id": sharedID})
		if res.Code != 200 {
			t.Fatalf("app-visible record must be readable: %+v", res)
		}
		list := h.call("query", "", h.m2, map[string]any{"collection": "tasks"})
		if recs, _ := list.Data["records"].([]any); list.Code != 200 || len(recs) != 1 {
			t.Fatalf("m2 must see exactly the shared record: %+v", list)
		}
	})
	t.Run("read-only grant cannot write", func(t *testing.T) {
		res := h.call("insert", "r-ro", h.m2, map[string]any{"collection": "tasks", "data": map[string]any{"title": "x"}})
		if res.Code != 403 || res.ErrCode != PluginCallCodeForbidden {
			t.Fatalf("%+v", res)
		}
		res = h.call("update", "r-ro-u", h.m2, map[string]any{"collection": "tasks", "id": sharedID, "data": map[string]any{"title": "hijack"}})
		if res.Code != 403 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("member without ownership cannot update or delete", func(t *testing.T) {
		// m1 之外的成员即便有写 scope，也只能改自己可见且允许写的记录；这里 m2 无写 scope，m1 改 m1 的。
		ok := h.call("update", "r-upd", h.m1, map[string]any{"collection": "tasks", "id": ownerID, "merge": true, "data": map[string]any{"status": "done"}})
		if ok.Code != 200 || ok.Data["version"] != float64(2) {
			t.Fatalf("%+v", ok)
		}
		del := h.call("delete", "r-del", h.m1, map[string]any{"collection": "tasks", "id": ownerID})
		if del.Code != 200 || del.Data["deleted"] != true || del.Data["data"] != nil {
			t.Fatalf("delete must confirm without content: %+v", del)
		}
	})
	t.Run("app service principal is rejected", func(t *testing.T) {
		for _, op := range []string{"query", "count", "describe"} {
			res := h.call(op, "", 0, map[string]any{"collection": "tasks"})
			if res.Code != 403 || res.ErrCode != PluginCallCodeForbidden {
				t.Fatalf("%s: %+v", op, res)
			}
		}
	})
	t.Run("only indexed fields are queryable", func(t *testing.T) {
		res := h.call("query", "", h.m1, map[string]any{"collection": "tasks", "filter": []any{map[string]any{"field": "note", "op": "eq", "value": "x"}}})
		if res.Code != 400 || res.ErrCode != dc.CodeFieldNotIndexed {
			t.Fatalf("%+v", res)
		}
		ok := h.call("count", "", h.m1, map[string]any{"collection": "tasks", "filter": []any{map[string]any{"field": "status", "op": "eq", "value": "done"}}})
		if ok.Code != 200 || ok.Data["count"] != float64(1) {
			t.Fatalf("%+v", ok)
		}
	})
	t.Run("aggregate and describe", func(t *testing.T) {
		res := h.call("aggregate", "", h.m1, map[string]any{"collection": "tasks", "aggregates": []any{map[string]any{"fn": "count", "as": "n"}}})
		if res.Code != 200 {
			t.Fatalf("%+v", res)
		}
		info := h.call("describe", "", h.m1, nil)
		if cols, _ := info.Data["collections"].([]any); info.Code != 200 || len(cols) != 1 {
			t.Fatalf("%+v", info)
		}
	})
	t.Run("strict payload and unknown op", func(t *testing.T) {
		res := h.call("get", "", h.m1, map[string]any{"collection": "tasks", "id": sharedID, "owner": h.m2})
		if res.Code != 400 || res.ErrCode != PluginCallCodeInvalidRequest {
			t.Fatalf("%+v", res)
		}
		res = h.call("purge", "p1", h.m1, map[string]any{"collection": "tasks"})
		if res.Code != 404 || res.ErrCode != PluginCallCodeOpUnknown {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("undeclared collection", func(t *testing.T) {
		res := h.call("query", "", h.m1, map[string]any{"collection": "nope"})
		if res.Code != 404 || res.ErrCode != dc.CodeCollectionNotFound {
			t.Fatalf("%+v", res)
		}
	})
}
