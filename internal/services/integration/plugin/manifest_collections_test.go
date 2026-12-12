package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/collections"
)

const collectionDecl = `"collections": [{
	"name": "tasks",
	"schema_version": 1,
	"schema": {"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":100},"status":{"type":"string","enum":["open","done"]}}},
	"indexes": [{"name":"by_status","fields":["status"]}],
	"visibility": ["owner","app"],
	"retention": {"soft_delete_days": 14},
	"quota": {"max_records": 1000, "max_bytes": 1048576}
}],`

func withCollectionsCap(raw string) string {
	return strings.Replace(raw, `"host_capabilities": []`, `"host_capabilities": ["core:collections@1"]`, 1)
}

func TestManifestCollectionsAccepted(t *testing.T) {
	raw := withCollectionsCap(v5ExtManifest("crm", floor27, "", collectionDecl, ""))
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	parsed, err := m.ParsedCollections()
	if err != nil || len(parsed) != 1 || parsed[0].Name != "tasks" {
		t.Fatalf("ParsedCollections: %v %+v", err, parsed)
	}
	// 没有 collections 的清单不受影响。
	plain, err := ParseManifest([]byte(v5ExtManifest("legacy", "", "", "", "")))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := plain.ParsedCollections(); got != nil || err != nil {
		t.Fatalf("no collections declared: %v %v", got, err)
	}
}

func TestManifestCollectionsRejected(t *testing.T) {
	cases := map[string]string{
		"missing urmail_version floor": withCollectionsCap(v5ExtManifest("crm", "", "", collectionDecl, "")),
		"floor below 2.7.0":            withCollectionsCap(v5ExtManifest("crm", ">=2.0.0 <3.0.0", "", collectionDecl, "")),
		"missing host capability":      v5ExtManifest("crm", floor27, "", collectionDecl, ""),
		"unknown field":                withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `"name": "tasks",`, `"name": "tasks", "bogus": 1,`, 1), "")),
		"index on undeclared field":    withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `"fields":["status"]`, `"fields":["missing"]`, 1), "")),
		"bad collection name":          withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `"name": "tasks"`, `"name": "Bad Name"`, 1), "")),
		"unknown visibility":           withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `["owner","app"]`, `["everyone"]`, 1), "")),
		"quota above ceiling":          withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `"max_records": 1000`, `"max_records": 99999999999`, 1), "")),
		"too many indexed text slots": withCollectionsCap(v5ExtManifest("crm", floor27, "", `"collections":[{"name":"wide","schema_version":1,
			"schema":{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"},"c":{"type":"string"},"d":{"type":"string"},"e":{"type":"string"}}},
			"indexes":[{"name":"i1","fields":["a"]},{"name":"i2","fields":["b"]},{"name":"i3","fields":["c"]},{"name":"i4","fields":["d"]},{"name":"i5","fields":["e"]}]}],`, "")),
		"duplicate collection":      withCollectionsCap(v5ExtManifest("crm", floor27, "", strings.Replace(collectionDecl, `}],`, `},`+strings.TrimSuffix(strings.TrimPrefix(collectionDecl, `"collections": [`), `],`)+`],`, 1), "")),
		"unknown collections scope": strings.Replace(withCollectionsCap(v5ExtManifest("crm", floor27, "", collectionDecl, "")), `"scopes": []`, `"scopes": ["collections:admin"]`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); err == nil {
				t.Fatal("expected the manifest to be rejected")
			} else if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("error must wrap ErrInvalidManifest: %v", err)
			}
		})
	}
}

func TestManifestCollectionsRequireV5(t *testing.T) {
	raw := `{
		"schema_version": 4, "id": "old", "version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
		"config_schema": {}, "scopes": [], ` + collectionDecl + `
		"host_capabilities": ["core:collections@1"]
	}`
	if _, err := ParseManifest([]byte(raw)); err == nil || !strings.Contains(err.Error(), "manifest v5") {
		t.Fatalf("collections on a v4 manifest must be rejected: %v", err)
	}
}

type fakeCollectionReconciler struct {
	calls []string
	err   error
	decls int
}

func (f *fakeCollectionReconciler) ReconcileCollections(_ context.Context, appID, appVersion string, decls []*collections.Collection) error {
	f.calls = append(f.calls, appID+"@"+appVersion)
	f.decls = len(decls)
	return f.err
}

func collectionsManifest() Manifest {
	return Manifest{
		SchemaVersion:    5,
		ID:               "col-app",
		Version:          "1.0.0",
		Scopes:           []string{"mail:read"},
		HostCapabilities: []string{"core:collections@1"},
		Compatibility:    &CompatibilityManifest{CoreSDK: "^3.0.0", HostABI: "^3.0.0", HostAPI: "^1.0.0", UrmailVersion: ">=2.7.0 <3.0.0"},
		ConfigSchema:     json.RawMessage(`{"type":"object"}`),
		Collections: []collections.Declaration{{
			Name: "tasks", SchemaVersion: 1,
			Schema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"}}}`),
		}},
	}
}

func TestEnableReconcilesCollectionsAndRejectsOnFailure(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	rec := &fakeCollectionReconciler{}
	svc.SetCollectionReconciler(rec)
	ctx := context.Background()
	if _, err = svc.InstallPlugin(ctx, collectionsManifest(), "sha256:"+strings.Repeat("a", 64)); err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("installing must not reconcile (nothing runs yet): %v", rec.calls)
	}

	rec.err = &collections.Error{Code: collections.CodeBreakingChange, Message: "field removed"}
	_, err = svc.EnablePluginWithOptions(ctx, "col-app", EnablePluginOptions{ApprovedScopes: []string{"mail:read"}})
	var ce *collections.Error
	if err == nil || !errors.As(err, &ce) || ce.Code != collections.CodeBreakingChange {
		t.Fatalf("a failed reconcile must reject enabling with the collection error: %v", err)
	}
	if got, _ := svc.store.GetPlugin(ctx, "col-app"); got.Enabled {
		t.Fatal("plugin must stay disabled after a failed reconcile")
	}

	rec.err = nil
	if _, err = svc.EnablePluginWithOptions(ctx, "col-app", EnablePluginOptions{ApprovedScopes: []string{"mail:read"}}); err != nil {
		t.Fatalf("EnablePluginWithOptions: %v", err)
	}
	if len(rec.calls) != 2 || rec.calls[1] != "col-app@1.0.0" || rec.decls != 1 {
		t.Fatalf("reconcile calls = %v decls=%d", rec.calls, rec.decls)
	}

	// 启动补对账：只处理已启用且声明了集合的应用。
	rec.calls = nil
	if errs := svc.ReconcileEnabledCollections(ctx); len(errs) != 0 || len(rec.calls) != 1 {
		t.Fatalf("sweep: %v calls=%v", errs, rec.calls)
	}
	// 停用不触碰集合数据：不对账、不清除。
	rec.calls = nil
	if _, err = svc.DisablePlugin(ctx, "col-app"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("disable must not touch collections: %v", rec.calls)
	}
}

func TestEnableWithoutReconcilerIsUnchanged(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	ctx := context.Background()
	if _, err = svc.InstallPlugin(ctx, collectionsManifest(), "sha256:"+strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.EnablePluginWithOptions(ctx, "col-app", EnablePluginOptions{ApprovedScopes: []string{"mail:read"}}); err != nil {
		t.Fatalf("no reconciler configured must not change enable behavior: %v", err)
	}
}
