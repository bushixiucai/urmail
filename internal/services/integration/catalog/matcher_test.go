package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

func TestFindBestCompatibleUpdate(t *testing.T) {
	core := contracts.CurrentCoreContracts("2.1.0")

	compatOK := &CatalogCompatibility{
		CoreSDK:       "^3.0.0",
		HostABI:       "^3.0.0",
		HostAPI:       "^1.0.0",
		UrmailVersion: ">=2.0.0",
	}
	compatBadABI := &CatalogCompatibility{
		CoreSDK:       "^3.0.0",
		HostABI:       "^4.0.0",
		HostAPI:       "^1.0.0",
		UrmailVersion: ">=2.0.0",
	}

	idx1 := &Index{
		SchemaVersion: 1,
		Plugins: []CatalogItem{
			{
				ID:   "telegram-bot",
				Kind: KindPlugin,
				Releases: []ReleaseEntry{
					{ManifestSchema: 5, Version: "1.0.0", Digest: "sha256:aaa", Compatibility: compatOK},
					{ManifestSchema: 5, Version: "1.2.0", Digest: "sha256:bbb", Compatibility: compatOK},
					{ManifestSchema: 5, Version: "2.0.0", Digest: "sha256:ccc", Compatibility: compatBadABI},
				},
			},
		},
	}
	idx2 := &Index{
		SchemaVersion: 1,
		Plugins: []CatalogItem{
			{
				ID:   "telegram-bot",
				Kind: KindPlugin,
				Releases: []ReleaseEntry{
					{ManifestSchema: 5, Version: "1.3.0-rc.1", Digest: "sha256:ddd", Compatibility: compatOK},
					{ManifestSchema: 5, Version: "1.3.0", Digest: "sha256:eee", Compatibility: compatOK},
				},
			},
		},
	}

	// Normal upgrade: picks 1.3.0 (highest compatible > 1.0.0), skipping 2.0.0 (incompatible ABI).
	got := FindBestCompatibleUpdate([]*Index{idx1, idx2}, KindPlugin, "telegram-bot", "1.0.0", false, core)
	if got == nil || got.Version != "1.3.0" {
		t.Fatalf("expected 1.3.0, got %+v", got)
	}

	// Already on 1.3.0: no newer compatible update available.
	got = FindBestCompatibleUpdate([]*Index{idx1, idx2}, KindPlugin, "telegram-bot", "1.3.0", false, core)
	if got != nil {
		t.Fatalf("expected nil when already on latest compatible, got %+v", got)
	}

	// Currently incompatible with invalid/unmatched version: picks highest compatible (1.3.0).
	got = FindBestCompatibleUpdate([]*Index{idx1, idx2}, KindPlugin, "telegram-bot", "not-semver", true, core)
	if got == nil || got.Version != "1.3.0" {
		t.Fatalf("expected 1.3.0 when currentlyIncompatible=true, got %+v", got)
	}

	// Currently compatible=false with invalid version: returns nil.
	got = FindBestCompatibleUpdate([]*Index{idx1, idx2}, KindPlugin, "telegram-bot", "not-semver", false, core)
	if got != nil {
		t.Fatalf("expected nil for invalid currentVersion when not incompatible, got %+v", got)
	}
}

func TestFindBestCompatibleUpdateTheme(t *testing.T) {
	core := contracts.CurrentCoreContracts("2.1.0")
	idx := &Index{
		SchemaVersion: 1,
		Themes: []CatalogItem{
			{
				ID:   "vellum-dark",
				Kind: KindTheme,
				Releases: []ReleaseEntry{
					{
						ManifestSchema: 3, Version: "1.1.0",
						Compatibility: &CatalogCompatibility{
							WebmailAPI:    "^1.0.0",
							UrmailVersion: ">=2.0.0",
						},
					},
					{
						ManifestSchema: 3, Version: "2.0.0",
						Compatibility: &CatalogCompatibility{
							WebmailAPI:    "^2.0.0",
							UrmailVersion: ">=2.0.0",
						},
					},
				},
			},
		},
	}

	got := FindBestCompatibleUpdate([]*Index{idx}, KindTheme, "vellum-dark", "1.0.0", false, core)
	if got == nil || got.Version != "1.1.0" {
		t.Fatalf("expected theme 1.1.0, got %+v", got)
	}
}

func TestScanLocalBundledDir(t *testing.T) {
	// Non-existent dir returns empty Index without error.
	emptyIdx, err := ScanLocalBundledDir(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatalf("ScanLocalBundledDir nonexistent: %v", err)
	}
	if emptyIdx == nil || len(emptyIdx.Plugins) != 0 || len(emptyIdx.Themes) != 0 {
		t.Fatalf("expected empty index, got %+v", emptyIdx)
	}

	dir := t.TempDir()
	pubB64, priv, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	_ = pubB64

	manifest := plugin.Manifest{
		SchemaVersion: plugin.SupportedSchemaVersion,
		Kind:          "plugin",
		ID:            "urmail-ai",
		Name:          "urMail AI",
		Version:       "1.2.0",
		Publisher:     plugin.OfficialPublisher,
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0",
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
			UrmailVersion: ">=2.0.0",
		},
		Scopes:       []string{"mail:read"},
		Events:       []string{"message.received.v1"},
		ConfigSchema: json.RawMessage(`{"type":"object"}`),
	}
	pkgBytes, digest, sig, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest:  manifest,
		WasmBytes: []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}

	pkgPath := filepath.Join(dir, "urmail-ai-1.2.0.urplug")
	if err := os.WriteFile(pkgPath, pkgBytes, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	// Non-package file should be ignored.
	if err := os.WriteFile(filepath.Join(dir, "README.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatalf("WriteFile README: %v", err)
	}

	idx, err := ScanLocalBundledDir(dir)
	if err != nil {
		t.Fatalf("ScanLocalBundledDir: %v", err)
	}
	if len(idx.Plugins) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(idx.Plugins))
	}
	item := idx.Plugins[0]
	if item.ID != "urmail-ai" || len(item.Releases) != 1 {
		t.Fatalf("unexpected catalog item: %+v", item)
	}
	rel := item.Releases[0]
	if rel.Version != "1.2.0" || rel.Digest != digest || rel.Signature != sig || rel.LocalPath != pkgPath {
		t.Fatalf("unexpected release entry: %+v", rel)
	}
}

func TestIsReleaseCompatibleCoreSDKV4AndV2(t *testing.T) {
	core := contracts.CurrentCoreContracts("1.2.0")
	themeRel := ReleaseEntry{
		Version: "3.0.0",
		Compatibility: &CatalogCompatibility{
			CoreSDK:       "^2.0.0",
			UrmailVersion: "*",
		},
	}
	if !IsReleaseCompatible(KindTheme, themeRel, core) {
		t.Fatal("expected Theme Manifest v2 release with core_sdk ^2.0.0 to be compatible")
	}

	pluginRel := ReleaseEntry{
		Version: "3.0.0",
		Compatibility: &CatalogCompatibility{
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
		},
	}
	if !IsReleaseCompatible(KindPlugin, pluginRel, core) {
		t.Fatal("expected Plugin Manifest v4 release with core_sdk ^2.0.0 to be compatible")
	}

	badCoreSDK := ReleaseEntry{
		Version: "4.0.0",
		Compatibility: &CatalogCompatibility{
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
			CoreSDK:       "^9.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
		},
	}
	if IsReleaseCompatible(KindPlugin, badCoreSDK, core) {
		t.Fatal("expected incompatible core_sdk ^9.0.0 to be rejected")
	}
}

func TestIsReleaseCompatibleRequiresCoreSDKUIContractAndKnownBackendHooks(t *testing.T) {
	core := contracts.CurrentCoreContracts("1.2.0")
	base := func() ReleaseEntry {
		return ReleaseEntry{
			Version: "3.1.0",
			Compatibility: &CatalogCompatibility{
				CoreSDK:       "^2.0.0",
				UrmailVersion: ">=1.0.0 <2.0.0",
				UIContract:    contracts.CurrentUIContract,
			},
			BackendHooks: []contracts.BackendHookSpec{
				{Hook: "mail.message.render_meta", Type: contracts.HookModeFilter, Priority: 20},
			},
		}
	}
	if !IsReleaseCompatible(KindPlugin, base(), core) {
		t.Fatal("expected a complete v4 release to be compatible")
	}

	noCoreSDK := base()
	noCoreSDK.Compatibility.CoreSDK = ""
	noCoreSDK.Compatibility.HostABI = "^2.0.0"
	noCoreSDK.Compatibility.HostAPI = "^1.0.0"
	if IsReleaseCompatible(KindPlugin, noCoreSDK, core) {
		t.Fatal("a plugin release without core_sdk must not fall back to host_abi/host_api")
	}

	futureUI := base()
	futureUI.Compatibility.UIContract = contracts.CurrentUIContract + 1
	if IsReleaseCompatible(KindPlugin, futureUI, core) {
		t.Fatal("a release requiring a newer ui_contract must be rejected")
	}

	unknownHook := base()
	unknownHook.BackendHooks = []contracts.BackendHookSpec{{Hook: "nope.nothing", Type: contracts.HookModeFilter}}
	if IsReleaseCompatible(KindPlugin, unknownHook, core) {
		t.Fatal("a release binding an unregistered backend hook must be rejected")
	}

	snap := base().PermissionSnapshot()
	if len(snap.BackendHooks) != 1 || snap.BackendHooks[0].Hook != "mail.message.render_meta" {
		t.Fatalf("release permission snapshot must carry backend hooks, got %+v", snap.BackendHooks)
	}
}
