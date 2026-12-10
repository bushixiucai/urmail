package gateway

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const b1HookManifest = `{
	"schema_version": 5,
	"kind": "plugin",
	"id": %q,
	"version": "1.0.0",
	"publisher": "partner-pub",
	"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
	"scopes": ["mail:read"],
	"delegated_scopes": ["mail:read"],
	"account_linking": true,
	"hooks": [
		{"stage": "smtp.inbound@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true},
		{"stage": "smtp.submission@1", "priority": 20, "timeout_ms": 500}
	],
	"config_schema": {"type": "object"}
}`

func installB1Plugin(t *testing.T, svc *plugin.Service, id string, approvedHooks []plugin.HookManifest) {
	t.Helper()
	ctx := context.Background()
	archive, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: []byte(fmt.Sprintf(b1HookManifest, id)),
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage %s: %v", id, err)
	}
	if _, err := svc.EnablePluginWithOptions(ctx, id, plugin.EnablePluginOptions{
		ApprovedScopes: []string{"mail:read"},
		ApprovedHooks:  approvedHooks,
	}); err != nil {
		t.Fatalf("Enable %s: %v", id, err)
	}
}

// The host control listing must (a) expose only operator-approved hooks with the
// approved/security_critical flags and (b) survive a plugin whose manifest holds garbage
// in a field the listing casts (one bad plugin must not blank out the others).
func TestPGHostControlListingApprovedHooksAndTolerance(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	store := plugin.NewPGStore(platform.Pool)
	svc, err := plugin.NewService(store, &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("1.2.0")

	approvedOnlyInbound := []plugin.HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500, FailPolicy: "fail-closed", SecurityCritical: true}}
	installB1Plugin(t, svc, "narrow-hooks", approvedOnlyInbound)
	installB1Plugin(t, svc, "broken-schema", approvedOnlyInbound)
	if _, err := platform.Exec(ctx, `UPDATE integration.plugins SET manifest = jsonb_set(manifest, '{schema_version}', '"not-a-number"') WHERE id = 'broken-schema'`); err != nil {
		t.Fatal(err)
	}

	ctrl := &pgPluginHostControlStore{logger: zap.NewNop(), pool: platform.Pool}
	resp, err := ctrl.ListEnabledHostPlugins(ctx)
	if err != nil {
		t.Fatalf("listing must tolerate a garbage manifest field: %v", err)
	}
	byID := map[string]HostControlPluginItem{}
	for _, p := range resp.Plugins {
		byID[p.ID] = p
	}
	narrow, ok := byID["narrow-hooks"]
	if !ok {
		t.Fatalf("narrow-hooks missing from %+v", resp.Plugins)
	}
	if _, ok := byID["broken-schema"]; !ok {
		t.Fatal("a plugin with a garbage schema_version must still be listed")
	}
	if len(narrow.ApprovedHooks) != 1 {
		t.Fatalf("only the approved hook may be exposed, got %+v", narrow.ApprovedHooks)
	}
	h := narrow.ApprovedHooks[0]
	if h.Stage != "smtp.inbound@1" || !h.Approved || !h.SecurityCritical {
		t.Fatalf("unexpected hook entry: %+v", h)
	}
}

// Governance implemented on PostgreSQL: visibility policy, domain scope and consent.
func TestPGPluginGovernance(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	store := plugin.NewPGStore(platform.Pool)
	svc, err := plugin.NewService(store, &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("1.2.0")
	installB1Plugin(t, svc, "gov-plugin", nil)

	var tenantID, domainA, domainB, mailboxA, mailboxB int64
	scalar := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := platform.QueryRow(ctx, query, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return id
	}
	if err := platform.QueryRow(ctx, `SELECT id FROM tenants WHERE id = 1`).Scan(&tenantID); err != nil {
		if _, err := platform.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('b1','b1') ON CONFLICT DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		tenantID = scalar(`INSERT INTO tenants(brand_id,name,slug,status) VALUES((SELECT id FROM brands WHERE slug='b1'),'b1','b1','active') RETURNING id`)
	}
	if tenantID != plugin.BuiltinTenantID {
		t.Skipf("fixture tenant id %d is not the built-in tenant", tenantID)
	}
	domainA = scalar(`INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'a.example.test','active','x',now()) RETURNING id`)
	domainB = scalar(`INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'b.example.test','active','x',now()) RETURNING id`)
	mailboxA = scalar(`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,$1,'alice','alice@a.example.test','x') RETURNING id`, domainA)
	mailboxB = scalar(`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,$1,'bob','bob@b.example.test','x') RETURNING id`, domainB)

	gov := newPGPluginGovernance(svc, platform.Pool)

	// Fresh optional apps remain hidden until an audience is explicitly enabled.
	for _, mb := range []int64{mailboxA, mailboxB} {
		if ok, err := gov.IsPluginVisibleToMailbox(ctx, "gov-plugin", mb); err != nil || ok {
			t.Fatalf("mailbox %d should be hidden by default: ok=%v err=%v", mb, ok, err)
		}
		if ok, err := gov.IsPluginAllowedForMailbox(ctx, "gov-plugin", mb); err != nil || !ok {
			t.Fatalf("mailbox %d should be allowed by default: ok=%v err=%v", mb, ok, err)
		}
	}
	// Unknown mailbox: not visible, not allowed (fail-closed).
	if ok, err := gov.IsPluginVisibleToMailbox(ctx, "gov-plugin", 987654); err != nil || ok {
		t.Fatalf("unknown mailbox must not be visible: ok=%v err=%v", ok, err)
	}
	if ok, err := gov.IsPluginAllowedForMailbox(ctx, "gov-plugin", 987654); err != nil || ok {
		t.Fatalf("unknown mailbox must not be allowed: ok=%v err=%v", ok, err)
	}

	// Operator domain_scope=selected for domain A only.
	if _, err := svc.SetPluginDomainScope(ctx, "gov-plugin", "selected", []int64{domainA}); err != nil {
		t.Fatalf("SetPluginDomainScope: %v", err)
	}
	if ok, _ := gov.IsPluginAllowedForMailbox(ctx, "gov-plugin", mailboxA); !ok {
		t.Fatal("domain A mailbox must be allowed")
	}
	if ok, _ := gov.IsPluginAllowedForMailbox(ctx, "gov-plugin", mailboxB); ok {
		t.Fatal("domain B mailbox must be denied by domain_scope")
	}

	// Visibility policy restricted to domain B.
	access := plugin.NewPGWorkspaceAccessStore(platform.Pool)
	if _, err := access.SetVisibilityPolicy(ctx, plugin.VisibilityPolicy{PluginID: "gov-plugin", VisibilityMode: plugin.VisibilityDomains, DomainIDs: []int64{domainB}}); err != nil {
		t.Fatalf("SetVisibilityPolicy: %v", err)
	}
	if ok, _ := gov.IsPluginVisibleToMailbox(ctx, "gov-plugin", mailboxA); ok {
		t.Fatal("domain A mailbox must be hidden by the domains policy")
	}
	if ok, _ := gov.IsPluginVisibleToMailbox(ctx, "gov-plugin", mailboxB); ok {
		t.Fatal("domain B mailbox must stay outside the install scope")
	}
	if _, err := svc.SetPluginDomainScope(ctx, "gov-plugin", "all", nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := gov.IsPluginVisibleToMailbox(ctx, "gov-plugin", mailboxB); err != nil || !ok {
		t.Fatalf("domain B mailbox should now be enabled: %v", err)
	}

	// Account linking policy comes from the manifest; consent from mailbox_plugin_grants.
	linking, scopes, err := gov.GetPluginAccountLinkingPolicy(ctx, "gov-plugin")
	if err != nil || !linking || !slices.Equal(scopes, []string{"mail:read"}) {
		t.Fatalf("unexpected linking policy: linking=%v scopes=%v err=%v", linking, scopes, err)
	}
	if _, found, err := gov.GetMailboxPluginGrant(ctx, "gov-plugin", mailboxB); err != nil || found {
		t.Fatalf("no consent yet: found=%v err=%v", found, err)
	}
	if _, err := access.GrantScopes(ctx, plugin.BuiltinTenantID, mailboxB, "gov-plugin", []string{"mail:read"}); err != nil {
		t.Fatalf("GrantScopes: %v", err)
	}
	grant, found, err := gov.GetMailboxPluginGrant(ctx, "gov-plugin", mailboxB)
	if err != nil || !found || !grant.AddedToWorkspace || !slices.Contains(grant.GrantedScopes, "mail:read") {
		t.Fatalf("unexpected grant: %+v found=%v err=%v", grant, found, err)
	}
}

// An upgrade that raises a registered hook past the operator's approval envelope
// (timeout, security_critical, fail_policy, priority) must not reuse that approval:
// ListEnabledHostPlugins drops the elevated row until the operator re-approves.
func TestPGHostControlDropsHooksOutsideApprovalEnvelope(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	store := plugin.NewPGStore(platform.Pool)
	svc, err := plugin.NewService(store, &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("1.2.0")

	// A non-critical submission hook: elevating it past the recorded approval must drop it.
	archive, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: []byte(`{
			"schema_version": 5, "kind": "plugin", "id": "elev-hooks", "version": "1.0.0",
			"publisher": "partner-pub",
			"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
			"scopes": ["mail:read"],
			"hooks": [{"stage": "smtp.submission@1", "priority": 20, "timeout_ms": 500, "fail_policy": "fail-open", "security_critical": false}],
			"config_schema": {"type": "object"}
		}`),
		WasmBytes: []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EnablePluginWithOptions(ctx, "elev-hooks", plugin.EnablePluginOptions{
		ApprovedScopes: []string{"mail:read"},
		ApprovedHooks:  []plugin.HookManifest{{Stage: "smtp.submission@1"}},
	}); err != nil {
		t.Fatal(err)
	}

	ctrl := &pgPluginHostControlStore{logger: zap.NewNop(), pool: platform.Pool}
	assertListed := func(wantListed bool, why string) {
		t.Helper()
		resp, listErr := ctrl.ListEnabledHostPlugins(ctx)
		if listErr != nil {
			t.Fatal(listErr)
		}
		var n int
		for _, p := range resp.Plugins {
			if p.ID == "elev-hooks" {
				n = len(p.ApprovedHooks)
			}
		}
		if wantListed && n != 1 {
			t.Fatalf("%s: expected the hook to be listed, got %d", why, n)
		}
		if !wantListed && n != 0 {
			t.Fatalf("%s: elevated hook must be dropped, got %d", why, n)
		}
	}
	assertListed(true, "baseline")

	cases := []struct {
		why   string
		query string
	}{
		{"timeout raised past approval", `UPDATE integration.plugin_hooks SET timeout_ms = 5000 WHERE plugin_id = 'elev-hooks'`},
		{"security_critical raised", `UPDATE integration.plugin_hooks SET security_critical = true WHERE plugin_id = 'elev-hooks'`},
		{"fail_policy raised to fail-closed", `UPDATE integration.plugin_hooks SET fail_policy = 'fail-closed' WHERE plugin_id = 'elev-hooks'`},
		{"priority changed", `UPDATE integration.plugin_hooks SET priority = 1 WHERE plugin_id = 'elev-hooks'`},
	}
	for _, tc := range cases {
		if _, err := platform.Exec(ctx, `UPDATE integration.plugin_hooks
			SET timeout_ms = 500, security_critical = false, fail_policy = 'fail-open', priority = 20
			WHERE plugin_id = 'elev-hooks'`); err != nil {
			t.Fatal(err)
		}
		if _, err := platform.Exec(ctx, tc.query); err != nil {
			t.Fatalf("%s: %v", tc.why, err)
		}
		assertListed(false, tc.why)
	}
}
