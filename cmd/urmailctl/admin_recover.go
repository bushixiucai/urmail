package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/passwordwork"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
)

type initOps interface {
	Bootstrap(ctx context.Context, domain, email, password, brandName string) (handlers.SetupBootstrapResult, error)
}

type adminOps interface {
	Recover(ctx context.Context, email string, resetMFA, grantSuperAdmin bool) error
	BindMailbox(ctx context.Context, userEmail, mailboxEmail string) error
	ResetPassword(ctx context.Context, email, password string) error
}

func runInit(ctx context.Context, args []string) error {
	return runInitWith(ctx, args, os.Stdout, nil)
}

func runInitWith(ctx context.Context, args []string, out io.Writer, ops initOps) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	domain := fs.String("domain", "", "primary mail domain (FQDN)")
	email := fs.String("email", "", "initial super_admin mailbox email")
	password := fs.String("password", os.Getenv("URMAIL_INIT_PASSWORD"), "initial password (generated if omitted)")
	brandName := fs.String("brand-name", "urMail", "brand display name")
	cfToken := fs.String("cloudflare-token", os.Getenv("URMAIL_CLOUDFLARE_TOKEN"), "optional Cloudflare API token to store and bind to primary domain")
	if err := fs.Parse(args); err != nil {
		return err
	}

	normDomain := strings.TrimSpace(strings.ToLower(*domain))
	normEmail := strings.TrimSpace(strings.ToLower(*email))
	if normDomain == "" || !strings.Contains(normDomain, ".") || strings.ContainsAny(normDomain, " /@") {
		return errors.New("init requires a valid --domain <fqdn>")
	}
	addr, err := mail.ParseAddress(normEmail)
	if err != nil || strings.ToLower(addr.Address) != normEmail {
		return fmt.Errorf("init requires a valid --email, got %q", *email)
	}

	pw := *password
	generatedPW := false
	if pw == "" {
		raw := make([]byte, 16)
		if _, rErr := rand.Read(raw); rErr != nil {
			return fmt.Errorf("generate initial password: %w", rErr)
		}
		pw = hex.EncodeToString(raw)
		generatedPW = true
	}

	if ops == nil {
		cfg, cfgErr := config.Load()
		if cfgErr != nil {
			return cfgErr
		}
		pool, pErr := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
		if pErr != nil {
			return fmt.Errorf("open platform database: %w", pErr)
		}
		defer pool.Close()
		ops = &pgInitOps{pool: pool, cloudflareToken: strings.TrimSpace(*cfToken), masterKeyPath: cfg.MasterKeyPath}
	}

	res, err := ops.Bootstrap(ctx, normDomain, normEmail, pw, *brandName)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "init complete: domain=%s email=%s mailbox_id=%d user_id=%d\n", normDomain, normEmail, res.MailboxID, res.UserID)
	if generatedPW {
		_, _ = fmt.Fprintf(out, "generated initial password (store safely, shown once): %s\n", pw)
	}
	return nil
}

func runAdmin(ctx context.Context, args []string) error {
	return runAdminWith(ctx, args, os.Stdout, nil)
}

func runAdminWith(ctx context.Context, args []string, out io.Writer, ops adminOps) error {
	if len(args) == 0 {
		return errors.New("usage: urmailctl admin recover|bind-mailbox|reset-password [OPTIONS]")
	}
	sub := args[0]
	rest := args[1:]

	ensureOps := func() (func(), error) {
		if ops != nil {
			return func() {}, nil
		}
		cfg, err := config.Load()
		if err != nil {
			return nil, err
		}
		pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
		if err != nil {
			return nil, fmt.Errorf("open platform database: %w", err)
		}
		ops = &pgAdminOps{pool: pool}
		return pool.Close, nil
	}

	switch sub {
	case "recover":
		fs := flag.NewFlagSet("admin recover", flag.ContinueOnError)
		email := fs.String("email", "", "mailbox email address to recover")
		resetMFA := fs.Bool("reset-mfa", false, "reset TOTP MFA and recovery codes")
		grantSuper := fs.Bool("grant-super-admin", false, "grant super_admin role to this mailbox")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		normEmail := strings.TrimSpace(strings.ToLower(*email))
		if normEmail == "" {
			return errors.New("admin recover requires --email <mailbox>")
		}
		if !*resetMFA && !*grantSuper {
			return errors.New("admin recover requires --reset-mfa and/or --grant-super-admin")
		}
		cleanup, err := ensureOps()
		if err != nil {
			return err
		}
		defer cleanup()
		if err := ops.Recover(ctx, normEmail, *resetMFA, *grantSuper); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "admin recover complete: mailbox=%s reset_mfa=%t grant_super_admin=%t\n", normEmail, *resetMFA, *grantSuper)
		return nil

	case "bind-mailbox":
		fs := flag.NewFlagSet("admin bind-mailbox", flag.ContinueOnError)
		userEmail := fs.String("user-email", "", "legacy public.users administrator email")
		mailboxEmail := fs.String("mailbox", "", "active public.mailboxes address to bind")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		normUser := strings.TrimSpace(strings.ToLower(*userEmail))
		normMailbox := strings.TrimSpace(strings.ToLower(*mailboxEmail))
		if normUser == "" || normMailbox == "" {
			return errors.New("admin bind-mailbox requires --user-email and --mailbox")
		}
		cleanup, err := ensureOps()
		if err != nil {
			return err
		}
		defer cleanup()
		if err := ops.BindMailbox(ctx, normUser, normMailbox); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "admin bind-mailbox complete: user=%s mailbox=%s\n", normUser, normMailbox)
		return nil

	case "reset-password":
		fs := flag.NewFlagSet("admin reset-password", flag.ContinueOnError)
		email := fs.String("email", "", "mailbox email address whose account password to reset")
		password := fs.String("password", os.Getenv("URMAIL_ADMIN_PASSWORD"), "new password (or URMAIL_ADMIN_PASSWORD)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		normEmail := strings.TrimSpace(strings.ToLower(*email))
		if normEmail == "" || *password == "" {
			return errors.New("admin reset-password requires --email <mailbox> and --password (or URMAIL_ADMIN_PASSWORD)")
		}
		if err := passwordwork.ValidateNew(*password); err != nil {
			return fmt.Errorf("new password rejected: %w", err)
		}
		cleanup, err := ensureOps()
		if err != nil {
			return err
		}
		defer cleanup()
		if err := ops.ResetPassword(ctx, normEmail, *password); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "admin reset-password complete: mailbox=%s (mailbox and console credentials now share one password; sessions revoked)\n", normEmail)
		return nil

	default:
		return fmt.Errorf("unknown admin subcommand %q (expected recover, bind-mailbox or reset-password)", sub)
	}
}

type pgInitOps struct {
	pool            *db.Pool
	cloudflareToken string
	masterKeyPath   string
}

func (o *pgInitOps) Bootstrap(ctx context.Context, domain, email, password, brandName string) (handlers.SetupBootstrapResult, error) {
	mboxHash, err := domainMail.HashPassword(password)
	if err != nil {
		return handlers.SetupBootstrapResult{}, fmt.Errorf("hash mailbox password: %w", err)
	}
	panelHash, err := panelpassword.Hash(password)
	if err != nil {
		return handlers.SetupBootstrapResult{}, fmt.Errorf("hash panel password: %w", err)
	}
	st := &handlers.PGSetupBootstrapStore{Pool: o.pool}
	return st.Bootstrap(ctx, handlers.SetupBootstrapInput{
		Domain:          domain,
		Email:           email,
		MailboxHash:     mboxHash,
		PanelHash:       panelHash,
		BrandName:       brandName,
		CloudflareToken: o.cloudflareToken,
		MasterKeyPath:   o.masterKeyPath,
	})
}

type pgAdminOps struct {
	pool *db.Pool
}

func (o *pgAdminOps) Recover(ctx context.Context, email string, resetMFA, grantSuperAdmin bool) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := o.pool.PlatformTx(ctx)
	if err != nil {
		return fmt.Errorf("begin recover tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var mailboxID, tenantID int64
	err = tx.QueryRow(ctx,
		`SELECT id, tenant_id FROM public.mailboxes WHERE lower(address) = lower($1) AND status = 'active' LIMIT 1`,
		email,
	).Scan(&mailboxID, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("active mailbox %q not found", email)
	}
	if err != nil {
		return fmt.Errorf("lookup mailbox: %w", err)
	}

	var userID int64
	err = tx.QueryRow(ctx,
		`SELECT user_id FROM identity.admin_profiles WHERE mailbox_id = $1 LIMIT 1`,
		mailboxID,
	).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(ctx,
			`SELECT id FROM public.users WHERE lower(email) = lower($1) AND status = 'active' LIMIT 1`,
			email,
		).Scan(&userID)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		if !grantSuperAdmin {
			return fmt.Errorf("no admin user linked to mailbox %q (pass --grant-super-admin to promote)", email)
		}
		raw := make([]byte, 24)
		_, _ = rand.Read(raw)
		panelHash, hashErr := panelpassword.Hash(hex.EncodeToString(raw))
		if hashErr != nil {
			return fmt.Errorf("hash user password: %w", hashErr)
		}
		if cErr := tx.QueryRow(ctx,
			`INSERT INTO public.users (email, password_hash, display_name, status)
			 VALUES ($1, $2, 'Administrator', 'active')
			 RETURNING id`,
			email, panelHash,
		).Scan(&userID); cErr != nil {
			return fmt.Errorf("create admin user: %w", cErr)
		}
	} else if err != nil {
		return fmt.Errorf("lookup admin user: %w", err)
	}

	if grantSuperAdmin {
		if _, err := tx.Exec(ctx, `
			INSERT INTO identity.admin_profiles (user_id, mailbox_id, role_preset, is_super_admin, permissions, domain_scope)
			VALUES ($1, $2, $3, true, '{}'::text[], $4)
			ON CONFLICT (user_id) DO UPDATE
			SET mailbox_id = EXCLUDED.mailbox_id,
			    role_preset = EXCLUDED.role_preset,
			    is_super_admin = true,
			    domain_scope = EXCLUDED.domain_scope,
			    updated_at = now()`,
			userID, mailboxID, rbac.PresetSuperAdmin, rbac.DomainScopeAll); err != nil {
			return fmt.Errorf("grant super_admin: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.platform_admins (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
			return fmt.Errorf("grant platform_admins: %w", err)
		}
	}

	if resetMFA {
		if _, err := tx.Exec(ctx,
			`UPDATE public.users SET mfa_enabled = false, mfa_secret = NULL, mfa_recovery_codes = NULL WHERE id = $1`,
			userID,
		); err != nil {
			return fmt.Errorf("reset user mfa: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE public.mailboxes SET mfa_enabled = false, mfa_secret = NULL, mfa_recovery_codes = NULL WHERE id = $1`,
			mailboxID,
		); err != nil {
			return fmt.Errorf("reset mailbox mfa: %w", err)
		}
	}

	detail, _ := json.Marshal(map[string]any{
		"actor_type":        "local_operator",
		"effective_uid":     os.Geteuid(),
		"mailbox":           email,
		"user_id":           userID,
		"mailbox_id":        mailboxID,
		"reset_mfa":         resetMFA,
		"grant_super_admin": grantSuperAdmin,
	})
	q := db.Queries(tx)
	if _, err := q.CreateAuditLog(ctx, store.CreateAuditLogParams{
		TenantID:   pgtype.Int8{Int64: tenantID, Valid: true},
		Action:     "admin.cli_recover",
		TargetType: pgtype.Text{String: "mailbox", Valid: true},
		TargetID:   pgtype.Text{String: strconv.FormatInt(mailboxID, 10), Valid: true},
		Detail:     detail,
	}); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}

	return tx.Commit(ctx)
}

func (o *pgAdminOps) BindMailbox(ctx context.Context, userEmail, mailboxEmail string) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := o.pool.PlatformTx(ctx)
	if err != nil {
		return fmt.Errorf("begin bind-mailbox tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID int64
	err = tx.QueryRow(ctx,
		`SELECT id FROM public.users WHERE lower(email) = lower($1) AND status = 'active' LIMIT 1`,
		userEmail,
	).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("active user %q not found", userEmail)
	}
	if err != nil {
		return fmt.Errorf("lookup user: %w", err)
	}

	var mailboxID, tenantID int64
	err = tx.QueryRow(ctx,
		`SELECT id, tenant_id FROM public.mailboxes WHERE lower(address) = lower($1) AND status = 'active' LIMIT 1`,
		mailboxEmail,
	).Scan(&mailboxID, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("active mailbox %q not found", mailboxEmail)
	}
	if err != nil {
		return fmt.Errorf("lookup mailbox: %w", err)
	}

	tag, err := tx.Exec(ctx,
		`UPDATE identity.admin_profiles SET mailbox_id = $2, updated_at = now() WHERE user_id = $1`,
		userID, mailboxID,
	)
	if err != nil {
		return fmt.Errorf("bind mailbox to admin profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("user %q does not have an admin_profiles record", userEmail)
	}

	detail, _ := json.Marshal(map[string]any{
		"actor_type":    "local_operator",
		"effective_uid": os.Geteuid(),
		"user_email":    userEmail,
		"user_id":       userID,
		"mailbox":       mailboxEmail,
		"mailbox_id":    mailboxID,
	})
	q := db.Queries(tx)
	if _, err := q.CreateAuditLog(ctx, store.CreateAuditLogParams{
		TenantID:   pgtype.Int8{Int64: tenantID, Valid: true},
		Action:     "admin.cli_bind_mailbox",
		TargetType: pgtype.Text{String: "admin_profile", Valid: true},
		TargetID:   pgtype.Text{String: strconv.FormatInt(userID, 10), Valid: true},
		Detail:     detail,
	}); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}

	return tx.Commit(ctx)
}

// ResetPassword sets the one account password: the mailbox credential and the
// derived console credential of the administrator bound to it, and revokes every
// session of both.
func (o *pgAdminOps) ResetPassword(ctx context.Context, email, password string) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	mailboxHash, err := domainMail.HashPasswordContext(ctx, password)
	if err != nil {
		return fmt.Errorf("hash mailbox password: %w", err)
	}
	panelHash, err := panelpassword.HashContext(ctx, password)
	if err != nil {
		return fmt.Errorf("hash console password: %w", err)
	}
	tx, err := o.pool.PlatformTx(ctx)
	if err != nil {
		return fmt.Errorf("begin reset-password tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var mailboxID, tenantID int64
	err = tx.QueryRow(ctx,
		`SELECT id, tenant_id FROM public.mailboxes WHERE lower(address) = lower($1) AND status = 'active' LIMIT 1`,
		email,
	).Scan(&mailboxID, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("active mailbox %q not found: accounts are mailbox-primary", email)
	}
	if err != nil {
		return fmt.Errorf("lookup mailbox: %w", err)
	}
	if _, err = tx.Exec(ctx,
		`UPDATE public.mailboxes SET password_hash = $2, credential_version = credential_version + 1, updated_at = now() WHERE id = $1`,
		mailboxID, mailboxHash); err != nil {
		return fmt.Errorf("set mailbox password: %w", err)
	}
	if _, err = tx.Exec(ctx,
		`UPDATE public.mailbox_sessions SET revoked_at = COALESCE(revoked_at, now()) WHERE mailbox_id = $1 AND revoked_at IS NULL`,
		mailboxID); err != nil {
		return fmt.Errorf("revoke mailbox sessions: %w", err)
	}
	// Administrators bound to the mailbox, or email-shaped administrators with the same address.
	rows, err := tx.Query(ctx,
		`SELECT u.id FROM public.users u
		 WHERE EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = u.id AND ap.mailbox_id = $1)
		    OR lower(u.email) = lower($2)`,
		mailboxID, email)
	if err != nil {
		return fmt.Errorf("find administrators: %w", err)
	}
	var userIDs []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			return fmt.Errorf("scan administrator: %w", scanErr)
		}
		userIDs = append(userIDs, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return fmt.Errorf("find administrators: %w", err)
	}
	for _, uid := range userIDs {
		if _, err = tx.Exec(ctx,
			`UPDATE public.users SET password_hash = $2, password_changed_at = now(), status = 'active' WHERE id = $1`,
			uid, panelHash); err != nil {
			return fmt.Errorf("set console password: %w", err)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM public.sessions WHERE user_id = $1`, uid); err != nil {
			return fmt.Errorf("revoke console sessions: %w", err)
		}
		if _, err = tx.Exec(ctx,
			`UPDATE identity.admin_profiles SET mailbox_id = $2, updated_at = now() WHERE user_id = $1 AND mailbox_id IS NULL`,
			uid, mailboxID); err != nil {
			return fmt.Errorf("bind administrator to mailbox: %w", err)
		}
		if _, err = tx.Exec(ctx,
			`UPDATE public.mailboxes SET user_id = $2 WHERE id = $1 AND (user_id IS NULL OR user_id = 0)`,
			mailboxID, uid); err != nil {
			return fmt.Errorf("link mailbox to administrator: %w", err)
		}
	}

	detail, _ := json.Marshal(map[string]any{
		"actor_type":    "local_operator",
		"effective_uid": os.Geteuid(),
		"mailbox":       email,
		"mailbox_id":    mailboxID,
		"admin_users":   userIDs,
	})
	q := db.Queries(tx)
	if _, err = q.CreateAuditLog(ctx, store.CreateAuditLogParams{
		TenantID:   pgtype.Int8{Int64: tenantID, Valid: true},
		Action:     "admin.cli_reset_password",
		TargetType: pgtype.Text{String: "mailbox", Valid: true},
		TargetID:   pgtype.Text{String: strconv.FormatInt(mailboxID, 10), Valid: true},
		Detail:     detail,
	}); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return tx.Commit(ctx)
}
