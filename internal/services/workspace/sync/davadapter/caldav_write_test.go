package davadapter

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func (e *env) puts() []davfixture.RecordedRequest {
	var out []davfixture.RecordedRequest
	for _, r := range e.fx.Requests() {
		if r.Method == http.MethodPut {
			out = append(out, r)
		}
	}
	return out
}

func TestUpsertCreateUpdateDeleteConditionalHeaders(t *testing.T) {
	e := newEnv(t)
	key := newName(0xabc)
	v1 := ics("uid-1", "First")

	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: v1, RequestID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Key != key || res.Status != "created" || res.ETag == "" || !bytes.Equal(res.Content, v1) {
		t.Fatalf("create: %+v", res)
	}
	if got := e.puts(); len(got) != 1 || got[0].IfNoneMatch != "*" || got[0].IfMatch != "" || got[0].Path != collPath()+key {
		t.Fatalf("create request: %+v", got)
	}

	v2 := ics("uid-1", "Second")
	res2, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: v2})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Status != "updated" || res2.ETag == res.ETag || !bytes.Equal(res2.Content, v2) {
		t.Fatalf("update: %+v", res2)
	}
	if got := e.puts(); got[1].IfMatch != res.ETag || got[1].IfNoneMatch != "" {
		t.Fatalf("update request: %+v", got[1])
	}

	// 陈旧的 If-Match → 412，远端内容保持不变。
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: ics("uid-1", "Stale")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.fx.Item(davfixture.KindCalendar, key); !bytes.Equal(it.Raw, v2) {
		t.Fatal("stale write must not change the remote")
	}

	// 删除：陈旧 etag → 412；正确 etag → deleted；再删 → already_deleted。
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
	if len(e.fx.Items(davfixture.KindCalendar)) != 0 {
		t.Fatal("item still present")
	}
}

func TestUpsertCreateOverExistingIsConflict(t *testing.T) {
	e := newEnv(t)
	key := newName(1)
	e.seed(key, ics("someone-else", "Theirs"))
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("mine", "Mine")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.fx.Item(davfixture.KindCalendar, key); !strings.Contains(string(it.Raw), "Theirs") {
		t.Fatal("create clobbered an existing resource")
	}
}

// 写后读回就是基线：服务器规范化改写（刷新 DTSTAMP、追加 X- 属性、不返回 ETag）不能被当作远端变更。
func TestUpsertReadbackIsTheBaselineWhenServerRewrites(t *testing.T) {
	e := newEnv(t, davfixture.WithNormalizeRewrite(true))
	key := newName(2)
	content := ics("uid-rw", "Rewritten")
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	it, _ := e.fx.Item(davfixture.KindCalendar, key)
	if bytes.Equal(it.Raw, content) {
		t.Fatal("fixture did not rewrite; test is vacuous")
	}
	if !bytes.Equal(res.Content, it.Raw) || res.ETag != it.ETag || res.ETag == "" {
		t.Fatalf("baseline must be the read-back, not what we sent:\n got %q\nwant %q", res.Content, it.Raw)
	}
	// 之后据此基线再更新（If-Match = 读回 etag）成功。
	if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: ics("uid-rw", "Edited")}); err != nil {
		t.Fatal(err)
	}
}

func TestLostResponseIsIdempotent(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(map[bool]string{true: "applied", false: "not-applied"}[applied], func(t *testing.T) {
			e := newEnv(t)
			key := newName(3)
			content := ics("uid-lost", "Created once")
			e.fx.Fault().Timeout(applied, davfixture.On("PUT"), davfixture.Times(1))
			op := synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: content, RequestID: "req-1"}
			_, err := e.ad.Upsert(e.ctx, op)
			mustCode(t, err, synctypes.ErrTimeout)
			if !uncertain(err) {
				t.Fatal("a write whose response was lost must be reported Uncertain")
			}
			// 同一 RequestID 重试：无论首次是否落地，最终都只有一份。
			res, err := e.ad.Upsert(e.ctx, op)
			if err != nil || res.Status != "created" || res.ETag == "" {
				t.Fatalf("retry: %+v %v", res, err)
			}
			if n := len(e.fx.Items(davfixture.KindCalendar)); n != 1 {
				t.Fatalf("%d resources after retry", n)
			}
		})
	}
}

func TestLostResponseOnUpdateIsRecognizedAsApplied(t *testing.T) {
	e := newEnv(t)
	key := newName(4)
	first, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("uid-u", "v1")})
	if err != nil {
		t.Fatal(err)
	}
	e.fx.Fault().Timeout(true, davfixture.On("PUT"), davfixture.Times(1))
	op := synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: ics("uid-u", "v2")}
	_, err = e.ad.Upsert(e.ctx, op)
	mustCode(t, err, synctypes.ErrTimeout)
	// 写入其实已生效；重试因 If-Match 陈旧得到 412，适配器读取后发现内容就是我们要写的 ⇒ 视为成功。
	res, err := e.ad.Upsert(e.ctx, op)
	if err != nil || res.Status != "unchanged" || !strings.Contains(string(res.Content), "SUMMARY:v2") {
		t.Fatalf("%+v %v", res, err)
	}
	if n := len(e.puts()); n != 3 {
		t.Fatalf("expected exactly 3 PUTs (create, lost update, replay), got %d", n)
	}
}

func TestLostResponseOnDeleteIsIdempotent(t *testing.T) {
	e := newEnv(t)
	key := newName(5)
	first, _ := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("uid-d", "x")})
	e.fx.Fault().Timeout(true, davfixture.On("DELETE"), davfixture.Times(1))
	_, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: first.ETag})
	mustCode(t, err, synctypes.ErrTimeout)
	if !uncertain(err) {
		t.Fatal("lost delete response must be Uncertain")
	}
	res, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key, IfMatch: first.ETag})
	if err != nil || res.Status != "already_deleted" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAppliedServerErrorIsUncertain(t *testing.T) {
	e := newEnv(t)
	e.fx.Fault().Status(500, davfixture.On("PUT"), davfixture.AfterApply(), davfixture.Times(1))
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(6), IfNoneMatch: true, Content: ics("u", "x")})
	mustCode(t, err, synctypes.ErrTemporary)
	if !uncertain(err) {
		t.Fatal("5xx on a write may have been applied")
	}
	// 503 通常表示未处理。
	e.fx.Fault().Status(503, davfixture.On("PUT"), davfixture.Times(1))
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(7), IfNoneMatch: true, Content: ics("u2", "x")})
	mustCode(t, err, synctypes.ErrTemporary)
	if uncertain(err) {
		t.Fatal("503 is not uncertain")
	}
}

// 另一客户端在「读之后、写之前」修改：If-Match 失败，适配器不覆盖，错误交还引擎走 412 解决流程。
func TestConcurrentRemoteEditYields412(t *testing.T) {
	e := newEnv(t)
	key := newName(8)
	first, _ := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("uid-c", "base")})
	e.fx.OnRequest(func(r davfixture.RecordedRequest) {
		if r.Method == http.MethodPut {
			e.fx.MutateAsOtherClient(key, func([]byte) []byte { return ics("uid-c", "theirs") })
		}
	})
	_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: ics("uid-c", "mine")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
	if it, _ := e.fx.Item(davfixture.KindCalendar, key); !strings.Contains(string(it.Raw), "theirs") {
		t.Fatal("the other client's edit was overwritten")
	}
}

// 弱 ETag：严格 If-Match（强比较）的服务器永远 412；etag 未变时适配器不带 If-Match 重试一次。
func TestWeakETagRetriesWithoutIfMatch(t *testing.T) {
	e := newEnv(t, davfixture.WithETag(davfixture.Weak), davfixture.WithStrictIfMatch(true))
	key := newName(9)
	first, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("uid-w", "v1")})
	if err != nil || !strings.HasPrefix(first.ETag, "W/") {
		t.Fatalf("%+v %v", first, err)
	}
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: first.ETag, Content: ics("uid-w", "v2")})
	if err != nil || res.Status != "updated" {
		t.Fatalf("%+v %v", res, err)
	}
	ps := e.puts()
	if len(ps) != 3 || ps[1].IfMatch != first.ETag || ps[2].IfMatch != "" {
		t.Fatalf("PUT sequence: %+v", ps)
	}
	// 另一客户端改过之后（etag 已变），弱 etag 也不会被无条件覆盖。
	e.fx.MutateAsOtherClient(key, func([]byte) []byte { return ics("uid-w", "theirs") })
	_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: ics("uid-w", "v3")})
	mustCode(t, err, synctypes.ErrPreconditionFailed)
}

func TestWriteErrorMapping(t *testing.T) {
	t.Run("readonly-collection", func(t *testing.T) {
		e := newEnv(t, davfixture.WithReadOnly(true))
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x")})
		mustCode(t, err, synctypes.ErrWriteForbidden)
		caps, _ := e.ad.Describe(e.ctx)
		if caps.CanWrite {
			t.Fatal("Describe must report the collection read-only")
		}
	})
	t.Run("readonly-item", func(t *testing.T) {
		e := newEnv(t)
		e.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "ro.ics", Raw: ics("uro", "RO"), ReadOnly: true})
		items, _, _ := e.readAll("", 10)
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: items[0].Key, IfMatch: items[0].ETag, Content: ics("uro", "changed")})
		mustCode(t, err, synctypes.ErrWriteForbidden)
		_, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: items[0].Key, IfMatch: items[0].ETag})
		mustCode(t, err, synctypes.ErrWriteForbidden)
	})
	t.Run("too-large", func(t *testing.T) {
		e := newEnv(t, davfixture.WithMaxResourceSize(300))
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", strings.Repeat("x", 400))})
		mustCode(t, err, synctypes.ErrTooLarge)
		over := ics("u", "x", "X-PAD:"+strings.Repeat("p", maxItemBytes))
		_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(2), IfNoneMatch: true, Content: over})
		mustCode(t, err, synctypes.ErrTooLarge)
		if len(e.puts()) != 1 {
			t.Fatal("an over-limit item must be refused locally without a request")
		}
	})
	t.Run("quota", func(t *testing.T) {
		e := newEnv(t, davfixture.WithQuota(1))
		if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u1", "x")}); err != nil {
			t.Fatal(err)
		}
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(2), IfNoneMatch: true, Content: ics("u2", "x")})
		mustCode(t, err, synctypes.ErrRejected)
	})
	t.Run("uid-conflict-and-invalid-data", func(t *testing.T) {
		e := newEnv(t, davfixture.WithStrictValidation(true))
		if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("same", "x")}); err != nil {
			t.Fatal(err)
		}
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(2), IfNoneMatch: true, Content: ics("same", "y")})
		mustCode(t, err, synctypes.ErrRejected)
		junk := []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:j\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
		_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(3), IfNoneMatch: true, Content: junk})
		mustCode(t, err, synctypes.ErrRejected)
	})
	t.Run("rate-limited", func(t *testing.T) {
		e := newEnv(t)
		e.fx.Fault().RetryAfter(9*time.Second, davfixture.On("PUT"), davfixture.Times(1))
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x")})
		ae := mustCode(t, err, synctypes.ErrRateLimited)
		if ae.RetryAfter != 9*time.Second || ae.Uncertain {
			t.Fatalf("%+v", ae)
		}
	})
}

func TestUpsertRefusesGarbageLocally(t *testing.T) {
	e := newEnv(t)
	for name, content := range map[string][]byte{
		"empty": nil, "text": []byte("hello world, this is not an iCalendar object at all"),
		"nul":     append([]byte("BEGIN:VCALENDAR\r\n"), append([]byte{0}, []byte("END:VCALENDAR\r\n")...)...),
		"no-end":  []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:x\r\nEND:VEVENT\r\n"),
		"vcard":   []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:x\r\nN:x;;;;\r\nEND:VCARD\r\n"),
		"toolong": bytes.Repeat([]byte("a"), maxItemBytes+1),
	} {
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: content})
		if c := code(err); c != synctypes.ErrRejected && c != synctypes.ErrTooLarge {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, key := range []string{"evil.ics", "../x.ics", ""} {
		_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: ics("u", "x")})
		mustCode(t, err, synctypes.ErrRejected)
		_, err = e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: key})
		mustCode(t, err, synctypes.ErrRejected)
	}
	if _, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x"),
		Scheduling: &synctypes.SchedulingIntent{Notify: "suppress"}}); code(err) != synctypes.ErrUnsupported {
		t.Fatalf("direct DAV cannot suppress notifications: %v", err)
	}
	if len(e.puts()) != 0 {
		t.Fatalf("no request may be sent for locally refused writes, got %d", len(e.puts()))
	}
}

// 读回里的 SCHEDULE-STATUS 折成「地址哈希 → 状态码」，与租户盐一致；不同调度模式下的证据不同。
func TestScheduleResultsFromReadback(t *testing.T) {
	meeting := func(uid string) []byte {
		return ics(uid, "Sync", "ORGANIZER;CN=Alice:mailto:alice@fixture.example", "SEQUENCE:0",
			"ATTENDEE;PARTSTAT=ACCEPTED:mailto:alice@fixture.example", "ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:"+bobAddr)
	}
	for _, c := range []struct {
		name string
		mode davfixture.SchedMode
		want string // 空 = 没有证据
	}{
		{"auto", davfixture.SchedAuto, "1.1"},
		{"liar", davfixture.SchedLiar, "1.1"},
		{"silent", davfixture.SchedSilent, ""},
		{"none", davfixture.SchedNone, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, davfixture.WithScheduling(c.mode))
			res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: meeting("uid-" + c.name)})
			if err != nil {
				t.Fatal(err)
			}
			h := syncpatch.HashAddress(testSalt, bobAddr)
			if c.want == "" {
				if len(res.ScheduleResults) != 0 {
					t.Fatalf("unexpected evidence: %+v", res.ScheduleResults)
				}
				return
			}
			if len(res.ScheduleResults) != 1 || res.ScheduleResults[0].AddressHash != h || res.ScheduleResults[0].Status != c.want {
				t.Fatalf("%+v", res.ScheduleResults)
			}
			// 与 davfixture 以及 sched 租户盐的哈希定义一致。
			if davfixture.AddressHash(testSalt, bobAddr) != h {
				t.Fatal("hash definition drifted from the fixture")
			}
			for _, r := range res.ScheduleResults {
				if bytes.Contains(res.Content, r.AddressHash[:]) {
					t.Fatal("hash leaked into content")
				}
			}
		})
	}
}

func TestScheduleResultsAreTenantSalted(t *testing.T) {
	e := newEnv(t, davfixture.WithScheduling(davfixture.SchedAuto))
	e.cal.salt = func(tenant int64) []byte { return []byte{byte(tenant), 'x'} }
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("uid-s", "S",
		"ORGANIZER:mailto:alice@fixture.example", "ATTENDEE:mailto:"+bobAddr)})
	if err != nil || len(res.ScheduleResults) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if res.ScheduleResults[0].AddressHash != syncpatch.HashAddress([]byte{1, 'x'}, bobAddr) {
		t.Fatal("results must be hashed with the link owner's tenant salt")
	}
}
