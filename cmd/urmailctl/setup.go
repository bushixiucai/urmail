package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/mail"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/selfhost"
	"github.com/bushixiucai/urmail/internal/store"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// runBootstrap creates the cluster-level roles. It is intentionally separate
// from "migrate" because it must run as a PostgreSQL superuser (or a role with
// CREATEROLE/BYPASSRLS), while the schema migrations run as urmail_migrate.
func runBootstrap(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	connString := fs.String("database-url", os.Getenv("URMAIL_BOOTSTRAP_DATABASE_URL"), "superuser database URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *connString == "" {
		return errors.New("bootstrap requires --database-url or URMAIL_BOOTSTRAP_DATABASE_URL")
	}
	if err := db.Bootstrap(ctx, *connString); err != nil {
		return err
	}
	fmt.Println("cluster roles bootstrapped")
	return nil
}

// runSetup creates the first brand, tenant, owner and platform administrator.
// It is idempotent: an existing user is kept unless --reset-password is given.
func runSetup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	email := fs.String("email", "", "initial administrator email")
	password := fs.String("password", os.Getenv("URMAIL_SETUP_PASSWORD"), "initial administrator password (or URMAIL_SETUP_PASSWORD)")
	brandSlug := fs.String("brand", "default", "brand slug")
	brandName := fs.String("brand-name", "", "brand display name (defaults to --tenant-name)")
	tenantSlug := fs.String("tenant", "default", "tenant slug")
	tenantName := fs.String("tenant-name", "Default", "tenant display name")
	domainName := fs.String("domain", "", "create the first domain (with the product DKIM key) for an existing administrator")
	freeUntil := fs.String("free-until", "", "explicit finite free grant end in RFC3339; absent keeps a new tenant pending")
	freeReason := fs.String("free-reason", "", "audited reason for an explicit finite free grant")
	resetPassword := fs.Bool("reset-password", false, "reset the password when the user already exists")
	if err := fs.Parse(args); err != nil {
		return err
	}

	normalizedEmail := strings.ToLower(strings.TrimSpace(*email))
	if normalizedEmail == "" || (*password == "" && *domainName == "") {
		return errors.New("setup requires --email and --password")
	}
	addr, err := mail.ParseAddress(normalizedEmail)
	if err != nil || strings.ToLower(addr.Address) != normalizedEmail {
		return fmt.Errorf("invalid administrator email %q", *email)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// setup owns the platform surface (brand/tenant/owner/platform admin); the
	// store enforces the platform scope, so bind it at this trusted CLI entry.
	// URMAIL_SETUP_SCOPE is the deployment negative control: any non-platform
	// value must be refused before a write, never honored.
	setupScope := isolation.ScopePlatform
	if raw := strings.TrimSpace(os.Getenv("URMAIL_SETUP_SCOPE")); raw != "" && raw != "platform" {
		setupScope = isolation.ScopeTenant
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: setupScope, TenantID: conditionalTenant(setupScope)})
	if setupScope != isolation.ScopePlatform {
		return isolation.ErrPlatformScopeRequired
	}
	preflightPassword := *password
	if *domainName != "" && preflightPassword == "" {
		preflightPassword = "domain-setup-placeholder"
	}
	preflightInput := selfhost.Input{DatabaseURL: cfg.DatabaseURLPlatform, AdminEmail: normalizedEmail, Password: preflightPassword, Hostname: cfg.MyHostname}
	if err := selfhost.PreflightConnected(ctx, preflightInput, func(ctx context.Context, databaseURL string) error {
		pool, err := db.OpenPlatform(ctx, databaseURL)
		if err != nil {
			return err
		}
		pool.Close()
		return nil
	}); err != nil {
		return err
	}
	if *domainName != "" {
		if normalizedEmail == "" {
			return errors.New("setup --domain requires --email")
		}
		return runSetupFirstDomain(ctx, cfg, *domainName, normalizedEmail)
	}
	if !slugPattern.MatchString(*brandSlug) {
		return fmt.Errorf("invalid brand slug %q", *brandSlug)
	}
	if !slugPattern.MatchString(*tenantSlug) {
		return fmt.Errorf("invalid tenant slug %q", *tenantSlug)
	}
	if strings.TrimSpace(*tenantName) == "" {
		return errors.New("tenant name cannot be empty")
	}

	var freeEnd time.Time
	if *freeUntil != "" {
		end, parseErr := time.Parse(time.RFC3339, *freeUntil)
		if parseErr != nil || !end.After(time.Now()) || len(strings.TrimSpace(*freeReason)) < 10 || len(*freeReason) > 2000 {
			return errors.New("--free-until requires a future RFC3339 date and an evidence reason of 10 to 2000 characters")
		}
		freeEnd = end.UTC()
	} else if strings.TrimSpace(*freeReason) != "" {
		return errors.New("--free-reason requires --free-until")
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return fmt.Errorf("open platform database: %w", err)
	}
	defer pool.Close()

	tx, err := pool.PlatformTx(ctx)
	if err != nil {
		return fmt.Errorf("begin setup transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ph := func(n int) string {
		return "$" + strconv.Itoa(n)
	}
	effectiveBrandName := strings.TrimSpace(*brandName)
	if effectiveBrandName == "" {
		effectiveBrandName = strings.TrimSpace(*tenantName)
	}
	var brandID int64
	if err := tx.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO brands (slug, name)
		VALUES (%s, %s)
		ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id`, ph(1), ph(2)), *brandSlug, effectiveBrandName).Scan(&brandID); err != nil {
		return fmt.Errorf("upsert brand: %w", err)
	}

	q := db.Queries(tx)
	tenant, err := q.PlatformSetupTenant(ctx, store.PlatformSetupTenantParams{BrandID: brandID, Name: *tenantName, Slug: *tenantSlug})
	if err != nil {
		return fmt.Errorf("upsert tenant: %w", err)
	}
	tenantID := tenant.ID
	if err = q.PlatformLockBillingTenant(ctx, tenantID); err != nil {
		return err
	}
	if !freeEnd.IsZero() {
		if _, err = tx.Exec(ctx, "UPDATE tenants SET status='active' WHERE id="+ph(1), tenantID); err != nil {
			return err
		}
	}

	// Accounts are mailbox-primary: the administrator IS the mailbox account, and the
	// mailbox password is the account password. An administrator without a hosted
	// mailbox could never sign in, so setup refuses to create one.
	var mailboxID int64
	err = tx.QueryRow(ctx, "SELECT id FROM mailboxes WHERE lower(address) = "+ph(1)+" AND status = 'active' ORDER BY id ASC LIMIT 1", normalizedEmail).Scan(&mailboxID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no active mailbox %q exists: administrators sign in with their mailbox, so create the primary domain and mailbox first with `urmailctl init --domain <fqdn> --email %s`", normalizedEmail, normalizedEmail)
	}
	if err != nil {
		return fmt.Errorf("look up administrator mailbox: %w", err)
	}

	var userID int64
	passwordChanged := false
	err = tx.QueryRow(ctx, "SELECT id FROM users WHERE email = "+ph(1), normalizedEmail).Scan(&userID)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows):
		hash, hashErr := panelpassword.Hash(*password)
		if hashErr != nil {
			return fmt.Errorf("hash administrator password: %w", hashErr)
		}
		if err := tx.QueryRow(ctx, fmt.Sprintf(`
			INSERT INTO users (email, password_hash, display_name, status)
			VALUES (%s, %s, 'Administrator', 'active')
			RETURNING id`, ph(1), ph(2)), normalizedEmail, hash).Scan(&userID); err != nil {
			return fmt.Errorf("create administrator: %w", err)
		}
		passwordChanged = true
	case err != nil:
		return fmt.Errorf("look up administrator: %w", err)
	case *resetPassword:
		hash, hashErr := panelpassword.Hash(*password)
		if hashErr != nil {
			return fmt.Errorf("hash administrator password: %w", hashErr)
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE users SET password_hash = %s, status = 'active' WHERE id = %s", ph(2), ph(1)), userID, hash); err != nil {
			return fmt.Errorf("reset administrator password: %w", err)
		}
		passwordChanged = true
	}
	if passwordChanged {
		// One account, one password: the mailbox credential carries the same secret.
		mailboxHash, mhErr := domainMail.HashPassword(*password)
		if mhErr != nil {
			return fmt.Errorf("hash mailbox password: %w", mhErr)
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE mailboxes SET password_hash = %s, credential_version = credential_version + 1, updated_at = now() WHERE id = %s", ph(2), ph(1)), mailboxID, mailboxHash); err != nil {
			return fmt.Errorf("set mailbox password: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE mailboxes SET user_id = %s WHERE id = %s", ph(2), ph(1)), mailboxID, userID); err != nil {
		return fmt.Errorf("link mailbox to administrator: %w", err)
	}

	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO user_tenant_roles (user_id, tenant_id, role)
		VALUES (%s, %s, 'owner')
		ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = 'owner'`, ph(1), ph(2)), userID, tenantID); err != nil {
		return fmt.Errorf("grant tenant owner role: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		UPDATE tenants SET owner_user_id = %s
		WHERE id = %s AND (owner_user_id IS NULL OR owner_user_id <> %s)`, ph(2), ph(1), ph(2)), tenantID, userID); err != nil {
		return fmt.Errorf("set tenant owner: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO platform_admins (user_id) VALUES (%s)
		ON CONFLICT (user_id) DO NOTHING`, ph(1)), userID); err != nil {
		return fmt.Errorf("grant platform administrator: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO identity.admin_profiles (user_id, mailbox_id, role_preset, is_super_admin, permissions, domain_scope)
		VALUES (%s, %s, 'super_admin', true, '{}', 'all')
		ON CONFLICT (user_id) DO UPDATE SET mailbox_id = EXCLUDED.mailbox_id, updated_at = now()`, ph(1), ph(2)), userID, mailboxID); err != nil {
		return fmt.Errorf("grant admin profile: %w", err)
	}
	if err = q.PlatformDemotePreviousOwners(ctx, store.PlatformDemotePreviousOwnersParams{TenantID: tenantID, UserID: userID}); err != nil {
		return err
	}
	detail, _ := json.Marshal(map[string]any{"actor_type": "local_operator", "effective_uid": os.Geteuid(), "source": "bootstrap", "status": 200, "outcome": "succeeded", "created_tenant": tenant.Created, "finite_free_grant": !freeEnd.IsZero(), "free_until": freeEnd, "grant_reason": strings.TrimSpace(*freeReason)})
	if _, err = q.CreateAuditLog(ctx, store.CreateAuditLogParams{TenantID: pgtype.Int8{Int64: tenantID, Valid: true}, Action: "SETUP platform.bootstrap", TargetType: pgtype.Text{String: "tenant", Valid: true}, TargetID: pgtype.Text{String: strconv.FormatInt(tenantID, 10), Valid: true}, Detail: detail}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit setup: %w", err)
	}

	fmt.Printf("setup complete: tenant=%s brand=%s user=%s platform_admin=true\n", *tenantSlug, *brandSlug, normalizedEmail)
	return nil
}

func conditionalTenant(scope isolation.Scope) int64 {
	if scope == isolation.ScopeTenant {
		return 1 // explicit non-platform negative control; the platform method refuses
	}
	return 0
}

func runSetupFirstDomain(_ context.Context, _ *config.Config, _, _ string) error {
	return errors.New("setup --domain is not supported; create the primary domain and mailbox with `urmailctl init --domain <fqdn> --email <address>`")
}
