package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/config"
)

func fullV2SchemaReport() v2SchemaReport {
	r := v2SchemaReport{
		Schemas:         make(map[string]bool, len(v2ServiceSchemas)),
		MailserverViews: make(map[string]bool, len(v2MailserverViews)),
	}
	for _, s := range v2ServiceSchemas {
		r.Schemas[s] = true
	}
	for _, v := range v2MailserverViews {
		r.MailserverViews[v] = true
	}
	return r
}

func TestV2MigrateUsageErrors(t *testing.T) {
	ctx := context.Background()
	deps := v2MigrateDeps{
		isUpgradeHeld:   func(string) bool { return false },
		loadConfig:      func() (*config.Config, error) { return &config.Config{}, nil },
		pingDB:          func(context.Context, string) error { return nil },
		applyMigrations: func(context.Context, string) error { return nil },
		inspectSchemas:  func(context.Context, string) (v2SchemaReport, error) { return fullV2SchemaReport(), nil },
	}

	var out bytes.Buffer
	if err := runV2MigrateWithDeps(ctx, nil, deps, &out); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("empty args err = %v, want usage error", err)
	}
	if err := runV2MigrateWithDeps(ctx, []string{"bogus"}, deps, &out); err == nil || !strings.Contains(err.Error(), "unknown v2-migrate subcommand") {
		t.Fatalf("unknown subcommand err = %v", err)
	}
	if err := runV2MigrateWithDeps(ctx, []string{"verify", "extra"}, deps, &out); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("extra arg err = %v, want usage error", err)
	}
	if err := runV2MigrateWithDeps(ctx, []string{"verify"}, deps, &out); err == nil || !strings.Contains(err.Error(), "requires --database-url") {
		t.Fatalf("missing database url err = %v", err)
	}
}

func TestV2MigratePreflight(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer

	depsHeld := v2MigrateDeps{
		isUpgradeHeld: func(string) bool { return true },
		pingDB:        func(context.Context, string) error { return nil },
	}
	if err := runV2MigrateWithDeps(ctx, []string{"preflight", "--database-url", "postgres://u:p@localhost/db"}, depsHeld, &out); err == nil || !strings.Contains(err.Error(), "upgrade fence is active") {
		t.Fatalf("held fence err = %v", err)
	}

	depsDBFail := v2MigrateDeps{
		isUpgradeHeld: func(string) bool { return false },
		pingDB:        func(context.Context, string) error { return errors.New("connection refused") },
	}
	if err := runV2MigrateWithDeps(ctx, []string{"preflight", "--database-url", "postgres://u:p@localhost/db"}, depsDBFail, &out); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("db fail err = %v", err)
	}

	depsOK := v2MigrateDeps{
		isUpgradeHeld: func(string) bool { return false },
		pingDB:        func(context.Context, string) error { return nil },
	}
	out.Reset()
	if err := runV2MigrateWithDeps(ctx, []string{"preflight", "--database-url", "postgres://u:p@localhost/db"}, depsOK, &out); err != nil {
		t.Fatalf("preflight ok err = %v", err)
	}
	if !strings.Contains(out.String(), "preflight: ok") {
		t.Fatalf("unexpected output: %q", out.String())
	}
}

func TestV2MigrateApplyAndVerify(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer

	applied := false
	report := fullV2SchemaReport()
	deps := v2MigrateDeps{
		isUpgradeHeld: func(string) bool { return false },
		applyMigrations: func(context.Context, string) error {
			applied = true
			return nil
		},
		inspectSchemas: func(context.Context, string) (v2SchemaReport, error) {
			return report, nil
		},
	}

	if err := runV2MigrateWithDeps(ctx, []string{"apply", "--database-url", "postgres://u:p@localhost/db"}, deps, &out); err != nil {
		t.Fatalf("apply err = %v", err)
	}
	if !applied {
		t.Fatalf("expected applyMigrations to be called")
	}

	// Missing schema and view must fail verify.
	delete(report.Schemas, "ops")
	delete(report.MailserverViews, "active_aliases")
	err := runV2MigrateWithDeps(ctx, []string{"verify", "--database-url", "postgres://u:p@localhost/db"}, deps, &out)
	if err == nil || !strings.Contains(err.Error(), "missing schemas: ops") || !strings.Contains(err.Error(), "missing views: mailserver.active_aliases") {
		t.Fatalf("verify missing schema/view err = %v", err)
	}
}
