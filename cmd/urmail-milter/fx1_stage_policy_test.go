package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
)

// B2: cold start. With the cache empty and the host unreachable, a stage that
// the last authoritative snapshot said was fail-closed must defer with 451;
// a stage that is not on that list must pass. The snapshot never expires, so
// an unreachable host after a successful load never falls back to fail-open.

func TestColdStartFailClosedStageDefersWith451(t *testing.T) {
	c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})
	// Authoritative snapshot as if FetchStagePolicy had just succeeded.
	c.hostGuard().Policy.Replace([]string{"smtp.inbound@1"})

	resp := (&inboundHandler{hooks: c}).Decide(context.Background(), inboundTestRequest())
	if !resp.TempFail || !strings.HasPrefix(resp.TempFailReason, "451") {
		t.Fatalf("a fail-closed stage with an unreachable host must defer with 451, got %+v", resp)
	}
}

func TestColdStartWithoutFailClosedStagePasses(t *testing.T) {
	c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})
	c.hostGuard().Policy.Replace([]string{"smtp.submission@1"}) // not the inbound stage

	resp := (&inboundHandler{hooks: c}).Decide(context.Background(), inboundTestRequest())
	if resp.TempFail || resp.Reject {
		t.Fatalf("a stage that is not fail-closed must fail open, got %+v", resp)
	}
}

func TestStagePolicyNeverExpiresAfterLoad(t *testing.T) {
	c, clk := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})
	c.hostGuard().Policy.Replace([]string{"smtp.inbound@1"})

	// Advance well past any historical TTL; the stage must still be fail-closed.
	clk.Advance(24 * time.Hour)
	if !c.FailClosed("smtp.inbound@1") {
		t.Fatal("a loaded stage policy must never expire")
	}
	resp := (&inboundHandler{hooks: c}).Decide(context.Background(), inboundTestRequest())
	if !resp.TempFail {
		t.Fatalf("unreachable host after a never-expiring load must still defer, got %+v", resp)
	}
}

func TestFetchStagePolicyRejectsMissingMember(t *testing.T) {
	c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"other":[]}`)),
			Header:     make(http.Header),
		}, nil
	})
	if _, err := c.FetchStagePolicy(context.Background()); err == nil || !strings.Contains(err.Error(), "fail_closed_stages") {
		t.Fatalf("missing fail_closed_stages must be rejected, got %v", err)
	}

	c2, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"fail_closed_stages":["smtp.inbound@1"]}`)),
			Header:     make(http.Header),
		}, nil
	})
	stages, err := c2.FetchStagePolicy(context.Background())
	if err != nil || len(stages) != 1 || stages[0] != "smtp.inbound@1" {
		t.Fatalf("got stages=%v err=%v", stages, err)
	}
}

// H3: a 4xx must neither open the breaker nor close it; breakers are per stage.

func TestFourxxDoesNotTripOrHealTheBreaker(t *testing.T) {
	var calls atomic.Int32
	c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		if n <= 4 {
			return nil, errors.New("refused")
		}
		// An attacker-controlled 4xx between the 4th and 5th real failure must
		// not reset the consecutive-failure count, and must not itself count.
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	for i := 0; i < 4; i++ {
		_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	}
	// 4xx probe: ignored by ReportStatus.
	_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	// One more real failure must still be the 5th consecutive failure and open.
	c.httpClient = &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("refused")
	})}
	_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if _, err := c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); !errors.Is(err, breaker.ErrOpen) {
		t.Fatalf("breaker must open after 5 real failures ignoring the 4xx, got %v", err)
	}
}

func TestBreakersAreIsolatedPerStage(t *testing.T) {
	var inboundCalls, storeCalls atomic.Int32
	c, _ := newGuardedClient(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "smtp.inbound") {
			inboundCalls.Add(1)
			return nil, errors.New("refused")
		}
		storeCalls.Add(1)
		return okHookResponse(map[string]any{"action": "allow"}), nil
	})
	for i := 0; i < 8; i++ {
		_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	}
	if got := inboundCalls.Load(); got != 5 {
		t.Fatalf("inbound breaker must open after 5, calls=%d", got)
	}
	if _, err := c.InvokeHook(context.Background(), "message.before_store@1", plugingo.HookRequest{}); err != nil {
		t.Fatalf("a healthy stage must stay reachable while another is open: %v", err)
	}
	if storeCalls.Load() != 1 {
		t.Fatalf("store stage was never called")
	}
}
