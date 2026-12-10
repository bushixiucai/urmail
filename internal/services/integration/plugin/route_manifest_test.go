package plugin

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func routeManifestJSON(route string) []byte {
	return []byte(fmt.Sprintf(`{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"},"routes":[%s],"scopes":[],"events":[],"config_schema":{}}`, route))
}

func TestRouteManifestPathContract(t *testing.T) {
	valid := map[string]string{
		"plain":            `{"path":"/webhook","kind":"http"}`,
		"root":             `{"path":"/","kind":"http"}`,
		"charset":          `{"path":"/a-b_c.d~e/9","kind":"static"}`,
		"formerly reserve": `{"path":"/api/login","kind":"http"}`,
		"console path":     `{"path":"/console","kind":"http"}`,
		"explicit public":  `{"path":"/same","kind":"http","auth":"public"}`,
	}
	for name, route := range valid {
		t.Run("valid/"+name, func(t *testing.T) {
			m, err := ParseManifest(routeManifestJSON(route))
			if err != nil {
				t.Fatalf("expected valid route, got %v", err)
			}
			if m.Routes[0].Path == "" {
				t.Fatalf("path must be kept, got %+v", m.Routes[0])
			}
			if m.Routes[0].Auth != RouteAuthPublic {
				t.Fatalf("auth must default to public, got %q", m.Routes[0].Auth)
			}
		})
	}

	invalid := map[string]string{
		"missing":          `{"kind":"http"}`,
		"no leading slash": `{"path":"hooks","kind":"http"}`,
		"dotdot":           `{"path":"/a/../b","kind":"http"}`,
		"double slash":     `{"path":"/a//b","kind":"http"}`,
		"protocol relat":   `{"path":"//evil.example","kind":"http"}`,
		"space":            `{"path":"/a b","kind":"http"}`,
		"query":            `{"path":"/a?x=1","kind":"http"}`,
		"percent":          `{"path":"/a%2e%2e/b","kind":"http"}`,
		"wildcard":         `{"path":"/a/*","kind":"http"}`,
		"too long":         `{"path":"/` + strings.Repeat("a", MaxRoutePathLen) + `","kind":"http"}`,
		"plugin_session":   `{"path":"/a","kind":"http","auth":"plugin_session"}`,
		"other auth":       `{"path":"/a","kind":"http","auth":"admin"}`,
		"bad kind":         `{"path":"/a","kind":"ws"}`,
	}
	for name, route := range invalid {
		t.Run("invalid/"+name, func(t *testing.T) {
			if _, err := ParseManifest(routeManifestJSON(route)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
}

// TestRouteManifestRejectsPathPrefix pins the removal of the path_prefix key:
// routes are declared with path only, relative to /_plugin/<id>.
func TestRouteManifestRejectsPathPrefix(t *testing.T) {
	for name, route := range map[string]string{
		"path_prefix only":   `{"path_prefix":"/hooks/x","kind":"http","auth":"public"}`,
		"path and prefix":    `{"path":"/same","path_prefix":"/same","kind":"http"}`,
		"conflicting values": `{"path":"/a","path_prefix":"/b","kind":"http"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest(routeManifestJSON(route))
			if !errors.Is(err, ErrInvalidManifest) || !strings.Contains(err.Error(), "path_prefix was removed") {
				t.Fatalf("expected an explicit path_prefix removal error, got %v", err)
			}
		})
	}
}

func TestRouteManifestAllowedScriptOrigins(t *testing.T) {
	m, err := ParseManifest(routeManifestJSON(
		`{"path":"/app","kind":"static","allowed_script_origins":["https://CDN.example.com","https://cdn.example.com","https://x.example.org:8443"]}`))
	if err != nil {
		t.Fatalf("expected valid origins, got %v", err)
	}
	got := m.Routes[0].AllowedScriptOrigins
	if len(got) != 2 || got[0] != "https://cdn.example.com" || got[1] != "https://x.example.org:8443" {
		t.Fatalf("origins must be canonicalized and de-duplicated, got %v", got)
	}

	bad := map[string]string{
		"http":        `["http://cdn.example.com"]`,
		"wildcard":    `["https://*.example.com"]`,
		"star":        `["*"]`,
		"path":        `["https://cdn.example.com/lib.js"]`,
		"trailing /":  `["https://cdn.example.com/"]`,
		"userinfo":    `["https://u:p@cdn.example.com"]`,
		"query":       `["https://cdn.example.com?x=1"]`,
		"empty":       `[""]`,
		"not url":     `["cdn.example.com"]`,
		"too many":    `["https://a.example","https://b.example","https://c.example","https://d.example","https://e.example","https://f.example"]`,
		"unsafe host": `["https://exa mple.com"]`,
	}
	for name, origins := range bad {
		t.Run(name, func(t *testing.T) {
			route := `{"path":"/app","kind":"static","allowed_script_origins":` + origins + `}`
			if _, err := ParseManifest(routeManifestJSON(route)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}

	if _, err := ParseManifest(routeManifestJSON(`{"path":"/api","kind":"http","allowed_script_origins":["https://cdn.example.com"]}`)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("script origins on a non-static route must be rejected, got %v", err)
	}
}

func TestPermissionSnapshotCoversRouteOriginsAndBackendHooks(t *testing.T) {
	base := Manifest{
		ID: "snap",
		Routes: []RouteManifest{{
			Path: "/app", Kind: RouteKindStatic, Auth: RouteAuthPublic,
		}},
		BackendHooks: []BackendHookManifest{{Hook: "mail.message.render_meta", Type: "filter", Priority: 20}},
	}
	snapOf := func(m Manifest) []string { return m.PermissionSnapshot().Routes }

	withOrigin := base
	withOrigin.Routes = []RouteManifest{{
		Path: "/app", Kind: RouteKindStatic, Auth: RouteAuthPublic,
		AllowedScriptOrigins: []string{"https://cdn.example.com"},
	}}
	if len(snapOf(withOrigin)) != len(snapOf(base))+1 {
		t.Fatalf("script origins must be part of the permission snapshot: %v vs %v", snapOf(withOrigin), snapOf(base))
	}

	snap := base.PermissionSnapshot()
	if len(snap.Hooks) != 0 {
		t.Fatalf("backend hooks must not be encoded into the stage hook list, got %+v", snap.Hooks)
	}
	if len(snap.BackendHooks) != 1 || snap.BackendHooks[0].Hook != "mail.message.render_meta" ||
		snap.BackendHooks[0].Type != "filter" || snap.BackendHooks[0].Priority != 20 {
		t.Fatalf("backend hooks must be an explicit snapshot field, got %+v", snap.BackendHooks)
	}
	if got := snap.BackendHooks[0].TimeoutMS; got != DefaultBackendHookTimeoutMS {
		t.Fatalf("omitted timeout must normalize to the host default %d, got %d", DefaultBackendHookTimeoutMS, got)
	}
}
