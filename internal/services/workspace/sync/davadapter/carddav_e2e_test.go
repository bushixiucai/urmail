package davadapter_test

// 端到端（T7）：T2 同步引擎 + 真实 CardDAV 适配器 + 真实 vCard 补丁器 ↔ davfixture 夹具服务器（PG 必需）。
//
//	export URMAIL_TEST_DATABASE_URL='postgres://urmail@127.0.0.1:54329/postgres?sslmode=disable'

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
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

const abKeyPrefix = "/dav/addressbooks/alice/default/"

type c2e struct {
	t        *testing.T
	ctx      context.Context
	pool     *db.Pool
	fx       *davfixture.Server
	eng      *engine.Engine
	owner    synctypes.Owner
	linkID   int64
	bookID   int64
	contacts *atomic.Bool // URMAIL_SYNC_CONTACTS_WRITABLE
}

type c2eOpts struct {
	contactsOff bool   // 开关默认关
	direction   string // 链路方向；默认 both
	skipEnable  bool
}

func newC2E(t *testing.T, o c2eOpts, fxOpts ...davfixture.Option) *c2e {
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
	v := &c2e{t: t, ctx: ctx, pool: pool, fx: fx, owner: synctypes.Owner{TenantID: 1, MailboxID: 1}, contacts: &atomic.Bool{}}
	v.contacts.Store(!o.contactsOff)

	if err := v.withTx(func(svc appcollab.Service, _ pgx.Tx) error {
		book, err := svc.EnsureAddressbook(ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, "Fixture")
		v.bookID = book.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id)
		VALUES(1,1,'contacts','Fixture',$1,'sealed',$2) RETURNING id`, fx.CollectionURL(davfixture.KindContacts), v.bookID).Scan(&v.linkID); err != nil {
		t.Fatal(err)
	}
	factory := davadapter.NewFactory(davadapter.Deps{
		HTTP: fx.HTTPClient(),
		Credentials: func(context.Context, synctypes.LinkRef) (davadapter.Credentials, error) {
			return davadapter.Credentials{Username: "alice", Password: "pw"}, nil
		},
	})
	v.eng, err = engine.New(engine.Config{
		Pool: pool, Factory: factory, Patcher: syncpatch.New([]byte("e2e-salt")), Instance: "e2e", ManualCooldown: time.Nanosecond,
		Rand: func() float64 { return 0.5 },
		Switches: func() engine.Switches {
			return engine.Switches{Writable: true, ContactsWritable: v.contacts.Load()}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !o.skipEnable {
		dir := o.direction
		if dir == "" {
			dir = "both"
		}
		if err := v.eng.EnableWritable(ctx, v.owner, v.linkID, engine.EnableParams{Direction: dir, Consent: "v1:sha256:test"}); err != nil {
			if o.contactsOff {
				return v
			}
			t.Fatalf("EnableWritable: %v", err)
		}
	}
	return v
}

func (v *c2e) withTx(fn func(svc appcollab.Service, tx pgx.Tx) error) error {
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

func (v *c2e) run() engine.RunResult {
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

func (v *c2e) runOK() {
	v.t.Helper()
	if res := v.run(); res.Result != engine.ResultOK {
		v.t.Fatalf("result %s code=%s counts=%v", res.Result, res.Code, res.Counts)
	}
}

func (v *c2e) settle(n int) {
	v.t.Helper()
	for range n {
		v.run()
	}
}

func (v *c2e) state() (state, reason string) {
	v.t.Helper()
	if err := v.pool.QueryRow(v.ctx, `SELECT sync_state,state_reason FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&state, &reason); err != nil {
		v.t.Fatal(err)
	}
	return
}

type lcontact struct {
	ID      int64
	Name    string
	Version int64
	Deleted bool
}

func (v *c2e) locals() []lcontact {
	v.t.Helper()
	var out []lcontact
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		rows, err := tx.Query(v.ctx, `SELECT id, display_name, version, deleted_at IS NOT NULL FROM public.mailbox_contacts WHERE addressbook_id=$1 ORDER BY id`, v.bookID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l lcontact
			if err := rows.Scan(&l.ID, &l.Name, &l.Version, &l.Deleted); err != nil {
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

func (v *c2e) live() map[string]lcontact {
	out := map[string]lcontact{}
	for _, l := range v.locals() {
		if !l.Deleted {
			out[l.Name] = l
		}
	}
	return out
}

func (v *c2e) tryCreate(c collab.Contact) error {
	return v.withTx(func(svc appcollab.Service, _ pgx.Tx) error {
		_, err := svc.CreateContact(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, v.bookID, c)
		return err
	})
}

func (v *c2e) create(c collab.Contact) int64 {
	v.t.Helper()
	var id int64
	err := v.withTx(func(svc appcollab.Service, _ pgx.Tx) error {
		row, err := svc.CreateContact(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, v.bookID, c)
		id = row.ID
		return err
	})
	if err != nil {
		v.t.Fatalf("create: %v", err)
	}
	return id
}

// dumpOutbox 供失败时诊断。
func (v *c2e) dumpOutbox() string {
	rows, err := v.pool.Query(v.ctx, `SELECT local_id,status,hold_reason||'/'||last_error_code,attempts FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id int64
		var st, hr string
		var at int
		_ = rows.Scan(&id, &st, &hr, &at)
		fmt.Fprintf(&b, "[local=%d %s %s attempts=%d]", id, st, hr, at)
	}
	st, why := v.state()
	return b.String() + " state=" + st + "/" + why
}

func (v *c2e) edit(id int64, f func(*collab.Contact)) {
	v.t.Helper()
	err := v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		rows, err := tx.Query(v.ctx, `SELECT * FROM public.mailbox_contacts WHERE tenant_id=1 AND mailbox_id=1 AND id=$1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		row, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[store.MailboxContacts])
		if err != nil {
			return err
		}
		c := appcollab.ContactFromRow(row)
		f(&c)
		_, err = svc.UpdateContact(v.ctx, appcollab.Principal{TenantID: 1, MailboxID: 1}, id, row.Version, c)
		return err
	})
	if err != nil {
		v.t.Fatalf("edit: %v", err)
	}
}

func (v *c2e) del(id int64) {
	v.t.Helper()
	err := v.withTx(func(_ appcollab.Service, tx pgx.Tx) error {
		var ver int64
		if err := tx.QueryRow(v.ctx, `SELECT version FROM public.mailbox_contacts WHERE tenant_id=1 AND mailbox_id=1 AND id=$1 FOR UPDATE`, id).Scan(&ver); err != nil {
			return err
		}
		_, err := store.New(tx).PlatformDeleteContact(v.ctx, store.PlatformDeleteContactParams{TenantID: 1, MailboxID: 1, ID: id, Version: ver})
		return err
	})
	if err != nil {
		v.t.Fatalf("delete: %v", err)
	}
}

func (v *c2e) rawOf(name string) []byte {
	it, _ := v.fx.Item(davfixture.KindContacts, abKeyPrefix+name)
	return it.Raw
}

func (v *c2e) remote() map[string]davfixture.Item {
	out := map[string]davfixture.Item{}
	for _, it := range v.fx.Items(davfixture.KindContacts) {
		out[it.Key] = it
	}
	return out
}

// remoteNames 以 FN 为索引。
func (v *c2e) remoteNames() map[string]string {
	out := map[string]string{}
	for k, it := range v.remote() {
		if c, err := collab.ParseVCard(string(it.Raw)); err == nil {
			out[c.DisplayName] = k
		}
	}
	return out
}

func (v *c2e) puts() (n int, last davfixture.RecordedRequest) {
	for _, r := range v.fx.Requests() {
		if r.Method == http.MethodPut {
			n++
			last = r
		}
	}
	return
}

func (v *c2e) outboxCount() int {
	var n int
	_ = v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&n)
	return n
}

func contactSamples(t *testing.T, limit int) []davfixture.Sample {
	t.Helper()
	p := syncpatch.New([]byte("x"))
	var out []davfixture.Sample
	for _, s := range davfixture.MustCorpus("contacts") {
		if !s.Parseable || s.Unpatchable {
			continue
		}
		c, err := collab.ParseVCard(string(s.Raw))
		if err != nil || c.DisplayName == "" {
			continue
		}
		cls, err := p.Classify(synctypes.KindContacts, s.Raw, nil)
		if err != nil || cls.LockReason != "" {
			continue
		}
		out = append(out, s)
		if len(out) == limit {
			break
		}
	}
	if len(out) < min(limit, 5) {
		t.Fatalf("corpus has only %d patchable contact samples", len(out))
	}
	return out
}

func vcardOf(uid, fn string, extra ...string) []byte {
	lines := make([]string, 0, 5+len(extra)+1)
	lines = append(lines, "BEGIN:VCARD", "VERSION:3.0", "UID:"+uid, "FN:"+fn, "N:"+fn+";;;;")
	lines = append(lines, extra...)
	lines = append(lines, "END:VCARD")
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func cardLinesWithout(raw []byte, names ...string) string {
	skip := map[string]bool{}
	for _, n := range names {
		skip[n] = true
	}
	var b strings.Builder
	drop := false
	for _, ln := range strings.SplitAfter(string(raw), "\n") {
		if ln == "" {
			continue
		}
		if ln[0] == ' ' || ln[0] == '\t' {
			if !drop {
				b.WriteString(ln)
			}
			continue
		}
		name := ln
		if i := strings.IndexAny(ln, ":;"); i >= 0 {
			name = ln[:i]
		}
		if i := strings.IndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
		drop = skip[strings.ToUpper(name)]
		if !drop {
			b.WriteString(ln)
		}
	}
	return b.String()
}

// 创建 / 编辑 / 删除端到端（三档游标）：只改一个字段，其余字节（X- 属性、PHOTO、分组属性、折行、多值）逐行保持。
func TestE2ECardCreateEditDeleteAcrossCursorTiers(t *testing.T) {
	for _, tier := range []struct {
		name string
		kind davfixture.CursorKind
	}{{"sync-token", davfixture.SyncToken}, {"ctag", davfixture.CTag}, {"none", davfixture.None}} {
		t.Run(tier.name, func(t *testing.T) {
			v := newC2E(t, c2eOpts{}, davfixture.WithCursor(tier.kind))
			samples := contactSamples(t, 8)
			for _, s := range samples {
				v.fx.Seed(davfixture.KindContacts, s.Item())
			}
			v.runOK()
			if st, why := v.state(); st != "active" {
				t.Fatalf("state %s/%s", st, why)
			}
			if n := len(v.live()); n != len(samples) {
				t.Fatalf("baseline imported %d of %d contacts", n, len(samples))
			}
			v.settle(2)
			if n, _ := v.puts(); n != 0 {
				t.Fatalf("a pure pull must not write upstream (%d PUTs)", n)
			}

			for _, s := range samples {
				c, err := collab.ParseVCard(string(s.Raw))
				if err != nil {
					t.Fatal(err)
				}
				l := v.live()[c.DisplayName]
				if l.ID == 0 {
					t.Fatalf("%s: local row missing", s.File)
				}
				note := "edited " + strings.TrimSuffix(s.File, ".vcf")
				v.edit(l.ID, func(c *collab.Contact) { c.Note = note })
				v.settle(2)
				it, ok := v.fx.Item(davfixture.KindContacts, abKeyPrefix+s.File)
				if !ok {
					t.Fatalf("%s: remote item vanished", s.File)
				}
				got, err := collab.ParseVCard(string(it.Raw))
				if err != nil || got.Note != note {
					t.Fatalf("%s: note not pushed: %v %q %s", s.File, err, got.Note, v.dumpOutbox())
				}
				if want, have := cardLinesWithout(s.Raw, "NOTE", "REV"), cardLinesWithout(it.Raw, "NOTE", "REV"); want != have {
					t.Fatalf("%s: unrelated bytes changed.\n--- before\n%s\n--- after\n%s", s.File, s.Raw, it.Raw)
				}
			}
			if n, _ := v.puts(); n != len(samples) {
				t.Fatalf("expected one PUT per edit, got %d for %d edits", n, len(samples))
			}

			// 创建：裸资源名 urmail-<hex16>.vcf、If-None-Match: *、独立随机 UID（不是本地 uid / 内容哈希）、vCard 3.0。
			v.fx.ResetRequests()
			id := v.create(collab.Contact{DisplayName: "Brand New", GivenName: "Brand", FamilyName: "New",
				Emails: []collab.Email{{Address: "brand@new.example", Label: "work"}}, Phones: []collab.Phone{{Number: "+1 555 0000"}}})
			v.settle(2)
			key, ok := v.remoteNames()["Brand New"]
			if !ok {
				t.Fatalf("create did not reach upstream: %v", v.remoteNames())
			}
			if !regexp.MustCompile(`^(` + abKeyPrefix + `)?urmail-[0-9a-f]{16}\.vcf$`).MatchString(key) {
				t.Fatalf("resource name %q", key)
			}
			raw := v.remote()[key].Raw
			if !bytes.HasPrefix(raw, []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:")) {
				t.Fatalf("new card shape:\n%s", raw)
			}
			if n, last := v.puts(); n != 1 || last.IfNoneMatch != "*" || last.IfMatch != "" {
				t.Fatalf("create PUTs: %d %+v", n, last)
			}
			if st, why := v.state(); st != "active" {
				t.Fatalf("state %s/%s", st, why)
			}
			// 再编辑新建的联系人（基线 = 读回）：只改一个字段。
			v.edit(id, func(c *collab.Contact) { c.JobTitle = "Chief" })
			v.settle(2)
			if raw2 := v.remote()[key].Raw; !bytes.Contains(raw2, []byte("TITLE:Chief")) || !bytes.Contains(raw2, []byte("brand@new.example")) {
				t.Fatalf("edit of a freshly created contact:\n%s", raw2)
			}

			// 删除（软删，宽限 0 秒）。
			v.del(id)
			v.settle(2)
			if _, still := v.remoteNames()["Brand New"]; still {
				t.Fatal("delete did not reach upstream")
			}

			// 回环收敛。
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

// 多值 / 分组属性：改一个邮箱，别的邮箱 / 电话 / 分组伴随行与 X-ABLabel 不动。
func TestE2ECardMultiValueAndGroupedPropertiesSurvive(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	var grouped davfixture.Sample
	for _, s := range davfixture.MustCorpus("contacts") {
		if s.File == "card-icloud-grouped.vcf" {
			grouped = s
		}
	}
	v.fx.Seed(davfixture.KindContacts, grouped.Item())
	v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: "multi.vcf", Raw: vcardOf("multi", "Multi Valued",
		"EMAIL;TYPE=INTERNET;TYPE=WORK:a@work.example", "EMAIL;TYPE=INTERNET;TYPE=HOME:a@home.example",
		"TEL;TYPE=CELL:+1 555 1", "TEL;TYPE=WORK:+1 555 2", "X-CUSTOM:keep-me")})
	v.runOK()
	l := v.live()["Multi Valued"]
	v.edit(l.ID, func(c *collab.Contact) { c.Emails[1].Address = "a@home2.example" })
	g := v.live()
	var gid int64
	for name, row := range g {
		if name != "Multi Valued" {
			gid = row.ID
		}
	}
	v.edit(gid, func(c *collab.Contact) { c.Emails = nil })
	v.settle(2)
	m := string(v.rawOf("multi.vcf"))
	for _, keep := range []string{"EMAIL;TYPE=INTERNET;TYPE=WORK:a@work.example\r\n", "TEL;TYPE=CELL:+1 555 1\r\n", "TEL;TYPE=WORK:+1 555 2\r\n", "X-CUSTOM:keep-me\r\n", "EMAIL;TYPE=INTERNET;TYPE=HOME:a@home2.example\r\n"} {
		if !strings.Contains(m, keep) {
			t.Fatalf("lost %q:\n%s\n%s", keep, m, v.dumpOutbox())
		}
	}
	gr := string(v.rawOf(grouped.File))
	if strings.Contains(gr, "item1.EMAIL") || strings.Contains(gr, "item1.X-ABLabel") {
		t.Fatalf("removed grouped email (and its X-ABLabel) still present:\n%s", gr)
	}
	for _, keep := range []string{"item2.URL", "item3.ADR", "X-ABUID"} {
		if !strings.Contains(gr, keep) {
			t.Fatalf("grouped property %s lost:\n%s", keep, gr)
		}
	}
}

func TestE2ECardConflictConverges(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: "a.vcf", Raw: vcardOf("uid-a", "Base Name")})
	v.runOK()
	id := v.live()["Base Name"].ID
	v.edit(id, func(c *collab.Contact) { c.DisplayName = "Local Side" })
	v.fx.MutateAsOtherClient("a.vcf", func([]byte) []byte { return vcardOf("uid-a", "Remote Side") })
	v.settle(4)
	live, rs := v.live(), v.remoteNames()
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

func TestE2ECardLostResponseIsIdempotent(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			v := newC2E(t, c2eOpts{})
			v.runOK()
			v.create(collab.Contact{DisplayName: "Lost Response", Emails: []collab.Email{{Address: "lost@example.com"}}})
			rule := v.fx.Fault().Timeout(applied, davfixture.On("PUT"), davfixture.Times(1))
			_ = v.run()
			rule.Remove()
			v.settle(4)
			if n := len(v.remote()); n != 1 {
				t.Fatalf("%d upstream copies: %v", n, v.remoteNames())
			}
			if _, ok := v.remoteNames()["Lost Response"]; !ok {
				t.Fatalf("%v", v.remoteNames())
			}
			if rows := v.locals(); len(rows) != 1 {
				t.Fatalf("local rows: %+v", rows)
			}
			if st, why := v.state(); st != "active" {
				t.Fatalf("%s/%s", st, why)
			}
			if n := v.outboxCount(); n != 0 {
				t.Fatalf("outbox not drained: %d", n)
			}
		})
	}
}

func TestE2ECardPrecondition412Resolves(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: "a.vcf", Raw: vcardOf("uid-a", "Base")})
	v.runOK()
	v.edit(v.live()["Base"].ID, func(c *collab.Contact) { c.DisplayName = "Local Edit" })
	rule := v.fx.Fault().Status(412, davfixture.On("PUT"), davfixture.Times(1))
	v.settle(4)
	rule.Remove()
	if _, ok := v.remoteNames()["Local Edit"]; !ok || len(v.remote()) != 1 {
		t.Fatalf("%v", v.remoteNames())
	}
}

// 联系人分组名片不导入；不可解析 / 不可补丁的名片被隔离，其余同步不受影响；上游字节从不被改写。
func TestE2ECardGroupsAndUnparseableAreIsolated(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	all := davfixture.MustCorpus("contacts")
	for _, s := range all {
		v.fx.Seed(davfixture.KindContacts, s.Item())
	}
	v.runOK()
	if st, why := v.state(); st != "active" {
		t.Fatalf("a bad card must not hold the link out of active: %s/%s", st, why)
	}
	names := v.live()
	for _, s := range all {
		c, err := collab.ParseVCard(string(s.Raw))
		isGroup := s.File == "card-nextcloud-group.vcf" || s.File == "card-nextcloud-kind-group4.vcf"
		if isGroup && err == nil {
			if _, imported := names[c.DisplayName]; imported {
				t.Errorf("group %s must not be imported as a contact", s.File)
			}
		}
	}
	// 映射：分组没有任何映射行；本地无法解析的名片是隔离记录（readonly_item + 稳定码），其余正常映射。
	mapped := map[string]string{} // upstream_path → item_state/lock_reason
	rows, err := v.pool.Query(v.ctx, `SELECT upstream_path, item_state||'/'||lock_reason FROM workspace.dav_source_items WHERE source_id=$1`, v.linkID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k, st string
		if err := rows.Scan(&k, &st); err != nil {
			t.Fatal(err)
		}
		mapped[k] = st
	}
	rows.Close()
	for _, s := range all {
		isGroup := s.File == "card-nextcloud-group.vcf" || s.File == "card-nextcloud-kind-group4.vcf"
		st, has := mapped[abKeyPrefix+s.File]
		switch {
		case isGroup && has:
			t.Errorf("group %s must have no mapping row (%s)", s.File, st)
		case !isGroup && !s.Parseable && !strings.HasPrefix(st, "readonly_item/"):
			t.Errorf("unparseable %s must be quarantined, got %q", s.File, st)
		case !isGroup && s.Parseable && !has:
			t.Errorf("parseable %s has no mapping", s.File)
		}
	}
	// 本地没有任何分组成员关系被凭空创建。
	var groups int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM public.mailbox_contact_groups WHERE mailbox_id=1`).Scan(&groups); err != nil || groups != 0 {
		t.Fatalf("groups = %d %v", groups, err)
	}
	// 本地改动一个可导入联系人后，被隔离的名片字节仍然不变。
	ok := contactSamples(t, 1)[0]
	oc, _ := collab.ParseVCard(string(ok.Raw))
	v.edit(v.live()[oc.DisplayName].ID, func(c *collab.Contact) { c.Note = "touch" })
	v.settle(3)
	for _, s := range all {
		if s.File == ok.File {
			continue
		}
		it, found := v.fx.Item(davfixture.KindContacts, abKeyPrefix+s.File)
		if !found || !bytes.Equal(it.Raw, s.Raw) {
			t.Errorf("%s: upstream bytes changed or vanished", s.File)
		}
	}
	if n := v.outboxCount(); n != 0 {
		t.Fatalf("outbox not drained: %d %s", n, v.dumpOutbox())
	}
}

// 列表丢条目 / 游标重置：绝不据此删除本地联系人。
func TestE2ECardDroppedListingDoesNotDeleteLocalRows(t *testing.T) {
	v := newC2E(t, c2eOpts{}, davfixture.WithCursor(davfixture.None))
	for i := range 6 {
		v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: fmt.Sprintf("c%d.vcf", i), Raw: vcardOf(fmt.Sprintf("u%d", i), fmt.Sprintf("Contact %d", i))})
	}
	v.runOK()
	if n := len(v.live()); n != 6 {
		t.Fatalf("baseline %d", n)
	}
	rule := v.fx.Fault().DropItems(3, davfixture.On("REPORT"), davfixture.On("PROPFIND"))
	v.settle(3)
	rule.Remove()
	if n := len(v.live()); n != 6 {
		t.Fatalf("a listing gap deleted local contacts: %d live", n)
	}
	if n := len(v.remote()); n != 6 {
		t.Fatalf("upstream changed: %d", n)
	}
}

// 开关 URMAIL_SYNC_CONTACTS_WRITABLE 默认关：不能把通讯录链路升级为可写；关闭时通讯录仍可只拉，本地改动不上推。
func TestE2ECardSwitchOffIsPullOnly(t *testing.T) {
	v := newC2E(t, c2eOpts{contactsOff: true}, davfixture.WithCursor(davfixture.CTag))
	err := v.eng.EnableWritable(v.ctx, v.owner, v.linkID, engine.EnableParams{Direction: "both", Consent: "v1:sha256:test"})
	if err == nil {
		t.Fatal("EnableWritable must be refused while the contacts switch is off")
	}
	var ae *engine.AuthError
	if !errors.As(err, &ae) || ae.Reason != "CONTACTS_DISABLED" {
		t.Fatalf("want CONTACTS_DISABLED, got %v", err)
	}
	var direction string
	if err := v.pool.QueryRow(v.ctx, `SELECT direction FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&direction); err != nil || direction != "pull" {
		t.Fatalf("link direction = %q %v", direction, err)
	}
	// 只读链路：拉取照常，本地新建 / 编辑不上推。
	v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: "a.vcf", Raw: vcardOf("uid-a", "Pulled")})
	v.settle(2)
	v.fx.ResetRequests()
	// 只读来源的集合对成员写入是只读的（数据库层拒绝，与升级前一致）。
	if err := v.tryCreate(collab.Contact{DisplayName: "Local Only", Emails: []collab.Email{{Address: "lo@example.com"}}}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("local create on a pull-only mirror: %v", err)
	}
	v.settle(2)
	if n, _ := v.puts(); n != 0 {
		t.Fatalf("switch off, yet %d PUTs", n)
	}
	for _, r := range v.fx.Requests() {
		if r.Method == http.MethodDelete {
			t.Fatal("switch off, yet a DELETE reached upstream")
		}
	}
	if _, ok := v.remoteNames()["Local Only"]; ok {
		t.Fatal("local contact leaked upstream")
	}
}

// 已可写的通讯录链路在开关被关掉后：下一轮即挂起（CONTACTS_DISABLED），不再写；未同步的本地编辑按引擎设计存入冲突区而不丢失；
// 重新打开后自动恢复，且不会把挂起期间的编辑悄悄推上去（用户从冲突区自行处理）。
func TestE2ECardSwitchTurnedOffSuspendsWrites(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	v.fx.Seed(davfixture.KindContacts, davfixture.Item{Key: "a.vcf", Raw: vcardOf("uid-a", "Base")})
	v.runOK()
	v.contacts.Store(false)
	v.fx.ResetRequests()
	v.edit(v.live()["Base"].ID, func(c *collab.Contact) { c.Note = "must not leave" })
	v.settle(2)
	if st, why := v.state(); st != "suspended" || why != "CONTACTS_DISABLED" {
		t.Fatalf("state %s/%s", st, why)
	}
	if n, _ := v.puts(); n != 0 {
		t.Fatalf("%d PUTs while suspended", n)
	}
	if raw := v.rawOf("a.vcf"); bytes.Contains(raw, []byte("must not leave")) {
		t.Fatal("edit leaked")
	}
	var saved int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.sync_conflicts WHERE source_id=$1`, v.linkID).Scan(&saved); err != nil || saved != 1 {
		t.Fatalf("the unsynced local edit must be preserved in the conflict area: %d %v", saved, err)
	}
	v.contacts.Store(true)
	if err := v.eng.Resume(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	v.settle(2)
	if st, why := v.state(); st != "active" {
		t.Fatalf("state after resume %s/%s", st, why)
	}
}

// 写回不触发任何通知 / 确认令牌：通讯录没有调度。
func TestE2ECardWritebackHasNoNotificationOrConfirm(t *testing.T) {
	v := newC2E(t, c2eOpts{})
	v.runOK()
	v.create(collab.Contact{DisplayName: "Quiet", Emails: []collab.Email{{Address: "q@example.com"}}})
	v.settle(2)
	if _, ok := v.remoteNames()["Quiet"]; !ok {
		t.Fatalf("not written: %v", v.remoteNames())
	}
	var confirms int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM workspace.sync_confirmations WHERE source_id=$1`, v.linkID).Scan(&confirms); err != nil || confirms != 0 {
		t.Fatalf("confirmation tokens = %d %v", confirms, err)
	}
	for _, r := range v.fx.Requests() {
		if r.ScheduleReply != "" {
			t.Fatalf("scheduling header on a contacts write: %+v", r)
		}
	}
	if log := v.fx.ITIPLog(); len(log) != 0 {
		t.Fatalf("iTIP messages: %d", len(log))
	}
}
