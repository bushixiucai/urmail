package theme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// PGStore implements Store against PostgreSQL integration.themes,
// integration.theme_packages, integration.appearance_settings,
// integration.theme_options, integration.appearance_assets, and
// integration.plugin_trusted_publishers.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed theme Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

var (
	_ Store                = (*PGStore)(nil)
	_ PreservedDeleteStore = (*PGStore)(nil)
	_ RollbackStore        = (*PGStore)(nil)
	_ CorruptThemeMarker   = (*PGStore)(nil)
)

const themeSelectColumns = `id,
		active_version,
		publisher,
		manifest,
		is_builtin,
		auto_update,
		COALESCE(NULLIF(install_source, ''), CASE WHEN is_builtin THEN 'builtin' ELSE 'unknown' END),
		status,
		incompatible_reason,
		checked_core_version,
		was_active_before_incompat,
		config_encrypted,
		COALESCE(esm_authorized, false),
		COALESCE(esm_authorized_publisher, ''),
		COALESCE(esm_render_mode, 'none'),
		installed_at,
		updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanThemeRecord(row rowScanner) (ThemeRecord, error) {
	var rec ThemeRecord
	var manifestBytes []byte
	var incompatBytes []byte
	if err := row.Scan(
		&rec.ID,
		&rec.ActiveVersion,
		&rec.Publisher,
		&manifestBytes,
		&rec.IsBuiltin,
		&rec.AutoUpdate,
		&rec.InstallSource,
		&rec.Status,
		&incompatBytes,
		&rec.CheckedCoreVersion,
		&rec.WasActiveBeforeIncompat,
		&rec.ConfigEncrypted,
		&rec.ESMAuthorized,
		&rec.ESMAuthorizedPublisher,
		&rec.ESMRenderMode,
		&rec.InstalledAt,
		&rec.UpdatedAt,
	); err != nil {
		return ThemeRecord{}, err
	}
	if len(manifestBytes) > 0 && string(manifestBytes) != "{}" && string(manifestBytes) != "null" {
		if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
			return ThemeRecord{}, newCorruptThemeError(rec, fmt.Errorf("unmarshal manifest: %w", err))
		}
	}
	if len(incompatBytes) > 0 && string(incompatBytes) != "null" {
		var rep contracts.CompatibilityReport
		if err := json.Unmarshal(incompatBytes, &rep); err != nil {
			return ThemeRecord{}, newCorruptThemeError(rec, fmt.Errorf("unmarshal incompatible_reason: %w", err))
		}
		rec.IncompatibleReason = &rep
	}
	return rec, nil
}

// newCorruptThemeError builds a CorruptThemeError that keeps the identifying
// columns of the row so the caller can still disable it by id.
func newCorruptThemeError(rec ThemeRecord, cause error) *CorruptThemeError {
	rec.Manifest = ThemeManifest{}
	rec.IncompatibleReason = nil
	return &CorruptThemeError{ThemeID: rec.ID, Record: rec, Err: cause}
}

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return ErrNilStore
	}
	return nil
}

func computeThemeESMRenderMode(manifest ThemeManifest) string {
	if manifest.Frontend != nil && strings.TrimSpace(manifest.Frontend.Entry) != "" {
		return "esm"
	}
	return "none"
}

// EnsureBuiltinTheme upserts the built-in theme record into integration.themes.
func (s *PGStore) EnsureBuiltinTheme(ctx context.Context, rec ThemeRecord) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	manifestBytes, err := json.Marshal(rec.Manifest)
	if err != nil {
		return fmt.Errorf("theme: marshal manifest: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO integration.themes
		 (id, active_version, publisher, manifest, is_builtin, auto_update, install_source, status, incompatible_reason, checked_core_version, was_active_before_incompat, installed_at, updated_at)
		 VALUES ($1, $2, $3, $4, true, false, 'builtin', 'running', NULL, '', false, now(), now())
		 ON CONFLICT (id) DO UPDATE SET
		   active_version = EXCLUDED.active_version,
		   publisher = EXCLUDED.publisher,
		   manifest = EXCLUDED.manifest,
		   is_builtin = true,
		   install_source = 'builtin',
		   status = 'running',
		   incompatible_reason = NULL,
		   was_active_before_incompat = false,
		   updated_at = now()`,
		rec.ID, rec.ActiveVersion, rec.Publisher, manifestBytes,
	)
	return err
}

// SaveThemePackage persists a .urtheme archive and upserts integration.themes.
func (s *PGStore) SaveThemePackage(ctx context.Context, pkg ThemePackageRecord, checkedCoreVersion string) (ThemePackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemePackageRecord{}, err
	}
	manifestBytes, err := json.Marshal(pkg.Manifest)
	if err != nil {
		return ThemePackageRecord{}, fmt.Errorf("theme: marshal manifest: %w", err)
	}
	installedAt := pkg.InstalledAt
	if installedAt.IsZero() {
		installedAt = time.Now().UTC()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ThemePackageRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out ThemePackageRecord
	var outManifestBytes []byte
	err = tx.QueryRow(ctx,
		`INSERT INTO integration.theme_packages
		 (theme_id, version, digest, package_bytes, signature, signature_verified, publisher, manifest, installed_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (theme_id, version) DO UPDATE SET
		   signature = CASE
		     WHEN EXCLUDED.signature_verified AND NOT integration.theme_packages.signature_verified THEN EXCLUDED.signature
		     ELSE integration.theme_packages.signature
		   END,
		   signature_verified = integration.theme_packages.signature_verified OR EXCLUDED.signature_verified
		 WHERE integration.theme_packages.digest = EXCLUDED.digest
		 RETURNING id, theme_id, version, digest, package_bytes, signature, signature_verified, publisher, manifest, installed_at`,
		pkg.ThemeID, pkg.Version, pkg.Digest, pkg.PackageBytes, pkg.Signature, pkg.SignatureVerified, pkg.Publisher, manifestBytes, installedAt,
	).Scan(
		&out.ID, &out.ThemeID, &out.Version, &out.Digest, &out.PackageBytes,
		&out.Signature, &out.SignatureVerified, &out.Publisher, &outManifestBytes, &out.InstalledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		// The conflict target exists with a different digest: published versions are immutable.
		return ThemePackageRecord{}, fmt.Errorf("%w: %s@%s", ErrPackageVersionConflict, pkg.ThemeID, pkg.Version)
	}
	if err != nil {
		return ThemePackageRecord{}, err
	}
	if err := json.Unmarshal(outManifestBytes, &out.Manifest); err != nil {
		return ThemePackageRecord{}, fmt.Errorf("theme: unmarshal manifest: %w", err)
	}

	var existed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.themes WHERE id = $1)`, pkg.ThemeID).Scan(&existed); err != nil {
		return ThemePackageRecord{}, err
	}

	autoUpdateDefault := pkg.Publisher == OfficialPublisher
	installSource := strings.TrimSpace(pkg.InstallSource)
	if installSource == "" {
		installSource = "unknown"
	}
	esmRenderMode := computeThemeESMRenderMode(pkg.Manifest)
	if _, err := tx.Exec(ctx,
		`INSERT INTO integration.themes
		 (id, active_version, publisher, manifest, is_builtin, auto_update, install_source, status, incompatible_reason, checked_core_version, was_active_before_incompat, esm_authorized, esm_authorized_publisher, esm_render_mode, installed_at, updated_at)
		 VALUES ($1, $2, $3, $4, false, $5, $6, 'stopped', NULL, $7, false, false, '', $8, $9, $9)
		 ON CONFLICT (id) DO UPDATE SET
		   active_version = EXCLUDED.active_version,
		   publisher = EXCLUDED.publisher,
		   manifest = EXCLUDED.manifest,
		   install_source = EXCLUDED.install_source,
		   incompatible_reason = NULL,
		   checked_core_version = EXCLUDED.checked_core_version,
		   status = CASE
		     WHEN integration.themes.status IN ('disabled_incompatible', 'disabled_corrupt') THEN 'stopped'
		     ELSE integration.themes.status
		   END,
		   esm_authorized = CASE
		     WHEN integration.themes.esm_authorized = true
		      AND integration.themes.esm_authorized_publisher = EXCLUDED.publisher
		      AND NOT (COALESCE(integration.themes.esm_render_mode, 'none') = 'none' AND EXCLUDED.esm_render_mode = 'esm')
		     THEN true
		     ELSE false
		   END,
		   esm_authorized_publisher = CASE
		     WHEN integration.themes.esm_authorized = true
		      AND integration.themes.esm_authorized_publisher = EXCLUDED.publisher
		      AND NOT (COALESCE(integration.themes.esm_render_mode, 'none') = 'none' AND EXCLUDED.esm_render_mode = 'esm')
		     THEN integration.themes.esm_authorized_publisher
		     ELSE ''
		   END,
		   esm_authorized_at = CASE
		     WHEN integration.themes.esm_authorized = true
		      AND integration.themes.esm_authorized_publisher = EXCLUDED.publisher
		      AND NOT (COALESCE(integration.themes.esm_render_mode, 'none') = 'none' AND EXCLUDED.esm_render_mode = 'esm')
		     THEN integration.themes.esm_authorized_at
		     ELSE NULL
		   END,
		   esm_authorized_by = CASE
		     WHEN integration.themes.esm_authorized = true
		      AND integration.themes.esm_authorized_publisher = EXCLUDED.publisher
		      AND NOT (COALESCE(integration.themes.esm_render_mode, 'none') = 'none' AND EXCLUDED.esm_render_mode = 'esm')
		     THEN integration.themes.esm_authorized_by
		     ELSE NULL
		   END,
		   esm_render_mode = EXCLUDED.esm_render_mode,
		   updated_at = EXCLUDED.updated_at`,
		pkg.ThemeID, pkg.Version, pkg.Publisher, manifestBytes, autoUpdateDefault, installSource, checkedCoreVersion, esmRenderMode, installedAt,
	); err != nil {
		return ThemePackageRecord{}, err
	}

	if !existed {
		var preservedOptions []byte
		err := tx.QueryRow(ctx,
			`SELECT options_json FROM integration.theme_preserved_options WHERE theme_id = $1`,
			pkg.ThemeID,
		).Scan(&preservedOptions)
		if err == nil {
			if len(preservedOptions) > 0 && string(preservedOptions) != "{}" {
				if _, err := tx.Exec(ctx,
					`INSERT INTO integration.theme_options (scope, domain_id, theme_id, options, updated_at)
					 VALUES ('platform', NULL, $1, $2, now())
					 ON CONFLICT (scope, theme_id) WHERE scope = 'platform' DO UPDATE SET
					   options = EXCLUDED.options,
					   updated_at = now()`,
					pkg.ThemeID, preservedOptions,
				); err != nil {
					return ThemePackageRecord{}, err
				}
			}
			if _, err := tx.Exec(ctx,
				`DELETE FROM integration.theme_preserved_options WHERE theme_id = $1`,
				pkg.ThemeID,
			); err != nil {
				return ThemePackageRecord{}, err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return ThemePackageRecord{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return ThemePackageRecord{}, err
	}
	return out, nil
}

// GetThemePackage fetches a specific stored .urtheme package version.
func (s *PGStore) GetThemePackage(ctx context.Context, themeID, version string) (ThemePackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemePackageRecord{}, err
	}
	var rec ThemePackageRecord
	var manifestBytes []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, theme_id, version, digest, package_bytes, signature, signature_verified, publisher, manifest, installed_at
		 FROM integration.theme_packages
		 WHERE theme_id = $1 AND version = $2`,
		themeID, version,
	).Scan(
		&rec.ID, &rec.ThemeID, &rec.Version, &rec.Digest, &rec.PackageBytes,
		&rec.Signature, &rec.SignatureVerified, &rec.Publisher, &manifestBytes, &rec.InstalledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemePackageRecord{}, ErrPackageNotFound
	}
	if err != nil {
		return ThemePackageRecord{}, err
	}
	if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
		return ThemePackageRecord{}, fmt.Errorf("theme: unmarshal manifest: %w", err)
	}
	return rec, nil
}

// ListThemePackages returns all stored .urtheme versions for themeID, newest first.
func (s *PGStore) ListThemePackages(ctx context.Context, themeID string) ([]ThemePackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, theme_id, version, digest, signature, publisher, manifest, installed_at
		 FROM integration.theme_packages
		 WHERE theme_id = $1
		 ORDER BY installed_at DESC, id DESC`,
		themeID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ThemePackageRecord
	for rows.Next() {
		var rec ThemePackageRecord
		var manifestBytes []byte
		if err := rows.Scan(
			&rec.ID, &rec.ThemeID, &rec.Version, &rec.Digest,
			&rec.Signature, &rec.Publisher, &manifestBytes, &rec.InstalledAt,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
			return nil, fmt.Errorf("theme: unmarshal manifest: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetTheme fetches a theme record by ID.
func (s *PGStore) GetTheme(ctx context.Context, themeID string) (ThemeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeRecord{}, err
	}
	rec, err := scanThemeRecord(s.pool.QueryRow(ctx,
		`SELECT `+themeSelectColumns+`
		 FROM integration.themes
		 WHERE id = $1`,
		themeID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrThemeNotFound
	}
	return rec, err
}

// ListThemes returns all installed themes ordered by ID.
func (s *PGStore) ListThemes(ctx context.Context) ([]ThemeRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+themeSelectColumns+`
		 FROM integration.themes
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ThemeRecord
	for rows.Next() {
		rec, err := scanThemeRecord(rows)
		if err != nil {
			// A single undecodable row must never fail the whole listing (and with
			// it core start-up): surface it as a disabled_corrupt record instead.
			var corrupt *CorruptThemeError
			if errors.As(err, &corrupt) && corrupt.ThemeID != "" {
				slog.Default().Error("theme row is corrupt; reporting it as disabled_corrupt",
					"theme_id", corrupt.ThemeID, "error", corrupt.Err)
				out = append(out, corrupt.AsRecord())
				continue
			}
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MarkThemeCorrupt persists the disabled_corrupt status for a row whose JSON
// columns cannot be decoded. It deliberately avoids scanning manifest columns.
func (s *PGStore) MarkThemeCorrupt(ctx context.Context, themeID, reason string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if IsBuiltinThemeID(themeID) {
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE integration.themes
		 SET status = $2,
		     incompatible_reason = jsonb_build_object('corrupt', true, 'reason', $3::text),
		     esm_authorized = false,
		     updated_at = now()
		 WHERE id = $1 AND is_builtin = false`,
		themeID, StatusDisabledCorrupt, reason)
	return err
}

// DeleteTheme removes a non-builtin theme while preserving its platform options for reinstall.
func (s *PGStore) DeleteTheme(ctx context.Context, themeID string) error {
	return s.DeleteThemeWithOptions(ctx, themeID, false)
}

// DeleteThemeWithOptions removes a non-builtin theme, its assignments, and its stored packages,
// optionally purging preserved options when purgeData is true.
func (s *PGStore) DeleteThemeWithOptions(ctx context.Context, themeID string, purgeData bool) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if IsBuiltinThemeID(themeID) {
		return ErrBuiltinThemeImmutable
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var isBuiltin bool
	err = tx.QueryRow(ctx, `SELECT is_builtin FROM integration.themes WHERE id = $1 FOR UPDATE`, themeID).Scan(&isBuiltin)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrThemeNotFound
	}
	if err != nil {
		return err
	}
	if isBuiltin {
		return ErrBuiltinThemeImmutable
	}

	if !purgeData {
		var optionsJSON []byte
		err := tx.QueryRow(ctx,
			`SELECT options FROM integration.theme_options WHERE scope = 'platform' AND theme_id = $1`,
			themeID,
		).Scan(&optionsJSON)
		if errors.Is(err, pgx.ErrNoRows) {
			optionsJSON = []byte("{}")
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.theme_preserved_options (theme_id, options_json, saved_at)
			 VALUES ($1, $2, now())
			 ON CONFLICT (theme_id) DO UPDATE SET
			   options_json = EXCLUDED.options_json,
			   saved_at = now()`,
			themeID, optionsJSON,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `DELETE FROM integration.theme_preserved_options WHERE theme_id = $1`, themeID); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.appearance_settings
		 SET theme_id = CASE WHEN theme_id = $1 THEN $2 ELSE theme_id END,
		     draft_theme_id = CASE WHEN draft_theme_id = $1 THEN $2 ELSE draft_theme_id END,
		     user_choice_theme_ids = array_remove(user_choice_theme_ids, $1),
		     updated_at = now()
		 WHERE theme_id = $1 OR draft_theme_id = $1 OR $1 = ANY(user_choice_theme_ids)`,
		themeID, BuiltinDefaultID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM integration.themes WHERE id = $1`, themeID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM integration.theme_packages WHERE theme_id = $1`, themeID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RollbackTheme switches a theme's active version back to targetVersion from integration.theme_packages.
func (s *PGStore) RollbackTheme(ctx context.Context, themeID, targetVersion string) (ThemeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeRecord{}, err
	}
	if IsBuiltinThemeID(themeID) {
		return ThemeRecord{}, ErrBuiltinThemeImmutable
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ThemeRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var isBuiltin bool
	err = tx.QueryRow(ctx, `SELECT is_builtin FROM integration.themes WHERE id = $1 FOR UPDATE`, themeID).Scan(&isBuiltin)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrThemeNotFound
	}
	if err != nil {
		return ThemeRecord{}, err
	}
	if isBuiltin {
		return ThemeRecord{}, ErrBuiltinThemeImmutable
	}

	var publisher string
	var manifestBytes []byte
	err = tx.QueryRow(ctx,
		`SELECT publisher, manifest
		 FROM integration.theme_packages
		 WHERE theme_id = $1 AND version = $2`,
		themeID, targetVersion,
	).Scan(&publisher, &manifestBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrPackageNotFound
	}
	if err != nil {
		return ThemeRecord{}, err
	}

	var manifest ThemeManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return ThemeRecord{}, fmt.Errorf("theme: unmarshal manifest: %w", err)
	}

	esmRenderMode := computeThemeESMRenderMode(manifest)
	rec, err := scanThemeRecord(tx.QueryRow(ctx,
		`UPDATE integration.themes
		 SET active_version = $2,
		     publisher = $3,
		     manifest = $4,
		     status = CASE
		       WHEN status IN ('disabled_incompatible', 'disabled_corrupt') THEN 'stopped'
		       ELSE status
		     END,
		     incompatible_reason = NULL,
		     esm_authorized = CASE
		       WHEN esm_authorized = true
		        AND esm_authorized_publisher = $3
		        AND NOT (COALESCE(esm_render_mode, 'none') = 'none' AND $5 = 'esm')
		       THEN true
		       ELSE false
		     END,
		     esm_authorized_publisher = CASE
		       WHEN esm_authorized = true
		        AND esm_authorized_publisher = $3
		        AND NOT (COALESCE(esm_render_mode, 'none') = 'none' AND $5 = 'esm')
		       THEN esm_authorized_publisher
		       ELSE ''
		     END,
		     esm_authorized_at = CASE
		       WHEN esm_authorized = true
		        AND esm_authorized_publisher = $3
		        AND NOT (COALESCE(esm_render_mode, 'none') = 'none' AND $5 = 'esm')
		       THEN esm_authorized_at
		       ELSE NULL
		     END,
		     esm_authorized_by = CASE
		       WHEN esm_authorized = true
		        AND esm_authorized_publisher = $3
		        AND NOT (COALESCE(esm_render_mode, 'none') = 'none' AND $5 = 'esm')
		       THEN esm_authorized_by
		       ELSE NULL
		     END,
		     esm_render_mode = $5,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+themeSelectColumns,
		themeID, targetVersion, publisher, manifestBytes, esmRenderMode,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrThemeNotFound
	}
	if err != nil {
		return ThemeRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ThemeRecord{}, err
	}
	return rec, nil
}

// DeleteStaleBuiltinTheme removes a retired built-in theme (not in builtinThemeRegistry)
// and its stored packages. Active built-in themes are always rejected.
func (s *PGStore) DeleteStaleBuiltinTheme(ctx context.Context, themeID string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if IsBuiltinThemeID(themeID) {
		return ErrBuiltinThemeImmutable
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM integration.themes WHERE id = $1 AND is_builtin = true`, themeID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM integration.theme_packages WHERE theme_id = $1`, themeID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetThemeCompatState updates compatibility status, reason, and rollback state on integration.themes.
func (s *PGStore) SetThemeCompatState(
	ctx context.Context,
	themeID, status string,
	incompatibleReason *contracts.CompatibilityReport,
	checkedCoreVersion string,
	wasActiveBeforeIncompat bool,
) (ThemeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeRecord{}, err
	}
	var reasonParam any
	if incompatibleReason != nil {
		b, err := json.Marshal(incompatibleReason)
		if err != nil {
			return ThemeRecord{}, fmt.Errorf("theme: marshal incompatible_reason: %w", err)
		}
		reasonParam = b
	}

	rec, err := scanThemeRecord(s.pool.QueryRow(ctx,
		`UPDATE integration.themes
		 SET status = $2,
		     incompatible_reason = $3,
		     checked_core_version = $4,
		     was_active_before_incompat = $5,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+themeSelectColumns,
		themeID, status, reasonParam, checkedCoreVersion, wasActiveBeforeIncompat,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrThemeNotFound
	}
	return rec, err
}

// SetThemeAutoUpdate updates a theme's auto_update flag.
func (s *PGStore) SetThemeAutoUpdate(ctx context.Context, themeID string, autoUpdate bool) (ThemeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeRecord{}, err
	}
	rec, err := scanThemeRecord(s.pool.QueryRow(ctx,
		`UPDATE integration.themes
		 SET auto_update = $2,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+themeSelectColumns,
		themeID, autoUpdate,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRecord{}, ErrThemeNotFound
	}
	return rec, err
}

// AssignTheme assigns themeID to the platform or a specific domain.
func (s *PGStore) AssignTheme(ctx context.Context, scope string, domainID *int64, themeID string) error {
	if err := s.checkPool(); err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists int
	err = tx.QueryRow(ctx, `SELECT 1 FROM integration.themes WHERE id = $1`, themeID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrThemeNotFound
	}
	if err != nil {
		return err
	}

	switch scope {
	case ScopePlatform:
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, published_at, updated_at)
			 VALUES ('platform', NULL, $1, now(), now())
			 ON CONFLICT (scope) WHERE scope = 'platform'
			 DO UPDATE SET theme_id = EXCLUDED.theme_id, draft_theme_id = NULL, updated_at = now()`,
			themeID,
		); err != nil {
			return err
		}
	case ScopeDomain:
		if domainID == nil || *domainID <= 0 {
			return ErrInvalidScope
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, published_at, updated_at)
			 VALUES ('domain', $1, $2, now(), now())
			 ON CONFLICT (scope, domain_id) WHERE scope = 'domain' AND domain_id IS NOT NULL
			 DO UPDATE SET theme_id = EXCLUDED.theme_id, draft_theme_id = NULL, updated_at = now()`,
			*domainID, themeID,
		); err != nil {
			return err
		}
	default:
		return ErrInvalidScope
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.themes
		 SET status = 'running', updated_at = now()
		 WHERE id = $1 AND status = 'stopped'`,
		themeID,
	); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// GetThemeAssignment returns the assignment for scope and optional domainID.
func (s *PGStore) GetThemeAssignment(ctx context.Context, scope string, domainID *int64) (ThemeAssignmentRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeAssignmentRecord{}, err
	}
	var out ThemeAssignmentRecord
	var err error
	switch scope {
	case ScopePlatform:
		err = s.pool.QueryRow(ctx,
			`SELECT scope, domain_id, theme_id
			 FROM integration.appearance_settings
			 WHERE scope = 'platform'`,
		).Scan(&out.Scope, &out.DomainID, &out.ThemeID)
	case ScopeDomain:
		if domainID == nil || *domainID <= 0 {
			return ThemeAssignmentRecord{}, ErrInvalidScope
		}
		err = s.pool.QueryRow(ctx,
			`SELECT scope, domain_id, theme_id
			 FROM integration.appearance_settings
			 WHERE scope = 'domain' AND domain_id = $1`,
			*domainID,
		).Scan(&out.Scope, &out.DomainID, &out.ThemeID)
	default:
		return ThemeAssignmentRecord{}, ErrInvalidScope
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeAssignmentRecord{}, ErrThemeNotFound
	}
	return out, err
}

// ListThemeAssignments returns all platform and domain theme assignments.
func (s *PGStore) ListThemeAssignments(ctx context.Context) ([]ThemeAssignmentRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT scope, domain_id, theme_id
		 FROM integration.appearance_settings
		 ORDER BY scope ASC, domain_id ASC NULLS FIRST`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ThemeAssignmentRecord
	for rows.Next() {
		var rec ThemeAssignmentRecord
		if err := rows.Scan(&rec.Scope, &rec.DomainID, &rec.ThemeID); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetTrustedPublisher fetches a trusted publisher record from integration.plugin_trusted_publishers.
// Revoked publishers (revoked_at IS NOT NULL) are rejected with ErrUntrustedPublisher.
func (s *PGStore) GetTrustedPublisher(ctx context.Context, publisher string) (TrustedPublisherRecord, error) {
	if err := s.checkPool(); err != nil {
		return TrustedPublisherRecord{}, err
	}
	var out TrustedPublisherRecord
	err := s.pool.QueryRow(ctx,
		`SELECT publisher, public_key_b64, builtin, added_by, added_at, revoked_at
		 FROM integration.plugin_trusted_publishers
		 WHERE publisher = $1`,
		publisher,
	).Scan(&out.Publisher, &out.PublicKeyB64, &out.Builtin, &out.AddedBy, &out.AddedAt, &out.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return TrustedPublisherRecord{}, ErrUntrustedPublisher
	}
	if err != nil {
		return TrustedPublisherRecord{}, err
	}
	if out.RevokedAt != nil {
		return TrustedPublisherRecord{}, ErrUntrustedPublisher
	}
	return out, nil
}
