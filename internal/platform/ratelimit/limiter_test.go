package ratelimit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/problem"
)

func TestCredentialLimitHit(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	limiter := NewDualLimiter(Config{
		CredentialLimit: 2,
		TenantLimit:     10,
		Window:          time.Minute,
		Clock:           func() time.Time { return now },
	})

	for i := 0; i < 2; i++ {
		res := limiter.Allow("cred-1", "tenant-1")
		if !res.Allowed {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}

	blocked := limiter.Allow("cred-1", "tenant-1")
	if blocked.Allowed {
		t.Fatal("3rd request for cred-1 should be rate-limited")
	}
	if blocked.Dimension != DimensionCredential {
		t.Fatalf("expected DimensionCredential, got %q", blocked.Dimension)
	}
	if blocked.RetryAfterSeconds < 1 {
		t.Fatalf("expected RetryAfterSeconds >= 1, got %d", blocked.RetryAfterSeconds)
	}

	// A different credential on the same tenant should still succeed because
	// the rejected request must not drain the tenant bucket.
	other := limiter.Allow("cred-2", "tenant-1")
	if !other.Allowed {
		t.Fatal("cred-2 on tenant-1 should still be allowed")
	}

	// Advance clock by 1 minute: cred-1 should be replenished.
	now = now.Add(time.Minute)
	afterReset := limiter.Allow("cred-1", "tenant-1")
	if !afterReset.Allowed {
		t.Fatal("cred-1 should be allowed after window replenishment")
	}
}

func TestTenantLimitHitAcrossMultipleCredentials(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	limiter := NewDualLimiter(Config{
		CredentialLimit: 5,
		TenantLimit:     3,
		Window:          time.Minute,
		Clock:           func() time.Time { return now },
	})

	// Three different credentials each consume 1 token from tenant-42 (limit 3).
	for _, cred := range []string{"cred-a", "cred-b", "cred-c"} {
		res := limiter.Allow(cred, "tenant-42")
		if !res.Allowed {
			t.Fatalf("request from %s should be allowed", cred)
		}
	}

	// A fourth credential under tenant-42 must hit the tenant limit.
	blocked := limiter.Allow("cred-d", "tenant-42")
	if blocked.Allowed {
		t.Fatal("4th request for tenant-42 should be blocked by tenant limit")
	}
	if blocked.Dimension != DimensionTenant {
		t.Fatalf("expected DimensionTenant, got %q", blocked.Dimension)
	}
	if blocked.Limit != 3 || blocked.Remaining != 0 {
		t.Fatalf("unexpected limit/remaining: %+v", blocked)
	}

	// Another tenant remains unaffected.
	otherTenant := limiter.Allow("cred-d", "tenant-99")
	if !otherTenant.Allowed {
		t.Fatal("tenant-99 should not be affected by tenant-42 limit")
	}
}

func TestGinMiddlewareHeadersAndProblem429(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	limiter := NewDualLimiter(Config{
		CredentialLimit: 2,
		TenantLimit:     5,
		Window:          time.Minute,
		Clock:           func() time.Time { return now },
	})

	r := gin.New()
	r.Use(limiter.GinMiddleware(func(c *gin.Context) (string, string) {
		return c.GetHeader("X-Cred"), c.GetHeader("X-Tenant")
	}))
	r.GET("/api/open/v1/domains", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// 1st request -> 200 OK, Remaining=1
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/domains", nil)
	req1.Header.Set("X-Cred", "urk_abc")
	req1.Header.Set("X-Tenant", "10")
	r.ServeHTTP(w1, req1)

	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w1.Code)
	}
	if got := w1.Header().Get("RateLimit-Limit"); got != "2" {
		t.Fatalf("expected RateLimit-Limit=2, got %q", got)
	}
	if got := w1.Header().Get("RateLimit-Remaining"); got != "1" {
		t.Fatalf("expected RateLimit-Remaining=1, got %q", got)
	}
	if got := w1.Header().Get("RateLimit-Reset"); got == "" {
		t.Fatal("expected non-empty RateLimit-Reset header")
	}

	// 2nd request -> 200 OK, Remaining=0
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/domains", nil)
	req2.Header.Set("X-Cred", "urk_abc")
	req2.Header.Set("X-Tenant", "10")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 on 2nd request, got %d", w2.Code)
	}
	if got := w2.Header().Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("expected RateLimit-Remaining=0, got %q", got)
	}

	// 3rd request -> 429 Too Many Requests with RFC 9457 Problem JSON and Retry-After
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/domains", nil)
	req3.Header.Set("X-Cred", "urk_abc")
	req3.Header.Set("X-Tenant", "10")
	r.ServeHTTP(w3, req3)

	if w3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", w3.Code)
	}
	if ct := w3.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Fatalf("expected Content-Type %q, got %q", problem.ContentType, ct)
	}
	retryAfter, err := strconv.Atoi(w3.Header().Get("Retry-After"))
	if err != nil || retryAfter < 1 {
		t.Fatalf("expected Retry-After >= 1, got %q (err=%v)", w3.Header().Get("Retry-After"), err)
	}
	if got := w3.Header().Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("expected RateLimit-Remaining=0 on 429, got %q", got)
	}

	var p problem.Problem
	if err := json.Unmarshal(w3.Body.Bytes(), &p); err != nil {
		t.Fatalf("unmarshal problem JSON: %v", err)
	}
	if p.Status != http.StatusTooManyRequests || p.Code != "RATE_LIMIT_EXCEEDED" {
		t.Fatalf("unexpected problem payload: %+v", p)
	}
	if p.Instance != "/api/open/v1/domains" {
		t.Fatalf("expected instance /api/open/v1/domains, got %q", p.Instance)
	}
}

func TestDualLimiterConcurrentAccess(t *testing.T) {
	limiter := NewDualLimiter(Config{
		CredentialLimit: 50,
		TenantLimit:     60,
		Window:          time.Minute,
	})

	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0

	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := limiter.Allow("cred-concurrent", "tenant-concurrent")
			if res.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if allowed != 50 {
		t.Fatalf("expected exactly 50 allowed requests under concurrency, got %d", allowed)
	}
}
