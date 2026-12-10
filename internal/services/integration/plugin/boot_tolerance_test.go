package plugin

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// faultyCompatStore wraps memoryStore and injects per-plugin failures into the
// compatibility state writes that boot reconcile performs.
type faultyCompatStore struct {
	*memoryStore
	failID      string
	panicID     string
	corrupt     []CorruptPluginRow
	quarantined []string
}

func (f *faultyCompatStore) SetPluginCompatState(ctx context.Context, id string, st CompatStateUpdate) (PluginRecord, error) {
	if id == f.panicID {
		panic("boom while updating " + id)
	}
	if id == f.failID {
		return PluginRecord{}, errors.New("injected compat state failure")
	}
	return f.memoryStore.SetPluginCompatState(ctx, id, st)
}

func (f *faultyCompatStore) ListPluginsTolerant(ctx context.Context) ([]PluginRecord, []CorruptPluginRow, error) {
	plugins, err := f.memoryStore.ListPlugins(ctx)
	return plugins, f.corrupt, err
}

func (f *faultyCompatStore) QuarantineCorruptPlugin(_ context.Context, id, _ string) (bool, error) {
	f.quarantined = append(f.quarantined, id)
	return true, nil
}

func installEnabledPlugin(t *testing.T, svc *Service, id string) {
	t.Helper()
	archive := packV3TestArchive(t, `{
		"schema_version": 4,
		"id": "`+id+`",
		"version": "1.0.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "core_sdk": "^2.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": ["ops:read"],
		"events": [],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(context.Background(), archive, true); err != nil {
		t.Fatalf("InstallPackage %s: %v", id, err)
	}
	if _, err := svc.EnablePlugin(context.Background(), id, []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin %s: %v", id, err)
	}
}

func TestBootReconcileToleratesPerPluginFailures(t *testing.T) {
	ctx := context.Background()
	store := &faultyCompatStore{
		memoryStore: newMemoryStore(),
		failID:      "plug-fail",
		panicID:     "plug-panic",
		corrupt:     []CorruptPluginRow{{PluginID: "plug-corrupt", Err: errors.New("bad manifest json")}},
	}
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")
	for _, id := range []string{"plug-a", "plug-fail", "plug-panic", "plug-b"} {
		installEnabledPlugin(t, svc, id)
	}

	hooks := &spyReconcileHooks{}
	res, err := svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("2.0.0"), hooks)
	if err != nil {
		t.Fatalf("boot reconcile must not return a fatal error for per-plugin failures: %v", err)
	}

	if !slices.Equal(res.DisabledIDs, []string{"plug-a", "plug-b"}) {
		t.Fatalf("healthy plugins must still be reconciled, DisabledIDs=%v", res.DisabledIDs)
	}
	failed := map[string]bool{}
	for _, e := range res.Errors {
		failed[e.PluginID] = true
	}
	for _, id := range []string{"plug-fail", "plug-panic", "plug-corrupt"} {
		if !failed[id] {
			t.Fatalf("expected a recorded error for %s, got %+v", id, res.Errors)
		}
	}
	if !slices.Equal(store.quarantined, []string{"plug-corrupt"}) || !slices.Equal(res.QuarantinedIDs, []string{"plug-corrupt"}) {
		t.Fatalf("corrupt plugin must be quarantined, store=%v result=%v", store.quarantined, res.QuarantinedIDs)
	}
}

func TestBootReconcileNeverTouchesNetwork(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, _ := NewService(store, &fakeBinder{})
	svc.SetCoreVersion("1.2.0")
	installEnabledPlugin(t, svc, "net-plug")
	if _, err := svc.SetPluginAutoUpdate(ctx, "net-plug", true); err != nil {
		t.Fatalf("SetPluginAutoUpdate: %v", err)
	}
	fetched := false
	hooks := &spyReconcileHooks{findUpdateFn: func(context.Context, PluginRecord, contracts.CoreContracts) ([]byte, string, bool, error) {
		fetched = true
		return nil, "", false, nil
	}}
	res, err := svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("2.0.0"), hooks)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility: %v", err)
	}
	if fetched {
		t.Fatal("boot reconcile must not call FindAndFetchCompatibleUpdate")
	}
	if !slices.Equal(res.AutoUpgradeCandidates, []string{"net-plug"}) {
		t.Fatalf("AutoUpgradeCandidates = %v", res.AutoUpgradeCandidates)
	}

	// A failing background fetch is collected, not fatal, and leaves the plugin disabled.
	hooks.findUpdateFn = func(context.Context, PluginRecord, contracts.CoreContracts) ([]byte, string, bool, error) {
		return nil, "", false, errors.New("catalog unreachable")
	}
	up := svc.AutoUpgradeIncompatible(ctx, contracts.CurrentCoreContracts("2.0.0"), hooks, res.AutoUpgradeCandidates, 0)
	if len(up.Errors) != 1 || up.Errors[0].PluginID != "net-plug" {
		t.Fatalf("expected one collected auto-upgrade error, got %+v", up.Errors)
	}
	p, _ := svc.GetPlugin(ctx, "net-plug")
	if p.Enabled || p.Status != StatusDisabledIncompatible {
		t.Fatalf("plugin must stay disabled_incompatible, got %+v", p)
	}
}
