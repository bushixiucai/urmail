package batchgate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func testPool(t *testing.T) (*db.Pool, context.Context) {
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
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(`INSERT INTO brands(slug,name) VALUES ('fixture','Fixture');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
		INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'fixture.example','delegated','active','t',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@fixture.example','x')`)
	must(`INSERT INTO public.mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES(1,1,'Contacts'),(1,1,'Other')`)
	return pool, ctx
}

func bookID(t *testing.T, pool *db.Pool, ctx context.Context, name string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(ctx, `SELECT id FROM public.mailbox_addressbooks WHERE mailbox_id=1 AND name=$1`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedLink(t *testing.T, pool *db.Pool, ctx context.Context, bookID int64, direction string) int64 {
	t.Helper()
	var id int64
	ep := fmt.Sprintf("https://127.0.0.1/dav/%s-%d/", direction, time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,writable_consent,writable_enabled_at)
		VALUES(1,1,'contacts','Fixture',$3,'sealed',$1,$2,'v1:sha256:test',now()) RETURNING id`, bookID, direction, ep).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedContact(t *testing.T, pool *db.Pool, ctx context.Context, bookID int64) int64 {
	t.Helper()
	tx, err := pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO public.mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name,emails,phones)
		VALUES(1,1,$1,'N','[]','[]') RETURNING id`, bookID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id
}

func forceOutbox(t *testing.T, pool *db.Pool, ctx context.Context, linkID, localID int64, hint string) {
	t.Helper()
	tx, err := pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET op_hint=$3, status='pending', hold_reason=''
		WHERE source_id=$1 AND local_id=$2`, linkID, localID, hint)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version)
			VALUES(1,1,$1,'contacts',$2,$3,1)`, linkID, localID, hint); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCoveringOnlyWritableContactsLinks(t *testing.T) {
	pool, ctx := testPool(t)
	book := bookID(t, pool, ctx, "Contacts")
	other := bookID(t, pool, ctx, "Other")
	if _, ok, err := Covering(ctx, pool, 1, 1, book); err != nil || ok {
		t.Fatalf("no link yet: %v %v", ok, err)
	}
	id := seedLink(t, pool, ctx, book, "pull")
	if _, ok, err := Covering(ctx, pool, 1, 1, book); err != nil || ok {
		t.Fatalf("pull-only is not covered: %v %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workspace.dav_sources SET direction='both', writable_consent='v1:sha256:test', writable_enabled_at=now() WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	cov, ok, err := Covering(ctx, pool, 1, 1, book)
	if err != nil || !ok || cov.LinkID != id || cov.Name == "" {
		t.Fatalf("%+v %v %v", cov, ok, err)
	}
	if _, ok, err := Covering(ctx, pool, 1, 1, other); err != nil || ok {
		t.Fatalf("other book: %v %v", ok, err)
	}
}

func TestEvaluateConfirmAndHold(t *testing.T) {
	pool, ctx := testPool(t)
	book := bookID(t, pool, ctx, "Contacts")
	if _, err := Evaluate(ctx, pool, 1, 1, book, 10, false); err != nil {
		t.Fatalf("uncovered must pass: %v", err)
	}
	link := seedLink(t, pool, ctx, book, "both")
	d, err := Evaluate(ctx, pool, 1, 1, book, 10, false)
	if !errors.Is(err, ErrConfirmRequired) || !d.RequireConfirm || d.LinkID != link {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := Evaluate(ctx, pool, 1, 1, book, HardCap+1, true); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("hard cap: %v", err)
	}
	d, err = Evaluate(ctx, pool, 1, 1, book, 10, true)
	if err != nil || d.HoldAfter {
		t.Fatalf("small confirmed batch: %+v %v", d, err)
	}
	tx, err := pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < ReviewThreshold-5; i++ {
		if _, err := tx.Exec(ctx, `INSERT INTO public.mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name,emails,phones)
			VALUES(1,1,$1,$2,'[]','[]')`, book, fmt.Sprintf("N%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	d, err = Evaluate(ctx, pool, 1, 1, book, 10, true)
	if err != nil || !d.HoldAfter || d.Recent < ReviewThreshold-5 {
		t.Fatalf("amplification must hold: %+v %v", d, err)
	}
}

func TestHoldDeletesAndReleasePaths(t *testing.T) {
	pool, ctx := testPool(t)
	book := bookID(t, pool, ctx, "Contacts")
	link := seedLink(t, pool, ctx, book, "both")
	ids := make([]int64, 0, 3)
	for range 3 {
		cid := seedContact(t, pool, ctx, book)
		ids = append(ids, cid)
		forceOutbox(t, pool, ctx, link, cid, "delete")
	}
	n, err := HoldDeletes(ctx, pool, 1, 1, link, ids)
	if err != nil || n != 3 {
		t.Fatalf("held %d %v", n, err)
	}
	var outboxID int64
	tx, err := pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM workspace.sync_outbox WHERE source_id=$1 AND local_id=$2`, link, ids[0]).Scan(&outboxID); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if err := Confirm(ctx, pool, 1, 1, outboxID); err != nil {
		t.Fatal(err)
	}
	var st, hr string
	tx, err = pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT status,hold_reason FROM workspace.sync_outbox WHERE id=$1`, outboxID).Scan(&st, &hr); err != nil || st != "pending" || hr != "" {
		t.Fatalf("%s/%s %v", st, hr, err)
	}
	_ = tx.Rollback(ctx)
	tx, err = pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	var oid2 int64
	if err := tx.QueryRow(ctx, `SELECT id FROM workspace.sync_outbox WHERE source_id=$1 AND local_id=$2`, link, ids[1]).Scan(&oid2); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if err := KeepUpstream(ctx, pool, 1, 1, oid2); err != nil {
		t.Fatal(err)
	}
	tx, err = pool.MailboxTx(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	var left int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.sync_outbox WHERE id=$1`, oid2).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left=%d %v", left, err)
	}
	_ = tx.Rollback(ctx)
	if APICode(ErrConfirmRequired) != synctypes.CodeSyncConfirmRequired || APICode(ErrTooLarge) != synctypes.CodeSyncBatchTooLarge {
		t.Fatal("APICode")
	}
}

func TestHoldAllPendingByWindow(t *testing.T) {
	pool, ctx := testPool(t)
	book := bookID(t, pool, ctx, "Contacts")
	link := seedLink(t, pool, ctx, book, "both")
	since := time.Now().UTC().Add(-time.Second)
	cid := seedContact(t, pool, ctx, book)
	forceOutbox(t, pool, ctx, link, cid, "upsert")
	n, err := HoldAllPending(ctx, pool, 1, 1, link, since)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
