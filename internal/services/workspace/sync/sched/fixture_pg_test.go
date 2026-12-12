package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// env 是 sched 包的 PG 夹具：一个租户、两个邮箱、一条可写日历链路。
type env struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool
	app      *db.Pool
	tenant   int64
	box      int64
	other    int64
	addr     string
	cal      int64
	otherCal int64
	link     int64
	svc      *Service
	sess     Session
	sender   *recSender
}

// recSender 记录 client 模式下实际发出的 iMIP。
type recSender struct {
	mu   sync.Mutex
	sent []Message
	err  error
}

func (r *recSender) Send(_ context.Context, _ synctypes.Owner, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.sent = append(r.sent, m)
	return nil
}

func (r *recSender) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}

func newEnv(t *testing.T, upstream string) *env {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	e := &env{t: t, ctx: context.Background(), platform: platform, app: app, addr: "owner@sync.test", sender: &recSender{}}
	var brand, domain int64
	e.scan(&brand, `INSERT INTO brands(slug,name) VALUES('sync','Sync') RETURNING id`)
	e.scan(&e.tenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Sync','sync','active') RETURNING id`, brand)
	e.scan(&domain, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'sync.test','active','proof',now()) RETURNING id`, e.tenant)
	e.scan(&e.box, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'owner',$3,'x','active') RETURNING id`, e.tenant, domain, e.addr)
	e.scan(&e.other, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'other','other@sync.test','x','active') RETURNING id`, e.tenant, domain)
	e.scan(&e.cal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'A cal') RETURNING id`, e.tenant, e.box)
	e.scan(&e.otherCal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'B cal') RETURNING id`, e.tenant, e.other)
	e.link = e.newLink(e.cal, upstream, nil)
	e.sess = Session{TenantID: e.tenant, MailboxID: e.box, Address: e.addr, TokenHash: "session-one"}
	e.svc = &Service{Pool: platform, Salt: []byte("sched-test-salt"), Sender: e.sender}
	return e
}

func (e *env) newLink(cal int64, upstream string, self []string) int64 {
	return e.newLinkFor(e.box, cal, upstream, self)
}

func (e *env) newLinkFor(box, cal int64, upstream string, self []string) int64 {
	e.t.Helper()
	caps, _ := json.Marshal(map[string]any{"scheduling": map[string]any{"upstream": upstream, "self_addresses": self}})
	var id int64
	e.scan(&id, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state,capabilities)
		VALUES($1,$2,'calendar','link',$3,'enc',$4,'both','active',$5::jsonb) RETURNING id`,
		e.tenant, box, fmt.Sprintf("https://dav.example/%d/%s", cal, upstream), cal, string(caps))
	return id
}

func (e *env) scan(dest any, sql string, args ...any) {
	e.t.Helper()
	if err := e.platform.QueryRow(e.ctx, sql, args...).Scan(dest); err != nil {
		e.t.Fatalf("%s: %v", firstLine(sql), err)
	}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.platform.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", firstLine(sql), err)
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	e.scan(&n, sql, args...)
	return n
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 90 {
		s = s[:90]
	}
	return s
}

// seed 以引擎写者身份插入事件（绕过调度守卫），返回事件 ID。attendees 为已存储的 JSON（["a@x"] 或对象数组）。
func (e *env) seed(uid, organizer, attendeesJSON, rrule string) int64 {
	e.t.Helper()
	tx, err := e.platform.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	if _, err = tx.Exec(e.ctx, `SELECT set_config('urmail.dav_source_id',$1,true)`, fmt.Sprint(e.link)); err != nil {
		e.t.Fatal(err)
	}
	var id int64
	err = tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees,rrule)
		VALUES($1,$2,$3,$4,'S',$5,$6,$7,$8::jsonb,$9) RETURNING id`,
		e.tenant, e.box, e.cal, uid, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC), time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC),
		organizer, attendeesJSON, rrule).Scan(&id)
	if err != nil {
		e.t.Fatal(err)
	}
	if err = tx.Commit(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) version(id int64) int64 {
	return int64(e.count(`SELECT version FROM mailbox_events WHERE id = $1`, id))
}

// eventOfRow 读出事件的当前领域形态。
func (e *env) eventOfRow(id int64) collab.Event {
	e.t.Helper()
	tx, err := e.platform.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	row, err := db.Queries(tx).PlatformGetEventAny(platformScope(e.ctx), store.PlatformGetEventAnyParams{TenantID: e.tenant, MailboxID: e.box, ID: id})
	if err != nil {
		e.t.Fatal(err)
	}
	ev, err := rowEvent(&row)
	if err != nil {
		e.t.Fatal(err)
	}
	return ev
}

// skipDwell 让所有未消费令牌立即越过最短停留（真实时钟下省去 1 秒等待）。
func (e *env) skipDwell() {
	e.exec(`UPDATE workspace.sync_confirmations SET earliest_consume_at = now() - interval '1 second' WHERE consumed_at IS NULL`)
}

// fullAck 按预览要求给出全部显式确认（重输人数取预览的去重收件人数）。
func fullAck(pr *PreviewResult) Ack {
	a := Ack{TypedCount: pr.TotalRecipients, ReauthOK: true}
	if len(pr.Plans) > 0 {
		a.Flags = append(a.Flags, pr.Plans[0].RequiredAck...)
	}
	return a
}

// previewAndApply 走完整的预览 → 落地流程。
func (e *env) previewAndApply(specs []ItemSpec) (*PreviewResult, *ApplyResult, error) {
	e.t.Helper()
	pr, err := e.svc.Preview(e.ctx, e.sess, specs)
	if err != nil {
		return nil, nil, err
	}
	token, ack := "", Ack{}
	if pr.Confirm != nil {
		token, ack = pr.Confirm.Token, fullAck(pr)
		e.skipDwell()
	}
	res, err := e.svc.Apply(e.ctx, e.sess, token, ack, specs, RecordExtra{})
	return pr, res, err
}

func code(err error) string {
	if err == nil {
		return ""
	}
	se := &Error{}
	if errors.As(err, &se) {
		return se.Code
	}
	return "NOT_A_SCHED_ERROR: " + err.Error()
}

func ev(summary string, attendees ...string) *collab.Event {
	return &collab.Event{
		Summary:   summary,
		StartsAt:  time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC),
		EndsAt:    time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC),
		Attendees: attendees,
	}
}

var _ = pgx.ErrNoRows
