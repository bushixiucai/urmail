package davfixture

import (
	"encoding/xml"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var etagRe = regexp.MustCompile(`<d:getetag>([^<]*)</d:getetag>`)

func etagsIn(body string) []string {
	matches := etagRe.FindAllStringSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, strings.ReplaceAll(m[1], "&#34;", `"`))
	}
	return out
}

func TestOptionsAdvertisesCapabilities(t *testing.T) {
	cases := []struct {
		mode      SchedMode
		autoSched bool
	}{{SchedNone, false}, {SchedAuto, true}, {SchedLiar, false}, {SchedSilent, true}}
	for _, tc := range cases {
		t.Run(tc.mode.String(), func(t *testing.T) {
			fx := New(t, WithScheduling(tc.mode))
			r := do(t, fx, "OPTIONS", calCollPath, nil, "")
			dav := r.header.Get("DAV")
			if !strings.Contains(dav, "calendar-access") {
				t.Fatalf("DAV header %q lacks calendar-access", dav)
			}
			if got := strings.Contains(dav, "calendar-auto-schedule"); got != tc.autoSched {
				t.Fatalf("DAV %q: calendar-auto-schedule=%v want %v", dav, got, tc.autoSched)
			}
			r = do(t, fx, "OPTIONS", abCollPath, nil, "")
			if !strings.Contains(r.header.Get("DAV"), "addressbook") {
				t.Fatalf("contacts DAV header %q", r.header.Get("DAV"))
			}
		})
	}
}

func TestPropfindPrincipalAndCollection(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto), WithSelf("Alice@Fixture.example", "mailto:alias@fixture.example"))
	body := `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop>
		<c:calendar-user-address-set/><c:schedule-outbox-URL/><c:schedule-inbox-URL/><d:current-user-principal/><c:calendar-home-set/><d:bogus/></d:prop></d:propfind>`
	r := do(t, fx, "PROPFIND", principalPath, map[string]string{"Depth": "0"}, body)
	if r.code != 207 {
		t.Fatalf("status %d", r.code)
	}
	for _, want := range []string{"mailto:alice@fixture.example", "mailto:alias@fixture.example", "outbox/", "inbox/", "404 Not Found"} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("principal response lacks %q:\n%s", want, r.body)
		}
	}
	// 不声明调度的模式不暴露 outbox，但仍暴露 address-set。
	fx2 := New(t, WithScheduling(SchedNone))
	r = do(t, fx2, "PROPFIND", principalPath, map[string]string{"Depth": "0"}, body)
	if strings.Contains(r.body, "outbox/") || !strings.Contains(r.body, "mailto:alice@fixture.example") {
		t.Fatalf("none-mode principal:\n%s", r.body)
	}

	coll := `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop>
		<d:current-user-privilege-set/><cs:getctag/><d:sync-token/><d:supported-report-set/><c:supported-calendar-component-set/><c:max-resource-size/><d:resourcetype/></d:prop></d:propfind>`
	r = do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "0"}, coll)
	for _, want := range []string{"write-content", "<d:bind/>", "<d:unbind/>", "cs:getctag", "sync-token", "sync-collection", "calendar-multiget", `name="VEVENT"`, "<c:calendar/>"} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("collection response lacks %q:\n%s", want, r.body)
		}
	}
}

func TestPropfindDepth1ListsEtagsWithoutBody(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")}, Item{Key: "b.ics", Raw: ics("b", "B")})
	r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"},
		`<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><d:getcontenttype/></d:prop></d:propfind>`)
	if r.code != 207 || strings.Contains(r.body, "BEGIN:VCALENDAR") {
		t.Fatalf("depth-1 listing: %d body has data=%v", r.code, strings.Contains(r.body, "BEGIN:VCALENDAR"))
	}
	if n := strings.Count(r.body, "<d:response>"); n != 3 { // 集合自身 + 2 个条目
		t.Fatalf("responses=%d\n%s", n, r.body)
	}
	if len(etagsIn(r.body)) != 2 {
		t.Fatalf("etags: %v", etagsIn(r.body))
	}
	if !strings.Contains(r.body, "/dav/calendars/alice/default/a.ics") {
		t.Fatalf("missing href: %s", r.body)
	}
}

func TestReportQueryMultigetAndData(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "Alpha & <Beta>")}, Item{Key: "b.ics", Raw: ics("b", "B")})
	r := do(t, fx, "REPORT", calCollPath, map[string]string{"Depth": "1"}, reportQueryCal)
	if r.code != 207 || !strings.Contains(r.body, "Alpha &amp; &lt;Beta&gt;") || strings.Count(r.body, "<c:calendar-data>") != 2 {
		t.Fatalf("calendar-query: %d\n%s", r.code, r.body)
	}
	mg := `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:calendar-data/></d:prop>
		<d:href>` + calCollPath + `b.ics</d:href><d:href>` + calCollPath + `missing.ics</d:href></c:calendar-multiget>`
	r = do(t, fx, "REPORT", calCollPath, nil, mg)
	if !strings.Contains(r.body, "SUMMARY:B") || !strings.Contains(r.body, "404 Not Found") || strings.Contains(r.body, "SUMMARY:Alpha") {
		t.Fatalf("multiget:\n%s", r.body)
	}
	fx.Seed(KindContacts, Item{Key: "c.vcf", Raw: vcf("c", "Carol")})
	q := `<c:addressbook-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:prop><d:getetag/><c:address-data/></d:prop></c:addressbook-query>`
	r = do(t, fx, "REPORT", abCollPath, map[string]string{"Depth": "1"}, q)
	if !strings.Contains(r.body, "FN:Carol") || !strings.Contains(r.body, "<card:address-data>") {
		t.Fatalf("addressbook-query:\n%s", r.body)
	}
	mg = `<c:addressbook-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:prop><d:getetag/><c:address-data/></d:prop>
		<d:href>` + abCollPath + `c.vcf</d:href></c:addressbook-multiget>`
	if r = do(t, fx, "REPORT", abCollPath, nil, mg); !strings.Contains(r.body, "FN:Carol") {
		t.Fatalf("addressbook-multiget:\n%s", r.body)
	}
	// 种类不匹配的 REPORT → 403 supported-report。
	if r = do(t, fx, "REPORT", abCollPath, nil, reportQueryCal); r.code != 403 {
		t.Fatalf("mismatched report: %d", r.code)
	}
}

func TestPutPreconditionsAndEtags(t *testing.T) {
	fx := New(t)
	p := calCollPath + "e1.ics"
	r := do(t, fx, "PUT", p, map[string]string{"If-None-Match": "*"}, string(ics("e1", "one")))
	if r.code != 201 || r.header.Get("ETag") == "" {
		t.Fatalf("create: %d etag=%q", r.code, r.header.Get("ETag"))
	}
	etag1 := r.header.Get("ETag")
	if r = do(t, fx, "PUT", p, map[string]string{"If-None-Match": "*"}, string(ics("e1", "again"))); r.code != 412 {
		t.Fatalf("duplicate create: %d", r.code)
	}
	if r = do(t, fx, "PUT", p, map[string]string{"If-Match": `"nope"`}, string(ics("e1", "two"))); r.code != 412 {
		t.Fatalf("stale if-match: %d", r.code)
	}
	if r = do(t, fx, "PUT", p, map[string]string{"If-Match": etag1}, string(ics("e1", "two"))); r.code != 204 || r.header.Get("ETag") == etag1 {
		t.Fatalf("update: %d etag=%q", r.code, r.header.Get("ETag"))
	}
	if r = do(t, fx, "PUT", calCollPath+"missing.ics", map[string]string{"If-Match": "*"}, string(ics("m", "x"))); r.code != 412 {
		t.Fatalf("if-match on missing: %d", r.code)
	}
	// 相同内容再次 PUT：不变、ETag 不变。
	cur, _ := fx.Item(KindCalendar, "e1.ics")
	if r = do(t, fx, "PUT", p, nil, string(cur.Raw)); r.code != 204 || r.header.Get("ETag") != cur.ETag {
		t.Fatalf("idempotent put: %d etag=%q want %q", r.code, r.header.Get("ETag"), cur.ETag)
	}
	// 无效数据、UID 冲突。
	if r = do(t, fx, "PUT", calCollPath+"bad.ics", nil, "garbage"); r.code != 403 || !strings.Contains(r.body, "valid-calendar-data") {
		t.Fatalf("invalid data: %d %s", r.code, r.body)
	}
	if r = do(t, fx, "PUT", calCollPath+"dup.ics", nil, string(ics("e1", "same uid"))); r.code != 403 || !strings.Contains(r.body, "no-uid-conflict") {
		t.Fatalf("uid conflict: %d %s", r.code, r.body)
	}
	if r = do(t, fx, "PUT", abCollPath+"bad.vcf", nil, "garbage"); r.code != 403 || !strings.Contains(r.body, "valid-address-data") {
		t.Fatalf("invalid vcard: %d %s", r.code, r.body)
	}
	// 删除前置条件。
	if r = do(t, fx, "DELETE", p, map[string]string{"If-Match": `"stale"`}, ""); r.code != 412 {
		t.Fatalf("delete stale: %d", r.code)
	}
	if r = do(t, fx, "DELETE", p, map[string]string{"If-Match": cur.ETag}, ""); r.code != 204 {
		t.Fatalf("delete: %d", r.code)
	}
	if r = do(t, fx, "DELETE", p, nil, ""); r.code != 404 {
		t.Fatalf("delete missing: %d", r.code)
	}
	if r = do(t, fx, "GET", p, nil, ""); r.code != 404 {
		t.Fatalf("get deleted: %d", r.code)
	}
}

func TestGetServesStoredBody(t *testing.T) {
	fx := New(t)
	raw := ics("g", "get me")
	fx.Seed(KindCalendar, Item{Key: "g.ics", Raw: raw})
	r := do(t, fx, "GET", calCollPath+"g.ics", nil, "")
	if r.code != 200 || r.body != string(raw) || r.header.Get("ETag") == "" || !strings.HasPrefix(r.header.Get("Content-Type"), "text/calendar") {
		t.Fatalf("get: %d %q", r.code, r.header)
	}
}

func TestWeakAndChurningEtags(t *testing.T) {
	t.Run("weak", func(t *testing.T) {
		fx := New(t, WithETag(Weak))
		r := do(t, fx, "PUT", calCollPath+"w.ics", nil, string(ics("w", "weak")))
		if !strings.HasPrefix(r.header.Get("ETag"), `W/"`) {
			t.Fatalf("etag %q not weak", r.header.Get("ETag"))
		}
		item, _ := fx.Item(KindCalendar, "w.ics")
		if r = do(t, fx, "PUT", calCollPath+"w.ics", map[string]string{"If-Match": item.ETag}, string(ics("w", "weak2"))); r.code != 204 {
			t.Fatalf("lenient if-match with weak etag: %d", r.code)
		}
		fx2 := New(t, WithETag(Weak), WithStrictIfMatch(true))
		do(t, fx2, "PUT", calCollPath+"w.ics", nil, string(ics("w", "weak")))
		it2, _ := fx2.Item(KindCalendar, "w.ics")
		if r = do(t, fx2, "PUT", calCollPath+"w.ics", map[string]string{"If-Match": it2.ETag}, string(ics("w", "weak2"))); r.code != 412 {
			t.Fatalf("strict if-match must reject weak etag: %d", r.code)
		}
	})
	t.Run("churning", func(t *testing.T) {
		fx := New(t, WithETag(Churning))
		fx.Seed(KindCalendar, Item{Key: "c.ics", Raw: ics("c", "churn")})
		q := `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`
		first := etagsIn(do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, q).body)
		second := etagsIn(do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, q).body)
		if len(first) != 1 || len(second) != 1 || first[0] == second[0] {
			t.Fatalf("churning etags did not change: %v %v", first, second)
		}
		// 任一已发出的当前内容版本 ETag 仍可用于 If-Match。
		if r := do(t, fx, "PUT", calCollPath+"c.ics", map[string]string{"If-Match": first[0]}, string(ics("c", "changed"))); r.code != 204 {
			t.Fatalf("if-match with earlier churned etag: %d", r.code)
		}
		// 内容变更后旧 ETag 失效。
		if r := do(t, fx, "PUT", calCollPath+"c.ics", map[string]string{"If-Match": first[0]}, string(ics("c", "again"))); r.code != 412 {
			t.Fatalf("stale churned etag accepted: %d", r.code)
		}
	})
}

func TestCursorTiers(t *testing.T) {
	sync := `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><d:sync-token/><cs:getctag/><d:supported-report-set/></d:prop></d:propfind>`
	t.Run("sync-token", func(t *testing.T) {
		fx := New(t, WithCursor(SyncToken))
		fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")}, Item{Key: "b.ics", Raw: ics("b", "B")})
		r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "0"}, sync)
		if !strings.Contains(r.body, "urn:urmail-fixture:sync:") || !strings.Contains(r.body, "getctag") {
			t.Fatalf("props:\n%s", r.body)
		}
		// 初始同步：全部条目；增量：仅变化 + 删除。
		r = do(t, fx, "REPORT", calCollPath, nil, syncReport("", 0))
		if r.code != 207 || strings.Count(r.body, "<d:getetag>") != 2 {
			t.Fatalf("initial: %d\n%s", r.code, r.body)
		}
		token := regexp.MustCompile(`<d:sync-token>([^<]+)</d:sync-token>`).FindStringSubmatch(r.body)[1]
		do(t, fx, "PUT", calCollPath+"c.ics", nil, string(ics("c", "C")))
		fx.DeleteAsOtherClient("a.ics")
		fx.MutateAsOtherClient("b.ics", func(raw []byte) []byte { return ics("b", "B2") })
		r = do(t, fx, "REPORT", calCollPath, nil, syncReport(token, 0))
		if strings.Count(r.body, "<d:getetag>") != 2 || !strings.Contains(r.body, "a.ics") || !strings.Contains(r.body, "404 Not Found") ||
			!strings.Contains(r.body, "c.ics") || !strings.Contains(r.body, "b.ics") {
			t.Fatalf("incremental:\n%s", r.body)
		}
		// 无变化：空增量，token 不变。
		token2 := regexp.MustCompile(`<d:sync-token>([^<]+)</d:sync-token>`).FindStringSubmatch(r.body)[1]
		r = do(t, fx, "REPORT", calCollPath, nil, syncReport(token2, 0))
		if strings.Contains(r.body, "<d:response>") {
			t.Fatalf("expected empty delta:\n%s", r.body)
		}
		// 非法 token → 403 valid-sync-token。
		r = do(t, fx, "REPORT", calCollPath, nil, syncReport("urn:bogus", 0))
		if r.code != 403 || !strings.Contains(r.body, "valid-sync-token") {
			t.Fatalf("bogus token: %d %s", r.code, r.body)
		}
	})
	t.Run("sync-token limit truncation", func(t *testing.T) {
		fx := New(t)
		for i := 0; i < 5; i++ {
			fx.Seed(KindCalendar, Item{Key: "i" + itoa(i) + ".ics", Raw: ics("u"+itoa(i), "s")})
		}
		r := do(t, fx, "REPORT", calCollPath, nil, syncReport("", 2))
		if strings.Count(r.body, "<d:getetag>") != 2 || !strings.Contains(r.body, "507 Insufficient Storage") {
			t.Fatalf("truncated report:\n%s", r.body)
		}
		token := regexp.MustCompile(`<d:sync-token>([^<]+)</d:sync-token>`).FindStringSubmatch(r.body)[1]
		seen := 2
		for i := 0; i < 5 && strings.Contains(r.body, "507"); i++ {
			r = do(t, fx, "REPORT", calCollPath, nil, syncReport(token, 2))
			seen += strings.Count(r.body, "<d:getetag>")
			token = regexp.MustCompile(`<d:sync-token>([^<]+)</d:sync-token>`).FindStringSubmatch(r.body)[1]
		}
		if seen != 5 {
			t.Fatalf("paged through %d of 5 items", seen)
		}
	})
	t.Run("ctag", func(t *testing.T) {
		fx := New(t, WithCursor(CTag))
		r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "0"}, sync)
		if strings.Contains(r.body, "urn:urmail-fixture:sync:") || strings.Contains(r.body, "<d:sync-collection/>") || !strings.Contains(r.body, "ctag-") {
			t.Fatalf("ctag-only props:\n%s", r.body)
		}
		before := fx.CTag(KindCalendar)
		do(t, fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A")))
		if fx.CTag(KindCalendar) == before {
			t.Fatal("ctag did not change after PUT")
		}
		if r = do(t, fx, "REPORT", calCollPath, nil, syncReport("", 0)); r.code != 403 || !strings.Contains(r.body, "supported-report") {
			t.Fatalf("sync-collection on ctag server: %d", r.code)
		}
	})
	t.Run("none", func(t *testing.T) {
		fx := New(t, WithCursor(None))
		r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "0"}, sync)
		if strings.Contains(r.body, "ctag-") || strings.Contains(r.body, "urn:urmail-fixture") {
			t.Fatalf("none-tier exposes a cursor:\n%s", r.body)
		}
	})
}

func TestReadOnlyCollectionAndItems(t *testing.T) {
	fx := New(t, WithReadOnly(true))
	fx.Seed(KindCalendar, Item{Key: "r.ics", Raw: ics("r", "ro")})
	if r := do(t, fx, "PUT", calCollPath+"n.ics", nil, string(ics("n", "x"))); r.code != 403 || !strings.Contains(r.body, "need-privileges") {
		t.Fatalf("put to read-only collection: %d %s", r.code, r.body)
	}
	if r := do(t, fx, "DELETE", calCollPath+"r.ics", nil, ""); r.code != 403 {
		t.Fatalf("delete from read-only collection: %d", r.code)
	}
	r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "0"}, `<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-privilege-set/></d:prop></d:propfind>`)
	if strings.Contains(r.body, "write-content") || strings.Contains(r.body, "<d:bind/>") || !strings.Contains(r.body, "<d:read/>") {
		t.Fatalf("read-only privilege set:\n%s", r.body)
	}

	fx2 := New(t, WithReadOnly(false, "locked.ics"))
	fx2.Seed(KindCalendar, Item{Key: "locked.ics", Raw: ics("l", "locked")}, Item{Key: "open.ics", Raw: ics("o", "open")}, Item{Key: "seeded-ro.ics", Raw: ics("s", "ro"), ReadOnly: true})
	for _, k := range []string{"locked.ics", "seeded-ro.ics"} {
		if r := do(t, fx2, "PUT", calCollPath+k, nil, string(ics("x"+k, "x"))); r.code != 403 {
			t.Fatalf("PUT %s: %d", k, r.code)
		}
		if r := do(t, fx2, "DELETE", calCollPath+k, nil, ""); r.code != 403 {
			t.Fatalf("DELETE %s: %d", k, r.code)
		}
	}
	if r := do(t, fx2, "PUT", calCollPath+"open.ics", nil, string(ics("o", "open2"))); r.code != 204 {
		t.Fatalf("PUT open.ics: %d", r.code)
	}
	r = do(t, fx2, "PROPFIND", calCollPath+"locked.ics", map[string]string{"Depth": "0"}, `<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-privilege-set/></d:prop></d:propfind>`)
	if strings.Contains(r.body, "write-content") {
		t.Fatalf("item privilege set should be read-only:\n%s", r.body)
	}
}

func TestQuotaSizeAndAuth(t *testing.T) {
	fx := New(t, WithQuota(1), WithMaxResourceSize(400), WithCredentials("alice", "secret"))
	req := func(method, path, body string, user, pass string) dresp {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, fx.URL()+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			r.SetBasicAuth(user, pass)
		}
		resp, err := noRedirectClient(fx).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b := new(strings.Builder)
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return dresp{code: resp.StatusCode, header: resp.Header, body: b.String()}
	}
	if r := req("PUT", calCollPath+"a.ics", string(ics("a", "A")), "", ""); r.code != 401 || r.header.Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated: %d", r.code)
	}
	if r := req("PUT", calCollPath+"a.ics", string(ics("a", "A")), "alice", "wrong"); r.code != 401 {
		t.Fatalf("wrong password: %d", r.code)
	}
	if r := req("PUT", calCollPath+"a.ics", string(ics("a", "A")), "alice", "secret"); r.code != 201 {
		t.Fatalf("authenticated put: %d", r.code)
	}
	if r := req("PUT", calCollPath+"b.ics", string(ics("b", "B")), "alice", "secret"); r.code != 507 {
		t.Fatalf("quota: %d", r.code)
	}
	if r := req("PUT", calCollPath+"a.ics", string(ics("a", strings.Repeat("x", 600))), "alice", "secret"); r.code != 403 || !strings.Contains(r.body, "max-resource-size") {
		t.Fatalf("max-resource-size: %d %s", r.code, r.body)
	}
	for _, rq := range fx.Requests() {
		if rq.User != "" && rq.User != "alice" {
			t.Fatalf("recorded user %q", rq.User)
		}
	}
}

func TestNormalizeRewriteAndSequenceRewrite(t *testing.T) {
	fx := New(t, WithNormalizeRewrite(true))
	body := string(ics("n", "rewrite me", "SEQUENCE:0"))
	r := do(t, fx, "PUT", calCollPath+"n.ics", nil, body)
	if r.code != 201 || r.header.Get("ETag") != "" {
		t.Fatalf("rewritten PUT must not return ETag: %d %q", r.code, r.header.Get("ETag"))
	}
	stored, _ := fx.Item(KindCalendar, "n.ics")
	if !strings.Contains(string(stored.Raw), "X-FIXTURE-REWRITE:1") || !strings.Contains(string(stored.Raw), "LAST-MODIFIED:") ||
		strings.Contains(string(stored.Raw), "DTSTAMP:20261201T100000Z") {
		t.Fatalf("not rewritten:\n%s", stored.Raw)
	}
	// 读回的内容再 PUT：规范化后无变化 → 不产生新版本。
	r = do(t, fx, "PUT", calCollPath+"n.ics", nil, string(stored.Raw))
	again, _ := fx.Item(KindCalendar, "n.ics")
	if r.code != 204 || again.ETag != stored.ETag {
		t.Fatalf("re-PUT of read-back content bumped version: %d %q vs %q", r.code, again.ETag, stored.ETag)
	}
	// 真实变更：生成新版本。
	do(t, fx, "PUT", calCollPath+"n.ics", nil, string(ics("n", "changed", "SEQUENCE:0")))
	if third, _ := fx.Item(KindCalendar, "n.ics"); third.ETag == stored.ETag || !strings.Contains(string(third.Raw), "SUMMARY:changed") {
		t.Fatalf("real change not applied")
	}
	// vCard 规范化。
	do(t, fx, "PUT", abCollPath+"c.vcf", nil, string(vcf("c", "Carol")))
	if c, _ := fx.Item(KindContacts, "c.vcf"); !strings.Contains(string(c.Raw), "REV:") || !strings.Contains(string(c.Raw), "X-FIXTURE-REWRITE:") {
		t.Fatalf("vcard not rewritten:\n%s", c.Raw)
	}
}

func TestRecordedRequests(t *testing.T) {
	fx := New(t, WithRecordBodies(true))
	do(t, fx, "PUT", calCollPath+"a.ics", map[string]string{"If-None-Match": "*", "Schedule-Reply": "F", "Content-Type": "text/calendar"}, string(ics("a", "A")))
	do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`)
	do(t, fx, "REPORT", calCollPath, nil, reportQueryCal)
	reqs := fx.Requests()
	if len(reqs) != 3 {
		t.Fatalf("recorded %d requests", len(reqs))
	}
	put := reqs[0]
	if put.Method != http.MethodPut || put.IfNoneMatch != "*" || put.ScheduleReply != "F" || put.Key != "a.ics" || put.Kind != KindCalendar ||
		put.Status != 201 || put.BodyLen == 0 || len(put.BodyDigest) != 64 || len(put.Body) != put.BodyLen {
		t.Fatalf("PUT record: %+v", put)
	}
	if reqs[1].Depth != "1" || reqs[2].Report != "calendar-query" {
		t.Fatalf("records: %+v %+v", reqs[1], reqs[2])
	}
	fx.ResetRequests()
	if len(fx.Requests()) != 0 {
		t.Fatal("ResetRequests")
	}
}

func TestMutateAsOtherClientChangesVersions(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "m.ics", Raw: ics("m", "orig")})
	before, _ := fx.Item(KindCalendar, "m.ics")
	ctag, tok := fx.CTag(KindCalendar), fx.SyncToken(KindCalendar)
	fx.MutateAsOtherClient("m.ics", func(raw []byte) []byte {
		return []byte(strings.Replace(string(raw), "SUMMARY:orig", "SUMMARY:theirs", 1))
	})
	after, _ := fx.Item(KindCalendar, "m.ics")
	if after.ETag == before.ETag || fx.CTag(KindCalendar) == ctag || fx.SyncToken(KindCalendar) == tok || !strings.Contains(string(after.Raw), "theirs") {
		t.Fatal("other-client mutation did not change version/cursors")
	}
	// 另一客户端改过之后，用旧 ETag 的 If-Match 写入 → 412。
	if r := do(t, fx, "PUT", calCollPath+"m.ics", map[string]string{"If-Match": before.ETag}, string(ics("m", "mine"))); r.code != 412 {
		t.Fatalf("write against stale etag: %d", r.code)
	}
	// 创建（条目不存在）、删除。
	fx.MutateAsOtherClient("new.ics", func(raw []byte) []byte {
		if raw != nil {
			t.Error("expected nil for a missing item")
		}
		return ics("new", "created elsewhere")
	})
	if _, ok := fx.Item(KindCalendar, "new.ics"); !ok {
		t.Fatal("create via other client")
	}
	fx.DeleteAsOtherClient("m.ics")
	if r := do(t, fx, "DELETE", calCollPath+"m.ics", map[string]string{"If-Match": after.ETag}, ""); r.code != 404 {
		t.Fatalf("delete of concurrently deleted item: %d", r.code)
	}
	// .vcf 键路由到通讯录。
	fx.MutateAsOtherClient("who.vcf", func([]byte) []byte { return vcf("w", "Who") })
	if _, ok := fx.Item(KindContacts, "who.vcf"); !ok {
		t.Fatal("vcf key not routed to contacts")
	}
}

func TestOnRequestHookEnablesDeterministicRaces(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "race.ics", Raw: ics("race", "v1")})
	cur, _ := fx.Item(KindCalendar, "race.ics")
	fired := false
	fx.OnRequest(func(rq RecordedRequest) {
		if rq.Method == http.MethodPut && !fired {
			fired = true
			fx.MutateAsOtherClient("race.ics", func(raw []byte) []byte { return ics("race", "v-other") })
		}
	})
	if r := do(t, fx, "PUT", calCollPath+"race.ics", map[string]string{"If-Match": cur.ETag}, string(ics("race", "v2"))); r.code != 412 {
		t.Fatalf("hook-induced race: %d", r.code)
	}
}

func TestDeterministicEtagsAndKeysFromSeed(t *testing.T) {
	run := func(seed int64) []string {
		fx := New(t, WithSeed(seed))
		fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")})
		do(t, fx, "PUT", calCollPath+"b.ics", nil, string(ics("b", "B")))
		items := fx.Items(KindCalendar)
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.Key+it.ETag)
		}
		return out
	}
	a, b, c := run(7), run(7), run(8)
	if strings.Join(a, ",") != strings.Join(b, ",") {
		t.Fatalf("same seed differs: %v vs %v", a, b)
	}
	if strings.Join(a, ",") == strings.Join(c, ",") {
		t.Fatalf("different seeds produced identical etags: %v", a)
	}
}

func TestPropfindHrefsAreEscapedXML(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "a b+c é.ics", Raw: ics("x", "X")})
	r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`)
	if err := xml.Unmarshal([]byte(r.body), new(struct{ XMLName xml.Name })); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, r.body)
	}
	if !strings.Contains(r.body, "a%20b+c%20%C3%A9.ics") {
		t.Fatalf("href not escaped:\n%s", r.body)
	}
}
