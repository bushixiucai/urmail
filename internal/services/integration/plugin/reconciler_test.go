package plugin

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

type spyReconcileHooks struct {
	upsertedAlerts []string
	resolvedAlerts []string
	auditActions   []string
	changedPlugins []string
}

func (h *spyReconcileHooks) UpsertAlert(_ context.Context, alertKey, _, _ string, _ any) error {
	h.upsertedAlerts = append(h.upsertedAlerts, alertKey)
	return nil
}

func (h *spyReconcileHooks) ResolveAlert(_ context.Context, alertKey string) error {
	h.resolvedAlerts = append(h.resolvedAlerts, alertKey)
	return nil
}

func (h *spyReconcileHooks) WriteAuditLog(_ context.Context, action, targetID string, _ any) error {
	h.auditActions = append(h.auditActions, action+":"+targetID)
	return nil
}

func (h *spyReconcileHooks) OnPluginsChanged(_ context.Context, pluginIDs []string) error {
	h.changedPlugins = append(h.changedPlugins, pluginIDs...)
	return nil
}

func packV3TestArchive(t *testing.T, manifestJSON string) []byte {
	t.Helper()
	b, _, _, err := PackArchive(PackageArchive{
		ManifestRaw: []byte(manifestJSON),
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	return b
}

func TestReconcileBootCompatibilityAndDowngradeAutoRestore(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	// Install and enable a v3 plugin with a security_critical + fail-closed hook on smtp.inbound@1,
	// requiring urmail_version >=1.0.0 <2.0.0.
	archive := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "sec-filter",
		"version": "1.0.0",
		"compatibility": {
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0 <2.0.0"
		},
		"host_capabilities": ["core:api@1"],
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"hooks": [
			{
				"stage": "smtp.inbound@1",
				"priority": 10,
				"timeout_ms": 500,
				"fail_policy": "fail-closed",
				"security_critical": true
			}
		],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "sec-filter", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}

	// Simulate core upgrade to 2.0.0 -> plugin becomes incompatible, triggers D-E11 safe_mode.
	hooks := &spyReconcileHooks{}
	coreV2 := contracts.CurrentCoreContracts("2.0.0")
	res, err := svc.ReconcileBootCompatibility(ctx, coreV2, hooks)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility v2.0.0: %v", err)
	}
	if !reflect.DeepEqual(res.DisabledIDs, []string{"sec-filter"}) {
		t.Fatalf("DisabledIDs = %v, want [sec-filter]", res.DisabledIDs)
	}
	if !reflect.DeepEqual(res.SafeModeStages, []string{"smtp.inbound@1"}) {
		t.Fatalf("SafeModeStages = %v, want [smtp.inbound@1]", res.SafeModeStages)
	}
	if store.hookSyncEnabled["sec-filter"] {
		t.Fatal("expected hooks/subscriptions to be disabled")
	}

	p, err := svc.GetPlugin(ctx, "sec-filter")
	if err != nil {
		t.Fatalf("GetPlugin: %v", err)
	}
	if p.Status != StatusDisabledIncompatible || p.Enabled || !p.WasEnabledBeforeIncompat || p.CheckedCoreVersion != "2.0.0" {
		t.Fatalf("unexpected plugin state after disable: %+v", p)
	}

	safeModes, err := svc.ListHookStageSafeModes(ctx)
	if err != nil || len(safeModes) != 1 || safeModes[0].Stage != "smtp.inbound@1" {
		t.Fatalf("unexpected safeModes: %+v err=%v", safeModes, err)
	}
	if err := svc.AckHookStageSafeMode(ctx, "smtp.inbound@1", 42); err != nil {
		t.Fatalf("AckHookStageSafeMode: %v", err)
	}
	if err := svc.AckHookStageSafeMode(ctx, "nonexistent.stage@1", 42); !errors.Is(err, ErrSafeModeStageNotFound) {
		t.Fatalf("expected ErrSafeModeStageNotFound, got %v", err)
	}
	safeModes, _ = svc.ListHookStageSafeModes(ctx)
	if safeModes[0].AckedBy == nil || *safeModes[0].AckedBy != 42 {
		t.Fatalf("expected AckedBy=42, got %+v", safeModes[0])
	}

	if len(hooks.changedPlugins) != 1 || hooks.changedPlugins[0] != "sec-filter" {
		t.Fatalf("expected OnPluginsChanged for sec-filter, got %v", hooks.changedPlugins)
	}

	// Simulate core downgrade/rollback back to 1.2.0 -> auto-restores plugin and clears safe_mode.
	hooksRollback := &spyReconcileHooks{}
	coreV1 := contracts.CurrentCoreContracts("1.2.0")
	resRollback, err := svc.ReconcileBootCompatibility(ctx, coreV1, hooksRollback)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility rollback v1.2.0: %v", err)
	}
	if !reflect.DeepEqual(resRollback.RestoredIDs, []string{"sec-filter"}) {
		t.Fatalf("RestoredIDs = %v, want [sec-filter]", resRollback.RestoredIDs)
	}
	p, _ = svc.GetPlugin(ctx, "sec-filter")
	if p.Status != StatusRunning || !p.Enabled || p.WasEnabledBeforeIncompat || p.IncompatibleReason != nil {
		t.Fatalf("expected auto-restored running plugin, got %+v", p)
	}
	safeModes, _ = svc.ListHookStageSafeModes(ctx)
	if len(safeModes) != 0 {
		t.Fatalf("expected safe_mode cleared after auto-restore, got %+v", safeModes)
	}
	if len(hooksRollback.resolvedAlerts) == 0 {
		t.Fatal("expected alerts to be resolved on auto-restore")
	}
}

func TestRestorePluginAndPermissionDiffFlow(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	v1Archive := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "perm-plugin",
		"version": "1.0.0",
		"compatibility": {
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0 <2.0.0"
		},
		"host_capabilities": ["core:api@1"],
		"scopes": ["ops:read"],
		"allowed_hosts": ["api.example.com"],
		"events": ["message.received.v1"],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, v1Archive, true); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "perm-plugin", []string{"ops:read"}, []string{"api.example.com"}); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}

	// Upgrade core to 2.0.0 -> disables plugin.
	svc.SetCoreVersion("2.0.0")
	if _, err := svc.ReconcileBootCompatibility(ctx, svc.CoreContracts(), nil); err != nil {
		t.Fatalf("ReconcileBootCompatibility: %v", err)
	}

	// RestorePlugin while still incompatible must fail.
	if _, err := svc.RestorePlugin(ctx, "perm-plugin", false, nil, nil, nil); !errors.Is(err, ErrPluginIncompatible) {
		t.Fatalf("expected ErrPluginIncompatible, got %v", err)
	}

	// Install v2 package compatible with 2.0.0, with expanded scope ("mail:send").
	v2Archive := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "perm-plugin",
		"version": "2.0.0",
		"compatibility": {
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=2.0.0"
		},
		"host_capabilities": ["core:api@1", "net:http@1"],
		"scopes": ["ops:read", "mail:send"],
		"allowed_hosts": ["api.example.com"],
		"events": ["message.received.v1"],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, v2Archive, true); err != nil {
		t.Fatalf("InstallPackage v2: %v", err)
	}
	p, _ := svc.GetPlugin(ctx, "perm-plugin")
	if p.Status != StatusPendingReapproval {
		t.Fatalf("expected pending_reapproval, got %s", p.Status)
	}

	// RestorePlugin without approveExpanded=true must fail.
	if _, err := svc.RestorePlugin(ctx, "perm-plugin", false, nil, nil, nil); !errors.Is(err, ErrPluginNotApproved) {
		t.Fatalf("expected ErrPluginNotApproved, got %v", err)
	}

	// RestorePlugin with approveExpanded=true succeeds.
	restored, err := svc.RestorePlugin(ctx, "perm-plugin", true, []string{"ops:read", "mail:send"}, []string{"api.example.com"}, []string{"core:api@1", "net:http@1"})
	if err != nil {
		t.Fatalf("RestorePlugin approved: %v", err)
	}
	if restored.Status != StatusRunning || !restored.Enabled || restored.WasEnabledBeforeIncompat {
		t.Fatalf("unexpected restored state: %+v", restored)
	}
	if !reflect.DeepEqual(restored.ApprovedHostCapabilities, []string{"core:api@1", "net:http@1"}) {
		t.Fatalf("unexpected ApprovedHostCapabilities: %v", restored.ApprovedHostCapabilities)
	}
}

func TestUpgradePreflightCheck(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	// Plugin A: compatible with both 1.2.0 and 2.0.0.
	pA := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "plugin-a",
		"version": "1.0.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {"type": "object"}
	}`)
	// Plugin B: only compatible with 1.x, AND has an older stored 2.0-compat package.
	pBv2 := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "plugin-b",
		"version": "2.0.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {"type": "object"}
	}`)
	pBv1 := packV3TestArchive(t, `{
		"schema_version": 3,
		"id": "plugin-b",
		"version": "1.0.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {"type": "object"}
	}`)

	if _, err := svc.InstallPackage(ctx, pA, true); err != nil {
		t.Fatalf("InstallPackage pA: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, pBv2, true); err != nil {
		t.Fatalf("InstallPackage pBv2: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, pBv1, true); err != nil {
		t.Fatalf("InstallPackage pBv1: %v", err)
	}

	report, err := svc.UpgradePreflightCheck(ctx, contracts.CurrentCoreContracts("2.0.0"))
	if err != nil {
		t.Fatalf("UpgradePreflightCheck: %v", err)
	}
	if report.TargetVersion != "2.0.0" {
		t.Fatalf("TargetVersion = %q, want 2.0.0", report.TargetVersion)
	}
	if len(report.Compatible) != 1 || report.Compatible[0].PluginID != "plugin-a" {
		t.Fatalf("unexpected Compatible: %+v", report.Compatible)
	}
	if len(report.WillDisable) != 1 || report.WillDisable[0].PluginID != "plugin-b" {
		t.Fatalf("unexpected WillDisable: %+v", report.WillDisable)
	}
	if len(report.AvailableUpdates) != 1 || report.AvailableUpdates[0].AvailableVersion != "2.0.0" {
		t.Fatalf("unexpected AvailableUpdates: %+v", report.AvailableUpdates)
	}
}
