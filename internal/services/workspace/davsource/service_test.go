package davsource

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type testSecrets struct{}

func (testSecrets) EncryptString(value string) (string, error) { return "sealed:" + value, nil }
func (testSecrets) DecryptString(value string) (string, error) { return value[len("sealed:"):], nil }

func TestDAVMirrorLifecyclePG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 215)
	// 生成的 sqlc 查询包含 0264 的回收站列：测试在 M5 最新 Schema（0268）上运行，回退段仍回落到 215。
	testdb.MigrateTo(t, dsn, 270)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES ('fixture','Fixture');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
		INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at)
		VALUES(1,'fixture.example','delegated','active','t',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash)
		VALUES(1,1,'a','a@fixture.example','x'), (1,1,'b','b@fixture.example','x')`); err != nil {
		t.Fatal(err)
	}
	var phase atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); r.Method != "REPORT" || r.Header.Get("Depth") != "1" ||
			!ok || user != "alice" || password != "fixture" || (r.URL.Path != "/agenda/" && r.URL.Path != "/people/") {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		state := phase.Load()
		if state == 3 && r.URL.Path == "/agenda/" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = fmt.Fprint(w, `<d:multistatus xmlns:d="DAV:" xmlns:a="urn:ietf:params:xml:ns:caldav" xmlns:b="urn:ietf:params:xml:ns:carddav">`)
		switch {
		case state == 2:
			_, _ = fmt.Fprint(w, `<d:response><d:href>/agenda/one.ics</d:href><d:status>HTTP/1.1 503 Unavailable</d:status></d:response>`)
		case r.URL.Path == "/agenda/":
			text := fmt.Sprintf("BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VEVENT\nUID:event-one\nDTSTART:20261211T120000Z\nDTEND:20261211T130000Z\nSUMMARY:Agenda %d\nEND:VEVENT\nEND:VCALENDAR\n", state)
			fmt.Fprintf(w, `<d:response><d:href>/agenda/one.ics</d:href><d:propstat><d:prop><a:calendar-data>%s</a:calendar-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, html.EscapeString(text))
		default:
			text := "BEGIN:VCARD\nVERSION:3.0\nFN:Alice Example\nEMAIL:alice@fixture.example\nEND:VCARD\n"
			fmt.Fprintf(w, `<d:response><d:href>/people/one.vcf</d:href><d:propstat><d:prop><b:address-data>%s</b:address-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, html.EscapeString(text))
		}
		_, _ = fmt.Fprint(w, "</d:multistatus>")
	}))
	t.Cleanup(upstream.Close)
	svc := Service{Pool: pool, Secrets: testSecrets{}, Client: Client{HTTP: upstream.Client()}}
	owner := collab.Principal{TenantID: 1, MailboxID: 1}
	other := collab.Principal{TenantID: 1, MailboxID: 2}
	bind := func(kind, name, path string) Source {
		t.Helper()
		item, err := svc.Bind(ctx, owner, name, Collection{Kind: kind, URL: upstream.URL + path, Username: "alice", Password: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	calendar := bind(Calendar, "Remote calendar", "/agenda")
	contacts := bind(Contacts, "Remote contacts", "/people")
	if sources, err := svc.List(ctx, other); err != nil || len(sources) != 0 {
		t.Fatalf("isolated sources: %v, %v", sources, err)
	}
	if err := svc.Refresh(ctx, other, calendar.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-mailbox refresh: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE mailbox_events SET summary='local write' WHERE calendar_id=$1", calendar.CollectionID); !collab.IsReadOnlySource(err) {
		t.Fatalf("calendar write must be denied: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE mailbox_contacts SET display_name='local write' WHERE addressbook_id=$1", contacts.CollectionID); !collab.IsReadOnlySource(err) {
		t.Fatalf("contact write must be denied: %v", err)
	}
	phase.Store(1)
	if _, err := pool.Exec(ctx, "UPDATE workspace.dav_sources SET next_sync_at=now() WHERE id=$1", calendar.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshDue(ctx); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	if err := svc.Refresh(ctx, owner, calendar.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("partial upstream report: %v", err)
	}
	var eventID int64
	var summary string
	if err := pool.QueryRow(ctx, "SELECT id,summary FROM mailbox_events WHERE calendar_id=$1 AND deleted_at IS NULL",
		calendar.CollectionID).Scan(&eventID, &summary); err != nil || summary != "Agenda 1" {
		t.Fatalf("updated event survived an incomplete report: %q, %v", summary, err)
	}
	phase.Store(3)
	if err := svc.Refresh(ctx, owner, calendar.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("revoked upstream credentials: %v", err)
	}
	var tombstones, nativeCalendars int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM mailbox_changes WHERE resource_type='event' AND resource_id=$1 AND deleted", eventID).Scan(&tombstones); err != nil || tombstones != 1 {
		t.Fatalf("event tombstone: %d, %v", tombstones, err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM mailbox_calendars WHERE mailbox_id=1 AND name='Default' AND deleted_at IS NULL").Scan(&nativeCalendars); err != nil || nativeCalendars != 1 {
		t.Fatalf("native calendar: %d, %v", nativeCalendars, err)
	}
	if sources, err := svc.List(ctx, owner); err != nil || len(sources) != 1 || sources[0].ID != contacts.ID {
		t.Fatalf("other active source: %v, %v", sources, err)
	}
	testdb.MigrateTo(t, dsn, 215)
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM mailbox_contacts WHERE addressbook_id=$1 AND deleted_at IS NULL", contacts.CollectionID).Scan(&tombstones); err != nil || tombstones != 0 {
		t.Fatalf("rollback retained live mirrored contacts: %d, %v", tombstones, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES (1,1,$1)", contacts.Name); err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 270)
	restored, err := svc.List(ctx, owner)
	if err != nil || len(restored) != 1 || restored[0].ID != contacts.ID || restored[0].CollectionID == contacts.CollectionID ||
		restored[0].Name == contacts.Name || restored[0].LastSyncedAt != nil {
		t.Fatalf("rollback source did not rebind as an empty collection: %v, %v", restored, err)
	}
	if err := svc.RefreshDue(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM mailbox_contacts WHERE addressbook_id=$1 AND deleted_at IS NULL",
		restored[0].CollectionID).Scan(&tombstones); err != nil || tombstones != 1 {
		t.Fatalf("fresh upstream snapshot after re-upgrade: %d, %v", tombstones, err)
	}
}

func TestNewClientSharesDefaultHTTPClient(t *testing.T) {
	c1 := NewClient()
	c2 := NewClient()
	if c1.HTTP == nil || c2.HTTP == nil {
		t.Fatal("expected NewClient to initialize HTTP client")
	}
	if c1.HTTP != c2.HTTP || c1.HTTP != defaultClient() {
		t.Fatal("expected NewClient and defaultClient to share the same *http.Client instance")
	}
}
