package pluginhost

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/caldav"
	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestHostedDAVSourceMirrorRevocationPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	// 生成的 sqlc 查询包含 0264 的回收站列，因此升级到 M5 数据层（0268）。
	testdb.MigrateTo(t, dsn, 270)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	manifest := ManifestV2{ID: "dav-fixture", Name: "Fixture", Version: "1.0.0", SchemaVersion: contracts.AppPlatformManifestVersion,
		Delegated: []string{"source.calendar:read", "source.contacts:read"},
		Providers: &contracts.Providers{Sources: []contracts.SourceProvider{{ID: "agenda", Kind: "calendar"}, {ID: "people", Kind: "contacts"}}}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'dav.example','delegated','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@dav.example','x'),(1,1,'b','b@dav.example','x')`); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,enabled,status,approved_scopes)
	VALUES('dav-fixture','1.0.0','fixture',$1,true,true,'running',ARRAY['source.calendar:read','source.contacts:read'])`, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode) VALUES('plugin','dav-fixture','all');
	INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES(1,1,'dav-fixture',true,ARRAY['source.calendar:read','source.contacts:read'])`); err != nil {
		t.Fatal(err)
	}
	wasm := buildTestWasm(t, `package main
import ("encoding/json"; p "github.com/urApps-app/urmail/sdk/plugin-go")
//go:wasmexport on_source
func source() int32 {
	var r p.ProviderRequest
	if p.InputJSON(&r)!=nil || r.MailboxID!=1 || r.Operation!="snapshot" || string(r.Payload)!="{}" {return p.OutputJSON(p.ProviderResponse{Error:"INVALID_PARAMS"})}
	var content string
	switch {
	case r.Contract==p.ProviderCalendarSource && r.ID=="agenda":
		content="BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VEVENT\nUID:demo\nDTSTART:20261211T120000Z\nDTEND:20261211T130000Z\nSUMMARY:Hosted event\nEND:VEVENT\nEND:VCALENDAR\n"
	case r.Contract==p.ProviderContactsSource && r.ID=="people":
		content="BEGIN:VCARD\nVERSION:3.0\nFN:Hosted contact\nEMAIL:hosted@example.com\nEND:VCARD\n"
	default:
		return p.OutputJSON(p.ProviderResponse{Error:"SOURCE_FORBIDDEN"})
	}
	data,_:=json.Marshal(map[string]any{"complete":true,"items":[]any{map[string]string{"key":"first","content":content}}})
	return p.OutputJSON(p.ProviderResponse{OK:true,Data:data})
}
func main(){}
`)
	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(func() { manager.Close(context.Background()) })
	if err := manager.LoadOrUpdate(ctx, PluginSpec{PluginID: manifest.ID, Enabled: true, PackageBytes: buildTestURPlug(t, manifest, wasm, nil)}); err != nil {
		t.Fatal(err)
	}
	host := NewServer(manager, ServerConfig{ControlSecret: []byte("fixture-control")})
	var calls atomic.Int32
	var partial atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if partial.Load() {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"data":{"complete":false,"items":[]}}`)
			return
		}
		host.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	svc := davsource.Service{Pool: pool, Provider: plugin.ProviderClient{BaseURL: srv.URL, ControlSecret: "fixture-control"}}
	owner := collab.Principal{TenantID: 1, MailboxID: 1}
	list, err := svc.Providers(ctx, owner)
	if err != nil || len(list) != 2 {
		t.Fatalf("providers: %v, %v", list, err)
	}
	other := collab.Principal{TenantID: 1, MailboxID: 2}
	if list, err := svc.Providers(ctx, other); err != nil || len(list) != 0 {
		t.Fatalf("ungranted providers: %v, %v", list, err)
	}
	if _, err := svc.BindProvider(ctx, other, "Private", list[0]); !errors.Is(err, davsource.ErrForbidden) {
		t.Fatalf("ungranted mailbox: %v", err)
	}
	bound := map[string]davsource.Source{}
	for _, binding := range list {
		source, err := svc.BindProvider(ctx, owner, binding.ID, binding)
		if err != nil {
			t.Fatal(err)
		}
		bound[binding.Kind] = source
	}
	assertCount := func(want int, query string, args ...any) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d, want %d: %v", query, n, want, err)
		}
	}
	assertCount(1, `SELECT count(*) FROM mailbox_events WHERE summary='Hosted event' AND deleted_at IS NULL`)
	assertCount(1, `SELECT count(*) FROM mailbox_contacts WHERE display_name='Hosted contact' AND deleted_at IS NULL`)
	if _, err := pool.Exec(ctx, `UPDATE mailbox_contacts SET display_name='overwrite' WHERE addressbook_id=$1`, bound["contacts"].CollectionID); !collab.IsReadOnlySource(err) {
		t.Fatalf("ordinary write: %v", err)
	}
	if err := svc.RefreshMember(ctx, owner, bound["calendar"].ID, true); err == nil || calls.Load() != 2 {
		t.Fatalf("safe mode invoked provider: %v, calls=%d", err, calls.Load())
	}
	partial.Store(true)
	if err := svc.Refresh(ctx, owner, bound["calendar"].ID); !errors.Is(err, davsource.ErrIncomplete) {
		t.Fatalf("incomplete snapshot: %v", err)
	}
	partial.Store(false)
	assertCount(1, `SELECT count(*) FROM mailbox_events WHERE summary='Hosted event' AND deleted_at IS NULL`)
	if _, err := pool.Exec(ctx, `UPDATE workspace.dav_sources SET next_sync_at=now()`); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshDue(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 5 {
		t.Fatalf("calls after two binds, one incomplete and two scheduled refreshes: %d", calls.Load())
	}
	device := gin.New()
	calendar := caldav.NewServer(store.New(pool))
	device.Handle("REPORT", "/caldav/*path", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: owner.TenantID, MailboxID: owner.MailboxID})
	},
		handlers.ReconcileDAVGrants(svc), func(c *gin.Context) {
			ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
			ctx = caldav.WithSession(ctx, caldav.Session{TenantID: owner.TenantID, MailboxID: owner.MailboxID})
			calendar.ServeHTTP(c.Writer, c.Request.WithContext(ctx))
		})
	syncReport := func(token string) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "REPORT", "/caldav/calendar/", strings.NewReader(`<D:sync-collection xmlns:D="DAV:"><D:sync-level>1</D:sync-level><D:sync-token>`+token+`</D:sync-token><D:prop><D:getetag/></D:prop></D:sync-collection>`))
		res := httptest.NewRecorder()
		device.ServeHTTP(res, req)
		if res.Code != http.StatusMultiStatus {
			t.Fatalf("CalDAV sync: %d %s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	first := syncReport("")
	var state struct {
		Token string `xml:"DAV: sync-token"`
	}
	if err := xml.Unmarshal([]byte(first), &state); err != nil || state.Token == "" || !strings.Contains(first, ".ics") {
		t.Fatalf("initial calendar: %s, %v", first, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE integration.mailbox_plugin_grants SET granted_scopes=ARRAY['source.contacts:read'] WHERE mailbox_id=1`); err != nil {
		t.Fatal(err)
	}
	if next := syncReport(state.Token); !strings.Contains(next, "404 Not Found") || !strings.Contains(next, ".ics") {
		t.Fatalf("device did not see the revoked calendar item: %s", next)
	}
	assertCount(1, `SELECT count(*) FROM mailbox_changes WHERE resource_type='event' AND deleted`)
	assertCount(1, `SELECT count(*) FROM mailbox_contacts WHERE display_name='Hosted contact' AND deleted_at IS NULL`)
	if _, err := pool.Exec(ctx, `UPDATE integration.app_access_policies SET denied_domain_ids=ARRAY[1]::bigint[] WHERE app_id='dav-fixture'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Refresh(ctx, owner, bound["contacts"].ID); !errors.Is(err, davsource.ErrForbidden) {
		t.Fatalf("removed audience: %v", err)
	}
	assertCount(1, `SELECT count(*) FROM mailbox_changes WHERE resource_type='contact' AND deleted`)
	assertCount(2, `SELECT count(*) FROM workspace.dav_sources WHERE revoked_at IS NOT NULL`)
	assertCount(1, `SELECT count(*) FROM mailbox_addressbooks WHERE name='Contacts' AND deleted_at IS NULL`)
	if calls.Load() != 5 {
		t.Fatalf("revoked source received a call: %d", calls.Load())
	}
}
