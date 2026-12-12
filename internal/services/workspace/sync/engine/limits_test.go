package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
)

func TestItemRetryDelayBounds(t *testing.T) {
	hi := func() float64 { return 0.999999 }
	zero := func() float64 { return 0 }
	cases := []struct {
		attempts int
		ceiling  time.Duration
	}{{1, 30 * time.Second}, {2, time.Minute}, {3, 2 * time.Minute}, {6, 16 * time.Minute}, {8, time.Hour}, {20, time.Hour}}
	for _, c := range cases {
		got := ItemRetryDelay(c.attempts, hi)
		if got > c.ceiling || got < c.ceiling-time.Second {
			t.Fatalf("attempts=%d ceiling %v got %v", c.attempts, c.ceiling, got)
		}
		if d := ItemRetryDelay(c.attempts, zero); d != time.Second {
			t.Fatalf("full jitter floor must be 1s, got %v", d)
		}
	}
}

func TestLinkBackoffBounds(t *testing.T) {
	mid := func() float64 { return 0.5 }
	if got := LinkBackoff(1, mid); got != time.Minute {
		t.Fatalf("first failure %v", got)
	}
	if got := LinkBackoff(3, mid); got != 4*time.Minute {
		t.Fatalf("third failure %v", got)
	}
	if got := LinkBackoff(50, func() float64 { return 0.999999 }); got > 6*time.Hour || got < 5*time.Hour {
		t.Fatalf("capped near 6h (±20%%), got %v", got)
	}
}

func TestCapRetryAfter(t *testing.T) {
	if CapRetryAfter(48*time.Hour) != 6*time.Hour || CapRetryAfter(time.Minute) != time.Minute {
		t.Fatal("Retry-After must be capped at 6h only")
	}
}

func TestMassDeleteThresholds(t *testing.T) {
	m := MassDelete{Percent: 20, Floor: 10, DailyCap: 50}
	if m.Threshold(20) != 10 || m.Threshold(100) != 20 || m.Threshold(1000) != 200 {
		t.Fatalf("threshold = max(floor, pct): %d %d %d", m.Threshold(20), m.Threshold(100), m.Threshold(1000))
	}
	// 出站：单次与日上限。
	if got := m.OutboundAllowed(100, 0, 0); got != 20 {
		t.Fatalf("run cap: %d", got)
	}
	if got := m.OutboundAllowed(1000, 0, 40); got != 10 {
		t.Fatalf("daily cap leaves 10, got %d", got)
	}
	if got := m.OutboundAllowed(1000, 0, 60); got != 0 {
		t.Fatalf("over daily cap, got %d", got)
	}
	// 入站：超阈值 / 完整列表缺失 ≥ 50%。
	if m.InboundMassDelete(1, 100, true) {
		t.Fatal("one deletion is fine")
	}
	if !m.InboundMassDelete(25, 100, false) {
		t.Fatal("above threshold must trip")
	}
	if !m.InboundMassDelete(10, 20, true) {
		t.Fatal("complete listing missing half must trip")
	}
	if m.InboundMassDelete(8, 20, true) {
		t.Fatal("8 of 20 under floor and under 50%")
	}
}

func TestOpsWindow(t *testing.T) {
	w := NewOpsWindow(120, time.Minute)
	now := t0
	for i := range 120 {
		if !w.Allow(now) {
			t.Fatalf("op %d denied", i)
		}
	}
	if w.Allow(now) {
		t.Fatal("121st op in a minute must be denied")
	}
	if !w.Allow(now.Add(61 * time.Second)) {
		t.Fatal("window should have slid")
	}
	w.SetLimit(500)
	w.SetLimit(10)
	if w.limit != 10 {
		t.Fatal("limit can be lowered")
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
	return nil
}

func TestHostLimiterTokenBucketAndConcurrency(t *testing.T) {
	clk := &fakeClock{t: t0}
	l := NewHostLimiter(HostLimitConfig{RPS: 4, Burst: 10, Concurrency: 2, Now: clk.Now, Sleep: clk.Sleep})
	ctx := context.Background()
	start := clk.Now()
	// 突发 10 次不等待。
	for range 10 {
		rel, err := l.Acquire(ctx, "h")
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	if clk.Now().Sub(start) != 0 {
		t.Fatalf("burst should not wait, waited %v", clk.Now().Sub(start))
	}
	// 第 11~14 次按 4 rps 排队：共约 1 秒。
	for range 4 {
		rel, err := l.Acquire(ctx, "h")
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	waited := clk.Now().Sub(start)
	if waited < 900*time.Millisecond || waited > 1200*time.Millisecond {
		t.Fatalf("4 extra tokens at 4rps ≈ 1s, got %v", waited)
	}
	// 其他主机不受影响。
	before := clk.Now()
	rel, _ := l.Acquire(ctx, "other")
	rel()
	if clk.Now() != before {
		t.Fatal("hosts must be independent")
	}
	// 并发上限 2：第三个获取者在 release 之前拿不到。
	lim := NewHostLimiter(HostLimitConfig{RPS: 1000, Burst: 1000, Concurrency: 2})
	r1, _ := lim.Acquire(ctx, "c")
	r2, _ := lim.Acquire(ctx, "c")
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := lim.Acquire(cctx, "c"); err == nil {
		t.Fatal("third concurrent acquire must block until release")
	}
	r1()
	r3, err := lim.Acquire(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	r3()
	r2()
}

func TestHostLimiterPenalize(t *testing.T) {
	clk := &fakeClock{t: t0}
	l := NewHostLimiter(HostLimitConfig{Now: clk.Now, Sleep: clk.Sleep})
	l.Penalize("h", 30*time.Second)
	start := clk.Now()
	rel, err := l.Acquire(context.Background(), "h")
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if clk.Now().Sub(start) < 30*time.Second {
		t.Fatalf("penalty must delay acquire, waited %v", clk.Now().Sub(start))
	}
}

func TestBreakerSetTrips(t *testing.T) {
	var trips atomic.Int32
	s := NewBreakerSet(breaker.Config{Threshold: 3, OpenFor: time.Minute}, func(string) { trips.Add(1) })
	for range 5 {
		s.Failure("host:x")
	}
	if s.Get("host:x").Allow() {
		t.Fatal("breaker must be open after threshold failures")
	}
	if !s.Get("host:y").Allow() {
		t.Fatal("breakers are per key")
	}
	if trips.Load() != 1 {
		t.Fatalf("onTrip fires once per opening, got %d", trips.Load())
	}
}

func TestNextFlipPingPong(t *testing.T) {
	var cnt int
	var ws *time.Time
	origin := "remote"
	now := t0
	tripped := false
	for i := range 6 {
		next := "local"
		if origin == "local" {
			next = "remote"
		}
		cnt, ws, tripped = NextFlip(origin, next, cnt, ws, now.Add(time.Duration(i)*time.Minute))
		origin = next
		if tripped && i != 5 {
			t.Fatalf("tripped too early at flip %d", i+1)
		}
	}
	if !tripped || cnt != 6 {
		t.Fatalf("6 flips inside 30 min must trip, cnt=%d tripped=%v", cnt, tripped)
	}
	// 窗口过期后重新计数。
	cnt, ws, tripped = NextFlip("remote", "local", 5, ws, now.Add(2*time.Hour))
	if tripped || cnt != 1 {
		t.Fatalf("expired window restarts the count: cnt=%d tripped=%v", cnt, tripped)
	}
	// origin 不变不计数。
	if c, _, tr := NextFlip("local", "local", 3, ws, now); c != 3 || tr {
		t.Fatal("same origin must not count")
	}
}
