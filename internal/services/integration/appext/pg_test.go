package appext

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type pgFixture struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	app    *pgxpool.Pool
	m1, m2 int64
}

func newPGFixture(t *testing.T) *pgFixture {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	f := &pgFixture{t: t, ctx: t.Context(), pool: platform.Pool, app: app.Pool}
	brand := f.id("INSERT INTO brands(slug,name) VALUES('ext','Ext') RETURNING id")
	// 网关侧固定使用内置租户 ID，夹具必须与之一致。
	f.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'Ext','ext','active') RETURNING id", plugin.BuiltinTenantID, brand)
	dom := f.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'ext.test','active','x',now()) RETURNING id", plugin.BuiltinTenantID)
	mb := func(local string) int64 {
		return f.id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id",
			plugin.BuiltinTenantID, dom, local, local+"@ext.test")
	}
	f.m1, f.m2 = mb("m1"), mb("m2")
	for _, id := range []string{"crm", "billing"} {
		f.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_by_operator)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',true,'running','all',true)`, id)
	}
	return f
}

func (f *pgFixture) id(sql string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&id); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func (f *pgFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func atJob(plugin string, mailbox int64, key string, runAt time.Time) Job {
	return Job{TenantID: 1, PluginID: plugin, MailboxID: mailbox, Export: "sync", Payload: json.RawMessage(`{"n":1}`),
		IdempotencyKey: key, ScheduleKind: ScheduleAt, CronTZ: "UTC", RunAt: runAt, MaxAttempts: 3}
}

// 渗透测试 M1-E：同一应用里，邮箱 B 用邮箱 A 用过的幂等键入队，不得被折叠为 A 的任务（跨成员信息泄露）。
func TestPGJobIdempotencyKeyIsScopedPerMailbox(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	limits := JobLimits{}
	a, createdA, err := store.Insert(f.ctx, atJob("crm", f.m1, "daily-digest", t0), limits)
	if err != nil || !createdA {
		t.Fatalf("m1: %+v %v %v", a, createdA, err)
	}
	b, createdB, err := store.Insert(f.ctx, atJob("crm", f.m2, "daily-digest", t0), limits)
	if err != nil || !createdB || b.ID == a.ID || b.MailboxID != f.m2 {
		t.Fatalf("m2 must get its own job, got %+v created=%v err=%v", b, createdB, err)
	}
	app, createdApp, err := store.Insert(f.ctx, atJob("crm", 0, "daily-digest", t0), limits)
	if err != nil || !createdApp || app.ID == a.ID || app.ID == b.ID {
		t.Fatalf("app-level job must be its own group: %+v created=%v err=%v", app, createdApp, err)
	}
	// 各自重放仍然幂等。
	for _, c := range []struct {
		mailbox int64
		want    int64
	}{{f.m1, a.ID}, {f.m2, b.ID}, {0, app.ID}} {
		again, created, err := store.Insert(f.ctx, atJob("crm", c.mailbox, "daily-digest", t0), limits)
		if err != nil || created || again.ID != c.want {
			t.Fatalf("replay for mailbox %d: %+v created=%v err=%v", c.mailbox, again, created, err)
		}
	}
	// 另一个应用不受影响。
	if other, created, err := store.Insert(f.ctx, atJob("billing", f.m1, "daily-digest", t0), limits); err != nil || !created || other.PluginID != "billing" {
		t.Fatalf("other app: %+v %v %v", other, created, err)
	}
}

func TestPGJobStoreQuotaIdempotencyAndCancel(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	limits := JobLimits{MaxJobsPerApp: 4, MaxJobsPerMailbox: 2}

	first, created, err := store.Insert(f.ctx, atJob("crm", f.m1, "k1", t0), limits)
	if err != nil || !created || first.Status != JobQueued || first.MailboxID != f.m1 {
		t.Fatalf("insert = %+v created=%v err=%v", first, created, err)
	}
	again, created, err := store.Insert(f.ctx, atJob("crm", f.m1, "k1", t0.Add(time.Hour)), limits)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("idempotent insert = %+v created=%v err=%v", again, created, err)
	}
	if _, _, err := store.Insert(f.ctx, atJob("crm", f.m1, "", t0), limits); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Insert(f.ctx, atJob("crm", f.m1, "", t0), limits); errCode(err) != CodeQuotaExceeded {
		t.Fatalf("per-mailbox quota: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := store.Insert(f.ctx, atJob("crm", f.m2, "", t0), limits); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.Insert(f.ctx, atJob("crm", 0, "", t0), limits); errCode(err) != CodeQuotaExceeded {
		t.Fatalf("per-app total quota: %v", err)
	}
	if _, _, err := store.Insert(f.ctx, atJob("billing", 0, "", t0), limits); err != nil {
		t.Fatalf("quota must be per application: %v", err)
	}

	// 取消释放配额；取消幂等；不能越权取消别的应用的任务。
	if _, err := store.Cancel(f.ctx, "billing", first.ID, t0); err == nil {
		t.Fatal("another application must not cancel the job")
	}
	got, err := store.Cancel(f.ctx, "crm", first.ID, t0)
	if err != nil || got.Status != JobCanceled || got.FinishedAt == nil {
		t.Fatalf("cancel = %+v, %v", got, err)
	}
	if got, err = store.Cancel(f.ctx, "crm", first.ID, t0); err != nil || got.Status != JobCanceled {
		t.Fatalf("second cancel = %+v, %v", got, err)
	}
	if _, _, err := store.Insert(f.ctx, atJob("crm", 0, "", t0), limits); err != nil {
		t.Fatalf("quota must be released by cancel: %v", err)
	}
}

func TestPGJobStoreClaimConcurrencyAndLease(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	limits := JobLimits{MaxJobsPerApp: 100, MaxJobsPerMailbox: 100, MaxRunningPerApp: 2, Lease: time.Minute}
	for i := 0; i < 5; i++ {
		if _, _, err := store.Insert(f.ctx, atJob("crm", 0, "", t0), limits); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.Insert(f.ctx, atJob("billing", 0, "", t0), limits); err != nil {
		t.Fatal(err)
	}
	// 未到期的不被认领。
	if _, _, err := store.Insert(f.ctx, atJob("billing", 0, "", t0.Add(time.Hour)), limits); err != nil {
		t.Fatal(err)
	}

	claimed, err := store.Claim(f.ctx, t0, limits, 50)
	if err != nil {
		t.Fatal(err)
	}
	perApp := map[string]int{}
	for _, j := range claimed {
		perApp[j.PluginID]++
		if j.Status != JobRunning || j.RunCount != 1 {
			t.Fatalf("claimed job = %+v", j)
		}
	}
	if perApp["crm"] != 2 || perApp["billing"] != 1 {
		t.Fatalf("claimed = %v, want crm=2 billing=1 (per-app concurrency cap)", perApp)
	}
	// 已在运行的占用并发额度：再次认领拿不到 crm 的任务。
	more, err := store.Claim(f.ctx, t0, limits, 50)
	if err != nil || len(more) != 0 {
		t.Fatalf("second claim = %d jobs, %v; want 0", len(more), err)
	}

	// 租约过期后被回收；用 run_count 栅栏阻止旧执行者覆盖。
	expired, err := store.Expired(f.ctx, t0.Add(2*time.Minute), 10)
	if err != nil || len(expired) != 3 {
		t.Fatalf("expired = %d, %v; want 3", len(expired), err)
	}
	var stale Job
	for _, j := range expired {
		if j.PluginID == "crm" {
			stale = j
			break
		}
	}
	retry := Transition{Status: JobQueued, RunAt: t0.Add(3 * time.Minute), Attempt: 1, LastErrorCode: "LEASE_EXPIRED"}
	if ok, err := store.Complete(f.ctx, stale, retry, t0); err != nil || !ok {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	if ok, err := store.Complete(f.ctx, stale, Transition{Status: JobSucceeded, Finished: true}, t0); err != nil || ok {
		t.Fatalf("a stale executor must not complete the job again: ok=%v err=%v", ok, err)
	}
	got, _ := store.Get(f.ctx, "crm", stale.ID)
	if got.Status != JobQueued || got.Attempt != 1 || got.LastErrorCode != "LEASE_EXPIRED" {
		t.Fatalf("job = %+v", got)
	}
}

// 两个并发调度器不会认领到同一个任务（FOR UPDATE SKIP LOCKED）。
func TestPGJobStoreConcurrentClaimsAreDisjoint(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	limits := JobLimits{MaxJobsPerApp: 1000, MaxRunningPerApp: 1000, Lease: time.Minute}
	for i := 0; i < 40; i++ {
		plug := "crm"
		if i%2 == 1 {
			plug = "billing"
		}
		if _, _, err := store.Insert(f.ctx, atJob(plug, 0, "", t0), limits); err != nil {
			t.Fatal(err)
		}
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen = map[int64]int{}
	)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				jobs, err := store.Claim(f.ctx, t0, limits, 5)
				if err != nil {
					t.Error(err)
					return
				}
				if len(jobs) == 0 {
					return
				}
				mu.Lock()
				for _, j := range jobs {
					seen[j.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(seen) != 40 {
		t.Fatalf("claimed %d distinct jobs, want 40", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("job %d claimed %d times", id, n)
		}
	}
}

func TestPGJobStoreRemovedWithApplication(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	// 卸载应用时任务与绑定一并清除。
	if _, _, err := store.Insert(f.ctx, atJob("billing", 0, "", t0), JobLimits{}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPGBindingStore(f.pool).Approve(f.ctx, Binding{CallerPluginID: "crm", ProviderPluginID: "billing", Capability: capQuote}, t0); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM integration.plugins WHERE id = 'billing'`)
	for _, table := range []string{"plugin_jobs", "plugin_capability_bindings"} {
		var n int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM integration.`+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows left after uninstall: %d, %v", table, n, err)
		}
	}
}

func TestPGBindingStoreAndActivity(t *testing.T) {
	f := newPGFixture(t)
	bindings := NewPGBindingStore(f.pool)
	b, err := bindings.Approve(f.ctx, Binding{CallerPluginID: "crm", ProviderPluginID: "billing", Capability: capQuote}, t0)
	if err != nil || b.Status != "approved" {
		t.Fatalf("approve = %+v, %v", b, err)
	}
	if again, err := bindings.Approve(f.ctx, Binding{CallerPluginID: "crm", ProviderPluginID: "billing", Capability: capQuote}, t0); err != nil || again.ID != b.ID {
		t.Fatalf("approve must be idempotent: %+v, %v", again, err)
	}
	if got, err := bindings.Approved(f.ctx, "crm", capQuote); err != nil || len(got) != 1 {
		t.Fatalf("approved = %+v, %v", got, err)
	}
	// 方向有别：提供方作为调用方没有绑定。
	if got, _ := bindings.Approved(f.ctx, "billing", capQuote); len(got) != 0 {
		t.Fatalf("binding is directional: %+v", got)
	}
	if _, err := bindings.Revoke(f.ctx, b.ID, 1, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := bindings.Approved(f.ctx, "crm", capQuote); len(got) != 0 {
		t.Fatalf("revoked binding still approved: %+v", got)
	}
	if _, err := bindings.Revoke(f.ctx, 9999, 1, t0); !errors.Is(err, ErrBindingNotFound) {
		t.Fatalf("revoke unknown: %v", err)
	}
	// 重新批准会复活同一行。
	if re, err := bindings.Approve(f.ctx, Binding{CallerPluginID: "crm", ProviderPluginID: "billing", Capability: capQuote}, t0); err != nil || re.ID != b.ID || re.Status != "approved" {
		t.Fatalf("re-approve = %+v, %v", re, err)
	}

	// 运行记录只含元数据。
	rec := &PGActivityRecorder{Pool: f.pool, OnError: func(err error) { t.Error(err) }}
	rec.Record(f.ctx, Activity{TenantID: 1, Kind: ActivityCapabilityCall, PluginID: "crm", TargetPluginID: "billing", Subject: capQuote,
		MailboxID: f.m1, Depth: 1, Outcome: "ok", Duration: 12 * time.Millisecond, Bytes: 42})
	var kind, subject, outcome string
	var ms int
	if err := f.pool.QueryRow(f.ctx, `SELECT kind, subject, outcome, duration_ms FROM integration.plugin_broker_activity`).Scan(&kind, &subject, &outcome, &ms); err != nil {
		t.Fatal(err)
	}
	if kind != ActivityCapabilityCall || subject != capQuote || outcome != "ok" || ms != 12 {
		t.Fatalf("activity row = %s %s %s %d", kind, subject, outcome, ms)
	}
}

// 三张新表的 RLS 拒绝路径：受 RLS 约束的角色在错误 / 缺失租户上下文下读不到也写不进。
func TestExtensionTablesRLSDenyPaths(t *testing.T) {
	f := newPGFixture(t)
	store := NewPGJobStore(f.pool)
	if _, _, err := store.Insert(f.ctx, atJob("crm", 0, "", t0), JobLimits{}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPGBindingStore(f.pool).Approve(f.ctx, Binding{CallerPluginID: "crm", ProviderPluginID: "billing", Capability: capQuote}, t0); err != nil {
		t.Fatal(err)
	}
	(&PGActivityRecorder{Pool: f.pool}).Record(f.ctx, Activity{TenantID: 1, Kind: ActivityJobRun, PluginID: "crm", Subject: "sync", Outcome: "ok"})

	inserts := map[string]string{
		"integration.plugin_jobs":                `INSERT INTO integration.plugin_jobs (tenant_id, plugin_id, export_name, schedule_kind, run_at) VALUES (%s,'crm','x','at',now())`,
		"integration.plugin_capability_bindings": `INSERT INTO integration.plugin_capability_bindings (tenant_id, caller_plugin_id, provider_plugin_id, capability) VALUES (%s,'billing','crm','cap:crm.x@1')`,
		"integration.plugin_broker_activity":     `INSERT INTO integration.plugin_broker_activity (tenant_id, kind, plugin_id, subject, outcome) VALUES (%s,'job_run','crm','x','ok')`,
	}
	withRole := func(tenant string, fn func(tx pgx.Tx)) {
		tx, err := f.app.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(f.ctx) }()
		if _, err := tx.Exec(f.ctx, `SET LOCAL ROLE urmail_app`); err != nil {
			t.Fatal(err)
		}
		if tenant != "" {
			if _, err := tx.Exec(f.ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, tenant); err != nil {
				t.Fatal(err)
			}
		}
		fn(tx)
	}
	for table, insert := range inserts {
		count := func(tenant string) int {
			n := -1
			withRole(tenant, func(tx pgx.Tx) {
				if err := tx.QueryRow(f.ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
					t.Fatalf("%s: %v", table, err)
				}
			})
			return n
		}
		if n := count("1"); n != 1 {
			t.Errorf("%s: own tenant sees %d rows, want 1", table, n)
		}
		if n := count("2"); n != 0 {
			t.Errorf("%s: foreign tenant sees %d rows, want 0", table, n)
		}
		if n := count(""); n != 0 {
			t.Errorf("%s: no tenant context sees %d rows, want 0", table, n)
		}
		// 跨租户写入被 WITH CHECK 拒绝。
		withRole("2", func(tx pgx.Tx) {
			if _, err := tx.Exec(f.ctx, fmtInsert(insert, "1")); err == nil {
				t.Errorf("%s: cross-tenant insert must be denied", table)
			}
		})
		withRole("", func(tx pgx.Tx) {
			if _, err := tx.Exec(f.ctx, fmtInsert(insert, "1")); err == nil {
				t.Errorf("%s: insert without tenant context must be denied", table)
			}
		})
		// 跨租户更新 / 删除不影响任何行。
		withRole("2", func(tx pgx.Tx) {
			tag, err := tx.Exec(f.ctx, `DELETE FROM `+table)
			if err != nil || tag.RowsAffected() != 0 {
				t.Errorf("%s: foreign tenant delete affected %d rows, err=%v", table, tag.RowsAffected(), err)
			}
		})
	}
}

func fmtInsert(tmpl, tenant string) string {
	out := ""
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] == '%' && i+1 < len(tmpl) && tmpl[i+1] == 's' {
			out += tenant
			i++
			continue
		}
		out += string(tmpl[i])
	}
	return out
}

// M1-A 使用的导出函数：在调用方事务内写 outbox；非法发布整体回滚（不留任何 outbox 行）。
func TestPublishPluginEventWritesOutbox(t *testing.T) {
	f := newPGFixture(t)
	rec := publisherRecord()
	manifest, err := json.Marshal(rec.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE integration.plugins SET manifest = $2 WHERE id = $1`, "crm", string(manifest))

	publish := func(event string, subject EventSubject, payload string) (id int64, err error) {
		tx, err := f.pool.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(f.ctx) }()
		if _, err := tx.Exec(f.ctx, `SELECT set_config('urmail.tenant_id','1',true)`); err != nil {
			t.Fatal(err)
		}
		id, err = PublishPluginEvent(f.ctx, tx, "crm", event, subject, json.RawMessage(payload))
		if err != nil {
			return 0, err
		}
		return id, tx.Commit(f.ctx)
	}
	outboxRows := func() int {
		var n int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM integration.outbox_events WHERE event_type LIKE 'plugin.%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	id, err := publish("deal.won", mailbox7, `{"deal_id":"d1"}`)
	if err != nil || id <= 0 {
		t.Fatalf("publish = %d, %v", id, err)
	}
	var eventType string
	var payload []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT event_type, payload FROM integration.outbox_events WHERE id = $1`, id).Scan(&eventType, &payload); err != nil {
		t.Fatal(err)
	}
	var env EventEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		t.Fatal(err)
	}
	if eventType != "plugin.crm.deal.won.v1" || env.Publisher != "crm" || env.Subject.MailboxID != 7 || env.Depth != 1 {
		t.Fatalf("outbox row = %s %+v", eventType, env)
	}
	before := outboxRows()
	for name, c := range map[string]struct {
		event, payload string
		subject        EventSubject
	}{
		"foreign namespace": {"plugin.billing.invoice.paid.v1", `{}`, mailbox7},
		"core event":        {"mail.received", `{}`, mailbox7},
		"schema violation":  {"deal.won", `{"bogus":true}`, mailbox7},
	} {
		if _, err := publish(c.event, c.subject, c.payload); err == nil {
			t.Errorf("%s: publish must be rejected", name)
		}
	}
	if outboxRows() != before {
		t.Fatal("rejected publications must not write outbox rows")
	}
	// 应用被停用后不能再发布。
	f.exec(`UPDATE integration.plugins SET enabled = false WHERE id = 'crm'`)
	if _, err := publish("deal.won", mailbox7, `{"deal_id":"d2"}`); errCode(err) != CodeAccessDenied {
		t.Fatalf("disabled publisher: %v", err)
	}
}
