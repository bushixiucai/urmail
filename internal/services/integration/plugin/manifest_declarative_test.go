package plugin

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// declarativeCRMManifest 是测试使用的合法声明式应用：一个客户集合、一个跟进集合、表格视图、
// 工作台任务操作与提醒。各测试按需用 mutate 改动一处，验证单点拒绝。
func declarativeCRMManifest(mutate func(m map[string]any)) []byte {
	var m map[string]any
	if err := json.Unmarshal([]byte(declarativeCRMJSON), &m); err != nil {
		panic(err)
	}
	if mutate != nil {
		mutate(m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return out
}

const declarativeCRMJSON = `{
  "schema_version": 5,
  "kind": "plugin",
  "runtime": "declarative",
  "id": "local.crm",
  "name": "轻量 CRM",
  "version": "1.0.0",
  "publisher": "local",
  "description": "客户与跟进",
  "compatibility": {"urmail_version": ">=2.7.0", "dsl": ">=1.0.0"},
  "collections": [
    {"name": "customers", "schema_version": 1,
     "schema": {"type": "object", "required": ["name"], "properties": {
        "name": {"type": "string", "maxLength": 100, "searchable": true},
        "stage": {"type": "string", "enum": ["lead", "won"]}}},
     "indexes": [{"name": "by_stage", "fields": ["stage"]}],
     "visibility": ["owner", "app"]},
    {"name": "followups", "schema_version": 1,
     "schema": {"type": "object", "required": ["customer", "due_at"], "properties": {
        "customer": {"type": "string", "maxLength": 100},
        "due_at": {"type": "string", "format": "date-time"},
        "done": {"type": "boolean"}}},
     "indexes": [{"name": "by_due", "fields": ["due_at"]}],
     "visibility": ["owner", "app"]}
  ],
  "views": [
    {"id": "customers", "title": "客户", "dsl": {
       "dsl": 1,
       "state": {"stage": "lead"},
       "data": {"rows": {"kind": "collection", "collection": "customers",
                 "filter": [{"field": "stage", "op": "eq", "value": {"$expr": "state.stage"}}],
                 "sort": [{"field": "_updated_at", "dir": "desc"}], "limit": 50}},
       "root": {"type": "table", "source": "rows", "columns": [
          {"label": "名称", "value": {"$expr": "row.name"}}]}}}
  ],
  "operations": [
    {"id": "add_followup_task", "kind": "workspace.task.create", "fields": ["title", "due_at"]},
    {"id": "save_customer", "kind": "collection.insert", "collection": "customers", "fields": ["name", "stage"]}
  ],
  "forms": [
    {"id": "new_customer", "title": "新建客户", "operation": "save_customer",
     "fields": [{"name": "name", "label": "名称", "required": true}, {"name": "stage", "type": "select"}]}
  ],
  "nav": [{"id": "home", "label": "客户", "view": "customers", "order": 1}],
  "dashboard_widgets": [{"id": "w1", "title": "客户概览", "view": "customers", "size": "medium"}],
  "search": {"collections": ["customers"]},
  "notification_sources": [{"type": "followup.due", "label": "跟进到期", "default_channels": ["inapp"]}],
  "reminders": [
    {"id": "followup_due", "collection": "followups", "date_field": "due_at", "lead": "1d",
     "title_template": "跟进到期：{customer}", "notify": "owner", "notification_type": "followup.due"}
  ]
}`

func TestDeclarativeManifestAccepted(t *testing.T) {
	m, err := ParseDeclarativeManifest(declarativeCRMManifest(nil))
	if err != nil {
		t.Fatalf("ParseDeclarativeManifest: %v", err)
	}
	if !m.IsDeclarative() || m.ID != "local.crm" || m.Publisher != LocalPublisher {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	// 宿主能力与 scope 由核心推导，作者无法自报。
	wantCaps := []string{"core:collections@1", "core:jobs@1", "core:workspace@1"}
	if strings.Join(m.HostCapabilities, ",") != strings.Join(wantCaps, ",") {
		t.Fatalf("host capabilities = %v, want %v", m.HostCapabilities, wantCaps)
	}
	wantScopes := []string{"collections:read", "collections:write", "workspace.tasks:write"}
	if strings.Join(m.DelegatedScopes, ",") != strings.Join(wantScopes, ",") || strings.Join(m.Scopes, ",") != strings.Join(wantScopes, ",") {
		t.Fatalf("scopes = %v / %v, want %v", m.Scopes, m.DelegatedScopes, wantScopes)
	}
	if m.Compatibility.CoreSDK == "" {
		t.Fatal("core_sdk must be derived")
	}
	snap := m.PermissionSnapshot()
	if len(snap.Collections) != 2 || len(snap.DeclarativeOps) != 3 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !IsValidAppID("local.crm") || IsValidAppID("local.") || IsValidAppID("Local.crm") || IsValidAppID("a.b") {
		t.Fatal("IsValidAppID does not match the reserved namespace rules")
	}
}

func TestDeclarativeManifestDigestStable(t *testing.T) {
	raw := declarativeCRMManifest(nil)
	d1, err := DeclarativeDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	var pretty map[string]any
	_ = json.Unmarshal(raw, &pretty)
	indented, _ := json.MarshalIndent(pretty, "", "    ")
	d2, _ := DeclarativeDigest(indented)
	if d1 != d2 {
		t.Fatalf("digest must ignore whitespace: %s vs %s", d1, d2)
	}
	changed := declarativeCRMManifest(func(m map[string]any) { m["version"] = "1.0.1" })
	if d3, _ := DeclarativeDigest(changed); d3 == d1 {
		t.Fatal("digest must change with content")
	}
}

func TestDeclarativeManifestRejected(t *testing.T) {
	setView := func(f func(dsl map[string]any)) func(m map[string]any) {
		return func(m map[string]any) {
			view := m["views"].([]any)[0].(map[string]any)
			f(view["dsl"].(map[string]any))
		}
	}
	cases := map[string]struct {
		mutate func(m map[string]any)
		code   string
	}{
		"wasm":                  {func(m map[string]any) { m["wasm"] = map[string]any{"memory_max_mb": 8} }, IssueForbiddenField},
		"http route":            {func(m map[string]any) { m["routes"] = []any{map[string]any{"kind": "http", "path": "/x"}} }, IssueForbiddenField},
		"sandbox route":         {func(m map[string]any) { m["routes"] = []any{map[string]any{"kind": "sandbox", "path": "/ui"}} }, IssueForbiddenField},
		"allowed hosts":         {func(m map[string]any) { m["allowed_hosts"] = []any{"example.com"} }, IssueForbiddenField},
		"providers (remote)":    {func(m map[string]any) { m["providers"] = map[string]any{} }, IssueForbiddenField},
		"hooks":                 {func(m map[string]any) { m["hooks"] = []any{map[string]any{"stage": "x"}} }, IssueForbiddenField},
		"self-declared scopes":  {func(m map[string]any) { m["scopes"] = []any{"mail:send"} }, IssueForbiddenField},
		"self-declared caps":    {func(m map[string]any) { m["host_capabilities"] = []any{"net:http@1"} }, IssueForbiddenField},
		"iframe in dsl":         {setView(func(d map[string]any) { d["root"].(map[string]any)["iframe"] = "https://evil" }), IssueExecutable},
		"html value":            {setView(func(d map[string]any) { d["title"] = "<script>alert(1)</script>" }), IssueExecutable},
		"javascript url":        {setView(func(d map[string]any) { d["title"] = "javascript:alert(1)" }), IssueExecutable},
		"event handler key":     {func(m map[string]any) { m["views"].([]any)[0].(map[string]any)["onclick"] = "x" }, IssueExecutable},
		"non-local id":          {func(m map[string]any) { m["id"] = "crm" }, IssueInvalidID},
		"uppercase id":          {func(m map[string]any) { m["id"] = "local.CRM" }, IssueInvalidID},
		"empty slug":            {func(m map[string]any) { m["id"] = "local." }, IssueInvalidID},
		"wrong publisher":       {func(m map[string]any) { m["publisher"] = "urmail" }, IssueInvalidValue},
		"missing publisher":     {func(m map[string]any) { delete(m, "publisher") }, IssueInvalidValue},
		"wrong runtime":         {func(m map[string]any) { m["runtime"] = "container" }, IssueInvalidValue},
		"wrong schema":          {func(m map[string]any) { m["schema_version"] = 4 }, IssueUnsupportedSche},
		"floor 2.6.0":           {func(m map[string]any) { m["compatibility"].(map[string]any)["urmail_version"] = ">=2.6.0" }, IssueFloor},
		"no floor":              {func(m map[string]any) { delete(m["compatibility"].(map[string]any), "urmail_version") }, IssueFloor},
		"missing dsl range":     {func(m map[string]any) { delete(m["compatibility"].(map[string]any), "dsl") }, IssueInvalidValue},
		"unknown top field":     {func(m map[string]any) { m["telemetry"] = true }, IssueUnknownField},
		"undeclared collection": {setView(func(d map[string]any) { d["data"].(map[string]any)["rows"].(map[string]any)["collection"] = "ghost" }), "DSL_UNKNOWN_COLLECTION"},
		"non-indexed filter": {setView(func(d map[string]any) {
			d["data"].(map[string]any)["rows"].(map[string]any)["filter"].([]any)[0].(map[string]any)["field"] = "name"
		}), "DSL_FIELD_NOT_INDEXED"},
		"dsl script action": {setView(func(d map[string]any) {
			d["root"] = map[string]any{"type": "button", "label": "x", "on_click": []any{map[string]any{"type": "eval_js", "code": "1"}}}
		}), "DSL_UNKNOWN_ACTION"},
		"op unknown collection": {func(m map[string]any) { m["operations"].([]any)[1].(map[string]any)["collection"] = "ghost" }, IssueInvalidRef},
		"op undeclared field": {func(m map[string]any) {
			m["operations"].([]any)[1].(map[string]any)["fields"] = []any{"name", "owner_mailbox_id"}
		}, IssueInvalidRef},
		"workspace assignee": {func(m map[string]any) {
			m["operations"].([]any)[0].(map[string]any)["fields"] = []any{"title", "assignee_mailbox_id"}
		}, IssueInvalidRef},
		"unknown op kind":       {func(m map[string]any) { m["operations"].([]any)[0].(map[string]any)["kind"] = "mail.send" }, IssueInvalidValue},
		"nav unknown view":      {func(m map[string]any) { m["nav"].([]any)[0].(map[string]any)["view"] = "ghost" }, IssueInvalidRef},
		"widget bad size":       {func(m map[string]any) { m["dashboard_widgets"].([]any)[0].(map[string]any)["size"] = "3x3" }, IssueInvalidValue},
		"widget html size":      {func(m map[string]any) { m["dashboard_widgets"].([]any)[0].(map[string]any)["size"] = "<b>1x1</b>" }, IssueInvalidValue},
		"widget unknown view":   {func(m map[string]any) { m["dashboard_widgets"].([]any)[0].(map[string]any)["view"] = "ghost" }, IssueInvalidRef},
		"form unknown op":       {func(m map[string]any) { m["forms"].([]any)[0].(map[string]any)["operation"] = "ghost" }, IssueInvalidRef},
		"search no searchable":  {func(m map[string]any) { m["search"] = map[string]any{"collections": []any{"followups"}} }, IssueInvalidValue},
		"reminder bad lead":     {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["lead"] = "1w" }, IssueInvalidValue},
		"reminder not a date":   {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["date_field"] = "customer" }, IssueInvalidValue},
		"reminder unindexed":    {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["date_field"] = "done" }, IssueInvalidValue},
		"reminder bad field":    {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["title_template"] = "{nope}" }, IssueInvalidRef},
		"reminder nested brace": {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["title_template"] = "{{customer}}" }, IssueInvalidValue},
		"reminder bad notify":   {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["notify"] = "everyone" }, IssueInvalidValue},
		"reminder unknown type": {func(m map[string]any) { m["reminders"].([]any)[0].(map[string]any)["notification_type"] = "ghost" }, IssueInvalidRef},
		"external channel": {func(m map[string]any) {
			m["notification_sources"].([]any)[0].(map[string]any)["default_channels"] = []any{"telegram"}
		}, IssueInvalidValue},
		"foreign event": {func(m map[string]any) {
			m["events_published"] = []any{map[string]any{"name": "plugin.other.x.v1", "subject": "mailbox"}}
		}, IssueInvalidValue},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseDeclarativeManifest(declarativeCRMManifest(tc.mutate))
			if err == nil {
				t.Fatal("expected the manifest to be rejected")
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("error must wrap ErrInvalidManifest: %v", err)
			}
			issues := DeclarativeIssues(err)
			found := false
			for _, is := range issues {
				if is.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("want an issue with code %q, got %+v", tc.code, issues)
			}
		})
	}
}

func TestDeclarativeManifestLimits(t *testing.T) {
	t.Run("manifest bytes", func(t *testing.T) {
		raw := declarativeCRMManifest(func(m map[string]any) { m["description"] = strings.Repeat("x", MaxDeclarativeManifestBytes) })
		if _, err := ParseDeclarativeManifest(raw); err == nil || DeclarativeIssues(err)[0].Code != IssueLimitExceeded {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("view count", func(t *testing.T) {
		raw := declarativeCRMManifest(func(m map[string]any) {
			base := m["views"].([]any)[0].(map[string]any)
			var views []any
			for i := 0; i <= MaxDeclarativeViews; i++ {
				v := map[string]any{"id": "v" + strings.Repeat("a", i%10) + string(rune('a'+i%26)) + string(rune('a'+i/26)), "title": "t", "dsl": base["dsl"]}
				views = append(views, v)
			}
			m["views"] = views
			delete(m, "nav")
			delete(m, "dashboard_widgets")
			m["operations"] = []any{m["operations"].([]any)[0]}
			delete(m, "forms")
		})
		_, err := ParseDeclarativeManifest(raw)
		if err == nil {
			t.Fatal("expected limit error")
		}
		found := false
		for _, is := range DeclarativeIssues(err) {
			found = found || is.Code == IssueLimitExceeded
		}
		if !found {
			t.Fatalf("issues = %+v", DeclarativeIssues(err))
		}
	})
	t.Run("dsl nodes per view", func(t *testing.T) {
		raw := declarativeCRMManifest(func(m map[string]any) {
			view := m["views"].([]any)[0].(map[string]any)
			var kids []any
			for i := 0; i < MaxDeclarativeDSLNodesPerView+10; i++ {
				kids = append(kids, map[string]any{"type": "text", "value": "x"})
			}
			view["dsl"] = map[string]any{"dsl": 1, "root": map[string]any{"type": "stack", "children": kids}}
		})
		if _, err := ParseDeclarativeManifest(raw); err == nil {
			t.Fatal("expected node limit error")
		}
	})
	t.Run("collection count", func(t *testing.T) {
		raw := declarativeCRMManifest(func(m map[string]any) {
			base := m["collections"].([]any)[0].(map[string]any)
			var cs []any
			for i := 0; i < 17; i++ {
				c := map[string]any{}
				for k, v := range base {
					c[k] = v
				}
				c["name"] = "c" + string(rune('a'+i))
				cs = append(cs, c)
			}
			m["collections"] = cs
		})
		if _, err := ParseDeclarativeManifest(raw); err == nil {
			t.Fatal("expected collection limit error")
		}
	})
}

// 官方 / wasm 清单路径必须拒绝所有声明式字段，且不能占用 local. 命名空间。
func TestWasmManifestRejectsDeclarativeFields(t *testing.T) {
	for _, field := range []string{"views", "forms", "nav", "dashboard_widgets", "search", "notification_sources", "reminders", "operations"} {
		raw := `{"schema_version":4,"kind":"plugin","id":"abc","version":"1.0.0",
			"compatibility":{"core_sdk":"^2.0.0","host_abi":"^2.0.0"},"config_schema":{},"scopes":[],"` + field + `":[]}`
		_, err := ParseManifest([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "declarative") {
			t.Fatalf("%s: want declarative-only rejection, got %v", field, err)
		}
	}
	rt := `{"schema_version":4,"kind":"plugin","id":"abc","version":"1.0.0","runtime":"declarative",
		"compatibility":{"core_sdk":"^2.0.0","host_abi":"^2.0.0"},"config_schema":{},"scopes":[]}`
	if _, err := ParseManifest([]byte(rt)); err == nil {
		t.Fatal("runtime must stay rejected on the .urplug path")
	}
	local := `{"schema_version":4,"kind":"plugin","id":"local.abc","version":"1.0.0",
		"compatibility":{"core_sdk":"^2.0.0","host_abi":"^2.0.0"},"config_schema":{},"scopes":[]}`
	if _, err := ParseManifest([]byte(local)); err == nil {
		t.Fatal(".urplug manifests must not be able to claim the local. namespace")
	}
}

// 视图里的 submit_form(collection) 同样是写入：scope 与批准内容必须覆盖它，
// 否则一个「只读」清单可以靠视图按钮写集合。
func TestDeclarativeViewWritesAreDerivedAndApproved(t *testing.T) {
	formView := map[string]any{"id": "add", "title": "新建", "dsl": map[string]any{
		"dsl": 1,
		"root": map[string]any{
			"type": "form", "id": "cust", "submit_label": "保存",
			"fields":    []any{map[string]any{"name": "name", "type": "text", "label": "名称"}},
			"on_submit": []any{map[string]any{"type": "submit_form", "form": "cust", "target": map[string]any{"kind": "collection", "collection": "customers", "mode": "create"}}},
		}}}
	raw := declarativeCRMManifest(func(m map[string]any) {
		delete(m, "operations")
		delete(m, "forms")
		delete(m, "reminders")
		delete(m, "notification_sources")
		m["views"] = append(m["views"].([]any), formView)
	})
	m, err := ParseDeclarativeManifest(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !slices.Contains(m.DelegatedScopes, "collections:write") {
		t.Fatalf("scopes = %v, want collections:write derived from the view", m.DelegatedScopes)
	}
	if !slices.Contains(m.PermissionSnapshot().DeclarativeOps, "view:add:customers:create") {
		t.Fatalf("ops = %v", m.PermissionSnapshot().DeclarativeOps)
	}
	readOnly := declarativeCRMManifest(func(m map[string]any) {
		delete(m, "operations")
		delete(m, "forms")
		delete(m, "reminders")
		delete(m, "notification_sources")
	})
	ro, err := ParseDeclarativeManifest(readOnly)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(ro.DelegatedScopes, "collections:write") {
		t.Fatalf("a read-only manifest must not get collections:write: %v", ro.DelegatedScopes)
	}
}

func TestDeclarativeRejectsWorkspaceDataSource(t *testing.T) {
	raw := declarativeCRMManifest(func(m map[string]any) {
		view := m["views"].([]any)[0].(map[string]any)
		d := view["dsl"].(map[string]any)
		d["data"].(map[string]any)["tasks"] = map[string]any{"kind": "workspace", "resource": "tasks"}
	})
	_, err := ParseDeclarativeManifest(raw)
	found := false
	for _, is := range DeclarativeIssues(err) {
		found = found || is.Code == IssueForbiddenField
	}
	if !found {
		t.Fatalf("workspace data source must be rejected, got %v", err)
	}
}

// 首页组件的真实尺寸（1x1 / 2x1）与旧写法（small / medium / large）都被接受。
func TestDeclarativeWidgetSizesAccepted(t *testing.T) {
	for _, size := range []string{"", "1x1", "2x1", "small", "medium", "large"} {
		raw := declarativeCRMManifest(func(m map[string]any) {
			m["dashboard_widgets"].([]any)[0].(map[string]any)["size"] = size
		})
		if _, err := ValidateDeclarativeManifest(raw); err != nil {
			t.Errorf("size %q rejected: %v", size, err)
		}
	}
}
