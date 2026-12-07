package api_test

import (
	"context"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func remediationHTTPDatabase(t *testing.T) (*db.Pool, *db.Pool) {
	t.Helper()
	dsn := testdb.New(t)
	ctx := context.Background()
	migrator, err := db.NewMigrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	err = migrator.Up(ctx)
	_ = migrator.Close()
	if err != nil {
		t.Fatal(err)
	}
	app, err := db.OpenApp(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	platform, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	return app, platform
}
