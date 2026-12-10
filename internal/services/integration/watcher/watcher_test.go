package watcher

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type arrivalMailbox struct {
	webmail.Client
	validity, latest uint32
}

func (m *arrivalMailbox) ListMessages(_ context.Context, _ string, opts webmail.ListOpts) (webmail.ListResult, error) {
	res := webmail.ListResult{UIDValidity: m.validity}
	if opts.ArrivalsAfterUID == nil {
		if m.latest != 0 {
			res.Messages = []webmail.MessageSummary{{UID: m.latest}}
		}
		return res, nil
	}
	for uid := *opts.ArrivalsAfterUID + 1; uid <= m.latest && len(res.Messages) < opts.Limit; uid++ {
		res.Messages = append(res.Messages, webmail.MessageSummary{UID: uid, Subject: "inbound"})
	}
	return res, nil
}

func TestInboundWatermarkAndEventsPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 217)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	w := Watcher{PlatformPool: pool}
	client := arrivalMailbox{validity: 10}
	mb := watchedMailbox{TenantID: 1, MailboxID: 3, CoreOnly: true}
	check := func() {
		t.Helper()
		if err := w.collectArrivals(ctx, mb, &client); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := owner.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check()
	client.latest = 120
	exec(`ALTER TABLE integration.outbox_events ADD CONSTRAINT test_fault CHECK (payload->>'uid' <> '7')`)
	if err := w.collectArrivals(ctx, mb, &client); err == nil {
		t.Fatal("partially failed batch accepted")
	}
	assertState := func(uid uint32, count int) {
		t.Helper()
		var got uint32
		var n int
		err := pool.QueryRow(ctx, `SELECT last_uid,(SELECT count(*) FROM integration.outbox_events WHERE event_type='workspace.notification.mail_received')
			FROM mailbox.inbound_watermarks WHERE tenant_id=1 AND mailbox_id=3`).Scan(&got, &n)
		if err != nil || got != uid || n != count {
			t.Fatalf("cursor=%d events=%d, want %d/%d: %v", got, n, uid, count, err)
		}
	}
	assertState(0, 0)
	exec("ALTER TABLE integration.outbox_events DROP CONSTRAINT test_fault")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := w.collectArrivals(ctx, mb, &client); err != nil {
				t.Errorf("concurrent poll: %v", err)
			}
		})
	}
	wg.Wait()
	check()
	assertState(120, 120)
	client.validity = 11
	client.latest = 2
	check()
	assertState(2, 120)
	client.latest = 3
	check()
	assertState(3, 121)
	var distinct int
	err = pool.QueryRow(ctx, `SELECT count(DISTINCT (payload->>'uid_validity',payload->>'uid')) FROM integration.outbox_events
		WHERE event_type='workspace.notification.mail_received' AND NOT(payload ? 'body')`).Scan(&distinct)
	if err != nil || distinct != 121 {
		t.Fatalf("durable new mail identities=%d err=%v", distinct, err)
	}
	exec(`UPDATE mailbox.inbound_watermarks SET uid_validity=0,last_uid=2`)
	mb.CoreOnly = false
	check()
	check()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integration.outbox_events WHERE event_type='message.received.v1' AND payload->>'uid'='3'`).Scan(&distinct); err != nil || distinct != 1 {
		t.Fatalf("legacy cursor and subscriber stream: %d %v", distinct, err)
	}
}
