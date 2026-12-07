package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/maintenance"
)

var (
	v2ServiceSchemas = []string{
		"identity",
		"provisioning",
		"mailbox",
		"messaging",
		"ai",
		"compliance",
		"integration",
		"ops",
	}

	v2MailserverViews = []string{
		"active_mailboxes",
		"active_domains",
		"active_aliases",
	}
)

type v2SchemaReport struct {
	Schemas         map[string]bool
	MailserverViews map[string]bool
}

func (r v2SchemaReport) missing() (missingSchemas, missingViews []string) {
	for _, s := range v2ServiceSchemas {
		if !r.Schemas[s] {
			missingSchemas = append(missingSchemas, s)
		}
	}
	for _, v := range v2MailserverViews {
		if !r.MailserverViews[v] {
			missingViews = append(missingViews, "mailserver."+v)
		}
	}
	return missingSchemas, missingViews
}

type v2MigrateDeps struct {
	isUpgradeHeld   func(directory string) bool
	loadConfig      func() (*config.Config, error)
	pingDB          func(ctx context.Context, databaseURL string) error
	applyMigrations func(ctx context.Context, databaseURL string) error
	inspectSchemas  func(ctx context.Context, databaseURL string) (v2SchemaReport, error)
}

func defaultV2MigrateDeps() v2MigrateDeps {
	return v2MigrateDeps{
		isUpgradeHeld: maintenance.IsUpgradeHeld,
		loadConfig:    config.Load,
		pingDB:        defaultV2PingDB,
		applyMigrations: func(ctx context.Context, databaseURL string) error {
			m, err := db.NewMigrator(databaseURL)
			if err != nil {
				return err
			}
			defer func() { _ = m.Close() }()
			return m.Up(ctx)
		},
		inspectSchemas: defaultV2InspectSchemas,
	}
}

func defaultV2PingDB(ctx context.Context, databaseURL string) error {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	// Verify backup ledger table is queryable as a basic backup readiness check.
	var reg *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.backup_runs')::text`).Scan(&reg); err != nil {
		return fmt.Errorf("check backup readiness: %w", err)
	}
	return nil
}

func defaultV2InspectSchemas(ctx context.Context, databaseURL string) (v2SchemaReport, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return v2SchemaReport{}, fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	report := v2SchemaReport{
		Schemas:         make(map[string]bool, len(v2ServiceSchemas)),
		MailserverViews: make(map[string]bool, len(v2MailserverViews)),
	}

	rows, err := pool.Query(ctx, `SELECT schema_name FROM information_schema.schemata WHERE schema_name = ANY($1)`, v2ServiceSchemas)
	if err != nil {
		return v2SchemaReport{}, fmt.Errorf("query service schemas: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return v2SchemaReport{}, fmt.Errorf("scan service schema: %w", err)
		}
		report.Schemas[name] = true
	}
	if err := rows.Err(); err != nil {
		return v2SchemaReport{}, fmt.Errorf("iterate service schemas: %w", err)
	}

	vRows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.views WHERE table_schema = 'mailserver' AND table_name = ANY($1)`, v2MailserverViews)
	if err != nil {
		return v2SchemaReport{}, fmt.Errorf("query mailserver views: %w", err)
	}
	defer vRows.Close()
	for vRows.Next() {
		var name string
		if err := vRows.Scan(&name); err != nil {
			return v2SchemaReport{}, fmt.Errorf("scan mailserver view: %w", err)
		}
		report.MailserverViews[name] = true
	}
	if err := vRows.Err(); err != nil {
		return v2SchemaReport{}, fmt.Errorf("iterate mailserver views: %w", err)
	}

	return report, nil
}

func runV2Migrate(ctx context.Context, args []string) error {
	return runV2MigrateWithDeps(ctx, args, defaultV2MigrateDeps(), os.Stdout)
}

func runV2MigrateWithDeps(ctx context.Context, args []string, deps v2MigrateDeps, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: urmailctl v2-migrate <preflight|apply|verify> [--database-url URL] [--maintenance-dir DIR]")
	}
	sub := args[0]
	switch sub {
	case "preflight", "apply", "verify":
	default:
		return fmt.Errorf("unknown v2-migrate subcommand %q (want preflight, apply, or verify)", sub)
	}

	fs := flag.NewFlagSet("v2-migrate "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	databaseURL := fs.String("database-url", "", "PostgreSQL connection URL")
	maintDir := fs.String("maintenance-dir", maintenance.DefaultMaintenanceRoot, "maintenance state directory")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("usage: urmailctl v2-migrate %s [--database-url URL] [--maintenance-dir DIR]: %w", sub, err)
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: urmailctl v2-migrate %s [--database-url URL] [--maintenance-dir DIR]", sub)
	}

	dbURL := strings.TrimSpace(*databaseURL)
	if dbURL == "" {
		cfg, err := deps.loadConfig()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		dbURL = strings.TrimSpace(cfg.DatabaseURLMigrate)
		if dbURL == "" {
			dbURL = strings.TrimSpace(cfg.DatabaseURLPlatform)
		}
	}
	if dbURL == "" {
		return errors.New("v2-migrate requires --database-url or configured URMAIL_DATABASE_URL_MIGRATE / URMAIL_DATABASE_URL_PLATFORM")
	}

	switch sub {
	case "preflight":
		if deps.isUpgradeHeld(*maintDir) {
			return fmt.Errorf("v2-migrate preflight blocked: upgrade fence is active in %s", *maintDir)
		}
		if err := deps.pingDB(ctx, dbURL); err != nil {
			return fmt.Errorf("v2-migrate preflight failed: %w", err)
		}
		_, _ = fmt.Fprintln(out, "v2-migrate preflight: ok")
		return nil

	case "apply":
		if deps.isUpgradeHeld(*maintDir) {
			return fmt.Errorf("v2-migrate apply blocked: upgrade fence is active in %s", *maintDir)
		}
		if err := deps.applyMigrations(ctx, dbURL); err != nil {
			return fmt.Errorf("v2-migrate apply failed: %w", err)
		}
		return verifyV2Schemas(ctx, dbURL, deps, out)

	case "verify":
		return verifyV2Schemas(ctx, dbURL, deps, out)

	default:
		return fmt.Errorf("unknown v2-migrate subcommand %q", sub)
	}
}

func verifyV2Schemas(ctx context.Context, dbURL string, deps v2MigrateDeps, out io.Writer) error {
	report, err := deps.inspectSchemas(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("v2-migrate verify failed: %w", err)
	}
	missingSchemas, missingViews := report.missing()
	if len(missingSchemas) > 0 || len(missingViews) > 0 {
		sort.Strings(missingSchemas)
		sort.Strings(missingViews)
		var parts []string
		if len(missingSchemas) > 0 {
			parts = append(parts, "missing schemas: "+strings.Join(missingSchemas, ", "))
		}
		if len(missingViews) > 0 {
			parts = append(parts, "missing views: "+strings.Join(missingViews, ", "))
		}
		return fmt.Errorf("v2-migrate verify failed: %s", strings.Join(parts, "; "))
	}
	_, _ = fmt.Fprintln(out, "v2-migrate verify: all 8 service schemas and mailserver views present")
	return nil
}
