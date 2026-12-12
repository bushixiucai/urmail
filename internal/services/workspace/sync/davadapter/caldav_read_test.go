package davadapter

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func TestDescribeCapabilities(t *testing.T) {
	cases := []struct {
		name   string
		opts   []davfixture.Option
		cursor string
		write  bool
		sched  string
	}{
		{"sync-token", []davfixture.Option{davfixture.WithCursor(davfixture.SyncToken)}, "sync_token", true, "none"},
		{"ctag", []davfixture.Option{davfixture.WithCursor(davfixture.CTag)}, "ctag", true, "none"},
		{"none", []davfixture.Option{davfixture.WithCursor(davfixture.None)}, "none", true, "none"},
		{"readonly-collection", []davfixture.Option{davfixture.WithReadOnly(true)}, "sync_token", false, "none"},
		{"sched-auto", []davfixture.Option{davfixture.WithScheduling(davfixture.SchedAuto)}, "sync_token", true, "server"},
		{"sched-silent", []davfixture.Option{davfixture.WithScheduling(davfixture.SchedSilent)}, "sync_token", true, "server"},
		{"sched-liar", []davfixture.Option{davfixture.WithScheduling(davfixture.SchedLiar)}, "sync_token", true, "none"},
		{"sched-none", []davfixture.Option{davfixture.WithScheduling(davfixture.SchedNone)}, "sync_token", true, "none"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.opts...)
			caps, err := e.ad.Describe(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if caps.CursorKind != c.cursor || caps.CanWrite != c.write || caps.Scheduling.Upstream != c.sched {
				t.Fatalf("%+v", caps)
			}
			if caps.MaxBatch != 50 || caps.MaxItemBytes != 262144 || caps.MaxOpsPerMinute <= 0 {
				t.Fatalf("limits %+v", caps)
			}
			if caps.Scheduling.SuppressNotifications || caps.Scheduling.ScheduleStatusInContent {
				t.Fatalf("direct DAV must never claim suppression / status-in-content: %+v", caps.Scheduling)
			}
			if got := caps.Scheduling.SelfAddresses; len(got) != 1 || got[0] != "alice@fixture.example" {
				t.Fatalf("self addresses %v", got)
			}
			if strings.Contains(caps.AccountHint, "alice") || strings.Contains(caps.AccountHint, testPass) {
				t.Fatalf("account hint leaks identity: %q", caps.AccountHint)
			}
		})
	}
	t.Run("max-resource-size", func(t *testing.T) {
		e := newEnv(t, davfixture.WithMaxResourceSize(4096))
		caps, err := e.ad.Describe(e.ctx)
		if err != nil || caps.MaxItemBytes != 4096 {
			t.Fatalf("%+v %v", caps, err)
		}
	})
}

func TestDescribeAuthFailure(t *testing.T) {
	fx := davfixture.New(t, davfixture.WithCredentials(testUser, testPass))
	e := attach(t, fx, testUser, "wrong")
	_, err := e.ad.Describe(e.ctx)
	mustCode(t, err, synctypes.ErrAuthFailed)
	_, err = e.ad.Changes(e.ctx, "", 50)
	mustCode(t, err, synctypes.ErrAuthFailed)
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u1", "x")})
	mustCode(t, err, synctypes.ErrAuthFailed)
}

// 三档游标：sync-token / ctag / none 的初始、无变化、有变化三种形态。
func TestChangesThreeCursorTiers(t *testing.T) {
	for _, tier := range []struct {
		name     string
		kind     davfixture.CursorKind
		prefix   string
		noChange int // 第二次读取（无变化）返回的条目数：sync-token / ctag 为 0，none 为全量
	}{
		{"sync-token", davfixture.SyncToken, pfxSync, 0},
		{"ctag", davfixture.CTag, pfxCTag, 0},
		{"none", davfixture.None, "", 3},
	} {
		t.Run(tier.name, func(t *testing.T) {
			e := newEnv(t, davfixture.WithCursor(tier.kind))
			e.seed("a.ics", ics("ua", "A"))
			e.seed("b.ics", ics("ub", "B"))
			e.seed("c.ics", ics("uc", "C"))

			d, err := e.ad.Changes(e.ctx, "", 100)
			if err != nil {
				t.Fatal(err)
			}
			if d.Mode != "full" || !d.FullComplete || d.HasMore || len(d.Items) != 3 {
				t.Fatalf("initial: %+v", d)
			}
			if !strings.HasPrefix(d.NextCursor, tier.prefix) || (tier.prefix != "" && len(d.NextCursor) <= len(tier.prefix)) {
				t.Fatalf("cursor %q", d.NextCursor)
			}
			for _, it := range d.Items {
				if it.ETag == "" || it.Content != nil || !strings.HasPrefix(it.Key, collPath()) {
					t.Fatalf("item %+v", it)
				}
			}
			cur := d.NextCursor

			// 无变化。
			d2, err := e.ad.Changes(e.ctx, cur, 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(d2.Items) != tier.noChange || len(d2.Removed) != 0 || d2.HasMore {
				t.Fatalf("no-change: %+v", d2)
			}
			if tier.noChange == 0 && d2.Mode != "delta" {
				t.Fatalf("mode %q", d2.Mode)
			}
			cur = d2.NextCursor

			// 另一客户端：改 a、删 b、增 d。
			e.fx.MutateAsOtherClient("a.ics", func([]byte) []byte { return ics("ua", "A2") })
			e.fx.DeleteAsOtherClient("b.ics")
			e.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "d.ics", Raw: ics("ud", "D")})
			d3, err := e.ad.Changes(e.ctx, cur, 100)
			if err != nil {
				t.Fatal(err)
			}
			switch tier.kind {
			case davfixture.SyncToken:
				if d3.Mode != "delta" || len(d3.Items) != 2 || len(d3.Removed) != 1 || d3.Removed[0] != collPath()+"b.ics" {
					t.Fatalf("delta: %+v", d3)
				}
				if d3.FullComplete {
					t.Fatal("delta must not claim a complete listing")
				}
			default:
				if d3.Mode != "full" || !d3.FullComplete || len(d3.Items) != 3 || len(d3.Removed) != 0 {
					t.Fatalf("full: %+v", d3)
				}
				if got := asSet(keysOf(d3.Items)); got[collPath()+"b.ics"] || !got[collPath()+"d.ics"] {
					t.Fatalf("keys %v", got)
				}
			}
		})
	}
}

func TestSyncTokenInitialPaging(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		e.seed(newName(i), ics("u"+newName(i), "S"))
	}
	var pages []synctypes.Delta
	cursor := ""
	for range 10 {
		d, err := e.ad.Changes(e.ctx, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, d)
		if !d.HasMore {
			break
		}
		if !strings.HasPrefix(d.NextCursor, pfxSyncInit) || d.Mode != "full" || d.FullComplete {
			t.Fatalf("mid page %+v", d)
		}
		cursor = d.NextCursor
	}
	if len(pages) < 3 {
		t.Fatalf("expected ≥3 pages, got %d", len(pages))
	}
	last := pages[len(pages)-1]
	if !strings.HasPrefix(last.NextCursor, pfxSync) || !last.FullComplete || last.Mode != "full" {
		t.Fatalf("last page %+v", last)
	}
	seen := map[string]bool{}
	for _, p := range pages {
		for _, it := range p.Items {
			if seen[it.Key] {
				t.Fatalf("duplicate %s across pages", it.Key)
			}
			seen[it.Key] = true
			if !strings.HasPrefix(it.Key, "urmail-") {
				t.Fatalf("own resources must use the bare key form: %q", it.Key)
			}
		}
	}
	if len(seen) != 5 {
		t.Fatalf("got %d items", len(seen))
	}
}

func TestCursorResetAndBadCursor(t *testing.T) {
	e := newEnv(t)
	e.seed("a.ics", ics("ua", "A"))
	d, err := e.ad.Changes(e.ctx, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	e.fx.Fault().ResetCursor()
	d2, err := e.ad.Changes(e.ctx, d.NextCursor, 50)
	if err != nil || !d2.CursorReset {
		t.Fatalf("want CursorReset, got %+v %v", d2, err)
	}
	for _, bad := range []string{"garbage", "st9:abc", strings.Repeat("x", 3000)} {
		d, err := e.ad.Changes(e.ctx, bad, 50)
		if err != nil || !d.CursorReset {
			t.Fatalf("cursor %.10q: %+v %v", bad, d, err)
		}
	}
}

func TestFetchByteExactAcrossCorpus(t *testing.T) {
	t.Run("calendar-query", func(t *testing.T) { fetchByteExact(t, davfixture.None, true) })
	// sync-collection 无法按组件过滤：VTODO 资源也会出现在列表里，由引擎在解析时标 UNPARSEABLE 隔离。
	t.Run("sync-collection", func(t *testing.T) { fetchByteExact(t, davfixture.SyncToken, false) })
}

func fetchByteExact(t *testing.T, kind davfixture.CursorKind, filtered bool) {
	e := newEnv(t, davfixture.WithCursor(kind))
	var want = map[string][]byte{}
	for _, s := range davfixture.MustCorpus("calendar") {
		e.fx.Seed(davfixture.KindCalendar, s.Item())
		if !filtered || bytes.Contains(bytes.ToUpper(s.Raw), []byte("BEGIN:VEVENT")) {
			want[collPath()+s.File] = s.Raw
		}
	}
	items, _, _ := e.readAll("", 500)
	if len(items) != len(want) {
		t.Fatalf("listing has %d items, want %d", len(items), len(want))
	}
	got := 0
	for i := 0; i < len(items); i += 40 {
		batch := items[i:min(i+40, len(items))]
		keys := make([]string, 0, len(batch))
		for _, it := range batch {
			keys = append(keys, it.Key)
		}
		fetched, err := e.ad.Fetch(e.ctx, keys)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fetched {
			raw, ok := want[f.Key]
			if !ok {
				t.Fatalf("unexpected key %q", f.Key)
			}
			if _, perr := collab.ParseICalendar(string(raw)); perr != nil && len(raw) <= maxItemBytes {
				// T6：不可解析正文原样交给引擎隔离（不得剥成「仅 ETag」）。
				if len(f.Content) == 0 || f.ETag == "" {
					t.Fatalf("%s: unparseable items must keep content for engine quarantine", f.Key)
				}
				if !bytes.Equal(f.Content, raw) {
					t.Fatalf("%s: unparseable content not byte-identical", f.Key)
				}
				continue
			}
			if !bytes.Equal(f.Content, raw) {
				if len(raw) > maxItemBytes {
					continue
				}
				t.Fatalf("%s: content not byte-identical", f.Key)
			}
			if f.ETag == "" || f.ModifiedAt == nil {
				t.Fatalf("%s: missing etag / modified: %+v", f.Key, f)
			}
			got++
		}
	}
	if got == 0 {
		t.Fatal("nothing fetched")
	}
}

// 无法解析的条目原样交给引擎：列表不受影响；取正文时保留 Content，由引擎登记 UNPARSEABLE 隔离记录（对成员可见）。
func TestUnparseableItemsAreIsolated(t *testing.T) {
	e := newEnv(t)
	e.seed("good.ics", ics("g1", "Good"))
	badRaw := []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\n") // 缺 END
	e.seed("bad.ics", badRaw)
	e.seed("good2.ics", ics("g2", "Good 2"))
	items, _, d := e.readAll("", 50)
	if len(items) != 3 || !d.FullComplete {
		t.Fatalf("listing %+v", items)
	}
	fetched, err := e.ad.Fetch(e.ctx, keysOf(items))
	if err != nil || len(fetched) != 3 {
		t.Fatalf("fetch: %v %d", err, len(fetched))
	}
	for _, f := range fetched {
		if strings.HasSuffix(f.Key, "bad.ics") {
			if len(f.Content) == 0 || f.ETag == "" {
				t.Fatalf("unparseable content must be visible to the engine for quarantine: %+v", f)
			}
			if !bytes.Equal(f.Content, badRaw) && !bytes.Contains(f.Content, []byte("UID:x")) {
				t.Fatalf("unparseable body must not be stripped: %q", f.Content)
			}
			continue
		}
		if strings.HasSuffix(f.Key, "good.ics") && len(f.Content) == 0 {
			t.Fatalf("healthy items keep their content: %+v", f)
		}
	}
}

func TestFetchOmitsMissingAndTruncatesOversize(t *testing.T) {
	e := newEnv(t)
	e.seed("a.ics", ics("ua", "A"))
	big := ics("ub", "Big", "DESCRIPTION:"+strings.Repeat("x", 70))
	big = append(big[:len(big)-len("END:VEVENT\r\nEND:VCALENDAR\r\n")], []byte(strings.Repeat("X-PAD:"+strings.Repeat("p", 60)+"\r\n", 6000)+"END:VEVENT\r\nEND:VCALENDAR\r\n")...)
	if len(big) <= maxItemBytes {
		t.Fatalf("test item too small: %d", len(big))
	}
	e.seed("big.ics", big)
	got, err := e.ad.Fetch(e.ctx, []string{collPath() + "a.ics", collPath() + "nope.ics", collPath() + "big.ics"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results: %v", len(got), keysOf(got))
	}
	for _, g := range got {
		if strings.HasSuffix(g.Key, "big.ics") && len(g.Content) != maxItemBytes+1 {
			t.Fatalf("oversize content must be cut to MaxItemBytes+1 (got %d) so the engine marks TOO_LARGE", len(g.Content))
		}
	}
}

func TestKeyForms(t *testing.T) {
	e := newEnv(t)
	cal := e.cal
	// 引擎生成的资源名 → 裸名；其余 → 转义路径。
	for href, want := range map[string]string{
		collPath() + "urmail-0123456789abcdef.ics": "urmail-0123456789abcdef.ics",
		collPath() + "evt-1.ics":                   collPath() + "evt-1.ics",
		collPath() + "a%20b%C3%A9.ics":             collPath() + "a%20b%C3%A9.ics",
		collPath() + "urmail-xyz.ics":              collPath() + "urmail-xyz.ics",
		e.fx.URL() + collPath() + "x.ics":          collPath() + "x.ics",
	} {
		got, skip, err := cal.keyOf(href)
		if err != nil || skip || got != want {
			t.Errorf("keyOf(%q) = %q skip=%v err=%v, want %q", href, got, skip, err, want)
		}
	}
	for _, href := range []string{collPath(), collPath() + "sub/"} {
		if _, skip, err := cal.keyOf(href); !skip || err != nil {
			t.Errorf("keyOf(%q): skip=%v err=%v", href, skip, err)
		}
	}
	for _, href := range []string{
		"/dav/calendars/bob/default/x.ics", collPath() + "../x.ics", collPath() + "%2e%2e/x.ics", collPath() + "../default/../../x.ics",
		"https://evil.example" + collPath() + "x.ics", "http://" + e.fx.Host() + collPath() + "x.ics", collPath() + "x.ics?a=b",
		"https://u:p@" + e.fx.Host() + collPath() + "x.ics", collPath() + "x.ics#f", collPath() + strings.Repeat("a", 3000),
	} {
		if k, _, err := cal.keyOf(href); err == nil {
			t.Errorf("keyOf(%q) accepted: %q", href, k)
		}
	}
	// key → URL 往返；拒绝裸的任意名字、集合外路径、控制字符。
	for _, key := range []string{"urmail-0123456789abcdef.ics", collPath() + "evt-1.ics", collPath() + "a%20b.ics"} {
		u, err := cal.urlOf(key)
		if err != nil || !strings.HasPrefix(u.Path, collPath()) || u.Host != cal.c.base.Host {
			t.Errorf("urlOf(%q) = %v %v", key, u, err)
		}
	}
	for _, key := range []string{"", "evil.ics", "../x.ics", "urmail-0123456789abcdeg.ics", "/etc/passwd", "/dav/calendars/bob/default/x.ics",
		collPath(), collPath() + "x/", collPath() + "x\r\n.ics", collPath() + "../../x.ics", "https://evil.example/x.ics", strings.Repeat("a", 3000)} {
		if u, err := cal.urlOf(key); err == nil {
			t.Errorf("urlOf(%q) accepted: %v", key, u)
		}
	}
}

func TestContactsKindIsServedViaCardDAV(t *testing.T) {
	fx := davfixture.New(t)
	f := NewFactory(Deps{HTTP: fx.HTTPClient(), Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
		return Credentials{Username: "u", Password: "p"}, nil
	}})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindContacts, Endpoint: fx.CollectionURL(davfixture.KindContacts)})
	if err != nil {
		t.Fatalf("contacts kind should open via CardDAV: %v", err)
	}
	if ad == nil {
		t.Fatal("nil adapter")
	}
}

func TestOpenRejectsUnsafeEndpoints(t *testing.T) {
	for _, ep := range []string{"http://cal.example/dav/", "ftp://x/y/", "https://user:pw@cal.example/dav/", "https://cal.example/dav/?x=1", "https:///x", "provider://p/1", ""} {
		f := NewFactory(Deps{Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
			return Credentials{Username: "u", Password: "p"}, nil
		}})
		_, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindCalendar, Endpoint: ep})
		if err == nil {
			t.Errorf("endpoint %q accepted", ep)
		} else if strings.Contains(err.Error(), "cal.example") {
			t.Errorf("error echoes the endpoint: %v", err)
		}
	}
}

func TestListingWithShapeViolationsIsRejectedWholesale(t *testing.T) {
	for _, c := range []struct {
		name string
		rule func(f *davfixture.Faults)
		want synctypes.ErrorCode
	}{
		{"bad-href", func(f *davfixture.Faults) { f.BadHref() }, synctypes.ErrIncomplete},
		{"dup-href", func(f *davfixture.Faults) { f.DupHref() }, synctypes.ErrIncomplete},
		{"truncated", func(f *davfixture.Faults) { f.Truncate(40) }, synctypes.ErrIncomplete},
		{"oversize", func(f *davfixture.Faults) { f.Oversize(17 << 20) }, synctypes.ErrTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, kind := range []davfixture.CursorKind{davfixture.SyncToken, davfixture.None} {
				e := newEnv(t, davfixture.WithCursor(kind))
				e.seed("a.ics", ics("ua", "A"))
				e.seed("b.ics", ics("ub", "B"))
				c.rule(e.fx.Fault())
				d, err := e.ad.Changes(e.ctx, "", 50)
				mustCode(t, err, c.want)
				if len(d.Items) != 0 || len(d.Removed) != 0 {
					t.Fatalf("partial data leaked: %+v", d)
				}
			}
		})
	}
}

// 「合法 XML 但悄悄少了条目」无法在适配器内发现：全量列表只据此给出 FullComplete=true，
// 删除由引擎的「连续两次观测缺失 + 批量删除熔断」兜底；适配器自己绝不把缺失转成 Removed。
func TestDroppedItemsNeverBecomeRemoved(t *testing.T) {
	for _, kind := range []davfixture.CursorKind{davfixture.SyncToken, davfixture.CTag, davfixture.None} {
		e := newEnv(t, davfixture.WithCursor(kind))
		for i := range 4 {
			e.seed(newName(i), ics(newName(i), "S"))
		}
		items, _, d := e.readAll("", 50)
		if len(items) != 4 {
			t.Fatal(len(items))
		}
		e.fx.Fault().DropItems(2, davfixture.On("REPORT"), davfixture.Times(1))
		cursor := ""
		if kind == davfixture.None {
			cursor = d.NextCursor
		}
		d2, err := e.ad.Changes(e.ctx, cursor, 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(d2.Removed) != 0 {
			t.Fatalf("kind %v: dropped items became removals: %+v", kind, d2.Removed)
		}
	}
}

func TestRateLimitedCarriesRetryAfter(t *testing.T) {
	e := newEnv(t)
	e.fx.Fault().RetryAfter(7*time.Second, davfixture.Times(1))
	_, err := e.ad.Changes(e.ctx, "", 50)
	ae := mustCode(t, err, synctypes.ErrRateLimited)
	if ae.RetryAfter != 7*time.Second {
		t.Fatalf("RetryAfter %v", ae.RetryAfter)
	}
}

func TestServerErrorsMapToTemporary(t *testing.T) {
	e := newEnv(t)
	for _, st := range []int{500, 502, 503, 504} {
		r := e.fx.Fault().Status(st, davfixture.Times(1))
		_, err := e.ad.Changes(e.ctx, "", 50)
		mustCode(t, err, synctypes.ErrTemporary)
		if uncertain(err) {
			t.Fatalf("a failed read can never be uncertain (status %d)", st)
		}
		r.Remove()
	}
}
