package davfixture

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

var bg = context.Background()

func adapterCode(t *testing.T, err error) *synctypes.AdapterError {
	t.Helper()
	var ae *synctypes.AdapterError
	if !errors.As(err, &ae) {
		t.Fatalf("want *AdapterError, got %T %v", err, err)
	}
	return ae
}

func seedN(p *ProviderFixture, n int) {
	for i := 0; i < n; i++ {
		p.Seed(KindCalendar, Item{Key: "e" + itoa(i) + ".ics", Raw: ics("u"+itoa(i), "s"+itoa(i))})
	}
}

func TestProviderDescribe(t *testing.T) {
	cases := []struct {
		name     string
		opts     []Option
		cursor   string
		upstream string
		status   bool
		canWrite bool
	}{
		{"auto", []Option{WithScheduling(SchedAuto)}, "provider", "server", true, true},
		{"silent", []Option{WithScheduling(SchedSilent), WithCursor(CTag)}, "ctag", "server", false, true},
		{"none", []Option{WithScheduling(SchedNone), WithCursor(None)}, "none", "none", false, true},
		{"liar claims none", []Option{WithScheduling(SchedLiar)}, "provider", "none", false, true},
		{"read only", []Option{WithReadOnly(true)}, "provider", "none", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ad := NewProviderFixture(t, tc.opts...)
			c, err := ad.Describe(bg)
			if err != nil {
				t.Fatal(err)
			}
			if c.CursorKind != tc.cursor || c.Scheduling.Upstream != tc.upstream || c.Scheduling.ScheduleStatusInContent != tc.status || c.CanWrite != tc.canWrite {
				t.Fatalf("caps %+v", c)
			}
			if c.MaxItemBytes != 262144 || c.MaxBatch != 50 || c.MaxOpsPerMinute <= 0 || len(c.Scheduling.SelfAddresses) != 1 || c.Scheduling.SuppressNotifications {
				t.Fatalf("limits %+v", c)
			}
		})
	}
	p, _ := NewProviderFixture(t, WithProviderVCardVersion("4.0"), WithProviderLimits(7, 33), WithProviderSuppressNotifications(true))
	c, _ := p.AdapterFor(KindContacts).Describe(bg)
	if c.VCardVersion != "4.0" || c.MaxBatch != 7 || c.MaxOpsPerMinute != 33 {
		t.Fatalf("contacts caps %+v", c)
	}
	c, _ = p.AdapterFor(KindCalendar).Describe(bg)
	if !c.Scheduling.SuppressNotifications {
		t.Fatal("suppress capability not advertised")
	}
}

func TestProviderChangesSyncToken(t *testing.T) {
	p, ad := NewProviderFixture(t)
	seedN(p, 5)
	// 初始全量，分页（init: 前缀）。
	d, err := ad.Changes(bg, "", 2)
	if err != nil || d.Mode != "full" || len(d.Items) != 2 || !d.HasMore || d.FullComplete || !strings.HasPrefix(d.NextCursor, "init:") {
		t.Fatalf("page1: %+v err=%v", d, err)
	}
	total := len(d.Items)
	for d.HasMore {
		if d, err = ad.Changes(bg, d.NextCursor, 2); err != nil {
			t.Fatal(err)
		}
		total += len(d.Items)
		if d.Mode != "full" {
			t.Fatalf("mode %q", d.Mode)
		}
	}
	if total != 5 || !d.FullComplete || strings.HasPrefix(d.NextCursor, "init:") || d.NextCursor == "" {
		t.Fatalf("final page: total=%d %+v", total, d)
	}
	for _, it := range d.Items {
		if len(it.Content) == 0 || it.ETag == "" || it.ModifiedAt == nil {
			t.Fatalf("inline item incomplete: %+v", it)
		}
	}
	cur := d.NextCursor
	// 增量：改 / 增 / 删。
	p.MutateAsOtherClient(KindCalendar, "e0.ics", func(raw []byte) []byte { return ics("u0", "changed") })
	p.MutateAsOtherClient(KindCalendar, "e9.ics", func(raw []byte) []byte { return ics("u9", "new") })
	p.MutateAsOtherClient(KindCalendar, "e1.ics", func(raw []byte) []byte { return nil })
	d, err = ad.Changes(bg, cur, 50)
	if err != nil || d.Mode != "delta" || len(d.Items) != 2 || len(d.Removed) != 1 || d.Removed[0] != "e1.ics" || d.HasMore {
		t.Fatalf("delta: %+v err=%v", d, err)
	}
	// 无变化。
	if d2, _ := ad.Changes(bg, d.NextCursor, 50); d2.Mode != "delta" || len(d2.Items) != 0 || len(d2.Removed) != 0 {
		t.Fatalf("no-op delta: %+v", d2)
	}
	// 游标失效。
	p.Fault().ResetCursor()
	if d3, err := ad.Changes(bg, d.NextCursor, 50); err != nil || !d3.CursorReset {
		t.Fatalf("expected CursorReset: %+v err=%v", d3, err)
	}
	if d4, _ := ad.Changes(bg, "garbage", 50); !d4.CursorReset {
		t.Fatal("garbage cursor must reset")
	}
}

func TestProviderChangesCTagAndNone(t *testing.T) {
	t.Run("ctag", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithCursor(CTag))
		seedN(p, 3)
		d, _ := ad.Changes(bg, "", 2)
		if d.Mode != "full" || len(d.Items) != 2 || !d.HasMore || !strings.HasPrefix(d.NextCursor, "page:") {
			t.Fatalf("page1 %+v", d)
		}
		d, _ = ad.Changes(bg, d.NextCursor, 2)
		if len(d.Items) != 1 || d.HasMore || !d.FullComplete || d.NextCursor == "" {
			t.Fatalf("page2 %+v", d)
		}
		cur := d.NextCursor
		if same, _ := ad.Changes(bg, cur, 2); same.Mode != "delta" || len(same.Items) != 0 || same.NextCursor != cur {
			t.Fatalf("unchanged ctag: %+v", same)
		}
		p.MutateAsOtherClient(KindCalendar, "e0.ics", func([]byte) []byte { return ics("u0", "x") })
		if ch, _ := ad.Changes(bg, cur, 50); ch.Mode != "full" || len(ch.Items) != 3 || !ch.FullComplete {
			t.Fatalf("changed ctag must trigger a full listing: %+v", ch)
		}
	})
	t.Run("none", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithCursor(None), WithProviderInlineContent(false))
		seedN(p, 2)
		a, _ := ad.Changes(bg, "", 50)
		b, _ := ad.Changes(bg, a.NextCursor, 50)
		if a.Mode != "full" || b.Mode != "full" || len(b.Items) != 2 || !b.FullComplete {
			t.Fatalf("none-tier always lists: %+v / %+v", a, b)
		}
		for _, it := range a.Items {
			if len(it.Content) != 0 || it.ETag == "" {
				t.Fatalf("non-inline item must carry only the etag: %+v", it)
			}
		}
		got, err := ad.Fetch(bg, []string{a.Items[0].Key, "missing.ics"})
		if err != nil || len(got) != 1 || len(got[0].Content) == 0 {
			t.Fatalf("fetch: %+v err=%v", got, err)
		}
	})
}

func TestProviderFetchBatchLimit(t *testing.T) {
	p, ad := NewProviderFixture(t, WithProviderLimits(2, 0))
	seedN(p, 3)
	if _, err := ad.Fetch(bg, []string{"e0.ics", "e1.ics", "e2.ics"}); adapterCode(t, err).Code != synctypes.ErrRejected {
		t.Fatalf("over-batch: %v", err)
	}
	if got, err := ad.Fetch(bg, []string{"e0.ics", "e1.ics"}); err != nil || len(got) != 2 {
		t.Fatalf("fetch: %v %v", got, err)
	}
}

func TestProviderUpsertAndDeleteSemantics(t *testing.T) {
	p, ad := NewProviderFixture(t)
	body := ics("u1", "one")
	r, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: body, IfNoneMatch: true, RequestID: "r1"})
	if err != nil || r.Status != "created" || r.Key != "a.ics" || r.ETag == "" {
		t.Fatalf("create: %+v %v", r, err)
	}
	// 幂等重放：同 RequestID 得到完全相同的结果，且只写入一次。
	again, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: body, IfNoneMatch: true, RequestID: "r1"})
	if err != nil || again.Status != "created" || again.ETag != r.ETag {
		t.Fatalf("replay: %+v %v", again, err)
	}
	// 新 RequestID 的重复创建 → 412。
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: body, IfNoneMatch: true, RequestID: "r2"}); adapterCode(t, err).Code != synctypes.ErrPreconditionFailed {
		t.Fatalf("duplicate create: %v", err)
	}
	// 相同内容 → unchanged；变更 → updated；陈旧 If-Match → 412。
	if u, _ := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: body, IfMatch: r.ETag, RequestID: "r3"}); u.Status != "unchanged" {
		t.Fatalf("same content: %+v", u)
	}
	u, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u1", "two"), IfMatch: r.ETag, RequestID: "r4"})
	if err != nil || u.Status != "updated" || u.ETag == r.ETag || !strings.Contains(string(u.Content), "SUMMARY:two") {
		t.Fatalf("update: %+v %v", u, err)
	}
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u1", "three"), IfMatch: r.ETag, RequestID: "r5"}); adapterCode(t, err).Code != synctypes.ErrPreconditionFailed {
		t.Fatalf("stale if-match: %v", err)
	}
	// 被拒内容。
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "bad.ics", Content: []byte("garbage"), RequestID: "r6"}); adapterCode(t, err).Code != synctypes.ErrRejected {
		t.Fatalf("invalid data: %v", err)
	}
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "big.ics", Content: make([]byte, 262145), RequestID: "r7"}); adapterCode(t, err).Code != synctypes.ErrTooLarge {
		t.Fatalf("too large: %v", err)
	}
	// 删除：陈旧 If-Match 412；成功；重放 / 再删 → already_deleted。
	if _, err := ad.Delete(bg, synctypes.DeleteOp{Key: "a.ics", IfMatch: r.ETag, RequestID: "d1"}); adapterCode(t, err).Code != synctypes.ErrPreconditionFailed {
		t.Fatalf("stale delete: %v", err)
	}
	d, err := ad.Delete(bg, synctypes.DeleteOp{Key: "a.ics", IfMatch: u.ETag, RequestID: "d2"})
	if err != nil || d.Status != "deleted" {
		t.Fatalf("delete: %+v %v", d, err)
	}
	if d, _ = ad.Delete(bg, synctypes.DeleteOp{Key: "a.ics", RequestID: "d3"}); d.Status != "already_deleted" {
		t.Fatalf("second delete: %+v", d)
	}
	if d, _ = ad.Delete(bg, synctypes.DeleteOp{Key: "a.ics", IfMatch: u.ETag, RequestID: "d2"}); d.Status != "already_deleted" {
		t.Fatalf("replayed delete: %+v", d)
	}
	if len(p.Items(KindCalendar)) != 0 {
		t.Fatal("state")
	}
}

func TestProviderIgnoreRequestIDViolatesIdempotency(t *testing.T) {
	_, ad := NewProviderFixture(t, WithProviderIgnoreRequestID(true))
	op := synctypes.UpsertOp{Key: "a.ics", Content: ics("u1", "one"), IfNoneMatch: true, RequestID: "same"}
	if r, err := ad.Upsert(bg, op); err != nil || r.Status != "created" {
		t.Fatalf("first: %+v %v", r, err)
	}
	if _, err := ad.Upsert(bg, op); adapterCode(t, err).Code != synctypes.ErrPreconditionFailed {
		t.Fatalf("a violating provider must double-apply the replay: %v", err)
	}
}

func TestProviderFaultMapping(t *testing.T) {
	type tc struct {
		name      string
		arm       func(*Faults)
		code      synctypes.ErrorCode
		uncertain bool
		retry     time.Duration
		landed    bool
	}
	writeCases := []tc{
		{"timeout not applied", func(f *Faults) { f.Timeout(false, On("upsert")) }, synctypes.ErrTimeout, true, 0, false},
		{"timeout applied", func(f *Faults) { f.Timeout(true, On("upsert")) }, synctypes.ErrTimeout, true, 0, true},
		{"429", func(f *Faults) { f.RetryAfter(9*time.Second, On("upsert")) }, synctypes.ErrRateLimited, false, 9 * time.Second, false},
		{"401", func(f *Faults) { f.Status(401, On("upsert")) }, synctypes.ErrAuthFailed, false, 0, false},
		{"403", func(f *Faults) { f.Status(403, On("upsert")) }, synctypes.ErrWriteForbidden, false, 0, false},
		{"412", func(f *Faults) { f.Status(412, On("upsert")) }, synctypes.ErrPreconditionFailed, false, 0, false},
		{"500 after apply", func(f *Faults) { f.Status(500, On("upsert"), AfterApply()) }, synctypes.ErrTemporary, true, 0, true},
		{"redirect", func(f *Faults) { f.Redirect(true, On("upsert")) }, synctypes.ErrRedirect, false, 0, false},
	}
	for _, c := range writeCases {
		t.Run("upsert "+c.name, func(t *testing.T) {
			p, ad := NewProviderFixture(t)
			c.arm(p.Fault())
			_, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u1", "x"), RequestID: "r"})
			ae := adapterCode(t, err)
			if ae.Code != c.code || ae.Uncertain != c.uncertain || ae.RetryAfter != c.retry {
				t.Fatalf("got %+v want code=%s uncertain=%v retry=%v", ae, c.code, c.uncertain, c.retry)
			}
			if _, landed := p.get(KindCalendar, "a.ics"); landed != c.landed {
				t.Fatalf("landed=%v want %v", landed, c.landed)
			}
		})
	}
	t.Run("error text carries no content", func(t *testing.T) {
		p, ad := NewProviderFixture(t)
		p.Fault().Status(403, On("upsert"))
		_, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "secret-name.ics", Content: ics("u1", "TOP-SECRET-SUMMARY"), RequestID: "r"})
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "secret-name") {
			t.Fatalf("leaky error %q", err)
		}
	})
	t.Run("read faults", func(t *testing.T) {
		p, ad := NewProviderFixture(t)
		seedN(p, 3)
		p.Fault().Truncate(10, On("changes"), Times(1))
		if _, err := ad.Changes(bg, "", 50); adapterCode(t, err).Code != synctypes.ErrIncomplete {
			t.Fatalf("truncate: %v", err)
		}
		p.Fault().Oversize(1<<20, On("changes"), Times(1))
		if _, err := ad.Changes(bg, "", 50); adapterCode(t, err).Code != synctypes.ErrTooLarge {
			t.Fatalf("oversize: %v", err)
		}
		p.Fault().BadHref(On("changes"), Times(1))
		if _, err := ad.Changes(bg, "", 50); adapterCode(t, err).Code != synctypes.ErrIncomplete {
			t.Fatalf("bad key: %v", err)
		}
		p.Fault().DupHref(On("fetch"), Times(1))
		if _, err := ad.Fetch(bg, []string{"e0.ics"}); adapterCode(t, err).Code != synctypes.ErrIncomplete {
			t.Fatalf("dup key: %v", err)
		}
		p.Fault().RetryAfter(2*time.Second, On("changes"), Times(1))
		if _, err := ad.Changes(bg, "", 50); adapterCode(t, err).Code != synctypes.ErrRateLimited {
			t.Fatalf("429: %v", err)
		}
		p.Fault().Timeout(false, On("describe"), Times(1))
		if _, err := ad.Describe(bg); adapterCode(t, err).Code != synctypes.ErrTimeout || adapterCode(t, err).Uncertain {
			t.Fatalf("read timeout must not be uncertain: %v", err)
		}
		p.Fault().Status(401, On("fetch"), Times(1))
		if _, err := ad.Fetch(bg, []string{"e0.ics"}); adapterCode(t, err).Code != synctypes.ErrAuthFailed {
			t.Fatalf("401: %v", err)
		}
	})
	t.Run("raw faults deliver malformed data", func(t *testing.T) {
		p, ad := NewProviderFixture(t)
		p.RawFaults(true)
		seedN(p, 4)
		p.Fault().DupHref(On("changes"), Times(1))
		d, err := ad.Changes(bg, "", 50)
		if err != nil || len(d.Items) != 5 {
			t.Fatalf("raw dup: %v %d", err, len(d.Items))
		}
		p.Fault().BadHref(On("changes"), Times(1))
		d, _ = ad.Changes(bg, "", 50)
		if !strings.Contains(d.Items[0].Key, "..") {
			t.Fatalf("raw bad key: %q", d.Items[0].Key)
		}
		p.Fault().Truncate(1, On("changes"), Times(1))
		d, _ = ad.Changes(bg, "", 50)
		if len(d.Items) != 2 || !d.FullComplete {
			t.Fatalf("raw truncate must lie about completeness: %+v", d)
		}
		p.Fault().Oversize(1, On("changes"), Times(1))
		d, _ = ad.Changes(bg, "", 50)
		if len(d.Items[0].Content) <= 262144 {
			t.Fatal("raw oversize")
		}
		p.Fault().DropItems(2, On("changes"), Times(1))
		if d, _ = ad.Changes(bg, "", 50); len(d.Items) != 2 || !d.FullComplete {
			t.Fatalf("drop: %+v", d)
		}
		p.Fault().TamperETag(On("changes"), Times(1))
		d, _ = ad.Changes(bg, "", 50)
		actual := p.Items(KindCalendar)
		if d.Items[0].ETag == actual[0].ETag {
			t.Fatal("etag not tampered")
		}
	})
	t.Run("context cancellation", func(t *testing.T) {
		p, ad := NewProviderFixture(t)
		p.Fault().Delay(time.Minute, On("upsert"))
		ctx, cancel := context.WithTimeout(bg, 80*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := ad.Upsert(ctx, synctypes.UpsertOp{Key: "a.ics", Content: ics("u", "x")})
		ae := adapterCode(t, err)
		if ae.Code != synctypes.ErrTimeout || !ae.Uncertain || time.Since(start) > 5*time.Second || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ctx: %+v after %v", ae, time.Since(start))
		}
		done, cancel2 := context.WithCancel(bg)
		cancel2()
		if _, err := ad.Fetch(done, nil); adapterCode(t, err).Code != synctypes.ErrTimeout {
			t.Fatalf("pre-cancelled: %v", err)
		}
	})
}

func TestProviderSchedulingContract(t *testing.T) {
	m := meeting("m1", "Sync", "", bob)
	t.Run("auto with intent schedules and reports hashed statuses", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedAuto))
		r, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1",
			Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "all", ConfirmID: 42}})
		if err != nil || len(r.ScheduleResults) != 1 || r.ScheduleResults[0].Status != "1.1" || r.ScheduleResults[0].AddressHash != AddressHash(nil, bob) {
			t.Fatalf("results: %+v %v", r, err)
		}
		if len(msgsOfP(p, "REQUEST", bob)) != 1 || !strings.Contains(string(r.Content), "SCHEDULE-STATUS=1.1") {
			t.Fatalf("itip %+v", p.ITIPLog())
		}
		calls := p.Calls()
		if last := calls[len(calls)-1]; !last.HadSchedule || last.Notify != "default" || last.ConfirmID != 42 || last.RequestID != "r1" {
			t.Fatalf("call log %+v", last)
		}
		// 删除 → CANCEL。
		if _, err := ad.Delete(bg, synctypes.DeleteOp{Key: "m.ics", RequestID: "d1", Scheduling: &synctypes.SchedulingIntent{Notify: "default"}}); err != nil {
			t.Fatal(err)
		}
		if len(msgsOfP(p, "CANCEL", bob)) != 1 {
			t.Fatalf("cancel: %+v", p.ITIPLog())
		}
	})
	t.Run("no intent means the provider must not notify", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedAuto))
		if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1"}); err != nil {
			t.Fatal(err)
		}
		if len(p.ITIPLog()) != 0 {
			t.Fatalf("provider notified without a core-approved intent: %+v", p.ITIPLog())
		}
	})
	t.Run("liar notifies regardless", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedLiar))
		_, _ = ad.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1"})
		if len(msgsOfP(p, "REQUEST", bob)) != 1 {
			t.Fatal("liar provider must notify without an intent so double-send detection can be tested")
		}
	})
	t.Run("suppress", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedAuto))
		_, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1", Scheduling: &synctypes.SchedulingIntent{Notify: "suppress"}})
		if adapterCode(t, err).Code != synctypes.ErrUnsupported {
			t.Fatalf("suppress without the capability: %v", err)
		}
		p2, ad2 := NewProviderFixture(t, WithScheduling(SchedAuto), WithProviderSuppressNotifications(true))
		if _, err := ad2.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1", Scheduling: &synctypes.SchedulingIntent{Notify: "suppress"}}); err != nil {
			t.Fatal(err)
		}
		if len(p2.ITIPLog()) != 0 || len(p.ITIPLog()) != 0 {
			t.Fatal("suppressed write notified")
		}
	})
	t.Run("silent exposes no statuses", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedSilent))
		r, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1", Scheduling: &synctypes.SchedulingIntent{Notify: "default"}})
		if err != nil || len(r.ScheduleResults) != 0 || strings.Contains(string(r.Content), "SCHEDULE-STATUS") {
			t.Fatalf("silent: %+v %v", r, err)
		}
		if len(p.ITIPLog()) != 1 {
			t.Fatal("silent provider still schedules")
		}
	})
	t.Run("idempotent replay does not re-notify", func(t *testing.T) {
		p, ad := NewProviderFixture(t, WithScheduling(SchedAuto))
		op := synctypes.UpsertOp{Key: "m.ics", Content: m, RequestID: "r1", Scheduling: &synctypes.SchedulingIntent{Notify: "default"}}
		_, _ = ad.Upsert(bg, op)
		p.Fault().Timeout(true, On("upsert"), Times(1))
		_, err := ad.Upsert(bg, op) // 重放，响应丢失
		if adapterCode(t, err).Code != synctypes.ErrTimeout {
			t.Fatalf("replay: %v", err)
		}
		if _, err := ad.Upsert(bg, op); err != nil {
			t.Fatal(err)
		}
		if n := len(msgsOfP(p, "REQUEST", bob)); n != 1 {
			t.Fatalf("replays re-notified: %d", n)
		}
	})
}

func msgsOfP(p *ProviderFixture, method, to string) []ITIPMessage {
	var out []ITIPMessage
	for _, m := range p.ITIPLog() {
		if m.Method == method && (to == "" || m.To == to) {
			out = append(out, m)
		}
	}
	return out
}

func TestProviderContactsAdapter(t *testing.T) {
	p, _ := NewProviderFixture(t)
	ad := p.AdapterFor(KindContacts)
	r, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "c.vcf", Content: vcf("c1", "Carol"), IfNoneMatch: true, RequestID: "r1"})
	if err != nil || r.Status != "created" || len(r.ScheduleResults) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "bad.vcf", Content: []byte("garbage"), RequestID: "r2"}); adapterCode(t, err).Code != synctypes.ErrRejected {
		t.Fatalf("bad vcard: %v", err)
	}
	d, _ := ad.Changes(bg, "", 50)
	if len(d.Items) != 1 || d.Items[0].Key != "c.vcf" {
		t.Fatalf("contacts changes: %+v", d)
	}
	if cal, _ := p.AdapterFor(KindCalendar).Changes(bg, "", 50); len(cal.Items) != 0 {
		t.Fatal("kinds must be isolated")
	}
	if len(p.Items(KindContacts)) != 1 || len(p.Items(KindCalendar)) != 0 {
		t.Fatal("state")
	}
}

func TestProviderReadOnlyCollectionRejectsWrites(t *testing.T) {
	p, ad := NewProviderFixture(t, WithReadOnly(true))
	p.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("u", "x")})
	if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u", "y"), RequestID: "r"}); adapterCode(t, err).Code != synctypes.ErrWriteForbidden {
		t.Fatalf("%v", err)
	}
	if _, err := ad.Delete(bg, synctypes.DeleteOp{Key: "a.ics", RequestID: "d"}); adapterCode(t, err).Code != synctypes.ErrWriteForbidden {
		t.Fatalf("delete on read-only collection must be forbidden: %v", err)
	}
	if len(p.Items(KindCalendar)) != 1 {
		t.Fatal("read-only item must survive")
	}
}

func TestProviderCallLogIsContentFree(t *testing.T) {
	p, ad := NewProviderFixture(t)
	p.Fault().Status(403, On("upsert"), Times(1))
	_, _ = ad.Describe(bg)
	_, _ = ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u", "PRIVATE-TITLE"), RequestID: "r1"})
	_, _ = ad.Upsert(bg, synctypes.UpsertOp{Key: "a.ics", Content: ics("u", "PRIVATE-TITLE"), RequestID: "r2"})
	calls := p.Calls()
	if len(calls) != 3 || calls[0].Op != "describe" || calls[1].Err != synctypes.ErrWriteForbidden || calls[2].Err != "" {
		t.Fatalf("calls %+v", calls)
	}
	if len(calls[1].FaultsFired) != 1 || calls[1].FaultsFired[0] != "status" || calls[1].ContentBytes == 0 {
		t.Fatalf("fault trace %+v", calls[1])
	}
	for i, c := range calls {
		if c.Seq != i+1 {
			t.Fatalf("seq %d at %d", c.Seq, i)
		}
	}
}

func TestProviderConcurrentUse(t *testing.T) {
	p, ad := NewProviderFixture(t, WithScheduling(SchedAuto))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				key := "k" + itoa(g) + "-" + itoa(i) + ".ics"
				rid := "r" + itoa(g) + "-" + itoa(i)
				if _, err := ad.Upsert(bg, synctypes.UpsertOp{Key: key, Content: ics("u"+key, "s"), RequestID: rid}); err != nil {
					t.Errorf("upsert: %v", err)
					return
				}
				_, _ = ad.Changes(bg, "", 20)
				_, _ = ad.Fetch(bg, []string{key})
				if i%3 == 0 {
					_, _ = ad.Delete(bg, synctypes.DeleteOp{Key: key, RequestID: "d" + rid})
				}
				p.MutateAsOtherClient(KindCalendar, "shared.ics", func([]byte) []byte { return ics("shared", "s"+itoa(g)) })
				_ = p.Calls()
			}
		}(g)
	}
	wg.Wait()
	if n := len(p.Items(KindCalendar)); n != 8*10+1 {
		t.Fatalf("items=%d", n)
	}
}
