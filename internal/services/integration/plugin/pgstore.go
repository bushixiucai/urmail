package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against PostgreSQL integration.plugins,
// integration.tenant_plugins, integration.plugin_hooks, and integration.plugin_ui_slots.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed plugin Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

var _ Store = (*PGStore)(nil)

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return ErrNilStore
	}
	return nil
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpsertPlugin inserts or updates a plugin record and replaces its declared hooks and UI slots.
func (s *PGStore) UpsertPlugin(ctx context.Context, rec PluginRecord) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	manifestBytes, err := json.Marshal(rec.Manifest)
	if err != nil {
		return fmt.Errorf("plugin: marshal manifest: %w", err)
	}
	installedAt := rec.InstalledAt
	if installedAt.IsZero() {
		installedAt = time.Now().UTC()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`INSERT INTO integration.plugins
		 (id, version, image_digest, manifest, approved_by_operator, enabled, installed_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (id) DO UPDATE SET
		   version = EXCLUDED.version,
		   image_digest = EXCLUDED.image_digest,
		   manifest = EXCLUDED.manifest,
		   approved_by_operator = EXCLUDED.approved_by_operator,
		   enabled = EXCLUDED.enabled`,
		rec.ID, rec.Version, rec.ImageDigest, manifestBytes, rec.ApprovedByOperator, rec.Enabled, installedAt,
	); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_hooks WHERE plugin_id = $1`, rec.ID); err != nil {
		return err
	}
	for _, hm := range rec.Manifest.Hooks {
		timeoutMS := hm.TimeoutMS
		if timeoutMS <= 0 || timeoutMS > MaxHookTimeoutMS {
			timeoutMS = MaxHookTimeoutMS
		}
		failPolicy := hm.FailPolicy
		if failPolicy == "" {
			failPolicy = FailPolicyOpen
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_hooks
			 (plugin_id, stage, endpoint, timeout_ms, fail_policy, enabled)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			rec.ID, hm.Stage, hm.Endpoint, timeoutMS, failPolicy, rec.Enabled,
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_ui_slots WHERE plugin_id = $1`, rec.ID); err != nil {
		return err
	}
	for _, slot := range rec.Manifest.UISlots {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_ui_slots
			 (plugin_id, slot, label_key, iframe_url)
			 VALUES ($1, $2, $3, $4)`,
			rec.ID, slot.Slot, slot.LabelKey, slot.IframeURL,
		); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// GetPlugin returns a single plugin by ID.
func (s *PGStore) GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	var rec PluginRecord
	var manifestBytes []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, version, image_digest, manifest, approved_by_operator, enabled, installed_at
		 FROM integration.plugins
		 WHERE id = $1`,
		pluginID,
	).Scan(
		&rec.ID, &rec.Version, &rec.ImageDigest, &manifestBytes,
		&rec.ApprovedByOperator, &rec.Enabled, &rec.InstalledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
		return PluginRecord{}, fmt.Errorf("plugin: unmarshal manifest: %w", err)
	}
	return rec, nil
}

// ListPlugins returns all installed plugins ordered by ID.
func (s *PGStore) ListPlugins(ctx context.Context) ([]PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, version, image_digest, manifest, approved_by_operator, enabled, installed_at
		 FROM integration.plugins
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PluginRecord
	for rows.Next() {
		var rec PluginRecord
		var manifestBytes []byte
		if err := rows.Scan(
			&rec.ID, &rec.Version, &rec.ImageDigest, &manifestBytes,
			&rec.ApprovedByOperator, &rec.Enabled, &rec.InstalledAt,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
			return nil, fmt.Errorf("plugin: unmarshal manifest: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetPlatformConfig returns the encrypted platform-wide configuration for a plugin.
func (s *PGStore) GetPlatformConfig(ctx context.Context, pluginID string) (string, error) {
	if err := s.checkPool(); err != nil {
		return "", err
	}
	var encrypted string
	err := s.pool.QueryRow(ctx,
		`SELECT platform_config_encrypted FROM integration.plugins WHERE id = $1`,
		pluginID,
	).Scan(&encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPluginNotFound
	}
	if err != nil {
		return "", err
	}
	return encrypted, nil
}

// SetPlatformConfig persists the encrypted platform-wide configuration for a plugin.
func (s *PGStore) SetPlatformConfig(ctx context.Context, pluginID, encrypted string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE integration.plugins SET platform_config_encrypted = $2 WHERE id = $1`,
		pluginID, encrypted,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	return nil
}

// ApprovePlugin updates operator approval and enablement for a plugin and its hooks.
func (s *PGStore) ApprovePlugin(ctx context.Context, pluginID string, approved, enabled bool) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec PluginRecord
	var manifestBytes []byte
	err = tx.QueryRow(ctx,
		`UPDATE integration.plugins
		 SET approved_by_operator = $2, enabled = $3
		 WHERE id = $1
		 RETURNING id, version, image_digest, manifest, approved_by_operator, enabled, installed_at`,
		pluginID, approved, enabled,
	).Scan(
		&rec.ID, &rec.Version, &rec.ImageDigest, &manifestBytes,
		&rec.ApprovedByOperator, &rec.Enabled, &rec.InstalledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
		return PluginRecord{}, fmt.Errorf("plugin: unmarshal manifest: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_hooks SET enabled = $2 WHERE plugin_id = $1`,
		pluginID, enabled,
	); err != nil {
		return PluginRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// DeletePlugin removes a plugin and cascades to tenant bindings, hooks, and UI slots.
func (s *PGStore) DeletePlugin(ctx context.Context, pluginID string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM integration.plugins WHERE id = $1`, pluginID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	return nil
}

// UpsertTenantPlugin creates or updates a tenant plugin binding inside an RLS transaction.
func (s *PGStore) UpsertTenantPlugin(ctx context.Context, rec TenantPluginRecord) (TenantPluginRecord, error) {
	cfg := rec.Config
	if len(cfg) == 0 {
		cfg = json.RawMessage(`{}`)
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	var out TenantPluginRecord
	err := s.withTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO integration.tenant_plugins
			 (tenant_id, plugin_id, oauth_client_id, config, enabled, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 ON CONFLICT (tenant_id, plugin_id) DO UPDATE SET
			   oauth_client_id = EXCLUDED.oauth_client_id,
			   config = EXCLUDED.config,
			   enabled = EXCLUDED.enabled
			 RETURNING id, tenant_id, plugin_id, oauth_client_id, config, enabled, created_at`,
			rec.TenantID, rec.PluginID, rec.OAuthClientID, []byte(cfg), rec.Enabled, createdAt,
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.OAuthClientID,
			&out.Config, &out.Enabled, &out.CreatedAt,
		)
	})
	return out, err
}

// GetTenantPlugin retrieves a tenant plugin binding inside an RLS transaction.
func (s *PGStore) GetTenantPlugin(ctx context.Context, tenantID int64, pluginID string) (TenantPluginRecord, error) {
	var out TenantPluginRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, plugin_id, oauth_client_id, config, enabled, created_at
			 FROM integration.tenant_plugins
			 WHERE tenant_id = $1 AND plugin_id = $2`,
			tenantID, pluginID,
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.OAuthClientID,
			&out.Config, &out.Enabled, &out.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTenantNotEnabled
		}
		return err
	})
	return out, err
}

// ListTenantPlugins returns all plugin bindings for tenantID inside an RLS transaction.
func (s *PGStore) ListTenantPlugins(ctx context.Context, tenantID int64) ([]TenantPluginRecord, error) {
	var out []TenantPluginRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, plugin_id, oauth_client_id, config, enabled, created_at
			 FROM integration.tenant_plugins
			 WHERE tenant_id = $1
			 ORDER BY id ASC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var rec TenantPluginRecord
			if err := rows.Scan(
				&rec.ID, &rec.TenantID, &rec.PluginID, &rec.OAuthClientID,
				&rec.Config, &rec.Enabled, &rec.CreatedAt,
			); err != nil {
				return err
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
	return out, err
}

// SetTenantPluginEnabled updates the enabled flag for a tenant plugin binding.
func (s *PGStore) SetTenantPluginEnabled(ctx context.Context, tenantID int64, pluginID string, enabled bool) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE integration.tenant_plugins
			 SET enabled = $3
			 WHERE tenant_id = $1 AND plugin_id = $2`,
			tenantID, pluginID, enabled,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrTenantNotEnabled
		}
		return nil
	})
}

// UpdateTenantPluginConfig updates the JSON config for a tenant plugin binding.
func (s *PGStore) UpdateTenantPluginConfig(ctx context.Context, tenantID int64, pluginID string, config json.RawMessage) (TenantPluginRecord, error) {
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	var out TenantPluginRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`UPDATE integration.tenant_plugins
			 SET config = $3
			 WHERE tenant_id = $1 AND plugin_id = $2
			 RETURNING id, tenant_id, plugin_id, oauth_client_id, config, enabled, created_at`,
			tenantID, pluginID, []byte(config),
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.OAuthClientID,
			&out.Config, &out.Enabled, &out.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTenantNotEnabled
		}
		return err
	})
	return out, err
}

// ListEnabledHooksByStage returns all enabled hooks for the given SMTP stage whose parent plugin is approved and enabled.
func (s *PGStore) ListEnabledHooksByStage(ctx context.Context, stage string) ([]HookRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT h.id, h.plugin_id, h.stage, h.endpoint, h.timeout_ms, h.fail_policy, h.enabled
		 FROM integration.plugin_hooks h
		 JOIN integration.plugins p ON p.id = h.plugin_id
		 WHERE h.stage = $1
		   AND h.enabled = true
		   AND p.approved_by_operator = true
		   AND p.enabled = true
		 ORDER BY h.id ASC`,
		stage,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HookRecord
	for rows.Next() {
		var h HookRecord
		if err := rows.Scan(
			&h.ID, &h.PluginID, &h.Stage, &h.Endpoint, &h.TimeoutMS, &h.FailPolicy, &h.Enabled,
		); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
