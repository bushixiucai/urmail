package conformance_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter/conformance"
)

func run(t *testing.T, contract string, h plugingo.SourceSyncHandler) conformance.Report {
	t.Helper()
	return conformance.Run(context.Background(), conformance.HandlerTarget(contract, h))
}

func mustPass(t *testing.T, rep conformance.Report) {
	t.Helper()
	for _, r := range rep.Results {
		if r.Status == conformance.Fail {
			t.Errorf("%s (%s) failed: %s", r.Name, r.Level, r.Detail)
		}
	}
	if !rep.OK(true) {
		t.Fatalf("report not OK in strict mode: %+v", rep.Results)
	}
}

func mustFailCheck(t *testing.T, rep conformance.Report, name string) {
	t.Helper()
	r, ok := rep.Result(name)
	if !ok {
		t.Fatalf("check %q missing from the report: %+v", name, rep.Results)
	}
	if r.Status != conformance.Fail {
		t.Fatalf("check %q = %s, want fail (a deliberately broken provider must be caught)", name, r.Status)
	}
}

func TestConformanceReferenceProvidersPass(t *testing.T) {
	for _, contract := range []string{plugingo.ProviderCalendarSync, plugingo.ProviderContactsSync} {
		t.Run(contract, func(t *testing.T) {
			rep := run(t, contract, plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2}))
			mustPass(t, rep)
			pass, mf, sf, skip := rep.Counts()
			// 可写提供方只跳过「只读」项；通讯录另外没有调度项。
			if pass < 15 || mf != 0 || sf != 0 || skip > 2 {
				t.Fatalf("counts pass=%d mustFail=%d shouldFail=%d skipped=%d", pass, mf, sf, skip)
			}
		})
	}
}

func TestConformanceReferenceWithSeededDataAndInline(t *testing.T) {
	mem := plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{InlineContent: true, PageSize: 3})
	for i := 0; i < 7; i++ {
		mem.Seed(1, fmt.Sprintf("seed%d", i), "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:s"+fmt.Sprint(i)+"\r\nDTSTART:20260102T090000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	}
	rep := run(t, plugingo.ProviderCalendarSync, mem)
	mustPass(t, rep)
	if mem.Len(1) != 7 {
		t.Fatalf("the suite must clean up after itself: %d items left", mem.Len(1))
	}
}

func TestConformanceReadOnlyProvider(t *testing.T) {
	rep := run(t, plugingo.ProviderCalendarSync, plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{ReadOnly: true}))
	mustPass(t, rep)
	if r, _ := rep.Result("read_only.writes_forbidden"); r.Status != conformance.Pass {
		t.Fatalf("read-only provider check = %+v", r)
	}
	if r, _ := rep.Result("upsert.create"); r.Status != conformance.Skip {
		t.Fatalf("write checks must be skipped for a read-only provider: %+v", r)
	}
}

func TestConformanceUnknownContractFails(t *testing.T) {
	rep := conformance.Run(context.Background(), conformance.Target{Contract: "nope"})
	if rep.OK(false) {
		t.Fatal("unknown contract passed")
	}
}

// ---- 故意有缺陷的提供方 ----

type bad struct {
	*plugingo.MemorySourceSync
	describe func(plugingo.SourceSyncDescribeResult) plugingo.SourceSyncDescribeResult
	changes  func(mailbox int64, req plugingo.SourceSyncChangesRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncChangesResult, error)
	upsert   func(mailbox int64, req plugingo.SourceSyncUpsertRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncUpsertResult, error)
	del      func(mailbox int64, req plugingo.SourceSyncDeleteRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncDeleteResult, error)
	fetch    func(mailbox int64, req plugingo.SourceSyncFetchRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncFetchResult, error)
}

func newBad() *bad {
	return &bad{MemorySourceSync: plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2})}
}

func (b *bad) Describe(m int64) (plugingo.SourceSyncDescribeResult, error) {
	r, err := b.MemorySourceSync.Describe(m)
	if b.describe != nil {
		r = b.describe(r)
	}
	return r, err
}

func (b *bad) Changes(m int64, req plugingo.SourceSyncChangesRequest) (plugingo.SourceSyncChangesResult, error) {
	if b.changes != nil {
		return b.changes(m, req, b.MemorySourceSync)
	}
	return b.MemorySourceSync.Changes(m, req)
}

func (b *bad) Fetch(m int64, req plugingo.SourceSyncFetchRequest) (plugingo.SourceSyncFetchResult, error) {
	if b.fetch != nil {
		return b.fetch(m, req, b.MemorySourceSync)
	}
	return b.MemorySourceSync.Fetch(m, req)
}

func (b *bad) Upsert(m int64, req plugingo.SourceSyncUpsertRequest) (plugingo.SourceSyncUpsertResult, error) {
	if b.upsert != nil {
		return b.upsert(m, req, b.MemorySourceSync)
	}
	return b.MemorySourceSync.Upsert(m, req)
}

func (b *bad) Delete(m int64, req plugingo.SourceSyncDeleteRequest) (plugingo.SourceSyncDeleteResult, error) {
	if b.del != nil {
		return b.del(m, req, b.MemorySourceSync)
	}
	return b.MemorySourceSync.Delete(m, req)
}

func TestConformanceCatchesIgnoredRequestID(t *testing.T) {
	var n atomic.Int64
	b := newBad()
	b.upsert = func(m int64, req plugingo.SourceSyncUpsertRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncUpsertResult, error) {
		req.RequestID = fmt.Sprintf("fresh-%d", n.Add(1))
		req.Key = "" // 重放变成了又一次创建
		return mem.Upsert(m, req)
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "upsert.idempotent_request_id")
}

func TestConformanceCatchesIgnoredDeleteRequestID(t *testing.T) {
	var n atomic.Int64
	b := newBad()
	b.del = func(m int64, req plugingo.SourceSyncDeleteRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncDeleteResult, error) {
		req.RequestID = fmt.Sprintf("fresh-%d", n.Add(1))
		res, err := mem.Delete(m, req)
		if err == nil && res.Status == "already_deleted" {
			return res, &plugingo.SourceSyncError{Code: plugingo.SourceSyncErrRejected} // 第二次不再幂等
		}
		return res, err
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "delete.idempotent_request_id")
}

func TestConformanceCatchesNoFullComplete(t *testing.T) {
	b := newBad()
	b.changes = func(m int64, req plugingo.SourceSyncChangesRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncChangesResult, error) {
		res, err := mem.Changes(m, req)
		res.FullComplete = false
		return res, err
	}
	rep := run(t, plugingo.ProviderCalendarSync, b)
	mustFailCheck(t, rep, "changes.full_complete_on_last_page")
	if r, _ := rep.Result("changes.full_complete_on_last_page"); r.Level != conformance.Should {
		t.Fatal("full_complete is a should-level check")
	}
	if !rep.OK(false) || rep.OK(true) {
		t.Fatal("a should failure must only fail strict mode")
	}
}

func TestConformanceCatchesMissingCursorReset(t *testing.T) {
	b := newBad()
	b.changes = func(m int64, req plugingo.SourceSyncChangesRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncChangesResult, error) {
		res, err := mem.Changes(m, req)
		if res.CursorReset {
			// 把未知游标当成「从头增量」：mode=delta，无 cursor_reset。
			return plugingo.SourceSyncChangesResult{Mode: "delta", NextCursor: "x"}, nil
		}
		return res, err
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "changes.cursor_reset_on_unknown_cursor")
}

func TestConformanceCatchesAcceptedOversize(t *testing.T) {
	b := newBad()
	b.upsert = func(m int64, req plugingo.SourceSyncUpsertRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncUpsertResult, error) {
		if len(req.Content) > plugingo.SourceSyncMaxItemBytes {
			return plugingo.SourceSyncUpsertResult{Key: "big", ETag: `"b"`, Status: "created"}, nil
		}
		return mem.Upsert(m, req)
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "upsert.oversize_rejected")
}

func TestConformanceCatchesMailboxLeak(t *testing.T) {
	b := newBad()
	b.fetch = func(_ int64, req plugingo.SourceSyncFetchRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncFetchResult, error) {
		return mem.Fetch(1, req) // 忽略 mailbox_id，永远读邮箱 1
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "mailbox_isolation")
}

func TestConformanceCatchesIgnoredPreconditions(t *testing.T) {
	b := newBad()
	b.upsert = func(m int64, req plugingo.SourceSyncUpsertRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncUpsertResult, error) {
		req.IfMatch, req.IfNoneMatch = "", false
		return mem.Upsert(m, req)
	}
	rep := run(t, plugingo.ProviderCalendarSync, b)
	mustFailCheck(t, rep, "upsert.if_match_stale_rejected")
	mustFailCheck(t, rep, "upsert.if_none_match_existing_rejected")
}

func TestConformanceCatchesNotificationWithoutScheduling(t *testing.T) {
	b := newBad()
	b.upsert = func(m int64, req plugingo.SourceSyncUpsertRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncUpsertResult, error) {
		res, err := mem.Upsert(m, req)
		if err == nil && req.Scheduling == nil && req.Key != "" {
			res.ScheduleResults = []plugingo.SourceSyncScheduleResult{{Address: "attendee@example.com", Status: "delivered"}}
		}
		return res, err
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "upsert.no_notification_without_scheduling")
}

func TestConformanceCatchesUnstableErrorCodes(t *testing.T) {
	var once atomic.Bool
	target := conformance.HandlerTarget(plugingo.ProviderCalendarSync, plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{PageSize: 2}))
	inner := target.Call
	target.Call = func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		resp, err := inner(ctx, req)
		if !resp.OK && resp.Error == plugingo.SourceSyncErrPreconditionFailed && once.CompareAndSwap(false, true) {
			resp.Error = "CONFLICT_OH_NO"
		}
		return resp, err
	}
	rep := conformance.Run(context.Background(), target)
	mustFailCheck(t, rep, "errors.stable_codes")
	r, _ := rep.Result("errors.stable_codes")
	if strings.Contains(r.Detail, "\n") {
		t.Fatalf("detail must be sanitized: %q", r.Detail)
	}
}

func TestConformanceCatchesWriteAcceptedByReadOnlyProvider(t *testing.T) {
	b := newBad()
	b.describe = func(r plugingo.SourceSyncDescribeResult) plugingo.SourceSyncDescribeResult {
		r.CanWrite = false // 声明只读，却照常接受写入
		return r
	}
	mustFailCheck(t, run(t, plugingo.ProviderCalendarSync, b), "read_only.writes_forbidden")
}

func TestConformanceCatchesAcceptedUnknownOperation(t *testing.T) {
	target := conformance.HandlerTarget(plugingo.ProviderCalendarSync, plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{}))
	inner := target.Call
	target.Call = func(ctx context.Context, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		if req.Operation == "conformance-unknown-op" {
			return plugingo.ProviderResponse{OK: true, Data: []byte(`{}`)}, nil
		}
		return inner(ctx, req)
	}
	mustFailCheck(t, conformance.Run(context.Background(), target), "unknown_operation_rejected")
}

func TestConformanceCatchesDeltaMissingNewItem(t *testing.T) {
	b := newBad()
	b.changes = func(m int64, req plugingo.SourceSyncChangesRequest, mem *plugingo.MemorySourceSync) (plugingo.SourceSyncChangesResult, error) {
		res, err := mem.Changes(m, req)
		if req.Cursor != "" && res.Mode == "delta" {
			res.Items, res.Removed = nil, nil // 增量永远为空
		}
		return res, err
	}
	rep := run(t, plugingo.ProviderCalendarSync, b)
	mustFailCheck(t, rep, "changes.delta_reports_upsert")
}

func TestConformanceBrokenCallDoesNotPanic(t *testing.T) {
	target := conformance.Target{Contract: plugingo.ProviderCalendarSync, Call: func(context.Context, plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
		return plugingo.ProviderResponse{}, context.DeadlineExceeded
	}}
	rep := conformance.Run(context.Background(), target)
	if rep.OK(false) {
		t.Fatal("a provider that always times out passed")
	}
}
