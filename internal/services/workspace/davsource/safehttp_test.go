package davsource

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 共享安全层：重定向一律不跟随；带凭据的请求在传输层被钉死在集合的 host:port。
func TestPinnedClientNeverLeaksCredentialsAcrossPorts(t *testing.T) {
	var sinkAuth bool
	sink := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sinkAuth = sinkAuth || r.Header.Get("Authorization") != ""
	}))
	t.Cleanup(sink.Close)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	base, _ := url.Parse(origin.URL + "/dav/")
	// 两个服务器同为 127.0.0.1、端口不同：标准库的「按主机名剥离凭据」在这种形状下会把凭据带过去。
	if base.Hostname() != mustURL(t, sink.URL).Hostname() {
		t.Skip("servers are not on the same hostname")
	}

	req := func(t *testing.T) *http.Request {
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/dav/", nil)
		r.SetBasicAuth("u", "secret")
		return r
	}

	t.Run("no-follow", func(t *testing.T) {
		c := PinnedClient(origin.Client(), base)
		res, err := c.Do(req(t))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusTemporaryRedirect {
			t.Fatalf("status %d: the 3xx must be handed back, not followed", res.StatusCode)
		}
		if sinkAuth {
			t.Fatal("credentials reached the sink")
		}
	})
	t.Run("transport-gate-even-if-redirects-were-enabled", func(t *testing.T) {
		c := PinnedClient(origin.Client(), base)
		c.CheckRedirect = nil // 模拟将来某条代码路径误开了重定向
		res, err := c.Do(req(t))
		if res != nil {
			_ = res.Body.Close()
		}
		if !errors.Is(err, ErrOriginMismatch) {
			t.Fatalf("want ErrOriginMismatch, got %v", err)
		}
		if sinkAuth {
			t.Fatal("credentials reached the sink")
		}
	})
	t.Run("uncredentialed-requests-are-not-pinned", func(t *testing.T) {
		c := PinnedClient(sink.Client(), base)
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, sink.URL+"/public", nil)
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
	})
}

func TestNoRedirectDoesNotMutateTheSharedClient(t *testing.T) {
	shared := defaultClient()
	cp := NoRedirect(shared)
	if cp == shared {
		t.Fatal("NoRedirect must copy")
	}
	if cp.CheckRedirect == nil || cp.Jar != nil {
		t.Fatal("copy must refuse redirects and carry no cookie jar")
	}
}

func TestParseCollectionURLRejectsUnsafeForms(t *testing.T) {
	for _, raw := range []string{"http://x/dav/", "https://u:p@x/dav/", "https://x/dav/?a=1", "https://x/dav/#f", "https:///dav/", "ftp://x/", "provider://p/1", ""} {
		if _, err := ParseCollectionURL(raw, "u", "p"); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
	if _, err := ParseCollectionURL("https://x/dav/", strings.Repeat("u", MaxUsernameBytes+1), "p"); err == nil {
		t.Error("oversized username accepted")
	}
	u, err := ParseCollectionURL("https://x/dav", "u", "p")
	if err != nil || !strings.HasSuffix(u.Path, "/") {
		t.Fatalf("%v %v", u, err)
	}
}

func TestResolveHrefConfinesToCollection(t *testing.T) {
	base, _ := url.Parse("https://cal.example/dav/c/")
	ok := []string{"/dav/c/a.ics", "a.ics", "https://cal.example/dav/c/a%20b.ics"}
	bad := []string{"/dav/other/a.ics", "../a.ics", "/dav/c/../x.ics", "/dav/c/%2e%2e/x.ics", "https://evil.example/dav/c/a.ics",
		"http://cal.example/dav/c/a.ics", "https://cal.example:8443/dav/c/a.ics", "/dav/c/a.ics?x=1", "/dav/c/a.ics#f", "https://u@cal.example/dav/c/a.ics"}
	for _, h := range ok {
		if _, err := ResolveHref(base, h); err != nil {
			t.Errorf("%q rejected: %v", h, err)
		}
	}
	for _, h := range bad {
		if _, err := ResolveHref(base, h); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestReadBoundedNeverReturnsTruncatedData(t *testing.T) {
	if _, err := ReadBounded(strings.NewReader(strings.Repeat("x", 11)), 10); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("%v", err)
	}
	b, err := ReadBounded(strings.NewReader(strings.Repeat("x", 10)), 10)
	if err != nil || len(b) != 10 {
		t.Fatalf("%v %d", err, len(b))
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
