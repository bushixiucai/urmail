package declarative_test

import (
	"encoding/json"
	"fmt"
	"testing"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 看板（board）的 on_move 没有 form，渲染器为它提供 input {id, to}。
// 服务端必须：接受「id 为当前可见记录、to 为该 board 声明的列值」的合法拖动，并拒绝其余一切。
const boardAppID = "local.board"

const boardManifest = `{
  "schema_version": 5, "kind": "plugin", "runtime": "declarative",
  "id": "local.board", "name": "看板", "version": "1.0.0", "publisher": "local",
  "compatibility": {"urmail_version": ">=2.7.0", "dsl": ">=1.0.0"},
  "collections": [
    {"name": "deals", "schema_version": 1,
     "schema": {"type": "object", "required": ["title"], "properties": {
        "title": {"type": "string", "maxLength": 100},
        "stage": {"type": "string", "enum": ["lead", "won", "lost", "secret"]}}},
     "indexes": [{"name": "by_stage", "fields": ["stage"]}],
     "visibility": ["owner", "app"]},
    {"name": "notes", "schema_version": 1,
     "schema": {"type": "object", "required": ["title"], "properties": {
        "title": {"type": "string", "maxLength": 100},
        "stage": {"type": "string", "enum": ["lead", "won"]}}},
     "indexes": [{"name": "by_stage", "fields": ["stage"]}],
     "visibility": ["owner", "app"]}
  ],
  "views": [
    {"id": "pipeline", "title": "管线", "dsl": {
       "dsl": 1,
       "state": {"sel": ""},
       "data": {"deals": {"kind": "collection", "collection": "deals", "sort": [{"field": "_updated_at", "dir": "desc"}], "limit": 50}},
       "root": {"type": "stack", "children": [
         {"type": "board", "source": "deals", "group_by": "stage",
          "columns": [{"value": "lead", "label": "线索"}, {"value": "won", "label": "赢单"}, {"value": "lost", "label": "输单"}],
          "card": {"title": {"$expr": "row.title"}},
          "on_move": [{"type": "submit_form", "values": {"stage": {"$expr": "input.to"}},
                       "target": {"kind": "collection", "collection": "deals", "mode": "update", "id": {"$expr": "input.id"}}}]},
         {"type": "button", "label": "赢单", "on_click": [{"type": "submit_form", "values": {"stage": "won"},
                       "target": {"kind": "collection", "collection": "deals", "mode": "update", "id": {"$expr": "state.sel"}}}]}
       ]}}},
    {"id": "trash", "title": "回收", "dsl": {
       "dsl": 1,
       "data": {"deals": {"kind": "collection", "collection": "deals", "sort": [{"field": "_updated_at", "dir": "desc"}], "limit": 50}},
       "root": {"type": "board", "source": "deals", "group_by": "stage",
          "columns": [{"value": "lead", "label": "保留"}, {"value": "lost", "label": "丢弃"}],
          "card": {"title": {"$expr": "row.title"}},
          "on_move": [{"type": "submit_form",
                       "target": {"kind": "collection", "collection": "deals", "mode": "delete", "id": {"$expr": "input.id"}}}]}}},
    {"id": "mismatch", "title": "错位", "dsl": {
       "dsl": 1,
       "state": {"sel": ""},
       "data": {"deals": {"kind": "collection", "collection": "deals", "sort": [{"field": "_updated_at", "dir": "desc"}], "limit": 50}},
       "root": {"type": "board", "source": "deals", "group_by": "stage",
          "columns": [{"value": "lead", "label": "线索"}, {"value": "won", "label": "赢单"}],
          "card": {"title": {"$expr": "row.title"}},
          "on_move": [{"type": "submit_form", "values": {"stage": {"$expr": "input.to"}},
                       "target": {"kind": "collection", "collection": "deals", "mode": "update", "id": {"$expr": "state.sel"}}}]}}},
    {"id": "cross", "title": "跨集合", "dsl": {
       "dsl": 1,
       "data": {"deals": {"kind": "collection", "collection": "deals", "sort": [{"field": "_updated_at", "dir": "desc"}], "limit": 50}},
       "root": {"type": "board", "source": "deals", "group_by": "stage",
          "columns": [{"value": "lead", "label": "线索"}, {"value": "won", "label": "赢单"}],
          "card": {"title": {"$expr": "row.title"}},
          "on_move": [{"type": "submit_form", "values": {"stage": {"$expr": "input.to"}},
                       "target": {"kind": "collection", "collection": "notes", "mode": "update", "id": {"$expr": "input.id"}}}]}}}
  ]
}`

const (
	pathMove     = "/root/children/0/on_move/0"
	pathButton   = "/root/children/1/on_click/0"
	pathTrash    = "/root/on_move/0"
	pathMismatch = "/root/on_move/0"
)

func installBoardApp(h *harness) {
	h.t.Helper()
	raw := []byte(boardManifest)
	digest, err := plugin.DeclarativeDigest(raw)
	if err != nil {
		h.t.Fatal(err)
	}
	res, err := h.svc.ImportDeclarative(h.ctx, raw, digest)
	if err != nil {
		h.t.Fatalf("import board app: %v", err)
	}
	if _, err = h.svc.ApproveDeclarative(h.ctx, boardAppID, res.Package.Digest); err != nil {
		h.t.Fatalf("approve board app: %v", err)
	}
	if _, err = h.access.SetAppPolicy(h.ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: boardAppID, VisibilityMode: plugin.VisibilityAll}); err != nil {
		h.t.Fatal(err)
	}
	for _, m := range []int64{h.m1, h.m2} {
		h.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES($1,$2,$3,true,$4)`,
			h.tenant, m, boardAppID, []string{"collections:read", "collections:write"})
	}
}

func boardSeed(h *harness, mailbox int64, collection, title string) string {
	h.t.Helper()
	rec, err := h.coll.Insert(h.ctx, collectionsvc.Caller{TenantID: h.tenant, AppID: boardAppID, MailboxID: mailbox}, collectionsvc.InsertInput{
		RequestID: "seed-" + collection + "-" + title, Collection: collection,
		Data: json.RawMessage(fmt.Sprintf(`{"title":%q,"stage":"lead"}`, title)),
	})
	if err != nil {
		h.t.Fatalf("seed %s: %v", title, err)
	}
	return rec.ID
}

func boardStage(h *harness, mailbox int64, collection, id string) (string, error) {
	rec, err := h.coll.Get(h.ctx, collectionsvc.Caller{TenantID: h.tenant, AppID: boardAppID, MailboxID: mailbox}, collection, id)
	if err != nil {
		return "", err
	}
	var data map[string]any
	_ = json.Unmarshal(rec.Data, &data)
	s, _ := data["stage"].(string)
	return s, nil
}

func TestBoardOnMovePG(t *testing.T) {
	h := newHarness(t)
	installBoardApp(h)
	act := func(m int64, req declarative.ActionRequest) (*declarative.ActionResponse, error) {
		return h.rt.Action(h.ctx, h.tenant, m, boardAppID, req)
	}
	mine := boardSeed(h, h.m1, "deals", "mine")
	theirs := boardSeed(h, h.m2, "deals", "theirs")
	stage := func(id string) string {
		t.Helper()
		s, err := boardStage(h, h.m1, "deals", id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	// 合法拖动：id 可见、to 是声明的列。
	res, err := act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": mine, "to": "won"}, RequestID: "mv-1"})
	if err != nil || res.Effect != "record" {
		t.Fatalf("board move: %+v err=%v", res, err)
	}
	if got := stage(mine); got != "won" {
		t.Fatalf("stage after move = %q, want won", got)
	}
	// 同一 request_id 幂等重放。
	if _, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": mine, "to": "won"}, RequestID: "mv-1"}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	// 拖动必须带 request_id（与其它写入一致）。
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": mine, "to": "lost"}})
	expect(t, err, declarative.CodeRequestIDRequired)

	// 恶意 to：不是该 board 的列值（schema 枚举里有但看板没有声明的 "secret"、任意字符串、其它类型、null）。
	for i, to := range []any{"secret", "hacked", "WON", 1, true, nil, map[string]any{"x": 1}, []any{"won"}} {
		_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": mine, "to": to}, RequestID: fmt.Sprintf("bad-to-%d", i)})
		expect(t, err, declarative.CodeInvalidParams)
	}
	if got := stage(mine); got != "won" {
		t.Fatalf("a refused move must not change data: stage = %q", got)
	}

	// input 形状：缺键、多键、id 类型不对。
	for i, in := range []map[string]any{
		{"id": mine},
		{"to": "lost"},
		{"id": mine, "to": "lost", "title": "pwn"},
		{"id": mine, "to": "lost", "stage": "secret"},
		{"id": 12, "to": "lost"},
		{"id": "", "to": "lost"},
		{"id": nil, "to": "lost"},
	} {
		_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: in, RequestID: fmt.Sprintf("bad-in-%d", i)})
		expect(t, err, declarative.CodeInvalidParams)
	}

	// 越权 id：他人的记录、不存在的记录、非 UUID，一律是同一个 RECORD_NOT_FOUND（不泄露存在性）。
	for i, id := range []string{theirs, "00000000-0000-4000-8000-000000000000", "not-a-uuid", "../../etc/passwd"} {
		_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": id, "to": "lost"}, RequestID: fmt.Sprintf("bad-id-%d", i)})
		expect(t, err, dc.CodeRecordNotFound)
	}
	if s, err := boardStage(h, h.m2, "deals", theirs); err != nil || s != "lead" {
		t.Fatalf("someone else's record must be untouched: %q %v", s, err)
	}
	// 另一个集合里同 id 的记录同样不可借道（目标集合固定为 deals）。
	otherNote := boardSeed(h, h.m1, "notes", "note")
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": otherNote, "to": "lost"}, RequestID: "other-coll"})
	expect(t, err, dc.CodeRecordNotFound)

	// 没有 form 又不在 board.on_move 之下的动作，带 input 仍然被拒绝。
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathButton, Input: map[string]any{"id": mine, "to": "won"}, State: map[string]any{"sel": mine}, RequestID: "btn-1"})
	expect(t, err, declarative.CodeInvalidParams)
	if _, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathButton, State: map[string]any{"sel": mine}, RequestID: "btn-2"}); err != nil {
		t.Fatalf("button without input still works: %v", err)
	}

	// target.id 没有取自 input.id 的 board：被拖动的记录与写入目标不一致 → 拒绝。
	_, err = act(h.m1, declarative.ActionRequest{View: "mismatch", Path: pathMismatch, Input: map[string]any{"id": mine, "to": "lead"}, State: map[string]any{"sel": theirs}, RequestID: "mm-1"})
	expect(t, err, declarative.CodeInvalidParams)

	// board 的数据源集合与动作目标集合不同 → 拒绝。
	_, err = act(h.m1, declarative.ActionRequest{View: "cross", Path: pathTrash, Input: map[string]any{"id": otherNote, "to": "won"}, RequestID: "cross-1"})
	expect(t, err, declarative.CodeUnsupportedAction)

	// 路径指向 board 之外 / 越界的指针。
	for i, p := range []string{"/root/on_move", "/root/children/0", "/data/deals", "/root/children/0/on_move/9"} {
		_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: p, Input: map[string]any{"id": mine, "to": "lost"}, RequestID: fmt.Sprintf("path-%d", i)})
		if err == nil {
			t.Fatalf("path %q must be refused", p)
		}
	}

	// 删除类拖动：同样的 id / to 约束，且必须经确认。
	trash := boardSeed(h, h.m1, "deals", "doomed")
	_, err = act(h.m1, declarative.ActionRequest{View: "trash", Path: pathTrash, Input: map[string]any{"id": trash, "to": "hacked"}, RequestID: "tr-0", Confirmed: true})
	expect(t, err, declarative.CodeInvalidParams)
	_, err = act(h.m1, declarative.ActionRequest{View: "trash", Path: pathTrash, Input: map[string]any{"id": theirs, "to": "lost"}, RequestID: "tr-1", Confirmed: true})
	expect(t, err, dc.CodeRecordNotFound)
	_, err = act(h.m1, declarative.ActionRequest{View: "trash", Path: pathTrash, Input: map[string]any{"id": trash, "to": "lost"}, RequestID: "tr-2"})
	expect(t, err, declarative.CodeConfirmationRequired)
	if _, err = h.coll.Get(h.ctx, collectionsvc.Caller{TenantID: h.tenant, AppID: boardAppID, MailboxID: h.m1}, "deals", trash); err != nil {
		t.Fatalf("an unconfirmed delete must not delete: %v", err)
	}
	if _, err = act(h.m1, declarative.ActionRequest{View: "trash", Path: pathTrash, Input: map[string]any{"id": trash, "to": "lost"}, RequestID: "tr-2", Confirmed: true}); err != nil {
		t.Fatalf("confirmed board delete: %v", err)
	}
	if _, err = boardStage(h, h.m1, "deals", trash); err == nil {
		t.Fatal("the record must be gone after a confirmed delete")
	}

	// 没有 collections:read 的成员即使拖动自己的记录也被拒绝（不借 Get 探测存在性）。
	h.exec(`UPDATE integration.mailbox_plugin_grants SET granted_scopes=$3 WHERE mailbox_id=$1 AND plugin_id=$2`, h.m1, boardAppID, []string{"collections:write"})
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": mine, "to": "lost"}, RequestID: "noread-1"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)
	_, err = act(h.m1, declarative.ActionRequest{View: "pipeline", Path: pathMove, Input: map[string]any{"id": theirs, "to": "lost"}, RequestID: "noread-2"})
	expect(t, err, declarative.CodeDelegatedScopeDenied)
}
