package handlers

// SQLite public branding reads for the slice runtime (pm-be-brand174
// -sqlite-public-read-delivery-1). The three public lookups mirror the PG
// sources (internal/store/generated/postgres/platform_brand_public.sql.go)
// with the dialect adaptations: ?N placeholders, explicit application-layer
// binding where the PG statements relied on RLS/current_setting, and
// status='active' preserved on both engines. Nullable URL/color columns are
// scanned via sql.NullString and mapped to pgtype.Text.

import (
	"context"
	"database/sql"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/store"
)

// SQLiteBrandingPublicStore serves the public branding reads from the slice
// SQLite database.
type SQLiteBrandingPublicStore struct {
	DB *sql.DB
}

func nullToPgtypeText(v sql.NullString) pgtype.Text {
	if !v.Valid {
		return pgtype.Text{}
	}
	return pgtype.Text{String: v.String, Valid: true}
}

// PublicBrandByHost resolves the active brand bound to the request host
// (brand_hosts mapping, both sides active).
func (s *SQLiteBrandingPublicStore) PublicBrandByHost(ctx context.Context, hostname string) (store.PublicBrandByHostRow, error) {
	var r store.PublicBrandByHostRow
	row := s.DB.QueryRowContext(ctx,
		`SELECT b.id, b.slug, b.name, b.theme, b.logo_url, b.favicon_url, b.primary_color
		   FROM brands b JOIN brand_hosts h ON h.brand_id = b.id
		  WHERE h.hostname = ?1 AND b.status = 'active' AND h.status = 'active'`, hostname)
	var logo, favicon, primary sql.NullString
	err := row.Scan(&r.ID, &r.Slug, &r.Name, &r.Theme, &logo, &favicon, &primary)
	if err != nil {
		return r, err
	}
	r.LogoUrl = nullToPgtypeText(logo)
	r.FaviconUrl = nullToPgtypeText(favicon)
	r.PrimaryColor = nullToPgtypeText(primary)
	return r, nil
}

// PublicBrandBySlug resolves an active brand by slug.
func (s *SQLiteBrandingPublicStore) PublicBrandBySlug(ctx context.Context, slug string) (store.PublicBrandBySlugRow, error) {
	var r store.PublicBrandBySlugRow
	row := s.DB.QueryRowContext(ctx,
		`SELECT id, slug, name, theme, logo_url, favicon_url, primary_color
		   FROM brands WHERE slug = ?1 AND status = 'active'`, slug)
	var logo, favicon, primary sql.NullString
	err := row.Scan(&r.ID, &r.Slug, &r.Name, &r.Theme, &r.LogoUrl, &r.FaviconUrl, &r.PrimaryColor)
	if err != nil {
		return r, err
	}
	r.LogoUrl = nullToPgtypeText(logo)
	r.FaviconUrl = nullToPgtypeText(favicon)
	r.PrimaryColor = nullToPgtypeText(primary)
	return r, nil
}

// PlatformPublicThemeSettings returns the theme override entries for the
// platform scope and the given brand scope (merged by BuildEffectiveTheme).
func (s *SQLiteBrandingPublicStore) PlatformPublicThemeSettings(ctx context.Context, brandID int64) ([]store.PlatformPublicThemeSettingsRow, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT scope, scope_id, key, value FROM settings WHERE key = 'theme'
		  AND ((scope = 'platform' AND scope_id = 0) OR (scope = 'brand' AND scope_id = ?1))
		  ORDER BY scope, scope_id, key`, brandID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.PlatformPublicThemeSettingsRow, 0, 8)
	for rows.Next() {
		var r store.PlatformPublicThemeSettingsRow
		if err := rows.Scan(&r.Scope, &r.ScopeID, &r.Key, &r.Value); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
