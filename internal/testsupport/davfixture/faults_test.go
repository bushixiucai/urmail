package davfixture

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func listQ() string {
	return `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`
}

func TestFaultTimeoutAppliedVsNotApplied(t *testing.T) {
	t.Run("applied: write lands but response is lost", func(t *testing.T) {
		fx := New(t)
		rule := fx.Fault().Timeout(true, On("PUT"), Times(1))
		_, err := doErr(fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A")))
		if err == nil {
			t.Fatal("expected a transport error from the lost response")
		}
		if _, ok := fx.Item(KindCalendar, "a.ics"); !ok {
			t.Fatal("applied timeout: the write must have been committed")
		}
		if rule.Hits() != 1 {
			t.Fatalf("hits=%d", rule.Hits())
		}
		// 规则用尽后恢复正常；客户端重试因 If-None-Match 得到 412（典型的 uncertain 写入判定依据）。
		if r := do(t, fx, "PUT", calCollPath+"a.ics", map[string]string{"If-None-Match": "*"}, string(ics("a", "A"))); r.code != 412 {
			t.Fatalf("retry after lost response: %d", r.code)
		}
		reqs := fx.Requests()
		if reqs[0].Status != 0 {
			t.Fatalf("lost response must record status 0, got %d", reqs[0].Status)
		}
	})
	t.Run("not applied: request never processed", func(t *testing.T) {
		fx := New(t)
		fx.Fault().Timeout(false, On("PUT"), Times(1))
		if _, err := doErr(fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A"))); err == nil {
			t.Fatal("expected a transport error")
		}
		if _, ok := fx.Item(KindCalendar, "a.ics"); ok {
			t.Fatal("non-applied timeout must not change state")
		}
	})
	t.Run("hang is released by client cancellation", func(t *testing.T) {
		fx := New(t)
		fx.Fault().Timeout(false, On("GET"), Hang(), Times(1))
		c := *noRedirectClient(fx)
		c.Timeout = 150 * time.Millisecond
		start := time.Now()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fx.URL()+calCollPath+"x.ics", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil || time.Since(start) < 100*time.Millisecond {
			t.Fatalf("expected client timeout, err=%v after %v", err, time.Since(start))
		}
	})
}

func TestFaultStatusCodes(t *testing.T) {
	for _, code := range []int{401, 403, 412, 500, 503} {
		fx := New(t)
		fx.Fault().Status(code, On("PUT"), Times(1))
		r := do(t, fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A")))
		if r.code != code {
			t.Fatalf("status fault %d: got %d", code, r.code)
		}
		if _, ok := fx.Item(KindCalendar, "a.ics"); ok {
			t.Fatalf("status %d without AfterApply must not persist the write", code)
		}
		if code == 401 && r.header.Get("WWW-Authenticate") == "" {
			t.Fatal("401 without WWW-Authenticate")
		}
	}
	fx := New(t)
	fx.Fault().Status(500, On("PUT"), AfterApply(), Times(1))
	if r := do(t, fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A"))); r.code != 500 {
		t.Fatalf("after-apply status: %d", r.code)
	}
	if _, ok := fx.Item(KindCalendar, "a.ics"); !ok {
		t.Fatal("AfterApply must persist the write")
	}
}

func TestFaultRetryAfter(t *testing.T) {
	fx := New(t)
	fx.Fault().RetryAfter(7*time.Second, On("REPORT"), Times(1))
	r := do(t, fx, "REPORT", calCollPath, nil, reportQueryCal)
	if r.code != 429 || r.header.Get("Retry-After") != "7" {
		t.Fatalf("429: %d retry-after=%q", r.code, r.header.Get("Retry-After"))
	}
	if r = do(t, fx, "REPORT", calCollPath, nil, reportQueryCal); r.code != 207 {
		t.Fatalf("after Times(1): %d", r.code)
	}
}

func TestFaultRedirects(t *testing.T) {
	t.Run("cross host: not followed, no credential leak", func(t *testing.T) {
		fx := New(t, WithCredentials("alice", "pw"))
		fx.Fault().Redirect(true, On("PUT"))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, fx.URL()+calCollPath+"a.ics", strings.NewReader(string(ics("a", "A"))))
		req.SetBasicAuth("alice", "pw")
		resp, err := noRedirectClient(fx).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode != http.StatusTemporaryRedirect || loc == "" || strings.HasPrefix(loc, fx.URL()) {
			t.Fatalf("redirect: %d %q", resp.StatusCode, loc)
		}
		if hits := fx.RedirectSinkHits(); len(hits) != 0 {
			t.Fatalf("sink hit without following: %+v", hits)
		}
		// 一个会跟随重定向的客户端（带正文重放）会命中汇点；夹具记录是否带了凭据。
		follow := *fx.HTTPClient()
		follow.CheckRedirect = nil
		req2, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, fx.URL()+calCollPath+"a.ics", nil)
		req2.SetBasicAuth("alice", "pw")
		fx.Fault().Clear()
		fx.Fault().Redirect(true, On("GET"))
		if resp, err = follow.Do(req2); err == nil {
			_ = resp.Body.Close()
		}
		hits := fx.RedirectSinkHits()
		if len(hits) != 1 || hits[0].Method != http.MethodGet {
			t.Fatalf("sink hits: %+v (err=%v)", hits, err)
		}
		// 汇点与夹具同为 127.0.0.1（仅端口不同）：Go 标准库按主机名而非 host:port 判断是否剥离
		// Authorization，因此凭据会被带过去——夹具如实记录这一点，供被测代码（SSRF 守卫 / 自定义
		// CheckRedirect）断言自己不会这样做。
		if !hits[0].HasAuthHeader || hits[0].User != "alice" {
			t.Fatalf("sink must record the forwarded credential: %+v", hits[0])
		}
	})
	t.Run("same host with chosen status", func(t *testing.T) {
		fx := New(t)
		fx.Fault().Redirect(false, On("GET"), RedirectStatus(301), Times(1))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fx.URL()+calCollPath+"a.ics", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := noRedirectClient(fx).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode != http.StatusMovedPermanently || !strings.HasPrefix(loc, fx.URL()) && !strings.HasPrefix(loc, "/") {
			t.Fatalf("same-host redirect: %d %q", resp.StatusCode, loc)
		}
	})
}

func TestFaultTruncateOversizeDropItems(t *testing.T) {
	fx := New(t)
	for i := 0; i < 4; i++ {
		fx.Seed(KindCalendar, Item{Key: "i" + itoa(i) + ".ics", Raw: ics("u"+itoa(i), "s")})
	}
	t.Run("truncate", func(t *testing.T) {
		rule := fx.Fault().Truncate(120, On("REPORT"), Times(1))
		req, _ := http.NewRequestWithContext(t.Context(), "REPORT", fx.URL()+calCollPath, strings.NewReader(reportQueryCal))
		resp, err := noRedirectClient(fx).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected unexpected EOF, got %v (read %d bytes)", err, len(data))
		}
		if len(data) > 120 || rule.Hits() != 1 {
			t.Fatalf("read %d bytes, hits=%d", len(data), rule.Hits())
		}
	})
	t.Run("oversize stays well-formed", func(t *testing.T) {
		fx.Fault().Clear()
		fx.Fault().Oversize(256<<10, On("PROPFIND"), Times(1))
		r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
		if len(r.body) < 256<<10 || strings.Count(r.body, "<d:response>") != 5 {
			t.Fatalf("oversize: len=%d responses=%d", len(r.body), strings.Count(r.body, "<d:response>"))
		}
	})
	t.Run("drop items looks complete", func(t *testing.T) {
		fx.Fault().Clear()
		fx.Fault().DropItems(2, On("PROPFIND"), Times(1))
		r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
		if r.code != 207 || strings.Count(r.body, "<d:response>") != 3 || !strings.HasSuffix(strings.TrimSpace(r.body), "</d:multistatus>") {
			t.Fatalf("drop: %d responses=%d", r.code, strings.Count(r.body, "<d:response>"))
		}
		if len(fx.Items(KindCalendar)) != 4 {
			t.Fatal("DropItems must not change server state")
		}
	})
}

func TestFaultBadAndDuplicateHrefAndTamperETag(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")}, Item{Key: "b.ics", Raw: ics("b", "B")})
	fx.Fault().BadHref(On("PROPFIND"), Times(1))
	r := do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
	if !strings.Contains(r.body, "evil.fixture.invalid") || strings.Count(r.body, "<d:response>") != 3 {
		// 第一个 response 的 href 被改写到集合之外的另一主机。
		t.Fatalf("bad href not applied:\n%s", r.body)
	}
	fx.Fault().Clear()
	fx.Fault().DupHref(On("PROPFIND"), Times(1))
	r = do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
	if n := strings.Count(r.body, "<d:response>"); n != 4 {
		t.Fatalf("dup href: responses=%d\n%s", n, r.body)
	}
	fx.Fault().Clear()
	fx.Fault().TamperETag(On("PROPFIND"), Times(1))
	r = do(t, fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
	actual, _ := fx.Item(KindCalendar, "a.ics")
	seen := strings.Join(etagsIn(r.body), ",")
	if strings.Count(seen, actual.ETag) == len(etagsIn(r.body)) {
		t.Fatalf("etags were not tampered: %s", seen)
	}
	tampered := etagsIn(r.body)[0]
	if r = do(t, fx, "PUT", calCollPath+"a.ics", map[string]string{"If-Match": tampered}, string(ics("a", "A2"))); r.code != 412 {
		t.Fatalf("If-Match with tampered etag: %d", r.code)
	}
}

func TestFaultRuleScoping(t *testing.T) {
	fx := New(t)
	fx.Seed(KindContacts, Item{Key: "c.vcf", Raw: vcf("c", "C")})
	fx.Fault().Status(500, On("PUT"), OnKind(KindCalendar), OnKey("a.ics"), After(1))
	put := func(path, key string) int {
		return do(t, fx, "PUT", path+key, nil, string(ics("k"+key, "x"))).code
	}
	if c := put(calCollPath, "a.ics"); c != 201 {
		t.Fatalf("first match is skipped by After(1): %d", c)
	}
	if c := put(calCollPath, "a.ics"); c != 500 {
		t.Fatalf("second match must fire: %d", c)
	}
	if c := put(calCollPath, "b.ics"); c != 201 {
		t.Fatalf("other key must not match: %d", c)
	}
	if r := do(t, fx, "PUT", abCollPath+"a.ics", nil, string(vcf("z", "Z"))); r.code != 201 {
		t.Fatalf("other kind must not match: %d", r.code)
	}
	// Remove 立刻停用。
	rule := fx.Fault().Status(503, On("GET"))
	if r := do(t, fx, "GET", calCollPath+"b.ics", nil, ""); r.code != 503 {
		t.Fatalf("GET fault: %d", r.code)
	}
	rule.Remove()
	if r := do(t, fx, "GET", calCollPath+"b.ics", nil, ""); r.code != 200 {
		t.Fatalf("after Remove: %d", r.code)
	}
}

func TestFaultProbabilityIsSeeded(t *testing.T) {
	run := func(seed int64) string {
		fx := New(t, WithSeed(seed))
		fx.Fault().Status(500, On("GET"), Probability(0.5))
		var sb strings.Builder
		for i := 0; i < 40; i++ {
			if do(t, fx, "GET", calCollPath+"x.ics", nil, "").code == 500 {
				sb.WriteByte('X')
			} else {
				sb.WriteByte('.')
			}
		}
		return sb.String()
	}
	a, b, c := run(11), run(11), run(12)
	if a != b {
		t.Fatalf("same seed produced different fault patterns:\n%s\n%s", a, b)
	}
	if a == c {
		t.Fatalf("different seeds produced the same pattern: %s", a)
	}
	if !strings.Contains(a, "X") || !strings.Contains(a, ".") {
		t.Fatalf("degenerate pattern %s", a)
	}
}

func TestFaultDelay(t *testing.T) {
	fx := New(t)
	fx.Fault().Delay(120*time.Millisecond, On("GET"), Times(1))
	start := time.Now()
	do(t, fx, "GET", calCollPath+"x.ics", nil, "")
	if time.Since(start) < 100*time.Millisecond {
		t.Fatalf("delay not applied: %v", time.Since(start))
	}
	start = time.Now()
	do(t, fx, "GET", calCollPath+"x.ics", nil, "")
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("delay applied twice: %v", time.Since(start))
	}
}

func TestFaultResetCursorInvalidatesSyncToken(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")})
	r := do(t, fx, "REPORT", calCollPath, nil, syncReport("", 0))
	i := strings.Index(r.body, "<d:sync-token>")
	token := r.body[i+len("<d:sync-token>") : strings.Index(r.body, "</d:sync-token>")]
	ctag := fx.CTag(KindCalendar)
	fx.Fault().ResetCursor()
	r = do(t, fx, "REPORT", calCollPath, nil, syncReport(token, 0))
	if r.code != 403 || !strings.Contains(r.body, "valid-sync-token") {
		t.Fatalf("reset cursor: %d %s", r.code, r.body)
	}
	if fx.CTag(KindCalendar) == ctag {
		t.Fatal("ctag must rotate on reset")
	}
}

func TestFaultClockSkew(t *testing.T) {
	fx := New(t, WithClockStart(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	fx.Fault().ClockSkew(-40 * 365 * 24 * time.Hour)
	if fx.Fault().Skew() >= 0 {
		t.Fatal("skew not stored")
	}
	do(t, fx, "PUT", calCollPath+"a.ics", nil, string(ics("a", "A")))
	it, _ := fx.Item(KindCalendar, "a.ics")
	if it.ModifiedAt.Year() > 1990 {
		t.Fatalf("modification time ignores skew: %v", it.ModifiedAt)
	}
	r := do(t, fx, "GET", calCollPath+"a.ics", nil, "")
	if lm := r.header.Get("Last-Modified"); !strings.Contains(lm, "198") && !strings.Contains(lm, "199") {
		t.Fatalf("Last-Modified %q not skewed", lm)
	}
	fx.Fault().Clear()
	if fx.Fault().Skew() != 0 {
		t.Fatal("Clear must reset skew")
	}
	// 服务器自己写入的时间戳（规范化改写）也受偏移影响。
	fx2 := New(t, WithNormalizeRewrite(true), WithClockStart(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	fx2.Fault().ClockSkew(24 * time.Hour * 365 * 30)
	do(t, fx2, "PUT", abCollPath+"c.vcf", nil, string(vcf("c", "C")))
	c, _ := fx2.Item(KindContacts, "c.vcf")
	if !strings.Contains(string(c.Raw), "REV:2056") {
		t.Fatalf("REV not skewed:\n%s", c.Raw)
	}
}

func TestFaultAdvanceClock(t *testing.T) {
	fx := New(t, WithClockStart(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	fx.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")})
	a, _ := fx.Item(KindCalendar, "a.ics")
	fx.AdvanceClock(48 * time.Hour)
	do(t, fx, "PUT", calCollPath+"b.ics", nil, string(ics("b", "B")))
	b, _ := fx.Item(KindCalendar, "b.ics")
	if b.ModifiedAt.Sub(a.ModifiedAt) < 47*time.Hour {
		t.Fatalf("AdvanceClock ignored: %v → %v", a.ModifiedAt, b.ModifiedAt)
	}
}
