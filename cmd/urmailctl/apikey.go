package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
)

func runAPIKey(ctx context.Context, args []string) error {
	return runAPIKeyWithWriter(ctx, args, os.Stdout)
}

func runAPIKeyWithWriter(ctx context.Context, args []string, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl apikey <create|list|revoke> [OPTIONS]")
	}

	switch args[0] {
	case "create":
		return runAPIKeyCreate(ctx, args[1:], out)
	case "list":
		return runAPIKeyList(ctx, args[1:], out)
	case "revoke":
		return runAPIKeyRevoke(ctx, args[1:], out)
	default:
		return fmt.Errorf("unknown apikey subcommand %q (expected create, list, or revoke)", args[0])
	}
}

func runAPIKeyCreate(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("apikey create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dbURLFlag := flags.String("database-url", "", "PostgreSQL connection URL (defaults to URMAIL_DATABASE_URL)")
	name := flags.String("name", "", "human-readable API key name")
	scopeLevelFlag := flags.String("scope-level", "", "scope level: platform or tenant")
	tenantIDFlag := flags.Int64("tenant-id", 0, "tenant ID (required for tenant scope-level)")
	createdBy := flags.Int64("created-by", 1, "creator user ID")
	scopesFlag := flags.String("scopes", "", "comma-separated list of scopes")
	ipAllowlistFlag := flags.String("ip-allowlist", "", "comma-separated list of CIDR prefixes")
	expiresAtFlag := flags.String("expires-at", "", "optional RFC3339 expiration timestamp")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	dbURL, err := resolveAPIKeyDatabaseURL(*dbURLFlag)
	if err != nil {
		return err
	}
	pepper, err := resolveAPIKeyPepper()
	if err != nil {
		return err
	}

	scopeLevel := apikey.ScopeLevel(strings.TrimSpace(*scopeLevelFlag))
	var tenantID *int64
	if *tenantIDFlag > 0 {
		tid := *tenantIDFlag
		tenantID = &tid
		if scopeLevel == "" {
			scopeLevel = apikey.ScopeLevelTenant
		}
	} else if scopeLevel == "" {
		scopeLevel = apikey.ScopeLevelPlatform
	}

	var scopes []string
	if strings.TrimSpace(*scopesFlag) != "" {
		for _, part := range strings.Split(*scopesFlag, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				scopes = append(scopes, trimmed)
			}
		}
	}

	var allowlist []netip.Prefix
	if strings.TrimSpace(*ipAllowlistFlag) != "" {
		for _, part := range strings.Split(*ipAllowlistFlag, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			pfx, err := netip.ParsePrefix(trimmed)
			if err != nil {
				return fmt.Errorf("invalid CIDR %q in --ip-allowlist: %w", trimmed, err)
			}
			allowlist = append(allowlist, pfx)
		}
	}

	var expiresAt *time.Time
	if strings.TrimSpace(*expiresAtFlag) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*expiresAtFlag))
		if err != nil {
			return fmt.Errorf("invalid --expires-at (expected RFC3339): %w", err)
		}
		utc := t.UTC()
		expiresAt = &utc
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	store := newPGAPIKeyStore(pool)
	svc, err := apikey.NewService(store, pepper)
	if err != nil {
		return err
	}

	res, err := svc.Create(ctx, apikey.CreateParams{
		TenantID:        tenantID,
		CreatedByUserID: *createdBy,
		Name:            *name,
		ScopeLevel:      scopeLevel,
		Scopes:          scopes,
		IPAllowlist:     allowlist,
		ExpiresAt:       expiresAt,
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"id":          res.Key.ID,
			"name":        res.Key.Name,
			"prefix":      res.Key.Prefix,
			"scope_level": res.Key.ScopeLevel,
			"tenant_id":   res.Key.TenantID,
			"scopes":      res.Key.Scopes,
			"expires_at":  res.Key.ExpiresAt,
			"created_at":  res.Key.CreatedAt,
			"token":       res.Plaintext,
		})
	}

	_, _ = fmt.Fprintf(out, "created api key id=%d prefix=%s scope_level=%s\n", res.Key.ID, res.Key.Prefix, res.Key.ScopeLevel)
	_, _ = fmt.Fprintf(out, "token: %s\n", res.Plaintext)
	return nil
}

func runAPIKeyList(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("apikey list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dbURLFlag := flags.String("database-url", "", "PostgreSQL connection URL (defaults to URMAIL_DATABASE_URL)")
	tenantIDFlag := flags.Int64("tenant-id", 0, "optional tenant ID filter")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	dbURL, err := resolveAPIKeyDatabaseURL(*dbURLFlag)
	if err != nil {
		return err
	}

	var tenantID *int64
	if *tenantIDFlag > 0 {
		tid := *tenantIDFlag
		tenantID = &tid
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	store := newPGAPIKeyStore(pool)
	keys, err := store.List(ctx, tenantID)
	if err != nil {
		return err
	}

	if *jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(keys)
	}

	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tPREFIX\tLEVEL\tTENANT\tNAME\tSCOPES\tREVOKED\tCREATED")
	for _, k := range keys {
		tenantCol := "-"
		if k.TenantID != nil {
			tenantCol = strconv.FormatInt(*k.TenantID, 10)
		}
		revokedCol := "-"
		if k.RevokedAt != nil {
			revokedCol = k.RevokedAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			k.ID, k.Prefix, k.ScopeLevel, tenantCol, k.Name,
			strings.Join(k.Scopes, ","), revokedCol, k.CreatedAt.UTC().Format(time.RFC3339),
		)
	}
	return tw.Flush()
}

func runAPIKeyRevoke(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("apikey revoke", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dbURLFlag := flags.String("database-url", "", "PostgreSQL connection URL (defaults to URMAIL_DATABASE_URL)")
	idFlag := flags.Int64("id", 0, "API key ID to revoke")
	tenantIDFlag := flags.Int64("tenant-id", 0, "optional tenant ID for tenant-scoped RLS")
	if err := flags.Parse(args); err != nil {
		return err
	}

	id := *idFlag
	if id == 0 && flags.NArg() == 1 {
		parsed, err := strconv.ParseInt(strings.TrimSpace(flags.Arg(0)), 10, 64)
		if err != nil {
			return fmt.Errorf("invalid api key id %q: %w", flags.Arg(0), err)
		}
		id = parsed
	}
	if id <= 0 {
		return fmt.Errorf("usage: urmailctl apikey revoke --id ID [--tenant-id TID] [--database-url URL]")
	}

	dbURL, err := resolveAPIKeyDatabaseURL(*dbURLFlag)
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	var tenantID *int64
	if *tenantIDFlag > 0 {
		tid := *tenantIDFlag
		tenantID = &tid
	}

	store := newPGAPIKeyStore(pool)
	if err := store.RevokeScoped(ctx, tenantID, id, time.Now().UTC()); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "revoked api key id=%d\n", id)
	return nil
}

func resolveAPIKeyDatabaseURL(flagVal string) (string, error) {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v, nil
	}
	if v := strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL_PLATFORM")); v != "" {
		return v, nil
	}
	if v := strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL")); v != "" {
		return v, nil
	}
	return "", errors.New("apikey requires --database-url, URMAIL_DATABASE_URL_PLATFORM, or URMAIL_DATABASE_URL")
}

func resolveAPIKeyPepper() (string, error) {
	if v := strings.TrimSpace(os.Getenv("URMAIL_API_KEY_PEPPER")); v != "" {
		return v, nil
	}
	if v := strings.TrimSpace(os.Getenv("URMAIL_PRINCIPAL_SECRET")); v != "" {
		return v, nil
	}
	return "", errors.New("apikey create requires URMAIL_API_KEY_PEPPER or URMAIL_PRINCIPAL_SECRET")
}

type pgAPIKeyStore struct {
	pool *pgxpool.Pool
}

func newPGAPIKeyStore(pool *pgxpool.Pool) *pgAPIKeyStore {
	return &pgAPIKeyStore{pool: pool}
}

var _ apikey.Store = (*pgAPIKeyStore)(nil)

func (s *pgAPIKeyStore) withOptionalTenantTx(ctx context.Context, tenantID *int64, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if tenantID != nil && *tenantID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(*tenantID, 10)); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *pgAPIKeyStore) Create(ctx context.Context, rec *apikey.Record) (*apikey.Record, error) {
	cidrs := make([]string, len(rec.IPAllowlist))
	for i, p := range rec.IPAllowlist {
		cidrs[i] = p.String()
	}

	var out apikey.Record
	var scopeLevel string
	var outCIDRs []string
	err := s.withOptionalTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.api_keys
			 (tenant_id, created_by_user_id, name, prefix, key_hash, scope_level, scopes, ip_allowlist, expires_at, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::cidr[], $9, $10)
			 RETURNING id, tenant_id, created_by_user_id, name, prefix, key_hash, scope_level, scopes,
			           ARRAY(SELECT host(x) || '/' || masklen(x) FROM unnest(ip_allowlist) AS x),
			           expires_at, revoked_at, last_used_at, created_at`,
			rec.TenantID, rec.CreatedByUserID, rec.Name, rec.Prefix, rec.KeyHash,
			string(rec.ScopeLevel), rec.Scopes, cidrs, rec.ExpiresAt, rec.CreatedAt,
		).Scan(
			&out.ID, &out.TenantID, &out.CreatedByUserID, &out.Name, &out.Prefix,
			&out.KeyHash, &scopeLevel, &out.Scopes, &outCIDRs,
			&out.ExpiresAt, &out.RevokedAt, &out.LastUsedAt, &out.CreatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	out.ScopeLevel = apikey.ScopeLevel(scopeLevel)
	out.IPAllowlist = parseCIDRStrings(outCIDRs)
	return &out, nil
}

func (s *pgAPIKeyStore) GetByPrefix(ctx context.Context, prefix string) (*apikey.Record, error) {
	var out apikey.Record
	var scopeLevel string
	var outCIDRs []string
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, created_by_user_id, name, prefix, key_hash, scope_level, scopes,
		        ARRAY(SELECT host(x) || '/' || masklen(x) FROM unnest(ip_allowlist) AS x),
		        expires_at, revoked_at, last_used_at, created_at
		 FROM identity.api_keys
		 WHERE prefix = $1`,
		prefix,
	).Scan(
		&out.ID, &out.TenantID, &out.CreatedByUserID, &out.Name, &out.Prefix,
		&out.KeyHash, &scopeLevel, &out.Scopes, &outCIDRs,
		&out.ExpiresAt, &out.RevokedAt, &out.LastUsedAt, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apikey.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out.ScopeLevel = apikey.ScopeLevel(scopeLevel)
	out.IPAllowlist = parseCIDRStrings(outCIDRs)
	return &out, nil
}

func (s *pgAPIKeyStore) Revoke(ctx context.Context, id int64, revokedAt time.Time) error {
	return s.RevokeScoped(ctx, nil, id, revokedAt)
}

func (s *pgAPIKeyStore) RevokeScoped(ctx context.Context, tenantID *int64, id int64, revokedAt time.Time) error {
	return s.withOptionalTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE identity.api_keys
			 SET revoked_at = $2
			 WHERE id = $1 AND revoked_at IS NULL`,
			id, revokedAt.UTC(),
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apikey.ErrNotFound
		}
		return nil
	})
}

func (s *pgAPIKeyStore) TouchLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.api_keys SET last_used_at = $2 WHERE id = $1`,
		id, usedAt.UTC(),
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apikey.ErrNotFound
	}
	return nil
}

func (s *pgAPIKeyStore) List(ctx context.Context, tenantID *int64) ([]apikey.APIKey, error) {
	var out []apikey.APIKey
	err := s.withOptionalTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, created_by_user_id, name, prefix, scope_level, scopes,
			        expires_at, revoked_at, last_used_at, created_at
			 FROM identity.api_keys
			 WHERE ($1::bigint IS NULL OR tenant_id = $1)
			 ORDER BY id ASC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var k apikey.APIKey
			var scopeLevel string
			if err := rows.Scan(
				&k.ID, &k.TenantID, &k.CreatedByUserID, &k.Name, &k.Prefix,
				&scopeLevel, &k.Scopes, &k.ExpiresAt, &k.RevokedAt, &k.LastUsedAt, &k.CreatedAt,
			); err != nil {
				return err
			}
			k.ScopeLevel = apikey.ScopeLevel(scopeLevel)
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

func parseCIDRStrings(raw []string) []netip.Prefix {
	if len(raw) == 0 {
		return []netip.Prefix{}
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}
