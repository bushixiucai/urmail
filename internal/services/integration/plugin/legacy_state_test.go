package plugin

import (
	"context"
	"reflect"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// TestBootReconcileDisablesLegacySchemaRow pins the storage-side contract of the
// one-shot removal of the old manifest schemas: an enabled row whose stored
// manifest is not schema_version 4 is not rewritten, it is disabled as
// incompatible with a manifest_schema failed contract (and can be restored once
// a v4 release is installed).
func TestBootReconcileDisablesLegacySchemaRow(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")
	installEnabledPlugin(t, svc, "legacy-row")
	installEnabledPlugin(t, svc, "modern-row")

	store.mu.Lock()
	rec := store.plugins["legacy-row"]
	rec.Manifest.SchemaVersion = 3
	store.plugins["legacy-row"] = rec
	store.mu.Unlock()

	res, err := svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("1.2.0"), &spyReconcileHooks{})
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility: %v", err)
	}
	if !reflect.DeepEqual(res.DisabledIDs, []string{"legacy-row"}) {
		t.Fatalf("only the legacy-schema row must be disabled, got %v", res.DisabledIDs)
	}
	p, err := svc.GetPlugin(ctx, "legacy-row")
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusDisabledIncompatible || p.Enabled || p.IncompatibleReason == nil {
		t.Fatalf("unexpected legacy row state: %+v", p)
	}
	found := false
	for _, f := range p.IncompatibleReason.FailedContracts {
		if f.Kind == "manifest_schema" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a manifest_schema failed contract, got %+v", p.IncompatibleReason.FailedContracts)
	}
	modern, _ := svc.GetPlugin(ctx, "modern-row")
	if !modern.Enabled || modern.Status != StatusRunning {
		t.Fatalf("a v4 row must stay enabled, got %+v", modern)
	}
}

// TestApprovedPermissionSnapshotUsesStoredApprovalsOnly guards the removal of the
// read-side host-capability fallback: the snapshot of an operator-approved plugin
// is exactly what the approved_* columns hold (migration 0211 backfills the legacy
// empty approved_host_capabilities), and backend hooks are an explicit field.
func TestApprovedPermissionSnapshotUsesStoredApprovalsOnly(t *testing.T) {
	p := PluginRecord{
		ApprovedByOperator:       true,
		ApprovedScopes:           []string{"ops:read"},
		ApprovedHosts:            []string{"api.example.com"},
		ApprovedHostCapabilities: nil,
		ApprovedHooks:            []HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500}},
		ApprovedBackendHooks:     []BackendHookManifest{{Hook: "mail.message.render_meta", Type: "filter", Priority: 20}},
		Manifest: Manifest{
			HostCapabilities: []string{"core:api@1"},
			Routes:           []RouteManifest{{Path: "/app", Kind: RouteKindStatic, Auth: RouteAuthPublic}},
		},
	}
	snap := ApprovedPermissionSnapshot(p)
	if len(snap.HostCapabilities) != 0 {
		t.Fatalf("no host capability may be inferred from the manifest, got %v", snap.HostCapabilities)
	}
	if len(snap.Hooks) != 1 || snap.Hooks[0].Stage != "smtp.inbound@1" {
		t.Fatalf("stage hooks = %+v", snap.Hooks)
	}
	if len(snap.BackendHooks) != 1 || snap.BackendHooks[0].Hook != "mail.message.render_meta" ||
		snap.BackendHooks[0].Type != "filter" || snap.BackendHooks[0].TimeoutMS != DefaultBackendHookTimeoutMS {
		t.Fatalf("backend hooks must be an explicit normalized field, got %+v", snap.BackendHooks)
	}
	if !reflect.DeepEqual(snap.Routes, []string{"/app"}) {
		t.Fatalf("routes = %v", snap.Routes)
	}

	// After the 0211 backfill the column carries the approval and the snapshot follows it.
	p.ApprovedHostCapabilities = []string{"core:api@1"}
	if got := ApprovedPermissionSnapshot(p).HostCapabilities; !reflect.DeepEqual(got, []string{"core:api@1"}) {
		t.Fatalf("snapshot must follow the approved column, got %v", got)
	}

	// A backfilled approval makes the official 3.1.0 manifest of a plugin whose
	// column used to be empty a non-expansion.
	next := Manifest{HostCapabilities: []string{"core:api@1"}, Routes: p.Manifest.Routes}
	diff := contracts.ComputePermissionDiff(ApprovedPermissionSnapshot(p), next.PermissionSnapshot())
	if len(diff.AddedHostCapabilities) != 0 {
		t.Fatalf("unexpected host capability expansion: %+v", diff)
	}
}
