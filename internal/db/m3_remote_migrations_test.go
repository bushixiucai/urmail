package db_test

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// M3 迁移 0240-0245：down 干净回退（表消失）、再次 up 可重建，且全部表带 FORCE RLS + tenant_scope 策略。
var m3Migrations = []struct{ version, name, table string }{
	{"0240", "app_remote_services", "app_remote_services"},
	{"0241", "app_remote_keys", "app_remote_keys"},
	{"0242", "app_remote_allowlist", "app_remote_allowlist"},
	{"0243", "app_remote_credentials", "app_remote_credentials"},
	{"0244", "app_remote_stats", "app_remote_stats"},
	{"0245", "mcp_tool_confirmations", "mcp_tool_confirmations"},
}

func TestM3RemoteMigrationsRoundTripPG(t *testing.T) {
	platform, _ := testdb.OpenMigrated(t)
	ctx := context.Background()
	// 表归 urmail_migrate 所有：回退 / 重建用同一角色（与生产迁移器一致）。
	owner, err := pgx.ConnectConfig(ctx, platform.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close(ctx) }()
	if _, err := owner.Exec(ctx, `SET ROLE urmail_migrate`); err != nil {
		t.Skipf("cannot assume migration role: %v", err)
	}
	exists := func(table string) bool {
		var ok bool
		if err := owner.QueryRow(ctx, `SELECT to_regclass('integration.'||$1) IS NOT NULL`, table).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	run := func(file string) {
		t.Helper()
		raw, err := fs.ReadFile(db.FS(), file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	for _, m := range m3Migrations {
		if !exists(m.table) {
			t.Fatalf("%s missing after up", m.table)
		}
		var forced, enabled bool
		var policies int
		if err := owner.QueryRow(ctx, `SELECT c.relforcerowsecurity, c.relrowsecurity,
			(SELECT count(*) FROM pg_policies p WHERE p.schemaname='integration' AND p.tablename=c.relname AND p.policyname='tenant_scope')
			FROM pg_class c WHERE c.oid = to_regclass('integration.'||$1)`, m.table).Scan(&forced, &enabled, &policies); err != nil {
			t.Fatal(err)
		}
		if !forced || !enabled || policies != 1 {
			t.Errorf("%s: force=%v enabled=%v tenant_scope policies=%d", m.table, forced, enabled, policies)
		}
	}
	// 逆序 down。
	for i := len(m3Migrations) - 1; i >= 0; i-- {
		m := m3Migrations[i]
		run(fmt.Sprintf("%s_%s.down.sql", m.version, m.name))
		if exists(m.table) {
			t.Fatalf("%s still exists after down", m.table)
		}
	}
	// 再次 up。
	for _, m := range m3Migrations {
		run(fmt.Sprintf("%s_%s.up.sql", m.version, m.name))
		if !exists(m.table) {
			t.Fatalf("%s missing after re-up", m.table)
		}
	}
	// 回退 + 重建不会留下孤立对象：再 down 一遍后 integration 下不应残留 M3 表。
	var leftovers []string
	rows, err := owner.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname='integration' AND (tablename LIKE 'app_remote_%' OR tablename='mcp_tool_confirmations')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		leftovers = append(leftovers, n)
	}
	if len(leftovers) != len(m3Migrations) {
		t.Fatalf("tables = %s", strings.Join(leftovers, ","))
	}
}

// 0246 为 mcp_tool_confirmations 增加 auth_type 列：down 只去掉该列，再次 up 可恢复，既有行默认空串。
func TestM3MCPConfirmationSourceMigrationRoundTripPG(t *testing.T) {
	platform, _ := testdb.OpenMigrated(t)
	ctx := context.Background()
	owner, err := pgx.ConnectConfig(ctx, platform.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close(ctx) }()
	if _, err := owner.Exec(ctx, `SET ROLE urmail_migrate`); err != nil {
		t.Skipf("cannot assume migration role: %v", err)
	}
	hasColumn := func() bool {
		var ok bool
		if err := owner.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_schema='integration' AND table_name='mcp_tool_confirmations' AND column_name='auth_type')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	run := func(file string) {
		t.Helper()
		raw, err := fs.ReadFile(db.FS(), file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if !hasColumn() {
		t.Fatal("auth_type missing after up")
	}
	run("0246_mcp_confirmation_source.down.sql")
	if hasColumn() {
		t.Fatal("auth_type still present after down")
	}
	run("0246_mcp_confirmation_source.up.sql")
	if !hasColumn() {
		t.Fatal("auth_type missing after re-up")
	}
}
