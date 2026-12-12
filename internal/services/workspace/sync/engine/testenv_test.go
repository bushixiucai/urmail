package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// ---- 测试用补丁器：用 collab 的渲染器整体重写（足以覆盖「个人事件 / 联系人」路径）----

type fakePatcher struct {
	mu        sync.Mutex
	unpatch   map[string]bool // 摘要 → 视为无法补丁
	classByID map[string]synctypes.Classification
	splitErr  error // 非空：Split 一律返回该错误（测试「无法无损拆分」的退化路径）
}

func (p *fakePatcher) Classify(kind synctypes.Kind, raw []byte, self []string) (synctypes.Classification, error) {
	if kind != synctypes.KindCalendar {
		return synctypes.Classification{Class: "personal"}, nil
	}
	ev, err := collab.ParseICalendar(string(raw))
	if err != nil {
		return synctypes.Classification{}, err
	}
	p.mu.Lock()
	c, ok := p.classByID[ev.UID]
	p.mu.Unlock()
	if ok {
		return c, nil
	}
	if len(ev.Attendees) == 0 {
		return synctypes.Classification{Class: "personal"}, nil
	}
	return synctypes.Classification{Class: "organizer", OthersCount: len(ev.Attendees)}, nil
}

func (p *fakePatcher) Patch(in synctypes.PatchInput) (synctypes.PatchOutput, error) {
	if in.Kind == synctypes.KindContacts {
		raw, err := collab.VCard(*in.LocalContact)
		return synctypes.PatchOutput{Raw: []byte(raw), Diff: synctypes.Diff{NoChange: DigestContact(*in.BaseContact) == DigestContact(*in.LocalContact)}}, err
	}
	ev := *in.LocalEvent
	ev.UID = in.BaseEvent.UID
	if len(in.BaseEvent.Attendees) > 0 {
		ev.Organizer = in.BaseEvent.Organizer
	}
	p.mu.Lock()
	blocked := p.unpatch[ev.Summary]
	p.mu.Unlock()
	if blocked {
		return synctypes.PatchOutput{}, synctypes.ErrUnpatchable
	}
	raw, err := collab.ICalendar(ev)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	return synctypes.PatchOutput{Raw: []byte(raw), Diff: synctypes.Diff{NoChange: DigestEvent(*in.BaseEvent) == DigestEvent(*in.LocalEvent)}}, nil
}

func (p *fakePatcher) New(in synctypes.NewInput) (synctypes.PatchOutput, error) {
	if in.Kind == synctypes.KindContacts {
		raw, err := collab.VCard(*in.Contact)
		return synctypes.PatchOutput{Raw: []byte(raw)}, err
	}
	ev := *in.Event
	ev.UID = in.UID
	raw, err := collab.ICalendar(ev)
	return synctypes.PatchOutput{Raw: []byte(raw)}, err
}

// Split：截断旧系列（UNTIL = 拆分点前一刻）+ 以新 UID 创建新系列（Edited 原样渲染）。仅组织者 / 个人类可拆。
func (p *fakePatcher) Split(in synctypes.SplitInput) (synctypes.SplitOutput, error) {
	p.mu.Lock()
	serr := p.splitErr
	p.mu.Unlock()
	if serr != nil {
		return synctypes.SplitOutput{}, serr
	}
	base, err := collab.ParseICalendar(string(in.BaseRaw))
	if err != nil {
		return synctypes.SplitOutput{}, synctypes.ErrUnpatchable
	}
	cls, _ := p.Classify(synctypes.KindCalendar, in.BaseRaw, in.Self)
	if cls.Class != "personal" && cls.Class != "organizer" {
		return synctypes.SplitOutput{}, fmt.Errorf("%w: split-class", synctypes.ErrUnpatchable)
	}
	from, err := time.Parse(time.RFC3339, in.FromInstance)
	if err != nil || base.RRule == "" || !from.After(base.StartsAt) {
		return synctypes.SplitOutput{}, fmt.Errorf("%w: split-args", synctypes.ErrUnpatchable)
	}
	var keep []string
	for _, part := range strings.Split(base.RRule, ";") {
		if !strings.HasPrefix(part, "COUNT=") && !strings.HasPrefix(part, "UNTIL=") {
			keep = append(keep, part)
		}
	}
	trunc := base
	trunc.RRule = strings.Join(append(keep, "UNTIL="+from.Add(-time.Second).UTC().Format("20060102T150405Z")), ";")
	trunc.Sequence = base.Sequence + 1
	tr, err := collab.ICalendar(trunc)
	if err != nil {
		return synctypes.SplitOutput{}, err
	}
	created := in.Edited
	created.UID, created.Sequence = in.NewUID, 0
	cr, err := collab.ICalendar(created)
	if err != nil {
		return synctypes.SplitOutput{}, err
	}
	return synctypes.SplitOutput{TruncatedRaw: []byte(tr), CreatedRaw: []byte(cr)}, nil
}

func (p *fakePatcher) ParseScheduleStatus([]byte) map[[32]byte]string { return nil }

// ---- 测试环境 ----

type testEnv struct {
	t      *testing.T
	ctx    context.Context
	pool   *db.Pool
	fx     *davfixture.ProviderFixture
	ad     synctypes.SpokeAdapter
	e      *Engine
	owner  synctypes.Owner
	linkID int64
	calID  int64
	kind   synctypes.Kind
	patch  *fakePatcher
	clk    *testClock
	fact   *testFactory
	rec    *recorder
	swMu   sync.Mutex
	sw     Switches
	logBuf *syncBuf
}

// syncBuf 是并发安全的日志缓冲（隐私断言用）。
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (v *testEnv) switches() Switches {
	v.swMu.Lock()
	defer v.swMu.Unlock()
	return v.sw
}

func (v *testEnv) setSwitches(s Switches) {
	v.swMu.Lock()
	v.sw = s
	v.swMu.Unlock()
}

// testClock 跟随真实时间并带可调偏移（令牌桶 / 限速需要时间前进）。
type testClock struct {
	mu  sync.Mutex
	off time.Duration
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().UTC().Add(c.off)
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.off += d
	c.mu.Unlock()
}

type testFactory struct {
	mu  sync.Mutex
	ad  synctypes.SpokeAdapter
	err error
}

func (f *testFactory) Open(context.Context, synctypes.LinkRef) (synctypes.SpokeAdapter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ad, f.err
}

func (f *testFactory) set(ad synctypes.SpokeAdapter, err error) {
	f.mu.Lock()
	f.ad, f.err = ad, err
	f.mu.Unlock()
}

func requireDB(t *testing.T) string {
	t.Helper()
	if os.Getenv("URMAIL_TEST_DATABASE_URL") == "" {
		t.Skip("URMAIL_TEST_DATABASE_URL is not set")
	}
	return testdb.New(t)
}

type envOpts struct {
	kind       synctypes.Kind
	fixture    []davfixture.Option
	policy     string // 额外的 sync_policy 列赋值（SQL 片段，逗号分隔）
	noWritable bool   // 不开启回写（保持 pull 链路）
	noPolicy   bool   // 不写策略行（默认关闭）
	switches   Switches
	authorizer Authorizer
	gate       synctypes.SchedulingGate
	mutate     func(*Config)
}

// newEnv 建库、建邮箱 / 集合 / 链路，并（默认）经 EnableWritable + 首次运行把链路带到 active。
func newEnv(t *testing.T, o envOpts) *testEnv {
	t.Helper()
	dsn := requireDB(t)
	ctx := t.Context()
	testdb.MigrateTo(t, dsn, 270)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES ('fixture','Fixture');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
		INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'fixture.example','delegated','active','t',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@fixture.example','x'),(1,1,'b','b@fixture.example','x')`); err != nil {
		t.Fatal(err)
	}
	if o.kind == "" {
		o.kind = synctypes.KindCalendar
	}
	if !o.noPolicy {
		extra := ""
		if o.policy != "" {
			extra = "," + o.policy
		}
		if _, err := pool.Exec(ctx, `INSERT INTO workspace.sync_policy(tenant_id,writable_enabled,direct_dav_writable,direct_dav_hosts,delete_grace_seconds)
			VALUES(1,true,'allowlist','{cal.fixture.example}',0)`); err != nil {
			t.Fatal(err)
		}
		if extra != "" {
			if _, err := pool.Exec(ctx, `UPDATE workspace.sync_policy SET `+strings.TrimPrefix(extra, ",")+` WHERE tenant_id=1`); err != nil {
				t.Fatal(err)
			}
		}
	}
	v := &testEnv{t: t, ctx: ctx, pool: pool, owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, kind: o.kind}
	v.attach(o)
	return v
}

// attach 在已建好的库上建立（或重建）一条链路：夹具、集合、链路行、引擎，并（默认）带到 active。
func (v *testEnv) attach(o envOpts) {
	t, ctx, pool := v.t, v.ctx, v.pool
	var err error
	v.patch = &fakePatcher{unpatch: map[string]bool{}, classByID: map[string]synctypes.Classification{}}
	v.clk, v.fact, v.rec, v.logBuf = &testClock{}, &testFactory{}, &recorder{}, &syncBuf{}
	v.sw = Switches{Writable: true, ContactsWritable: true}
	if o.switches != (Switches{}) {
		v.sw = o.switches
	}
	v.fx, v.ad = davfixture.NewProviderFixture(t, append([]davfixture.Option{davfixture.WithClockStart(time.Now().UTC())}, o.fixture...)...)
	if o.kind == synctypes.KindContacts {
		v.ad = v.fx.AdapterFor(davfixture.KindContacts)
	}
	v.fact.set(v.ad, nil)
	t.Cleanup(v.fx.Close)

	// 本地集合 + 链路（只读镜像形态）。
	if err := v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		p := appcollab.Principal{TenantID: 1, MailboxID: 1}
		if o.kind == synctypes.KindCalendar {
			cal, err := svc.EnsureCalendar(ctx, p, "Fixture", "UTC")
			v.calID = cal.ID
			return err
		}
		book, err := svc.EnsureAddressbook(ctx, p, "Fixture")
		v.calID = book.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id)
		VALUES(1,1,$1,'Fixture','https://cal.fixture.example/dav/main/','x',$2) RETURNING id`, string(o.kind), v.calID).Scan(&v.linkID); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Pool: pool, Factory: v.fact, Patcher: v.patch, Gate: o.gate, Instance: "test-1", Now: v.clk.now, Rand: func() float64 { return 0.5 },
		Switches: v.switches, Auth: o.authorizer, RunBudget: 60 * time.Second, Audit: v.rec, Notify: v.rec, Metrics: v.rec,
		Logger: slog.New(slog.NewTextHandler(v.logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	if o.mutate != nil {
		o.mutate(&cfg)
	}
	v.e, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !o.noWritable {
		v.enableWritable()
		v.runOK() // initial_sync → active
		if st, _ := v.linkState(); st != StateActive {
			t.Fatalf("link not active after baseline: %s", st)
		}
	}
}

func (v *testEnv) enableWritable() {
	v.t.Helper()
	if err := v.e.EnableWritable(v.ctx, v.owner, v.linkID, EnableParams{Direction: "both", Consent: "v1:sha256:test"}); err != nil {
		v.t.Fatalf("EnableWritable: %v", err)
	}
}

func (v *testEnv) withTx(fn func(svc appcollab.Service, tx pgx.Tx) error) error {
	tx, err := v.pool.MailboxTx(v.ctx, v.owner.TenantID, v.owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(v.ctx) }()
	if err := fn(appcollab.Service{Q: store.New(tx)}, tx); err != nil {
		return err
	}
	return tx.Commit(v.ctx)
}

// run 执行一次运行（不受冷却限制）。
func (v *testEnv) run() (RunResult, error) {
	v.t.Helper()
	v.release()
	return v.e.run(v.ctx, v.owner, v.linkID, TriggerSchedule, false)
}

func (v *testEnv) runOK() RunResult {
	v.t.Helper()
	res, err := v.run()
	if err != nil {
		v.t.Fatalf("run: %v (%+v)", err, res)
	}
	if res.Result != ResultOK {
		v.t.Fatalf("run result %s code=%s counts=%v", res.Result, res.Code, res.Counts)
	}
	return res
}

// settle 连续运行 n 次（用于「两次完整观测」与回环收敛）。
func (v *testEnv) settle(n int) {
	v.t.Helper()
	for range n {
		if _, err := v.run(); err != nil && !errors.Is(err, ErrBusy) {
			v.t.Fatalf("settle: %v", err)
		}
	}
}

func (v *testEnv) linkState() (state, reason string) {
	v.t.Helper()
	if err := v.pool.QueryRow(v.ctx, `SELECT sync_state,state_reason FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&state, &reason); err != nil {
		v.t.Fatal(err)
	}
	return
}

func (v *testEnv) ics(uid, summary string) []byte {
	return []byte(fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261201T000000Z\r\nDTSTART:20261215T100000Z\r\nDTEND:20261215T110000Z\r\nSUMMARY:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", uid, summary))
}

func (v *testEnv) vcf(name string) []byte {
	return []byte(fmt.Sprintf("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:%s\r\nN:;%s;;;\r\nEMAIL:%s@example.test\r\nEND:VCARD\r\n", name, name, strings.ToLower(name)))
}

// seedRemote 在上游放一个条目。
func (v *testEnv) seedRemote(key string, raw []byte) {
	v.t.Helper()
	v.fx.Seed(string(v.kind), davfixture.Item{Key: key, Raw: raw})
}

func (v *testEnv) remoteItems() map[string]davfixture.Item {
	out := map[string]davfixture.Item{}
	for _, it := range v.fx.Items(string(v.kind)) {
		out[it.Key] = it
	}
	return out
}

// remoteSummaries 返回上游所有日历条目的 SUMMARY 集合。
func (v *testEnv) remoteSummaries() map[string]bool {
	v.t.Helper()
	out := map[string]bool{}
	for _, it := range v.fx.Items(string(v.kind)) {
		if v.kind == synctypes.KindContacts {
			c, err := collab.ParseVCard(string(it.Raw))
			if err != nil {
				v.t.Fatal(err)
			}
			out[c.DisplayName] = true
			continue
		}
		ev, err := collab.ParseICalendar(string(it.Raw))
		if err != nil {
			v.t.Fatal(err)
		}
		out[ev.Summary] = true
	}
	return out
}

type localRow struct {
	ID      int64
	Summary string
	Version int64
	Deleted bool
	UID     string
}

// localRows 返回集合里的全部本地行（含已删除）。
func (v *testEnv) localRows() []localRow {
	v.t.Helper()
	var rows []localRow
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		var q string
		if v.kind == synctypes.KindContacts {
			q = `SELECT id, coalesce(display_name,''), version, deleted_at IS NOT NULL, '' FROM public.mailbox_contacts WHERE addressbook_id=$1 ORDER BY id`
		} else {
			q = `SELECT id, summary, version, deleted_at IS NOT NULL, uid FROM public.mailbox_events WHERE calendar_id=$1 ORDER BY id`
		}
		rs, err := tx.Query(v.ctx, q, v.calID)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r localRow
			if err := rs.Scan(&r.ID, &r.Summary, &r.Version, &r.Deleted, &r.UID); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return rows
}

func (v *testEnv) liveSummaries() map[string]int {
	out := map[string]int{}
	for _, r := range v.localRows() {
		if !r.Deleted {
			out[r.Summary]++
		}
	}
	return out
}

func (v *testEnv) findLocal(summary string) (localRow, bool) {
	for _, r := range v.localRows() {
		if r.Summary == summary {
			return r, true
		}
	}
	return localRow{}, false
}

// memberCreate 以成员身份新建事件（经捕获触发器入队）。
func (v *testEnv) memberCreate(summary string) int64 { return v.memberCreateWith(summary, nil) }

// memberCreateWith 同 memberCreate，可带出席者（调度类）。
func (v *testEnv) memberCreateWith(summary string, attendees []string) int64 {
	v.t.Helper()
	var id int64
	err := v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		if v.kind == synctypes.KindContacts {
			row, err := svc.CreateContact(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, v.calID, collab.Contact{DisplayName: summary, Emails: []collab.Email{{Address: strings.ToLower(summary) + "@example.test"}}})
			id = row.ID
			return err
		}
		start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
		uid := fmt.Sprintf("local-%s@t", strings.ReplaceAll(summary, " ", "-"))
		if len(attendees) > 0 {
			// 调度类创建会被 sync_sched_guard 拦截（需确认令牌）；测试里以链路写者身份落库，再手工入队。
			if _, err := tx.Exec(v.ctx, `SELECT set_config('urmail.dav_source_id', $1, true)`, fmt.Sprint(v.linkID)); err != nil {
				return err
			}
		}
		row, err := svc.CreateEvent(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, v.calID, uid,
			collab.Event{UID: uid, Summary: summary, StartsAt: start, EndsAt: start.Add(time.Hour), Status: "confirmed", Attendees: attendees})
		id = row.ID
		if err == nil && len(attendees) > 0 {
			_, err = tx.Exec(v.ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version) VALUES (1,1,$1,'calendar',$2,'upsert',$3)`,
				v.linkID, row.ID, row.Version)
		}
		return err
	})
	if err != nil {
		v.t.Fatalf("memberCreate: %v", err)
	}
	return id
}

// memberEdit 把某行的标题改为 summary。
func (v *testEnv) memberEdit(id int64, summary string) {
	v.t.Helper()
	err := v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		cur, err := loadLocal(v.ctx, tx, v.kind, 1, 1, id, true)
		if err != nil {
			return err
		}
		p := appcollab.Principal{TenantID: 1, MailboxID: 1}
		if v.kind == synctypes.KindContacts {
			c := *cur.Contact
			c.DisplayName = summary
			_, err = svc.UpdateContact(v.ctx, p, id, cur.Version, c)
			return err
		}
		e := *cur.Event
		e.Summary = summary
		_, err = svc.UpdateEvent(v.ctx, p, id, cur.Version, e)
		return err
	})
	if err != nil {
		v.t.Fatalf("memberEdit: %v", err)
	}
}

// memberDelete 软删除某行（成员身份）。
func (v *testEnv) memberDelete(id int64) {
	v.t.Helper()
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		cur, err := loadLocal(v.ctx, tx, v.kind, 1, 1, id, true)
		if err != nil {
			return err
		}
		_, err = writeLocalDelete(v.ctx, tx, appcollab.Principal{TenantID: 1, MailboxID: 1}, cur)
		return err
	})
	if err != nil {
		v.t.Fatalf("memberDelete: %v", err)
	}
}

func (v *testEnv) remoteDelete(key string) {
	v.t.Helper()
	if _, err := v.ad.Delete(v.ctx, synctypes.DeleteOp{Key: key}); err != nil {
		v.t.Fatalf("remote delete: %v", err)
	}
}

// remoteEdit 以「另一个客户端」把上游条目的 SUMMARY 改掉。
func (v *testEnv) remoteEdit(key, summary string) {
	v.t.Helper()
	v.fx.MutateAsOtherClient(string(v.kind), key, func(raw []byte) []byte {
		s := string(raw)
		for _, prefix := range []string{"SUMMARY:", "FN:"} {
			if i := strings.Index(s, prefix); i >= 0 {
				j := strings.IndexAny(s[i:], "\r\n")
				s = s[:i] + prefix + summary + s[i+j:]
				break
			}
		}
		return []byte(s)
	})
}

func (v *testEnv) outboxCount(status string) int {
	v.t.Helper()
	var n int
	q := `SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1`
	args := []any{v.linkID}
	if status != "" {
		q += ` AND status=$2`
		args = append(args, status)
	}
	if err := v.pool.QueryRow(v.ctx, q, args...).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	return n
}

func (v *testEnv) itemState(summaryKey string) (state string) {
	v.t.Helper()
	_ = v.pool.QueryRow(v.ctx, `SELECT item_state FROM workspace.dav_source_items WHERE source_id=$1 AND upstream_path=$2`, v.linkID, summaryKey).Scan(&state)
	return
}

func (v *testEnv) conflictReasons() []string {
	v.t.Helper()
	rows, err := v.pool.Query(v.ctx, `SELECT reason FROM workspace.sync_conflicts WHERE source_id=$1 ORDER BY id`, v.linkID)
	if err != nil {
		v.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			v.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (v *testEnv) setLink(set string, args ...any) {
	v.t.Helper()
	if _, err := v.pool.Exec(v.ctx, `UPDATE workspace.dav_sources SET `+set+` WHERE id=$1`, append([]any{v.linkID}, args...)...); err != nil {
		v.t.Fatal(err)
	}
}

func (v *testEnv) calls(op string) []davfixture.ProviderCall {
	var out []davfixture.ProviderCall
	for _, c := range v.fx.Calls() {
		if c.Op == op {
			out = append(out, c)
		}
	}
	return out
}

// release 跳过捕获触发器给编辑加的合并等待（upsert 的 not_before ≈ now()+8s）。删除的撤销窗口不动。
func (v *testEnv) release() {
	v.t.Helper()
	if _, err := v.pool.Exec(v.ctx, `UPDATE workspace.sync_outbox SET not_before=now() WHERE source_id=$1 AND not_before>now()
		AND (op_hint='upsert' OR coalesce((SELECT delete_grace_seconds FROM workspace.sync_policy WHERE tenant_id=1),600)=0)`, v.linkID); err != nil {
		v.t.Fatal(err)
	}
}

// reset 清空链路与本地集合内容后重建链路（属性测试复用同一个库，避免反复迁移）。
func (v *testEnv) reset(o envOpts) {
	v.t.Helper()
	v.fx.Close()
	if o.kind == "" {
		o.kind = synctypes.KindCalendar
	}
	mustExec(v, `DELETE FROM workspace.dav_sources WHERE id=$1`, v.linkID)
	if v.kind == synctypes.KindContacts {
		mustExec(v, `DELETE FROM public.mailbox_contacts WHERE addressbook_id=$1`, v.calID)
	} else {
		mustExec(v, `DELETE FROM public.mailbox_events WHERE calendar_id=$1`, v.calID)
	}
	v.attach(o)
}
