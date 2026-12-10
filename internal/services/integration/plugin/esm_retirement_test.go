package plugin_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestESMAuthorizationRetirementRoundTripPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 218)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO integration.plugin_trusted_publishers(publisher,public_key_b64) VALUES ('old-studio','test-key'),('rotated','initial-key'),('revoked','revoked-key')`)
	const original = "2025-10-05T07:48:12.345678Z"
	at, err := time.Parse(time.RFC3339Nano, original)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old-studio", "rotated", "revoked", "removed", "switched"} {
		exec(`INSERT INTO integration.plugins(id,version,active_version,image_digest,manifest,publisher,esm_authorized,esm_authorized_publisher,esm_authorized_at,esm_authorized_by,esm_render_mode)
			VALUES ($1,'1.0.0','1.0.0','sha256:original','{}',$1,true,$1,$2,701,'esm')`, id, at)
		exec(`INSERT INTO integration.themes(id,active_version,manifest,publisher,esm_authorized,esm_authorized_publisher,esm_authorized_at,esm_authorized_by,esm_render_mode)
			VALUES ($1,'1.0.0','{}',$1,true,$1,$2,702,'esm')`, id, at)
	}
	exec("UPDATE integration.themes SET theme_type=NULL WHERE id='old-studio'")
	testdb.MigrateTo(t, dsn, 219)
	var oldColumns int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema='integration'
		AND table_name IN ('plugins','themes') AND column_name IN ('esm_authorized','esm_authorized_publisher','esm_authorized_at','esm_authorized_by','esm_render_mode','theme_type')`).Scan(&oldColumns); err != nil || oldColumns != 0 {
		t.Fatalf("runtime ESM columns=%d err=%v", oldColumns, err)
	}
	assertSchema := func(value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil || strings.Contains(string(raw), "esm_authorized") || strings.Contains(string(raw), "legacy_esm_snapshot") {
			t.Fatalf("management DTO leaked execution metadata: %s %v", raw, err)
		}
	}
	p, err := plugin.NewPGStore(pool.Pool).GetPlugin(ctx, "old-studio")
	if err != nil {
		t.Fatal(err)
	}
	assertSchema(p)
	th, err := theme.NewPGStore(pool.Pool).GetTheme(ctx, "old-studio")
	if err != nil {
		t.Fatal(err)
	}
	assertSchema(th)
	plugins := plugin.NewPGStore(pool.Pool)
	themes := theme.NewPGStore(pool.Pool)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if _, err := plugins.SavePackage(ctx, plugin.PackageRecord{PluginID: "current-plugin", Version: v, Digest: v, PackageBytes: []byte(v), Publisher: "old-studio",
			Manifest: plugin.Manifest{ID: "current-plugin", Version: v, SchemaVersion: 5}}); err != nil {
			t.Fatalf("save v5 plugin %s: %v", v, err)
		}
		if _, err := themes.SaveThemePackage(ctx, theme.ThemePackageRecord{ThemeID: "current-theme", Version: v, Digest: v, PackageBytes: []byte(v), Publisher: "old-studio",
			Manifest: theme.ThemeManifest{ID: "current-theme", Version: v, SchemaVersion: 3}}, "2.0.0"); err != nil {
			t.Fatalf("save v3 theme %s: %v", v, err)
		}
	}
	if rec, err := themes.RollbackTheme(ctx, "current-theme", "1.0.0"); err != nil || rec.ActiveVersion != "1.0.0" {
		t.Fatalf("theme rollback: %s, %v", rec.ActiveVersion, err)
	}
	for _, rel := range []string{"plugins", "themes"} {
		var archived int
		if err = pool.QueryRow(ctx, "SELECT count(*) FROM integration."+rel+" WHERE legacy_esm_snapshot->>'mode'='esm' AND legacy_esm_snapshot->>'authorized'='true'").Scan(&archived); err != nil || archived < 5 {
			t.Fatalf("%s rollback snapshots=%d %v", rel, archived, err)
		}
		exec("DELETE FROM integration." + rel + " WHERE id='removed'")
		exec("UPDATE integration." + rel + " SET publisher='another-studio' WHERE id='switched'")
	}
	exec("INSERT INTO integration.plugins(id,version,image_digest,manifest,publisher) VALUES('removed','2','sha256:new','{}','removed')")
	exec("INSERT INTO integration.themes(id,publisher) VALUES('removed','removed')")
	exec("UPDATE integration.plugin_trusted_publishers SET public_key_b64='replacement-key' WHERE publisher='rotated'")
	exec("UPDATE integration.plugin_trusted_publishers SET revoked_at=now() WHERE publisher='revoked'")
	testdb.MigrateTo(t, dsn, 218)
	var nullType bool
	if err := pool.QueryRow(ctx, "SELECT theme_type IS NULL FROM integration.themes WHERE id='old-studio'").Scan(&nullType); err != nil || !nullType {
		t.Fatalf("nullable legacy theme_type: %t %v", nullType, err)
	}
	for _, rel := range []string{"plugins", "themes"} {
		var enabled bool
		var pub, mode string
		var actor int
		var restoredAt time.Time
		err = pool.QueryRow(ctx, "SELECT esm_authorized,esm_authorized_publisher,esm_render_mode,esm_authorized_by,esm_authorized_at FROM integration."+rel+" WHERE id='old-studio'").Scan(&enabled, &pub, &mode, &actor, &restoredAt)
		want := 701
		if rel == "themes" {
			want = 702
		}
		if err != nil || !enabled || mode != "esm" || pub != "old-studio" || actor != want || !restoredAt.Equal(at) {
			t.Fatalf("%s: old grant %v %s %s %d %v %v", rel, enabled, pub, mode, actor, restoredAt, err)
		}
		var count int
		err = pool.QueryRow(ctx, "SELECT count(*) FROM integration."+rel+" WHERE id IN ('rotated','removed','revoked','switched') AND esm_authorized").Scan(&count)
		if err != nil || count != 0 {
			t.Fatalf("%s: inherited or revoked grants reactivated=%d %v", rel, count, err)
		}
	}
}
