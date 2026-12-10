package plugin

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPGAppAccessMigrationAndDenyPrecedence(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 212)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	id := func(query string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := pool.QueryRow(ctx, query, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return v
	}
	brand := id("INSERT INTO brands(slug,name) VALUES('access-test','Access') RETURNING id")
	tenant := id("INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Access','access-test','active') RETURNING id", brand)
	domain := func(name string) int64 {
		return id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,$2,'active','x',now()) RETURNING id", tenant, name)
	}
	d1, d2 := domain("first.test"), domain("second.test")
	newMailbox := func(dom int64, address string) int64 {
		return id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'member',$3,'x') RETURNING id", tenant, dom, address)
	}
	m1, m2 := newMailbox(d1, "member@first.test"), newMailbox(d2, "member@second.test")
	insertPackage := func(name string, enabled bool, scope string) {
		exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',$2,'running',$3)`, name, enabled, scope)
	}
	insertPackage("implicit-wide", true, "all")
	insertPackage("implicit-selected", true, "selected")
	exec("INSERT INTO integration.plugin_domain_scopes(plugin_id,domain_id) VALUES('implicit-selected',$1)", d1)
	insertPackage("notes", true, "all")
	exec("INSERT INTO integration.plugin_visibility_policies(plugin_id,visibility_mode,domain_ids) VALUES('notes','domains',ARRAY[$1::bigint])", d2)
	insertPackage("disabled-old", false, "all")
	testdb.MigrateTo(t, dsn, 213)
	access := NewPGWorkspaceAccessStore(pool)
	expect := func(kind, name string, mailbox int64, want bool) {
		t.Helper()
		got, err := access.IsEnabled(ctx, kind, name, tenant, mailbox)
		if err != nil || got != want {
			t.Fatalf("%s/%s mailbox %d enabled = %v, want %v, err = %v", kind, name, mailbox, got, want, err)
		}
	}
	expect(AppPlugin, "implicit-wide", m2, true)
	expect(AppPlugin, "implicit-selected", m1, true)
	expect(AppPlugin, "implicit-selected", m2, false)
	expect(AppPlugin, "notes", m1, false)
	expect(AppPlugin, "notes", m2, true)
	expect(AppBuiltin, "notes", m1, true)
	expect(AppPlugin, "disabled-old", m2, false)
	insertPackage("fresh-app", true, "all")
	expect(AppPlugin, "fresh-app", m2, false)
	expect(AppBuiltin, "mail", m2, true)
	expect(AppBuiltin, "mail", 999999, false)
	if _, err := access.SetAppPolicy(ctx, AppBuiltin, VisibilityPolicy{PluginID: "mail", VisibilityMode: VisibilityAll, DenyAll: true}); !errors.Is(err, ErrImmutableApp) {
		t.Fatalf("always-enabled policy update: %v", err)
	}
	dept := id("INSERT INTO identity.departments(tenant_id,name,slug) VALUES($1,'Finance','finance') RETURNING id", tenant)
	group := id("INSERT INTO identity.groups(tenant_id,name,slug) VALUES($1,'Pilot','pilot') RETURNING id", tenant)
	exec("INSERT INTO identity.department_members(department_id,mailbox_id) VALUES($1,$2)", dept, m1)
	exec("INSERT INTO identity.group_members(group_id,mailbox_id) VALUES($1,$2),($1,$3)", group, m1, m2)
	set := func(kind string, p VisibilityPolicy) {
		t.Helper()
		if _, err := access.SetAppPolicy(ctx, kind, p); err != nil {
			t.Fatal(err)
		}
	}
	set(AppBuiltin, VisibilityPolicy{PluginID: "notes", VisibilityMode: VisibilityGroups, GroupIDs: []int64{group}, DeniedDepartmentIDs: []int64{dept}})
	expect(AppBuiltin, "notes", m1, false)
	expect(AppBuiltin, "notes", m2, true)
	expect(AppPlugin, "notes", m2, true)
	exec("UPDATE integration.plugins SET status='pending_reapproval', active_version='1.0.0', approved_by_operator=true WHERE id='notes'")
	expect(AppPlugin, "notes", m2, true)
	exec("UPDATE integration.plugins SET approved_by_operator=false WHERE id='notes'")
	expect(AppPlugin, "notes", m2, false)
	set(AppPlugin, VisibilityPolicy{PluginID: "implicit-wide", VisibilityMode: VisibilityAll, DeniedDomainIDs: []int64{d1}})
	set(AppAITask, VisibilityPolicy{PluginID: "summary@1", VisibilityMode: VisibilityDomains, DomainIDs: []int64{d1, d2}, DeniedDepartmentIDs: []int64{dept}})
	insertPackage("urmail-ai", true, "all")
	space := id("INSERT INTO workspace.note_spaces(tenant_id,name,owner_mailbox_id) VALUES($1,'Private notes',$2) RETURNING id", tenant, m1)
	note := id("INSERT INTO workspace.notes(tenant_id,space_id,title,author_mailbox_id) VALUES($1,$2,'Prior note',$3) RETURNING id", tenant, space, m1)
	updatedAt := id("SELECT (extract(epoch FROM updated_at)*1000000)::bigint FROM integration.app_access_policies WHERE app_kind='builtin' AND app_id='notes'")
	testdb.MigrateTo(t, dsn, 212)
	if count := id("SELECT count(*) FROM workspace.notes"); count != 0 {
		t.Fatal("v4 exposed restricted notes")
	}
	if _, err := pool.Exec(ctx, "INSERT INTO workspace.note_spaces(tenant_id,name,owner_mailbox_id) VALUES($1,'Cannot write',$2)", tenant, m1); err == nil {
		t.Fatal("v4 wrote a restricted note space")
	}
	v4Task := id("INSERT INTO workspace.tasks(tenant_id,creator_mailbox_id,title) VALUES($1,$2,'During rollback') RETURNING id", tenant, m2)
	if count := id("SELECT count(*) FROM integration.plugins WHERE id='urmail-ai' AND enabled"); count != 0 {
		t.Fatal("v4 executed an AI package without the task gate")
	}
	if count := id("SELECT count(*) FROM integration.plugin_visibility_policies WHERE plugin_id IN ('fresh-app','implicit-wide') AND visibility_mode='custom' AND cardinality(domain_ids)=0"); count != 2 {
		t.Fatalf("downgrade failed to retain closed policies: %d", count)
	}
	testdb.MigrateTo(t, dsn, 213)
	expect(AppPlugin, "fresh-app", m1, false)
	expect(AppPlugin, "implicit-wide", m1, false)
	expect(AppPlugin, "implicit-selected", m2, false)
	expect(AppBuiltin, "notes", m1, false)
	expect(AppBuiltin, "notes", m2, true)
	expect(AppPlugin, "notes", m1, false)
	expect(AppAITask, "summary@1", m1, false)
	expect(AppAITask, "summary@1", m2, true)
	if after := id("SELECT (extract(epoch FROM updated_at)*1000000)::bigint FROM integration.app_access_policies WHERE app_kind='builtin' AND app_id='notes'"); after != updatedAt {
		t.Fatal("re-upgrade changed the original policy timestamp")
	}
	if count := id("SELECT count(*) FROM workspace.notes WHERE id=$1 AND title='Prior note'", note); count != 1 {
		t.Fatal("re-upgrade lost the original note")
	}
	if count := id("SELECT count(*) FROM workspace.tasks WHERE id=$1", v4Task); count != 1 {
		t.Fatal("re-upgrade lost an unrestricted edit made on v4")
	}
}
