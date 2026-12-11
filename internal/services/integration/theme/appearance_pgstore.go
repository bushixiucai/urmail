package theme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements AppearanceStore against PostgreSQL integration.appearance_settings,
// integration.theme_options, integration.appearance_assets, and
// integration.appearance_migration_reports.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed AppearanceStore.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return ErrNilStore
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

// AppearanceStore defines persistence for appearance settings,
// per-theme options, safe binary assets, and legacy brand migration reports.
type AppearanceStore interface {
	GetAppearanceSettings(ctx context.Context, scope string, domainID *int64) (AppearanceSettingsRecord, error)
	SaveAppearanceDraft(ctx context.Context, scope string, domainID *int64, draftThemeID *string, identityDraft *SiteIdentity, userChoiceEnabled *bool, userChoiceThemeIDs []string, inheritUserChoice bool) (AppearanceSettingsRecord, error)
	PublishAppearance(ctx context.Context, scope string, domainID *int64, expectedRevision int64, actorID int64) (AppearanceSettingsRecord, error)
	DiscardAppearanceDraft(ctx context.Context, scope string, domainID *int64) (AppearanceSettingsRecord, error)
	ResetDomainInheritance(ctx context.Context, domainID int64, keys []string) error
	GetThemeOptions(ctx context.Context, scope string, domainID *int64, themeID string) (ThemeOptionsRecord, error)
	SaveThemeOptionsDraft(ctx context.Context, scope string, domainID *int64, themeID string, opts ThemeOptionsPayload) (ThemeOptionsRecord, error)
	SaveAppearanceAsset(ctx context.Context, asset AppearanceAssetRecord) (AppearanceAssetRecord, error)
	GetAppearanceAsset(ctx context.Context, sha256Hex string) (AppearanceAssetRecord, error)
	ListAppearanceMigrationReports(ctx context.Context) ([]AppearanceMigrationReport, error)
	DeleteAppearanceMigrationReport(ctx context.Context, id int64) error
}

var _ AppearanceStore = (*PGStore)(nil)

func validateAppearanceScope(scope string, domainID *int64) error {
	switch scope {
	case ScopePlatform:
		if domainID != nil {
			return fmt.Errorf("%w: platform scope must not specify domain_id", ErrInvalidScope)
		}
		return nil
	case ScopeDomain:
		if domainID == nil || *domainID <= 0 {
			return fmt.Errorf("%w: domain scope requires positive domain_id", ErrInvalidScope)
		}
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrInvalidScope, scope)
	}
}

func scanAppearanceSettings(row rowScanner) (AppearanceSettingsRecord, error) {
	var rec AppearanceSettingsRecord
	var identityBytes, identityDraftBytes []byte
	var userChoice *bool
	if err := row.Scan(
		&rec.ID,
		&rec.Scope,
		&rec.DomainID,
		&rec.ThemeID,
		&rec.DraftThemeID,
		&identityBytes,
		&identityDraftBytes,
		&userChoice,
		&rec.UserChoiceThemeIDs,
		&rec.Revision,
		&rec.PublishedAt,
		&rec.PublishedBy,
		&rec.UpdatedAt,
	); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	rec.UserChoiceInherited = rec.Scope == ScopeDomain && userChoice == nil
	if userChoice != nil {
		rec.UserChoiceEnabled = *userChoice
	}
	if len(identityBytes) > 0 && string(identityBytes) != "null" {
		if err := json.Unmarshal(identityBytes, &rec.Identity); err != nil {
			return AppearanceSettingsRecord{}, fmt.Errorf("theme: unmarshal identity: %w", err)
		}
	}
	if len(identityDraftBytes) > 0 && string(identityDraftBytes) != "null" {
		var draft SiteIdentity
		if err := json.Unmarshal(identityDraftBytes, &draft); err != nil {
			return AppearanceSettingsRecord{}, fmt.Errorf("theme: unmarshal identity_draft: %w", err)
		}
		rec.IdentityDraft = &draft
	}
	if rec.UserChoiceThemeIDs == nil {
		rec.UserChoiceThemeIDs = []string{}
	}
	return rec, nil
}

// GetAppearanceSettings returns appearance settings for platform or domain scope.
func (s *PGStore) GetAppearanceSettings(ctx context.Context, scope string, domainID *int64) (AppearanceSettingsRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return AppearanceSettingsRecord{}, err
	}

	var row pgx.Row
	if scope == ScopePlatform {
		row = s.pool.QueryRow(ctx,
			`SELECT id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
			        user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at
			 FROM integration.appearance_settings
			 WHERE scope = 'platform'`)
	} else {
		row = s.pool.QueryRow(ctx,
			`SELECT id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
			        user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at
			 FROM integration.appearance_settings
			 WHERE scope = 'domain' AND domain_id = $1`, *domainID)
	}

	rec, err := scanAppearanceSettings(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppearanceSettingsRecord{}, ErrThemeNotFound
	}
	return rec, err
}

// SaveAppearanceDraft upserts draft fields into integration.appearance_settings.
func (s *PGStore) SaveAppearanceDraft(
	ctx context.Context,
	scope string,
	domainID *int64,
	draftThemeID *string,
	identityDraft *SiteIdentity,
	userChoiceEnabled *bool,
	userChoiceThemeIDs []string,
	inheritUserChoice bool,
) (AppearanceSettingsRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if inheritUserChoice && (scope != ScopeDomain || userChoiceEnabled != nil || userChoiceThemeIDs != nil) {
		return AppearanceSettingsRecord{}, ErrInvalidScope
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return AppearanceSettingsRecord{}, err
	}

	var idDraftBytes []byte
	if identityDraft != nil {
		cleanID, err := ValidateSiteIdentity(*identityDraft)
		if err != nil {
			return AppearanceSettingsRecord{}, err
		}
		idDraftBytes, err = json.Marshal(cleanID)
		if err != nil {
			return AppearanceSettingsRecord{}, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Ensure target row exists.
	if scope == ScopePlatform {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.appearance_settings (scope, domain_id, theme_id)
			 VALUES ('platform', NULL, $1)
			 ON CONFLICT (scope) WHERE scope = 'platform' DO NOTHING`, BuiltinDefaultID); err != nil {
			return AppearanceSettingsRecord{}, err
		}
	} else {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, user_choice_enabled)
			 VALUES ('domain', $1, $2, NULL)
			 ON CONFLICT (scope, domain_id) WHERE scope = 'domain' AND domain_id IS NOT NULL DO NOTHING`,
			*domainID, BuiltinDefaultID); err != nil {
			return AppearanceSettingsRecord{}, err
		}
	}

	whereClause := "scope = 'platform'"
	args := []any{draftThemeID, idDraftBytes, userChoiceEnabled, userChoiceThemeIDs, inheritUserChoice}
	if scope == ScopeDomain {
		whereClause = "scope = 'domain' AND domain_id = $6"
		args = append(args, *domainID)
	}

	query := fmt.Sprintf(`
		UPDATE integration.appearance_settings
		SET draft_theme_id = COALESCE($1, draft_theme_id),
		    identity_draft = COALESCE($2::jsonb, identity_draft),
		    user_choice_enabled = CASE WHEN $5::boolean THEN NULL ELSE
		        COALESCE($3, user_choice_enabled, CASE WHEN cardinality($4::text[]) > 0 THEN false END) END,
		    user_choice_theme_ids = CASE WHEN $5 THEN '{}'::text[] ELSE COALESCE($4, user_choice_theme_ids) END,
		    updated_at = now()
		WHERE %s
		RETURNING id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
		          user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at`,
		whereClause,
	)

	rec, err := scanAppearanceSettings(tx.QueryRow(ctx, query, args...))
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	return rec, nil
}

// PublishAppearance atomically promotes appearance_settings and theme_options drafts to published.
func (s *PGStore) PublishAppearance(ctx context.Context, scope string, domainID *int64, expectedRevision int64, actorID int64) (AppearanceSettingsRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return AppearanceSettingsRecord{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var whereClause string
	var args []any
	if scope == ScopePlatform {
		whereClause = "scope = 'platform'"
		args = []any{actorID}
	} else {
		whereClause = "scope = 'domain' AND domain_id = $2"
		args = []any{actorID, *domainID}
	}

	if expectedRevision > 0 {
		whereClause += fmt.Sprintf(" AND revision = $%d", len(args)+1)
		args = append(args, expectedRevision)
	}

	query := fmt.Sprintf(`
		UPDATE integration.appearance_settings
		SET theme_id = COALESCE(draft_theme_id, theme_id),
		    draft_theme_id = NULL,
		    identity = COALESCE(identity_draft, identity),
		    identity_draft = NULL,
		    revision = revision + 1,
		    published_at = now(),
		    published_by = $1,
		    updated_at = now()
		WHERE %s
		RETURNING id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
		          user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at`,
		whereClause,
	)

	rec, err := scanAppearanceSettings(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return AppearanceSettingsRecord{}, ErrRevisionConflict
	}
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}

	// Promote all theme_options drafts for this scope/domain.
	if scope == ScopePlatform {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.theme_options
			 SET options = COALESCE(options_draft, options),
			     options_draft = NULL,
			     revision = revision + 1,
			     updated_at = now()
			 WHERE scope = 'platform' AND options_draft IS NOT NULL`); err != nil {
			return AppearanceSettingsRecord{}, err
		}
	} else {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.theme_options
			 SET options = COALESCE(options_draft, options),
			     options_draft = NULL,
			     revision = revision + 1,
			     updated_at = now()
			 WHERE scope = 'domain' AND domain_id = $1 AND options_draft IS NOT NULL`,
			*domainID); err != nil {
			return AppearanceSettingsRecord{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	return rec, nil
}

// DiscardAppearanceDraft clears unpublished drafts for appearance_settings and theme_options.
func (s *PGStore) DiscardAppearanceDraft(ctx context.Context, scope string, domainID *int64) (AppearanceSettingsRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return AppearanceSettingsRecord{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec AppearanceSettingsRecord
	if scope == ScopePlatform {
		rec, err = scanAppearanceSettings(tx.QueryRow(ctx,
			`UPDATE integration.appearance_settings
			 SET draft_theme_id = NULL, identity_draft = NULL, updated_at = now()
			 WHERE scope = 'platform'
			 RETURNING id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
			           user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at`))
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE integration.theme_options SET options_draft = NULL, updated_at = now() WHERE scope = 'platform'`)
		}
	} else {
		rec, err = scanAppearanceSettings(tx.QueryRow(ctx,
			`UPDATE integration.appearance_settings
			 SET draft_theme_id = NULL, identity_draft = NULL, updated_at = now()
			 WHERE scope = 'domain' AND domain_id = $1
			 RETURNING id, scope, domain_id, theme_id, draft_theme_id, identity, identity_draft,
			           user_choice_enabled, user_choice_theme_ids, revision, published_at, published_by, updated_at`,
			*domainID))
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE integration.theme_options SET options_draft = NULL, updated_at = now() WHERE scope = 'domain' AND domain_id = $1`, *domainID)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AppearanceSettingsRecord{}, ErrThemeNotFound
	}
	if err != nil {
		return AppearanceSettingsRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AppearanceSettingsRecord{}, err
	}
	return rec, nil
}

// ResetDomainInheritance removes domain overrides (either all or specific identity keys).
func (s *PGStore) ResetDomainInheritance(ctx context.Context, domainID int64, keys []string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if domainID <= 0 {
		return ErrInvalidScope
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if len(keys) == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM integration.appearance_settings WHERE scope = 'domain' AND domain_id = $1`, domainID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM integration.theme_options WHERE scope = 'domain' AND domain_id = $1`, domainID); err != nil {
			return err
		}
	} else {
		for _, k := range keys {
			switch k {
			case "theme_id":
				_, err = tx.Exec(ctx, `DELETE FROM integration.appearance_settings WHERE scope = 'domain' AND domain_id = $1`, domainID)
			case "options":
				_, err = tx.Exec(ctx, `DELETE FROM integration.theme_options WHERE scope = 'domain' AND domain_id = $1`, domainID)
			default:
				_, err = tx.Exec(ctx,
					`UPDATE integration.appearance_settings
					 SET identity = COALESCE(identity, '{}'::jsonb) - $2,
					     identity_draft = CASE WHEN identity_draft IS NOT NULL THEN identity_draft - $2 ELSE NULL END,
					     updated_at = now()
					 WHERE scope = 'domain' AND domain_id = $1`, domainID, k)
			}
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// GetThemeOptions returns options for (scope, domainID, themeID).
func (s *PGStore) GetThemeOptions(ctx context.Context, scope string, domainID *int64, themeID string) (ThemeOptionsRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeOptionsRecord{}, err
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return ThemeOptionsRecord{}, err
	}

	var rec ThemeOptionsRecord
	var optsBytes, draftBytes []byte
	var err error
	if scope == ScopePlatform {
		err = s.pool.QueryRow(ctx,
			`SELECT id, scope, domain_id, theme_id, options, options_draft, revision, updated_at
			 FROM integration.theme_options
			 WHERE scope = 'platform' AND theme_id = $1`, themeID).Scan(
			&rec.ID, &rec.Scope, &rec.DomainID, &rec.ThemeID, &optsBytes, &draftBytes, &rec.Revision, &rec.UpdatedAt,
		)
	} else {
		err = s.pool.QueryRow(ctx,
			`SELECT id, scope, domain_id, theme_id, options, options_draft, revision, updated_at
			 FROM integration.theme_options
			 WHERE scope = 'domain' AND domain_id = $1 AND theme_id = $2`, *domainID, themeID).Scan(
			&rec.ID, &rec.Scope, &rec.DomainID, &rec.ThemeID, &optsBytes, &draftBytes, &rec.Revision, &rec.UpdatedAt,
		)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeOptionsRecord{Scope: scope, DomainID: domainID, ThemeID: themeID}, nil
	}
	if err != nil {
		return ThemeOptionsRecord{}, err
	}
	if len(optsBytes) > 0 && string(optsBytes) != "null" {
		_ = json.Unmarshal(optsBytes, &rec.Options)
	}
	if len(draftBytes) > 0 && string(draftBytes) != "null" {
		var d ThemeOptionsPayload
		if json.Unmarshal(draftBytes, &d) == nil {
			rec.OptionsDraft = &d
		}
	}
	return rec, nil
}

// SaveThemeOptionsDraft upserts options_draft for (scope, domainID, themeID).
func (s *PGStore) SaveThemeOptionsDraft(ctx context.Context, scope string, domainID *int64, themeID string, opts ThemeOptionsPayload) (ThemeOptionsRecord, error) {
	if err := s.checkPool(); err != nil {
		return ThemeOptionsRecord{}, err
	}
	if err := validateAppearanceScope(scope, domainID); err != nil {
		return ThemeOptionsRecord{}, err
	}
	clean, err := ValidateThemeOptions(opts)
	if err != nil {
		return ThemeOptionsRecord{}, err
	}
	draftBytes, err := json.Marshal(clean)
	if err != nil {
		return ThemeOptionsRecord{}, err
	}

	var rec ThemeOptionsRecord
	var optsBytes, outDraftBytes []byte
	if scope == ScopePlatform {
		err = s.pool.QueryRow(ctx,
			`INSERT INTO integration.theme_options (scope, domain_id, theme_id, options_draft, updated_at)
			 VALUES ('platform', NULL, $1, $2::jsonb, now())
			 ON CONFLICT (scope, theme_id) WHERE scope = 'platform' DO UPDATE SET
			   options_draft = EXCLUDED.options_draft,
			   updated_at = now()
			 RETURNING id, scope, domain_id, theme_id, options, options_draft, revision, updated_at`,
			themeID, draftBytes).Scan(
			&rec.ID, &rec.Scope, &rec.DomainID, &rec.ThemeID, &optsBytes, &outDraftBytes, &rec.Revision, &rec.UpdatedAt,
		)
	} else {
		err = s.pool.QueryRow(ctx,
			`INSERT INTO integration.theme_options (scope, domain_id, theme_id, options_draft, updated_at)
			 VALUES ('domain', $1, $2, $3::jsonb, now())
			 ON CONFLICT (scope, domain_id, theme_id) WHERE scope = 'domain' AND domain_id IS NOT NULL DO UPDATE SET
			   options_draft = EXCLUDED.options_draft,
			   updated_at = now()
			 RETURNING id, scope, domain_id, theme_id, options, options_draft, revision, updated_at`,
			*domainID, themeID, draftBytes).Scan(
			&rec.ID, &rec.Scope, &rec.DomainID, &rec.ThemeID, &optsBytes, &outDraftBytes, &rec.Revision, &rec.UpdatedAt,
		)
	}
	if err != nil {
		return ThemeOptionsRecord{}, err
	}
	if len(optsBytes) > 0 && string(optsBytes) != "null" {
		_ = json.Unmarshal(optsBytes, &rec.Options)
	}
	if len(outDraftBytes) > 0 && string(outDraftBytes) != "null" {
		var d ThemeOptionsPayload
		if json.Unmarshal(outDraftBytes, &d) == nil {
			rec.OptionsDraft = &d
		}
	}
	return rec, nil
}

// SaveAppearanceAsset stores a deduplicated safe image asset by SHA-256.
func (s *PGStore) SaveAppearanceAsset(ctx context.Context, asset AppearanceAssetRecord) (AppearanceAssetRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceAssetRecord{}, err
	}
	var out AppearanceAssetRecord
	err := s.pool.QueryRow(ctx,
		`INSERT INTO integration.appearance_assets (sha256, mime, size_bytes, bytes, created_by)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (sha256) DO UPDATE SET sha256 = EXCLUDED.sha256
		 RETURNING sha256, mime, size_bytes, bytes, created_by, created_at`,
		asset.SHA256, asset.MIME, asset.SizeBytes, asset.Bytes, asset.CreatedBy,
	).Scan(&out.SHA256, &out.MIME, &out.SizeBytes, &out.Bytes, &out.CreatedBy, &out.CreatedAt)
	return out, err
}

// GetAppearanceAsset retrieves a stored image asset by SHA-256.
func (s *PGStore) GetAppearanceAsset(ctx context.Context, sha256Hex string) (AppearanceAssetRecord, error) {
	if err := s.checkPool(); err != nil {
		return AppearanceAssetRecord{}, err
	}
	var out AppearanceAssetRecord
	err := s.pool.QueryRow(ctx,
		`SELECT sha256, mime, size_bytes, bytes, created_by, created_at
		 FROM integration.appearance_assets
		 WHERE sha256 = $1`, sha256Hex,
	).Scan(&out.SHA256, &out.MIME, &out.SizeBytes, &out.Bytes, &out.CreatedBy, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppearanceAssetRecord{}, ErrAssetRecordMissing
	}
	return out, err
}

// ListAppearanceMigrationReports lists any legacy brands that could not be auto-mapped to a domain.
func (s *PGStore) ListAppearanceMigrationReports(ctx context.Context) ([]AppearanceMigrationReport, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, brand_id, brand_slug, brand_name, reason, payload, created_at
		 FROM integration.appearance_migration_reports
		 ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AppearanceMigrationReport
	for rows.Next() {
		var r AppearanceMigrationReport
		if err := rows.Scan(&r.ID, &r.BrandID, &r.BrandSlug, &r.BrandName, &r.Reason, &r.Payload, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteAppearanceMigrationReport dismisses one migration report by id, or all when id <= 0.
func (s *PGStore) DeleteAppearanceMigrationReport(ctx context.Context, id int64) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if id <= 0 {
		_, err := s.pool.Exec(ctx, `DELETE FROM integration.appearance_migration_reports`)
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM integration.appearance_migration_reports WHERE id = $1`, id)
	return err
}
