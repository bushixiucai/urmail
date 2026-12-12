package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// ---- 假依赖 ---------------------------------------------------------------

type fakePlugins struct {
	mu   sync.Mutex
	recs map[string]plugin.PluginRecord
}

func (f *fakePlugins) GetPlugin(_ context.Context, id string) (plugin.PluginRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.recs[id]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (f *fakePlugins) update(id string, fn func(*plugin.PluginRecord)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.recs[id]
	fn(&rec)
	f.recs[id] = rec
}

type fakeAccess struct {
	mu        sync.Mutex
	enabled   map[string]bool     // "plugin/mailbox"
	delegated map[string][]string // "plugin/mailbox"
}

func accessKey(plugin string, mailbox int64) string { return fmt.Sprintf("%s/%d", plugin, mailbox) }

func (f *fakeAccess) IsEnabled(_ context.Context, _ string, id string, _ int64, mailboxID int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled[accessKey(id, mailboxID)], nil
}

func (f *fakeAccess) HasDelegatedScopes(_ context.Context, _ int64, mailboxID int64, pluginID string, required []string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	have := f.delegated[accessKey(pluginID, mailboxID)]
	for _, r := range required {
		if !slices.Contains(have, r) {
			return false, nil
		}
	}
	return true, nil
}

func (f *fakeAccess) grant(pluginID string, mailbox int64, delegated ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled[accessKey(pluginID, mailbox)] = true
	f.delegated[accessKey(pluginID, mailbox)] = delegated
}

func (f *fakeAccess) revoke(pluginID string, mailbox int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.enabled, accessKey(pluginID, mailbox))
	delete(f.delegated, accessKey(pluginID, mailbox))
}

type fakeProviders struct {
	mu      sync.Mutex
	calls   []plugingo.ProviderRequest
	handler func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

func (f *fakeProviders) Call(_ context.Context, _ string, in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, in)
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{}`)}, nil
	}
	return h(in)
}

func (f *fakeProviders) set(h func(plugingo.ProviderRequest) (plugingo.ProviderResponse, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

func (f *fakeProviders) byContract(contract string) []plugingo.ProviderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []plugingo.ProviderRequest
	for _, c := range f.calls {
		if c.Contract == contract {
			out = append(out, c)
		}
	}
	return out
}

func okJSON(v any) (plugingo.ProviderResponse, error) {
	raw, _ := json.Marshal(v)
	return plugingo.ProviderResponse{OK: true, Data: raw}, nil
}

type fakeMail struct {
	mu          sync.Mutex
	opened      []string
	applied     []plugingo.RuleEffect
	quarantined []uint32
	snippetHits int
	attachments []ScannedAttachment
	withContent []bool
	items       map[uint32]plugingo.ArchiveItem
	validity    uint32
}

type fakeSession struct{ m *fakeMail }

func (m *fakeMail) Open(_ context.Context, tenantID, mailboxID int64, email string) (MailSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.opened = append(m.opened, fmt.Sprintf("%d/%d/%s", tenantID, mailboxID, email))
	return &fakeSession{m: m}, nil
}

func (s *fakeSession) Close() error { return nil }

func (s *fakeSession) Snippet(context.Context, string, uint32, uint32) (string, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.snippetHits++
	return "hello snippet", nil
}

func (s *fakeSession) Attachments(_ context.Context, _ string, _ uint32, _ uint32, _ int64, withContent bool) ([]ScannedAttachment, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.withContent = append(s.m.withContent, withContent)
	out := make([]ScannedAttachment, len(s.m.attachments))
	for i, a := range s.m.attachments {
		if !withContent {
			a.Content = nil
		}
		out[i] = a
	}
	return out, nil
}

func (s *fakeSession) Apply(_ context.Context, _ string, _ uint32, _ uint32, e plugingo.RuleEffect) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.applied = append(s.m.applied, e)
	return nil
}

func (s *fakeSession) Quarantine(_ context.Context, _ string, uid uint32, _ uint32) (string, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.quarantined = append(s.m.quarantined, uid)
	return "Junk", nil
}

func (s *fakeSession) Fetch(_ context.Context, _ string, uid uint32, _ uint32, _ bool) (plugingo.ArchiveItem, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.items[uid], nil
}

func (s *fakeSession) ListUIDs(_ context.Context, _ string, _, _ *time.Time, limit int) ([]uint32, uint32, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var uids []uint32
	for uid := range s.m.items {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	if len(uids) > limit {
		uids = uids[:limit]
	}
	return uids, s.m.validity, nil
}

// fakeClock 是「真实时间 + 偏移」：数据库默认值与入队时间使用真实时间，推进偏移即可跨过退避窗口。
type fakeClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().UTC().Add(c.offset)
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// ---- 夹具 -----------------------------------------------------------------

const testTenant = plugin.BuiltinTenantID

type fixture struct {
	t        *testing.T
	ctx      context.Context
	platform *pgxpool.Pool
	app      *pgxpool.Pool
	svc      *Service
	plugins  *fakePlugins
	access   *fakeAccess
	prov     *fakeProviders
	mail     *fakeMail
	clock    *fakeClock

	tenant2 int64
	m1, m2  int64 // 租户 1 的两个邮箱
	m3      int64 // 租户 2 的邮箱
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	f := &fixture{t: t, ctx: t.Context(), platform: platform.Pool, app: app.Pool,
		plugins: &fakePlugins{recs: map[string]plugin.PluginRecord{}},
		access:  &fakeAccess{enabled: map[string]bool{}, delegated: map[string][]string{}},
		prov:    &fakeProviders{},
		mail:    &fakeMail{items: map[uint32]plugingo.ArchiveItem{}, validity: 7},
		clock:   &fakeClock{},
	}
	brand := f.id("INSERT INTO brands(slug,name) VALUES('pipe','Pipe') RETURNING id")
	f.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'Pipe','pipe','active') RETURNING id", testTenant, brand)
	f.tenant2 = f.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'Other','other','active') RETURNING id", testTenant+100, brand)
	dom := f.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'pipe.test','active','x',now()) RETURNING id", testTenant)
	dom2 := f.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'other.test','active','x',now()) RETURNING id", f.tenant2)
	mb := func(tenant, domain int64, local, fqdn string) int64 {
		return f.id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id",
			tenant, domain, local, local+"@"+fqdn)
	}
	f.m1, f.m2 = mb(testTenant, dom, "m1", "pipe.test"), mb(testTenant, dom, "m2", "pipe.test")
	f.m3 = mb(f.tenant2, dom2, "m3", "other.test")

	f.svc = NewService(f.platform)
	f.svc.Auth = &Authorizer{Plugins: f.plugins, Access: f.access, Settings: f.svc.Settings}
	f.svc.Providers = f.prov
	f.svc.Mail = f.mail
	f.svc.Now = f.clock.Now
	return f
}

func (f *fixture) id(sql string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := f.platform.QueryRow(f.ctx, sql, args...).Scan(&id); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.platform.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *fixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.platform.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// installApp 写入应用行与（假）应用记录。ext 的键是契约 ID，值是声明 JSON 列表。
func (f *fixture) installApp(id string, scopes []string, ext map[string][]string) {
	f.t.Helper()
	f.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_by_operator)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',true,'running','all',true)`, id)
	decls := map[string][]json.RawMessage{}
	for contract, list := range ext {
		for _, raw := range list {
			decls[contract] = append(decls[contract], json.RawMessage(raw))
		}
	}
	f.plugins.mu.Lock()
	f.plugins.recs[id] = plugin.PluginRecord{
		ID: id, Version: "1.0.0", Enabled: true, ApprovedByOperator: true, ApprovedScopes: scopes,
		Manifest: plugin.Manifest{SchemaVersion: contracts.AppPlatformManifestVersion, ID: id, Version: "1.0.0",
			Providers: &contracts.Providers{Ext: decls}},
	}
	f.plugins.mu.Unlock()
}

func (f *fixture) enableStages(pluginID string, mutate func(*Settings), stages ...string) {
	f.t.Helper()
	s := DefaultSettings(pluginID)
	s.Stages = stages
	if mutate != nil {
		mutate(&s)
	}
	if _, err := f.svc.Settings.Put(f.ctx, s); err != nil {
		f.t.Fatal(err)
	}
}

func arrival(tenant, mailbox int64, email string, uid uint32, messageID string, attachments bool) Arrival {
	return Arrival{
		TenantID: tenant, MailboxID: mailbox, Email: email, Folder: "INBOX", UIDValidity: 7,
		Message: webmail.MessageSummary{
			UID: uid, MessageID: messageID, Subject: "Quarterly report", Size: 1234, HasAttachments: attachments,
			From: []webmail.Address{{Email: "boss@corp.test"}}, To: []webmail.Address{{Email: email}},
		},
	}
}

func (f *fixture) enqueuer() *Enqueuer {
	return &Enqueuer{Tasks: f.svc.Tasks, Settings: f.svc.Settings, Auth: f.svc.Auth}
}

// enqueue 在一个事务里入队一封到达邮件（与 watcher 的水位线事务同形）。
func (f *fixture) enqueue(a Arrival) error {
	f.t.Helper()
	tx, err := f.platform.BeginTx(f.ctx, pgx.TxOptions{})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.enqueuer().EnqueueArrival(f.ctx, tx, a); err != nil {
		_ = tx.Rollback(f.ctx)
		return err
	}
	return tx.Commit(f.ctx)
}

func (f *fixture) worker() *Worker {
	return f.svc.Worker(nil)
}

// runDue 以当前假时钟执行全部到期任务。
func (f *fixture) runDue() int {
	f.t.Helper()
	w := f.worker()
	w.Now = f.clock.Now
	total := 0
	for i := 0; i < 20; i++ {
		n, err := w.RunOnce(f.ctx, 50)
		if err != nil {
			f.t.Fatal(err)
		}
		if n == 0 {
			break
		}
		total += n
	}
	return total
}

func (f *fixture) taskStatuses(kind string) []string {
	f.t.Helper()
	rows, err := f.platform.Query(f.ctx, `SELECT status FROM integration.pipeline_tasks WHERE kind=$1 ORDER BY id`, kind)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}
