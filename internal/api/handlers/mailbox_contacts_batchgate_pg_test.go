package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// batchGateFixture seeds real mailboxes, address books and writable CardDAV
// links, so the contacts batch gate runs against the same capture triggers
// that create the outbox rows in production.
type batchGateFixture struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool      // the handler's own pool (platform role)
	pool     *pgxpool.Pool // platform role connections
	admin    *pgxpool.Pool // cluster superuser: ages rows and installs test triggers
	domainID int64
	seq      int64
}

func newBatchGateFixture(t *testing.T) *batchGateFixture {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	ctx := context.Background()
	f := &batchGateFixture{t: t, ctx: ctx, platform: platform, pool: platform.Pool}
	// A superuser connection to the same fixture database: the fixture DSN's
	// role created the database, and only it may install test triggers or
	// rewrite outbox timestamps.
	var dbName string
	if err := f.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	dsn, err := url.Parse(testdb.RequireDatabaseURL(t))
	if err != nil {
		t.Fatalf("fixture DSN: %v", err)
	}
	dsn.Path = "/" + dbName
	admin, err := pgxpool.New(ctx, dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	f.admin = admin
	if _, err := platform.Pool.Exec(ctx, `
		INSERT INTO public.brands (slug, name) VALUES ('bg-test', 'BGTest') ON CONFLICT DO NOTHING;
		INSERT INTO public.tenants (id, brand_id, name, slug, status)
		OVERRIDING SYSTEM VALUE
		SELECT 1, id, 'BGTest', 'bg-test', 'active' FROM public.brands WHERE slug = 'bg-test'
		ON CONFLICT (id) DO UPDATE SET status = 'active';
		INSERT INTO public.domains (tenant_id, fqdn, mode, status, verification_token, verified_at)
		VALUES (1, 'bg-test.example', 'delegated', 'active', 'x', now()) ON CONFLICT DO NOTHING;`); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx,
		`SELECT id FROM public.domains WHERE tenant_id = 1 AND fqdn = 'bg-test.example'`).Scan(&f.domainID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *batchGateFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatalf("count: %v", err)
	}
	return n
}

// seedMailbox creates a mailbox. Every scenario uses its own mailbox so the
// batch gate's 10-minute write window is independent of the other scenarios.
func (f *batchGateFixture) seedMailbox() int64 {
	f.t.Helper()
	f.seq++
	var id int64
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO public.mailboxes (tenant_id, domain_id, local_part, address, password_hash)
		VALUES (1, $1, $2, $3, 'x') RETURNING id`, f.domainID,
		fmt.Sprintf("m%d", f.seq), fmt.Sprintf("m%d@bg-test.example", f.seq)).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *batchGateFixture) seedBook(mailboxID int64, name string) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.ctx,
		`INSERT INTO public.mailbox_addressbooks (tenant_id, mailbox_id, name) VALUES (1, $1, $2) RETURNING id`,
		mailboxID, name).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// linkWritable covers an address book with a writable CardDAV link.
func (f *batchGateFixture) linkWritable(mailboxID, bookID int64, name string) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO workspace.dav_sources
		(tenant_id, mailbox_id, kind, name, endpoint, credentials, collection_id, direction, sync_state, writable_consent, writable_enabled_at)
		VALUES (1, $1, 'contacts', $2, 'https://dav.example/books/work/', 'x', $3, 'both', 'active', 'v1:ok', now()) RETURNING id`,
		mailboxID, name, bookID).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// seedContacts inserts n contacts and returns their ids. On a covered book the
// capture trigger gives each of them a pending "upsert" outbox row.
func (f *batchGateFixture) seedContacts(mailboxID, bookID int64, n int, tag string) []int64 {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `INSERT INTO public.mailbox_contacts
		(tenant_id, mailbox_id, addressbook_id, display_name, emails, phones)
		SELECT 1, $1, $2, 'Bulk ' || $3::text || '-' || g, '[]'::jsonb, '[]'::jsonb
		FROM generate_series(1, $4::int) g RETURNING id`, mailboxID, bookID, tag, n)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != n {
		f.t.Fatalf("seeded %d contacts, want %d", len(ids), n)
	}
	return ids
}

// ageOutbox moves every outbox row of the link outside the batch gate's
// 10-minute window, so a scenario starts from an empty window.
func (f *batchGateFixture) ageOutbox(linkID int64) {
	f.t.Helper()
	if _, err := f.admin.Exec(f.ctx,
		`UPDATE workspace.sync_outbox SET last_enqueued_at = now() - interval '1 hour' WHERE source_id = $1`, linkID); err != nil {
		f.t.Fatalf("age outbox: %v", err)
	}
}

// router builds the mailbox-scoped handler stack for one mailbox.
func (f *batchGateFixture) router(mailboxID int64) *gin.Engine {
	f.t.Helper()
	gin.SetMode(gin.TestMode)
	q := db.Queries(f.pool)
	h := MailboxContactsHandler{Service: appcollab.Service{Q: q}, GroupStore: q, Groups: q, Pool: f.platform}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID: 1, MailboxID: mailboxID, Address: fmt.Sprintf("m%d@bg-test.example", mailboxID),
		})
		c.Next()
	})
	r.POST("/contacts/bulk", h.BulkContacts)
	r.POST("/contacts/merge", h.MergeContacts)
	r.POST("/contacts/import.csv", h.ImportContactsCSV)
	return r
}

func (f *batchGateFixture) post(router *gin.Engine, path, contentType string, body []byte, confirm bool) (*httptest.ResponseRecorder, map[string]any) {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.ctx, http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if confirm {
		req.Header.Set("X-UrMail-Batch-Confirm", "1")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var decoded map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &decoded) // error bodies are JSON too; non-JSON is checked by the caller
	return w, decoded
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// outboxByState returns "op_hint/status/hold_reason" -> row count for a link.
func (f *batchGateFixture) outboxByState(linkID int64) map[string]int {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT op_hint || '/' || status || '/' || hold_reason, count(*)
		FROM workspace.sync_outbox WHERE source_id = $1 GROUP BY 1`, linkID)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			f.t.Fatal(err)
		}
		out[k] = n
	}
	return out
}

func (f *batchGateFixture) live(id int64) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM public.mailbox_contacts WHERE id = $1 AND deleted_at IS NULL`, id)
}

// rejectUserReviewHolds installs (or removes) a trigger that makes recording a
// USER_REVIEW hold fail, so a test can prove the local change rolls back with it.
func (f *batchGateFixture) rejectUserReviewHolds(on bool) {
	f.t.Helper()
	stmts := []string{
		`CREATE OR REPLACE FUNCTION public.bg_test_reject_user_review_hold() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN RAISE EXCEPTION 'USER_REVIEW hold rejected by test' USING ERRCODE = 'P0001'; END $$`,
		`DROP TRIGGER IF EXISTS bg_test_reject_hold ON workspace.sync_outbox`,
	}
	if on {
		stmts = append(stmts, `CREATE TRIGGER bg_test_reject_hold BEFORE UPDATE OF hold_reason ON workspace.sync_outbox
			FOR EACH ROW WHEN (NEW.hold_reason = 'USER_REVIEW') EXECUTE FUNCTION public.bg_test_reject_user_review_hold()`)
	}
	for _, s := range stmts {
		if _, err := f.admin.Exec(f.ctx, s); err != nil {
			f.t.Fatalf("install reject trigger: %v", err)
		}
	}
}

func batchGateErrorCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func batchGateErrorSource(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	params, _ := e["params"].(map[string]any)
	source, _ := params["source"].(string)
	return source
}

// A mixed selection that starts with an uncovered address book used to be
// probed by its first contact only, which skipped the gate for the rest.
func TestContactsBatchGateCrossAddressbookMixedSelectionPG(t *testing.T) {
	f := newBatchGateFixture(t)
	mb := f.seedMailbox()
	localBook := f.seedBook(mb, "Local")
	remoteBook := f.seedBook(mb, "CardDAV Work")
	f.linkWritable(mb, remoteBook, "Work CardDAV")
	r := f.router(mb)
	local := f.seedContacts(mb, localBook, 1, "1")
	remote := f.seedContacts(mb, remoteBook, 2, "2")

	body := mustJSON(t, map[string]any{"action": "delete", "contact_ids": []int64{local[0], remote[0]}})

	w, resp := f.post(r, "/contacts/bulk", "application/json", body, false)
	if w.Code != http.StatusPreconditionRequired || batchGateErrorCode(resp) != "SYNC_CONFIRM_REQUIRED" {
		t.Fatalf("mixed cross-book bulk delete without confirm: status=%d body=%s, want 428 SYNC_CONFIRM_REQUIRED", w.Code, w.Body.String())
	}
	if !strings.Contains(batchGateErrorSource(resp), "Work CardDAV") {
		t.Fatalf("428 must name the covering source, got %q", w.Body.String())
	}
	if f.live(local[0]) != 1 || f.live(remote[0]) != 1 {
		t.Fatal("an unconfirmed request must not delete anything")
	}

	w, _ = f.post(r, "/contacts/bulk", "application/json", body, true)
	if w.Code != http.StatusOK {
		t.Fatalf("confirmed mixed bulk delete: status=%d body=%s, want 200", w.Code, w.Body.String())
	}
	if f.live(local[0]) != 0 || f.live(remote[0]) != 0 {
		t.Fatal("a confirmed bulk delete must delete contacts from both address books")
	}
}

func TestContactsBatchGateMergeHoldsUserReviewInSameTransactionPG(t *testing.T) {
	f := newBatchGateFixture(t)
	mb := f.seedMailbox()
	book := f.seedBook(mb, "CardDAV Work")
	link := f.linkWritable(mb, book, "Work CardDAV")
	r := f.router(mb)
	first := f.seedContacts(mb, book, 2, "1")

	w, resp := f.post(r, "/contacts/merge", "application/json",
		mustJSON(t, map[string]any{"primary_id": first[0], "secondary_ids": []int64{first[1]}}), false)
	if w.Code != http.StatusOK || resp["held_for_review"] != true {
		t.Fatalf("merge on a writable book: status=%d body=%s, want 200 held_for_review=true", w.Code, w.Body.String())
	}
	// Merge deletes never propagate on their own: the row is held, not pending.
	if got := f.outboxByState(link); got["delete/held/USER_REVIEW"] != 1 || got["upsert/pending/"] != 1 || len(got) != 2 {
		t.Fatalf("outbox after merge = %v, want the merged contact's row held/USER_REVIEW", got)
	}

	// The hold is written in the merge transaction: when it cannot be recorded
	// the merge is not committed either.
	second := f.seedContacts(mb, book, 2, "2")
	f.rejectUserReviewHolds(true)
	w, resp = f.post(r, "/contacts/merge", "application/json",
		mustJSON(t, map[string]any{"primary_id": second[0], "secondary_ids": []int64{second[1]}}), false)
	if w.Code != http.StatusBadGateway || batchGateErrorCode(resp) != "CONTACTS_UNAVAILABLE" {
		t.Fatalf("merge with a failing hold: status=%d body=%s, want 502 CONTACTS_UNAVAILABLE", w.Code, w.Body.String())
	}
	if f.live(second[1]) != 1 {
		t.Fatal("a merge whose hold could not be recorded must be rolled back")
	}
	if got := f.outboxByState(link); got["delete/held/USER_REVIEW"] != 1 {
		t.Fatalf("a rolled-back merge must not leave a held row behind: %v", got)
	}
}

// A second bulk delete inside the 10-minute window pushes the link past the
// review threshold. Its outbox rows must already be held when the response is
// written, and a hold that cannot be recorded takes the deletion back out.
func TestContactsBulkDeleteAmplificationHeldAtomicallyPG(t *testing.T) {
	f := newBatchGateFixture(t)
	mb := f.seedMailbox()
	book := f.seedBook(mb, "CardDAV Work")
	link := f.linkWritable(mb, book, "Work CardDAV")
	r := f.router(mb)
	ids := f.seedContacts(mb, book, 300, "1")
	f.ageOutbox(link)
	first, second := ids[:150], ids[150:]

	bulk := func(ids []int64) (*httptest.ResponseRecorder, map[string]any) {
		return f.post(r, "/contacts/bulk", "application/json",
			mustJSON(t, map[string]any{"action": "delete", "contact_ids": ids}), true)
	}

	// Batch 1: an empty window plus 150 stays within the threshold.
	w, resp := bulk(first)
	if w.Code != http.StatusOK || resp["held_for_review"] == true {
		t.Fatalf("batch 1: status=%d body=%s, want 200 without hold", w.Code, w.Body.String())
	}
	// Batch 2: 150 recent plus 150 exceeds it.
	w, resp = bulk(second)
	if w.Code != http.StatusOK || resp["held_for_review"] != true {
		t.Fatalf("batch 2: status=%d body=%s, want 200 held_for_review=true", w.Code, w.Body.String())
	}
	got := f.outboxByState(link)
	if got["delete/held/USER_REVIEW"] != 150 || got["delete/pending/"] != 150 || len(got) != 2 {
		t.Fatalf("outbox after batch 2 = %v, want 150 held and 150 pending delete rows", got)
	}

	// Any further delete on this link now needs a hold. Making the hold fail
	// must leave the contacts in place.
	extra := f.seedContacts(mb, book, 2, "2")
	f.rejectUserReviewHolds(true)
	w, resp = bulk(extra)
	if w.Code != http.StatusBadGateway || batchGateErrorCode(resp) != "CONTACTS_UNAVAILABLE" {
		t.Fatalf("bulk delete with a failing hold: status=%d body=%s, want 502 CONTACTS_UNAVAILABLE", w.Code, w.Body.String())
	}
	for _, id := range extra {
		if f.live(id) != 1 {
			t.Fatalf("contact %d must survive a bulk delete whose hold could not be recorded", id)
		}
	}
	if got := f.outboxByState(link); got["delete/held/USER_REVIEW"] != 150 {
		t.Fatalf("a rolled-back bulk delete must not change the held rows: %v", got)
	}
}

// The CSV importer targets the default "Contacts" address book. When a
// writable link covers it, an import needs the member's confirmation and an
// amplifying import is held in the same transaction as the inserted rows.
func TestContactsCSVImportGateAndAtomicHoldPG(t *testing.T) {
	f := newBatchGateFixture(t)
	mb := f.seedMailbox()
	book := f.seedBook(mb, "Contacts")
	link := f.linkWritable(mb, book, "Work CardDAV")
	r := f.router(mb)

	csv := func(n, offset int) []byte {
		var b strings.Builder
		b.WriteString("display_name,email\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "Imported %d,u%d@example.test\n", offset+i, offset+i)
		}
		return []byte(b.String())
	}

	w, resp := f.post(r, "/contacts/import.csv", "text/csv", csv(2, 0), false)
	if w.Code != http.StatusPreconditionRequired || batchGateErrorCode(resp) != "SYNC_CONFIRM_REQUIRED" {
		t.Fatalf("csv import without confirm: status=%d body=%s, want 428 SYNC_CONFIRM_REQUIRED", w.Code, w.Body.String())
	}
	if n := f.count(`SELECT count(*) FROM public.mailbox_contacts WHERE mailbox_id = $1 AND addressbook_id = $2`, mb, book); n != 0 {
		t.Fatalf("an unconfirmed import must not write, found %d contacts", n)
	}

	w, resp = f.post(r, "/contacts/import.csv", "text/csv", csv(205, 0), true)
	if w.Code != http.StatusCreated || resp["held_for_review"] != true {
		t.Fatalf("amplifying csv import: status=%d body=%s, want 201 held_for_review=true", w.Code, w.Body.String())
	}
	if got := f.outboxByState(link); got["upsert/held/USER_REVIEW"] != 205 || len(got) != 1 {
		t.Fatalf("outbox after import = %v, want exactly 205 held/USER_REVIEW upsert rows", got)
	}

	// When the hold cannot be recorded, nothing from the import is kept.
	f.rejectUserReviewHolds(true)
	w, resp = f.post(r, "/contacts/import.csv", "text/csv", csv(205, 1000), true)
	if w.Code != http.StatusBadGateway || batchGateErrorCode(resp) != "CONTACTS_UNAVAILABLE" {
		t.Fatalf("csv import with a failing hold: status=%d body=%s, want 502 CONTACTS_UNAVAILABLE", w.Code, w.Body.String())
	}
	if n := f.count(`SELECT count(*) FROM public.mailbox_contacts WHERE mailbox_id = $1 AND addressbook_id = $2`, mb, book); n != 205 {
		t.Fatalf("a failed import must not leave contacts behind, found %d", n)
	}
}
