package breaker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestBreakerOpensAfterThresholdAndRecovers(t *testing.T) {
	clk := newFakeClock()
	b := New(Config{Now: clk.Now})

	for i := 0; i < DefaultThreshold-1; i++ {
		if !b.Allow() {
			t.Fatalf("call %d rejected while closed", i)
		}
		b.Failure()
	}
	if b.State() != StateClosed {
		t.Fatalf("state = %v before threshold, want closed", b.State())
	}
	if !b.Allow() {
		t.Fatal("expected allow before threshold")
	}
	b.Failure()
	if b.State() != StateOpen {
		t.Fatalf("state = %v after threshold, want open", b.State())
	}
	if b.Allow() {
		t.Fatal("open breaker must reject")
	}

	clk.Advance(DefaultOpenFor - time.Second)
	if b.Allow() {
		t.Fatal("breaker must stay open until window elapses")
	}

	clk.Advance(2 * time.Second)
	if b.State() != StateHalfOpen {
		t.Fatalf("state = %v, want half_open", b.State())
	}
	if !b.Allow() {
		t.Fatal("half-open must admit one probe")
	}
	if b.Allow() {
		t.Fatal("half-open must admit only one probe at a time")
	}
	b.Success()
	if b.State() != StateClosed || !b.Allow() {
		t.Fatalf("successful probe must close the breaker (state=%v)", b.State())
	}
}

func TestBreakerFailedProbeReopens(t *testing.T) {
	clk := newFakeClock()
	b := New(Config{Threshold: 2, OpenFor: 10 * time.Second, Now: clk.Now})
	b.Failure()
	b.Failure()
	clk.Advance(11 * time.Second)
	if !b.Allow() {
		t.Fatal("probe should be admitted")
	}
	b.Failure()
	if b.Allow() {
		t.Fatal("failed probe must re-open the breaker")
	}
	clk.Advance(11 * time.Second)
	if !b.Allow() {
		t.Fatal("second probe should be admitted after another window")
	}
}

func TestBreakerSuccessResetsConsecutiveCount(t *testing.T) {
	b := New(Config{Threshold: 3})
	b.Failure()
	b.Failure()
	b.Success()
	b.Failure()
	b.Failure()
	if b.State() != StateClosed {
		t.Fatal("non-consecutive failures must not open the breaker")
	}
}

func TestBreakerLeakedProbeIsSuperseded(t *testing.T) {
	clk := newFakeClock()
	b := New(Config{Threshold: 1, OpenFor: 5 * time.Second, Now: clk.Now})
	b.Failure()
	clk.Advance(6 * time.Second)
	if !b.Allow() {
		t.Fatal("probe should be admitted")
	}
	// Probe outcome never reported.
	if b.Allow() {
		t.Fatal("second probe must wait")
	}
	clk.Advance(6 * time.Second)
	if !b.Allow() {
		t.Fatal("leaked probe must not wedge the breaker shut")
	}
}

func TestBreakerForgetReleasesProbeSlot(t *testing.T) {
	clk := newFakeClock()
	b := New(Config{Threshold: 1, OpenFor: 5 * time.Second, Now: clk.Now})
	b.Failure()
	clk.Advance(6 * time.Second)
	if !b.Allow() {
		t.Fatal("probe should be admitted")
	}
	b.Forget()
	if !b.Allow() {
		t.Fatal("Forget must release the probe slot")
	}
}

func TestBreakerDoAndNil(t *testing.T) {
	b := New(Config{Threshold: 1})
	boom := errors.New("boom")
	if err := b.Do(func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("Do err = %v, want boom", err)
	}
	ran := false
	if err := b.Do(func() error { ran = true; return nil }); !errors.Is(err, ErrOpen) || ran {
		t.Fatalf("Do on open breaker = (%v, ran=%v), want ErrOpen without running", err, ran)
	}

	var nilB *Breaker
	if !nilB.Allow() || nilB.State() != StateClosed {
		t.Fatal("nil breaker must behave as always closed")
	}
	nilB.Failure()
	nilB.Success()
	nilB.Forget()
}

func TestBreakerConcurrent(t *testing.T) {
	b := New(Config{Threshold: 50})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if b.Allow() {
					if (i+j)%3 == 0 {
						b.Failure()
					} else {
						b.Success()
					}
				}
				_ = b.State()
			}
		}(i)
	}
	wg.Wait()
}

func TestGroupIsolatesKeysAndBoundsSize(t *testing.T) {
	g := NewGroup(Config{Threshold: 1}, 2)
	g.Get("a").Failure()
	if g.Get("a").Allow() {
		t.Fatal("breaker a should be open")
	}
	if !g.Get("b").Allow() {
		t.Fatal("breaker b must be independent of a")
	}
	// Third distinct key falls into the shared overflow breaker.
	over := g.Get("c")
	if over != g.Get("d") {
		t.Fatal("keys beyond the bound must share the overflow breaker")
	}
	var nilG *Group
	if !nilG.Get("x").Allow() {
		t.Fatal("nil group must yield an always-allow breaker")
	}
}

func TestHostGuardLearnIgnoresUnknownFlag(t *testing.T) {
	g := NewHostGuard(Config{})
	yes, no := true, false
	g.Learn("smtp.inbound@1", &yes)
	g.Learn("smtp.inbound@1", nil)
	if !g.FailClosed("smtp.inbound@1") {
		t.Fatal("nil flag must not overwrite the learned value")
	}
	g.Learn("smtp.inbound@1", &no)
	if g.FailClosed("smtp.inbound@1") {
		t.Fatal("explicit false must overwrite")
	}
	var nilG *HostGuard
	nilG.Learn("x", &yes)
	if nilG.FailClosed("x") {
		t.Fatal("nil guard is fail-open")
	}
}

func TestStagePolicyCache(t *testing.T) {
	clk := newFakeClock()
	c := NewStagePolicyCache(clk.Now)

	if c.FailClosed("smtp.inbound@1") {
		t.Fatal("unknown stage must default to fail-open")
	}
	c.Learn("smtp.inbound@1", true)
	if !c.FailClosed("smtp.inbound@1") {
		t.Fatal("learned fail-closed value must be returned")
	}
	if c.FailClosed("auth.before_login@1") {
		t.Fatal("stages are independent")
	}
	c.Learn("smtp.inbound@1", false)
	if c.FailClosed("smtp.inbound@1") {
		t.Fatal("latest value wins")
	}

	var nilC *StagePolicyCache
	nilC.Learn("x", true)
	nilC.Replace([]string{"x"})
	if nilC.FailClosed("x") || nilC.Synced() || nilC.FailClosedStages() != nil {
		t.Fatal("nil cache must be fail-open")
	}
}

// B2: a learned/loaded value never expires. A TTL used to turn a protected
// stage back into fail-open after 24h of host downtime, exactly when it matters.
func TestStagePolicyCacheNeverExpires(t *testing.T) {
	clk := newFakeClock()
	c := NewStagePolicyCache(clk.Now)
	c.Learn("smtp.inbound@1", true)
	c.Replace([]string{"message.before_store@1"})
	c.Learn("smtp.submission@1", true)

	clk.Advance(30 * 24 * time.Hour)
	for _, stage := range []string{"smtp.submission@1", "message.before_store@1"} {
		if !c.FailClosed(stage) {
			t.Fatalf("%s must still be fail-closed after a month without refresh", stage)
		}
	}
}

func TestStagePolicyCacheReplaceIsAuthoritativeSnapshot(t *testing.T) {
	clk := newFakeClock()
	c := NewStagePolicyCache(clk.Now)
	if c.Synced() {
		t.Fatal("fresh cache has no snapshot")
	}
	c.Replace([]string{"smtp.inbound@1", "message.before_store@1", ""})
	if !c.Synced() {
		t.Fatal("Replace must mark the cache synced")
	}
	if got := c.FailClosedStages(); len(got) != 2 || got[0] != "message.before_store@1" || got[1] != "smtp.inbound@1" {
		t.Fatalf("snapshot stages = %v", got)
	}

	// A newer snapshot relaxes stages that are no longer protected (plugin
	// disabled / uninstalled) and keeps the rest.
	clk.Advance(time.Minute)
	c.Replace([]string{"smtp.inbound@1"})
	if !c.FailClosed("smtp.inbound@1") || c.FailClosed("message.before_store@1") {
		t.Fatalf("Replace must overwrite: %v", c.FailClosedStages())
	}

	// A host-reported flag newer than the snapshot wins for that stage.
	c.Learn("smtp.inbound@1", false)
	if c.FailClosed("smtp.inbound@1") {
		t.Fatal("latest write wins over an older snapshot")
	}
	// An empty snapshot is a valid answer: nothing is fail-closed.
	c.Replace(nil)
	if len(c.FailClosedStages()) != 0 {
		t.Fatal("empty snapshot must clear all stages")
	}
}

func TestRefreshStagePolicyKeepsLastValueOnFailure(t *testing.T) {
	c := NewStagePolicyCache(nil)
	if err := RefreshStagePolicy(context.Background(), c, func(context.Context) ([]string, error) {
		return []string{"smtp.inbound@1"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !c.FailClosed("smtp.inbound@1") {
		t.Fatal("snapshot not installed")
	}
	boom := errors.New("db down")
	if err := RefreshStagePolicy(context.Background(), c, func(context.Context) ([]string, error) {
		return nil, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("expected the fetch error, got %v", err)
	}
	if !c.FailClosed("smtp.inbound@1") {
		t.Fatal("a failed refresh must keep the previous snapshot")
	}
}

func TestRunStagePolicyRefresherLoadsImmediatelyAndPolls(t *testing.T) {
	c := NewStagePolicyCache(nil)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunStagePolicyRefresher(ctx, c, func(context.Context) ([]string, error) {
			n := calls.Add(1)
			if n == 1 {
				return nil, errors.New("not ready yet")
			}
			return []string{"smtp.inbound@1"}, nil
		}, 10*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !c.FailClosed("smtp.inbound@1") {
		if time.Now().After(deadline) {
			t.Fatal("refresher never installed a snapshot after the first failure")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !c.Synced() {
		t.Fatal("cache must be synced")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("refresher must stop with its context")
	}
}

// H3: only 5xx and transport failures trip a breaker; 4xx never does.
func TestBreakerReportStatusIgnores4xx(t *testing.T) {
	b := New(Config{Threshold: 2})
	for i := 0; i < 50; i++ {
		if !b.Allow() {
			t.Fatal("4xx responses must never open the breaker")
		}
		for _, code := range []int{400, 401, 403, 404, 413, 429} {
			if b.ReportStatus(code) {
				t.Fatalf("status %d must not count as a host failure", code)
			}
		}
	}
	if b.State() != StateClosed {
		t.Fatalf("breaker must stay closed, got %s", b.State())
	}
	if !b.ReportStatus(502) || !b.ReportStatus(500) {
		t.Fatal("5xx must count as failures")
	}
	if b.State() != StateOpen {
		t.Fatalf("two 5xx must open a threshold-2 breaker, got %s", b.State())
	}
}

func TestBreakerReportStatusDoesNotLetA4xxProbeCloseOrReopen(t *testing.T) {
	clk := newFakeClock()
	b := New(Config{Threshold: 1, OpenFor: time.Minute, Now: clk.Now})
	b.Failure() // open
	clk.Advance(2 * time.Minute)
	if !b.Allow() {
		t.Fatal("half-open probe expected")
	}
	b.ReportStatus(404) // attacker-triggerable answer: neither success nor failure
	if b.State() != StateHalfOpen {
		t.Fatalf("a 4xx probe must leave the breaker half-open, got %s", b.State())
	}
	if !b.Allow() {
		t.Fatal("a 4xx probe must release the probe slot")
	}
	b.Success()
	if b.State() != StateClosed {
		t.Fatalf("a real success must close it, got %s", b.State())
	}
}

func TestBreakerReportError(t *testing.T) {
	b := New(Config{Threshold: 2})
	b.ReportError(nil)
	b.ReportError(context.Canceled)
	b.ReportError(fmt.Errorf("wrapped: %w", context.Canceled))
	if b.State() != StateClosed {
		t.Fatal("cancellation and nil must not count")
	}
	b.ReportError(context.DeadlineExceeded)
	b.ReportError(errors.New("connection refused"))
	if b.State() != StateOpen {
		t.Fatalf("timeouts and transport errors must count, got %s", b.State())
	}
}

// H3: breakers are per stage, so failures on one stage never shut out another.
func TestHostGuardBreakersAreIsolatedPerStage(t *testing.T) {
	g := NewHostGuard(Config{Threshold: 2})
	bad := g.BreakerFor("message.before_store@1")
	bad.Failure()
	bad.Failure()
	if g.BreakerFor("message.before_store@1").Allow() {
		t.Fatal("the failing stage's breaker must be open")
	}
	if !g.BreakerFor("smtp.inbound@1").Allow() {
		t.Fatal("another stage must be unaffected")
	}
	if g.BreakerFor("smtp.inbound@1") != g.BreakerFor("smtp.inbound@1") {
		t.Fatal("the same stage must reuse its breaker")
	}
	var nilG *HostGuard
	if !nilG.BreakerFor("x").Allow() {
		t.Fatal("nil guard must always allow")
	}
}
