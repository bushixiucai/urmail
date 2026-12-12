package plugingo

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func memCall(t *testing.T, h SourceSyncHandler, mailbox int64, op string, payload any) ProviderResponse {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return HandleSourceSync(ProviderRequest{Contract: ProviderCalendarSync, ID: "x", Operation: op, MailboxID: mailbox, Payload: raw}, h)
}

func memData[T any](t *testing.T, resp ProviderResponse) T {
	t.Helper()
	if !resp.OK {
		t.Fatalf("provider error %q", resp.Error)
	}
	var out T
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMemorySourceSyncRoundTrip(t *testing.T) {
	m := NewMemorySourceSync(MemorySourceSyncConfig{PageSize: 2})
	created := memData[SourceSyncUpsertResult](t, memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Content: "A", IfNoneMatch: true, RequestID: "r1"}))
	if created.Status != "created" || created.Key == "" || created.ETag != MemoryETag("A") {
		t.Fatalf("%+v", created)
	}
	// 幂等：同一 request_id 重放返回第一次的结果，不再创建。
	replay := memData[SourceSyncUpsertResult](t, memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Content: "A", IfNoneMatch: true, RequestID: "r1"}))
	if replay.Key != created.Key || m.Len(1) != 1 {
		t.Fatalf("replay: %+v len=%d", replay, m.Len(1))
	}
	// 邮箱隔离。
	if m.Len(2) != 0 {
		t.Fatal("mailbox 2 sees mailbox 1 data")
	}
	if fetched := memData[SourceSyncFetchResult](t, memCall(t, m, 2, SourceSyncOpFetch, SourceSyncFetchRequest{Keys: []string{created.Key}})); len(fetched.Items) != 0 {
		t.Fatal("fetch leaked across mailboxes")
	}
	// 条件写。
	if r := memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Key: created.Key, IfMatch: `"stale"`, Content: "B", RequestID: "r2"}); r.Error != SourceSyncErrPreconditionFailed {
		t.Fatalf("%+v", r)
	}
	if r := memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Key: created.Key, IfNoneMatch: true, Content: "B", RequestID: "r3"}); r.Error != SourceSyncErrPreconditionFailed {
		t.Fatalf("%+v", r)
	}
	upd := memData[SourceSyncUpsertResult](t, memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Key: created.Key, IfMatch: created.ETag, Content: "B", RequestID: "r4"}))
	if upd.Status != "updated" || upd.ETag == created.ETag {
		t.Fatalf("%+v", upd)
	}
	// 删除与幂等。
	del := SourceSyncDeleteRequest{Key: created.Key, RequestID: "d1"}
	if d := memData[SourceSyncDeleteResult](t, memCall(t, m, 1, SourceSyncOpDelete, del)); d.Status != "deleted" {
		t.Fatalf("%+v", d)
	}
	if d := memData[SourceSyncDeleteResult](t, memCall(t, m, 1, SourceSyncOpDelete, del)); d.Status != "deleted" {
		t.Fatalf("replay must repeat the first answer: %+v", d)
	}
	if d := memData[SourceSyncDeleteResult](t, memCall(t, m, 1, SourceSyncOpDelete, SourceSyncDeleteRequest{Key: created.Key, RequestID: "d2"})); d.Status != "already_deleted" {
		t.Fatalf("%+v", d)
	}
}

func TestMemorySourceSyncPagingCursorsAndReset(t *testing.T) {
	m := NewMemorySourceSync(MemorySourceSyncConfig{PageSize: 3})
	for i := 0; i < 7; i++ {
		m.Seed(1, fmt.Sprintf("k%d", i), "c")
	}
	cursor, seen, pages := "", map[string]bool{}, 0
	var last SourceSyncChangesResult
	for {
		last = memData[SourceSyncChangesResult](t, memCall(t, m, 1, SourceSyncOpChanges, SourceSyncChangesRequest{Cursor: cursor, Limit: 200}))
		pages++
		if last.Mode != "full" || (last.HasMore && last.FullComplete) {
			t.Fatalf("%+v", last)
		}
		for _, it := range last.Items {
			if seen[it.Key] {
				t.Fatalf("duplicate %s across pages", it.Key)
			}
			seen[it.Key] = true
		}
		if !last.HasMore {
			break
		}
		cursor = last.NextCursor
	}
	if len(seen) != 7 || pages != 3 || !last.FullComplete || last.NextCursor == "" {
		t.Fatalf("seen=%d pages=%d %+v", len(seen), pages, last)
	}
	m.Seed(1, "k1", "changed")
	m.Remove(1, "k2")
	d := memData[SourceSyncChangesResult](t, memCall(t, m, 1, SourceSyncOpChanges, SourceSyncChangesRequest{Cursor: last.NextCursor, Limit: 200}))
	if d.Mode != "delta" || len(d.Items) != 1 || d.Items[0].Key != "k1" || len(d.Removed) != 1 || d.Removed[0] != "k2" || d.FullComplete {
		t.Fatalf("%+v", d)
	}
	for _, bad := range []string{"garbage", "c1.zzz.1", "f1.x", strings.Repeat("c", 100)} {
		r := memData[SourceSyncChangesResult](t, memCall(t, m, 1, SourceSyncOpChanges, SourceSyncChangesRequest{Cursor: bad, Limit: 10}))
		if !r.CursorReset || len(r.Items) != 0 {
			t.Fatalf("cursor %q: %+v", bad, r)
		}
	}
	m.ResetCursors()
	if r := memData[SourceSyncChangesResult](t, memCall(t, m, 1, SourceSyncOpChanges, SourceSyncChangesRequest{Cursor: d.NextCursor, Limit: 10})); !r.CursorReset {
		t.Fatalf("a cursor from before ResetCursors must be reset: %+v", r)
	}
}

func TestMemorySourceSyncLimitsAndReadOnly(t *testing.T) {
	m := NewMemorySourceSync(MemorySourceSyncConfig{})
	big := strings.Repeat("x", SourceSyncMaxItemBytes+1)
	if r := memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Content: big, RequestID: "r"}); r.Error != SourceSyncErrTooLarge && r.Error != SourceSyncErrRejected {
		t.Fatalf("%+v", r)
	}
	if r := memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Key: "a\nb", Content: "x", RequestID: "r"}); r.OK {
		t.Fatal("control character key accepted")
	}
	if r := memCall(t, m, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Content: "a\x00b", RequestID: "r"}); r.OK {
		t.Fatal("NUL content accepted")
	}
	ro := NewMemorySourceSync(MemorySourceSyncConfig{ReadOnly: true})
	if d := memData[SourceSyncDescribeResult](t, memCall(t, ro, 1, SourceSyncOpDescribe, struct{}{})); d.CanWrite {
		t.Fatalf("%+v", d)
	}
	if r := memCall(t, ro, 1, SourceSyncOpUpsert, SourceSyncUpsertRequest{Content: "x", RequestID: "r"}); r.Error != SourceSyncErrWriteForbidden {
		t.Fatalf("%+v", r)
	}
	if r := memCall(t, ro, 1, SourceSyncOpDelete, SourceSyncDeleteRequest{Key: "k", RequestID: "r"}); r.Error != SourceSyncErrWriteForbidden {
		t.Fatalf("%+v", r)
	}
}

func TestMemorySourceSyncSnapshotIsSortedAndComplete(t *testing.T) {
	m := NewMemorySourceSync(MemorySourceSyncConfig{})
	m.Seed(1, "b", "2")
	m.Seed(1, "a", "1")
	m.Seed(2, "z", "9")
	s := m.Snapshot(1)
	if len(s) != 2 || s[0].Key != "a" || s[1].Key != "b" || s[0].Content != "1" || s[0].ETag == "" {
		t.Fatalf("%+v", s)
	}
}
