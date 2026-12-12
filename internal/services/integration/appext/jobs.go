package appext

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// core:jobs@1（EX-21、设计 §5.5）。
//
// PostgreSQL（integration.plugin_jobs）是任务队列的唯一事实源。语义是「至少一次」：
// 租约过期（worker 崩溃）会重新入队，应用应以 JobRequest.JobID 做幂等。
// 既有 manifest ticks[] 不受影响。

// 任务状态。
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
	JobCanceled  = "canceled"
)

// 调度类型。
const (
	ScheduleAt   = "at"
	ScheduleCron = "cron"
)

// MaxCallDepth 是调用链（能力调用 / 事件 / 任务）允许的最大深度（EX-14）。
const MaxCallDepth = 3

// JobLimits 是 core:jobs@1 的限额。零值字段取默认值（见 WithDefaults）。
type JobLimits struct {
	// MaxJobsPerApp 限制每个应用未结束（queued + running）任务总数。
	MaxJobsPerApp int
	// MaxJobsPerMailbox 限制每个（应用, 邮箱）未结束任务数。
	MaxJobsPerMailbox int
	// MaxRunningPerApp 限制每个应用同时执行的任务数（并发）。
	MaxRunningPerApp int
	// MaxPayloadBytes 限制 payload 序列化后的字节数。
	MaxPayloadBytes int
	// MaxHorizon 限制 at / delay 距今的最远时间。
	MaxHorizon time.Duration
	// DefaultMaxAttempts / MaxMaxAttempts 是重试上限（含首次执行）的默认值与可申请的最大值。
	DefaultMaxAttempts int
	MaxMaxAttempts     int
	// RetryBase / RetryCap 是失败退避：base * 2^(n-1)，不超过 cap。
	RetryBase time.Duration
	RetryCap  time.Duration
	// Lease 是执行租约：超过该时间仍未回报即视为 worker 崩溃并回收。
	Lease time.Duration
	// MaxDeferral 是应用繁忙 / 熔断时顺延执行的最长累计时间，超过则放弃。
	MaxDeferral time.Duration
	// Retention 是已结束任务的保留时间（之后清理，幂等键随之失效）。
	Retention time.Duration
}

// WithDefaults 返回补齐默认值的副本。
func (l JobLimits) WithDefaults() JobLimits {
	setInt := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	setDur := func(v *time.Duration, def time.Duration) {
		if *v <= 0 {
			*v = def
		}
	}
	setInt(&l.MaxJobsPerApp, 1000)
	setInt(&l.MaxJobsPerMailbox, 100)
	setInt(&l.MaxRunningPerApp, 4)
	setInt(&l.MaxPayloadBytes, 64*1024)
	setInt(&l.DefaultMaxAttempts, 5)
	setInt(&l.MaxMaxAttempts, 20)
	setDur(&l.MaxHorizon, 366*24*time.Hour)
	setDur(&l.RetryBase, 30*time.Second)
	setDur(&l.RetryCap, time.Hour)
	setDur(&l.Lease, 2*time.Minute)
	setDur(&l.MaxDeferral, 24*time.Hour)
	setDur(&l.Retention, 7*24*time.Hour)
	return l
}

// Job 是 integration.plugin_jobs 的一行（payload 仅在内部使用，对外 JobView 不含 payload）。
type Job struct {
	ID             int64
	TenantID       int64
	PluginID       string
	MailboxID      int64 // 0 = 应用级任务
	Export         string
	Payload        json.RawMessage
	IdempotencyKey string
	ScheduleKind   string
	CronExpr       string
	CronTZ         string
	RequiredScopes []string
	Status         string
	RunAt          time.Time
	Attempt        int
	MaxAttempts    int
	RunCount       int64
	OriginDepth    int
	DeferredSince  *time.Time
	LastErrorCode  string
	LastError      string
	LastRunAt      *time.Time
	FinishedAt     *time.Time
	CreatedAt      time.Time
}

// JobView 是返回给应用的任务视图（不含 payload：应用自己持有数据）。
type JobView struct {
	ID             int64      `json:"id"`
	Export         string     `json:"export"`
	Status         string     `json:"status"`
	ScheduleKind   string     `json:"schedule_kind"`
	Cron           string     `json:"cron,omitempty"`
	Timezone       string     `json:"timezone,omitempty"`
	RunAt          time.Time  `json:"run_at"`
	Attempt        int        `json:"attempt"`
	MaxAttempts    int        `json:"max_attempts"`
	RunCount       int64      `json:"run_count"`
	MailboxID      int64      `json:"mailbox_id,omitempty"`
	IdempotencyKey string     `json:"idempotency_key,omitempty"`
	LastErrorCode  string     `json:"last_error_code,omitempty"`
	LastRunAt      *time.Time `json:"last_run_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// View 转换为对外视图。
func (j Job) View() JobView {
	v := JobView{
		ID: j.ID, Export: j.Export, Status: j.Status, ScheduleKind: j.ScheduleKind, Cron: j.CronExpr,
		RunAt: j.RunAt, Attempt: j.Attempt, MaxAttempts: j.MaxAttempts, RunCount: j.RunCount,
		MailboxID: j.MailboxID, IdempotencyKey: j.IdempotencyKey, LastErrorCode: j.LastErrorCode,
		LastRunAt: j.LastRunAt, FinishedAt: j.FinishedAt, CreatedAt: j.CreatedAt,
	}
	if j.ScheduleKind == ScheduleCron {
		v.Timezone = j.CronTZ
	}
	return v
}

// EnqueueRequest 是 enqueue 的请求体：at / delay / cron 恰好填写一个。
type EnqueueRequest struct {
	// At 是绝对时间（RFC 3339）。
	At string `json:"at,omitempty"`
	// Delay 是相对当前的延迟（Go duration，如 "90s"、"15m"）。
	Delay string `json:"delay,omitempty"`
	// Cron 是 5 段 cron 表达式；Timezone 默认 UTC（也可用应用声明的 IANA 时区）。
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	// Export 是任务处理器名，经 on_job 导出分发（默认 "default"）。
	Export  string          `json:"export,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// IdempotencyKey 相同的重复 enqueue 返回同一个任务（保留期内）。
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Scopes 是执行时必须仍然持有的成员委托 scope（须是应用 delegated_scopes 的子集）。
	Scopes      []string `json:"scopes,omitempty"`
	MaxAttempts int      `json:"max_attempts,omitempty"`
}

// Principal 是调用主体：由核心注入，永远不来自请求体。
type Principal struct {
	PluginID  string
	TenantID  int64
	MailboxID int64 // 0 = 应用级（无成员委托）
	// Depth 是当前调用链已经经过的 broker / 事件 / 任务跳数（0 = 起点）。
	Depth int
}

// AccessChecker 判定邮箱对应用的启用范围与成员委托 scope（plugin.PGWorkspaceAccessStore 实现）。
type AccessChecker interface {
	IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error)
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
}

// PluginSource 读取应用记录（plugin.PGStore 实现）。
type PluginSource interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

var (
	exportNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	scopeTokenPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@/-]{0,127}$`)
)

// DefaultJobExport 是 enqueue 省略 export 时的处理器名。
const DefaultJobExport = "default"

// JobPlan 是校验后的入队计划（纯数据，便于测试）。
type JobPlan struct {
	Kind        string
	RunAt       time.Time
	Cron        string
	TZ          string
	Export      string
	Payload     json.RawMessage
	Key         string
	Scopes      []string
	MaxAttempts int
}

// PlanJob 校验 EnqueueRequest 并计算首次执行时间。now 为当前时间。
func PlanJob(req EnqueueRequest, limits JobLimits, now time.Time) (JobPlan, error) {
	limits = limits.WithDefaults()
	set := 0
	for _, s := range []string{req.At, req.Delay, req.Cron} {
		if strings.TrimSpace(s) != "" {
			set++
		}
	}
	if set != 1 {
		return JobPlan{}, NewError(CodeInvalidRequest, "exactly one of at, delay or cron is required")
	}
	plan := JobPlan{Export: strings.TrimSpace(req.Export), Key: strings.TrimSpace(req.IdempotencyKey)}
	if plan.Export == "" {
		plan.Export = DefaultJobExport
	}
	if !exportNamePattern.MatchString(plan.Export) {
		return JobPlan{}, NewError(CodeInvalidRequest, "export must match %s", exportNamePattern)
	}
	if plan.Key != "" && (len(plan.Key) > 128 || !utf8.ValidString(plan.Key) || strings.ContainsAny(plan.Key, "\x00\r\n")) {
		return JobPlan{}, NewError(CodeInvalidRequest, "idempotency_key must be 1-128 printable characters")
	}
	switch {
	case strings.TrimSpace(req.Cron) != "":
		sched, err := ParseCron(req.Cron, req.Timezone)
		if err != nil {
			return JobPlan{}, NewError(CodeInvalidRequest, "%v", err)
		}
		next, ok := sched.Next(now)
		if !ok {
			return JobPlan{}, NewError(CodeInvalidRequest, "cron expression never fires")
		}
		plan.Kind, plan.Cron, plan.RunAt = ScheduleCron, sched.String(), next
		plan.TZ = "UTC"
		if tz := strings.TrimSpace(req.Timezone); tz != "" && !strings.EqualFold(tz, "UTC") {
			plan.TZ = sched.Location().String()
		}
	case strings.TrimSpace(req.Delay) != "":
		d, err := time.ParseDuration(strings.TrimSpace(req.Delay))
		if err != nil || d < 0 {
			return JobPlan{}, NewError(CodeInvalidRequest, "delay must be a non-negative duration such as 90s")
		}
		plan.Kind, plan.RunAt = ScheduleAt, now.Add(d)
	default:
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(req.At))
		if err != nil {
			return JobPlan{}, NewError(CodeInvalidRequest, "at must be an RFC 3339 timestamp")
		}
		plan.Kind, plan.RunAt = ScheduleAt, at.UTC()
	}
	if plan.Kind == ScheduleAt && plan.RunAt.Before(now) {
		plan.RunAt = now // 过去的时间视为「立即」，避免因时钟偏差拒绝。
	}
	if plan.RunAt.Sub(now) > limits.MaxHorizon {
		return JobPlan{}, NewError(CodeInvalidRequest, "job is scheduled further than %s ahead", limits.MaxHorizon)
	}

	payload := bytesTrim(req.Payload)
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if !json.Valid(payload) {
		return JobPlan{}, NewError(CodePayloadInvalid, "payload must be valid JSON")
	}
	if len(payload) > limits.MaxPayloadBytes {
		return JobPlan{}, NewError(CodePayloadTooLarge, "payload exceeds %d bytes", limits.MaxPayloadBytes)
	}
	plan.Payload = payload

	for _, scope := range req.Scopes {
		if !scopeTokenPattern.MatchString(scope) {
			return JobPlan{}, NewError(CodeInvalidRequest, "invalid scope %q", scope)
		}
	}
	plan.Scopes = normalizeStrings(req.Scopes)
	if len(plan.Scopes) > 16 {
		return JobPlan{}, NewError(CodeInvalidRequest, "too many scopes")
	}
	plan.MaxAttempts = req.MaxAttempts
	switch {
	case plan.MaxAttempts == 0:
		plan.MaxAttempts = limits.DefaultMaxAttempts
	case plan.MaxAttempts < 1 || plan.MaxAttempts > limits.MaxMaxAttempts:
		return JobPlan{}, NewError(CodeInvalidRequest, "max_attempts must be in [1, %d]", limits.MaxMaxAttempts)
	}
	return plan, nil
}

func bytesTrim(b json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(b)))
}

func normalizeStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// ---------------------------------------------------------------------------
// 状态机（纯函数）
// ---------------------------------------------------------------------------

// OutcomeKind 是一次执行的结果类别。
type OutcomeKind int

// 执行结果类别。
const (
	OutcomeSuccess   OutcomeKind = iota // 应用返回成功
	OutcomeRetry                        // 可重试失败（应用报错 / 超时 / 宿主不可达）
	OutcomePermanent                    // 不可重试（撤权、EXPORT_MISSING、应用声明不重试）
	OutcomeDefer                        // 应用繁忙或熔断中：顺延，不消耗重试次数
)

// Outcome 描述一次执行的结果。Code 是稳定错误码（不含载荷内容）。
type Outcome struct {
	Kind OutcomeKind
	Code string
	Msg  string
}

// Transition 是对任务行的状态更新（fence 由存储层用 run_count 保证）。
type Transition struct {
	Status        string
	RunAt         time.Time
	Attempt       int
	DeferredSince *time.Time
	LastErrorCode string
	LastError     string
	Finished      bool // 写入 finished_at
}

// Backoff 返回第 n 次失败（n ≥ 1）后的重试等待。
func (l JobLimits) Backoff(n int) time.Duration {
	l = l.WithDefaults()
	shift := min(max(n-1, 0), 20)
	d := l.RetryBase << uint(shift)
	if d <= 0 || d > l.RetryCap {
		d = l.RetryCap
	}
	return d
}

// NextTransition 计算一次执行结果对应的状态转移。
// cron 任务在「重试耗尽」后仍会排入下一个触发点；不可重试的失败（撤权等）则终止任务。
func NextTransition(j Job, o Outcome, limits JobLimits, now time.Time) Transition {
	limits = limits.WithDefaults()
	nextCron := func() (time.Time, bool) {
		if j.ScheduleKind != ScheduleCron {
			return time.Time{}, false
		}
		sched, err := ParseCron(j.CronExpr, j.CronTZ)
		if err != nil {
			return time.Time{}, false
		}
		return sched.Next(now)
	}
	failTerminal := func(code, msg string, stopCron bool) Transition {
		if !stopCron {
			if next, ok := nextCron(); ok {
				return Transition{Status: JobQueued, RunAt: next, Attempt: 0, LastErrorCode: code, LastError: msg}
			}
		}
		return Transition{Status: JobFailed, RunAt: j.RunAt, Attempt: j.Attempt, LastErrorCode: code, LastError: msg, Finished: true}
	}
	switch o.Kind {
	case OutcomeSuccess:
		if next, ok := nextCron(); ok {
			return Transition{Status: JobQueued, RunAt: next, Attempt: 0}
		}
		return Transition{Status: JobSucceeded, RunAt: j.RunAt, Attempt: 0, Finished: true}
	case OutcomeDefer:
		since := now
		if j.DeferredSince != nil {
			since = *j.DeferredSince
		}
		if now.Sub(since) > limits.MaxDeferral {
			return failTerminal("DEFERRED_TOO_LONG", "application stayed unavailable too long", true)
		}
		wait := min(max(limits.RetryBase/6, 5*time.Second), time.Minute)
		return Transition{Status: JobQueued, RunAt: now.Add(wait), Attempt: j.Attempt, DeferredSince: &since,
			LastErrorCode: o.Code, LastError: o.Msg}
	case OutcomeRetry:
		attempt := j.Attempt + 1
		if attempt >= j.MaxAttempts {
			return failTerminal(o.Code, o.Msg, false)
		}
		return Transition{Status: JobQueued, RunAt: now.Add(limits.Backoff(attempt)), Attempt: attempt,
			LastErrorCode: o.Code, LastError: o.Msg}
	default: // OutcomePermanent
		return failTerminal(o.Code, o.Msg, true)
	}
}

// ---------------------------------------------------------------------------
// 执行时授权
// ---------------------------------------------------------------------------

// Decision 是执行前复核的结论。
type Decision int

// 复核结论。
const (
	DecisionAllow Decision = iota
	DecisionDeny           // 永久拒绝（撤权 / 移出范围 / 失去批准）：任务终止，不执行
	DecisionDefer          // 暂时不可用（应用停用 / 升级中 / 熔断）：顺延，不执行
)

// AuthorizeJob 在执行前以原邮箱主体重新检查应用状态、AppAccess 与成员委托 scope。
// 它是「撤权后已入队任务在执行前被拒」的唯一判定点。
func AuthorizeJob(ctx context.Context, plugins PluginSource, access AccessChecker, j Job) (Decision, string, error) {
	rec, err := plugins.GetPlugin(ctx, j.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return DecisionDeny, CodeNotFound, nil
	}
	if err != nil {
		return DecisionDefer, "", err
	}
	if rec.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion || !rec.ApprovedByOperator ||
		!slices.Contains(rec.ApprovedHostCapabilities, contracts.HostCapabilityJobs) {
		return DecisionDeny, CodeAccessDenied, nil
	}
	if !rec.Enabled {
		return DecisionDefer, CodeAccessDenied, nil
	}
	switch rec.Status {
	case plugin.StatusRunning, plugin.StatusDegraded:
	case plugin.StatusPendingReapproval:
		if rec.ActiveVersion == "" {
			return DecisionDefer, CodeAccessDenied, nil
		}
	default:
		return DecisionDefer, CodeAccessDenied, nil
	}
	if j.MailboxID <= 0 {
		return DecisionAllow, "", nil
	}
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, j.PluginID, j.TenantID, j.MailboxID)
	if err != nil {
		return DecisionDefer, "", err
	}
	if !enabled {
		return DecisionDeny, CodeAccessDenied, nil
	}
	if len(j.RequiredScopes) > 0 {
		ok, err := access.HasDelegatedScopes(ctx, j.TenantID, j.MailboxID, j.PluginID, j.RequiredScopes)
		if err != nil {
			return DecisionDefer, "", err
		}
		if !ok {
			return DecisionDeny, CodeAccessDenied, nil
		}
	}
	return DecisionAllow, "", nil
}

// ---------------------------------------------------------------------------
// 服务层
// ---------------------------------------------------------------------------

// JobStore 是任务持久化接口（PGJobStore 实现）。
type JobStore interface {
	// Insert 插入任务，受每应用 / 每邮箱总量限额约束，并在幂等键冲突时返回已有任务（created=false）。
	Insert(ctx context.Context, j Job, limits JobLimits) (Job, bool, error)
	Get(ctx context.Context, pluginID string, id int64) (Job, error)
	List(ctx context.Context, pluginID string, filter JobFilter) ([]Job, error)
	Cancel(ctx context.Context, pluginID string, id int64, now time.Time) (Job, error)
}

// JobFilter 是 list 的过滤条件。
type JobFilter struct {
	Status    string
	MailboxID int64 // 0 = 不限
	Limit     int
	AfterID   int64
}

// ErrJobNotFound 表示任务不存在或不属于该应用。
var ErrJobNotFound = NewError(CodeNotFound, "job not found")

// JobService 是 core:jobs@1 的服务层：入队时校验，取消 / 列表 / 状态只作用于调用应用自己的任务。
type JobService struct {
	Store   JobStore
	Plugins PluginSource
	Access  AccessChecker
	Limits  JobLimits
	Now     func() time.Time
}

func (s *JobService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Enqueue 入队一个任务。主体的邮箱（若有）必须当前对该应用启用，且持有所请求的委托 scope。
func (s *JobService) Enqueue(ctx context.Context, p Principal, req EnqueueRequest) (JobView, bool, error) {
	if p.PluginID == "" {
		return JobView{}, false, NewError(CodeAccessDenied, "plugin identity is required")
	}
	limits := s.Limits.WithDefaults()
	if p.Depth >= MaxCallDepth {
		return JobView{}, false, NewError(CodeDepthExceeded, "call chain is already %d deep; jobs cannot be enqueued from here", p.Depth)
	}
	plan, err := PlanJob(req, limits, s.now())
	if err != nil {
		return JobView{}, false, err
	}
	rec, err := s.Plugins.GetPlugin(ctx, p.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return JobView{}, false, NewError(CodeNotFound, "application %q not found", p.PluginID)
	}
	if err != nil {
		return JobView{}, false, err
	}
	for _, scope := range plan.Scopes {
		if !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
			return JobView{}, false, NewError(CodeInvalidRequest, "scope %q is not declared in delegated_scopes", scope)
		}
	}
	if len(plan.Scopes) > 0 && p.MailboxID <= 0 {
		return JobView{}, false, NewError(CodeInvalidRequest, "scopes require a mailbox principal")
	}
	if p.MailboxID > 0 {
		tenant := max(p.TenantID, 1)
		enabled, err := s.Access.IsEnabled(ctx, plugin.AppPlugin, p.PluginID, tenant, p.MailboxID)
		if err != nil {
			return JobView{}, false, err
		}
		if !enabled {
			return JobView{}, false, NewError(CodeAccessDenied, "application is not enabled for this mailbox")
		}
		if len(plan.Scopes) > 0 {
			ok, err := s.Access.HasDelegatedScopes(ctx, tenant, p.MailboxID, p.PluginID, plan.Scopes)
			if err != nil {
				return JobView{}, false, err
			}
			if !ok {
				return JobView{}, false, NewError(CodeAccessDenied, "mailbox has not granted the requested scopes")
			}
		}
	}
	job := Job{
		TenantID: max(p.TenantID, 1), PluginID: p.PluginID, MailboxID: p.MailboxID, Export: plan.Export,
		Payload: plan.Payload, IdempotencyKey: plan.Key, ScheduleKind: plan.Kind, CronExpr: plan.Cron,
		CronTZ: plan.TZ, RequiredScopes: plan.Scopes, Status: JobQueued, RunAt: plan.RunAt,
		MaxAttempts: plan.MaxAttempts, OriginDepth: p.Depth,
	}
	if plan.Kind == ScheduleAt {
		job.CronTZ = "UTC"
	}
	stored, created, err := s.Store.Insert(ctx, job, limits)
	if err != nil {
		return JobView{}, false, err
	}
	return stored.View(), created, nil
}

// visibleTo 判断任务对主体是否可见：应用级主体（无邮箱）看得到本应用的全部任务；
// 成员委托主体只看得到自己邮箱的任务（不能经 status / cancel / list 窥探同一应用里其它邮箱的任务）。
func (j Job) visibleTo(p Principal) bool {
	return p.MailboxID <= 0 || j.MailboxID == p.MailboxID
}

// Cancel 取消调用应用自己的任务（运行中的任务不会被打断，但不会再被调度 / 重试）。
func (s *JobService) Cancel(ctx context.Context, p Principal, id int64) (JobView, error) {
	existing, err := s.Store.Get(ctx, p.PluginID, id)
	if err != nil {
		return JobView{}, err
	}
	if !existing.visibleTo(p) {
		return JobView{}, ErrJobNotFound
	}
	j, err := s.Store.Cancel(ctx, p.PluginID, id, s.now())
	if err != nil {
		return JobView{}, err
	}
	return j.View(), nil
}

// Status 返回调用应用自己的任务状态；其他应用（或其它邮箱）的任务一律「不存在」。
func (s *JobService) Status(ctx context.Context, p Principal, id int64) (JobView, error) {
	j, err := s.Store.Get(ctx, p.PluginID, id)
	if err != nil {
		return JobView{}, err
	}
	if !j.visibleTo(p) {
		return JobView{}, ErrJobNotFound
	}
	return j.View(), nil
}

// List 列出调用应用自己的任务（按 id 升序游标分页）；成员委托主体只列出自己邮箱的任务。
func (s *JobService) List(ctx context.Context, p Principal, f JobFilter) ([]JobView, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	if f.Status != "" && !slices.Contains([]string{JobQueued, JobRunning, JobSucceeded, JobFailed, JobCanceled}, f.Status) {
		return nil, NewError(CodeInvalidRequest, "unknown status %q", f.Status)
	}
	if p.MailboxID > 0 {
		f.MailboxID = p.MailboxID
	}
	jobs, err := s.Store.List(ctx, p.PluginID, f)
	if err != nil {
		return nil, err
	}
	out := make([]JobView, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.View())
	}
	return out, nil
}

// quotaError 构造统一的配额错误。
func quotaError(what string, limit int) *Error {
	return NewError(CodeQuotaExceeded, "%s limit of %d reached", what, limit)
}
