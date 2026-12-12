package appext

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"go.uber.org/zap"
)

// RunnerStore 是调度器需要的存储能力（PGJobStore 实现）。
type RunnerStore interface {
	Claim(ctx context.Context, now time.Time, limits JobLimits, batch int) ([]Job, error)
	Expired(ctx context.Context, now time.Time, limit int) ([]Job, error)
	Complete(ctx context.Context, j Job, t Transition, now time.Time) (bool, error)
	Purge(ctx context.Context, finishedBefore, activityBefore time.Time) error
}

// JobExecutor 让宿主执行一次 on_job 并返回归类后的结果（*HostClient 实现）。
type JobExecutor interface {
	RunJob(ctx context.Context, pluginID string, req plugingo.JobRequest, timeout time.Duration) Outcome
}

// 调度器默认参数。
const (
	defaultRunnerConcurrency = 8
	defaultJobRunTimeout     = 60 * time.Second
	defaultRunnerPoll        = time.Second
	defaultPurgeEvery        = time.Hour
	activityRetention        = 30 * 24 * time.Hour
	expiredBatch             = 100
)

// JobRunner 是 core:jobs@1 的调度器：认领到期任务 → 以原邮箱主体复核授权 → 经宿主调用 on_job → 状态转移。
//
// 多个网关实例可并行运行：认领使用 FOR UPDATE SKIP LOCKED，结算用 run_count 栅栏。
// PostgreSQL 是唯一事实源，进程重启不丢任务（running 任务靠租约到期恢复）。
type JobRunner struct {
	Store    RunnerStore
	Plugins  PluginSource
	Access   AccessChecker
	Host     JobExecutor
	Limits   JobLimits
	Activity ActivityRecorder
	Logger   *zap.Logger
	Now      func() time.Time
	// Concurrency 是本进程同时执行的任务数上限（默认 8）。每应用并发另受 Limits.MaxRunningPerApp 约束。
	Concurrency int
	RunTimeout  time.Duration
	Poll        time.Duration
	// Paused 返回 true 时本轮不调度（备份恢复隔离期，对应 config.RestoreQuarantined）。
	Paused func() bool
}

func (r *JobRunner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *JobRunner) logger() *zap.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return zap.NewNop()
}

func (r *JobRunner) activity() ActivityRecorder {
	if r.Activity != nil {
		return r.Activity
	}
	return NopActivity{}
}

// Run 循环调度直到 ctx 结束。
func (r *JobRunner) Run(ctx context.Context) {
	poll := r.Poll
	if poll <= 0 {
		poll = defaultRunnerPoll
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	lastPurge := time.Time{}
	for ctx.Err() == nil {
		if r.Paused == nil || !r.Paused() {
			n, err := r.Tick(ctx)
			if err != nil && ctx.Err() == nil {
				r.logger().Warn("plugin job scheduler pass failed", zap.Error(err))
			}
			if now := r.now(); now.Sub(lastPurge) >= defaultPurgeEvery {
				lastPurge = now
				retention := r.Limits.WithDefaults().Retention
				if err := r.Store.Purge(ctx, now.Add(-retention), now.Add(-activityRetention)); err != nil && ctx.Err() == nil {
					r.logger().Warn("plugin job purge failed", zap.Error(err))
				}
			}
			if n > 0 && err == nil {
				continue // 还有积压：不等待下一个 tick
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Tick 执行一轮：回收失联任务 → 认领 → 并发执行并等待完成。返回处理的任务数。
func (r *JobRunner) Tick(ctx context.Context) (int, error) {
	limits := r.Limits.WithDefaults()
	now := r.now()
	processed := 0

	expired, err := r.Store.Expired(ctx, now, expiredBatch)
	if err != nil {
		return 0, err
	}
	for _, j := range expired {
		t := NextTransition(j, Outcome{Kind: OutcomeRetry, Code: "LEASE_EXPIRED", Msg: "worker lease expired"}, limits, now)
		if _, err := r.Store.Complete(ctx, j, t, now); err != nil {
			return processed, err
		}
		processed++
	}

	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = defaultRunnerConcurrency
	}
	jobs, err := r.Store.Claim(ctx, now, limits, concurrency)
	if err != nil {
		return processed, err
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.execute(ctx, j, limits)
		}()
	}
	wg.Wait()
	return processed + len(jobs), nil
}

// execute 复核授权、执行并结算一个已认领（status=running）的任务。
func (r *JobRunner) execute(ctx context.Context, j Job, limits JobLimits) {
	started := r.now()
	outcome := r.decide(ctx, j)
	// 结算必须在 ctx 取消（进程关闭）后也尽量完成，否则任务要等租约过期才恢复。
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := r.now()
	t := NextTransition(j, outcome, limits, now)
	applied, err := r.Store.Complete(settleCtx, j, t, now)
	if err != nil {
		r.logger().Warn("plugin job settle failed", zap.Int64("job_id", j.ID), zap.String("plugin_id", j.PluginID), zap.Error(err))
		return
	}
	result := outcome.Code
	if outcome.Kind == OutcomeSuccess {
		result = "ok"
	}
	if !applied {
		result = "superseded" // 任务在执行期间被取消 / 已被他人结算
	}
	r.activity().Record(settleCtx, Activity{
		TenantID: j.TenantID, Kind: ActivityJobRun, PluginID: j.PluginID, Subject: j.Export, MailboxID: j.MailboxID,
		Depth: j.OriginDepth, Outcome: result, Duration: now.Sub(started),
	})
}

// decide 返回一次执行的结果：先复核授权（撤权 / 移出范围的任务在执行前被拒），再调用宿主。
func (r *JobRunner) decide(ctx context.Context, j Job) Outcome {
	decision, code, err := AuthorizeJob(ctx, r.Plugins, r.Access, j)
	if err != nil {
		r.logger().Warn("plugin job authorization unavailable", zap.Int64("job_id", j.ID), zap.String("plugin_id", j.PluginID), zap.Error(err))
		return Outcome{Kind: OutcomeDefer, Code: CodeInternal, Msg: "authorization check unavailable"}
	}
	switch decision {
	case DecisionDeny:
		return Outcome{Kind: OutcomePermanent, Code: code, Msg: "application access was revoked before execution"}
	case DecisionDefer:
		return Outcome{Kind: OutcomeDefer, Code: code, Msg: "application is not currently available"}
	}
	timeout := r.RunTimeout
	if timeout <= 0 {
		timeout = defaultJobRunTimeout
	}
	var payload = j.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	req := plugingo.JobRequest{
		JobID: j.ID, Export: j.Export, Payload: payload, TenantID: j.TenantID, MailboxID: j.MailboxID,
		Attempt: j.Attempt + 1, Cron: j.ScheduleKind == ScheduleCron, Depth: j.OriginDepth, ScheduledAt: j.RunAt.Unix(),
	}
	return r.Host.RunJob(ctx, j.PluginID, req, timeout)
}
