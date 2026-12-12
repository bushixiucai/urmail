// Command urmailctl is the administrative CLI of urMail.
//
// It covers the operations an operator runs from a shell: schema migration,
// status reporting and maintenance tasks that do not belong in the HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/mail/sievegate"
)

const usage = `urmailctl — urMail administrative tool

Usage:
  urmailctl dns status|prepare|enable|disable-check|disable|rotate|retire|rollback|secondary-configure|secondary-prepare|secondary-export|secondary-install|backup-manifest DOMAIN [--confirm]
  urmailctl sieve outbound-check   check only the trusted Pigeonhole USER identity
  urmailctl bootstrap [--database-url URL]  create cluster roles (as superuser)
  urmailctl migrate up             apply pending schema migrations
  urmailctl migrate down           roll back the most recent schema migration
  urmailctl migrate version        print the current schema version
  urmailctl init --domain FQDN --email E [--password P] [--brand-name B]
  urmailctl admin recover --email E [--reset-mfa] [--grant-super-admin]
  urmailctl admin bind-mailbox --user-email U --mailbox M
  urmailctl setup --email E --password P [--brand B] [--tenant T]
                  [--free-until RFC3339 --free-reason TEXT]
  urmailctl status                 print the service status
  urmailctl config render [--dry-run] [--out-dir <dir>]
  urmailctl cert issue <domain>     obtain an ACME certificate via certbot
  urmailctl cert renew              renew ACME certificates and install them
  urmailctl conversation-index status|sync|enable|disable|prune --tenant-id N --mailbox-id N [--folder NAME]
  urmailctl usage sync             collect canonical Dovecot storage usage
  urmailctl data-check             report tenant reference/allocation problems
  urmailctl telemetry acknowledge-gap --stream NAME --generation N --reason TEXT
  urmailctl secrets migrate-totp [--apply] [--batch-size N]
  urmailctl domain challenge --tenant-id T --domain-id D
  urmailctl domain verify --tenant-id T --domain-id D
  urmailctl backup-auto            run the configured root-only scheduled backup
  urmailctl backup-auto-resume     recover originally active writers after interruption
  urmailctl backup [--out-dir DIR]  dump PostgreSQL and config/certificate files
  urmailctl restore mailbox --tenant-id T --mailbox-id M --address A --mail FILE --manifest FILE [--apply-review SHA256 --rollback-dir NEW_PRIVATE_DIR]
  urmailctl restore quarantine status|release [--restore-id ID --confirm-reconciled --source-isolated --reason TEXT]
  urmailctl restore --dump FILE --force [--config FILE --mail FILE --queue FILE --manifest FILE] [--database-url URL]
  urmailctl recover-pending        recover a private pending agent journal while fenced (no service restart)
  urmailctl upgrade fence|hold|release|status|resume|rollback|run-installer|check-installer-lease [OPTIONS]
  urmailctl upgrade-check --target VER [--contracts-file JSON] [--json]
  urmailctl plugin pack|install|seed|list|enable|disable|rollback|remove|trust|catalog [OPTIONS]
  urmailctl apikey create|list|revoke [OPTIONS]
  urmailctl auth|login|logout|profile [OPTIONS]
  urmailctl safe-mode enable --reason "..."|disable|status [--json]
  urmailctl sync status|pause|resume|disable-writable [OPTIONS]   (pause/resume: --all|--plugin <id>|--mailbox <addr>|--scheduling)
  urmailctl trash backfill status|pause|resume|abort [OPTIONS]
  urmailctl provider conformance [--builtin|--package FILE.urplug|--host-url URL --plugin-id ID] [--contract C] [--strict] [--json]
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "urmailctl: %v\n", err)
		os.Exit(commandExitCode(err))
	}
}

func commandExitCode(err error) int {
	var installer *installerExitError
	if errors.As(err, &installer) && installer.code > 0 && installer.code < 256 {
		return installer.code
	}
	return 1
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "dns":
		return runDNSAuthority(ctx, args[1:])
	case "sieve":
		if len(args) >= 2 && args[1] == "outbound-check" {
			return sievegate.RunHelper(args[2:], os.Getenv)
		}
		return runSieveCommand(ctx, args[1:])
	case "bootstrap":
		return runBootstrap(ctx, args[1:])
	case "migrate":
		return runMigrate(ctx, args[1:])
	case "init":
		return runInit(ctx, args[1:])
	case "admin":
		return runAdmin(ctx, args[1:])
	case "setup":
		return runSetup(ctx, args[1:])
	case "status":
		return runStatus(ctx)
	case "config":
		return runConfig(ctx, args[1:])
	case "alias-senders":
		return runAliasSenders(ctx, args[1:])
	case "cert":
		return runCert(ctx, args[1:])
	case "conversation-index":
		return runConversationIndex(ctx, args[1:])
	case "usage":
		return runUsageSync(ctx, args[1:])
	case "telemetry":
		return runTelemetry(ctx, args[1:])
	case "secrets":
		return runSecrets(ctx, args[1:])
	case "domain":
		return runDomainRecovery(ctx, args[1:])
	case "data-check":
		return runDataCheck(ctx)
	case "backup-auto":
		return runBackupAuto(ctx, args[1:])
	case "backup-auto-resume":
		return runBackupAutoResume(ctx, args[1:])
	case "backup":
		return runBackup(ctx, args[1:])
	case "restore":
		return runRestore(ctx, args[1:])
	case "recover-pending":
		return runRecoverPendingOffline(ctx, args[1:])
	case "upgrade":
		return runUpgrade(ctx, args[1:])
	case "upgrade-check":
		return runUpgradeCheck(ctx, args[1:])
	case "v2-migrate":
		return runV2Migrate(ctx, args[1:])
	case "plugin":
		return runPlugin(ctx, args[1:])
	case "apikey":
		return runAPIKey(ctx, args[1:])
	case "auth":
		return runAuth(ctx, args[1:])
	case "login":
		return runLogin(ctx, args[1:])
	case "logout":
		return runLogout(ctx, args[1:])
	case "profile":
		return runProfile(ctx, args[1:])
	case "safe-mode":
		return runSafeMode(ctx, args[1:])
	case "sync":
		return runSync(ctx, args[1:])
	case "trash":
		return runTrash(ctx, args[1:])
	case "provider":
		return runProvider(ctx, args[1:])
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	default:
		fmt.Print(usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runMigrate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("migrate requires a direction: up, down or version")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	migrateURL := cfg.DatabaseURLMigrate
	if migrateURL == "" {
		// Backward-compatible development fallback; production installs set
		// URMAIL_DATABASE_URL_MIGRATE to the dedicated migration role.
		migrateURL = cfg.DatabaseURLPlatform
	}
	migrator, err := db.NewMigrator(migrateURL)
	if err != nil {
		return err
	}
	defer func() { _ = migrator.Close() }()

	switch args[0] {
	case "up":
		if err := migrator.Up(ctx); err != nil {
			return err
		}
		fmt.Println("migrations applied")
		return nil
	case "down":
		if err := migrator.Down(ctx); err != nil {
			return err
		}
		fmt.Println("migration rolled back")
		return nil
	case "version":
		version, dirty, err := migrator.Version()
		if err != nil {
			return err
		}
		fmt.Printf("schema version %d (dirty=%t)\n", version, dirty)
		return nil
	default:
		return fmt.Errorf("unknown migrate direction %q", args[0])
	}
}

func runStatus(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("database unreachable: %w", err)
	}
	fmt.Println("database: ok")
	fmt.Printf("storage root: %s\n", cfg.StorageRoot)
	for _, line := range syncSwitchLinesFor(cfg.SyncWritableEnabled, cfg.SyncContactsWritable) {
		fmt.Println(line)
	}
	return nil
}
