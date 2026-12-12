package plugin_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type noopBinder struct{}

func (noopBinder) BindClient(_ context.Context, _ int64, pluginID string, _ []string) (string, string, error) {
	return "client-" + pluginID, "secret-" + pluginID, nil
}
func (noopBinder) RevokeClient(_ context.Context, _ string) error { return nil }

func buildSignedColPkg(t *testing.T, priv ed25519.PrivateKey, version string, schemaVer int, extraField string) []byte {
	t.Helper()
	props := map[string]any{
		"title": map[string]any{"type": "string", "maxLength": 100},
	}
	if extraField != "" {
		props[extraField] = map[string]any{"type": "string", "maxLength": 100}
	}
	m := map[string]any{
		"schema_version": 5,
		"id":             "coltest",
		"version":        version,
		"publisher":      "test-pub",
		"compatibility": map[string]any{
			"core_sdk":       "^3.0.0",
			"host_abi":       "^3.0.0",
			"urmail_version": ">=2.7.0 <3.0.0",
		},
		"config_schema":     map[string]any{},
		"scopes":            []string{},
		"host_capabilities": []string{"core:collections@1"},
		"collections": []map[string]any{
			{
				"name":           "items",
				"schema_version": schemaVer,
				"schema": map[string]any{
					"type":       "object",
					"required":   []string{"title"},
					"properties": props,
				},
				"visibility": []string{"owner", "app"},
			},
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	archive, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: raw,
		WasmBytes:   []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestCollectionInstallConsistencyOnFailureRetryAndConcurrentActivation(t *testing.T) {
	platform, _ := testdb.OpenMigrated(t)
	ctx := context.Background()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := plugin.NewPGStore(platform.Pool)
	svc, err := plugin.NewService(store, noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	colSvc := collections.NewService(platform.Pool)
	svc.SetCollectionReconciler(collections.PluginReconciler{Service: colSvc, TenantID: 1})

	if _, err := svc.AddTrustedPublisher(ctx, "test-pub", base64.StdEncoding.EncodeToString(pub), false); err != nil {
		t.Fatal(err)
	}

	// 1. Install and enable v1.0.0 (schema_version=1).
	pkgV1 := buildSignedColPkg(t, priv, "1.0.0", 1, "")
	if _, err := svc.InstallPackageWithOptions(ctx, pkgV1, plugin.InstallPackageOptions{}); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if _, err := svc.EnablePluginWithOptions(ctx, "coltest", plugin.EnablePluginOptions{
		ApprovedHostCapabilities: []string{"core:collections@1"},
	}); err != nil {
		t.Fatalf("enable v1: %v", err)
	}

	readDef := func() (schemaVer int, readOnly, retired bool, appVer string) {
		t.Helper()
		if err := platform.Pool.QueryRow(ctx,
			`SELECT schema_version, read_only, retired, app_version FROM integration.collection_defs WHERE tenant_id=1 AND app_id='coltest' AND name='items'`).
			Scan(&schemaVer, &readOnly, &retired, &appVer); err != nil {
			t.Fatal(err)
		}
		return
	}
	sv, ro, ret, av := readDef()
	if sv != 1 || ro || ret || av != "1.0.0" {
		t.Fatalf("initial def = (sv=%d ro=%v ret=%v av=%s)", sv, ro, ret, av)
	}

	// 2. Attempt same-version (1.0.0) install with a DIFFERENT digest and schema_version=2.
	// SavePackage must reject, and collection_defs must remain at schema_version=1 & writable!
	pkgV1Conflict := buildSignedColPkg(t, priv, "1.0.0", 2, "extra")
	if _, err := svc.InstallPackageWithOptions(ctx, pkgV1Conflict, plugin.InstallPackageOptions{}); err == nil {
		t.Fatal("expected same-version digest conflict to fail")
	}
	sv, ro, ret, av = readDef()
	if sv != 1 || ro || ret || av != "1.0.0" {
		t.Fatalf("after failed digest-conflict install: def = (sv=%d ro=%v ret=%v av=%s), want (1,false,false,1.0.0)", sv, ro, ret, av)
	}

	// 3. Retry with a valid v1.1.0 (schema_version=2) -> succeeds and updates collection_defs.
	pkgV11 := buildSignedColPkg(t, priv, "1.1.0", 2, "extra")
	if _, err := svc.InstallPackageWithOptions(ctx, pkgV11, plugin.InstallPackageOptions{}); err != nil {
		t.Fatalf("retry install v1.1.0: %v", err)
	}
	sv, ro, ret, av = readDef()
	if sv != 2 || ro || ret || av != "1.1.0" {
		t.Fatalf("after v1.1.0 upgrade: def = (sv=%d ro=%v ret=%v av=%s), want (2,false,false,1.1.0)", sv, ro, ret, av)
	}

	// 4. Concurrent in-place installs (v1.2.0 schema=3 vs v1.3.0 schema=4):
	// final collection_defs app_version must match integration.plugins.active_version and remain writable.
	pkgV12 := buildSignedColPkg(t, priv, "1.2.0", 3, "extra")
	pkgV13 := buildSignedColPkg(t, priv, "1.3.0", 4, "extra")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = svc.InstallPackageWithOptions(ctx, pkgV12, plugin.InstallPackageOptions{})
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = svc.InstallPackageWithOptions(ctx, pkgV13, plugin.InstallPackageOptions{})
	}()
	wg.Wait()
	if errs[0] != nil && errs[1] != nil {
		t.Fatalf("both concurrent installs failed: %v, %v", errs[0], errs[1])
	}
	cur, err := store.GetPluginV2(ctx, "coltest")
	if err != nil {
		t.Fatal(err)
	}
	sv, ro, ret, av = readDef()
	if av != cur.ActiveVersion || ret {
		t.Fatalf("after concurrent activation: active=%s, def=(sv=%d ro=%v ret=%v av=%s)", cur.ActiveVersion, sv, ro, ret, av)
	}
}
