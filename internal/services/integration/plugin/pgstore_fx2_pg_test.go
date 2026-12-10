package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func (f pgPluginFixture) publisherOf(t *testing.T, id string) string {
	t.Helper()
	var pub string
	if err := f.pool.QueryRow(context.Background(), `SELECT publisher FROM integration.plugins WHERE id = $1`, id).Scan(&pub); err != nil {
		t.Fatalf("read publisher of %s: %v", id, err)
	}
	return pub
}

// M4: an explicit "approve zero hooks" decision survives disable + enable without a
// list on the real store (it must not silently become approve-all).
func TestPGExplicitEmptyHookApprovalSurvivesReEnable(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "zero-hooks", "1.0.0", "partner-pub"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	if _, err := f.svc.EnablePluginWithOptions(ctx, "zero-hooks", EnablePluginOptions{
		ApprovedScopes:       []string{"ops:read"},
		ApprovedHooks:        []HookManifest{},
		ApprovedBackendHooks: []BackendHookManifest{},
	}); err != nil {
		t.Fatalf("enable with empty approvals: %v", err)
	}
	if _, err := f.svc.DisablePlugin(ctx, "zero-hooks"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	again, err := f.svc.EnablePlugin(ctx, "zero-hooks", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if len(again.ApprovedHooks) != 0 {
		t.Fatalf("re-enable without a list widened approve-zero to %+v", again.ApprovedHooks)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_hooks WHERE plugin_id = 'zero-hooks'`); n != 0 {
		t.Fatalf("no hook may be registered for an approve-zero plugin, got %d", n)
	}
	rec, err := f.svc.GetPlugin(ctx, "zero-hooks")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.HookApprovalRecorded {
		t.Fatal("hook_approval_recorded must be true after an operator approval")
	}

	// A first-time enable without a list on a different plugin still approves every declared hook.
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "all-hooks", "1.0.0", "partner-pub"), true); err != nil {
		t.Fatal(err)
	}
	all, err := f.svc.EnablePlugin(ctx, "all-hooks", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.ApprovedHooks) != 2 {
		t.Fatalf("first-time enable must approve all declared hooks, got %+v", all.ApprovedHooks)
	}
}

// M5: rollback validates the package publisher against the plugin's current publisher.
func TestPGRollbackRejectsForeignPublisherPackage(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	f.installEnabled(t, "rb-plug", "partner-pub")
	// A package row from another publisher (e.g. left behind by an earlier owner).
	f.exec(t, `INSERT INTO integration.plugin_packages (plugin_id, version, digest, package_bytes, signature, publisher, manifest)
		VALUES ('rb-plug', '0.9.0', 'sha256:foreign', '\x00', 'sig', 'evil-pub', '{}'::jsonb)`)
	if _, err := f.store.RollbackPlugin(ctx, "rb-plug", "0.9.0"); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("store rollback to a foreign publisher's package must fail with ErrPublisherMismatch, got %v", err)
	}
	if _, err := f.svc.RollbackPlugin(ctx, "rb-plug", "0.9.0"); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("service rollback to a foreign publisher's package must fail with ErrPublisherMismatch, got %v", err)
	}
	if got := f.publisherOf(t, "rb-plug"); got != "partner-pub" {
		t.Fatalf("publisher must not change, got %q", got)
	}
}

// M5: a legacy plugin with an empty publisher is claimed exactly once; a non-empty
// publisher can never change afterwards.
func TestPGLegacyEmptyPublisherCanBeClaimedOnce(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	f.installEnabled(t, "legacy-plug", "partner-pub")
	f.exec(t, `UPDATE integration.plugins SET publisher = '' WHERE id = 'legacy-plug'`)

	// An unsigned (developer) install is never allowed to claim a legacy plugin.
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "legacy-plug", "1.0.5", "partner-pub"), true); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("an unsigned install must not claim a legacy plugin, got %v", err)
	}
	if got := f.publisherOf(t, "legacy-plug"); got != "" {
		t.Fatalf("legacy publisher must stay empty after a rejected claim, got %q", got)
	}

	// A trusted publisher whose signature verifies claims the legacy row exactly once;
	// the claim is reported to the caller for auditing.
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddTrustedPublisher(ctx, "partner-pub", pubB64, false); err != nil {
		t.Fatalf("AddTrustedPublisher: %v", err)
	}
	signed := func(version string) []byte {
		b, _, _, packErr := PackArchive(PackageArchive{
			ManifestRaw: []byte(fmt.Sprintf(`{"schema_version": 4, "id": "legacy-plug", "version": %q, "publisher": "partner-pub",
				"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
				"scopes": ["ops:read"], "config_schema": {"type": "object"}}`, version)),
			WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
		}, priv)
		if packErr != nil {
			t.Fatalf("PackArchive: %v", packErr)
		}
		return b
	}
	pkg, err := f.svc.InstallPackage(ctx, signed("1.1.0"), false)
	if err != nil {
		t.Fatalf("claiming a legacy plugin: %v", err)
	}
	if !pkg.PublisherClaimed {
		t.Fatal("PackageRecord.PublisherClaimed must be set so the caller can audit the claim")
	}
	if got := f.publisherOf(t, "legacy-plug"); got != "partner-pub" {
		t.Fatalf("publisher after claim = %q, want partner-pub", got)
	}
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "legacy-plug", "1.2.0", "evil-pub"), true); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("a claimed plugin must reject another publisher, got %v", err)
	}
	if got := f.publisherOf(t, "legacy-plug"); got != "partner-pub" {
		t.Fatalf("publisher must never change once set, got %q", got)
	}
	again, err := f.svc.InstallPackage(ctx, signed("1.3.0"), false)
	if err != nil {
		t.Fatalf("same-publisher upgrade: %v", err)
	}
	if again.PublisherClaimed {
		t.Fatal("a second install by the owner is not a claim")
	}

	// The store itself refuses to adopt an empty-publisher row unless the service asked for the claim.
	f.installEnabled(t, "legacy-two", "partner-pub")
	f.exec(t, `UPDATE integration.plugins SET publisher = '' WHERE id = 'legacy-two'`)
	if _, err := f.store.SavePackage(ctx, PackageRecord{
		PluginID: "legacy-two", Version: "2.0.0", Digest: "d2", Publisher: "evil-pub",
		Manifest: Manifest{ID: "legacy-two", Version: "2.0.0", SchemaVersion: 4, Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"}},
	}); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("store must not claim a legacy plugin without ClaimLegacyOwner, got %v", err)
	}
}

// M5: SavePackage serializes on the plugin id, so two publishers racing to create the
// same new plugin id cannot both win and the package rows agree with the plugin owner.
func TestPGConcurrentSavePackageFirstPublisherWins(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	mk := func(pub string) PackageRecord {
		return PackageRecord{
			PluginID: "race-plug", Version: "1.0.0", Digest: "sha256:" + pub, Publisher: pub,
			PackageBytes: []byte("x"), Signature: "s",
			Manifest: Manifest{ID: "race-plug", Version: "1.0.0", SchemaVersion: 4, Publisher: pub, Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"}},
		}
	}
	pubs := []string{"pub-a", "pub-b", "pub-a", "pub-b"}
	errs := make([]error, len(pubs))
	var wg sync.WaitGroup
	for i, pub := range pubs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.store.SavePackage(ctx, mk(pub))
		}()
	}
	wg.Wait()
	owner := f.publisherOf(t, "race-plug")
	if owner != "pub-a" && owner != "pub-b" {
		t.Fatalf("unexpected owner %q", owner)
	}
	for i, pub := range pubs {
		switch {
		case pub == owner && errs[i] != nil && !errors.Is(errs[i], ErrPackageDigestConflict):
			t.Fatalf("owner %s save %d failed: %v", pub, i, errs[i])
		case pub != owner && !errors.Is(errs[i], ErrPublisherMismatch):
			t.Fatalf("non-owner %s save %d must fail with ErrPublisherMismatch, got %v", pub, i, errs[i])
		}
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_packages WHERE plugin_id = 'race-plug' AND publisher <> $1`, owner); n != 0 {
		t.Fatalf("package rows of a non-owner must not exist, got %d", n)
	}
}

// M5: a purging uninstall removes the stored packages so a different publisher can
// neither roll back to nor inherit them; a non-purging uninstall keeps them for a
// same-publisher reinstall.
func TestPGUninstallPurgeRemovesStoredPackages(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	f.installEnabled(t, "purge-pk", "partner-pub")
	f.installEnabled(t, "keep-pk", "partner-pub")
	if err := f.svc.UninstallPluginWithOptions(ctx, "keep-pk", UninstallOptions{PurgeData: false}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.UninstallPluginWithOptions(ctx, "purge-pk", UninstallOptions{PurgeData: true}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_packages WHERE plugin_id = 'purge-pk'`); n != 0 {
		t.Fatalf("purge must delete stored packages, got %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_packages WHERE plugin_id = 'keep-pk'`); n == 0 {
		t.Fatal("non-purge uninstall keeps packages for a same-publisher reinstall")
	}
	// A different publisher installing over leftover packages of a removed plugin
	// drops the previous owner's rows instead of mixing them.
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "keep-pk", "5.0.0", "evil-pub"), true); err != nil {
		t.Fatalf("fresh install by another publisher: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_packages WHERE plugin_id = 'keep-pk' AND publisher = 'partner-pub'`); n != 0 {
		t.Fatalf("old owner's packages must not survive a foreign fresh install, got %d", n)
	}
}

// M6: quarantining a corrupt row remembers it was enabled, so boot reconcile restores
// it after the data is repaired; a corrupt row never blocks the safe-mode cleanup.
func TestPGQuarantineKeepsEnabledStateAndRestoresAfterRepair(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	f.installEnabled(t, "fix-me", "partner-pub")
	f.installEnabled(t, "was-off", "partner-pub")
	if _, err := f.svc.DisablePlugin(ctx, "was-off"); err != nil {
		t.Fatal(err)
	}

	var manifest, approvedHooks []byte
	if err := f.pool.QueryRow(ctx, `SELECT manifest::text, approved_hooks::text FROM integration.plugins WHERE id = 'fix-me'`).Scan(&manifest, &approvedHooks); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE integration.plugins SET manifest = '{"id": 5, "scopes": "x"}'::jsonb WHERE id IN ('fix-me', 'was-off')`)

	// A stage in safe mode that no readable plugin blocks must be cleared even though
	// corrupt rows exist.
	if err := f.store.UpsertHookStageSafeMode(ctx, "smtp.inbound@1", []byte(`{"plugin_id":"gone"}`)); err != nil {
		t.Fatal(err)
	}

	hooks := &spyReconcileHooks{}
	core := contracts.CurrentCoreContracts("1.2.0")
	res, err := f.svc.ReconcileBootCompatibility(ctx, core, hooks)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if !slices.Contains(res.QuarantinedIDs, "fix-me") {
		t.Fatalf("fix-me must be quarantined, got %v", res.QuarantinedIDs)
	}
	for _, e := range res.Errors {
		if e.Step == "clear_safe_modes" {
			t.Fatalf("a corrupt row must not break the safe-mode cleanup: %+v", e)
		}
	}
	stages, err := f.svc.ListHookStageSafeModes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stages) != 0 {
		t.Fatalf("unused safe-mode stage must be cleared, got %+v", stages)
	}

	var enabled, was bool
	var status string
	for _, tc := range []struct {
		id      string
		wantWas bool
	}{{"fix-me", true}, {"was-off", false}} {
		if err := f.pool.QueryRow(ctx, `SELECT enabled, status, COALESCE(was_enabled_before_incompat,false) FROM integration.plugins WHERE id = $1`, tc.id).Scan(&enabled, &status, &was); err != nil {
			t.Fatal(err)
		}
		if enabled || status != StatusDisabledIncompatible || was != tc.wantWas {
			t.Fatalf("%s after quarantine: enabled=%v status=%s was_enabled_before_incompat=%v (want was=%v)", tc.id, enabled, status, was, tc.wantWas)
		}
	}

	// A second boot on still-corrupt data must not lose the remembered state.
	if _, err := f.svc.ReconcileBootCompatibility(ctx, core, hooks); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(was_enabled_before_incompat,false) FROM integration.plugins WHERE id = 'fix-me'`).Scan(&was); err != nil || !was {
		t.Fatalf("second quarantine must keep was_enabled_before_incompat, got %v err=%v", was, err)
	}

	// Data repair: the next boot restores only the plugin that was enabled.
	f.exec(t, `UPDATE integration.plugins SET manifest = $2::jsonb, approved_hooks = $3::jsonb WHERE id = $1`, "fix-me", string(manifest), string(approvedHooks))
	f.exec(t, `UPDATE integration.plugins SET manifest = $2::jsonb WHERE id = $1`, "was-off", string(manifest))
	res2, err := f.svc.ReconcileBootCompatibility(ctx, core, hooks)
	if err != nil {
		t.Fatalf("reconcile after repair: %v", err)
	}
	if !slices.Contains(res2.RestoredIDs, "fix-me") {
		t.Fatalf("repaired plugin that was enabled must be restored, got %+v", res2)
	}
	if slices.Contains(res2.RestoredIDs, "was-off") {
		t.Fatalf("a plugin that was disabled before quarantine must stay disabled, got %+v", res2)
	}
	if err := f.pool.QueryRow(ctx, `SELECT enabled, status FROM integration.plugins WHERE id = 'fix-me'`).Scan(&enabled, &status); err != nil {
		t.Fatal(err)
	}
	if !enabled || status != StatusRunning {
		t.Fatalf("fix-me after repair: enabled=%v status=%s", enabled, status)
	}
}
