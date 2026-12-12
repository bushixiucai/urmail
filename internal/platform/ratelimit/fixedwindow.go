package ratelimit

import (
	"sync"
	"time"
)

// FixedWindow 是进程内的按键固定窗口限流器（M3：令牌端点失败限流、MCP 工具每用户每工具限流）。
// 零值不可用，使用 NewFixedWindow。并发安全；过期桶在访问时惰性清理。
type FixedWindow struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	buckets map[string]*fwBucket
	pruned  time.Time
}

type fwBucket struct {
	count   int
	resetAt time.Time
}

// maxFixedWindowKeys 限制桶数量上限，防止大量不同键耗尽内存；超限时拒绝新键（fail closed）。
const maxFixedWindowKeys = 50000

// NewFixedWindow 创建限流器：每个键每个窗口最多 limit 次。
func NewFixedWindow(limit int, window time.Duration) *FixedWindow {
	if limit <= 0 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	return &FixedWindow{max: limit, window: window, now: time.Now, buckets: make(map[string]*fwBucket)}
}

// WithClock 注入时钟（测试用）。
func (l *FixedWindow) WithClock(now func() time.Time) *FixedWindow {
	if now != nil {
		l.now = now
	}
	return l
}

// Allow 为 key 消耗一次额度；超限时返回 false 与需要等待的时间。
func (l *FixedWindow) Allow(key string) (bool, time.Duration) {
	return l.take(key, 1, true)
}

// Peek 只判断是否仍有额度，不消耗（用于「仅失败计数」的场景，配合 Hit）。
func (l *FixedWindow) Peek(key string) (bool, time.Duration) {
	return l.take(key, 0, false)
}

// Hit 无条件记一次（即使已超限也不报错），用于记录失败次数。
func (l *FixedWindow) Hit(key string) {
	l.take(key, 1, false)
}

func (l *FixedWindow) take(key string, n int, enforce bool) (bool, time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pruned.IsZero() || now.Sub(l.pruned) >= l.window || len(l.buckets) >= maxFixedWindowKeys {
		for k, b := range l.buckets {
			if !now.Before(b.resetAt) {
				delete(l.buckets, k)
			}
		}
		l.pruned = now
	}
	b, ok := l.buckets[key]
	if !ok || !now.Before(b.resetAt) {
		if !ok && len(l.buckets) >= maxFixedWindowKeys {
			return false, l.window
		}
		b = &fwBucket{resetAt: now.Add(l.window)}
		l.buckets[key] = b
	}
	if enforce && b.count+n > l.max {
		return false, b.resetAt.Sub(now)
	}
	if !enforce && n == 0 && b.count >= l.max {
		return false, b.resetAt.Sub(now)
	}
	b.count += n
	return true, 0
}
