package plugin

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/testdb"
)

// TestPGMigration0209To0211TwoPhase exercises migrations 0209-0211 on a database that
// holds legacy-shaped rows: it checks the approved_host_capabilities backfill (and its
// equivalence with the removed read-side fallback), the hook approval marker, the
// builtin-vellum residue clean-up of 0210, and that 0211 only relaxes
// integration.themes.theme_type (the old binary keeps working), then walks
// down -> up to prove the chain is reversible and idempotent.
func TestPGMigration0209To0211TwoPhase(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	// Migration 0074 retires urmail_roundcube and 0179 still references it, so the
	// historical chain is applied in two steps: MigrateTo re-creates the inert
	// placeholder role before the second one.
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 208)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	insertPlugin := func(id string, approved bool, caps []string, manifest string) {
		mustExec(`INSERT INTO integration.plugins (id, version, image_digest, manifest, approved_by_operator, approved_host_capabilities)
		          VALUES ($1, '1.0.0', 'sha256:' || repeat('a', 64), $2::jsonb, $3, $4)`, id, manifest, approved, caps)
	}
	// Approved by the operator before 0189 added the column: empty approval.
	insertPlugin("legacy-approved", true, []string{}, `{"schema_version":4,"host_capabilities":["core:kv@1","net:http@1","core:kv@1","core:api@1"]}`)
	// Already carries an explicit approval: must stay untouched.
	insertPlugin("explicit-approved", true, []string{"core:kv@1"}, `{"schema_version":4,"host_capabilities":["core:api@1","core:kv@1"]}`)
	// Never approved: no backfill, no approval marker.
	insertPlugin("not-approved", false, []string{}, `{"schema_version":4,"host_capabilities":["core:api@1"]}`)
	// Approved but the manifest declares nothing: stays empty.
	insertPlugin("no-caps", true, []string{}, `{"schema_version":4}`)
	// Malformed host_capabilities (not an array) must not abort the migration.
	insertPlugin("caps-not-array", true, []string{}, `{"schema_version":4,"host_capabilities":"oops"}`)

	// Theme data left behind by an old binary: a legacy builtin-vellum row, its
	// appearance assignment/options, plus a manifest that still carries theme_type.
	mustExec(`INSERT INTO integration.themes (id, theme_type, active_version, publisher, manifest, is_builtin, status)
	          VALUES ('builtin-vellum', 'theme', '1.0.0', 'urmail-official',
	                  '{"schema_version":2,"id":"builtin-vellum","name":"Vellum","theme_type":"skin"}'::jsonb, true, 'active')
	          ON CONFLICT (id) DO NOTHING`)
	mustExec(`UPDATE integration.themes SET manifest = manifest || '{"theme_type":"skin"}'::jsonb WHERE id = 'builtin-default'`)
	mustExec(`INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, draft_theme_id, user_choice_theme_ids)
	          VALUES ('platform', NULL, 'builtin-vellum', 'builtin-vellum', ARRAY['builtin-vellum','other'])
	          ON CONFLICT DO NOTHING`)

	testdb.MigrateTo(t, dsn, 211)

	// --- 0209: hook approval marker.
	marker := func(id string) bool {
		t.Helper()
		var v bool
		if err := conn.QueryRow(ctx, `SELECT hook_approval_recorded FROM integration.plugins WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	for id, want := range map[string]bool{
		"legacy-approved": true, "explicit-approved": true, "no-caps": true, "caps-not-array": true, "not-approved": false,
	} {
		if got := marker(id); got != want {
			t.Fatalf("%s: hook_approval_recorded = %v, want %v", id, got, want)
		}
	}

	// --- 0211: approved_host_capabilities backfill.
	caps := func(id string) []string {
		t.Helper()
		var out []string
		if err := conn.QueryRow(ctx, `SELECT approved_host_capabilities FROM integration.plugins WHERE id = $1`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// Equivalence with the removed fallback for schema-4 rows: the manifest's
	// host_capabilities, de-duplicated, in declaration order.
	if got, want := caps("legacy-approved"), []string{"core:kv@1", "net:http@1", "core:api@1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy-approved: approved_host_capabilities = %v, want %v", got, want)
	}
	if got, want := caps("explicit-approved"), []string{"core:kv@1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit-approved must stay untouched, got %v", got)
	}
	for _, id := range []string{"not-approved", "no-caps", "caps-not-array"} {
		if got := caps(id); len(got) != 0 {
			t.Fatalf("%s: approved_host_capabilities = %v, want empty", id, got)
		}
	}

	// The backfilled value must equal what the removed fallback computed for the
	// same manifest, observed through the application's own snapshot rules.
	var raw []byte
	if err := conn.QueryRow(ctx, `SELECT manifest FROM integration.plugins WHERE id = 'legacy-approved'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := m.UnmarshalJSON(raw); err != nil {
		t.Fatal(err)
	}
	if got := caps("legacy-approved"); !sameStringSet(got, m.HostCapabilities) {
		t.Fatalf("backfill %v != manifest fallback %v", got, m.HostCapabilities)
	}

	// --- 0210: builtin-vellum residue is gone and re-pointed at builtin-default.
	var vellumThemes, vellumSettings int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM integration.themes WHERE id = 'builtin-vellum'`).Scan(&vellumThemes); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM integration.appearance_settings
		WHERE theme_id = 'builtin-vellum' OR draft_theme_id = 'builtin-vellum' OR 'builtin-vellum' = ANY(user_choice_theme_ids)`).Scan(&vellumSettings); err != nil {
		t.Fatal(err)
	}
	if vellumThemes != 0 || vellumSettings != 0 {
		t.Fatalf("builtin-vellum residue left: themes=%d settings=%d", vellumThemes, vellumSettings)
	}
	var settingsTheme string
	if err := conn.QueryRow(ctx, `SELECT theme_id FROM integration.appearance_settings WHERE scope = 'platform'`).Scan(&settingsTheme); err != nil {
		t.Fatal(err)
	}
	if settingsTheme != "builtin-default" {
		t.Fatalf("platform theme_id = %q, want builtin-default", settingsTheme)
	}

	// --- 0211 phase 1: theme_type column is relaxed, NOT dropped, and keys survive.
	var isNullable, colDefault string
	if err := conn.QueryRow(ctx, `SELECT is_nullable, COALESCE(column_default, '') FROM information_schema.columns
		WHERE table_schema = 'integration' AND table_name = 'themes' AND column_name = 'theme_type'`).Scan(&isNullable, &colDefault); err != nil {
		t.Fatalf("theme_type column must still exist after 0211: %v", err)
	}
	if isNullable != "YES" || colDefault != "'theme'::text" {
		t.Fatalf("theme_type nullable=%s default=%s, want YES / 'theme'::text", isNullable, colDefault)
	}
	var hasCheck bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'themes_theme_type_check')`).Scan(&hasCheck); err != nil {
		t.Fatal(err)
	}
	if hasCheck {
		t.Fatal("themes_theme_type_check must be dropped by 0211")
	}
	var keyKept bool
	if err := conn.QueryRow(ctx, `SELECT manifest ? 'theme_type' FROM integration.themes WHERE id = 'builtin-default'`).Scan(&keyKept); err != nil {
		t.Fatal(err)
	}
	if !keyKept {
		t.Fatal("theme_type key must NOT be stripped from stored manifests in phase 1")
	}
	// New code inserts themes without the column (default applies); an explicit NULL is
	// accepted as well, and the previous binary's explicit 'theme' still works.
	mustExec(`INSERT INTO integration.themes (id, active_version, publisher, manifest, status)
	          VALUES ('new-code-theme', '1.0.0', 'acme', '{}'::jsonb, 'active')`)
	mustExec(`INSERT INTO integration.themes (id, theme_type, active_version, publisher, manifest, status)
	          VALUES ('null-type-theme', NULL, '1.0.0', 'acme', '{}'::jsonb, 'active')`)
	mustExec(`INSERT INTO integration.themes (id, theme_type, active_version, publisher, manifest, status)
	          VALUES ('old-code-theme', 'theme', '1.0.0', 'acme', '{}'::jsonb, 'active')`)
	var defaulted string
	if err := conn.QueryRow(ctx, `SELECT theme_type FROM integration.themes WHERE id = 'new-code-theme'`).Scan(&defaulted); err != nil {
		t.Fatal(err)
	}
	if defaulted != "theme" {
		t.Fatalf("defaulted theme_type = %q, want theme", defaulted)
	}

	// --- Down to 0209: constraints restored (including for rows written while relaxed).
	testdb.MigrateTo(t, dsn, 209)
	var nullableAfterDown string
	if err := conn.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = 'integration' AND table_name = 'themes' AND column_name = 'theme_type'`).Scan(&nullableAfterDown); err != nil {
		t.Fatalf("theme_type must exist after down: %v", err)
	}
	if nullableAfterDown != "NO" {
		t.Fatalf("theme_type must be NOT NULL again after down, is_nullable=%s", nullableAfterDown)
	}
	var nonTheme int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM integration.themes WHERE theme_type IS DISTINCT FROM 'theme'`).Scan(&nonTheme); err != nil {
		t.Fatal(err)
	}
	if nonTheme != 0 {
		t.Fatalf("%d theme rows hold a non-'theme' theme_type after down", nonTheme)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO integration.themes (id, theme_type, active_version, publisher, manifest, status)
		VALUES ('bad-type', 'skin', '1.0.0', 'acme', '{}'::jsonb, 'active')`); err == nil {
		t.Fatal("restored CHECK must reject theme_type 'skin'")
	}

	// --- Down to 208 (marker column gone), then up again: idempotent and lossless.
	testdb.MigrateTo(t, dsn, 208)
	var markerCols int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'integration' AND table_name = 'plugins' AND column_name = 'hook_approval_recorded'`).Scan(&markerCols); err != nil {
		t.Fatal(err)
	}
	if markerCols != 0 {
		t.Fatal("hook_approval_recorded must be dropped by 0209 down")
	}
	testdb.MigrateTo(t, dsn, 211)
	if !marker("legacy-approved") || marker("not-approved") {
		t.Fatal("marker backfill must be reproducible after down/up")
	}
	if got, want := caps("legacy-approved"), []string{"core:kv@1", "net:http@1", "core:api@1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("approved_host_capabilities changed across down/up: %v", got)
	}
}

func sameStringSet(a, b []string) bool {
	set := func(in []string) map[string]struct{} {
		m := make(map[string]struct{}, len(in))
		for _, s := range in {
			m[s] = struct{}{}
		}
		return m
	}
	return reflect.DeepEqual(set(a), set(b))
}
