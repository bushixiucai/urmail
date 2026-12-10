package plugin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type pgPluginFixture struct {
	pool  *db.Pool
	store *PGStore
	svc   *Service
}

func newPGPluginFixture(t *testing.T) pgPluginFixture {
	t.Helper()
	platform := openMigratedPlatform(t)
	store := NewPGStore(platform.Pool)
	svc, err := NewService(store, &revokingBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")
	return pgPluginFixture{pool: platform, store: store, svc: svc}
}

// openMigratedPlatform builds an owned fixture at the latest migration through the
// historical-aware MigrateTo path (it provisions the retired roles old migrations reference).
func openMigratedPlatform(t *testing.T) *db.Pool {
	t.Helper()
	dsn := testdb.New(t)
	entries, err := fs.ReadDir(db.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	var latest uint
	for _, e := range entries {
		var n uint
		name := e.Name()
		if len(name) > 5 && name[4] == '_' {
			if _, scanErr := fmt.Sscanf(name, "%d", &n); scanErr == nil && n > latest {
				latest = n
			}
		}
	}
	if latest == 0 {
		t.Fatal("no migrations found")
	}
	testdb.MigrateTo(t, dsn, latest)
	platform, err := db.OpenPlatform(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	return platform
}

func pgPluginArchive(t *testing.T, id, version, publisher string) []byte {
	t.Helper()
	return packV3TestArchive(t, fmt.Sprintf(`{"schema_version": 4, 
		"id": %q,
		"version": %q,
		"publisher": %q,
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0 <2.0.0"},
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"hooks": [
			{"stage": "smtp.inbound@1", "priority": 10, "timeout_ms": 500},
			{"stage": "smtp.submission@1", "priority": 10, "timeout_ms": 500}
		],
		"config_schema": {"type": "object"}
	}`, id, version, publisher))
}

func (f pgPluginFixture) installEnabled(t *testing.T, id, publisher string) PluginRecord {
	t.Helper()
	ctx := context.Background()
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, id, "1.0.0", publisher), true); err != nil {
		t.Fatalf("InstallPackage %s: %v", id, err)
	}
	rec, err := f.svc.EnablePlugin(ctx, id, []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("EnablePlugin %s: %v", id, err)
	}
	return rec
}

func (f pgPluginFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', '1', true)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func (f pgPluginFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', '1', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// A single corrupt integration.plugins row must not stop boot reconcile or hide the
// healthy plugins (regression for "one bad plugin breaks core startup").
func TestPGBootReconcileSurvivesCorruptPluginRow(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	for _, id := range []string{"good-one", "bad-one", "good-two"} {
		f.installEnabled(t, id, "partner-pub")
	}
	f.exec(t, `UPDATE integration.plugins
		SET manifest = '{"id": 5, "scopes": "not-an-array"}'::jsonb,
		    approved_hooks = '{"unexpected": "object"}'::jsonb
		WHERE id = 'bad-one'`)

	plugins, err := f.store.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("ListPlugins must skip a corrupt row instead of failing: %v", err)
	}
	ids := make([]string, 0, len(plugins))
	for _, p := range plugins {
		ids = append(ids, p.ID)
	}
	if !slices.Equal(ids, []string{"good-one", "good-two"}) {
		t.Fatalf("ListPlugins = %v, want the two healthy plugins", ids)
	}
	var cpe *CorruptPluginRecordError
	if _, err := f.store.GetPlugin(ctx, "bad-one"); !errors.As(err, &cpe) || cpe.PluginID != "bad-one" {
		t.Fatalf("GetPlugin on a corrupt row must return CorruptPluginRecordError, got %v", err)
	}

	hooks := &spyReconcileHooks{}
	res, err := f.svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("1.2.0"), hooks)
	if err != nil {
		t.Fatalf("boot reconcile must not fail on a corrupt row: %v", err)
	}
	if !slices.Equal(res.QuarantinedIDs, []string{"bad-one"}) {
		t.Fatalf("QuarantinedIDs = %v, want [bad-one]", res.QuarantinedIDs)
	}
	if res.CheckedCount != 2 {
		t.Fatalf("CheckedCount = %d, want 2 healthy plugins", res.CheckedCount)
	}

	var enabled bool
	var status string
	if err := f.pool.QueryRow(ctx, `SELECT enabled, status FROM integration.plugins WHERE id = 'bad-one'`).Scan(&enabled, &status); err != nil {
		t.Fatal(err)
	}
	if enabled || status != StatusDisabledIncompatible {
		t.Fatalf("corrupt plugin must be quarantined, got enabled=%v status=%s", enabled, status)
	}
	for _, id := range []string{"good-one", "good-two"} {
		p, err := f.svc.GetPlugin(ctx, id)
		if err != nil || !p.Enabled || p.Status != StatusRunning {
			t.Fatalf("healthy plugin %s must be untouched, got %+v err=%v", id, p, err)
		}
	}

	// Idempotent: a second boot does not re-quarantine / notify again and still succeeds.
	res2, err := f.svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("1.2.0"), hooks)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if len(res2.Errors) == 0 {
		t.Fatal("corrupt row must still be reported in Errors on every boot")
	}

	// The core upgrade path keeps working for the healthy plugins next to the corrupt row.
	res3, err := f.svc.ReconcileBootCompatibility(ctx, contracts.CurrentCoreContracts("2.0.0"), hooks)
	if err != nil {
		t.Fatalf("reconcile after core upgrade: %v", err)
	}
	if !slices.Equal(res3.DisabledIDs, []string{"good-one", "good-two"}) {
		t.Fatalf("DisabledIDs = %v, want healthy plugins handled", res3.DisabledIDs)
	}
}

func TestPGGetPluginByClientID(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	rec := f.installEnabled(t, "by-client", "partner-pub")
	f.installEnabled(t, "other-client", "partner-pub")
	if rec.OAuthClientID == "" {
		t.Fatal("expected oauth client id")
	}
	got, err := f.svc.GetPluginByClientID(ctx, rec.OAuthClientID)
	if err != nil || got.ID != "by-client" {
		t.Fatalf("GetPluginByClientID = %+v err=%v", got, err)
	}
	if _, err := f.svc.GetPluginByClientID(ctx, "nope"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("unknown client must be ErrPluginNotFound, got %v", err)
	}
	if _, err := f.svc.GetPluginByClientID(ctx, ""); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("empty client must be ErrPluginNotFound, got %v", err)
	}
}

func TestPGHookTablesOnlyHoldApprovedHooks(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "hook-pg", "1.0.0", "partner-pub"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	rec, err := f.svc.EnablePluginWithOptions(ctx, "hook-pg", EnablePluginOptions{
		ApprovedScopes: []string{"ops:read"},
		ApprovedHooks:  []HookManifest{{Stage: "smtp.inbound@1"}},
	})
	if err != nil {
		t.Fatalf("EnablePluginWithOptions: %v", err)
	}
	if len(rec.ApprovedHooks) != 1 {
		t.Fatalf("approved hooks = %+v", rec.ApprovedHooks)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_hooks WHERE plugin_id = 'hook-pg'`); n != 1 {
		t.Fatalf("plugin_hooks must only hold the approved stage, got %d rows", n)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_hooks WHERE plugin_id = 'hook-pg' AND stage = 'smtp.submission@1'`); n != 0 {
		t.Fatal("unapproved stage must not be registered")
	}

	// A live upgrade (no permission expansion) re-syncs from the approved list, not the manifest.
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "hook-pg", "1.1.0", "partner-pub"), true); err != nil {
		t.Fatalf("InstallPackage upgrade: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_hooks WHERE plugin_id = 'hook-pg' AND stage = 'smtp.submission@1'`); n != 0 {
		t.Fatal("upgrade must not register a hook the operator never approved")
	}

	// Disable keeps rows but inactive.
	if _, err := f.svc.DisablePlugin(ctx, "hook-pg"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_hooks WHERE plugin_id = 'hook-pg' AND enabled`); n != 0 {
		t.Fatal("disabled plugin must have no active hooks")
	}
}

func TestPGUninstallCleansPluginOwnedRowsAndRevokesClient(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	binder := f.svc.binder.(*revokingBinder)
	rec := f.installEnabled(t, "clean-me", "partner-pub")
	f.installEnabled(t, "keep-me", "partner-pub")

	for _, id := range []string{"clean-me", "keep-me"} {
		f.exec(t, `INSERT INTO integration.plugin_account_links (tenant_id, plugin_id, mailbox_id, external_subject) VALUES (1, $1, 7, 'ext-1')`, id)
		f.exec(t, `INSERT INTO integration.plugin_bind_tokens (token_hash, tenant_id, plugin_id, mailbox_id, expires_at) VALUES ('th-'||$1::text, 1, $1, 7, now() + interval '5 minutes')`, id)
		f.exec(t, `INSERT INTO integration.plugin_kv (plugin_id, key, value) VALUES ($1, 'keep', '\x01'), ($1, '_bind_secret:abc', '\x02')`, id)
		f.exec(t, `INSERT INTO identity.approval_challenges (id, tenant_id, plugin_id, token_hash, expires_at) VALUES ('ch-'||$1::text, 1, $1, 'x', now() + interval '1 minute')`, id)
	}

	if err := f.svc.UninstallPluginWithOptions(ctx, "clean-me", UninstallOptions{PurgeData: false}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM integration.plugin_account_links WHERE plugin_id = $1`,
		`SELECT count(*) FROM integration.plugin_bind_tokens WHERE plugin_id = $1`,
		`SELECT count(*) FROM integration.plugin_event_subscriptions WHERE plugin_id = $1`,
		`SELECT count(*) FROM identity.approval_challenges WHERE plugin_id = $1`,
		`SELECT count(*) FROM integration.plugin_kv WHERE plugin_id = $1 AND key LIKE '\_bind\_secret:%'`,
	} {
		if n := f.count(t, q, "clean-me"); n != 0 {
			t.Fatalf("expected %q to be empty after uninstall, got %d", q, n)
		}
		if n := f.count(t, q, "keep-me"); n == 0 {
			t.Fatalf("uninstall of one plugin must not touch another plugin's rows: %q", q)
		}
	}
	// Non-purge keeps ordinary KV for a same-publisher reinstall (existing contract).
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_kv WHERE plugin_id = 'clean-me' AND key = 'keep'`); n != 1 {
		t.Fatalf("non-purge uninstall must preserve plain KV, got %d", n)
	}
	if !slices.Contains(binder.revoked, rec.OAuthClientID) {
		t.Fatalf("uninstall must revoke the plugin oauth client %q, revoked=%v", rec.OAuthClientID, binder.revoked)
	}

	if err := f.svc.UninstallPluginWithOptions(ctx, "keep-me", UninstallOptions{PurgeData: true}); err != nil {
		t.Fatalf("Uninstall purge: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_kv WHERE plugin_id = 'keep-me'`); n != 0 {
		t.Fatalf("purge must delete all KV, got %d", n)
	}
}

func TestPGPublisherOwnershipAndPreservedData(t *testing.T) {
	f := newPGPluginFixture(t)
	ctx := context.Background()
	f.installEnabled(t, "owned-plug", "partner-pub")

	// 1. A different publisher cannot overwrite an installed plugin id.
	if _, err := f.store.SavePackage(ctx, PackageRecord{
		PluginID: "owned-plug", Version: "2.0.0", Digest: "d", Publisher: "evil-pub",
		Manifest: Manifest{ID: "owned-plug", Version: "2.0.0", SchemaVersion: 4, Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"}},
	}); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("expected ErrPublisherMismatch from the store, got %v", err)
	}

	// 2. Same version with different bytes is rejected.
	if _, err := f.store.SavePackage(ctx, PackageRecord{
		PluginID: "owned-plug", Version: "1.0.0", Digest: "different-digest", Publisher: "partner-pub",
		Manifest: Manifest{ID: "owned-plug", Version: "1.0.0", SchemaVersion: 4, Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"}},
	}); !errors.Is(err, ErrPackageDigestConflict) {
		t.Fatalf("expected ErrPackageDigestConflict, got %v", err)
	}

	// 3. Preserved config is only restored for the publisher that owned it.
	if err := f.store.SetConfigEncryptedV2(ctx, "owned-plug", "sealed-owner-secret"); err != nil {
		t.Fatalf("SetConfigEncryptedV2: %v", err)
	}
	f.exec(t, `INSERT INTO integration.plugin_kv (plugin_id, key, value) VALUES ('owned-plug', 'owner-data', '\x01')`)
	if err := f.svc.UninstallPluginWithOptions(ctx, "owned-plug", UninstallOptions{PurgeData: false}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "owned-plug", "3.0.0", "evil-pub"), true); err != nil {
		t.Fatalf("reinstall by another publisher after uninstall is a fresh install: %v", err)
	}
	if cfg, err := f.store.GetConfigEncryptedV2(ctx, "owned-plug"); err != nil || cfg != "" {
		t.Fatalf("a different publisher must not inherit preserved config, got %q err=%v", cfg, err)
	}
	if n := f.count(t, `SELECT count(*) FROM integration.plugin_kv WHERE plugin_id = 'owned-plug'`); n != 0 {
		t.Fatalf("a different publisher must not inherit preserved KV, got %d rows", n)
	}

	// 4. The original publisher gets its config back.
	f.installEnabled(t, "restore-plug", "partner-pub")
	if err := f.store.SetConfigEncryptedV2(ctx, "restore-plug", "sealed-restore"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.UninstallPluginWithOptions(ctx, "restore-plug", UninstallOptions{PurgeData: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.InstallPackage(ctx, pgPluginArchive(t, "restore-plug", "1.0.0", "partner-pub"), true); err != nil {
		t.Fatalf("same publisher reinstall: %v", err)
	}
	if cfg, err := f.store.GetConfigEncryptedV2(ctx, "restore-plug"); err != nil || cfg != "sealed-restore" {
		t.Fatalf("same publisher must get its config back, got %q err=%v", cfg, err)
	}
}
