package appext

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

var t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err == nil {
		return ""
	}
	return "NON_APPEXT:" + err.Error()
}

func TestPlanJobExactlyOneSchedule(t *testing.T) {
	limits := JobLimits{}.WithDefaults()
	for name, req := range map[string]EnqueueRequest{
		"none":    {},
		"two":     {Delay: "1m", At: t0.Format(time.RFC3339)},
		"three":   {Delay: "1m", At: t0.Format(time.RFC3339), Cron: "* * * * *"},
		"bad at":  {At: "tomorrow"},
		"bad dly": {Delay: "-5m"},
		"far":     {Delay: "99999h"},
		"bad exp": {Delay: "1m", Export: "has space"},
		"big":     {Delay: "1m", Payload: []byte(`"` + strings.Repeat("x", 70*1024) + `"`)},
		"bad js":  {Delay: "1m", Payload: []byte(`{oops`)},
		"attempt": {Delay: "1m", MaxAttempts: 99},
		"scope":   {Delay: "1m", Scopes: []string{"bad scope"}},
		"cron tz": {Cron: "* * * * *", Timezone: "Nowhere/Land"},
	} {
		if _, err := PlanJob(req, limits, t0); err == nil {
			t.Errorf("%s: PlanJob unexpectedly succeeded", name)
		}
	}
	plan, err := PlanJob(EnqueueRequest{Delay: "90s", Export: "sync"}, limits, t0)
	if err != nil || !plan.RunAt.Equal(t0.Add(90*time.Second)) || plan.Export != "sync" || plan.Kind != ScheduleAt || plan.MaxAttempts != 5 {
		t.Fatalf("delay plan = %+v, %v", plan, err)
	}
	plan, err = PlanJob(EnqueueRequest{Cron: "0 9 * * *", Timezone: "Asia/Shanghai"}, limits, t0)
	if err != nil || plan.Kind != ScheduleCron || plan.TZ != "Asia/Shanghai" || !plan.RunAt.Equal(time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("cron plan = %+v, %v", plan, err)
	}
	past, err := PlanJob(EnqueueRequest{At: t0.Add(-time.Hour).Format(time.RFC3339)}, limits, t0)
	if err != nil || !past.RunAt.Equal(t0) {
		t.Fatalf("past at must run immediately: %+v, %v", past, err)
	}
}

func TestNextTransitionRetryCapAndBackoff(t *testing.T) {
	limits := JobLimits{RetryBase: 10 * time.Second, RetryCap: time.Minute}.WithDefaults()
	j := Job{ScheduleKind: ScheduleAt, MaxAttempts: 3, Status: JobRunning}
	retry := Outcome{Kind: OutcomeRetry, Code: "BOOM"}

	tr := NextTransition(j, retry, limits, t0)
	if tr.Status != JobQueued || tr.Attempt != 1 || !tr.RunAt.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("first failure = %+v", tr)
	}
	j.Attempt = tr.Attempt
	tr = NextTransition(j, retry, limits, t0)
	if tr.Status != JobQueued || tr.Attempt != 2 || !tr.RunAt.Equal(t0.Add(20*time.Second)) {
		t.Fatalf("second failure = %+v", tr)
	}
	j.Attempt = tr.Attempt
	tr = NextTransition(j, retry, limits, t0)
	if tr.Status != JobFailed || !tr.Finished || tr.LastErrorCode != "BOOM" {
		t.Fatalf("retry cap (max_attempts=3) must fail the job: %+v", tr)
	}
	// 退避被封顶。
	if d := limits.Backoff(30); d != time.Minute {
		t.Fatalf("Backoff(30) = %s, want cap %s", d, time.Minute)
	}
}

func TestNextTransitionCronAndDefer(t *testing.T) {
	limits := JobLimits{}.WithDefaults()
	cron := Job{ScheduleKind: ScheduleCron, CronExpr: "*/10 * * * *", CronTZ: "UTC", MaxAttempts: 2, Status: JobRunning, Attempt: 1}
	// 成功：排入下一个触发点，重试计数清零。
	tr := NextTransition(cron, Outcome{Kind: OutcomeSuccess}, limits, t0)
	if tr.Status != JobQueued || tr.Attempt != 0 || !tr.RunAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("cron success = %+v", tr)
	}
	// 重试耗尽：周期任务不终止，排入下一个触发点。
	tr = NextTransition(cron, Outcome{Kind: OutcomeRetry, Code: "BOOM"}, limits, t0)
	if tr.Status != JobQueued || tr.Attempt != 0 || tr.LastErrorCode != "BOOM" {
		t.Fatalf("cron retry exhausted = %+v", tr)
	}
	// 撤权（永久失败）终止周期任务。
	tr = NextTransition(cron, Outcome{Kind: OutcomePermanent, Code: CodeAccessDenied}, limits, t0)
	if tr.Status != JobFailed || !tr.Finished {
		t.Fatalf("cron permanent failure must stop the job: %+v", tr)
	}
	// 顺延不消耗重试次数；超过上限则放弃。
	at := Job{ScheduleKind: ScheduleAt, MaxAttempts: 3, Attempt: 2, Status: JobRunning}
	tr = NextTransition(at, Outcome{Kind: OutcomeDefer, Code: CodeRateLimited}, limits, t0)
	if tr.Status != JobQueued || tr.Attempt != 2 || tr.DeferredSince == nil || !tr.RunAt.After(t0) {
		t.Fatalf("defer = %+v", tr)
	}
	since := t0.Add(-limits.MaxDeferral - time.Minute)
	at.DeferredSince = &since
	tr = NextTransition(at, Outcome{Kind: OutcomeDefer, Code: CodeRateLimited}, limits, t0)
	if tr.Status != JobFailed || tr.LastErrorCode != "DEFERRED_TOO_LONG" {
		t.Fatalf("defer too long = %+v", tr)
	}
}

func jobsFixture(t *testing.T) (*JobService, *memJobs, *fakeAccess, *fakePlugins) {
	t.Helper()
	plugins := newFakePlugins(v5Record("crm", nil), v5Record("other", nil))
	access := newFakeAccess()
	access.grant("crm", 7, true)
	access.grant("crm", 8, true)
	store := newMemJobs()
	svc := &JobService{Store: store, Plugins: plugins, Access: access, Now: func() time.Time { return t0 }}
	return svc, store, access, plugins
}

func TestJobServiceEnqueueValidation(t *testing.T) {
	svc, store, access, _ := jobsFixture(t)
	ctx := context.Background()
	p := Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}

	view, created, err := svc.Enqueue(ctx, p, EnqueueRequest{Delay: "1m", Export: "sync", Scopes: []string{"notes:read"}, IdempotencyKey: "k1"})
	if err != nil || !created || view.Status != JobQueued || view.MailboxID != 7 {
		t.Fatalf("Enqueue = %+v created=%v err=%v", view, created, err)
	}
	// 相同幂等键返回同一任务。
	again, created, err := svc.Enqueue(ctx, p, EnqueueRequest{Delay: "5m", IdempotencyKey: "k1"})
	if err != nil || created || again.ID != view.ID {
		t.Fatalf("idempotent enqueue = %+v created=%v err=%v", again, created, err)
	}
	if store.insert != 1 {
		t.Fatalf("inserted %d rows, want 1", store.insert)
	}
	// 未声明的 scope、邮箱未启用、邮箱未授予 scope、调用链过深。
	if _, _, err := svc.Enqueue(ctx, p, EnqueueRequest{Delay: "1m", Scopes: []string{"mail:read"}}); errCode(err) != CodeInvalidRequest {
		t.Fatalf("undeclared scope: %v", err)
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 99}, EnqueueRequest{Delay: "1m"}); errCode(err) != CodeAccessDenied {
		t.Fatalf("mailbox not enabled: %v", err)
	}
	access.grant("crm", 9, false)
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 9}, EnqueueRequest{Delay: "1m", Scopes: []string{"notes:read"}}); errCode(err) != CodeAccessDenied {
		t.Fatalf("scope not granted: %v", err)
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 7, Depth: MaxCallDepth}, EnqueueRequest{Delay: "1m"}); errCode(err) != CodeDepthExceeded {
		t.Fatalf("depth: %v", err)
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm"}, EnqueueRequest{Delay: "1m", Scopes: []string{"notes:read"}}); errCode(err) != CodeInvalidRequest {
		t.Fatalf("scopes without mailbox: %v", err)
	}
}

func TestJobServiceQuotas(t *testing.T) {
	svc, _, access, _ := jobsFixture(t)
	svc.Limits = JobLimits{MaxJobsPerApp: 3, MaxJobsPerMailbox: 2}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 7}, EnqueueRequest{Delay: "1m"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 7}, EnqueueRequest{Delay: "1m"}); errCode(err) != CodeQuotaExceeded {
		t.Fatalf("per-mailbox quota: %v", err)
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 8}, EnqueueRequest{Delay: "1m"}); err != nil {
		t.Fatal(err)
	}
	access.grant("crm", 9, false)
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 9}, EnqueueRequest{Delay: "1m"}); errCode(err) != CodeQuotaExceeded {
		t.Fatalf("per-app total quota: %v", err)
	}
	// 配额按应用隔离。
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "other"}, EnqueueRequest{Delay: "1m"}); err != nil {
		t.Fatalf("other app must have its own quota: %v", err)
	}
}

func TestJobServiceIsolation(t *testing.T) {
	svc, _, _, _ := jobsFixture(t)
	ctx := context.Background()
	mine, _, _ := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 7}, EnqueueRequest{Delay: "1m"})
	theirs, _, _ := svc.Enqueue(ctx, Principal{PluginID: "crm", MailboxID: 8}, EnqueueRequest{Delay: "1m"})
	app, _, _ := svc.Enqueue(ctx, Principal{PluginID: "crm"}, EnqueueRequest{Delay: "1m"})

	// 其它应用既看不到也取消不了。
	if _, err := svc.Status(ctx, Principal{PluginID: "other"}, mine.ID); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("foreign status: %v", err)
	}
	if _, err := svc.Cancel(ctx, Principal{PluginID: "other"}, mine.ID); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("foreign cancel: %v", err)
	}
	// 成员委托主体看不到同一应用里其它邮箱 / 应用级的任务。
	for _, id := range []int64{theirs.ID, app.ID} {
		if _, err := svc.Status(ctx, Principal{PluginID: "crm", MailboxID: 7}, id); !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("cross-mailbox status(%d): %v", id, err)
		}
		if _, err := svc.Cancel(ctx, Principal{PluginID: "crm", MailboxID: 7}, id); !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("cross-mailbox cancel(%d): %v", id, err)
		}
	}
	list, err := svc.List(ctx, Principal{PluginID: "crm", MailboxID: 7}, JobFilter{MailboxID: 8})
	if err != nil || len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("delegated list must be forced to its own mailbox: %+v, %v", list, err)
	}
	all, _ := svc.List(ctx, Principal{PluginID: "crm"}, JobFilter{})
	if len(all) != 3 {
		t.Fatalf("app-level list = %d jobs, want 3", len(all))
	}
	got, err := svc.Cancel(ctx, Principal{PluginID: "crm", MailboxID: 7}, mine.ID)
	if err != nil || got.Status != JobCanceled {
		t.Fatalf("cancel own job = %+v, %v", got, err)
	}
}

func TestAuthorizeJobRevocation(t *testing.T) {
	ctx := context.Background()
	job := Job{ID: 1, PluginID: "crm", TenantID: 1, MailboxID: 7, RequiredScopes: []string{"notes:read"}}
	decide := func(plugins PluginSource, access AccessChecker) Decision {
		d, _, err := AuthorizeJob(ctx, plugins, access, job)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	plugins := newFakePlugins(v5Record("crm", nil))
	access := newFakeAccess()
	access.grant("crm", 7, true)
	if decide(plugins, access) != DecisionAllow {
		t.Fatal("baseline must be allowed")
	}
	access.revoke("crm", 7) // 邮箱被移出范围 / 撤销启用
	if decide(plugins, access) != DecisionDeny {
		t.Fatal("mailbox no longer enabled must be denied")
	}
	access.grant("crm", 7, false) // 启用但成员撤销了 delegated scope
	if decide(plugins, access) != DecisionDeny {
		t.Fatal("revoked delegated scope must be denied")
	}
	access.grant("crm", 7, true)
	plugins.update("crm", func(r *plugin.PluginRecord) { r.ApprovedHostCapabilities = nil })
	if decide(plugins, access) != DecisionDeny {
		t.Fatal("core:jobs@1 approval withdrawn must be denied")
	}
	plugins.update("crm", func(r *plugin.PluginRecord) { *r = v5Record("crm", func(r *plugin.PluginRecord) { r.Enabled = false }) })
	if decide(plugins, access) != DecisionDefer {
		t.Fatal("disabled app must defer, not deny")
	}
	if decide(newFakePlugins(), access) != DecisionDeny {
		t.Fatal("uninstalled app must be denied")
	}
	access.err = errors.New("db down")
	plugins.update("crm", func(r *plugin.PluginRecord) { *r = v5Record("crm", nil) })
	if _, _, err := AuthorizeJob(ctx, plugins, access, job); err == nil {
		t.Fatal("infrastructure errors must surface so the job is deferred")
	}
}

// 撤权后已入队的任务在执行前被拒绝：宿主绝不会被调用。
func TestRunnerRevokedJobRejectedBeforeExecution(t *testing.T) {
	svc, store, access, plugins := jobsFixture(t)
	ctx := context.Background()
	view, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, EnqueueRequest{Delay: "0s", Scopes: []string{"notes:read"}})
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeExecutor{}
	activity := &recordingActivity{}
	runner := &JobRunner{Store: store, Plugins: plugins, Access: access, Host: host, Activity: activity, Now: func() time.Time { return t0 }}

	access.revoke("crm", 7) // 入队之后、执行之前撤权
	if n, err := runner.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("Tick = %d, %v", n, err)
	}
	if host.count() != 0 {
		t.Fatal("a revoked job must be rejected before it reaches the application")
	}
	j := store.snapshot(view.ID)
	if j.Status != JobFailed || j.LastErrorCode != CodeAccessDenied {
		t.Fatalf("job = %+v, want failed/ACCESS_DENIED", j)
	}
	if len(activity.as) != 1 || activity.as[0].Outcome != CodeAccessDenied {
		t.Fatalf("activity = %+v", activity.as)
	}
}

func TestRunnerRetriesUntilCapThenFails(t *testing.T) {
	svc, store, access, plugins := jobsFixture(t)
	ctx := context.Background()
	view, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm", TenantID: 1, MailboxID: 7}, EnqueueRequest{Delay: "0s", MaxAttempts: 3})
	if err != nil {
		t.Fatal(err)
	}
	now := t0
	host := &fakeExecutor{outcome: func(plugingo.JobRequest) Outcome { return Outcome{Kind: OutcomeRetry, Code: "BOOM"} }}
	runner := &JobRunner{Store: store, Plugins: plugins, Access: access, Host: host, Now: func() time.Time { return now },
		Limits: JobLimits{RetryBase: time.Second, RetryCap: time.Minute}}
	for i := 0; i < 10; i++ {
		if _, err := runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute) // 越过任何退避
	}
	j := store.snapshot(view.ID)
	if host.count() != 3 {
		t.Fatalf("host called %d times, want exactly max_attempts=3", host.count())
	}
	if j.Status != JobFailed || j.LastErrorCode != "BOOM" {
		t.Fatalf("job = %+v", j)
	}
	for i, call := range host.calls {
		if call.Attempt != i+1 || call.MailboxID != 7 || call.JobID != view.ID {
			t.Fatalf("call %d = %+v", i, call)
		}
	}
}

func TestRunnerPerAppConcurrencyLimit(t *testing.T) {
	svc, store, access, plugins := jobsFixture(t)
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "crm"}, EnqueueRequest{Delay: "0s"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := svc.Enqueue(ctx, Principal{PluginID: "other"}, EnqueueRequest{Delay: "0s"}); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, t0, JobLimits{MaxRunningPerApp: 2}, 50)
	if err != nil {
		t.Fatal(err)
	}
	perApp := map[string]int{}
	for _, j := range claimed {
		perApp[j.PluginID]++
	}
	if perApp["crm"] != 2 || perApp["other"] != 1 {
		t.Fatalf("claimed per app = %v, want crm=2 other=1", perApp)
	}
	_ = access
	_ = plugins
}

func TestClassifyJobResponse(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   OutcomeKind
		code   string
	}{
		{"ok", 200, `{"ok":true}`, OutcomeSuccess, ""},
		{"app error retries", 200, `{"ok":false,"error":"UPSTREAM_DOWN"}`, OutcomeRetry, "UPSTREAM_DOWN"},
		{"app opts out of retry", 200, `{"ok":false,"error":"BAD_INPUT","retry":false}`, OutcomePermanent, "BAD_INPUT"},
		{"missing export is permanent and not a breaker failure", 200, `{"ok":false,"error":"EXPORT_MISSING","retry":false}`, OutcomePermanent, CodeExportMissing},
		{"free text is never recorded", 200, `{"ok":false,"error":"secret mail body: hello"}`, OutcomeRetry, "JOB_FAILED"},
		{"app not loaded defers", 404, `{}`, OutcomeDefer, "PLUGIN_NOT_FOUND"},
		{"inflight limit defers", 429, `{}`, OutcomeDefer, CodeRateLimited},
		{"breaker open defers", 503, `{}`, OutcomeDefer, CodeProviderDegraded},
		{"timeout retries", 504, `{}`, OutcomeRetry, "JOB_TIMEOUT"},
		{"host error retries", 502, `{}`, OutcomeRetry, "JOB_FAILED"},
	}
	for _, c := range cases {
		got := ClassifyJobResponse(c.status, []byte(c.body))
		if got.Kind != c.want || got.Code != c.code {
			t.Errorf("%s: got %+v, want kind=%v code=%q", c.name, got, c.want, c.code)
		}
	}
}
