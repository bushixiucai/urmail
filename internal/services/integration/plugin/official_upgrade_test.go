package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// The fixtures under testdata/official_upgrade are the real manifests of the official
// plugins: *.prev.json is the manifest stored by the installed production version
// (git tags v3.0.3 / v3.0.4 / v3.0.8, written with the legacy route key path_prefix)
// and *.next.json is the 3.1.0 manifest from the workspace.

func loadOfficialPrev(t *testing.T, name string) Manifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "official_upgrade", name+".prev.json"))
	if err != nil {
		t.Fatalf("read prev fixture: %v", err)
	}
	// Stored manifests are decoded leniently from the database, never through ParseManifest.
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal prev manifest %s: %v", name, err)
	}
	return m
}

func loadOfficialNext(t *testing.T, name string) (Manifest, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "official_upgrade", name+".next.json"))
	if err != nil {
		t.Fatalf("read next fixture: %v", err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest next %s: %v", name, err)
	}
	return m, raw
}

func officialUpgradeNeedsReapproval(prev, next Manifest) (contracts.PermissionDiff, bool) {
	diff := contracts.ComputePermissionDiff(prev.PermissionSnapshot(), next.PermissionSnapshot())
	return diff, diff.HasExpansion() || backendHooksExpanded(prev.BackendHooks, next.BackendHooks)
}

func TestLegacyPathPrefixIsNormalizedForSnapshotOnly(t *testing.T) {
	prev := loadOfficialPrev(t, "telegram-bot")
	if len(prev.Routes) != 3 {
		t.Fatalf("expected 3 stored routes, got %d", len(prev.Routes))
	}
	for _, r := range prev.Routes {
		if r.Path == "" || !r.FromLegacyPathPrefix {
			t.Fatalf("stored route not normalized from path_prefix: %+v", r)
		}
	}
	snap := routeSnapshotEntries(prev.Routes)
	if len(snap) != 3 || snap[0] != "/hooks/telegram/webhook" {
		t.Fatalf("snapshot entries must use the legacy path_prefix value, got %v", snap)
	}

	// The strict parser used for new packages must keep rejecting the legacy key:
	// normalization is a read-side convenience, never accepted on the write/match path.
	raw, err := os.ReadFile(filepath.Join("testdata", "official_upgrade", "telegram-bot.prev.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseManifest(raw); err == nil {
		t.Fatal("ParseManifest must still reject a manifest that uses the legacy path_prefix key")
	}

	// The legacy marker must not leak into the persisted/serialized form.
	out, err := json.Marshal(prev)
	if err != nil {
		t.Fatal(err)
	}
	if json.Valid(out) && containsKey(out, "FromLegacyPathPrefix") {
		t.Fatalf("FromLegacyPathPrefix must not be serialized: %s", out)
	}
}

func containsKey(raw []byte, key string) bool {
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return false
	}
	var walk func(v any) bool
	walk = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			for k, vv := range x {
				if k == key || walk(vv) {
					return true
				}
			}
		case []any:
			for _, vv := range x {
				if walk(vv) {
					return true
				}
			}
		}
		return false
	}
	return walk(generic)
}

func TestOfficialPluginUpgradeReapprovalDecision(t *testing.T) {
	cases := []struct {
		name        string
		wantReapprv bool
	}{
		{"urmail-ai", false},
		{"external-mail", false},
		{"telegram-bot", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prev := loadOfficialPrev(t, tc.name)
			next, _ := loadOfficialNext(t, tc.name)
			diff, got := officialUpgradeNeedsReapproval(prev, next)
			if got != tc.wantReapprv {
				t.Fatalf("%s %s -> %s: needs re-approval = %v, want %v (diff=%+v)",
					tc.name, prev.Version, next.Version, got, tc.wantReapprv, diff)
			}
			if tc.wantReapprv && len(diff.AddedRoutes) == 0 {
				t.Fatalf("a route path change must surface as an added route, diff=%+v", diff)
			}
		})
	}
}

// installOfficialUpgrade seeds a running prev version (as stored by production) and
// installs the 3.1.0 archive over it through the real install flow.
func installOfficialUpgrade(t *testing.T, name string) (*memoryStore, PluginRecord) {
	t.Helper()
	prev := loadOfficialPrev(t, name)
	next, raw := loadOfficialNext(t, name)

	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store := newMemoryStore()
	store.trustedPublishers[next.Publisher] = TrustedPublisherRecord{Publisher: next.Publisher, PublicKeyB64: pubB64}
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")
	ctx := context.Background()

	approvedHooks := append([]HookManifest(nil), prev.Hooks...)
	approvedBackend := append([]BackendHookManifest(nil), prev.BackendHooks...)
	store.plugins[name] = PluginRecord{
		ID:                       name,
		Version:                  prev.Version,
		ActiveVersion:            prev.Version,
		Publisher:                prev.Publisher,
		Enabled:                  true,
		Status:                   StatusRunning,
		Manifest:                 prev,
		ApprovedByOperator:       true,
		ApprovedScopes:           append([]string(nil), prev.Scopes...),
		ApprovedHosts:            append([]string(nil), prev.AllowedHosts...),
		ApprovedHostCapabilities: append([]string(nil), prev.HostCapabilities...),
		ApprovedHooks:            approvedHooks,
		ApprovedBackendHooks:     approvedBackend,
		HookApprovalRecorded:     true,
	}

	archive, _, _, err := PackArchive(PackageArchive{
		Manifest:    next,
		ManifestRaw: raw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		StaticFiles: map[string][]byte{"index.html": []byte("<html></html>")},
		DistFiles:   map[string][]byte{"index.mjs": []byte("export default {}")},
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive %s: %v", name, err)
	}
	if _, err := svc.InstallPackage(ctx, archive, false); err != nil {
		t.Fatalf("InstallPackage %s: %v", name, err)
	}
	rec, err := svc.GetPlugin(ctx, name)
	if err != nil {
		t.Fatalf("GetPlugin %s: %v", name, err)
	}
	return store, rec
}

func TestOfficialUpgradeInstallFlow(t *testing.T) {
	t.Run("telegram-bot stays enabled on 3.0.3 until re-approved", func(t *testing.T) {
		_, rec := installOfficialUpgrade(t, "telegram-bot")
		if !rec.Enabled || rec.Status != StatusPendingReapproval {
			t.Fatalf("telegram must stay enabled in pending_reapproval, got enabled=%v status=%s", rec.Enabled, rec.Status)
		}
		if rec.ActiveVersion != "3.0.3" || rec.Manifest.Version != "3.0.3" {
			t.Fatalf("old version must stay active, got active=%s manifest=%s", rec.ActiveVersion, rec.Manifest.Version)
		}
		if rec.Version != "3.1.0" {
			t.Fatalf("new version must be staged, got version=%s", rec.Version)
		}
	})
	for _, name := range []string{"urmail-ai", "external-mail"} {
		t.Run(name+" upgrades in place without re-approval", func(t *testing.T) {
			_, rec := installOfficialUpgrade(t, name)
			if !rec.Enabled || rec.Status == StatusPendingReapproval {
				t.Fatalf("%s must keep running without re-approval, got enabled=%v status=%s", name, rec.Enabled, rec.Status)
			}
			if rec.ActiveVersion != "3.1.0" || rec.Manifest.Version != "3.1.0" {
				t.Fatalf("%s must be promoted to 3.1.0, got active=%s manifest=%s", name, rec.ActiveVersion, rec.Manifest.Version)
			}
		})
	}
}
