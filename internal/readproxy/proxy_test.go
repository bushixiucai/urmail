package readproxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testConfig(t *testing.T, upstream string) Config {
	t.Helper()
	return Config{ListenAddr: "127.0.0.1:0", Upstream: upstream, AllowFrom: []string{"127.0.0.0/8", "::1/128"}}
}

func testConfigLimit(upstream string, limit int64) Config {
	return Config{ListenAddr: "127.0.0.1:0", Upstream: upstream, AllowFrom: []string{"127.0.0.0/8"}, MaxBodyBytes: limit}
}

func TestHandlerReadAllowed(t *testing.T) {
	var gotPath, gotQuery string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("node_filesystem_avail_bytes 123\n"))
	}))
	defer up.Close()
	h, err := Handler(testConfig(t, up.URL))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://collector/metrics?injected=1", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "node_filesystem_avail_bytes 123\n" {
		t.Fatalf("read failed: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if gotPath != "/metrics" || gotQuery != "" {
		t.Fatalf("upstream must receive fixed /metrics with no query: path=%q query=%q", gotPath, gotQuery)
	}
}

func TestHandlerRefusals(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("upstream must not be contacted for refusals")
	}))
	defer up.Close()
	h, err := Handler(testConfig(t, up.URL))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	cases := []struct {
		name, method, target, remote string
		want                         int
	}{
		{"write-refused", "POST", "http://c/metrics", "127.0.0.1:1", 405},
		{"put-refused", "PUT", "http://c/metrics", "127.0.0.1:1", 405},
		{"path-refused", "GET", "http://c/other", "127.0.0.1:1", 404},
		{"root-refused", "GET", "http://c/", "127.0.0.1:1", 404},
		{"identity-refused", "GET", "http://c/metrics", "10.9.9.9:1", 403},
	}
	for _, tc := range cases {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.target, nil)
		req.RemoteAddr = tc.remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: code=%d want=%d", tc.name, rec.Code, tc.want)
		}
		if strings.Contains(rec.Body.String(), "node_filesystem") {
			t.Fatalf("%s: refusal must not leak metrics", tc.name)
		}
	}
}

func TestHandlerBadUpstreamGeneric502(t *testing.T) {
	h, err := Handler(testConfig(t, "http://127.0.0.1:1")) // nothing listens
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://collector/metrics", nil)
	req.RemoteAddr = "127.0.0.1:2"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "upstream unavailable") {
		t.Fatalf("bad upstream must degrade generic 502: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Fatal("upstream error detail must not leak")
	}
}

func TestHandlerNoRedirectFollow(t *testing.T) {
	var chased int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			chased++
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer up.Close()
	h, err := Handler(testConfig(t, up.URL))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://collector/metrics", nil)
	req.RemoteAddr = "127.0.0.1:3"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 502 {
		t.Fatalf("upstream 302 must degrade generic (not followed): code=%d", rec.Code)
	}
	if chased != 0 {
		t.Fatal("redirects must never be followed")
	}
}

func TestConfigValidateFailClosed(t *testing.T) {
	for _, cfg := range []Config{
		{ListenAddr: "", Upstream: "http://x", AllowFrom: []string{"127.0.0.0/8"}},
		{ListenAddr: "127.0.0.1:1", Upstream: "", AllowFrom: []string{"127.0.0.0/8"}},
		{ListenAddr: "127.0.0.1:1", Upstream: "ftp://x", AllowFrom: []string{"127.0.0.0/8"}},
		{ListenAddr: "127.0.0.1:1", Upstream: "http://x", AllowFrom: nil},
		{ListenAddr: "127.0.0.1:1", Upstream: "http://x", AllowFrom: []string{"notacidr"}},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("config %+v must fail validation", cfg)
		}
	}
}

// TestHandlerWithinLimitComplete: a response fully within the configured
// limit is read back COMPLETELY before success — the forwarded body is the
// exact upstream bytes, and success is only reported after full read-back.
func TestHandlerWithinLimitComplete(t *testing.T) {
	payload := strings.Repeat("m{a=\"b\"} 1\n", 8) // within small limit
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer up.Close()
	h, err := Handler(testConfigLimit(up.URL, 4096))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:5"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != payload {
		t.Fatalf("within-limit must forward complete bytes: code=%d len=%d", rec.Code, rec.Body.Len())
	}
}

// TestHandlerOverLimitRefused: an upstream response exceeding the limit must
// degrade to a generic non-200 with ZERO partial metric bytes leaked.
func TestHandlerOverLimitRefused(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("up{job=\"x\"} 1\n", 40))) // > 64B limit
	}))
	defer up.Close()
	h, err := Handler(testConfigLimit(up.URL, 64))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:6"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 502 {
		t.Fatalf("over-limit must be generic 502: code=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "up{job=") {
		t.Fatalf("partial metrics must not leak: %q", rec.Body.String())
	}
}

// TestHandlerReadErrorRefused: an upstream that emits partial bytes then
// breaks the stream (flush + panic) must degrade to generic 502 with no
// partial metrics leaked — read errors are never reported as success.
func TestHandlerReadErrorRefused(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("up{job=\"x\"} 1\n"))
		f := w.(http.Flusher)
		f.Flush()
		panic("simulated upstream mid-stream break")
	}))
	defer up.Close()
	h, err := Handler(testConfigLimit(up.URL, 4096))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:7"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 502 {
		t.Fatalf("read error must be generic 502: code=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "up{job=") {
		t.Fatalf("partial metrics must not leak on read error: %q", rec.Body.String())
	}
}
