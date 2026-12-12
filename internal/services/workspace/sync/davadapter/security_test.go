package davadapter

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// 所有请求（读写皆然）收到 3xx 一律不跟随：不重放请求、不把凭据带到任何其他 host:port。
// 夹具的跨主机汇点与服务器同为 127.0.0.1、端口不同——这正是 Go 标准库「按主机名而非 host:port 剥离凭据」会漏掉的形状。
func TestRedirectsAreNeverFollowedAndCredentialsNeverLeave(t *testing.T) {
	type op struct {
		name   string
		method string
		run    func(e *env) error
	}
	ops := []op{
		{"options", "OPTIONS", func(e *env) error { _, err := e.ad.Describe(e.ctx); return err }},
		{"propfind", "PROPFIND", func(e *env) error { _, err := e.ad.Changes(e.ctx, "ct1:x", 10); return err }},
		{"report-list", "REPORT", func(e *env) error { _, err := e.ad.Changes(e.ctx, "st1:x", 10); return err }},
		{"report-fetch", "REPORT", func(e *env) error { _, err := e.ad.Fetch(e.ctx, []string{collPath() + "a.ics"}); return err }},
		{"put-create", "PUT", func(e *env) error {
			_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x")})
			return err
		}},
		{"put-update", "PUT", func(e *env) error {
			_, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: collPath() + "a.ics", IfMatch: `"x"`, Content: ics("ua", "x")})
			return err
		}},
		{"delete", "DELETE", func(e *env) error {
			_, err := e.ad.Delete(e.ctx, synctypes.DeleteOp{Key: collPath() + "a.ics", IfMatch: `"x"`})
			return err
		}},
	}
	for _, o := range ops {
		for _, cross := range []bool{true, false} {
			for _, status := range []int{301, 302, 307, 308} {
				t.Run(fmt.Sprintf("%s/cross=%v/%d", o.name, cross, status), func(t *testing.T) {
					e := newEnv(t, davfixture.WithCursor(davfixture.CTag))
					e.seed("a.ics", ics("ua", "A"))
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

// 写成功后的读回遇到重定向：写入已生效，不能因此报错，也不能跟随。
func TestReadbackRedirectDoesNotFailAppliedWrite(t *testing.T) {
	e := newEnv(t)
	e.fx.Fault().Redirect(true, davfixture.On("GET"))
	res, err := e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x")})
	if err != nil || res.Status != "created" || res.Content != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if hits := e.fx.RedirectSinkHits(); len(hits) != 0 {
		t.Fatalf("followed: %+v", hits)
	}
}

// 即使有人把底层客户端换成「会跟随重定向」的，传输层闸门也不让凭据去往 host:port 之外。
func TestOriginPinStopsCredentialsEvenIfRedirectsWereEnabled(t *testing.T) {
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
	base := mustBase(t, origin.URL+"/dav/c/")
	cn := newConn(origin.Client(), base, "u", "p", time.Second)
	// 模拟「误开重定向」：直接让底层 client 跟随。
	cn.hc.CheckRedirect = nil
	_, err := cn.do(t.Context(), http.MethodGet, base, nil, nil, doOpts{limit: 1024})
	if err == nil {
		t.Fatal("expected an error")
	}
	if sinkSawAuth {
		t.Fatal("credentials reached another origin")
	}
	if code(err) != synctypes.ErrRedirect {
		t.Fatalf("%v", err)
	}
}

// 任何错误（含 Cause 链）都不含 URL / 主机端口 / 凭据 / 日历内容 / 参会人地址。
func TestErrorsCarryNoSensitiveData(t *testing.T) {
	secret := "TOPSECRET-SUMMARY"
	content := ics("uid-priv", secret, "ORGANIZER:mailto:alice@fixture.example", "ATTENDEE:mailto:"+bobAddr)
	check := func(t *testing.T, e *env, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected an error")
		}
		var parts []string
		for x := err; x != nil; x = errors.Unwrap(x) {
			parts = append(parts, x.Error(), fmt.Sprintf("%+v", x), fmt.Sprintf("%#v", x))
		}
		all := strings.Join(parts, "\n")
		for _, bad := range []string{e.fx.Host(), "127.0.0.1", "https://", "/dav/", testUser, testPass, secret, bobAddr, "alice@", "Authorization", "Basic "} {
			if strings.Contains(all, bad) {
				t.Fatalf("error text leaks %q:\n%s", bad, all)
			}
		}
	}
	t.Run("auth", func(t *testing.T) {
		fx := davfixture.New(t, davfixture.WithCredentials(testUser, testPass))
		e := attach(t, fx, testUser, "nope")
		_, err := e.ad.Describe(e.ctx)
		check(t, e, err)
	})
	t.Run("transport", func(t *testing.T) {
		e := newEnv(t)
		e.fx.Close()
		_, err := e.ad.Changes(e.ctx, "", 10)
		check(t, e, err)
		_, err = e.ad.Upsert(e.ctx, synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: content})
		check(t, e, err)
	})
	t.Run("tls-untrusted", func(t *testing.T) {
		fx := davfixture.New(t, davfixture.WithCredentials(testUser, testPass))
		e := attach(t, fx, testUser, testPass)
		e.cal.c.hc.Transport = http.DefaultTransport // 不信任夹具自签证书
		// 重新钉住 origin 以保持其余路径一致。
		_, err := e.ad.Changes(e.ctx, "", 10)
		check(t, e, err)
	})
	t.Run("redirect-and-status", func(t *testing.T) {
		e := newEnv(t)
		e.fx.Fault().Redirect(true, davfixture.Times(1))
		_, err := e.ad.Describe(e.ctx)
		check(t, e, err)
		e.fx.Fault().Status(500, davfixture.Times(1))
		_, err = e.ad.Changes(e.ctx, "", 10)
		check(t, e, err)
		e.fx.Fault().BadHref(davfixture.Times(1))
		e.seed("a.ics", ics("ua", secret))
		_, err = e.ad.Changes(e.ctx, "", 10)
		check(t, e, err)
	})
	t.Run("unsafe-endpoint", func(t *testing.T) {
		f := NewFactory(Deps{Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
			return Credentials{Username: testUser, Password: testPass}, nil
		}})
		_, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindCalendar, Endpoint: "http://" + testUser + ":" + testPass + "@10.0.0.1/dav/"})
		if err == nil || strings.Contains(fmt.Sprintf("%+v", err), "10.0.0.1") || strings.Contains(fmt.Sprintf("%+v", err), testPass) {
			t.Fatalf("%v", err)
		}
	})
}

// 默认客户端经 SSRF 守卫拨号：回环 / 内网地址被拒绝，错误里不回显地址。
func TestDefaultClientRefusesLoopback(t *testing.T) {
	fx := davfixture.New(t)
	f := NewFactory(Deps{Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
		return Credentials{Username: "u", Password: "p"}, nil
	}})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindCalendar, Endpoint: fx.CollectionURL(davfixture.KindCalendar)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ad.Describe(t.Context())
	ae := mustCode(t, err, synctypes.ErrSourceForbidden)
	if ae.Cause == nil || strings.Contains(ae.Cause.Error(), "127.0.0.1") {
		t.Fatalf("cause %v", ae.Cause)
	}
	if n := len(fx.Requests()); n != 0 {
		t.Fatalf("the SSRF guard let %d request(s) through", n)
	}
}

func TestRequestTimeouts(t *testing.T) {
	fx := davfixture.New(t, davfixture.WithCredentials(testUser, testPass))
	f := NewFactory(Deps{HTTP: fx.HTTPClient(), Timeout: 150 * time.Millisecond, Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
		return Credentials{Username: testUser, Password: testPass}, nil
	}})
	ad, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindCalendar, Endpoint: fx.CollectionURL(davfixture.KindCalendar)})
	if err != nil {
		t.Fatal(err)
	}
	fx.Fault().Delay(2*time.Second, davfixture.On("REPORT", "PROPFIND"), davfixture.Times(2))
	_, err = ad.Changes(t.Context(), "", 10)
	mustCode(t, err, synctypes.ErrTimeout)
	if uncertain(err) {
		t.Fatal("a read timeout is never uncertain")
	}
	fx.Fault().Delay(2*time.Second, davfixture.On("PUT"), davfixture.Times(1))
	_, err = ad.Upsert(t.Context(), synctypes.UpsertOp{Key: newName(1), IfNoneMatch: true, Content: ics("u", "x")})
	mustCode(t, err, synctypes.ErrTimeout)
	if !uncertain(err) {
		t.Fatal("a write that timed out after being sent is uncertain")
	}
}

// 恶意服务器：解压炸弹、XML 炸弹、巨量节点、深层嵌套、实体声明。
func TestHostileResponsesAreBounded(t *testing.T) {
	serve := func(t *testing.T, h http.HandlerFunc) *env {
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		f := NewFactory(Deps{HTTP: srv.Client(), Credentials: func(context.Context, synctypes.LinkRef) (Credentials, error) {
			return Credentials{Username: "u", Password: "p"}, nil
		}})
		ad, err := f.Open(t.Context(), synctypes.LinkRef{Kind: synctypes.KindCalendar, Endpoint: srv.URL + "/dav/c/"})
		if err != nil {
			t.Fatal(err)
		}
		return &env{t: t, ctx: t.Context(), ad: ad, cal: ad.(*calDAV)}
	}
	xmlBody := func(w http.ResponseWriter, s string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, s)
	}
	t.Run("gzip-bomb", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusMultiStatus)
			zw := gzip.NewWriter(w)
			chunk := bytes.Repeat([]byte(" "), 1<<20)
			for range 48 { // 48 MiB 解压后，压缩后仅几十 KB
				_, _ = zw.Write(chunk)
			}
			_ = zw.Close()
		})
		_, err := e.ad.Changes(e.ctx, "ct1:x", 10)
		mustCode(t, err, synctypes.ErrTooLarge)
	})
	t.Run("entity-expansion", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			xmlBody(w, `<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;">]><d:multistatus xmlns:d="DAV:"><d:response><d:href>&b;</d:href></d:response></d:multistatus>`)
		})
		_, err := e.ad.Changes(e.ctx, "st1:x", 10)
		mustCode(t, err, synctypes.ErrIncomplete)
	})
	t.Run("deep-nesting", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			xmlBody(w, `<d:multistatus xmlns:d="DAV:">`+strings.Repeat("<d:x>", 5000)+strings.Repeat("</d:x>", 5000)+`</d:multistatus>`)
		})
		_, err := e.ad.Changes(e.ctx, "st1:x", 10)
		mustCode(t, err, synctypes.ErrIncomplete)
	})
	t.Run("too-many-responses", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			var b strings.Builder
			b.WriteString(`<d:multistatus xmlns:d="DAV:">`)
			for i := range 3000 {
				fmt.Fprintf(&b, `<d:response><d:href>/dav/c/%d.ics</d:href><d:propstat><d:prop><d:getetag>"%d"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, i, i)
			}
			b.WriteString(`<d:sync-token>t</d:sync-token></d:multistatus>`)
			xmlBody(w, b.String())
		})
		_, err := e.ad.Changes(e.ctx, "st1:x", 10)
		mustCode(t, err, synctypes.ErrTooLarge)
	})
	t.Run("not-xml", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) { xmlBody(w, "<html>captive portal</html>") })
		_, err := e.ad.Changes(e.ctx, "st1:x", 10)
		mustCode(t, err, synctypes.ErrIncomplete)
	})
	t.Run("hostile-etag-and-keys", func(t *testing.T) {
		long := strings.Repeat("e", 300)
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			xmlBody(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/c/a.ics</d:href><d:propstat><d:prop><d:getetag>"`+long+`"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response><d:sync-token>t</d:sync-token></d:multistatus>`)
		})
		_, err := e.ad.Changes(e.ctx, "st1:x", 10)
		mustCode(t, err, synctypes.ErrIncomplete)
	})
	t.Run("sync-token-not-advancing", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			xmlBody(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/c/</d:href><d:status>HTTP/1.1 507 Insufficient Storage</d:status></d:response><d:sync-token>same</d:sync-token></d:multistatus>`)
		})
		_, err := e.ad.Changes(e.ctx, "st1:same", 10)
		mustCode(t, err, synctypes.ErrIncomplete)
	})
	t.Run("multiget-unrequested-keys-ignored", func(t *testing.T) {
		e := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "REPORT" {
				http.NotFound(w, r)
				return
			}
			xmlBody(w, `<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:response><d:href>/dav/c/other.ics</d:href><d:propstat><d:prop><d:getetag>"1"</d:getetag><c:calendar-data>BEGIN:VCALENDAR&#13;
END:VCALENDAR</c:calendar-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
		})
		got, err := e.ad.Fetch(e.ctx, []string{"/dav/c/a.ics"})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range got {
			if g.Key != "/dav/c/a.ics" {
				t.Fatalf("returned an unrequested key %q", g.Key)
			}
		}
	})
}

func mustBase(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
