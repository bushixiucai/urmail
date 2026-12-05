package rbac

import (
	"slices"
	"testing"
)

func TestAllPermissionsAndPresets(t *testing.T) {
	all := AllPermissions()
	if len(all) != 32 {
		t.Fatalf("expected 32 permissions, got %d", len(all))
	}
	clean, err := ValidatePermissions([]string{PermDomainsWrite, PermDomainsRead, PermDomainsRead})
	if err != nil {
		t.Fatalf("ValidatePermissions failed: %v", err)
	}
	if !slices.Equal(clean, []string{PermDomainsRead, PermDomainsWrite}) {
		t.Fatalf("unexpected canonical order: %v", clean)
	}
	if _, err := ValidatePermissions([]string{"unknown:perm"}); err == nil {
		t.Fatal("expected error for unknown permission")
	}

	for _, preset := range []string{PresetSuperAdmin, PresetMailAdmin, PresetOpsAdmin, PresetSecurityAuditor, PresetMarketingAdmin} {
		if !ValidPreset(preset) {
			t.Fatalf("expected valid preset %q", preset)
		}
		perms := PresetPermissions(preset)
		if len(perms) == 0 {
			t.Fatalf("expected non-empty permissions for %q", preset)
		}
		if _, err := ValidatePermissions(perms); err != nil {
			t.Fatalf("preset %q contains invalid permission: %v", preset, err)
		}
	}
	if ValidPreset("nope") {
		t.Fatal("expected invalid preset")
	}
}

func TestHasPermissionAndDomainAllowed(t *testing.T) {
	if !HasPermission(true, nil, PermAdminsManage) {
		t.Fatal("super admin must have all permissions")
	}
	if HasPermission(false, []string{PermDomainsRead}, PermDomainsWrite) {
		t.Fatal("unexpected permission match")
	}
	if !HasAnyPermission(false, []string{PermAuditRead}, PermAuditExport, PermAuditRead) {
		t.Fatal("expected HasAnyPermission match")
	}

	if !DomainAllowed(true, DomainScopeSelected, nil, 42) {
		t.Fatal("super admin bypasses domain scope")
	}
	if !DomainAllowed(false, DomainScopeAll, nil, 42) {
		t.Fatal("domain_scope=all allows any domain")
	}
	if DomainAllowed(false, DomainScopeSelected, []int64{10, 20}, 30) {
		t.Fatal("domain 30 should be denied")
	}
	if !DomainAllowed(false, DomainScopeSelected, []int64{10, 20}, 20) {
		t.Fatal("domain 20 should be allowed")
	}
}

func TestAllowedOpenAPIScopesNeverIncludesTenants(t *testing.T) {
	superScopes := AllowedOpenAPIScopes(true, nil)
	if slices.Contains(superScopes, "tenants:read") || slices.Contains(superScopes, "tenants:write") {
		t.Fatalf("multi-tenant scopes must not be emitted: %v", superScopes)
	}
	if !slices.Contains(superScopes, "plugins:write") || !slices.Contains(superScopes, "ops:write") {
		t.Fatalf("expected plugins:write and ops:write in super scopes: %v", superScopes)
	}

	mailScopes := AllowedOpenAPIScopes(false, PresetPermissions(PresetMailAdmin))
	if !slices.Contains(mailScopes, "domains:write") || slices.Contains(mailScopes, "plugins:write") {
		t.Fatalf("unexpected mail admin scopes: %v", mailScopes)
	}
}
