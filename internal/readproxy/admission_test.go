package readproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// admissionFixture builds a handler whose upstream BLOCKS until the gate is
// released (deterministic admission test; in-memory, no real listen).
type admissionFixture struct {
	h         http.Handler
	contacted int32
	release   chan struct{}
}

func newAdmissionFixture(t *testing.T, maxInFlight int, upstreamTimeout time.Duration) *admissionFixture {
	t.Helper()
	f := &admissionFixture{release: make(chan struct{})}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.contacted, 1)
		// Release on EITHER the test gate OR collector disconnect/timeouts —
		// otherwise a timed-out proxy request leaves an active connection and
		// httptest.Close blocks forever.
		select {
		case <-f.release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(up.Close)
	cfg := Config{ListenAddr: "127.0.0.1:0", Upstream: up.URL, AllowFrom: []string{"127.0.0.0/8"}, MaxInFlight: maxInFlight, UpstreamTimeout: upstreamTimeout}
	h, err := Handler(cfg)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	f.h = h
	return f
}

func (f *admissionFixture) call() *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	go f.h.ServeHTTP(rec, req)
	return rec
}

func (f *admissionFixture) callSync() *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func (f *admissionFixture) waitContact(n int32) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(&f.contacted) >= n {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}

// TestAdmissionLimitK: exactly K in-flight hold slots and contact the
// upstream; the K+1'th is refused 503 immediately WITHOUT upstream contact;
// after release all K complete 200.
func TestAdmissionLimitK(t *testing.T) {
	const K = 3
	f := newAdmissionFixture(t, K, 30*time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var codes []int
	for i := 0; i < K; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("GET", "http://c/metrics", nil)
			req.RemoteAddr = "127.0.0.1:9"
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			mu.Lock()
			codes = append(codes, rec.Code)
			mu.Unlock()
		}()
	}
	if !f.waitContact(K) {
		t.Fatal("K in-flight did not all contact upstream")
	}
	extra := f.callSync()
	if extra.Code != 503 {
		t.Fatalf("K+1 must be 503, got %d", extra.Code)
	}
	if c := atomic.LoadInt32(&f.contacted); c != K {
		t.Fatalf("K+1 must not contact upstream: contacted=%d", c)
	}
	close(f.release)
	wg.Wait()
	for _, c := range codes {
		if c != 200 {
			t.Fatalf("in-flight failed: %d", c)
		}
	}
}

// TestAdmissionReleaseOnTimeout: slow upstream times out, slot released, next
// request acquires and completes; response is generic non-200, no metrics.
func TestAdmissionReleaseOnTimeout(t *testing.T) {
	f := newAdmissionFixture(t, 1, 150*time.Millisecond)
	rec := f.callSync()
	if rec.Code == 200 {
		t.Fatal("timeout must not yield 200")
	}
	if strings.Contains(rec.Body.String(), "ok") {
		t.Fatal("timeout must not leak upstream bytes")
	}
	// Fire further requests: slot release after timeout is proven by a second
	// request actually contacting the upstream (contacted advances past 1).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&f.contacted) < 2 {
		f.callSync()
		time.Sleep(20 * time.Millisecond)
	}
	if atomic.LoadInt32(&f.contacted) < 2 {
		t.Fatal("slot not released after timeout: second request never contacted upstream")
	}
}

// TestAdmissionReleaseOnCancel: canceled request returns, slot released, next
// request acquires (upstream contact count advances).
func TestAdmissionReleaseOnCancel(t *testing.T) {
	f := newAdmissionFixture(t, 1, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, "GET", "http://c/metrics", nil)
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		f.h.ServeHTTP(rec, req)
		close(done)
	}()
	if !f.waitContact(1) {
		t.Fatal("first request never contacted upstream")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled request did not return")
	}
	// Fire further requests: slot release after cancel is proven by a second
	// request actually contacting the upstream (contacted advances past 1).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&f.contacted) < 2 {
		f.callSync()
		time.Sleep(20 * time.Millisecond)
	}
	if atomic.LoadInt32(&f.contacted) < 2 {
		t.Fatal("slot not released after cancel: second request never contacted upstream")
	}
}

// TestRefusalMatrixRegression: anti-write/limit/identity boundaries unchanged
// with admission enabled; only the legal read contacts upstream.
func TestRefusalMatrixRegression(t *testing.T) {
	f := newAdmissionFixture(t, 2, 2*time.Second)
	close(f.release)
	cases := []struct {
		name, method, body, remote string
		want                       int
	}{
		{"write-refused", "POST", "", "127.0.0.1:9", 405},
		{"identity-refused", "GET", "", "10.9.9.9:1", 403},
		// over-limit negative is covered by TestHandlerOverLimitRefused (its
		// fixture upstream returns >limit bytes); this fixture's upstream
		// response is 5 bytes, so no over-limit is reachable here.
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, "http://c/metrics", strings.NewReader(tc.body))
		req.RemoteAddr = tc.remote
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: code=%d want=%d", tc.name, rec.Code, tc.want)
		}
	}
	if c := atomic.LoadInt32(&f.contacted); c != 0 {
		t.Fatalf("refusals must never contact upstream, contacted=%d", c)
	}
}

// TestSourceCheckBeforeAdmission (PM e8948b01 targeted fix): with the pool
// FULL (K legal in-flight holding slots), a non-allowlisted or malformed
// source must still get the source-rule 403 — NOT the 503 admission verdict —
// and must never contact the upstream. Slot state must not change refusal
// semantics.
func TestSourceCheckBeforeAdmission(t *testing.T) {
	f := newAdmissionFixture(t, 1, 30*time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var codes []int
	for i := 0; i < 1; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("GET", "http://c/metrics", nil)
			req.RemoteAddr = "127.0.0.1:9"
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			mu.Lock()
			codes = append(codes, rec.Code)
			mu.Unlock()
		}()
	}
	if !f.waitContact(1) {
		t.Fatal("legal request never contacted upstream")
	}
	// Pool is FULL now (maxInFlight=1, slot held by the blocked request).
	over := f.callSync()
	if over.Code != 503 {
		t.Fatalf("legal source at capacity must be 503, got %d", over.Code)
	}
	// Non-allowlisted source at capacity: source-rule 403, NOT 503.
	_ = f.callSync() // over-limit legal: 503 (asserted separately below via badRec matrix)
	badReq := httptest.NewRequest("GET", "http://c/metrics", nil)
	badReq.RemoteAddr = "10.9.9.9:1"
	badRec := httptest.NewRecorder()
	f.h.ServeHTTP(badRec, badReq)
	if badRec.Code != 403 {
		t.Fatalf("non-allowlisted source at capacity must be 403 (source check precedes admission), got %d", badRec.Code)
	}
	// Malformed source at capacity: same 403 rule.
	mal := httptest.NewRequest("GET", "http://c/metrics", nil)
	mal.RemoteAddr = "no-port"
	malRec := httptest.NewRecorder()
	f.h.ServeHTTP(malRec, mal)
	if malRec.Code != 403 {
		t.Fatalf("malformed source at capacity must be 403, got %d", malRec.Code)
	}
	// None of the refusals may contact upstream: contact count stays 1.
	if c := atomic.LoadInt32(&f.contacted); c != 1 {
		t.Fatalf("refused requests must not contact upstream, contacted=%d", c)
	}
	close(f.release)
	wg.Wait()
	mu.Lock()
	for _, c := range codes {
		if c != 200 {
			t.Fatalf("legal in-flight failed: %d", c)
		}
	}
	mu.Unlock()
	// After release: legal path works again.
	ok := f.callSync()
	if ok.Code != 200 {
		t.Fatalf("post-release legal read failed: %d", ok.Code)
	}
}
