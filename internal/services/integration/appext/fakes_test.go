package appext

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// fakePlugins 是内存 PluginSource。
type fakePlugins struct {
	mu   sync.Mutex
	recs map[string]plugin.PluginRecord
}

func newFakePlugins(recs ...plugin.PluginRecord) *fakePlugins {
	f := &fakePlugins{recs: map[string]plugin.PluginRecord{}}
	for _, r := range recs {
		f.recs[r.ID] = r
	}
	return f
}

func (f *fakePlugins) GetPlugin(_ context.Context, id string) (plugin.PluginRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.recs[id]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return r, nil
}

func (f *fakePlugins) update(id string, fn func(*plugin.PluginRecord)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.recs[id]
	fn(&r)
	f.recs[id] = r
}

// fakeAccess 是内存 AccessChecker。
type fakeAccess struct {
	mu      sync.Mutex
	enabled map[string]bool // "<plugin>|<mailbox>"
	scopes  map[string]bool // "<plugin>|<mailbox>" 已授予全部 delegated scope
	err     error
}

func newFakeAccess() *fakeAccess {
	return &fakeAccess{enabled: map[string]bool{}, scopes: map[string]bool{}}
}

func accessKey(plugin string, mailbox int64) string { return fmt.Sprintf("%s|%d", plugin, mailbox) }

func (a *fakeAccess) grant(plugin string, mailbox int64, scopes bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.enabled[accessKey(plugin, mailbox)] = true
	a.scopes[accessKey(plugin, mailbox)] = scopes
}

func (a *fakeAccess) revoke(plugin string, mailbox int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.enabled, accessKey(plugin, mailbox))
	delete(a.scopes, accessKey(plugin, mailbox))
}

func (a *fakeAccess) IsEnabled(_ context.Context, kind, id string, _ int64, mailbox int64) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return false, a.err
	}
	if kind != plugin.AppPlugin {
		return false, nil
	}
	return a.enabled[accessKey(id, mailbox)], nil
}

func (a *fakeAccess) HasDelegatedScopes(_ context.Context, _ int64, mailbox int64, id string, _ []string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return false, a.err
	}
	return a.scopes[accessKey(id, mailbox)], nil
}

// v5Record 构造一个已批准、运行中的 v5 应用记录。
func v5Record(id string, mutate func(*plugin.PluginRecord)) plugin.PluginRecord {
	rec := plugin.PluginRecord{
		ID:                       id,
		Version:                  "1.0.0",
		ApprovedByOperator:       true,
		Enabled:                  true,
		Status:                   plugin.StatusRunning,
		DomainScope:              "all",
		ApprovedHostCapabilities: []string{contracts.HostCapabilityJobs, contracts.HostCapabilityBroker},
		Manifest: plugin.Manifest{
			SchemaVersion:   contracts.AppPlatformManifestVersion,
			ID:              id,
			Version:         "1.0.0",
			DelegatedScopes: []string{"notes:read"},
		},
	}
	if mutate != nil {
		mutate(&rec)
	}
	return rec
}

// memJobs 是内存 JobStore + RunnerStore，语义与 PGJobStore 对齐（仅用于不依赖数据库的单元测试）。
type memJobs struct {
	mu     sync.Mutex
	next   int64
	jobs   map[int64]*Job
	insert int
}

func newMemJobs() *memJobs { return &memJobs{jobs: map[int64]*Job{}} }

func (m *memJobs) Insert(_ context.Context, j Job, limits JobLimits) (Job, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limits = limits.WithDefaults()
	var total, perMailbox int
	for _, e := range m.jobs {
		if e.PluginID != j.PluginID {
			continue
		}
		if j.IdempotencyKey != "" && e.IdempotencyKey == j.IdempotencyKey {
			return *e, false, nil
		}
		if e.Status == JobQueued || e.Status == JobRunning {
			total++
			if j.MailboxID > 0 && e.MailboxID == j.MailboxID {
				perMailbox++
			}
		}
	}
	if total >= limits.MaxJobsPerApp {
		return Job{}, false, quotaError("pending jobs per application", limits.MaxJobsPerApp)
	}
	if j.MailboxID > 0 && perMailbox >= limits.MaxJobsPerMailbox {
		return Job{}, false, quotaError("pending jobs per mailbox", limits.MaxJobsPerMailbox)
	}
	m.next++
	j.ID = m.next
	j.CreatedAt = time.Now()
	m.jobs[j.ID] = &j
	m.insert++
	return j, true, nil
}

func (m *memJobs) Get(_ context.Context, pluginID string, id int64) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || j.PluginID != pluginID {
		return Job{}, ErrJobNotFound
	}
	return *j, nil
}

func (m *memJobs) List(_ context.Context, pluginID string, f JobFilter) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.PluginID == pluginID && j.ID > f.AfterID && (f.Status == "" || j.Status == f.Status) && (f.MailboxID <= 0 || j.MailboxID == f.MailboxID) {
			out = append(out, *j)
		}
	}
	slices.SortFunc(out, func(a, b Job) int { return int(a.ID - b.ID) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *memJobs) Cancel(_ context.Context, pluginID string, id int64, now time.Time) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || j.PluginID != pluginID {
		return Job{}, ErrJobNotFound
	}
	if j.Status == JobQueued || j.Status == JobRunning {
		j.Status = JobCanceled
		j.FinishedAt = &now
	}
	return *j, nil
}

func (m *memJobs) Claim(_ context.Context, now time.Time, limits JobLimits, batch int) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limits = limits.WithDefaults()
	var out []Job
	running := map[string]int{}
	for _, j := range m.jobs {
		if j.Status == JobRunning {
			running[j.PluginID]++
		}
	}
	ids := make([]int64, 0, len(m.jobs))
	for id := range m.jobs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		j := m.jobs[id]
		if len(out) >= batch {
			break
		}
		if j.Status != JobQueued || j.RunAt.After(now) || running[j.PluginID] >= limits.MaxRunningPerApp {
			continue
		}
		j.Status = JobRunning
		j.RunCount++
		leaseEnd := now.Add(limits.Lease)
		_ = leaseEnd
		running[j.PluginID]++
		out = append(out, *j)
	}
	return out, nil
}

func (m *memJobs) Expired(context.Context, time.Time, int) ([]Job, error) { return nil, nil }

func (m *memJobs) Complete(_ context.Context, j Job, t Transition, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.jobs[j.ID]
	if !ok || cur.Status != JobRunning || cur.RunCount != j.RunCount {
		return false, nil
	}
	cur.Status, cur.RunAt, cur.Attempt, cur.DeferredSince = t.Status, t.RunAt, t.Attempt, t.DeferredSince
	cur.LastErrorCode, cur.LastError = t.LastErrorCode, t.LastError
	if t.Finished {
		cur.FinishedAt = &now
	}
	return true, nil
}

func (m *memJobs) Purge(context.Context, time.Time, time.Time) error { return nil }

func (m *memJobs) snapshot(id int64) Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.jobs[id]
}

// fakeExecutor 记录 on_job 调用并返回预设结果。
type fakeExecutor struct {
	mu      sync.Mutex
	calls   []plugingo.JobRequest
	outcome func(req plugingo.JobRequest) Outcome
}

func (f *fakeExecutor) RunJob(_ context.Context, _ string, req plugingo.JobRequest, _ time.Duration) Outcome {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if f.outcome != nil {
		return f.outcome(req)
	}
	return Outcome{Kind: OutcomeSuccess}
}

func (f *fakeExecutor) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// recordingActivity 收集运行记录。
type recordingActivity struct {
	mu sync.Mutex
	as []Activity
}

func (r *recordingActivity) Record(_ context.Context, a Activity) {
	r.mu.Lock()
	r.as = append(r.as, a)
	r.mu.Unlock()
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
