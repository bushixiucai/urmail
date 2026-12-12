package engine

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 运行结果（sync_runs.result）。
const (
	ResultOK         = "ok"
	ResultPartial    = "partial"
	ResultFailed     = "failed"
	ResultSkipped    = "skipped"
	ResultHeld       = "held"
	ResultSuperseded = "superseded"
)

// RunResult 是一次运行的摘要（不含内容）。
type RunResult struct {
	SourceID int64
	Result   string
	Code     string
	Counts   map[string]int
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// runCtx 是一次运行的上下文。
type runCtx struct {
	e        *Engine
	l        *Link
	trigger  string
	pol      synctypes.Policy
	ad       synctypes.SpokeAdapter
	self     []string
	deadline time.Time
	counts   map[string]int
	fetches  int
	pushes   int
	attn     bool // 本次运行把链路置为了 needs_attention
	// thisandfuture 两步写：已在本轮内联处理的出站项（循环里跳过）/ 步骤 1 产出的新系列原文（按新系列本地 id）。
	handled  map[int64]bool
	splitRaw map[int64]*splitPlan
}

func (r *runCtx) caps() LinkCaps { return r.l.Capabilities }

func (r *runCtx) log(msg string, kv ...any) {
	args := append([]any{"source_id", r.l.ID, "adapter", r.l.AdapterLabel()}, kv...)
	r.e.log.Debug("sync: "+msg, args...)
}

// checkBudget 在预算耗尽或上下文取消时返回错误。
func (r *runCtx) checkBudget(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.e.now().After(r.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

// heartbeat 续租并检查栅栏；预算用尽返回 DeadlineExceeded。
func (r *runCtx) heartbeat(ctx context.Context) error {
	if err := r.e.renew(ctx, r.l); err != nil {
		return err
	}
	return r.checkBudget(ctx)
}

var errBreakerOpen = errors.New("upstream breaker open")

// call 经熔断器 + 主机令牌桶调用适配器（单次调用 30 秒超时），并按结果更新熔断 / 限流 / 指标。
func (r *runCtx) call(ctx context.Context, fn func(context.Context) error) error {
	key := r.l.breakerKey()
	br := r.e.breakers.Get(key)
	if !br.Allow() {
		return errBreakerOpen
	}
	release, err := r.e.limiter.Acquire(ctx, key)
	if err != nil {
		br.Forget()
		return err
	}
	defer release()
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = fn(cctx)
	adapter := r.l.AdapterLabel()
	var ae *synctypes.AdapterError
	switch {
	case err == nil:
		br.Success()
		r.e.metrics.RemoteRequest(adapter, "ok")
	case errors.As(err, &ae):
		r.e.metrics.RemoteRequest(adapter, strings.ToLower(string(ae.Code)))
		switch ae.Code {
		case synctypes.ErrTemporary, synctypes.ErrTimeout, synctypes.ErrIncomplete:
			r.e.breakers.Failure(key)
		case synctypes.ErrRateLimited:
			br.Forget()
			r.e.limiter.Penalize(key, firstPositive(ae.RetryAfter, 5*time.Second))
		default:
			br.Success() // 主机在应答（4xx 类业务拒绝）→ 不计入主机故障
		}
	default:
		br.ReportError(err)
	}
	return err
}

func firstPositive(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// run 认领并执行一次链路运行。
func (e *Engine) run(ctx context.Context, owner synctypes.Owner, id int64, trigger string, due bool) (RunResult, error) {
	started := e.now()
	l, err := e.claim(ctx, owner, id, due)
	if err != nil {
		return RunResult{SourceID: id, Result: ResultSkipped}, err
	}
	defer e.releaseOnly(l)
	rctx, cancel := context.WithTimeout(ctx, e.cfg.RunBudget+30*time.Second)
	defer cancel()
	r := &runCtx{e: e, l: l, trigger: trigger, deadline: started.Add(e.cfg.RunBudget), counts: map[string]int{},
		handled: map[int64]bool{}, splitRaw: map[int64]*splitPlan{}}
	res, code, runErr := r.execute(rctx)
	dur := e.now().Sub(started)
	e.metrics.Run(string(l.Kind), l.AdapterLabel(), res, dur)
	counts := make(map[string]any, len(r.counts))
	for k, v := range r.counts {
		counts[k] = v
	}
	if res != ResultSuperseded {
		e.recordRun(context.WithoutCancel(ctx), l, trigger, res, code, started, counts)
	}
	if r.counts["conflicts"] > 0 {
		e.audit.Record(ctx, AuditEvent{TenantID: l.TenantID, MailboxID: l.MailboxID, Action: "sync.conflict.resolved", TargetType: "sync_link",
			TargetID: itoa(l.ID), Detail: map[string]any{"count": r.counts["conflicts"]}})
	}
	out := RunResult{SourceID: id, Result: res, Code: code, Counts: r.counts}
	if errors.Is(runErr, ErrSuperseded) {
		return out, ErrSuperseded
	}
	return out, runErr
}

// execute 运行主流程，返回 (结果, 错误码, 错误)。链路收尾（租约释放 / 状态）在这里完成。
func (r *runCtx) execute(ctx context.Context) (result, code string, err error) {
	e, l := r.e, r.l
	// 手动运行可把 needs_attention 的链路拉回（用户修复后「立即同步」）；暂停 / 挂起的不运行。
	switch l.State {
	case StatePaused, StateSuspended:
		_ = e.finishLease(ctx, l, l.NextSyncAt, l.FailureCount, l.BackoffUntil, false, false)
		return ResultSkipped, l.StateReason, nil
	case StateNeedsAttention:
		if r.trigger != TriggerManual {
			_ = e.finishLease(ctx, l, l.NextSyncAt, l.FailureCount, l.BackoffUntil, false, false)
			return ResultSkipped, l.StateReason, nil
		}
		recoverState := StateDegraded
		if l.LastFullScanAt == nil {
			recoverState = StateInitialSync
		}
		if err := e.setState(ctx, l, recoverState, ""); err != nil {
			return r.fail(ctx, err)
		}
	}
	pol, perr := e.policy.Get(ctx, l.TenantID)
	if perr != nil {
		return r.fail(ctx, perr)
	}
	r.pol = pol
	dec, aerr := e.auth.Authorize(ctx, l, pol, e.switches())
	if aerr != nil {
		return r.fail(ctx, aerr)
	}
	if !dec.OK {
		if err := e.suspend(ctx, l, dec.Reason); err != nil && !errors.Is(err, ErrSuperseded) {
			return r.fail(ctx, err)
		}
		_ = e.finishLease(ctx, l, e.now().Add(time.Hour), l.FailureCount, nil, false, false)
		return ResultSkipped, dec.Reason, nil
	}
	ad, oerr := e.factory.Open(ctx, l.Ref())
	if oerr != nil {
		return r.fail(ctx, oerr)
	}
	r.ad = ad
	if err := r.describeIfStale(ctx); err != nil {
		return r.fail(ctx, err)
	}
	if l.Writable() && !l.Capabilities.CanWrite {
		if err := e.suspend(ctx, l, ReasonSourceReadOnly); err != nil && !errors.Is(err, ErrSuperseded) {
			return r.fail(ctx, err)
		}
		_ = e.finishLease(ctx, l, e.now().Add(time.Hour), l.FailureCount, nil, false, false)
		return ResultSkipped, ReasonSourceReadOnly, nil
	}
	if self, err := e.selfAddresses(ctx, l); err == nil {
		r.self = self
	}

	pr, perr := r.pull(ctx)
	partial := pr.partial
	if perr != nil {
		if errors.Is(perr, context.DeadlineExceeded) {
			partial = true
		} else {
			return r.fail(ctx, perr)
		}
	}
	pulledOK := perr == nil
	if pulledOK {
		if err := r.finishPull(ctx, pr); err != nil {
			return r.fail(ctx, err)
		}
	}
	pushed := false
	if l.Writable() && l.State != StateInitialSync && l.State != StateNeedsAttention && l.LastFullScanAt != nil {
		pushed, perr = r.push(ctx)
		if perr != nil {
			if errors.Is(perr, context.DeadlineExceeded) {
				partial = true
			} else {
				return r.fail(ctx, perr)
			}
		}
	}
	return r.succeed(ctx, pr, partial, pulledOK, pushed)
}

// finishPull 持久化游标、初次基线完成的状态迁移与「缺失一次」确认计划。
func (r *runCtx) finishPull(ctx context.Context, pr pullResult) error {
	e, l := r.e, r.l
	if pr.incomplete {
		// 列表不完整：不推进游标、不产生删除；若尚未完成首次完整基线，保持 initial_sync 阻止写回。
		if l.State == StateInitialSync || l.LastFullScanAt == nil {
			return e.setState(ctx, l, StateInitialSync, ReasonIncompleteListing)
		}
		return e.setState(ctx, l, StateDegraded, ReasonIncompleteListing)
	}
	if pr.partial {
		return nil
	}
	cursor := pr.cursor
	if l.Capabilities.CursorKind == "none" || l.CursorKind == "none" {
		cursor = ""
	}
	if err := e.persistCursor(ctx, l, cursor, pr.fullListing); err != nil {
		return err
	}
	l.RemoteCursor = cursor
	if pr.fullListing {
		now := e.now()
		l.LastFullScanAt = &now
	}
	patch := map[string]any{}
	if pr.missingPending > 0 {
		patch["confirm_missing"] = true
	} else if l.statsBool("confirm_missing") || l.statsBool("force_full") {
		patch["confirm_missing"], patch["force_full"] = nil, nil
	}
	if pr.retryFull {
		patch["force_full"] = true // 条目首次写失败：再做一次全量对账重试（二次失败即隔离，不再重试）
	}
	if len(patch) > 0 {
		if err := e.mergeStats(ctx, l, patch); err != nil {
			return err
		}
	}
	return nil
}

// succeed 收尾：状态迁移、next_sync_at、租约释放。
func (r *runCtx) succeed(ctx context.Context, pr pullResult, partial, pulled, pushed bool) (string, string, error) {
	e, l := r.e, r.l
	now := e.now()
	result := ResultOK
	if partial || pr.incomplete {
		result = ResultPartial
	}
	// 已被本次运行置为 needs_attention 的链路保持不变。
	if l.State != StateNeedsAttention {
		switch {
		case pr.incomplete:
			// finishPull 已降级。
		case l.State == StateInitialSync:
			if pulled && !partial && pr.fullListing {
				if err := e.setState(ctx, l, StateActive, ""); err != nil {
					return r.fail(ctx, err)
				}
			}
		case l.State == StateDegraded && !partial:
			if err := e.setState(ctx, l, StateActive, ""); err != nil {
				return r.fail(ctx, err)
			}
		}
	}
	interval := time.Duration(r.pol.PollIntervalSeconds) * time.Second
	next := now.Add(PollDelay(interval, e.rnd))
	switch {
	case l.statsBool("confirm_missing") || pr.missingPending > 0:
		next = now.Add(15 * time.Second)
	case partial:
		next = now.Add(10 * time.Second)
	}
	if l.State == StateNeedsAttention {
		next = now.Add(24 * time.Hour)
	}
	if err := e.finishLease(ctx, l, next, 0, nil, pushed, pulled); err != nil {
		if errors.Is(err, ErrSuperseded) {
			return ResultSuperseded, "", ErrSuperseded
		}
		return ResultFailed, "ERROR", err
	}
	c := r.counts
	e.metrics.Items("pull_create", "ok", c["created"])
	e.metrics.Items("pull_update", "ok", c["updated"])
	e.metrics.Items("pull_delete", "ok", c["deleted_local"])
	e.metrics.Items("pull_quarantine", "ok", c["quarantined"])
	e.metrics.Items("push_create", "ok", c["pushed_create"])
	e.metrics.Items("push_update", "ok", c["pushed_upsert"]-c["pushed_create"])
	e.metrics.Items("push_delete", "ok", c["pushed_delete"])
	return result, "", nil
}

// fail 把运行错误折算成链路状态 / 退避（§9.5、§14），返回运行结果。
func (r *runCtx) fail(ctx context.Context, err error) (string, string, error) {
	e, l := r.e, r.l
	if errors.Is(err, ErrSuperseded) {
		return ResultSuperseded, "", ErrSuperseded
	}
	bg := context.WithoutCancel(ctx)
	now := e.now()
	failures := l.FailureCount + 1
	var ae *synctypes.AdapterError
	code := "ERROR"
	state, reason := StateDegraded, ReasonTemporary
	backoff := LinkBackoff(failures, e.rnd)
	switch {
	case errors.Is(err, ErrNoAdapter):
		code, reason = "NO_ADAPTER", ReasonNoAdapter
		backoff = LinkBackoff(max(failures, 4), e.rnd)
	case errors.Is(err, errBreakerOpen):
		code, reason = "BREAKER_OPEN", ReasonBreakerOpen
		backoff = 30*time.Second + time.Duration(e.rnd()*float64(10*time.Second))
	case errors.As(err, &ae):
		code = string(ae.Code)
		switch ae.Code {
		case synctypes.ErrAuthFailed:
			state, reason = StateNeedsAttention, ReasonAuthFailed
		case synctypes.ErrSourceForbidden:
			state, reason = StateNeedsAttention, ReasonSourceForbidden
		case synctypes.ErrRedirect:
			state, reason = StateNeedsAttention, ReasonRedirect
		case synctypes.ErrWriteForbidden:
			state, reason = StateSuspended, ReasonWriteForbidden
		case synctypes.ErrRateLimited:
			backoff = CapRetryAfter(firstPositive(ae.RetryAfter, backoff))
			reason = "RATE_LIMITED"
		case synctypes.ErrTooLarge:
			state, reason = StateNeedsAttention, ReasonTooLarge
		default:
			reason = ReasonTemporary
		}
	case errors.Is(err, context.Canceled):
		_ = e.finishLease(bg, l, now.Add(10*time.Second), l.FailureCount, l.BackoffUntil, false, false)
		return ResultPartial, "CANCELED", err
	}
	// 24 小时没有成功同步 → needs_attention（§9.5）。
	if state == StateDegraded {
		ref := l.LastSyncedAt
		if ref == nil {
			ref = l.WritableEnabledAt
		}
		if ref != nil && now.Sub(*ref) >= 24*time.Hour {
			state, reason = StateNeedsAttention, ReasonUnreachable24h
		}
	}
	// Never promote an incomplete initial baseline to degraded; keep initial_sync
	// so subsequent retries continue to block push until a full baseline persists.
	if state == StateDegraded && (l.State == StateInitialSync || l.LastFullScanAt == nil) {
		state = StateInitialSync
	}
	e.metrics.Backoff(backoff)
	until := now.Add(backoff)
	if state == StateNeedsAttention {
		r.attn = true
		until = now.Add(24 * time.Hour)
	}
	if state == StateSuspended {
		_ = e.suspend(bg, l, reason)
	} else if serr := e.setState(bg, l, state, reason); serr != nil && errors.Is(serr, ErrSuperseded) {
		return ResultSuperseded, "", ErrSuperseded
	}
	if ferr := e.finishLease(bg, l, until, failures, &until, false, false); ferr != nil && errors.Is(ferr, ErrSuperseded) {
		return ResultSuperseded, "", ErrSuperseded
	}
	return ResultFailed, code, nil
}

// describeIfStale 探测并缓存能力（6 小时过期）。
func (r *runCtx) describeIfStale(ctx context.Context) error {
	e, l := r.e, r.l
	age := e.now().Unix() - l.Capabilities.DescribedAt
	if l.Capabilities.DescribedAt != 0 && age >= 0 && time.Duration(age)*time.Second < e.cfg.DescribeTTL && l.Capabilities.MaxBatch > 0 {
		return nil
	}
	var c synctypes.Capabilities
	if err := r.call(ctx, func(ctx context.Context) error {
		var err error
		c, err = r.ad.Describe(ctx)
		return err
	}); err != nil {
		return err
	}
	caps := LinkCaps{CanWrite: c.CanWrite, Features: c.Features, MaxItemBytes: c.MaxItemBytes, MaxBatch: c.MaxBatch,
		MaxOpsPerMinute: c.MaxOpsPerMinute, CursorKind: c.CursorKind, AccountHint: c.AccountHint, VCardVersion: c.VCardVersion,
		DescribedAt: e.now().Unix()}
	caps.Scheduling.Upstream = c.Scheduling.Upstream
	caps.Scheduling.SelfAddresses = c.Scheduling.SelfAddresses
	caps.Scheduling.ScheduleStatusInContent = c.Scheduling.ScheduleStatusInContent
	caps.Scheduling.SuppressNotifications = c.Scheduling.SuppressNotifications
	if caps.MaxBatch <= 0 || caps.MaxBatch > 50 {
		caps.MaxBatch = 50
	}
	if caps.MaxItemBytes <= 0 || caps.MaxItemBytes > MaxItemBytes {
		caps.MaxItemBytes = MaxItemBytes
	}
	return e.saveCapabilities(ctx, l, caps)
}

// selfAddresses 返回本人地址集合（能力探测给出的 + 邮箱主地址），小写去重。
func (e *Engine) selfAddresses(ctx context.Context, l *Link) ([]string, error) {
	var primary string
	if err := e.pool.QueryRow(ctx, `SELECT lower(address) FROM public.mailboxes WHERE tenant_id=$1 AND id=$2`, l.TenantID, l.MailboxID).Scan(&primary); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range append(append([]string{}, l.Capabilities.Scheduling.SelfAddresses...), primary) {
		a = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(a), "mailto:"))
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
		if len(out) >= 20 {
			break
		}
	}
	return out, nil
}

// RunNowAsync 校验冷却并占位后，在后台运行一次手动同步（HTTP 202 语义）：请求不等待运行结束。
func (e *Engine) RunNowAsync(ctx context.Context, owner synctypes.Owner, id int64) error {
	if _, err := e.getLink(ctx, owner, id); err != nil {
		return err
	}
	var recent bool
	if err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace.sync_runs WHERE source_id=$1 AND tenant_id=$2 AND mailbox_id=$3
		AND trigger='manual' AND started_at > now() - make_interval(secs=>$4))`, id, owner.TenantID, owner.MailboxID, e.cfg.ManualCooldown.Seconds()).Scan(&recent); err != nil {
		return err
	}
	if recent {
		return ErrCooldown
	}
	if !e.reserve(id, owner.TenantID) {
		return ErrBusy
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.RunBudget+30*time.Second)
	go func() {
		defer cancel()
		defer e.unreserve(id, owner.TenantID)
		if _, err := e.run(bg, owner, id, TriggerManual, false); err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrSuperseded) {
			e.log.Warn("manual sync run failed", "source_id", id, "code", errCode(err))
		}
	}()
	return nil
}

// RunNow 手动「立即同步」：受每链路冷却（默认 10 秒）限制；运行在调用方的 goroutine 里。
func (e *Engine) RunNow(ctx context.Context, owner synctypes.Owner, id int64) (RunResult, error) {
	var recent bool
	err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace.sync_runs WHERE source_id=$1 AND tenant_id=$2 AND mailbox_id=$3
		AND trigger='manual' AND started_at > now() - make_interval(secs=>$4))`, id, owner.TenantID, owner.MailboxID, e.cfg.ManualCooldown.Seconds()).Scan(&recent)
	if err != nil {
		return RunResult{}, err
	}
	if recent {
		return RunResult{SourceID: id, Result: ResultSkipped}, ErrCooldown
	}
	if !e.reserve(id, owner.TenantID) {
		return RunResult{SourceID: id, Result: ResultSkipped}, ErrBusy
	}
	defer e.unreserve(id, owner.TenantID)
	return e.run(ctx, owner, id, TriggerManual, false)
}
