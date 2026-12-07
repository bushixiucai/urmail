package loadbench

import (
	"context"
	"fmt"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
)

// Scale controls how much seed data a fixture carries. The numbers are part
// of the documented reference environment in CORE004_BUDGETS.md.
type Scale struct {
	Contacts        int
	RecurringEvents int
	Notifications   int
}

// DefaultScale is the reference data volume.
func DefaultScale() Scale {
	return Scale{Contacts: 500, RecurringEvents: 50, Notifications: 2000}
}

// SmokeScale is the tiny data volume for -short runs.
func SmokeScale() Scale {
	return Scale{Contacts: 20, RecurringEvents: 5, Notifications: 200}
}

// Fixture holds the seeded identifiers the scenario operations need.
type Fixture struct {
	BrandID     int64
	TenantID    int64
	DomainID    int64
	MailboxID   int64
	Addressbook int64
	CalendarID  int64
}

// Seed populates a disposable fixture using the platform role. It uses raw
// INSERTs (not application paths) so the measured operations stay isolated.
func Seed(ctx context.Context, pool *db.Pool, scale Scale) (*Fixture, error) {
	f := &Fixture{}
	q := pool.Pool
	err := q.QueryRow(ctx, `INSERT INTO brands(slug,name) VALUES('loadbench','LoadBench') RETURNING id`).Scan(&f.BrandID)
	if err != nil {
		return nil, fmt.Errorf("seed brand: %w", err)
	}
	err = q.QueryRow(ctx, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'LB','loadbench-lb','active') RETURNING id`, f.BrandID).Scan(&f.TenantID)
	if err != nil {
		return nil, fmt.Errorf("seed tenant: %w", err)
	}
	err = q.QueryRow(ctx, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'loadbench.test','active','tok',now()) RETURNING id`, f.TenantID).Scan(&f.DomainID)
	if err != nil {
		return nil, fmt.Errorf("seed domain: %w", err)
	}
	err = q.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status,send_enabled) VALUES($1,$2,'ops','ops@loadbench.test','x','active',true) RETURNING id`, f.TenantID, f.DomainID).Scan(&f.MailboxID)
	if err != nil {
		return nil, fmt.Errorf("seed mailbox: %w", err)
	}
	err = q.QueryRow(ctx, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'Contacts') RETURNING id`, f.TenantID, f.MailboxID).Scan(&f.Addressbook)
	if err != nil {
		return nil, fmt.Errorf("seed addressbook: %w", err)
	}
	if _, err = q.Exec(ctx, `INSERT INTO mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name,emails)
		SELECT $1,$2,$3,'Seed Contact '||g, ('[{"value":"c'||g||'@loadbench.test","type":"HOME"}]')::jsonb
		FROM generate_series(1,$4) g`, f.TenantID, f.MailboxID, f.Addressbook, scale.Contacts); err != nil {
		return nil, fmt.Errorf("seed contacts: %w", err)
	}
	err = q.QueryRow(ctx, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name,timezone) VALUES($1,$2,'Bench','Asia/Shanghai') RETURNING id`, f.TenantID, f.MailboxID).Scan(&f.CalendarID)
	if err != nil {
		return nil, fmt.Errorf("seed calendar: %w", err)
	}
	// Weekly recurring events inside the expansion window.
	if _, err = q.Exec(ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,timezone,rrule,status)
		SELECT $1,$2,$3,'loadbench-'||g||'@loadbench.test','Recurring '||g,
			now()+make_interval(days=>g%7, hours=>g%10), now()+make_interval(days=>g%7, hours=>g%10)+interval '1 hour',
			'Asia/Shanghai','FREQ=WEEKLY;COUNT=10','confirmed'
		FROM generate_series(1,$4) g`, f.TenantID, f.MailboxID, f.CalendarID, scale.RecurringEvents); err != nil {
		return nil, fmt.Errorf("seed events: %w", err)
	}
	if _, err = q.Exec(ctx, `INSERT INTO notification_outbox(tenant_id,kind,message_key,params,dedupe_key,channel,state,recipient,recipient_verified)
		SELECT $1,'bench','notification.bench','{}'::jsonb,'loadbench:'||g,'email','pending','ops@loadbench.test',true
		FROM generate_series(1,$2) g`, f.TenantID, scale.Notifications); err != nil {
		return nil, fmt.Errorf("seed notifications: %w", err)
	}
	return f, nil
}

// queries builds a store handle over the pool for scenario operations.
func queries(pool *db.Pool) *store.Queries { return db.Queries(pool.Pool) }
