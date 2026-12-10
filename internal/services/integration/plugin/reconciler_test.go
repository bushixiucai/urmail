package plugin

import (
	"context"
	"crypto/ed25519"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

type spyReconcileHooks struct {
	upsertedAlerts []string
	resolvedAlerts []string
	auditActions   []string
	changedPlugins []string
	findUpdateFn   func(ctx context.Context, pl PluginRecord, core contracts.CoreContracts) ([]byte, string, bool, error)
}

func (h *spyReconcileHooks) FindAndFetchCompatibleUpdate(ctx context.Context, pl PluginRecord, core contracts.CoreContracts) ([]byte, string, bool, error) {
	if h.findUpdateFn == nil {
		return nil, "", false, nil
	}
	return h.findUpdateFn(ctx, pl, core)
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
	archive := packV3TestArchive(t, `{"schema_version": 4,
		"id": "sec-filter",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0",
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

	v1Archive := packV3TestArchive(t, `{"schema_version": 4,
		"id": "perm-plugin",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0",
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
	v2Archive := packV3TestArchive(t, `{"schema_version": 5,
		"id": "perm-plugin",
		"version": "2.0.0",
		"compatibility": {"core_sdk": "^3.0.0",
			"host_abi": "^3.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=2.0.0"
		},
		"host_capabilities": ["core:api@1", "net:http@1"],
		"scopes": ["ops:read", "mail:send"],
		"allowed_hosts": ["api.example.com"],
		"providers": {"event_subscriptions":[{"event":"message.received.v1"}]},
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, v2Archive, true); err != nil {
		t.Fatalf("InstallPackage v2: %v", err)
	}
	p, _ := svc.GetPlugin(ctx, "perm-plugin")
	if p.Status != StatusPendingReapproval {
		t.Fatalf("expected pending_reapproval, got %s", p.Status)
	}
	if p.ActiveVersion != "1.0.0" || p.Enabled || p.Version != "2.0.0" {
		t.Fatalf("expanded package must stay staged after core cutover: active=%s enabled=%v available=%s",
			p.ActiveVersion, p.Enabled, p.Version)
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
	pA := packV3TestArchive(t, `{"schema_version": 5,
		"id": "plugin-a",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": [],

		"config_schema": {"type": "object"}
	}`)
	// Plugin B: only compatible with 1.x, AND has an older stored 2.0-compat package.
	pBv2 := packV3TestArchive(t, `{"schema_version": 5,
		"id": "plugin-b",
		"version": "2.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": [],

		"config_schema": {"type": "object"}
	}`)
	pBv1 := packV3TestArchive(t, `{"schema_version": 4,
		"id": "plugin-b",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {"type": "object"}
	}`)

	svc.SetCoreVersion("2.0.0")
	if _, err := svc.InstallPackage(ctx, pA, true); err != nil {
		t.Fatalf("InstallPackage pA: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, pBv2, true); err != nil {
		t.Fatalf("InstallPackage pBv2: %v", err)
	}
	svc.SetCoreVersion("1.2.0")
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

func packSignedV3TestArchive(t *testing.T, manifestJSON string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	b, _, _, err := PackArchive(PackageArchive{
		ManifestRaw: []byte(manifestJSON),
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	return b
}

func TestReconcileBootAutoUpgrade(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	if _, err := svc.AddTrustedPublisher(ctx, "partner-pub", pubB64, false); err != nil {
		t.Fatalf("AddTrustedPublisher: %v", err)
	}

	// 1. auto-plugin: auto_update=true, no permission expansion -> seamless auto-upgrade + restore.
	v1Auto := packSignedV3TestArchive(t, `{"schema_version": 4,
		"id": "auto-plugin",
		"version": "1.0.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": ["ops:read"],
		"events": [],
		"config_schema": {"type": "object"}
	}`, privKey)
	if _, err := svc.InstallPackage(ctx, v1Auto, false); err != nil {
		t.Fatalf("InstallPackage auto-plugin v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "auto-plugin", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin auto-plugin: %v", err)
	}
	if _, err := svc.SetPluginAutoUpdate(ctx, "auto-plugin", true); err != nil {
		t.Fatalf("SetPluginAutoUpdate auto-plugin: %v", err)
	}

	// 2. expand-plugin: auto_update=true, permission expansion -> pending_reapproval (never silently escalates).
	v1Expand := packSignedV3TestArchive(t, `{"schema_version": 4,
		"id": "expand-plugin",
		"version": "1.0.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": ["ops:read"],
		"events": [],
		"config_schema": {"type": "object"}
	}`, privKey)
	if _, err := svc.InstallPackage(ctx, v1Expand, false); err != nil {
		t.Fatalf("InstallPackage expand-plugin v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "expand-plugin", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin expand-plugin: %v", err)
	}
	if _, err := svc.SetPluginAutoUpdate(ctx, "expand-plugin", true); err != nil {
		t.Fatalf("SetPluginAutoUpdate expand-plugin: %v", err)
	}

	// 3. manual-plugin: auto_update=false -> disabled_incompatible without fetching update.
	v1Manual := packSignedV3TestArchive(t, `{"schema_version": 4,
		"id": "manual-plugin",
		"version": "1.0.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": ["ops:read"],
		"events": [],
		"config_schema": {"type": "object"}
	}`, privKey)
	if _, err := svc.InstallPackage(ctx, v1Manual, false); err != nil {
		t.Fatalf("InstallPackage manual-plugin v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "manual-plugin", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin manual-plugin: %v", err)
	}

	v2Auto := packSignedV3TestArchive(t, `{"schema_version": 5,
		"id": "auto-plugin",
		"version": "2.0.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": ">=2.0.0"},
		"scopes": ["ops:read"],

		"config_schema": {"type": "object"}
	}`, privKey)
	v2Expand := packSignedV3TestArchive(t, `{"schema_version": 5,
		"id": "expand-plugin",
		"version": "2.0.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": ">=2.0.0"},
		"scopes": ["ops:read", "mail:send"],

		"config_schema": {"type": "object"}
	}`, privKey)

	var fetchedIDs []string
	hooks := &spyReconcileHooks{
		findUpdateFn: func(_ context.Context, pl PluginRecord, _ contracts.CoreContracts) ([]byte, string, bool, error) {
			fetchedIDs = append(fetchedIDs, pl.ID)
			switch pl.ID {
			case "auto-plugin":
				return v2Auto, "2.0.0", true, nil
			case "expand-plugin":
				return v2Expand, "2.0.0", true, nil
			default:
				return nil, "", false, nil
			}
		},
	}

	core2 := contracts.CurrentCoreContracts("2.0.0")
	res, err := svc.ReconcileBootCompatibility(ctx, core2, hooks)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility: %v", err)
	}

	// The boot reconcile itself must never hit the network: no fetch, no auto-upgrade.
	if len(fetchedIDs) != 0 || len(res.AutoUpgraded) != 0 {
		t.Fatalf("boot reconcile must not auto-upgrade synchronously, fetched=%v upgraded=%v", fetchedIDs, res.AutoUpgraded)
	}
	if !slices.Equal(res.DisabledIDs, []string{"auto-plugin", "expand-plugin", "manual-plugin"}) {
		t.Fatalf("DisabledIDs = %v", res.DisabledIDs)
	}
	if !slices.Equal(res.AutoUpgradeCandidates, []string{"auto-plugin", "expand-plugin"}) {
		t.Fatalf("AutoUpgradeCandidates = %v, want [auto-plugin expand-plugin]", res.AutoUpgradeCandidates)
	}

	upRes := svc.AutoUpgradeIncompatible(ctx, core2, hooks, res.AutoUpgradeCandidates, 0)
	if len(upRes.Errors) != 0 {
		t.Fatalf("unexpected auto-upgrade errors: %+v", upRes.Errors)
	}
	if !slices.Equal(upRes.AutoUpgraded, []string{"auto-plugin"}) {
		t.Fatalf("AutoUpgraded = %v, want [auto-plugin]", upRes.AutoUpgraded)
	}
	if slices.Contains(fetchedIDs, "manual-plugin") {
		t.Fatalf("manual-plugin with auto_update=false should not fetch updates, fetched=%v", fetchedIDs)
	}

	autoRec, _ := svc.GetPlugin(ctx, "auto-plugin")
	if !autoRec.Enabled || autoRec.Status != StatusRunning || autoRec.Version != "2.0.0" {
		t.Fatalf("expected auto-plugin running v2.0.0, got %+v", autoRec)
	}
	if !slices.Contains(hooks.auditActions, "plugin.auto_upgraded:auto-plugin") {
		t.Fatalf("expected plugin.auto_upgraded audit log, got %v", hooks.auditActions)
	}

	expandRec, _ := svc.GetPlugin(ctx, "expand-plugin")
	if expandRec.Enabled || expandRec.Status != StatusPendingReapproval || expandRec.Version != "2.0.0" {
		t.Fatalf("expected expand-plugin pending_reapproval v2.0.0, got %+v", expandRec)
	}
	if !slices.Contains(hooks.upsertedAlerts, "plugin_pending_reapproval:expand-plugin") {
		t.Fatalf("expected plugin_pending_reapproval alert, got %v", hooks.upsertedAlerts)
	}
	if !slices.Contains(hooks.auditActions, "plugin.auto_upgrade_pending_reapproval:expand-plugin") {
		t.Fatalf("expected plugin.auto_upgrade_pending_reapproval audit log, got %v", hooks.auditActions)
	}

	manualRec, _ := svc.GetPlugin(ctx, "manual-plugin")
	if manualRec.Enabled || manualRec.Status != StatusDisabledIncompatible {
		t.Fatalf("expected manual-plugin disabled_incompatible, got %+v", manualRec)
	}
}
