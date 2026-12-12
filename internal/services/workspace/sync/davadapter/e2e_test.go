package davadapter_test

// 端到端：T2 同步引擎 + 真实 DAV 适配器 + 真实 ICS 补丁器 ↔ davfixture 夹具服务器（PG 必需）。
//
//	export URMAIL_TEST_DATABASE_URL='postgres://urmail@127.0.0.1:54329/postgres?sslmode=disable'

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/davadapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

var e2eSalt = []byte("e2e-salt")

type e2e struct {
	t      *testing.T
	ctx    context.Context
	pool   *db.Pool
	fx     *davfixture.Server
	eng    *engine.Engine
	owner  synctypes.Owner
	linkID int64
	calID  int64
	patch  synctypes.Patcher
}

func newE2E(t *testing.T, fxOpts ...davfixture.Option) *e2e {
	t.Helper()
	if os.Getenv("URMAIL_TEST_DATABASE_URL") == "" {
		t.Skip("URMAIL_TEST_DATABASE_URL is not set")
	}
	dsn := testdb.New(t)
	ctx := t.Context()
	testdb.MigrateTo(t, dsn, 270)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO brands(slug,name) VALUES ('fixture','Fixture');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
		INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'fixture.example','delegated','active','t',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@fixture.example','x')`)
	mustExec(`INSERT INTO workspace.sync_policy(tenant_id,writable_enabled,direct_dav_writable,direct_dav_hosts,delete_grace_seconds)
		VALUES(1,true,'allowlist','{127.0.0.1}',0)`)

	fx := davfixture.New(t, append([]davfixture.Option{davfixture.WithCredentials("alice", "pw"), davfixture.WithClockStart(time.Now().UTC())}, fxOpts...)...)
	v := &e2e{t: t, ctx: ctx, pool: pool, fx: fx, owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, patch: syncpatch.NewICalPatcher(e2eSalt)}

	if err := v.withTx(func(svc appcollab.Service, _ pgx.Tx) error {
		cal, err := svc.EnsureCalendar(ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, "Fixture", "UTC")
		v.calID = cal.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id)
		VALUES(1,1,'calendar','Fixture',$1,'sealed',$2) RETURNING id`, fx.CollectionURL(davfixture.KindCalendar), v.calID).Scan(&v.linkID); err != nil {
		t.Fatal(err)
	}
	factory := davadapter.NewFactory(davadapter.Deps{
		HTTP: fx.HTTPClient(),
		Credentials: func(context.Context, synctypes.LinkRef) (davadapter.Credentials, error) {
			return davadapter.Credentials{Username: "alice", Password: "pw"}, nil
		},
		Salt: func(int64) []byte { return e2eSalt },
	})
	v.eng, err = engine.New(engine.Config{
		Pool: pool, Factory: factory, Patcher: v.patch, Instance: "e2e", ManualCooldown: time.Nanosecond,
		Rand:     func() float64 { return 0.5 },
		Switches: func() engine.Switches { return engine.Switches{Writable: true} },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.eng.EnableWritable(ctx, v.owner, v.linkID, engine.EnableParams{Direction: "both", Consent: "v1:sha256:test"}); err != nil {
		t.Fatalf("EnableWritable: %v", err)
	}
	return v
}

func (v *e2e) withTx(fn func(svc appcollab.Service, tx pgx.Tx) error) error {
	tx, err := v.pool.MailboxTx(v.ctx, 1, 1)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(v.ctx) }()
	if err := fn(appcollab.Service{Q: store.New(tx)}, tx); err != nil {
		return err
	}
	return tx.Commit(v.ctx)
}

// run 跑一次（先放行捕获触发器加的合并等待）。
func (v *e2e) run() engine.RunResult {
	v.t.Helper()
	if _, err := v.pool.Exec(v.ctx, `UPDATE workspace.sync_outbox SET not_before=now() WHERE source_id=$1 AND not_before>now()`, v.linkID); err != nil {
		v.t.Fatal(err)
	}
	res, err := v.eng.RunNow(v.ctx, v.owner, v.linkID)
	if err != nil {
		v.t.Fatalf("run: %v (%+v)", err, res)
	}
	return res
}

func (v *e2e) runOK() {
	v.t.Helper()
	if res := v.run(); res.Result != engine.ResultOK {
		v.t.Fatalf("result %s code=%s counts=%v", res.Result, res.Code, res.Counts)
	}
}

func (v *e2e) settle(n int) {
	v.t.Helper()
	for range n {
		v.run()
	}
}

func (v *e2e) state() (state, reason string) {
	v.t.Helper()
	if err := v.pool.QueryRow(v.ctx, `SELECT sync_state,state_reason FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&state, &reason); err != nil {
		v.t.Fatal(err)
	}
	return
}

type local struct {
	ID      int64
	UID     string
	Summary string
	Version int64
	Deleted bool
}

func (v *e2e) locals() []local {
	v.t.Helper()
	var out []local
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		rows, err := tx.Query(v.ctx, `SELECT id, uid, summary, version, deleted_at IS NOT NULL FROM public.mailbox_events WHERE calendar_id=$1 ORDER BY id`, v.calID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l local
			if err := rows.Scan(&l.ID, &l.UID, &l.Summary, &l.Version, &l.Deleted); err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return out
}

func (v *e2e) live() map[string]local {
	out := map[string]local{}
	for _, l := range v.locals() {
		if !l.Deleted {
			out[l.Summary] = l
		}
	}
	return out
}

func (v *e2e) memberCreate(summary string) int64 {
	return v.memberCreateUID(summary, "local-"+strings.ReplaceAll(strings.ToLower(summary), " ", "-")+"@t")
}

func (v *e2e) memberCreateUID(summary, uid string) int64 {
	v.t.Helper()
	var id int64
	err := v.withTx(func(svc appcollab.Service, _ pgx.Tx) error {
		start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
		row, err := svc.CreateEvent(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, v.calID, uid,
			collab.Event{UID: uid, Summary: summary, StartsAt: start, EndsAt: start.Add(time.Hour), Status: "confirmed"})
		id = row.ID
		return err
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return id
}

func (v *e2e) memberEdit(id int64, edit func(*collab.Event)) {
	v.t.Helper()
	if err := v.tryEdit(id, edit); err != nil {
		v.t.Fatalf("memberEdit: %v", err)
	}
}

func (v *e2e) tryEdit(id int64, edit func(*collab.Event)) error {
	return v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		rows, err := tx.Query(v.ctx, `SELECT * FROM public.mailbox_events WHERE tenant_id=1 AND mailbox_id=1 AND id=$1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		row, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[store.MailboxEvents])
		if err != nil {
			return err
		}
		ev, _, err := appcollab.EventFromRow(row)
		if err != nil {
			return err
		}
		edit(&ev)
		_, err = svc.UpdateEvent(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, id, row.Version, ev)
		return err
	})
}

func (v *e2e) memberDelete(id int64) {
	v.t.Helper()
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		var ver int64
		if err := tx.QueryRow(v.ctx, `SELECT version FROM public.mailbox_events WHERE tenant_id=1 AND mailbox_id=1 AND id=$1 FOR UPDATE`, id).Scan(&ver); err != nil {
			return err
		}
		_, err := store.New(tx).PlatformDeleteEvent(v.ctx, store.PlatformDeleteEventParams{TenantID: 1, MailboxID: 1, ID: id, Version: ver})
		return err
	})
	if err != nil {
		v.t.Fatalf("memberDelete: %v", err)
	}
}

func (v *e2e) remote() map[string]davfixture.Item {
	out := map[string]davfixture.Item{}
	for _, it := range v.fx.Items(davfixture.KindCalendar) {
		out[it.Key] = it
	}
	return out
}

func (v *e2e) remoteSummaries() map[string]string {
	out := map[string]string{}
	for k, it := range v.remote() {
		if ev, err := collab.ParseICalendar(string(it.Raw)); err == nil {
			out[ev.Summary] = k
		}
	}
	return out
}

func (v *e2e) puts() (n int, last davfixture.RecordedRequest) {
	for _, r := range v.fx.Requests() {
		if r.Method == http.MethodPut {
			n++
			last = r
		}
	}
	return
}

func (v *e2e) itemKeys() []string {
	rows, err := v.pool.Query(v.ctx, `SELECT upstream_path FROM workspace.dav_source_items WHERE source_id=$1 ORDER BY upstream_path`, v.linkID)
	if err != nil {
		v.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			v.t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

func personalSamples(t *testing.T, limit int) []davfixture.Sample {
	t.Helper()
	p := syncpatch.NewICalPatcher(e2eSalt)
	var out []davfixture.Sample
	for _, s := range davfixture.MustCorpus("calendar") {
		if !s.Parseable || s.Unpatchable || s.HasTag("rdate") || s.HasTag("todo") {
			continue
		}
		cls, err := p.Classify(synctypes.KindCalendar, s.Raw, []string{"a@fixture.example", "alice@fixture.example"})
		if err != nil || cls.Class != "personal" || cls.LockReason != "" {
			continue
		}
		if _, err := collab.ParseICalendar(string(s.Raw)); err != nil {
			continue
		}
		out = append(out, s)
		if len(out) == limit {
			break
		}
	}
	if len(out) < 5 {
		t.Fatalf("corpus has only %d personal patchable samples", len(out))
	}
	return out
}

// foldedProp 返回去掉指定属性（含其折行续行）后的物理行，用于「其余字节逐行不变」的断言。
func linesWithout(raw []byte, names ...string) []string {
	skip := map[string]bool{}
	for _, n := range names {
		skip[n] = true
	}
	var out []string
	drop := false
	for _, ln := range strings.SplitAfter(string(raw), "\n") {
		if ln == "" {
			continue
		}
		if ln[0] == ' ' || ln[0] == '\t' {
			if !drop {
				out = append(out, ln)
			}
			continue
		}
		name := ln
		if i := strings.IndexAny(ln, ":;"); i >= 0 {
			name = ln[:i]
		}
		drop = skip[strings.ToUpper(name)]
		if !drop {
			out = append(out, ln)
		}
	}
	return out
}

var randomUID = regexp.MustCompile(`(?m)^UID:[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}@urmail\r?$`)

// 创建 / 编辑 / 删除端到端，在三档游标上各跑一遍。
func TestE2ECreateEditDeleteAcrossCursorTiers(t *testing.T) {
	for _, tier := range []struct {
		name string
		kind davfixture.CursorKind
	}{{"sync-token", davfixture.SyncToken}, {"ctag", davfixture.CTag}, {"none", davfixture.None}} {
		t.Run(tier.name, func(t *testing.T) {
			v := newE2E(t, davfixture.WithCursor(tier.kind))
			samples := personalSamples(t, 6)
			for _, s := range samples {
				v.fx.Seed(davfixture.KindCalendar, s.Item())
			}
			v.runOK() // initial_sync → active
			if st, why := v.state(); st != "active" {
				t.Fatalf("state %s/%s", st, why)
			}
			if n := len(v.live()); n != len(samples) {
				t.Fatalf("baseline imported %d of %d events", n, len(samples))
			}
			// 基线之后什么都不应被推回（回显抑制 / 无变化）。
			v.settle(2)
			if n, _ := v.puts(); n != 0 {
				t.Fatalf("a pure pull must not write upstream (%d PUTs)", n)
			}

			// 编辑：只改 SUMMARY，其余字节（会议链接、附件、X- 属性、VALARM、折行、VTIMEZONE）逐行保持。
			for _, s := range samples {
				ev, err := collab.ParseICalendar(string(s.Raw))
				if err != nil {
					t.Fatal(err)
				}
				l := v.live()[ev.Summary]
				if l.ID == 0 {
					t.Fatalf("%s: local row missing", s.File)
				}
				newSummary := "Edited " + strings.ReplaceAll(s.File, ".ics", "")
				v.memberEdit(l.ID, func(e *collab.Event) { e.Summary = newSummary })
				v.settle(2)
				key := "/dav/calendars/alice/default/" + s.File
				it, ok := v.fx.Item(davfixture.KindCalendar, key)
				if !ok {
					t.Fatalf("%s: remote item vanished", s.File)
				}
				got, err := collab.ParseICalendar(string(it.Raw))
				if err != nil || got.Summary != newSummary {
					t.Fatalf("%s: summary not pushed: %v %q", s.File, err, got.Summary)
				}
				want := linesWithout(s.Raw, "SUMMARY", "DTSTAMP", "LAST-MODIFIED", "SEQUENCE")
				have := linesWithout(it.Raw, "SUMMARY", "DTSTAMP", "LAST-MODIFIED", "SEQUENCE")
				if strings.Join(want, "") != strings.Join(have, "") {
					t.Fatalf("%s: unrelated bytes changed.\n--- before\n%s\n--- after\n%s", s.File, s.Raw, it.Raw)
				}
			}
			putsAfterEdits, _ := v.puts()
			if putsAfterEdits != len(samples) {
				t.Fatalf("expected one PUT per edit, got %d for %d edits", putsAfterEdits, len(samples))
			}

			// 创建：独立随机 UID（不是 dav-<sha>@urmail 重写）、裸资源名、If-None-Match: *。
			v.fx.ResetRequests()
			id := v.memberCreate("Brand New")
			v.settle(2)
			key, ok := v.remoteSummaries()["Brand New"]
			if !ok {
				t.Fatalf("create did not reach upstream: %v", v.remoteSummaries())
			}
			if !regexp.MustCompile(`^(/dav/calendars/alice/default/)?urmail-[0-9a-f]{16}\.ics$`).MatchString(key) {
				t.Fatalf("resource name %q", key)
			}
			raw := v.remote()[key].Raw
			if !bytes.Contains(raw, []byte("UID:local-brand-new@t")) || bytes.Contains(raw, []byte("UID:dav-")) {
				t.Fatalf("a valid local UID is kept for new events:\n%s", raw)
			}
			if n, last := v.puts(); n != 1 || last.IfNoneMatch != "*" || last.IfMatch != "" {
				t.Fatalf("create PUTs: %d %+v", n, last)
			}
			if keys := v.itemKeys(); !containsStr(keys, strings.TrimPrefix(key, "/dav/calendars/alice/default/")) {
				t.Fatalf("mapping keys %v do not hold the bare resource name", keys)
			}
			if st, why := v.state(); st != "active" {
				t.Fatalf("state %s/%s", st, why)
			}

			// 删除。
			v.memberDelete(id)
			v.settle(2)
			if _, still := v.remoteSummaries()["Brand New"]; still {
				t.Fatal("delete did not reach upstream")
			}
			// 回显 / 回环收敛：再跑几轮，不产生新的写入或本地版本变化。
			before := v.locals()
			putsBefore, _ := v.puts()
			v.settle(3)
			if n, _ := v.puts(); n != putsBefore {
				t.Fatalf("loop: %d extra PUTs after convergence", n-putsBefore)
			}
			after := v.locals()
			if len(before) != len(after) {
				t.Fatal("rows appeared / vanished while converging")
			}
			for i := range before {
				if before[i].Version != after[i].Version {
					t.Fatalf("row %d version churned %d → %d", before[i].ID, before[i].Version, after[i].Version)
				}
			}
		})
	}
}

// 只读镜像曾改写出的 dav-<sha>@urmail UID 不得带到上游：新建事件使用独立随机 UID。
func TestE2ERewrittenMirrorUIDIsReplacedByRandomUID(t *testing.T) {
	v := newE2E(t)
	v.runOK()
	v.memberCreateUID("Mirror Born", "dav-0123456789abcdef@urmail")
	v.settle(2)
	key, ok := v.remoteSummaries()["Mirror Born"]
	if !ok {
		t.Fatalf("%v", v.remoteSummaries())
	}
	raw := v.remote()[key].Raw
	if !randomUID.Match(raw) || bytes.Contains(raw, []byte("dav-0123")) {
		t.Fatalf("expected independent random UID:\n%s", raw)
	}
	if n, last := v.puts(); n != 1 || last.IfNoneMatch != "*" {
		t.Fatalf("%d %+v", n, last)
	}
	// 之后的编辑仍然能落到同一条上游资源（映射保存了引擎视角的键，而不是 UID）。
	v.memberEdit(v.live()["Mirror Born"].ID, func(e *collab.Event) { e.Summary = "Mirror Born v2" })
	v.settle(3)
	if rs := v.remoteSummaries(); len(rs) != 1 || rs["Mirror Born v2"] == "" {
		t.Fatalf("%v", rs)
	}
	if rows := v.locals(); len(rows) != 1 {
		t.Fatalf("a UID substitution must not duplicate the local row: %+v", rows)
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// 服务器规范化改写（刷新 DTSTAMP、追加 X- 属性、不返回 ETag）：写后读回作为基线，不产生回环写入、不改本地版本。
func TestE2ENormalizingServerDoesNotLoop(t *testing.T) {
	v := newE2E(t, davfixture.WithNormalizeRewrite(true))
	v.runOK()
	id := v.memberCreate("Rewritten")
	v.settle(2)
	if _, ok := v.remoteSummaries()["Rewritten"]; !ok {
		t.Fatalf("%v", v.remoteSummaries())
	}
	ver := v.live()["Rewritten"].Version
	v.memberEdit(id, func(e *collab.Event) { e.Summary = "Rewritten v2" })
	v.settle(2)
	if _, ok := v.remoteSummaries()["Rewritten v2"]; !ok {
		t.Fatalf("%v", v.remoteSummaries())
	}
	putsBefore, _ := v.puts()
	v.settle(4)
	if n, _ := v.puts(); n != putsBefore {
		t.Fatalf("%d PUTs after convergence", n-putsBefore)
	}
	if got := v.live()["Rewritten v2"]; got.Version != ver+1 || len(v.locals()) != 1 {
		t.Fatalf("local version churned: %+v (was %d) rows=%d", got, ver, len(v.locals()))
	}
}

// 冲突：同一条目两边同时改 → LWW 收敛到一个值，且双方一致、出站队列清空。
func TestE2EConflictConverges(t *testing.T) {
	v := newE2E(t)
	v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "a.ics", Raw: icsOf("uid-a", "Base")})
	v.runOK()
	id := v.live()["Base"].ID
	v.memberEdit(id, func(e *collab.Event) { e.Summary = "Local Side" })
	v.fx.MutateAsOtherClient("a.ics", func([]byte) []byte { return icsOf("uid-a", "Remote Side") })
	v.settle(4)
	live := v.live()
	rs := v.remoteSummaries()
	if len(live) != 1 || len(rs) != 1 {
		t.Fatalf("local=%v remote=%v", live, rs)
	}
	for s := range live {
		if _, ok := rs[s]; !ok {
			t.Fatalf("diverged: local %v remote %v", live, rs)
		}
	}
	var conflicts int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.sync_conflicts WHERE source_id=$1`, v.linkID).Scan(&conflicts); err != nil || conflicts != 1 {
		t.Fatalf("conflict rows: %d %v (the losing side must be preserved)", conflicts, err)
	}
	if st, why := v.state(); st != "active" {
		t.Fatalf("%s/%s", st, why)
	}
}

// 响应丢失 / 412：重试后上游恰好一份，不盲目重放。
func TestE2ELostResponseIsIdempotent(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			v := newE2E(t)
			v.runOK()
			v.memberCreate("Lost Response")
			rule := v.fx.Fault().Timeout(applied, davfixture.On("PUT"), davfixture.Times(1))
			_ = v.run()
			rule.Remove()
			v.settle(4)
			if n := len(v.remote()); n != 1 {
				t.Fatalf("%d upstream copies: %v", n, v.remoteSummaries())
			}
			if _, ok := v.remoteSummaries()["Lost Response"]; !ok {
				t.Fatalf("%v", v.remoteSummaries())
			}
			if rows := v.locals(); len(rows) != 1 {
				t.Fatalf("local rows: %+v", rows)
			}
			if st, why := v.state(); st != "active" {
				t.Fatalf("%s/%s", st, why)
			}
			var pending int
			_ = v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&pending)
			if pending != 0 {
				t.Fatalf("outbox not drained: %d", pending)
			}
		})
	}
}

func TestE2EPrecondition412Resolves(t *testing.T) {
	v := newE2E(t)
	v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "a.ics", Raw: icsOf("uid-a", "Base")})
	v.runOK()
	v.memberEdit(v.live()["Base"].ID, func(e *collab.Event) { e.Summary = "Local Edit" })
	rule := v.fx.Fault().Status(412, davfixture.On("PUT"), davfixture.Times(1))
	v.settle(4)
	rule.Remove()
	if _, ok := v.remoteSummaries()["Local Edit"]; !ok || len(v.remote()) != 1 {
		t.Fatalf("%v", v.remoteSummaries())
	}
}

// 不可解析 / 不可补丁的条目被隔离，其余同步不受影响；被锁的条目上游字节保持不变。
func TestE2EUnparseableAndLockedItemsAreIsolated(t *testing.T) {
	v := newE2E(t)
	v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "good.ics", Raw: icsOf("uid-good", "Good")})
	v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "broken.ics", Raw: []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\n")})
	var locked davfixture.Sample
	for _, s := range davfixture.MustCorpus("calendar") {
		if s.File == "cal-edge-rdate.ics" {
			locked = s
		}
	}
	if locked.File == "" {
		t.Fatal("corpus sample missing")
	}
	v.fx.Seed(davfixture.KindCalendar, locked.Item())
	v.runOK() // 无法解析的条目由引擎隔离：不拖住 initial_sync，成员在问题清单可见
	if _, ok := v.live()["Good"]; !ok {
		t.Fatalf("healthy item not imported: %v", v.live())
	}
	// 坏条目只在首轮被报告一次（之后按 ETag 跳过）；第二轮链路进入 active，健康条目照常同步。
	if st, why := v.state(); st != "active" {
		t.Fatalf("one bad item must not keep the link out of 'active': %s/%s", st, why)
	}
	ev, _ := collab.ParseICalendar(string(locked.Raw))
	l := v.live()[ev.Summary]
	if l.ID != 0 {
		// 不可补丁 → 本地只读：成员的编辑在本地就被拒绝，根本不会入队。
		if err := v.tryEdit(l.ID, func(e *collab.Event) { e.Summary = "Should Never Reach Upstream" }); err == nil {
			t.Fatal("a locked item must be read-only locally")
		}
	}
	v.memberEdit(v.live()["Good"].ID, func(e *collab.Event) { e.Summary = "Good v2" })
	v.settle(3)
	if _, ok := v.remoteSummaries()["Good v2"]; !ok {
		t.Fatalf("healthy edit lost: %v", v.remoteSummaries())
	}
	for _, it := range v.remote() {
		if strings.Contains(string(it.Raw), "Should Never Reach Upstream") {
			t.Fatal("an unpatchable item was overwritten")
		}
	}
	got, _ := v.fx.Item(davfixture.KindCalendar, "/dav/calendars/alice/default/"+locked.File)
	if !bytes.Equal(got.Raw, locked.Raw) {
		t.Fatal("locked item upstream bytes changed")
	}
}

// 列表悄悄少了条目（合法 XML）：不会据此删本地（两次观测规则 + 熔断由引擎负责，适配器不制造删除）。
func TestE2EDroppedListingItemsDoNotDeleteLocalRows(t *testing.T) {
	v := newE2E(t, davfixture.WithCursor(davfixture.None))
	for i := range 5 {
		v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: fmt.Sprintf("k%d.ics", i), Raw: icsOf(fmt.Sprintf("uid-%d", i), fmt.Sprintf("Item %d", i))})
	}
	v.runOK()
	if len(v.live()) != 5 {
		t.Fatalf("baseline: %d", len(v.live()))
	}
	rule := v.fx.Fault().DropItems(3, davfixture.On("REPORT"), davfixture.Times(1))
	v.run()
	rule.Remove()
	if len(v.live()) != 5 {
		t.Fatalf("a single short listing deleted local rows: %v", v.live())
	}
	v.settle(2) // 完整列表再次出现 → 缺失标记被清除
	if len(v.live()) != 5 {
		t.Fatalf("rows lost after recovery: %v", v.live())
	}
}

// 游标失效（服务器重置 sync-token）→ 全量对账，期间不据缺失推出删除。
func TestE2ECursorResetReconcilesWithoutDeletes(t *testing.T) {
	v := newE2E(t)
	for i := range 3 {
		v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: fmt.Sprintf("k%d.ics", i), Raw: icsOf(fmt.Sprintf("uid-%d", i), fmt.Sprintf("Item %d", i))})
	}
	v.runOK()
	v.fx.Fault().ResetCursor()
	v.fx.Seed(davfixture.KindCalendar, davfixture.Item{Key: "late.ics", Raw: icsOf("uid-late", "Late")})
	v.runOK()
	if len(v.live()) != 4 {
		t.Fatalf("%v", v.live())
	}
}

// 重定向：写请求被重定向 → REDIRECT，链路进入 needs_attention，凭据不外泄、不重放。
func TestE2ERedirectNeedsAttentionNeverFollows(t *testing.T) {
	v := newE2E(t)
	v.runOK()
	v.memberCreate("Redirected")
	v.fx.Fault().Redirect(true, davfixture.On("PUT"))
	v.run()
	if hits := v.fx.RedirectSinkHits(); len(hits) != 0 {
		t.Fatalf("followed: %+v", hits)
	}
	if st, why := v.state(); st == "active" {
		t.Fatalf("link must leave 'active' on a redirect, got %s/%s", st, why)
	}
	if len(v.remote()) != 0 {
		t.Fatal("nothing may be written upstream")
	}
}

// 审计 / 指标 / 日志里没有日历内容、参会人地址、凭据、完整 URL（适配器自身不记录日志；这里校验引擎落库的错误码与审计）。
func TestE2ENoSensitiveDataInStoredErrors(t *testing.T) {
	v := newE2E(t)
	v.runOK()
	v.memberCreate("TOPSECRET-TITLE")
	v.fx.Fault().Status(500, davfixture.On("PUT"), davfixture.Times(1))
	v.run()
	for _, q := range []string{
		`SELECT coalesce(string_agg(last_error_code||' '||hold_reason,' '),'') FROM workspace.sync_outbox WHERE source_id=$1`,
		`SELECT coalesce(string_agg(state_reason,' '),'') FROM workspace.dav_sources WHERE id=$1`,
	} {
		var s string
		if err := v.pool.QueryRow(v.ctx, q, v.linkID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"TOPSECRET", "127.0.0.1", "alice", "pw", "https://", "/dav/"} {
			if strings.Contains(s, bad) {
				t.Fatalf("stored error text leaks %q: %q", bad, s)
			}
		}
	}
}

func icsOf(uid, summary string) []byte {
	return []byte(fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261201T000000Z\r\nDTSTART:20261215T100000Z\r\nDTEND:20261215T110000Z\r\nSUMMARY:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", uid, summary))
}
