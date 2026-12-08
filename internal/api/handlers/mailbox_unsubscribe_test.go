package handlers

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestIsPrivateOrBlockedIP_RFC6890(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"0.1.2.3",
		"10.0.0.1",
		"100.64.0.1",
		"127.0.0.1",
		"169.254.169.254",
		"172.16.0.1",
		"192.0.0.1",
		"192.0.2.1",
		"192.88.99.1",
		"192.168.1.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::",
		"::1",
		"fe80::1",
		"fc00::1",
		"2001:db8::1",
		"::ffff:127.0.0.1",
		"::ffff:0.0.0.1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if !isPrivateOrBlockedIP(ip) {
			t.Errorf("expected %s to be blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if isPrivateOrBlockedIP(ip) {
			t.Errorf("expected %s to be allowed", s)
		}
	}
}

func TestUnsubscribeMessage_PortAndRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	unsubscribeLimiter.mu.Lock()
	unsubscribeLimiter.buckets = make(map[int64]unsubscribeRateBucket)
	unsubscribeLimiter.mu.Unlock()

	h := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{}, Sessions: &fakeMailboxSessions{}}
	r := gin.New()
	r.POST("/unsubscribe", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 99, Address: "u@example.com"})
		h.UnsubscribeMessage(c)
	})

	// Non-80/443 port must be rejected with 400.
	reqPort := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/unsubscribe", strings.NewReader(`{"url":"https://example.com:8443/unsub"}`))
	reqPort.Header.Set("Content-Type", "application/json")
	recPort := httptest.NewRecorder()
	r.ServeHTTP(recPort, reqPort)
	if recPort.Code != http.StatusBadRequest {
		t.Fatalf("non-80/443 port: got %d, want 400", recPort.Code)
	}

	// Exhaust rate limit.
	for i := 0; i < unsubscribeRateLimitMax-1; i++ {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/unsubscribe", strings.NewReader(`{"url":"https://127.0.0.1/unsub"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
	}
	reqRL := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/unsubscribe", strings.NewReader(`{"url":"https://127.0.0.1/unsub"}`))
	reqRL.Header.Set("Content-Type", "application/json")
	recRL := httptest.NewRecorder()
	r.ServeHTTP(recRL, reqRL)
	if recRL.Code != http.StatusTooManyRequests {
		t.Fatalf("after rate limit: got %d, want 429 (time=%v)", recRL.Code, time.Now())
	}
}
