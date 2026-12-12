package davadapter

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// cenv 是一个对夹具 CardDAV 集合的适配器会话。
type cenv struct {
	t   *testing.T
	ctx context.Context
	fx  *davfixture.Server
	ad  synctypes.SpokeAdapter
}

func newCardEnv(t *testing.T, opts ...davfixture.Option) *cenv {
	t.Helper()
	fx := davfixture.New(t, append([]davfixture.Option{davfixture.WithCredentials(testUser, testPass)}, opts...)...)
	f := NewFactory(Deps{
		HTTP: fx.HTTPClient(),
		Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
			return Credentials{Username: testUser, Password: testPass}, nil
		},
	})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{
		SourceID: 7, CollectionID: 9, Owner: synctypes.Owner{TenantID: 1, MailboxID: 1},
		Kind: synctypes.KindContacts, Endpoint: fx.CollectionURL(davfixture.KindContacts), Direction: "both",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return &cenv{t: t, ctx: t.Context(), fx: fx, ad: ad}
}

func abPath() string { return "/dav/addressbooks/alice/default/" }

func cardName(n int) string { return fmt.Sprintf("urmail-%016x.vcf", n) }

func vcf(uid, fn string, extra ...string) []byte {
	lines := make([]string, 0, 5+len(extra)+1)
	lines = append(lines, "BEGIN:VCARD", "VERSION:3.0", "UID:"+uid, "FN:"+fn, "N:"+fn+";;;;")
	lines = append(lines, extra...)
	lines = append(lines, "END:VCARD")
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func (e *cenv) seed(key string, raw []byte) {
	e.t.Helper()
	e.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: key, Raw: raw})
}

func (e *cenv) puts() []davfixture.RecordedRequest {
	var out []davfixture.RecordedRequest
	for _, r := range e.fx.Requests() {
		if r.Method == http.MethodPut {
			out = append(out, r)
		}
	}
	return out
}

func (e *cenv) item(key string) (davfixture.Item, bool) {
	return e.fx.Item(davfixture.KindContacts, key)
}

func (e *cenv) readAll(cursor string, limit int) (items []synctypes.RemoteItem, removed []string, last synctypes.Delta) {
	e.t.Helper()
	for range 50 {
		d, err := e.ad.Changes(e.ctx, cursor, limit)
		if err != nil {
			e.t.Fatalf("Changes(%q): %v", cursor, err)
		}
		if d.CursorReset {
			e.t.Fatalf("unexpected CursorReset at %q", cursor)
		}
		items = append(items, d.Items...)
		removed = append(removed, d.Removed...)
		last = d
		if !d.HasMore {
			return
		}
		cursor = d.NextCursor
	}
	e.t.Fatal("paging did not end")
	return
}

func TestFactoryDispatchesByKind(t *testing.T) {
	e := newCardEnv(t)
	if _, ok := e.ad.(*cardDAV); !ok {
		t.Fatalf("contacts link must get the CardDAV adapter, got %T", e.ad)
	}
	cal := newEnv(t)
	if _, ok := cal.ad.(*calDAV); !ok {
		t.Fatalf("calendar link must keep the CalDAV adapter, got %T", cal.ad)
	}
}

func TestCardDescribe(t *testing.T) {
	for name, tc := range map[string]struct {
		opt  davfixture.Option
		want string
	}{
		"sync-token": {davfixture.WithCursor(davfixture.SyncToken), "sync_token"},
		"ctag":       {davfixture.WithCursor(davfixture.CTag), "ctag"},
		"none":       {davfixture.WithCursor(davfixture.None), "none"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCardEnv(t, tc.opt)
			caps, err := e.ad.Describe(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if caps.CursorKind != tc.want || !caps.CanWrite || caps.VCardVersion != "3.0" || caps.Scheduling.Upstream != "none" ||
				caps.MaxItemBytes != maxItemBytes || caps.AccountHint == "" {
				t.Fatalf("%+v", caps)
			}
		})
	}
	t.Run("read-only collection", func(t *testing.T) {
		e := newCardEnv(t, davfixture.WithReadOnly(true))
		caps, err := e.ad.Describe(e.ctx)
		if err != nil || caps.CanWrite {
			t.Fatalf("%+v %v", caps, err)
		}
	})
	t.Run("bad credentials", func(t *testing.T) {
		fx := davfixture.New(t, davfixture.WithCredentials(testUser, testPass))
		ce := attachContacts(t, fx, testUser, "wrong")
		_, err := ce.ad.Describe(ce.ctx)
		mustCode(t, err, synctypes.ErrAuthFailed)
	})
}

func attachContacts(t *testing.T, fx *davfixture.Server, user, pass string) *cenv {
	f := NewFactory(Deps{HTTP: fx.HTTPClient(), Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
		return Credentials{Username: user, Password: pass}, nil
	}})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{Owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, Kind: synctypes.KindContacts, Endpoint: fx.CollectionURL(davfixture.KindContacts)})
	if err != nil {
		t.Fatal(err)
	}
	return &cenv{t: t, ctx: t.Context(), fx: fx, ad: ad}
}

// 三档游标：初始同步拿到全量，之后能发现新增 / 修改 / 删除。
func TestCardChangesAllCursorKinds(t *testing.T) {
	for name, cur := range map[string]davfixture.CursorKind{"sync-token": davfixture.SyncToken, "ctag": davfixture.CTag, "none": davfixture.None} {
		t.Run(name, func(t *testing.T) {
			e := newCardEnv(t, davfixture.WithCursor(cur))
			e.seed("a.vcf", vcf("ua", "Alice A"))
			e.seed("b.vcf", vcf("ub", "Bob B"))
			items, removed, d := e.readAll("", 1)
			if len(items) != 2 || len(removed) != 0 || !d.FullComplete && cur != davfixture.SyncToken {
				t.Fatalf("initial: items=%v removed=%v last=%+v", keysOf(items), removed, d)
			}
			for _, it := range items {
				if !strings.HasPrefix(it.Key, abPath()) || it.ETag == "" {
					t.Fatalf("item %+v", it)
				}
			}
			cursor := d.NextCursor
			if cur != davfixture.None && cursor == "" {
				t.Fatal("expected a cursor")
			}
			// 无变化。
			d2, err := e.ad.Changes(e.ctx, cursor, 10)
			if err != nil || len(d2.Items) != 0 && cur != davfixture.None || len(d2.Removed) != 0 {
				t.Fatalf("idle: %+v %v", d2, err)
			}
			e.fx.MutateAsOtherClient("a.vcf", func([]byte) []byte { return vcf("ua", "Alice Renamed") })
			e.fx.MutateAsOtherClient("c.vcf", func([]byte) []byte { return vcf("uc", "Carol C") })
			e.fx.DeleteAsOtherClient("b.vcf")
			items2, removed2, _ := e.readAll(cursor, 10)
			got := asSet(keysOf(items2))
			if !got[abPath()+"a.vcf"] || !got[abPath()+"c.vcf"] {
				t.Fatalf("incremental items: %v", keysOf(items2))
			}
			if cur == davfixture.SyncToken {
				if len(removed2) != 1 || removed2[0] != abPath()+"b.vcf" {
					t.Fatalf("removed = %v", removed2)
				}
			} else if len(removed2) != 0 {
				// 无 sync-token 时适配器绝不从「列表缺失」推导删除。
				t.Fatalf("removed must stay empty without sync-collection: %v", removed2)
			}
		})
	}
}

// 联系人分组名片与本地无法导入的名片被隔离为「无内容」；可导入的照常。
func TestCardFetchBlanksGroupsAndPassesEverythingElseVerbatim(t *testing.T) {
	e := newCardEnv(t)
	for _, s := range davfixture.MustCorpus("contacts") {
		e.seed(s.File, s.Raw)
	}
	items, _, _ := e.readAll("", 100)
	keys := make([]string, 0, len(items))
	for _, it := range items {
		keys = append(keys, it.Key)
	}
	got, err := e.ad.Fetch(e.ctx, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(keys) {
		t.Fatalf("fetched %d of %d", len(got), len(keys))
	}
	byFile := map[string]synctypes.RemoteItem{}
	for _, it := range got {
		byFile[strings.TrimPrefix(it.Key, abPath())] = it
	}
	for _, s := range davfixture.MustCorpus("contacts") {
		it, ok := byFile[s.File]
		if !ok {
			t.Fatalf("%s missing", s.File)
		}
		isGroup := s.File == "card-nextcloud-group.vcf" || s.File == "card-nextcloud-kind-group4.vcf"
		switch {
		case isGroup:
			if len(it.Content) != 0 {
				t.Errorf("%s: groups must not be imported (no content)", s.File)
			}
		default:
			// 其余（含本地无法解析的）逐字节交给引擎，由引擎登记隔离记录。
			if !bytes.Equal(it.Content, s.Raw) {
				t.Errorf("%s: content must be the exact upstream bytes\n got %q\nwant %q", s.File, it.Content, s.Raw)
			}
		}
		if it.ETag == "" {
			t.Errorf("%s has no etag", s.File)
		}
	}
	// 隔离不改写远端。
	for _, s := range davfixture.MustCorpus("contacts") {
		if fx, _ := e.item(s.File); !bytes.Equal(fx.Raw, s.Raw) {
			t.Fatalf("%s: remote bytes changed", s.File)
		}
	}
}

func TestCardUpsertCreateUpdateDeleteConditionalHeaders(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(0xabc)
	v1 := vcf("uid-1", "First")
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: v1, RequestID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Key != key || res.Status != "created" || res.ETag == "" || !bytes.Equal(res.Content, v1) {
		t.Fatalf("create: %+v", res)
	}
	ps := e.puts()
	if len(ps) != 1 || ps[0].IfNoneMatch != "*" || ps[0].IfMatch != "" || ps[0].Path != abPath()+key || !strings.HasPrefix(ps[0].ContentType, "text/vcard") {
		t.Fatalf("create request: %+v", ps)
	}
	v2 := vcf("uid-1", "Second")
	res2, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: v2})
	if err != nil || res2.Status != "updated" || res2.ETag == res.ETag || !bytes.Equal(res2.Content, v2) {
		t.Fatalf("update: %+v %v", res2, err)
	}
	if got := e.puts(); got[1].IfMatch != res.ETag || got[1].IfNoneMatch != "" {
		t.Fatalf("update request: %+v", got[1])
	}
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: vcf("uid-1", "Stale")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.item(key); !bytes.Equal(it.Raw, v2) {
		t.Fatal("stale write must not change the remote")
	}
	_, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: res.ETag})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	d, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: res2.ETag})
	if err != nil || d.Status != "deleted" {
		t.Fatalf("delete: %+v %v", d, err)
	}
	d, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: res2.ETag})
	if err != nil || d.Status != "already_deleted" {
		t.Fatalf("second delete: %+v %v", d, err)
	}
	if len(e.fx.Items(davfixture.KindContacts)) != 0 {
		t.Fatal("item still present")
	}
}

// 新建联系人的 key 是裸资源名；之后的列表里同一资源仍以该裸名出现（否则引擎会把它当成另一条而重复导入）。
func TestCardOwnNamesRoundTripAsBareKeys(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(0x1234)
	if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("u-own", "Own")}); err != nil {
		t.Fatal(err)
	}
	items, _, _ := e.readAll("", 10)
	if len(items) != 1 || items[0].Key != key {
		t.Fatalf("listing: %v", keysOf(items))
	}
	got, err := e.ad.Fetch(e.ctx, []string{key})
	if err != nil || len(got) != 1 || got[0].Key != key || !strings.Contains(string(got[0].Content), "FN:Own") {
		t.Fatalf("%+v %v", got, err)
	}
}

// 值里被转义的字面 "BEGIN:VCARD" 不是第二张名片：合法写入不能被本地闸误拒。
func TestCardValidVCardCountsOnlyLineStarts(t *testing.T) {
	ok := vcf("u", "Escaped\\nBEGIN:VCARD\\nFN:Evil", "NOTE:x\\nBEGIN:VCARD")
	if !validVCard(ok) {
		t.Fatalf("escaped text rejected:\n%s", ok)
	}
	if validVCard(append(vcf("a", "A"), vcf("b", "B")...)) {
		t.Fatal("two cards accepted")
	}
}

func TestCardCreateOverExistingIsConflict(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(1)
	e.seed(key, vcf("someone-else", "Theirs"))
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("mine", "Mine")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.item(key); !strings.Contains(string(it.Raw), "Theirs") {
		t.Fatal("create clobbered an existing resource")
	}
}

func TestCardReadbackIsTheBaselineWhenServerRewrites(t *testing.T) {
	e := newCardEnv(t, davfixture.WithNormalizeRewrite(true))
	key := cardName(2)
	content := vcf("uid-rw", "Rewritten")
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	it, _ := e.item(key)
	if bytes.Equal(it.Raw, content) {
		t.Fatal("fixture did not rewrite; test is vacuous")
	}
	if !bytes.Equal(res.Content, it.Raw) || res.ETag != it.ETag || res.ETag == "" {
		t.Fatalf("baseline must be the read-back:\n got %q\nwant %q", res.Content, it.Raw)
	}
	if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: vcf("uid-rw", "Edited")}); err != nil {
		t.Fatal(err)
	}
}

func TestCardLostResponseIsIdempotent(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			e := newCardEnv(t)
			key := cardName(3)
			e.fx.Fault().Timeout(applied, davfixture.On("PUT"), davfixture.Times(1))
			op := synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("uid-lost", "Created once"), RequestID: "req-1"}
			_, err := e.ad.Upsert(e.ctx, op)
			mustCode(t, err, synctypes.ErrTimeout)
			if !uncertain(err) {
				t.Fatal("a write whose response was lost must be Uncertain")
			}
			res, err := e.ad.Upsert(e.ctx, op)
			if err != nil || res.Status != "created" || res.ETag == "" {
				t.Fatalf("retry: %+v %v", res, err)
			}
			if n := len(e.fx.Items(davfixture.KindContacts)); n != 1 {
				t.Fatalf("%d cards after retry", n)
			}
		})
	}
}

func TestCardLostResponseOnUpdateAndDelete(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(4)
	first, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("uid-u", "v1")})
	if err != nil {
		t.Fatal(err)
	}
	e.fx.Fault().Timeout(true, davfixture.On("PUT"), davfixture.Times(1))
	op := synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: vcf("uid-u", "v2")}
	_, err = e.ad.Upsert(e.ctx, op)
	mustCode(t, err, synctypes.ErrTimeout)
	res, err := e.ad.Upsert(e.ctx, op)
	if err != nil || res.Status != "unchanged" || !strings.Contains(string(res.Content), "FN:v2") {
		t.Fatalf("%+v %v", res, err)
	}
	e.fx.Fault().Timeout(true, davfixture.On("DELETE"), davfixture.Times(1))
	_, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: res.ETag})
	mustCode(t, err, synctypes.ErrTimeout)
	if !uncertain(err) {
		t.Fatal("lost delete response must be Uncertain")
	}
	d, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: res.ETag})
	if err != nil || d.Status != "already_deleted" {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestCardConcurrentRemoteEditYields412(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(8)
	first, _ := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("uid-c", "base")})
	e.fx.OnRequest(func(r davfixture.RecordedRequest) {
		if r.Method == http.MethodPut {
			e.fx.MutateAsOtherClient(key, func([]byte) []byte { return vcf("uid-c", "theirs") })
		}
	})
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: vcf("uid-c", "mine")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.item(key); !strings.Contains(string(it.Raw), "theirs") {
		t.Fatal("the other client's edit was overwritten")
	}
}

func TestCardUpdateOfRemotelyDeletedIs412(t *testing.T) {
	e := newCardEnv(t)
	key := cardName(10)
	first, _ := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("uid-g", "x")})
	e.fx.DeleteAsOtherClient(key)
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: vcf("uid-g", "y")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if len(e.fx.Items(davfixture.KindContacts)) != 0 {
		t.Fatal("a deleted card must not be resurrected by an update")
	}
}

func TestCardWeakETagRetriesWithoutIfMatch(t *testing.T) {
	e := newCardEnv(t, davfixture.WithETag(davfixture.Weak), davfixture.WithStrictIfMatch(true))
	key := cardName(9)
	first, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: vcf("uid-w", "v1")})
	if err != nil || !strings.HasPrefix(first.ETag, "W/") {
		t.Fatalf("%+v %v", first, err)
	}
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: vcf("uid-w", "v2")})
	if err != nil || res.Status != "updated" {
		t.Fatalf("%+v %v", res, err)
	}
	e.fx.MutateAsOtherClient(key, func([]byte) []byte { return vcf("uid-w", "theirs") })
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: vcf("uid-w", "v3")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
}

func TestCardWriteErrorMappingAndLocalRefusals(t *testing.T) {
	t.Run("readonly-collection", func(t *testing.T) {
		e := newCardEnv(t, davfixture.WithReadOnly(true))
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(1), IfNoneMatch: true, Content: vcf("u", "x")})
		mustCode(t, err, synctypes.ErrWriteForbidden)
	})
	e := newCardEnv(t)
	bad := map[string][]byte{
		"empty":        nil,
		"not-a-card":   []byte("hello"),
		"two-cards":    append(vcf("a", "A"), vcf("b", "B")...),
		"nul":          []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:a\x00b\r\nEND:VCARD\r\n"),
		"ics-instead":  ics("u", "x"),
		"no-end-card":  []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:abcdefghijklmnop\r\n"),
		"junk-trailer": []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:abcdefg\r\nEND:VCARD\r\nEND:VCARDX"),
	}
	for name, content := range bad {
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(2), IfNoneMatch: true, Content: content})
		if c := code(err); c != synctypes.ErrRejected {
			t.Errorf("%s: want REJECTED, got %v", name, err)
		}
	}
	big := vcf("u-big", "Big", "NOTE:"+strings.Repeat("x", maxItemBytes))
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(3), IfNoneMatch: true, Content: big})
	mustCode(t, err, synctypes.ErrTooLarge)
	for _, k := range []string{"", "evil.vcf", "../x.vcf", "urmail-zz.vcf", "/other/path/x.vcf", abPath() + "sub/", "http://evil.example/x.vcf", "a\x00b"} {
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: k, IfNoneMatch: true, Content: vcf("u", "x")})
		if c := code(err); c != synctypes.ErrRejected {
			t.Errorf("key %q: want REJECTED, got %v", k, err)
		}
		_, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: k, IfMatch: `"x"`})
		if c := code(err); c != synctypes.ErrRejected {
			t.Errorf("delete key %q: want REJECTED, got %v", k, err)
		}
	}
	if len(e.puts()) != 0 {
		t.Fatalf("refused writes must not reach the network: %d PUTs", len(e.puts()))
	}
	// 通讯录无调度：不支持「抑制通知」。
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(4), IfNoneMatch: true, Content: vcf("u", "x"),
		Scheduling: &synctypes.SchedulingIntent{Notify: "suppress"}})
	mustCode(t, err, synctypes.ErrUnsupported)
}

// 所有读写在收到 3xx 时一律不跟随、不重放、不把凭据带去别处。
func TestCardRedirectsAreNeverFollowedAndCredentialsNeverLeave(t *testing.T) {
	type op struct {
		name, method string
		run          func(e *cenv) error
	}
	ops := []op{
		{"options", "OPTIONS", func(e *cenv) error { _, err := e.ad.Describe(e.ctx); return err }},
		{"propfind", "PROPFIND", func(e *cenv) error { _, err := e.ad.Changes(e.ctx, "ct1:x", 10); return err }},
		{"report-list", "REPORT", func(e *cenv) error { _, err := e.ad.Changes(e.ctx, "st1:x", 10); return err }},
		{"report-fetch", "REPORT", func(e *cenv) error { _, err := e.ad.Fetch(e.ctx, []string{abPath() + "a.vcf"}); return err }},
		{"put-create", "PUT", func(e *cenv) error {
			_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(1), IfNoneMatch: true, Content: vcf("u", "x")})
			return err
		}},
		{"put-update", "PUT", func(e *cenv) error {
			_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: abPath() + "a.vcf", IfMatch: `"x"`, Content: vcf("ua", "x")})
			return err
		}},
		{"delete", "DELETE", func(e *cenv) error {
			_, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: abPath() + "a.vcf", IfMatch: `"x"`})
			return err
		}},
	}
	for _, o := range ops {
		for _, cross := range []bool{true, false} {
			for _, status := range []int{301, 302, 307, 308} {
				t.Run(fmt.Sprintf("%s/cross=%v/%d", o.name, cross, status), func(t *testing.T) {
					e := newCardEnv(t, davfixture.WithCursor(davfixture.CTag))
					e.seed("a.vcf", vcf("ua", "A"))
					e.fx.Fault().Redirect(cross, davfixture.On(o.method), davfixture.RedirectStatus(status))
					e.fx.ResetRequests()
					err := o.run(e)
					ae := mustCode(t, err, synctypes.ErrRedirect)
					if ae.Uncertain {
						t.Fatal("a redirected write was not applied")
					}
					if hits := e.fx.RedirectSinkHits(); len(hits) != 0 {
						t.Fatalf("redirect was followed to the sink: %+v", hits)
					}
					n := 0
					for _, r := range e.fx.Requests() {
						if r.Method == o.method {
							n++
						}
						if strings.HasPrefix(r.Path, "/moved") {
							t.Fatalf("followed same-host redirect to %s", r.Path)
						}
					}
					if n != 1 {
						t.Fatalf("%s was sent %d times (replayed after redirect?)", o.method, n)
					}
				})
			}
		}
	}
}

func TestCardReadbackRedirectDoesNotFailAppliedWrite(t *testing.T) {
	e := newCardEnv(t)
	e.fx.Fault().Redirect(true, davfixture.On("GET"))
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: cardName(1), IfNoneMatch: true, Content: vcf("u", "x")})
	if err != nil || res.Status != "created" || res.Content != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if hits := e.fx.RedirectSinkHits(); len(hits) != 0 {
		t.Fatalf("followed: %+v", hits)
	}
}

// 凭据永远不会发往集合 host:port 之外：对一个会 307 到别处的服务器，别处一个 Authorization 都收不到。
func TestCardCredentialsNeverReachAnotherOrigin(t *testing.T) {
	var sinkSawAuth bool
	sink := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sinkSawAuth = true
		}
	}))
	t.Cleanup(sink.Close)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/x", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	f := NewFactory(Deps{HTTP: origin.Client(), Timeout: 2 * time.Second, Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
		return Credentials{Username: "u", Password: "p"}, nil
	}})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindContacts, Endpoint: origin.URL + "/dav/ab/"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ad.Upsert(t.Context(), synctypes.UpsertOp{Key: cardName(1), IfNoneMatch: true, Content: vcf("u", "x")})
	mustCode(t, err, synctypes.ErrRedirect)
	if sinkSawAuth {
		t.Fatal("credentials reached another origin")
	}
}

// 列表被截断 / 丢条目时，适配器不会产出任何 Removed（删除只来自 sync-collection 的 404 或引擎的 FullComplete 推导）。
func TestCardListingGapIsNeverADelete(t *testing.T) {
	e := newCardEnv(t, davfixture.WithCursor(davfixture.CTag))
	for i := range 5 {
		e.seed(fmt.Sprintf("c%d.vcf", i), vcf(fmt.Sprintf("u%d", i), fmt.Sprintf("C%d", i)))
	}
	_, _, d := e.readAll("", 100)
	e.fx.MutateAsOtherClient("c0.vcf", func([]byte) []byte { return vcf("u0", "C0 changed") }) // 让 ctag 变化
	e.fx.Fault().DropItems(2, davfixture.On("REPORT"))
	d2, err := e.ad.Changes(e.ctx, d.NextCursor, 100)
	if err == nil && (len(d2.Removed) != 0) {
		t.Fatalf("Removed from a listing gap: %+v", d2)
	}
}

func TestCardOptionalIntegrationHelperIsolation(t *testing.T) {
	// Fetch 返回的每个 key 都是请求过的 key；已不存在的条目不出现。
	e := newCardEnv(t)
	e.seed("a.vcf", vcf("ua", "A"))
	got, err := e.ad.Fetch(e.ctx, []string{abPath() + "a.vcf", abPath() + "ghost.vcf"})
	if err != nil || len(got) != 1 || got[0].Key != abPath()+"a.vcf" {
		t.Fatalf("%+v %v", got, err)
	}
}
