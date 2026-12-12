package appext

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/testdb"
)

// 0230–0232 的 up / down 往返：升级建表、降级删表、再次升级可重复。
func TestExtensionMigrationsRoundTrip(t *testing.T) {
	dsn := testdb.New(t)
	ctx := context.Background()
	tables := []string{"plugin_jobs", "plugin_capability_bindings", "plugin_broker_activity"}
	present := func() map[string]bool {
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		out := map[string]bool{}
		for _, name := range tables {
			var ok bool
			if err := conn.QueryRow(ctx, `SELECT to_regclass('integration.' || $1) IS NOT NULL`, name).Scan(&ok); err != nil {
				t.Fatal(err)
			}
			out[name] = ok
		}
		return out
	}
	expect := func(step string, want bool) {
		t.Helper()
		for name, got := range present() {
			if got != want {
				t.Fatalf("%s: table %s present=%v, want %v", step, name, got, want)
			}
		}
	}

	testdb.MigrateTo(t, dsn, 229)
	expect("before 0230", false)
	testdb.MigrateTo(t, dsn, 232)
	expect("after up", true)
	testdb.MigrateTo(t, dsn, 229)
	expect("after down", false)
	testdb.MigrateTo(t, dsn, 232)
	expect("after second up", true)

	// 0233（任务幂等键按邮箱隔离）的升降级往返。
	testdb.MigrateTo(t, dsn, 233)
	expect("after 0233 up", true)
	testdb.MigrateTo(t, dsn, 232)
	expect("after 0233 down", true)
	testdb.MigrateTo(t, dsn, 233)
	expect("after 0233 second up", true)
}
