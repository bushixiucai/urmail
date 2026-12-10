package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/dkimsign"
	"github.com/bushixiucai/urmail/internal/mailspam"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
)

type guardTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *guardTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *guardTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// newGuardedClient builds a PluginHookClient whose transport is controlled by
// fn and whose breaker/policy cache run on a fake clock.
func newGuardedClient(fn func(*http.Request) (*http.Response, error)) (*PluginHookClient, *guardTestClock) {
	clk := &guardTestClock{now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	c := NewPluginHookClient("http://plugin-host.invalid", "sec")
	c.httpClient = &http.Client{Transport: roundTripFunc(fn)}
	c.guard = breaker.NewHostGuard(breaker.Config{Now: clk.Now})
	return c, clk
}

func okHookResponse(body map[string]any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(raw)), Header: make(http.Header)}
}

func TestPluginHookClientBreakerOpensAndRecovers(t *testing.T) {
	var calls atomic.Int32
	var failing atomic.Bool
	failing.Store(true)
	c, clk := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		calls.Add(1)
		if failing.Load() {
			return nil, errors.New("connection refused")
		}
		return okHookResponse(map[string]any{"action": "allow"}), nil
	})

	for i := 0; i < 8; i++ {
		if _, err := c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); err == nil {
			t.Fatal("expected an error while the host is down")
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("breaker must open after 5 consecutive failures, host calls=%d", got)
	}
	if _, err := c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); !errors.Is(err, breaker.ErrOpen) {
		t.Fatalf("expected breaker.ErrOpen, got %v", err)
	}

	failing.Store(false)
	clk.Advance(31 * time.Second)
	if _, err := c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); err != nil {
		t.Fatalf("half-open probe against a healthy host must succeed: %v", err)
	}
	if _, err := c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{}); err != nil {
		t.Fatalf("breaker must be closed again: %v", err)
	}
}

func TestPluginHookClientNon2xxAndBadBodyCountAsFailures(t *testing.T) {
	var calls atomic.Int32
	c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
		if calls.Add(1)%2 == 0 {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{bad")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	for i := 0; i < 8; i++ {
		_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("non-2xx and parse failures must trip the breaker, host calls=%d", got)
	}
}

func TestPluginHookClientLearnsFailClosedPerStage(t *testing.T) {
	c, _ := newGuardedClient(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "smtp.inbound") {
			return okHookResponse(map[string]any{"action": "allow", "fail_closed": true}), nil
		}
		// An older host that does not report the flag leaves the cache untouched.
		return okHookResponse(map[string]any{"action": "allow"}), nil
	})
	if c.FailClosed("smtp.inbound@1") {
		t.Fatal("unknown stage must default to fail-open")
	}
	_, _ = c.InvokeHook(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	_, _ = c.InvokeHook(context.Background(), "message.before_store@1", plugingo.HookRequest{})
	if !c.FailClosed("smtp.inbound@1") {
		t.Fatal("fail_closed:true must be cached for the stage")
	}
	if c.FailClosed("message.before_store@1") {
		t.Fatal("stages that never reported fail_closed stay fail-open")
	}
}

func inboundTestRequest() mailspam.VerdictRequest {
	return mailspam.VerdictRequest{
		EnvelopeFrom: "sender@external.example",
		Recipients:   []string{"alice@example.test"},
		PeerAddr:     "127.0.0.1:41234",
		Headers:      []mailspam.Header{{Name: "From", Value: "sender@external.example"}},
		BodySample:   []byte("hello"),
	}
}

func TestInboundHandlerFailureSemantics(t *testing.T) {
	t.Run("never learned policy fails open", func(t *testing.T) {
		c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
			return nil, errors.New("refused")
		})
		resp := (&inboundHandler{hooks: c}).Decide(context.Background(), inboundTestRequest())
		if resp.TempFail || resp.Reject {
			t.Fatalf("unknown policy must fail open, got %+v", resp)
		}
	})

	t.Run("learned fail-closed defers with 451 on failure and when breaker is open", func(t *testing.T) {
		var calls atomic.Int32
		var down atomic.Bool
		c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			if down.Load() {
				return nil, errors.New("refused")
			}
			return okHookResponse(map[string]any{"action": "allow", "fail_closed": true}), nil
		})
		h := &inboundHandler{hooks: c}
		if resp := h.Decide(context.Background(), inboundTestRequest()); resp.TempFail {
			t.Fatalf("healthy host must not defer: %+v", resp)
		}
		down.Store(true)
		for i := 0; i < 8; i++ {
			resp := h.Decide(context.Background(), inboundTestRequest())
			if !resp.TempFail || !strings.HasPrefix(resp.TempFailReason, "451") {
				t.Fatalf("fail-closed stage must defer with 451, got %+v", resp)
			}
			if len(resp.DeleteHeaders) != 2 {
				t.Fatalf("forged headers must still be stripped on defer: %+v", resp)
			}
		}
		// 2 stages answered once while healthy (only smtp.inbound@1 learned);
		// afterwards the breaker caps the host calls.
		if got := calls.Load(); got > 2+5 {
			t.Fatalf("breaker must cap host calls, got %d", got)
		}
	})

	t.Run("fail-closed only for the stage that reported it", func(t *testing.T) {
		var down atomic.Bool
		c, _ := newGuardedClient(func(r *http.Request) (*http.Response, error) {
			if down.Load() {
				return nil, errors.New("refused")
			}
			// Only message.before_store@1 is fail-closed; smtp.inbound@1 is not.
			return okHookResponse(map[string]any{
				"action":      "allow",
				"fail_closed": strings.Contains(r.URL.Path, "message.before_store"),
			}), nil
		})
		h := &inboundHandler{hooks: c}
		_ = h.Decide(context.Background(), inboundTestRequest())
		down.Store(true)
		// smtp.inbound@1 fails open and continues; message.before_store@1 defers.
		resp := h.Decide(context.Background(), inboundTestRequest())
		if !resp.TempFail {
			t.Fatalf("fail-closed message.before_store@1 must defer, got %+v", resp)
		}
	})
}

func TestSignHandlerSubmissionFailureSemantics(t *testing.T) {
	req := mailspam.VerdictRequest{
		SASLUser:     "alice@example.test",
		EnvelopeFrom: "alice@example.test",
		Recipients:   []string{"bob@remote.test"},
		PeerAddr:     "127.0.0.1:41234",
		Headers: []mailspam.Header{
			{Name: "From", Value: "Alice <alice@example.test>"},
			{Name: "Subject", Value: "hello"},
		},
		FullBody: []byte("body\r\n"),
	}
	newHandler := func(c *PluginHookClient) *signHandler {
		return &signHandler{store: dkimsign.NewStore(t.TempDir(), "mail"), hooks: c}
	}

	t.Run("never learned policy fails open", func(t *testing.T) {
		c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
			return nil, errors.New("refused")
		})
		if resp := newHandler(c).Decide(context.Background(), req); resp.TempFail || resp.Reject {
			t.Fatalf("unknown policy must fail open, got %+v", resp)
		}
	})

	t.Run("learned fail-closed defers submission with 451", func(t *testing.T) {
		var down atomic.Bool
		c, _ := newGuardedClient(func(_ *http.Request) (*http.Response, error) {
			if down.Load() {
				return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			}
			return okHookResponse(map[string]any{"action": "allow", "fail_closed": true}), nil
		})
		h := newHandler(c)
		if resp := h.Decide(context.Background(), req); resp.TempFail {
			t.Fatalf("healthy host must not defer: %+v", resp)
		}
		down.Store(true)
		resp := h.Decide(context.Background(), req)
		if !resp.TempFail || !strings.HasPrefix(resp.TempFailReason, "451") {
			t.Fatalf("fail-closed submission stage must defer with 451, got %+v", resp)
		}
	})
}
