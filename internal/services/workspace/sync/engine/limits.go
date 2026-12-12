package engine

import (
	"context"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
)

// 本文件：重试 / 退避（§9.5）、速率限制（§9.6）、批量删除熔断阈值（§9.2）、上游主机熔断器。

// MaxPushAttempts 是出站项进入死信前的最大尝试次数（SY-22）。
const MaxPushAttempts = 8

// 默认限额（SY-23）。
const (
	DefaultLinkOpsPerMinute = 120
	DefaultHostRPS          = 4.0
	DefaultHostBurst        = 10
	DefaultHostConcurrency  = 2
	maxRetryAfter           = 6 * time.Hour
)

// ItemRetryDelay 返回出站项第 attempts 次失败后的退避：min(1h, 30s × 2^n) 全抖动（至少 1 秒）。
// rnd 返回 [0,1)；nil 取全局随机源。
func ItemRetryDelay(attempts int, rnd func() float64) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	ceiling := backoffCeiling(30*time.Second, attempts-1, time.Hour)
	d := time.Duration(jitterFrac(rnd) * float64(ceiling))
	if d < time.Second {
		d = time.Second
	}
	return d
}

// LinkBackoff 返回链路连续失败 failures 次后的退避：min(6h, 60s × 2^n)，±20% 抖动。
func LinkBackoff(failures int, rnd func() float64) time.Duration {
	if failures < 1 {
		failures = 1
	}
	base := backoffCeiling(60*time.Second, failures-1, 6*time.Hour)
	f := 0.8 + 0.4*jitterFrac(rnd)
	d := time.Duration(float64(base) * f)
	if d > 6*time.Hour {
		d = 6 * time.Hour
	}
	return d
}

// PollDelay 返回下次轮询前的等待：interval ±20% 抖动。
func PollDelay(interval time.Duration, rnd func() float64) time.Duration {
	if interval <= 0 {
		interval = 300 * time.Second
	}
	return time.Duration(float64(interval) * (0.8 + 0.4*jitterFrac(rnd)))
}

// CapRetryAfter 把上游给出的 Retry-After 封顶到 6 小时。
func CapRetryAfter(d time.Duration) time.Duration {
	if d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

func backoffCeiling(base time.Duration, exp int, limit time.Duration) time.Duration {
	if exp > 30 {
		exp = 30
	}
	d := time.Duration(float64(base) * math.Pow(2, float64(exp)))
	if d > limit || d <= 0 {
		return limit
	}
	return d
}

func jitterFrac(rnd func() float64) float64 {
	if rnd != nil {
		f := rnd()
		if f < 0 {
			return 0
		}
		if f >= 1 {
			return 0.999999
		}
		return f
	}
	return rand.Float64() // #nosec G404 -- jitter only, not a security decision.
}

// MassDelete 是批量删除熔断的阈值（取自租户策略，§9.2）。
type MassDelete struct {
	Percent  int // mass_delete_percent
	Floor    int // mass_delete_floor
	DailyCap int // daily_delete_cap
}

// Threshold 返回单次运行允许的删除数上限：max(floor, mapped × percent%)。
func (m MassDelete) Threshold(mapped int) int {
	pct := m.Percent
	if pct <= 0 {
		pct = 20
	}
	floor := m.Floor
	if floor <= 0 {
		floor = 10
	}
	byPct := mapped * pct / 100
	if byPct > floor {
		return byPct
	}
	return floor
}

// OutboundAllowed 返回在已有 alreadyPlanned 个待推送删除、过去 24 小时已推送 last24h 个删除的前提下，
// 本次还能放行的删除数（出站熔断：单次运行超过阈值或滚动 24 小时超过 daily_delete_cap 的部分被保留）。
func (m MassDelete) OutboundAllowed(mapped, alreadyPlanned, last24h int) int {
	capDaily := m.DailyCap
	if capDaily <= 0 {
		capDaily = 50
	}
	byRun := m.Threshold(mapped) - alreadyPlanned
	byDay := capDaily - last24h - alreadyPlanned
	allowed := min(byRun, byDay)
	if allowed < 0 {
		return 0
	}
	return allowed
}

// InboundMassDelete 判定入站（远端 → 本地）批量删除是否应被暂停：
// 单次判定删除数超过阈值，或「列表完整、映射 ≥ 10 且缺失 ≥ 50%」。
func (m MassDelete) InboundMassDelete(deletions, mapped int, listingComplete bool) bool {
	if deletions <= 0 {
		return false
	}
	if deletions > m.Threshold(mapped) {
		return true
	}
	return listingComplete && mapped >= 10 && deletions*2 >= mapped
}

// OpsWindow 是每链路「每分钟推送次数」的滑动窗口（SY-23：≤120 次/分，describe.max_ops_per_minute 可调低）。
type OpsWindow struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	events []time.Time
}

// NewOpsWindow 创建窗口；limit ≤ 0 取默认 120。
func NewOpsWindow(limit int, window time.Duration) *OpsWindow {
	if limit <= 0 {
		limit = DefaultLinkOpsPerMinute
	}
	if window <= 0 {
		window = time.Minute
	}
	return &OpsWindow{limit: limit, window: window}
}

// SetLimit 调整上限（不会放大到 120 以上，也不会低于 1）。
func (w *OpsWindow) SetLimit(limit int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if limit <= 0 || limit > DefaultLinkOpsPerMinute {
		limit = DefaultLinkOpsPerMinute
	}
	w.limit = limit
}

// Allow 报告 now 时刻是否还能再推一次；放行即计数。
func (w *OpsWindow) Allow(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	cut := now.Add(-w.window)
	i := 0
	for i < len(w.events) && !w.events[i].After(cut) {
		i++
	}
	w.events = w.events[i:]
	if len(w.events) >= w.limit {
		return false
	}
	w.events = append(w.events, now)
	return true
}

// HostLimitConfig 配置每上游主机的令牌桶与并发（SY-23 默认 4 rps、突发 10、并发 2）。
type HostLimitConfig struct {
	RPS         float64
	Burst       int
	Concurrency int
	// Now / Sleep 可注入（测试用逻辑时钟）。
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// HostLimiter 是进程内的「主机维度」令牌桶 + 并发限制；多个邮箱绑同一主机共享（保护上游，避免我们成为放大器）。
type HostLimiter struct {
	cfg   HostLimitConfig
	mu    sync.Mutex
	hosts map[string]*hostBucket
}

type hostBucket struct {
	tokens   float64
	last     time.Time
	inflight int
	paused   time.Time
}

// NewHostLimiter 创建限流器，缺省值取 SY-23 默认。
func NewHostLimiter(cfg HostLimitConfig) *HostLimiter {
	if cfg.RPS <= 0 {
		cfg.RPS = DefaultHostRPS
	}
	if cfg.Burst <= 0 {
		cfg.Burst = DefaultHostBurst
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = DefaultHostConcurrency
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	return &HostLimiter{cfg: cfg, hosts: map[string]*hostBucket{}}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Acquire 阻塞直到拿到一枚令牌与一个并发名额，返回的 release 必须调用。ctx 取消时返回其错误。
func (l *HostLimiter) Acquire(ctx context.Context, host string) (release func(), err error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		b := l.hosts[host]
		now := l.cfg.Now()
		if b == nil {
			b = &hostBucket{tokens: float64(l.cfg.Burst), last: now}
			l.hosts[host] = b
		}
		if now.After(b.last) {
			b.tokens = math.Min(float64(l.cfg.Burst), b.tokens+now.Sub(b.last).Seconds()*l.cfg.RPS)
			b.last = now
		}
		var wait time.Duration
		switch {
		case now.Before(b.paused):
			wait = b.paused.Sub(now)
		case b.inflight >= l.cfg.Concurrency:
			wait = 10 * time.Millisecond
		case b.tokens < 1:
			wait = time.Duration((1 - b.tokens) / l.cfg.RPS * float64(time.Second))
		default:
			b.tokens--
			b.inflight++
			l.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					l.mu.Lock()
					b.inflight--
					l.mu.Unlock()
				})
			}, nil
		}
		l.mu.Unlock()
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		if err := l.cfg.Sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// Penalize 让该主机在 d 内不再放行（上游 429 / Retry-After）。
func (l *HostLimiter) Penalize(host string, d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.hosts[host]
	now := l.cfg.Now()
	if b == nil {
		b = &hostBucket{tokens: float64(l.cfg.Burst), last: now}
		l.hosts[host] = b
	}
	if until := now.Add(CapRetryAfter(d)); until.After(b.paused) {
		b.paused = until
	}
}

// BreakerSet 按「上游主机 / 插件 ID」维度维护熔断器：连续 5 次失败开路 30 秒（半开探测，§9.6）。
type BreakerSet struct {
	mu     sync.Mutex
	cfg    breaker.Config
	m      map[string]*breaker.Breaker
	onTrip func(key string)
}

// NewBreakerSet 创建熔断器集合；onTrip 在某个熔断器由闭合转为开路时回调（用于指标）。
func NewBreakerSet(cfg breaker.Config, onTrip func(key string)) *BreakerSet {
	return &BreakerSet{cfg: cfg, m: map[string]*breaker.Breaker{}, onTrip: onTrip}
}

// Get 返回 key 对应的熔断器。
func (s *BreakerSet) Get(key string) *breaker.Breaker {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.m[key]
	if b == nil {
		b = breaker.New(s.cfg)
		s.m[key] = b
	}
	return b
}

// Failure 记录失败并在转为开路时触发 onTrip。
func (s *BreakerSet) Failure(key string) {
	b := s.Get(key)
	before := b.State()
	b.Failure()
	if before != breaker.StateOpen && b.State() == breaker.StateOpen && s.onTrip != nil {
		s.onTrip(key)
	}
}
