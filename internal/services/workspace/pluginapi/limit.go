package pluginapi

import (
	"bytes"
	"io"
	"sync"
	"time"
)

// limiter 是按应用、按读写分桶的令牌桶（进程内）。多实例部署时每个网关实例各自限速，
// 总速率上限为实例数乘以配额；这是有意的简化，目的是防止单个应用拖垮服务层。
type limiter struct {
	mu      sync.Mutex
	now     func() time.Time
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(appID string, read bool, limits Limits) bool {
	perMinute := limits.WritePerMinute
	key := appID + "|w"
	if read {
		perMinute = limits.ReadPerMinute
		key = appID + "|r"
	}
	capacity := float64(perMinute)
	rate := capacity / 60.0
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: capacity, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(capacity, b.tokens+elapsed*rate)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }
