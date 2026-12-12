package plugin

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func workspaceManifest(scopes, delegated string) []byte {
	return []byte(fmt.Sprintf(`{
		"schema_version": 5, "id": "ws-demo", "version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0"}, "config_schema": {},
		"scopes": [%s], "delegated_scopes": [%s]
	}`, scopes, delegated))
}

func TestWorkspaceScopeCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range WorkspaceScopeCatalog() {
		if seen[spec.Scope] {
			t.Fatalf("duplicate scope %s", spec.Scope)
		}
		seen[spec.Scope] = true
		if spec.Org != strings.HasPrefix(spec.Scope, "app:workspace.") {
			t.Fatalf("%s: org flag disagrees with the name", spec.Scope)
		}
		if IsOrgScope(spec.Scope) != spec.Org {
			t.Fatalf("%s: IsOrgScope = %v", spec.Scope, IsOrgScope(spec.Scope))
		}
		if !spec.Org {
			org, ok := OrgScopeFor(spec.Scope)
			if !ok || !IsOrgScope(org) {
				t.Fatalf("%s has no org counterpart", spec.Scope)
			}
		}
	}
	if seen["workspace.directory:write"] || seen["app:workspace.directory.write"] {
		t.Fatal("directory must be read-only")
	}
	for _, resource := range []string{"tasks", "notes", "calendar", "contacts"} {
		for _, action := range []string{"read", "write"} {
			if !seen["workspace."+resource+":"+action] {
				t.Fatalf("missing workspace.%s:%s", resource, action)
			}
		}
	}
	// 未登记的 app:workspace.* 不能当作组织级 scope。
	for _, s := range []string{"app:workspace.tasks.admin", "app:workspace.", "app:other", "workspace.tasks:read", ""} {
		if IsOrgScope(s) {
			t.Fatalf("%q must not be an org scope", s)
		}
	}
}

func TestWorkspaceScopesAreHighRisk(t *testing.T) {
	m, err := ParseManifest(workspaceManifest(
		`"workspace.tasks:read","workspace.tasks:delete","workspace.contacts:bulk_write","app:workspace.tasks.read"`,
		`"workspace.tasks:read","workspace.tasks:delete","workspace.contacts:bulk_write"`))
	if err != nil {
		t.Fatal(err)
	}
	high := m.HighRiskScopes()
	for _, want := range []string{"workspace.tasks:delete", "workspace.contacts:bulk_write", "app:workspace.tasks.read"} {
		if !slices.Contains(high, want) {
			t.Fatalf("%s must be high risk: %v", want, high)
		}
	}
	if slices.Contains(high, "workspace.tasks:read") {
		t.Fatalf("plain member read must not be high risk: %v", high)
	}
}

func TestManifestRejectsInvalidWorkspaceScopes(t *testing.T) {
	for name, raw := range map[string][]byte{
		"unknown action":                 workspaceManifest(`"workspace.tasks:admin"`, ``),
		"unknown resource":               workspaceManifest(`"workspace.mail:read"`, ``),
		"directory write":                workspaceManifest(`"workspace.directory:write"`, ``),
		"unknown org scope":              workspaceManifest(`"app:workspace.tasks.admin"`, ``),
		"org scope cannot be delegated":  workspaceManifest(`"app:workspace.tasks.read"`, `"app:workspace.tasks.read"`),
		"org scope shaped like a member": workspaceManifest(`"workspace.tasks.read"`, ``),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest(raw); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("ParseManifest got %v", err)
			}
		})
	}
	if _, err := ParseManifest(workspaceManifest(`"workspace.tasks:read","app:workspace.directory.read"`, `"workspace.tasks:read"`)); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
}
