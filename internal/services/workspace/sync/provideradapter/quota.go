package provideradapter

import (
	"sync"
	"time"
)

// quota 是按链路的进程内固定窗口配额（声明的 max_ops_per_minute，封顶核心的每链路 120 次/分）。
// 引擎自己也限速；这里是适配器边界的第二道闸，防止被误配或被绕过的调用方把提供方打爆。
type quota struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]*quotaBucket
}

type quotaBucket struct {
	n     int
	reset time.Time
}

const (
	quotaWindow  = time.Minute
	quotaMaxKeys = 20000
)

func newQuota(now func() time.Time) *quota {
	return &quota{now: now, m: map[string]*quotaBucket{}}
}

// take 消耗一次额度；超限返回需等待的时间。键数超限时 fail closed（拒绝新键）。
func (q *quota) take(key string, limit int) (time.Duration, bool) {
	if limit <= 0 {
		limit = defaultOpsPerMinute
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	b := q.m[key]
	if b == nil || !now.Before(b.reset) {
		if b == nil && len(q.m) >= quotaMaxKeys {
			q.prune(now)
			if len(q.m) >= quotaMaxKeys {
				return quotaWindow, false
			}
		}
		b = &quotaBucket{reset: now.Add(quotaWindow)}
		q.m[key] = b
	}
	if b.n >= limit {
		return max(b.reset.Sub(now), time.Second), false
	}
	b.n++
	return 0, true
}

func (q *quota) prune(now time.Time) {
	for k, b := range q.m {
		if !now.Before(b.reset) {
			delete(q.m, k)
		}
	}
}
