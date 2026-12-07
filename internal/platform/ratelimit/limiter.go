// Package ratelimit implements a dual-dimension (per-credential and per-tenant)
// rate limiter with Gin middleware and RFC 9457 Too Many Requests responses.
package ratelimit

import (
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/problem"
)

// Dimension identifies which rate-limit dimension constrained a request.
type Dimension string

// Supported rate-limit dimensions.
const (
	DimensionCredential Dimension = "credential"
	DimensionTenant     Dimension = "tenant"
)

// Config configures the dual-dimension token-bucket rate limiter.
type Config struct {
	// CredentialLimit is the maximum requests per Window allowed for a single credential.
	// Values <= 0 disable the per-credential limit.
	CredentialLimit int
	// TenantLimit is the maximum requests per Window allowed across all credentials of a tenant.
	// Values <= 0 disable the per-tenant limit.
	TenantLimit int
	// Window is the replenishment period for both buckets (defaults to 1 minute).
	Window time.Duration
	// Clock optionally overrides time.Now for deterministic testing.
	Clock func() time.Time
}

// Result describes the outcome of a dual-dimension rate-limit check.
type Result struct {
	Allowed           bool
	Limit             int
	Remaining         int
	ResetSeconds      int
	RetryAfterSeconds int
	Dimension         Dimension
}

type bucket struct {
	tokens     float64
	lastRefill time.Time
}

type bucketState struct {
	dim          Dimension
	limit        int
	remaining    int
	resetSeconds int
	retryAfter   int
	allowed      bool
}

// DualLimiter enforces both per-credential and per-tenant rate limits atomically.
type DualLimiter struct {
	mu            sync.Mutex
	credLimit     int
	tenantLimit   int
	window        time.Duration
	now           func() time.Time
	credBuckets   map[string]*bucket
	tenantBuckets map[string]*bucket
}

// NewDualLimiter constructs a DualLimiter with the provided configuration.
func NewDualLimiter(cfg Config) *DualLimiter {
	window := cfg.Window
	if window <= 0 {
		window = time.Minute
	}
	now := cfg.Clock
	if now == nil {
		now = time.Now
	}
	return &DualLimiter{
		credLimit:     cfg.CredentialLimit,
		tenantLimit:   cfg.TenantLimit,
		window:        window,
		now:           now,
		credBuckets:   make(map[string]*bucket),
		tenantBuckets: make(map[string]*bucket),
	}
}

// Allow checks both the credential and tenant buckets for the given keys.
// Tokens are only consumed when every active dimension permits the request.
func (l *DualLimiter) Allow(credentialKey, tenantKey string) Result {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	var credBucket, tenantBucket *bucket
	var credState, tenantState bucketState
	hasCred := credentialKey != "" && l.credLimit > 0
	hasTenant := tenantKey != "" && l.tenantLimit > 0

	if hasCred {
		credBucket = l.getOrCreateBucket(l.credBuckets, credentialKey, l.credLimit, now)
		credState = evaluateBucket(DimensionCredential, credBucket, l.credLimit, l.window, now)
	}
	if hasTenant {
		tenantBucket = l.getOrCreateBucket(l.tenantBuckets, tenantKey, l.tenantLimit, now)
		tenantState = evaluateBucket(DimensionTenant, tenantBucket, l.tenantLimit, l.window, now)
	}

	if hasCred && !credState.allowed {
		return Result{
			Allowed:           false,
			Limit:             credState.limit,
			Remaining:         0,
			ResetSeconds:      credState.resetSeconds,
			RetryAfterSeconds: credState.retryAfter,
			Dimension:         DimensionCredential,
		}
	}
	if hasTenant && !tenantState.allowed {
		return Result{
			Allowed:           false,
			Limit:             tenantState.limit,
			Remaining:         0,
			ResetSeconds:      tenantState.resetSeconds,
			RetryAfterSeconds: tenantState.retryAfter,
			Dimension:         DimensionTenant,
		}
	}

	// Both active dimensions allow the request; consume one token from each.
	if hasCred {
		credBucket.tokens -= 1.0
		credState = stateAfterConsume(DimensionCredential, credBucket, l.credLimit, l.window)
	}
	if hasTenant {
		tenantBucket.tokens -= 1.0
		tenantState = stateAfterConsume(DimensionTenant, tenantBucket, l.tenantLimit, l.window)
	}

	switch {
	case hasCred && hasTenant:
		tightest := credState
		if tenantState.remaining < credState.remaining {
			tightest = tenantState
		}
		return Result{
			Allowed:      true,
			Limit:        tightest.limit,
			Remaining:    tightest.remaining,
			ResetSeconds: tightest.resetSeconds,
			Dimension:    tightest.dim,
		}
	case hasCred:
		return Result{
			Allowed:      true,
			Limit:        credState.limit,
			Remaining:    credState.remaining,
			ResetSeconds: credState.resetSeconds,
			Dimension:    DimensionCredential,
		}
	case hasTenant:
		return Result{
			Allowed:      true,
			Limit:        tenantState.limit,
			Remaining:    tenantState.remaining,
			ResetSeconds: tenantState.resetSeconds,
			Dimension:    DimensionTenant,
		}
	default:
		return Result{Allowed: true}
	}
}

func (l *DualLimiter) getOrCreateBucket(m map[string]*bucket, key string, limit int, now time.Time) *bucket {
	b, ok := m[key]
	if !ok {
		b = &bucket{
			tokens:     float64(limit),
			lastRefill: now,
		}
		m[key] = b
		return b
	}
	elapsed := now.Sub(b.lastRefill)
	if elapsed > 0 {
		refillRate := float64(limit) / l.window.Seconds()
		b.tokens = math.Min(float64(limit), b.tokens+elapsed.Seconds()*refillRate)
		b.lastRefill = now
	}
	return b
}

func evaluateBucket(dim Dimension, b *bucket, limit int, window time.Duration, _ time.Time) bucketState {
	refillRate := float64(limit) / window.Seconds()
	if b.tokens >= 1.0 {
		return bucketState{
			dim:     dim,
			limit:   limit,
			allowed: true,
		}
	}
	deficit := 1.0 - b.tokens
	retryAfter := int(math.Ceil(deficit / refillRate))
	if retryAfter < 1 {
		retryAfter = 1
	}
	fullDeficit := float64(limit) - b.tokens
	resetSec := int(math.Ceil(fullDeficit / refillRate))
	if resetSec < 1 {
		resetSec = 1
	}
	return bucketState{
		dim:          dim,
		limit:        limit,
		remaining:    0,
		resetSeconds: resetSec,
		retryAfter:   retryAfter,
		allowed:      false,
	}
}

func stateAfterConsume(dim Dimension, b *bucket, limit int, window time.Duration) bucketState {
	refillRate := float64(limit) / window.Seconds()
	remaining := int(math.Floor(b.tokens))
	if remaining < 0 {
		remaining = 0
	}
	fullDeficit := float64(limit) - b.tokens
	resetSec := int(math.Ceil(fullDeficit / refillRate))
	if resetSec < 0 {
		resetSec = 0
	}
	return bucketState{
		dim:          dim,
		limit:        limit,
		remaining:    remaining,
		resetSeconds: resetSec,
		allowed:      true,
	}
}

// KeyFunc extracts the credential and tenant rate-limit keys from a Gin request.
type KeyFunc func(c *gin.Context) (credentialKey string, tenantKey string)

// GinMiddleware enforces dual-dimension rate limiting, sets RateLimit-* headers,
// and writes an RFC 9457 429 Too Many Requests response when a limit is exceeded.
func (l *DualLimiter) GinMiddleware(extract KeyFunc) gin.HandlerFunc {
	if extract == nil {
		extract = defaultKeyExtractor
	}
	return func(c *gin.Context) {
		credKey, tenantKey := extract(c)
		res := l.Allow(credKey, tenantKey)

		if res.Limit > 0 {
			c.Header("RateLimit-Limit", strconv.Itoa(res.Limit))
			c.Header("RateLimit-Remaining", strconv.Itoa(res.Remaining))
			c.Header("RateLimit-Reset", strconv.Itoa(res.ResetSeconds))
		}

		if !res.Allowed {
			retryAfter := res.RetryAfterSeconds
			if retryAfter < 1 {
				retryAfter = 1
			}
			c.Header("Retry-After", strconv.Itoa(retryAfter))

			detail := fmt.Sprintf("rate limit exceeded for %s dimension", res.Dimension)
			p := problem.TooManyRequests("RATE_LIMIT_EXCEEDED", "Too Many Requests", detail)
			if c.Request != nil && c.Request.URL != nil {
				p = p.WithInstance(c.Request.URL.Path)
			}
			problem.Write(c, p)
			c.Abort()
			return
		}

		c.Next()
	}
}

func defaultKeyExtractor(c *gin.Context) (string, string) {
	credKey := c.GetString("credential_id")
	if credKey == "" {
		credKey = c.GetString("api_key_id")
	}
	tenantKey := c.GetString("tenant_id")
	if tenantKey == "" {
		if tid, ok := c.Get("tenant_id"); ok {
			if id, ok := tid.(int64); ok && id > 0 {
				tenantKey = strconv.FormatInt(id, 10)
			}
		}
	}
	return credKey, tenantKey
}
