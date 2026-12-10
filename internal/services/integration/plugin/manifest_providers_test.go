package plugin

import (
	"errors"
	"slices"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestManifestV5ProviderDeclarations(t *testing.T) {
	const raw = `{
		"schema_version": 5,
		"id": "provider-demo",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0"},
		"config_schema": {},
		"scopes": [],
		"delegated_scopes": ["search:query"],
		"providers": {
			"search": [{"id":"notes", "label_key":"search.notes", "types":["note"]}],
			"event_subscriptions": [{"event":"message.received.v1"}],
			"ai_tasks": [{"task_type":"summary@1", "supported_localities":["local","cloud"],"cost_unit":"token"}]
		}
	}`
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Providers.Declares(plugingo.ProviderSearch, "notes") || m.Providers.Declares(plugingo.ProviderSearch, "mail") {
		t.Fatalf("unexpected search registrations: %+v", m.Providers.Search)
	}
	if !slices.Equal(m.DeclaredEvents(), []string{"message.received.v1"}) {
		t.Fatalf("unexpected events: %v", m.DeclaredEvents())
	}
	if diff := contracts.ComputePermissionDiff(contracts.PermissionSnapshot{}, m.PermissionSnapshot()); len(diff.AddedProviderAccess) != 4 {
		t.Fatalf("provider changes must require approval: %+v", diff)
	}
	for name, edited := range map[string]string{
		"old backend":          strings.Replace(raw, `"providers":`, `"backend_hooks":[],"providers":`, 1),
		"old frontend":         strings.Replace(raw, `"providers":`, `"frontend":null,"providers":`, 1),
		"unknown event":        strings.Replace(raw, "message.received.v1", "mail.received@1", 1),
		"missing search scope": strings.Replace(raw, `["search:query"]`, `[]`, 1),
		"duplicate locality":   strings.Replace(raw, `["local","cloud"]`, `["local","local"]`, 1),
		"duplicate provider":   strings.Replace(raw, `"ai_tasks":`, `"sources":[{"id":"first","kind":"mail"},{"id":"first","kind":"mail"}],"ai_tasks":`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(edited)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("ParseManifest got %v", err)
			}
		})
	}
}
