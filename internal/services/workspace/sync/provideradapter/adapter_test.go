package provideradapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// ---- describe ----

func TestSyncDescribeIntersectsDeclaration(t *testing.T) {
	r := newRig(t, withDecl(func(d *plugingo.SourceSyncDecl) {
		d.Features, d.MaxBatch, d.MaxOpsPerMinute, d.ItemMaxBytes = []string{"changes", "etag"}, 10, 30, 65536
	}), withMem(func(c *plugingo.MemorySourceSyncConfig) {
		c.AccountHint = "work@example.invalid"
		c.Scheduling = &plugingo.SourceSyncScheduling{Mode: "server", SelfAddresses: []string{"MAILTO:Me@Example.com", "me@example.com", " "},
			ScheduleStatusInContent: true, SuppressNotifications: true}
	}))
	caps, err := r.ad.Describe(bg)
	if err != nil {
		t.Fatal(err)
	}
	// 提供方声称四项能力，但清单只声明了 changes / etag：多出来的不被承认。
	if got := strings.Join(caps.Features, ","); got != "changes,etag" {
		t.Fatalf("features = %s", got)
	}
	if !caps.CanWrite || caps.MaxItemBytes != 65536 || caps.MaxBatch != 10 || caps.MaxOpsPerMinute != 30 || caps.CursorKind != "provider" {
		t.Fatalf("caps = %+v", caps)
	}
	s := caps.Scheduling
	if s.Upstream != "server" || len(s.SelfAddresses) != 1 || s.SelfAddresses[0] != "me@example.com" || !s.ScheduleStatusInContent || !s.SuppressNotifications {
		t.Fatalf("scheduling = %+v", s)
	}
	if caps.AccountHint != "work@example.invalid" {
		t.Fatalf("hint = %q", caps.AccountHint)
	}
	if call := r.lastCall(); call.Op != "describe" || call.Mailbox != 42 || call.ID != rigDecl {
		t.Fatalf("envelope = %+v", call)
	}
}

func TestSyncDescribeSchedulingDefaultsToNone(t *testing.T) {
	r := newRig(t)
	caps, err := r.ad.Describe(bg)
	if err != nil {
		t.Fatal(err)
	}
	if caps.Scheduling.Upstream != "none" || caps.Scheduling.SuppressNotifications || len(caps.Scheduling.SelfAddresses) != 0 {
		t.Fatalf("missing scheduling must default to none: %+v", caps.Scheduling)
	}
	// 通讯录没有调度：即便提供方声明 server 也被忽略。
	c := newRig(t, withKind(synctypes.KindContacts), withMem(func(c *plugingo.MemorySourceSyncConfig) {
		c.Scheduling = &plugingo.SourceSyncScheduling{Mode: "server", SuppressNotifications: true}
	}))
	caps, err = c.ad.Describe(bg)
	if err != nil || caps.Scheduling.Upstream != "none" || caps.Scheduling.SuppressNotifications {
		t.Fatalf("contacts scheduling must be ignored: %+v err=%v", caps.Scheduling, err)
	}
}

func TestSyncDescribeSuppressOnlyWhenServerSchedules(t *testing.T) {
	r := newRig(t, withMem(func(c *plugingo.MemorySourceSyncConfig) {
		c.Scheduling = &plugingo.SourceSyncScheduling{Mode: "none", SuppressNotifications: true}
	}))
	caps, err := r.ad.Describe(bg)
	if err != nil || caps.Scheduling.SuppressNotifications {
		t.Fatalf("suppress without server scheduling must not be honored: %+v err=%v", caps.Scheduling, err)
	}
}

func TestSyncDescribeRejectsMalformed(t *testing.T) {
	for name, data := range map[string]any{
		"unknown scheduling mode": map[string]any{"can_write": true, "scheduling": map[string]any{"mode": "maybe"}},
		"too many self addresses": map[string]any{"can_write": true, "scheduling": map[string]any{"mode": "server", "self_addresses": manyAddrs(21)}},
		"negative item size":      map[string]any{"can_write": true, "max_item_bytes": -1},
		"wrong json type":         map[string]any{"can_write": "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return okData(data), nil }
			if _, err := r.ad.Describe(bg); err == nil {
				t.Fatal("malformed describe accepted")
			}
		})
	}
}

func manyAddrs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("a%d@example.com", i)
	}
	return out
}

// ---- changes：限制与整批拒收 ----

func changesOverride(r *rig, res any) {
	r.override = func(op string, _ json.RawMessage) (*plugingo.ProviderResponse, error) {
		if op != "changes" {
			return nil, nil //nolint:nilnil // 提供方不改写：交给内置处理器
		}
		return okData(res), nil
	}
}

func items(n int) []map[string]any {
	out := make([]map[string]any, n)
	for i := range out {
		out[i] = map[string]any{"key": fmt.Sprintf("k%d", i), "etag": `"e"`, "content": ics(fmt.Sprintf("u%d", i), "s")}
	}
	return out
}

func TestSyncChangesLimitsRejectWholeBatch(t *testing.T) {
	big := repeat("x", 262144+1)
	cases := []struct {
		name string
		res  map[string]any
		code synctypes.ErrorCode
	}{
		{"more than 200 items", map[string]any{"mode": "full", "items": items(201), "full_complete": true}, synctypes.ErrTooLarge},
		{"more than 200 removed", map[string]any{"mode": "delta", "removed": keys(201)}, synctypes.ErrTooLarge},
		{"item over 256 KiB", map[string]any{"mode": "full", "items": append(items(3), map[string]any{"key": "huge", "content": big}), "full_complete": true}, synctypes.ErrTooLarge},
		{"key over 2048 bytes", map[string]any{"mode": "full", "items": []map[string]any{{"key": repeat("k", 2049)}}}, synctypes.ErrIncomplete},
		{"key with newline", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a\nb"}}}, synctypes.ErrIncomplete},
		{"key with NUL", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a\x00b"}}}, synctypes.ErrIncomplete},
		{"empty key", map[string]any{"mode": "full", "items": []map[string]any{{"key": ""}}}, synctypes.ErrIncomplete},
		{"etag over 256 bytes", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a", "etag": repeat("e", 257)}}}, synctypes.ErrIncomplete},
		{"cursor over 2 KiB", map[string]any{"mode": "delta", "next_cursor": repeat("c", 2049)}, synctypes.ErrIncomplete},
		{"duplicate keys", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a"}, {"key": "a"}}}, synctypes.ErrIncomplete},
		{"key both changed and removed", map[string]any{"mode": "delta", "items": []map[string]any{{"key": "a"}}, "removed": []string{"a"}}, synctypes.ErrIncomplete},
		{"removed key with control char", map[string]any{"mode": "delta", "removed": []string{"a\tb"}}, synctypes.ErrIncomplete},
		{"unknown mode", map[string]any{"mode": "sideways"}, synctypes.ErrIncomplete},
		{"missing mode", map[string]any{"items": items(1)}, synctypes.ErrIncomplete},
		{"has_more without cursor", map[string]any{"mode": "full", "items": items(1), "has_more": true}, synctypes.ErrIncomplete},
		{"full listing with removed", map[string]any{"mode": "full", "items": items(1), "removed": []string{"x"}, "full_complete": true}, synctypes.ErrIncomplete},
		{"NUL in content", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a", "content": "BEGIN\x00"}}}, synctypes.ErrIncomplete},
		{"bad modified_at", map[string]any{"mode": "full", "items": []map[string]any{{"key": "a", "modified_at": "yesterday"}}}, synctypes.ErrIncomplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			changesOverride(r, tc.res)
			d, err := r.ad.Changes(bg, "", 200)
			wantCode(t, err, tc.code)
			if len(d.Items) != 0 || len(d.Removed) != 0 || d.NextCursor != "" || d.FullComplete {
				t.Fatalf("a rejected batch must not be partially returned: %+v", d)
			}
		})
	}
}

func keys(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("r%d", i)
	}
	return out
}

func TestSyncChangesRejectsOversizedResponseBody(t *testing.T) {
	r := newRig(t)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"mode":"delta","pad":"` + repeat("p", 8<<20) + `"}`)}, nil
	}
	_, err := r.ad.Changes(bg, "", 200)
	wantCode(t, err, synctypes.ErrTooLarge)
}

func TestSyncChangesAcceptsLimitsExactly(t *testing.T) {
	r := newRig(t)
	exact := repeat("x", 262144)
	changesOverride(r, map[string]any{"mode": "full", "full_complete": true, "next_cursor": repeat("c", 2048),
		"items": append(items(199), map[string]any{"key": repeat("k", 2048), "etag": repeat("e", 256), "content": exact})})
	d, err := r.ad.Changes(bg, "", 200)
	if err != nil || len(d.Items) != 200 || !d.FullComplete || len(d.NextCursor) != 2048 {
		t.Fatalf("limits are inclusive: items=%d complete=%v err=%v", len(d.Items), d.FullComplete, err)
	}
}

func TestSyncChangesFullCompleteIsConservative(t *testing.T) {
	r := newRig(t)
	// full_complete=false 原样保留（引擎据此禁止推导任何删除）。
	changesOverride(r, map[string]any{"mode": "full", "items": items(2), "full_complete": false})
	d, err := r.ad.Changes(bg, "", 200)
	if err != nil || d.Mode != "full" || d.FullComplete || d.HasMore {
		t.Fatalf("full_complete=false must stay false: %+v err=%v", d, err)
	}
	// 分页中的页即使声称 full_complete=true 也不算完整。
	changesOverride(r, map[string]any{"mode": "full", "items": items(2), "full_complete": true, "has_more": true, "next_cursor": "p2"})
	d, err = r.ad.Changes(bg, "", 200)
	if err != nil || d.FullComplete || !d.HasMore || d.NextCursor != "p2" {
		t.Fatalf("a page with has_more must not be complete: %+v err=%v", d, err)
	}
	// delta 永远不是完整列表。
	changesOverride(r, map[string]any{"mode": "delta", "items": items(1), "full_complete": true})
	if d, err = r.ad.Changes(bg, "c1", 200); err != nil || d.FullComplete {
		t.Fatalf("delta must not be complete: %+v err=%v", d, err)
	}
	// 缺省值（提供方不写 full_complete）= false。
	changesOverride(r, map[string]any{"mode": "full", "items": items(1)})
	if d, _ = r.ad.Changes(bg, "", 200); d.FullComplete {
		t.Fatal("absent full_complete must mean false")
	}
}

func TestSyncChangesCursorReset(t *testing.T) {
	r := newRig(t)
	r.mem.Seed(42, "a", ics("a", "a"))
	d, err := r.ad.Changes(bg, "", 200)
	if err != nil || len(d.Items) != 1 || d.NextCursor == "" {
		t.Fatalf("initial: %+v %v", d, err)
	}
	r.mem.ResetCursors()
	d2, err := r.ad.Changes(bg, d.NextCursor, 200)
	if err != nil || !d2.CursorReset || d2.Mode != "full" || len(d2.Items) != 0 || d2.FullComplete {
		t.Fatalf("a stale cursor must produce cursor_reset without data: %+v err=%v", d2, err)
	}
	// 提供方在 cursor_reset 里夹带的数据不可信，一律丢弃。
	changesOverride(r, map[string]any{"mode": "delta", "cursor_reset": true, "items": items(5), "removed": []string{"a"}, "full_complete": true})
	d3, err := r.ad.Changes(bg, "x", 200)
	if err != nil || !d3.CursorReset || len(d3.Items) != 0 || len(d3.Removed) != 0 || d3.FullComplete {
		t.Fatalf("cursor_reset payload must be discarded: %+v err=%v", d3, err)
	}
}

func TestSyncChangesPagingAndDelta(t *testing.T) {
	r := newRig(t, withMem(func(c *plugingo.MemorySourceSyncConfig) { c.PageSize = 3; c.InlineContent = true }))
	for i := 0; i < 8; i++ {
		r.mem.Seed(42, fmt.Sprintf("k%02d", i), ics(fmt.Sprintf("u%d", i), "s"))
	}
	cursor, total, pages := "", 0, 0
	var last synctypes.Delta
	for {
		d, err := r.ad.Changes(bg, cursor, 200)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		total += len(d.Items)
		last = d
		if !d.HasMore {
			break
		}
		if d.FullComplete {
			t.Fatal("intermediate page claimed completeness")
		}
		cursor = d.NextCursor
	}
	if total != 8 || pages != 3 || !last.FullComplete || last.NextCursor == "" {
		t.Fatalf("paging: total=%d pages=%d last=%+v", total, pages, last)
	}
	for _, it := range last.Items {
		if len(it.Content) == 0 || it.ModifiedAt == nil || it.ETag == "" {
			t.Fatalf("inline item incomplete: %+v", it)
		}
	}
	r.mem.Seed(42, "k01", ics("u1", "changed"))
	r.mem.Remove(42, "k02")
	d, err := r.ad.Changes(bg, last.NextCursor, 200)
	if err != nil || d.Mode != "delta" || len(d.Items) != 1 || d.Items[0].Key != "k01" || len(d.Removed) != 1 || d.Removed[0] != "k02" {
		t.Fatalf("delta: %+v err=%v", d, err)
	}
}

func TestSyncChangesRequestIsClamped(t *testing.T) {
	r := newRig(t)
	if _, err := r.ad.Changes(bg, "", 100000); err != nil {
		t.Fatal(err)
	}
	var req plugingo.SourceSyncChangesRequest
	_ = json.Unmarshal(r.lastCall().Payload, &req)
	if req.Limit != 200 {
		t.Fatalf("limit must be clamped to 200, got %d", req.Limit)
	}
	if _, err := r.ad.Changes(bg, repeat("c", 3000), 10); err == nil {
		t.Fatal("an over-long cursor must not be sent to the provider")
	}
}

// ---- fetch ----

func TestSyncFetchRejectsForgedKeysAndChunks(t *testing.T) {
	r := newRig(t, withDecl(func(d *plugingo.SourceSyncDecl) { d.MaxBatch = 2 }))
	for i := 0; i < 5; i++ {
		r.mem.Seed(42, fmt.Sprintf("k%d", i), ics(fmt.Sprintf("u%d", i), "s"))
	}
	got, err := r.ad.Fetch(bg, []string{"k0", "k1", "k2", "k3", "k4", "k0", "missing"})
	if err != nil || len(got) != 5 {
		t.Fatalf("fetch: %d err=%v", len(got), err)
	}
	// 批大小 2：5 个不同键 + 1 个缺失 = 6 个键 → 3 次调用（重复键不重复请求）。
	if n := r.callCount(); n != 3 {
		t.Fatalf("calls = %d, want 3 chunks", n)
	}
	for name, resp := range map[string]any{
		"unrequested key":    map[string]any{"items": []map[string]any{{"key": "evil", "content": "x"}}},
		"duplicate key":      map[string]any{"items": []map[string]any{{"key": "k0", "content": "x"}, {"key": "k0", "content": "x"}}},
		"more than asked":    map[string]any{"items": []map[string]any{{"key": "k0", "content": "x"}, {"key": "k1", "content": "x"}}},
		"missing content":    map[string]any{"items": []map[string]any{{"key": "k0"}}},
		"oversized content":  map[string]any{"items": []map[string]any{{"key": "k0", "content": repeat("x", 262145)}}},
		"forged href escape": map[string]any{"items": []map[string]any{{"key": "../../k0", "content": "x"}}},
	} {
		t.Run(name, func(t *testing.T) {
			r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return okData(resp), nil }
			if out, err := r.ad.Fetch(bg, []string{"k0"}); err == nil || len(out) != 0 {
				t.Fatalf("forged fetch accepted: %v %v", out, err)
			}
		})
	}
	if _, err := r.ad.Fetch(bg, []string{"bad\nkey"}); err == nil {
		t.Fatal("an invalid key must not be sent")
	}
}

// ---- upsert / delete：幂等与条件写 ----

func TestSyncUpsertIdempotentRequestID(t *testing.T) {
	r := newRig(t)
	op := synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u1", "one")), RequestID: "req-1"}
	first, err := r.ad.Upsert(bg, op)
	if err != nil || first.Status != "created" || first.Key == "" || first.ETag == "" {
		t.Fatalf("create: %+v err=%v", first, err)
	}
	again, err := r.ad.Upsert(bg, op)
	if err != nil || again.Key != first.Key || again.ETag != first.ETag || again.Status != first.Status {
		t.Fatalf("replay must return the first result: %+v vs %+v err=%v", again, first, err)
	}
	if n := r.mem.Len(42); n != 1 {
		t.Fatalf("replay created %d items", n)
	}
	// 更新幂等：同 request_id 重放不会因 if_match 已过期而失败。
	upd := synctypes.UpsertOp{Key: first.Key, IfMatch: first.ETag, Content: []byte(ics("u1", "two")), RequestID: "req-2"}
	res1, err := r.ad.Upsert(bg, upd)
	if err != nil || res1.Status != "updated" || res1.ETag == first.ETag {
		t.Fatalf("update: %+v err=%v", res1, err)
	}
	res2, err := r.ad.Upsert(bg, upd)
	if err != nil || res2.ETag != res1.ETag {
		t.Fatalf("update replay: %+v err=%v", res2, err)
	}
	if _, err := r.ad.Upsert(bg, synctypes.UpsertOp{Key: first.Key, IfMatch: first.ETag, Content: []byte(ics("u1", "three")), RequestID: "req-3"}); err == nil {
		t.Fatal("a stale if_match with a new request id must fail")
	} else {
		wantCode(t, err, synctypes.ErrPreconditionFailed)
	}
	if _, err := r.ad.Upsert(bg, synctypes.UpsertOp{Key: first.Key, IfNoneMatch: true, Content: []byte(ics("u1", "four")), RequestID: "req-4"}); err == nil {
		t.Fatal("create-only over an existing key must fail")
	} else {
		wantCode(t, err, synctypes.ErrPreconditionFailed)
	}
}

func TestSyncDeleteIdempotentRequestID(t *testing.T) {
	r := newRig(t)
	r.mem.Seed(42, "k", ics("u", "s"))
	op := synctypes.DeleteOp{Key: "k", RequestID: "del-1"}
	res, err := r.ad.Delete(bg, op)
	if err != nil || res.Status != "deleted" {
		t.Fatalf("delete: %+v %v", res, err)
	}
	if res, err = r.ad.Delete(bg, op); err != nil || res.Status != "deleted" {
		t.Fatalf("replay must return the first result: %+v %v", res, err)
	}
	if res, err = r.ad.Delete(bg, synctypes.DeleteOp{Key: "k", RequestID: "del-2"}); err != nil || res.Status != "already_deleted" {
		t.Fatalf("missing key: %+v %v", res, err)
	}
	r.mem.Seed(42, "k2", ics("u2", "s"))
	_, err = r.ad.Delete(bg, synctypes.DeleteOp{Key: "k2", IfMatch: `"stale"`, RequestID: "del-3"})
	wantCode(t, err, synctypes.ErrPreconditionFailed)
}

func TestSyncWriteInputValidationHappensBeforeTheCall(t *testing.T) {
	r := newRig(t)
	for name, op := range map[string]synctypes.UpsertOp{
		"no request id":      {Content: []byte(ics("u", "s"))},
		"invalid key":        {Key: "a\nb", Content: []byte(ics("u", "s")), RequestID: "r"},
		"empty content":      {RequestID: "r"},
		"NUL content":        {Content: []byte("a\x00b"), RequestID: "r"},
		"invalid if_match":   {IfMatch: "a\nb", Content: []byte(ics("u", "s")), RequestID: "r"},
		"oversized content":  {Content: []byte(repeat("x", 262145)), RequestID: "r"},
		"control request id": {Content: []byte(ics("u", "s")), RequestID: "a\nb"},
	} {
		if _, err := r.ad.Upsert(bg, op); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := r.ad.Delete(bg, synctypes.DeleteOp{Key: "k"}); err == nil {
		t.Fatal("delete without request id accepted")
	}
	if n := r.callCount(); n != 0 {
		t.Fatalf("invalid writes must be rejected before any provider call, got %d calls", n)
	}
	// 声明的单条上限比契约更严：超过声明即拒。
	small := newRig(t, withDecl(func(d *plugingo.SourceSyncDecl) { d.ItemMaxBytes = 1024 }))
	_, err := small.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(repeat("x", 1025)), RequestID: "r"})
	wantCode(t, err, synctypes.ErrTooLarge)
	if small.callCount() != 0 {
		t.Fatal("over-declared-limit content reached the provider")
	}
}

func TestSyncUpsertRejectsForgedResults(t *testing.T) {
	good := map[string]any{"key": "k", "etag": `"e"`, "status": "created"}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	cases := map[string]map[string]any{
		"unknown status":     with("status", "exploded"),
		"empty key":          with("key", ""),
		"control key":        with("key", "a\nb"),
		"huge etag":          with("etag", repeat("e", 257)),
		"oversized readback": with("content", repeat("x", 262145)),
		"NUL readback":       with("content", "a\x00"),
	}
	for name, resp := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return okData(resp), nil }
			_, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r"})
			ae := adapterErr(t, err)
			// 请求已被应答之后才发现响应畸形：写可能已落地。
			if !ae.Uncertain {
				t.Fatalf("a malformed write response must be Uncertain: %+v", ae)
			}
		})
	}
	// 提供方不得改变既有条目的键。
	r := newRig(t)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return okData(map[string]any{"key": "other", "etag": `"e"`, "status": "updated"}), nil
	}
	_, err := r.ad.Upsert(bg, synctypes.UpsertOp{Key: "mine", Content: []byte(ics("u", "s")), RequestID: "r"})
	if ae := adapterErr(t, err); ae.Code != synctypes.ErrIncomplete || !ae.Uncertain {
		t.Fatalf("key moved: %+v", ae)
	}
	if _, err := r.ad.Delete(bg, synctypes.DeleteOp{Key: "k", RequestID: "r"}); err == nil {
		// override 仍返回 upsert 形状（无 status）→ delete 必须拒绝。
		t.Fatal("a delete result without a valid status was accepted")
	}
}

// ---- 错误码映射 ----

func TestSyncErrorMapping(t *testing.T) {
	cases := []struct {
		wire string
		want synctypes.ErrorCode
	}{
		{"SOURCE_FORBIDDEN", synctypes.ErrSourceForbidden},
		{"WRITE_FORBIDDEN", synctypes.ErrWriteForbidden},
		{"AUTH_EXPIRED", synctypes.ErrAuthFailed},
		{"PRECONDITION_FAILED", synctypes.ErrPreconditionFailed},
		{"RATE_LIMITED", synctypes.ErrRateLimited},
		{"TOO_LARGE", synctypes.ErrTooLarge},
		{"REJECTED", synctypes.ErrRejected},
		{"UNSUPPORTED", synctypes.ErrUnsupported},
		{"TEMPORARY", synctypes.ErrTemporary},
		{"EXPORT_MISSING", synctypes.ErrUnsupported},
		{"AUTH_FAILED", synctypes.ErrTemporary},   // 线上不另造 AUTH_FAILED：未知码一律 TEMPORARY
		{"PROVIDER_BOOM", synctypes.ErrTemporary}, // 任意文本不被信任
	}
	for _, tc := range cases {
		t.Run(tc.wire, func(t *testing.T) {
			r := newRig(t)
			r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return errResp(tc.wire), nil }
			_, err := r.ad.Changes(bg, "", 10)
			wantCode(t, err, tc.want)
			_, err = r.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(ics("u", "s")), RequestID: "r"})
			if ae := wantCode(t, err, tc.want); ae.Uncertain {
				t.Fatal("an explicit provider error code is a definite answer, not Uncertain")
			}
		})
	}
}

// AUTH_EXPIRED → ErrAuthFailed（API 码 SYNC_AUTH_FAILED）：必须与 SOURCE_FORBIDDEN 区别对待（RV-02）。
func TestSyncAuthExpiredIsNotSourceForbidden(t *testing.T) {
	r := newRig(t)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return errResp("AUTH_EXPIRED"), nil }
	_, err := r.ad.Describe(bg)
	ae := wantCode(t, err, synctypes.ErrAuthFailed)
	if ae.Code == synctypes.ErrSourceForbidden {
		t.Fatal("AUTH_EXPIRED must never be treated as SOURCE_FORBIDDEN")
	}
	if synctypes.CodeSyncAuthFailed != "SYNC_AUTH_FAILED" {
		t.Fatal("API code drifted")
	}
}

func TestSyncRateLimitedRetryAfter(t *testing.T) {
	r := newRig(t)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{Error: "RATE_LIMITED", Data: json.RawMessage(`{"retry_after_ms":7500}`)}, nil
	}
	_, err := r.ad.Changes(bg, "", 10)
	if ae := wantCode(t, err, synctypes.ErrRateLimited); ae.RetryAfter != 7500*time.Millisecond {
		t.Fatalf("retry after = %v", ae.RetryAfter)
	}
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{Error: "RATE_LIMITED", Data: json.RawMessage(`{"retry_after_ms":999999999999}`)}, nil
	}
	_, err = r.ad.Changes(bg, "", 10)
	if ae := wantCode(t, err, synctypes.ErrRateLimited); ae.RetryAfter != 6*time.Hour {
		t.Fatalf("retry after must be capped at 6h, got %v", ae.RetryAfter)
	}
}

func TestSyncResponseInconsistencies(t *testing.T) {
	r := newRig(t)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{OK: false}, nil // 既无成功也无错误码
	}
	_, err := r.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrTemporary)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{OK: true, Error: "REJECTED", Data: json.RawMessage(`{"mode":"delta"}`)}, nil
	}
	_, err = r.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrRejected) // 带错误码就是错误，data 被忽略
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"mode":"delta"} trailing`)}, nil
	}
	_, err = r.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrIncomplete)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return &plugingo.ProviderResponse{OK: true}, nil // 没有 data
	}
	_, err = r.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrIncomplete)
}

// ---- 传输层错误（WASM 宿主与 M3 远程共用同一映射）----

func TestSyncTransportErrors(t *testing.T) {
	write := func(r *rig) error {
		_, err := r.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(ics("u", "s")), RequestID: "r"})
		return err
	}
	read := func(r *rig) error { _, err := r.ad.Changes(bg, "", 10); return err }
	cases := []struct {
		name          string
		err           error
		code          synctypes.ErrorCode
		uncertainW    bool
		retriableSafe bool
	}{
		{"deadline", context.DeadlineExceeded, synctypes.ErrTimeout, true, false},
		{"wrapped deadline", fmt.Errorf("post: %w", context.DeadlineExceeded), synctypes.ErrTimeout, true, false},
		{"remote breaker", remote.ErrBreakerOpen, synctypes.ErrTemporary, false, true},
		{"remote busy", remote.ErrBusy, synctypes.ErrTemporary, false, true},
		{"remote blocked by SSRF policy", remote.ErrBlocked, synctypes.ErrTemporary, false, true},
		{"remote disabled", remote.ErrDisabled, synctypes.ErrTemporary, false, true},
		{"remote rate limited", remote.ErrRateLimited, synctypes.ErrRateLimited, false, true},
		{"remote bad response", remote.ErrBadResponse, synctypes.ErrTemporary, true, false},
		{"connection reset", errors.New("connection reset by peer"), synctypes.ErrTemporary, true, false},
		{"host status", errors.New("provider host returned status 502"), synctypes.ErrTemporary, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) { return nil, tc.err }
			if ae := wantCode(t, write(r), tc.code); ae.Uncertain != tc.uncertainW {
				t.Fatalf("write uncertain = %v, want %v", ae.Uncertain, tc.uncertainW)
			}
			if ae := wantCode(t, read(r), tc.code); ae.Uncertain {
				t.Fatal("a read is never Uncertain")
			}
		})
	}
	// 调用方自己取消：原样返回（引擎按本地取消处理，不计入主机故障）。
	r := newRig(t)
	ctx, cancel := context.WithCancel(bg)
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		cancel()
		return nil, context.Canceled
	}
	if _, err := r.ad.Changes(ctx, "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation must surface as context.Canceled, got %v", err)
	}
}

func TestSyncCallsAreBoundedByTheContractTimeout(t *testing.T) {
	r := newRig(t)
	var deadline time.Time
	r.factory = provideradapter.NewFactory(provideradapter.Deps{Grants: r.grants, Caller: callerFn(func(ctx context.Context, _ plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		deadline, _ = ctx.Deadline()
		return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"can_write":true}`)}, nil
	})})
	ad, err := r.factory.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/" + rigSource})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := ad.Describe(bg); err != nil {
		t.Fatal(err)
	}
	if d := deadline.Sub(start); d <= 0 || d > 21*time.Second {
		t.Fatalf("provider call must carry the 20s contract deadline, got %v", d)
	}
}

// ---- 调度意图与通知（单一发送方）----

func TestSyncSchedulingWithoutConfirmationIsRejectedBeforeTheCall(t *testing.T) {
	r := newRig(t)
	op := synctypes.UpsertOp{Content: []byte(ics("u", "s")), RequestID: "r", Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "all"}}
	_, err := r.ad.Upsert(bg, op)
	wantCode(t, err, synctypes.ErrRejected)
	_, err = r.ad.Delete(bg, synctypes.DeleteOp{Key: "k", RequestID: "r", Scheduling: &synctypes.SchedulingIntent{Notify: "default"}})
	wantCode(t, err, synctypes.ErrRejected)
	if n := r.callCount(); n != 0 {
		t.Fatalf("a scheduling write without scheduling.confirm_id reached the provider (%d calls)", n)
	}
	// 通讯录没有调度：任何调度意图都被拒（也不会产生通知）。
	c := newRig(t, withKind(synctypes.KindContacts))
	_, err = c.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte("BEGIN:VCARD\r\nEND:VCARD\r\n"), RequestID: "r", Scheduling: &synctypes.SchedulingIntent{Notify: "default", ConfirmID: 9}})
	wantCode(t, err, synctypes.ErrRejected)
	if c.callCount() != 0 {
		t.Fatal("contacts scheduling intent reached the provider")
	}
}

func TestSyncSchedulingIntentOnTheWire(t *testing.T) {
	r := newRig(t)
	if _, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "plain"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(r.lastCall().Payload), `"scheduling"`) {
		t.Fatalf("a non-scheduling write must not carry a scheduling field: %s", r.lastCall().Payload)
	}
	res, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u2", "s")), RequestID: "sched",
		Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "this", ConfirmID: 77}})
	if err != nil || res.Key == "" {
		t.Fatalf("%v", err)
	}
	var req plugingo.SourceSyncUpsertRequest
	_ = json.Unmarshal(r.lastCall().Payload, &req)
	if req.Scheduling == nil || req.Scheduling.ConfirmID != 77 || req.Scheduling.Notify != "default" || req.Scheduling.Scope != "this" || req.RequestID != "sched" {
		t.Fatalf("intent = %+v", req.Scheduling)
	}
	if _, err = r.ad.Delete(bg, synctypes.DeleteOp{Key: res.Key, RequestID: "d", Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "all", ConfirmID: 78}}); err != nil {
		t.Fatal(err)
	}
	var del plugingo.SourceSyncDeleteRequest
	_ = json.Unmarshal(r.lastCall().Payload, &del)
	if del.Scheduling == nil || del.Scheduling.ConfirmID != 78 || del.Scheduling.Scope != "" {
		t.Fatalf("delete intent must carry no scope: %+v", del.Scheduling)
	}
	if _, err = r.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(ics("u3", "s")), RequestID: "bad-scope", Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "thisandfuture", ConfirmID: 1}}); err == nil {
		t.Fatal("scope thisandfuture is not part of the provider contract")
	}
}

func TestSyncSuppressIsOnlyForwardedWhenDeclared(t *testing.T) {
	suppress := &synctypes.SchedulingIntent{Notify: "suppress", Scope: "all", ConfirmID: 5}
	op := synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r", Scheduling: suppress}

	denied := newRig(t, withMem(func(c *plugingo.MemorySourceSyncConfig) {
		c.Scheduling = &plugingo.SourceSyncScheduling{Mode: "server"}
	}))
	_, err := denied.ad.Upsert(bg, op)
	wantCode(t, err, synctypes.ErrUnsupported)
	if ops := denied.opsSeen(); len(ops) != 1 || ops[0] != "describe" {
		t.Fatalf("an undeclared suppress must stop after describe, saw %v", ops)
	}

	allowed := newRig(t, withMem(func(c *plugingo.MemorySourceSyncConfig) {
		c.Scheduling = &plugingo.SourceSyncScheduling{Mode: "server", SuppressNotifications: true}
	}))
	if _, err := allowed.ad.Upsert(bg, op); err != nil {
		t.Fatal(err)
	}
	var req plugingo.SourceSyncUpsertRequest
	_ = json.Unmarshal(allowed.lastCall().Payload, &req)
	if req.Scheduling == nil || req.Scheduling.Notify != "suppress" {
		t.Fatalf("declared suppress must be forwarded: %+v", req.Scheduling)
	}
	// 没有声明 describe 的来源（none）：suppress 同样拒绝。
	none := newRig(t)
	_, err = none.ad.Upsert(bg, op)
	wantCode(t, err, synctypes.ErrUnsupported)
}

func TestSyncScheduleResultsAreHashedAndPlaintextIsDropped(t *testing.T) {
	const secretAddr = "Bob.Private@Example.COM"
	r := newRig(t)
	r.override = func(op string, _ json.RawMessage) (*plugingo.ProviderResponse, error) {
		if op != "upsert" && op != "delete" {
			return nil, nil //nolint:nilnil // 提供方不改写：交给内置处理器
		}
		res := map[string]any{"schedule_results": []map[string]any{
			{"address": "mailto:" + secretAddr, "address_hash": "forged", "status": "delivered"},
			{"address": "carol@example.com", "status": "failed"},
			{"address": "dave@example.com", "status": "unknown"},
			{"status": "delivered"}, // 没有地址：丢弃
		}}
		if op == "upsert" {
			res["key"], res["etag"], res["status"] = "k", `"e"`, "created"
		} else {
			res["status"] = "deleted"
		}
		return okData(res), nil
	}
	intent := &synctypes.SchedulingIntent{Notify: "default", Scope: "all", ConfirmID: 3}
	up, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r", Scheduling: intent})
	if err != nil {
		t.Fatal(err)
	}
	want := hash(rigSalt, "bob.private@example.com")
	if len(up.ScheduleResults) != 2 {
		t.Fatalf("results = %+v (unknown / address-less entries carry no evidence)", up.ScheduleResults)
	}
	got := map[[32]byte]string{}
	for _, s := range up.ScheduleResults {
		got[s.AddressHash] = s.Status
	}
	if got[want] != "1.2" || got[hash(rigSalt, "carol@example.com")] != "5.1" {
		t.Fatalf("hash / status mapping wrong: %v", got)
	}
	// 明文地址与提供方自带的哈希不得出现在任何返回值里。
	if dump := fmt.Sprintf("%+v", up); strings.Contains(strings.ToLower(dump), "private") || strings.Contains(dump, "forged") {
		t.Fatalf("plaintext leaked into the result: %s", dump)
	}
	del, err := r.ad.Delete(bg, synctypes.DeleteOp{Key: "k", RequestID: "d", Scheduling: intent})
	if err != nil || len(del.ScheduleResults) != 2 {
		t.Fatalf("delete results: %+v %v", del, err)
	}
	// 没有调度意图的写入：投递结果被忽略（提供方不得在核心未确认时通知任何人）。
	quiet, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "q"})
	if err != nil || len(quiet.ScheduleResults) != 0 {
		t.Fatalf("results without a scheduling intent must be ignored: %+v %v", quiet, err)
	}
	// 不认识的投递状态：整批拒收且写可能已落地。
	r.override = func(string, json.RawMessage) (*plugingo.ProviderResponse, error) {
		return okData(map[string]any{"key": "k", "etag": `"e"`, "status": "created", "schedule_results": []map[string]any{{"address": "x@y.z", "status": "maybe"}}}), nil
	}
	_, err = r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r2", Scheduling: intent})
	if ae := adapterErr(t, err); ae.Code != synctypes.ErrIncomplete || !ae.Uncertain {
		t.Fatalf("%+v", ae)
	}
}

func TestSyncScheduleResultsWithoutSaltCarryNoEvidence(t *testing.T) {
	r := newRig(t, withMem(func(c *plugingo.MemorySourceSyncConfig) {}), func(c *rigCfg) { c.noSalt = true })
	r.override = func(op string, _ json.RawMessage) (*plugingo.ProviderResponse, error) {
		return okData(map[string]any{"key": "k", "etag": `"e"`, "status": "created", "schedule_results": []map[string]any{{"address": "a@b.c", "status": "delivered"}}}), nil
	}
	res, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r",
		Scheduling: &synctypes.SchedulingIntent{Notify: "default", ConfirmID: 1}})
	if err != nil || len(res.ScheduleResults) != 0 {
		t.Fatalf("without a tenant salt no address may be hashed: %+v %v", res, err)
	}
}

// ---- 授权、安全模式、配额 ----

func TestSyncGrantsAreCheckedBeforeAndAfterEveryCall(t *testing.T) {
	r := newRig(t)
	before := len(r.grants.checks) // Open 已检一次
	if _, err := r.ad.Changes(bg, "", 10); err != nil {
		t.Fatal(err)
	}
	if got := r.grants.checks[before:]; len(got) != 2 || got[0] || got[1] {
		t.Fatalf("read call must check twice with write=false: %v", got)
	}
	before = len(r.grants.checks)
	if _, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r"}); err != nil {
		t.Fatal(err)
	}
	if got := r.grants.checks[before:]; len(got) != 2 || !got[0] || !got[1] {
		t.Fatalf("write call must check twice with write=true: %v", got)
	}
}

func TestSyncRevokedGrantRejectsTheNextCall(t *testing.T) {
	r := newRig(t)
	r.mem.Seed(42, "k", ics("u", "s"))
	if _, err := r.ad.Changes(bg, "", 10); err != nil {
		t.Fatal(err)
	}
	n := r.callCount()
	r.grants.revoke() // 撤权 / 移出启用范围 / 清单不再声明
	for name, fn := range map[string]func() error{
		"describe": func() error { _, err := r.ad.Describe(bg); return err },
		"changes":  func() error { _, err := r.ad.Changes(bg, "", 10); return err },
		"fetch":    func() error { _, err := r.ad.Fetch(bg, []string{"k"}); return err },
		"upsert": func() error {
			_, err := r.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(ics("u", "s")), RequestID: "r"})
			return err
		},
		"delete": func() error { _, err := r.ad.Delete(bg, synctypes.DeleteOp{Key: "k", RequestID: "r"}); return err },
	} {
		ae := wantCode(t, fn(), synctypes.ErrSourceForbidden)
		if ae.Uncertain {
			t.Fatalf("%s: a refused call never reached the provider", name)
		}
	}
	if r.callCount() != n {
		t.Fatalf("revoked grant still reached the provider (%d -> %d)", n, r.callCount())
	}
	// 新的 Open 也被拒。
	_, err := r.factory.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 7, MailboxID: 42}, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/" + rigSource})
	wantCode(t, err, synctypes.ErrSourceForbidden)
}

func TestSyncGrantRevokedDuringACallDiscardsTheResult(t *testing.T) {
	r := newRig(t)
	checks := len(r.grants.checks)
	// 调用前通过、调用后失败：第 checks+2 次 Check 起撤权。
	r.grants.revokeAfter = checks + 2
	_, err := r.ad.Upsert(bg, synctypes.UpsertOp{IfNoneMatch: true, Content: []byte(ics("u", "s")), RequestID: "r"})
	if ae := wantCode(t, err, synctypes.ErrSourceForbidden); !ae.Uncertain {
		t.Fatal("a write whose grant vanished mid-call may already be applied: must be Uncertain")
	}
	r2 := newRig(t)
	r2.mem.Seed(42, "k", ics("u", "s"))
	r2.grants.revokeAfter = len(r2.grants.checks) + 2
	d, err := r2.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrSourceForbidden)
	if len(d.Items) != 0 {
		t.Fatal("results of a call made under a revoked grant must be discarded")
	}
}

func TestSyncGrantBackendErrorsAreTemporaryNotRevocation(t *testing.T) {
	r := newRig(t)
	r.grants.checkEr = errors.New("database down")
	_, err := r.ad.Changes(bg, "", 10)
	wantCode(t, err, synctypes.ErrTemporary)
}

func TestSyncOpenFailsClosed(t *testing.T) {
	link := synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/" + rigSource}
	if _, err := provideradapter.NewFactory(provideradapter.Deps{}).Open(bg, link); err == nil {
		t.Fatal("an unconfigured factory must refuse to open")
	}
	r := newRig(t)
	for name, l := range map[string]synctypes.LinkRef{
		"https endpoint":   {Owner: link.Owner, Kind: synctypes.KindCalendar, Endpoint: "https://dav.example.com/cal"},
		"no source":        {Owner: link.Owner, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin},
		"nested source":    {Owner: link.Owner, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/a/b"},
		"bad plugin id":    {Owner: link.Owner, Kind: synctypes.KindCalendar, Endpoint: "provider://../x/" + rigSource},
		"unsupported kind": {Owner: link.Owner, Kind: "tasks", Endpoint: link.Endpoint},
	} {
		if _, err := r.factory.Open(bg, l); err == nil {
			t.Fatalf("%s: opened", name)
		}
	}
	r.grants.resolveEr = provideradapter.ErrGrantRevoked
	_, err := r.factory.Open(bg, link)
	wantCode(t, err, synctypes.ErrSourceForbidden)
}

func TestSyncSafeModeBlocksEveryCall(t *testing.T) {
	r := newRig(t)
	r.safe.Store(true)
	for name, fn := range map[string]func() error{
		"describe": func() error { _, err := r.ad.Describe(bg); return err },
		"changes":  func() error { _, err := r.ad.Changes(bg, "", 10); return err },
		"upsert": func() error {
			_, err := r.ad.Upsert(bg, synctypes.UpsertOp{Content: []byte(ics("u", "s")), RequestID: "r"})
			return err
		},
	} {
		ae := wantCode(t, fn(), synctypes.ErrTemporary)
		if !errors.Is(ae, provideradapter.ErrSafeMode) {
			t.Fatalf("%s: cause = %v", name, ae.Cause)
		}
	}
	if r.callCount() != 0 {
		t.Fatal("safe mode must not run any provider code")
	}
	if _, err := r.factory.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 7, MailboxID: 42}, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/" + rigSource}); err == nil {
		t.Fatal("Open must also refuse in safe mode")
	}
	r.safe.Store(false)
	if _, err := r.ad.Changes(bg, "", 10); err != nil {
		t.Fatalf("leaving safe mode must restore service: %v", err)
	}
}

func TestSyncDeclaredRateLimit(t *testing.T) {
	r := newRig(t, withDecl(func(d *plugingo.SourceSyncDecl) { d.MaxOpsPerMinute = 3 }))
	for i := 0; i < 3; i++ {
		if _, err := r.ad.Changes(bg, "", 10); err != nil {
			t.Fatal(err)
		}
	}
	_, err := r.ad.Changes(bg, "", 10)
	if ae := wantCode(t, err, synctypes.ErrRateLimited); ae.RetryAfter <= 0 || ae.RetryAfter > time.Minute {
		t.Fatalf("retry after = %v", ae.RetryAfter)
	}
	if r.callCount() != 3 {
		t.Fatalf("the over-quota call reached the provider: %d", r.callCount())
	}
	// 配额按链路隔离：另一个邮箱不受影响。
	other, err := r.factory.Open(bg, synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 7, MailboxID: 43}, Kind: synctypes.KindCalendar, Endpoint: "provider://" + rigPlugin + "/" + rigSource})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Changes(bg, "", 10); err != nil {
		t.Fatalf("quota must be per link: %v", err)
	}
}

// ---- 邮箱 ID 由核心填入 ----

func TestSyncMailboxIDComesFromTheLink(t *testing.T) {
	r := newRig(t)
	r.mem.Seed(42, "mine", ics("u", "s"))
	r.mem.Seed(43, "theirs", ics("u2", "s"))
	d, err := r.ad.Changes(bg, "", 10)
	if err != nil || len(d.Items) != 1 || d.Items[0].Key != "mine" {
		t.Fatalf("%+v %v", d, err)
	}
	for _, c := range r.calls {
		if c.Mailbox != 42 {
			t.Fatalf("mailbox id = %d", c.Mailbox)
		}
	}
}

func TestSyncParseEndpoint(t *testing.T) {
	if p, s, ok := provideradapter.ParseEndpoint("provider://agenda-app/src-1"); !ok || p != "agenda-app" || s != "src-1" {
		t.Fatalf("%s %s %v", p, s, ok)
	}
	for _, bad := range []string{"", "https://x/y", "provider://", "provider://agenda-app", "provider://agenda-app/", "provider://agenda-app/a/b", "provider://BAD ID/x", "provider://agenda-app/a\nb"} {
		if _, _, ok := provideradapter.ParseEndpoint(bad); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
}
