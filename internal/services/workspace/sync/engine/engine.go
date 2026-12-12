package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Config 配置引擎。零值字段取设计默认值。
type Config struct {
	Pool    *db.Pool
	Factory synctypes.AdapterFactory
	Patcher synctypes.Patcher
	Gate    synctypes.SchedulingGate
	Policy  synctypes.PolicyReader
	Auth    Authorizer
	Audit   Auditor
	Notify  Notifier
	Metrics Metrics
	Logger  *slog.Logger

	// Switches 返回实例级开关（L0）。每次运行前读取：调用方可让它读取热配置；缺省恒为关闭。
	Switches func() Switches

	// Instance 是租约持有者标识（缺省 hostname-pid）。
	Instance string

	LeaseTTL       time.Duration // 默认 2 分钟
	RunBudget      time.Duration // 单次运行预算，默认 90 秒
	MaxFetchPerRun int           // 默认 200
	MaxPushPerRun  int           // 默认 120
	PageLimit      int           // Changes 每页条数，默认 200
	Workers        int           // 实例并发运行数，默认 4
	TenantLinks    int           // 租户并发链路数，默认 8
	ManualCooldown time.Duration // 手动运行冷却，默认 10 秒
	DescribeTTL    time.Duration // 能力探测缓存，默认 6 小时

	// IncludePullLinks 为真时引擎也处理 direction='pull' 的链路（默认 false：由既有 davsource 刷新负责，保持兼容）。
	IncludePullLinks bool

	Now  func() time.Time
	Rand func() float64 // [0,1)，测试可注入

	Hosts    *HostLimiter
	Breakers *BreakerSet
}

// Switches 是实例级开关（L0）。
type Switches struct {
	Writable         bool // URMAIL_SYNC_WRITABLE_ENABLED
	ContactsWritable bool // URMAIL_SYNC_CONTACTS_WRITABLE
}

// Engine 是同步引擎。线程安全。
type Engine struct {
	pool     *db.Pool
	cfg      Config
	instance string
	factory  synctypes.AdapterFactory
	patcher  synctypes.Patcher
	gate     synctypes.SchedulingGate
	policy   synctypes.PolicyReader
	auth     Authorizer
	audit    Auditor
	notifier Notifier
	metrics  Metrics
	log      *slog.Logger
	limiter  *HostLimiter
	breakers *BreakerSet

	mu       sync.Mutex
	ops      map[int64]*OpsWindow
	running  map[int64]struct{}
	tenantN  map[int64]int
	slots    chan struct{}
	nowFn    func() time.Time
	randFn   func() float64
	switches func() Switches
}

// New 创建引擎。
func New(cfg Config) (*Engine, error) {
	if cfg.Pool == nil {
		return nil, db.ErrNilPool
	}
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 2 * time.Minute
	}
	if cfg.RunBudget <= 0 {
		cfg.RunBudget = 90 * time.Second
	}
	if cfg.MaxFetchPerRun <= 0 {
		cfg.MaxFetchPerRun = 200
	}
	if cfg.MaxPushPerRun <= 0 {
		cfg.MaxPushPerRun = 120
	}
	if cfg.PageLimit <= 0 {
		cfg.PageLimit = 200
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.TenantLinks <= 0 {
		cfg.TenantLinks = 8
	}
	if cfg.ManualCooldown <= 0 {
		cfg.ManualCooldown = 10 * time.Second
	}
	if cfg.DescribeTTL <= 0 {
		cfg.DescribeTTL = 6 * time.Hour
	}
	if cfg.Instance == "" {
		host, _ := os.Hostname()
		cfg.Instance = fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	e := &Engine{
		pool: cfg.Pool, cfg: cfg, instance: cfg.Instance, factory: cfg.Factory, patcher: cfg.Patcher,
		gate: cfg.Gate, policy: cfg.Policy, auth: cfg.Auth, audit: cfg.Audit, notifier: cfg.Notify, metrics: cfg.Metrics,
		log: cfg.Logger, limiter: cfg.Hosts, breakers: cfg.Breakers,
		ops: map[int64]*OpsWindow{}, running: map[int64]struct{}{}, tenantN: map[int64]int{},
		slots: make(chan struct{}, cfg.Workers), nowFn: cfg.Now, randFn: cfg.Rand, switches: cfg.Switches,
	}
	if e.factory == nil {
		e.factory = UnavailableFactory{}
	}
	if e.gate == nil {
		e.gate = NewNoopGate()
	}
	if e.policy == nil {
		e.policy = PolicyStore{Pool: cfg.Pool}
	}
	if e.audit == nil {
		e.audit = PGAuditor{Pool: cfg.Pool}
	}
	if e.notifier == nil {
		e.notifier = PGNotifier{Pool: cfg.Pool}
	}
	if e.metrics == nil {
		e.metrics = nopMetrics{}
	}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.limiter == nil {
		e.limiter = NewHostLimiter(HostLimitConfig{Now: cfg.Now})
	}
	if e.breakers == nil {
		e.breakers = NewBreakerSet(breaker.Config{Threshold: 5, OpenFor: 30 * time.Second}, func(string) { e.metrics.BreakerTrip("host") })
	}
	if e.nowFn == nil {
		e.nowFn = time.Now
	}
	if e.switches == nil {
		e.switches = func() Switches { return Switches{} }
	}
	if e.auth == nil {
		e.auth = NewAuthorizer(cfg.Pool)
	}
	return e, nil
}

// Patcher 返回补丁器（可能为 nil）。
func (e *Engine) now() time.Time { return e.nowFn() }

func (e *Engine) rnd() float64 {
	if e.randFn != nil {
		return e.randFn()
	}
	return jitterFrac(nil)
}

func (e *Engine) opsWindow(l *Link) *OpsWindow {
	e.mu.Lock()
	defer e.mu.Unlock()
	w := e.ops[l.ID]
	if w == nil {
		w = NewOpsWindow(DefaultLinkOpsPerMinute, time.Minute)
		e.ops[l.ID] = w
	}
	if l.Capabilities.MaxOpsPerMinute > 0 {
		w.SetLimit(l.Capabilities.MaxOpsPerMinute)
	}
	return w
}

// UnavailableFactory 在 T3a / T3b 适配器接入前使用：所有链路都得不到适配器（降级退避，不会崩溃）。
type UnavailableFactory struct{}

// Open 恒返回 ErrNoAdapter。
func (UnavailableFactory) Open(context.Context, synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	return nil, ErrNoAdapter
}

// RunDue 认领并运行一批到期的链路（由 urmaild 的周期 worker 调用）。返回值只聚合非预期错误。
func (e *Engine) RunDue(ctx context.Context) error {
	rows, err := e.pool.Query(ctx, `SELECT s.id,s.tenant_id,s.mailbox_id FROM workspace.dav_sources s
		JOIN public.mailboxes m ON m.id=s.mailbox_id AND m.tenant_id=s.tenant_id AND m.status='active'
		WHERE s.revoked_at IS NULL AND s.collection_id IS NOT NULL
		  AND s.sync_state IN ('active','degraded','initial_sync')
		  AND ($1 OR s.direction <> 'pull')
		  AND (s.lease_until IS NULL OR s.lease_until < now())
		  AND (s.backoff_until IS NULL OR s.backoff_until <= now())
		  AND (s.next_sync_at <= now() OR EXISTS (SELECT 1 FROM workspace.sync_outbox o WHERE o.source_id=s.id
		        AND o.status IN ('pending','retry') AND o.not_before <= now() AND o.next_attempt_at <= now()))
		ORDER BY s.next_sync_at, s.id LIMIT 64`, e.cfg.IncludePullLinks)
	if err != nil {
		return err
	}
	type dueLink struct {
		id    int64
		owner synctypes.Owner
	}
	var due []dueLink
	for rows.Next() {
		var d dueLink
		if err := rows.Scan(&d.id, &d.owner.TenantID, &d.owner.MailboxID); err != nil {
			rows.Close()
			return err
		}
		due = append(due, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var joined error
	for _, d := range due {
		if !e.reserve(d.id, d.owner.TenantID) {
			continue
		}
		select {
		case e.slots <- struct{}{}:
		case <-ctx.Done():
			e.unreserve(d.id, d.owner.TenantID)
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-e.slots; e.unreserve(d.id, d.owner.TenantID) }()
			if _, err := e.run(ctx, d.owner, d.id, TriggerSchedule, true); err != nil &&
				!errors.Is(err, ErrBusy) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrSuperseded) && !errors.Is(err, context.Canceled) {
				errMu.Lock()
				joined = errors.Join(joined, err)
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	e.resumeSuspended(ctx)
	return joined
}

// reserve 登记进程内并发：同一链路不重复运行、同一租户 ≤ TenantLinks 条并发（SY-23）。
func (e *Engine) reserve(id, tenant int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.running[id]; ok || e.tenantN[tenant] >= e.cfg.TenantLinks {
		return false
	}
	e.running[id] = struct{}{}
	e.tenantN[tenant]++
	return true
}

func (e *Engine) unreserve(id, tenant int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.running, id)
	e.tenantN[tenant]--
}

// 触发来源（sync_runs.trigger）。
const (
	TriggerSchedule   = "schedule"
	TriggerManual     = "manual"
	TriggerLocalWrite = "local_write"
	TriggerResume     = "resume"
	TriggerRestore    = "restore"
)

// SampleGauges 把出站队列深度 / 最老未推送年龄 / 可写链路状态分布采样为指标（由 worker 周期调用）。
func (e *Engine) SampleGauges(ctx context.Context) error {
	depth := map[string]int{OutboxPending: 0, OutboxInflight: 0, OutboxRetry: 0, OutboxHeld: 0, OutboxDead: 0}
	rows, err := e.pool.Query(ctx, `SELECT status, count(*) FROM workspace.sync_outbox GROUP BY 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return err
		}
		depth[st] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for st, n := range depth {
		e.metrics.OutboxDepth(st, n)
	}
	var age float64
	if err := e.pool.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM now() - min(first_enqueued_at)), 0)::float8
		FROM workspace.sync_outbox WHERE status IN ('pending','retry','inflight')`).Scan(&age); err != nil {
		return err
	}
	e.metrics.OutboxOldestAge(age)
	links := map[string]int{StateInitialSync: 0, StateActive: 0, StateDegraded: 0, StateNeedsAttention: 0, StatePaused: 0, StateSuspended: 0}
	rows, err = e.pool.Query(ctx, `SELECT sync_state, count(*) FROM workspace.dav_sources WHERE revoked_at IS NULL AND direction <> 'pull' GROUP BY 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return err
		}
		links[st] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for st, n := range links {
		e.metrics.Links(st, n)
	}
	return nil
}
