package caldav

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const (
	schedOrgICS = `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:sg-new@urmail
DTSTART:20270601T090000Z
DTEND:20270601T100000Z
SUMMARY:Sched
ATTENDEE:mailto:mallory@ext.test
END:VEVENT
END:VCALENDAR`
	schedPersonalICS = `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:sg-solo@urmail
DTSTART:20270601T110000Z
DTEND:20270601T120000Z
SUMMARY:Solo
END:VEVENT
END:VCALENDAR`
)

// CalDAV 无法取得确认令牌（令牌绑定邮箱会话）：触达他人的写入在可写链路覆盖的日历上只会被数据库守卫拒绝，
// 以 403 + <urmail:sync-confirm-required/> / <urmail:sync-item-locked/> 表达；个人事件不受影响。
func TestCalDAVSchedulingGuard(t *testing.T) {
	// 守卫拒绝会让事务中止，因此这里用真实连接池（已提交的数据），而不是 newPGFixture 的长事务。
	platform, _ := testdb.OpenMigrated(t)
	ctx := context.Background()
	var brand, tenant, domain, mailbox int64
	for _, q := range []struct {
		dest *int64
		sql  string
		args []any
	}{
		{&brand, `INSERT INTO brands(slug,name) VALUES('cg','CG') RETURNING id`, nil},
		{&tenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'CG','cg','active') RETURNING id`, []any{&brand}},
		{&domain, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'cal.test','active','tok',now()) RETURNING id`, []any{&tenant}},
		{&mailbox, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'a','a@cal.test','x','active') RETURNING id`, []any{&tenant, &domain}},
	} {
		args := make([]any, len(q.args))
		for i, a := range q.args {
			args[i] = *(a.(*int64))
		}
		if err := platform.QueryRow(ctx, q.sql, args...).Scan(q.dest); err != nil {
			t.Fatal(err)
		}
	}
	f := &pgFixture{tenant: tenant, mailboxA: mailbox, server: NewServer(store.New(platform)), sessionA: &Session{TenantID: tenant, MailboxID: mailbox}}
	// 先建默认日历，再让一条可写链路覆盖它。
	if w := dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/p0.ics", singleICS, nil); w.Code != http.StatusCreated {
		t.Fatal(w.Code, w.Body.String())
	}
	var cal, link int64
	if err := platform.QueryRow(ctx, `SELECT id FROM mailbox_calendars WHERE mailbox_id=$1`, f.mailboxA).Scan(&cal); err != nil {
		t.Fatal(err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state,capabilities)
		VALUES($1,$2,'calendar','l','https://dav.example/c','enc',$3,'both','active','{}'::jsonb) RETURNING id`, f.tenant, f.mailboxA, cal).Scan(&link); err != nil {
		t.Fatal(err)
	}

	// 新建带他人的事件：需要确认令牌。
	w := dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/sg-new@urmail.ics", schedOrgICS, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "<urmail:sync-confirm-required/>") || !strings.Contains(w.Body.String(), `xmlns:urmail="urn:urmail:sync"`) {
		t.Fatalf("attendee create = %d %s", w.Code, w.Body.String())
	}
	var n int
	if err := platform.QueryRow(ctx, `SELECT count(*) FROM mailbox_events WHERE uid='sg-new@urmail'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the rejected write left %d rows (%v)", n, err)
	}
	// 个人事件照常写入。
	if w = dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/sg-solo@urmail.ics", schedPersonalICS, nil); w.Code != http.StatusCreated {
		t.Fatalf("personal create = %d %s", w.Code, w.Body.String())
	}

	seed := func(uid, organizer, attendees string) {
		t.Helper()
		tx, err := platform.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `SELECT set_config('urmail.dav_source_id',$1,true)`, fmt.Sprint(link)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,$4,'S','2027-06-02T09:00:00Z','2027-06-02T10:00:00Z',$5,$6::jsonb)`, f.tenant, f.mailboxA, cal, uid, organizer, attendees); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// 本人组织、已有参会人：改内容 / 删除都需要令牌。
	seed("sg-org@urmail", "a@cal.test", `["bob@ext.test"]`)
	edit := strings.Replace(schedOrgICS, "UID:sg-new@urmail", "UID:sg-org@urmail", 1)
	edit = strings.Replace(edit, "SUMMARY:Sched", "SUMMARY:Edited", 1)
	edit = strings.Replace(edit, "mailto:mallory@ext.test", "mailto:bob@ext.test", 1)
	if w = dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/sg-org@urmail.ics", edit, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "<urmail:sync-confirm-required/>") {
		t.Fatalf("organizer edit = %d %s", w.Code, w.Body.String())
	}
	if w = dav(t, f, f.sessionA, http.MethodDelete, "/caldav/calendar/sg-org@urmail.ics", "", nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "<urmail:sync-confirm-required/>") {
		t.Fatalf("organizer delete = %d %s", w.Code, w.Body.String())
	}
	// 他人组织、本人是参会人：内容只读（sync-item-locked）。
	seed("sg-att@urmail", "boss@ext.test", `["a@cal.test","carol@ext.test"]`)
	att := strings.Replace(edit, "UID:sg-org@urmail", "UID:sg-att@urmail", 1)
	if w = dav(t, f, f.sessionA, http.MethodPut, "/caldav/calendar/sg-att@urmail.ics", att, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "<urmail:sync-item-locked/>") {
		t.Fatalf("attendee edit = %d %s", w.Code, w.Body.String())
	}
}
