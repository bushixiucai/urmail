package pipeline

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.uber.org/zap"
)

// TaskHandler 执行一种任务。返回 nil 表示成功；返回 *TaskError 控制重试 / 死信 / 顺延；
// 其它错误按可重试处理。
type TaskHandler interface {
	Handle(ctx context.Context, t Task) error
}

// TaskError 描述任务失败的归类。
type TaskError struct {
	Code string
	// Permanent 为 true 时直接进入死信（不再重试）。
	Permanent bool
	// Cancel 为 true 时任务被取消（授权已撤销等；不算失败，不进死信）。
	Cancel bool
	// DeferFor > 0 时顺延而不消耗重试次数（预算 / 并发限制）。
	DeferFor time.Duration
	Err      error
}

func (e *TaskError) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

func (e *TaskError) Unwrap() error { return e.Err }

// Worker 认领并执行管线任务。多个网关实例可并行运行（SKIP LOCKED + 租约）。
type Worker struct {
	Store    *TaskStore
	Handlers map[string]TaskHandler
	Logger   *zap.Logger
	Now      func() time.Time
	// Concurrency 是本进程同时执行的任务数；PerApp 限制同一应用的并发（防止一个慢应用占满 worker）。
	Concurrency int
	PerApp      int
	Poll        time.Duration
	Lease       time.Duration
	// RunTimeout 是单个任务的总预算（含授权复核、IMAP、应用调用）。
	RunTimeout time.Duration
	// Paused 返回 true 时本轮不调度（备份恢复隔离期）。
	Paused func() bool

	mu     sync.Mutex
	perApp map[string]int
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *Worker) logger() *zap.Logger {
	if w.Logger != nil {
		return w.Logger
	}
	return zap.NewNop()
}

// Backoff 是第 attempt 次失败后的退避：15s * 2^(attempt-1)，上限 30 分钟。
func Backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := 15 * time.Second
	for i := 1; i < attempt && d < 30*time.Minute; i++ {
		d *= 2
	}
	return min(d, 30*time.Minute)
}

// Run 循环调度直到 ctx 结束。
func (w *Worker) Run(ctx context.Context) {
	poll := w.Poll
	if poll <= 0 {
		poll = time.Second
	}
	conc := w.Concurrency
	if conc <= 0 {
		conc = 8
	}
	sem := make(chan struct{}, conc)
	purgeAt := time.Time{}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if w.Paused != nil && w.Paused() {
			continue
		}
		if now := w.now(); now.After(purgeAt) {
			purgeAt = now.Add(time.Hour)
			if err := w.Store.Purge(ctx, now.Add(-7*24*time.Hour), now.Add(-30*24*time.Hour)); err != nil {
				w.logger().Warn("pipeline purge failed", zap.Error(err))
			}
		}
		free := conc - len(sem)
		if free <= 0 {
			continue
		}
		tasks, err := w.Store.Claim(ctx, w.now(), w.leaseDuration(), free)
		if err != nil {
			w.logger().Warn("pipeline claim failed", zap.Error(err))
			continue
		}
		for _, t := range tasks {
			sem <- struct{}{}
			go func(t Task) {
				defer func() { <-sem }()
				w.RunTask(ctx, t)
			}(t)
		}
	}
}

func (w *Worker) leaseDuration() time.Duration {
	if w.Lease > 0 {
		return w.Lease
	}
	return 2 * time.Minute
}

// RunOnce 认领并同步执行一批到期任务（测试与手动触发用），返回执行的任务数。
func (w *Worker) RunOnce(ctx context.Context, batch int) (int, error) {
	tasks, err := w.Store.Claim(ctx, w.now(), w.leaseDuration(), batch)
	if err != nil {
		return 0, err
	}
	for _, t := range tasks {
		w.RunTask(ctx, t)
	}
	return len(tasks), nil
}

func (w *Worker) acquireApp(pluginID string) bool {
	limit := w.PerApp
	if limit <= 0 {
		limit = 4
	}
	if pluginID == "" {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.perApp == nil {
		w.perApp = map[string]int{}
	}
	if w.perApp[pluginID] >= limit {
		return false
	}
	w.perApp[pluginID]++
	return true
}

func (w *Worker) releaseApp(pluginID string) {
	if pluginID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.perApp[pluginID] > 0 {
		w.perApp[pluginID]--
	}
}

// RunTask 执行一个已认领的任务并结算状态。
func (w *Worker) RunTask(ctx context.Context, t Task) {
	handler := w.Handlers[t.Kind]
	if handler == nil {
		_ = w.Store.Dead(ctx, t.ID, CodePermanent)
		return
	}
	if t.Attempt > t.MaxAttempts {
		// 租约反复过期（worker 崩溃）耗尽了次数。
		_ = w.Store.Dead(ctx, t.ID, CodeTimeout)
		return
	}
	if !w.acquireApp(t.PluginID) {
		_ = w.Store.Defer(ctx, t.ID, w.now().Add(2*time.Second), CodeBudget)
		return
	}
	defer w.releaseApp(t.PluginID)
	timeout := w.RunTimeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := safeHandle(runCtx, handler, t)
	w.settle(ctx, t, err)
}

func safeHandle(ctx context.Context, h TaskHandler, t Task) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &TaskError{Code: CodeHostError, Permanent: true}
		}
	}()
	return h.Handle(ctx, t)
}

func (w *Worker) settle(ctx context.Context, t Task, err error) {
	// 结算用独立上下文：任务超时不能让状态更新也失败。
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err == nil {
		if e := w.Store.Succeed(sctx, t.ID); e != nil {
			w.logger().Warn("pipeline settle failed", zap.Int64("task_id", t.ID), zap.Error(e))
		}
		return
	}
	var te *TaskError
	if !errors.As(err, &te) {
		code := CodeHostError
		if errors.Is(err, context.DeadlineExceeded) {
			code = CodeTimeout
		}
		te = &TaskError{Code: code, Err: err}
	}
	var settleErr error
	switch {
	case te.Cancel:
		settleErr = w.Store.Cancel(sctx, t.ID, te.Code)
	case te.DeferFor > 0:
		settleErr = w.Store.Defer(sctx, t.ID, w.now().Add(te.DeferFor), te.Code)
	case te.Permanent || t.Attempt >= t.MaxAttempts:
		w.logger().Warn("pipeline task dead-lettered",
			zap.Int64("task_id", t.ID), zap.String("plugin_id", t.PluginID), zap.String("kind", t.Kind),
			zap.String("code", te.Code), zap.Int("attempt", t.Attempt))
		settleErr = w.Store.Dead(sctx, t.ID, te.Code)
	default:
		settleErr = w.Store.Retry(sctx, t.ID, w.now().Add(Backoff(t.Attempt)), te.Code)
	}
	if settleErr != nil {
		w.logger().Warn("pipeline settle failed", zap.Int64("task_id", t.ID), zap.Error(settleErr))
	}
}
