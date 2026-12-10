package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const pluginChangedChannel = "urmail_plugin_changed"

// PGStore implements Store and V2Store against PostgreSQL.
type PGStore struct {
	pool *pgxpool.Pool

	logger *zap.Logger
	// corruptLogged de-duplicates corrupt-row log lines (id + error) so that frequent
	// list calls do not flood the log.
	corruptLogged sync.Map
}

// NewPGStore returns a PostgreSQL-backed plugin Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// SetLogger installs the logger used to report corrupt plugin rows.
func (s *PGStore) SetLogger(l *zap.Logger) {
	if s != nil {
		s.logger = l
	}
}

var (
	_ Store                   = (*PGStore)(nil)
	_ V2Store                 = (*PGStore)(nil)
	_ CompatStore             = (*PGStore)(nil)
	_ OAuthSecretStore        = (*PGStore)(nil)
	_ PreservedUninstallStore = (*PGStore)(nil)
)

const pluginSelectColumns = `id,
		        COALESCE(NULLIF(active_version, ''), version),
		        COALESCE(active_version, ''),
		        COALESCE(publisher, ''),
		        image_digest,
		        manifest,
		        approved_by_operator,
		        enabled,
		        COALESCE(approved_scopes, '{}'),
		        COALESCE(approved_hosts, '{}'),
		        COALESCE(approved_host_capabilities, '{}'),
		        COALESCE(approved_hooks, '[]'::jsonb),
		        COALESCE(approved_backend_hooks, '[]'::jsonb),
		        COALESCE(oauth_client_id, ''),
		        COALESCE(oauth_client_secret_encrypted, ''),
		        COALESCE(NULLIF(status, ''), CASE WHEN enabled THEN 'running' ELSE 'stopped' END),
		        COALESCE(last_error, ''),
		        incompatible_reason,
		        COALESCE(checked_core_version, ''),
		        COALESCE(was_enabled_before_incompat, false),
		        COALESCE(NULLIF(domain_scope, ''), 'all'),
		        COALESCE(auto_update, false),
		        COALESCE(NULLIF(install_source, ''), 'unknown'),
		        safe_mode_ack_at,
		        COALESCE(esm_authorized, false),
		        COALESCE(esm_authorized_publisher, ''),
		        COALESCE(esm_render_mode, 'iframe'),
		        installed_at,
		        COALESCE(updated_at, installed_at),
		        CASE WHEN COALESCE(active_version, '') <> '' AND COALESCE(version, '') <> active_version
		             THEN version ELSE '' END,
		        COALESCE(hook_approval_recorded, false)`

type rowScanner interface {
	Scan(dest ...any) error
}

// CorruptPluginRecordError reports that a single integration.plugins row could not
// be decoded (for example a manifest or approved_hooks JSON of the wrong shape).
// The affected plugin id is carried so callers can quarantine just that plugin.
type CorruptPluginRecordError struct {
	PluginID string
	Err      error
}

func (e *CorruptPluginRecordError) Error() string {
	return fmt.Sprintf("plugin %q: corrupt record: %v", e.PluginID, e.Err)
}

func (e *CorruptPluginRecordError) Unwrap() error { return e.Err }

// scanPluginRecord decodes one integration.plugins row. JSON decode failures are
// reported as *CorruptPluginRecordError so callers can isolate the broken plugin.
func scanPluginRecord(row rowScanner) (PluginRecord, error) {
	var rec PluginRecord
	var manifestBytes []byte
	var approvedHooksBytes []byte
	var approvedBackendHooksBytes []byte
	var incompatBytes []byte
	if err := row.Scan(
		&rec.ID,
		&rec.Version,
		&rec.ActiveVersion,
		&rec.Publisher,
		&rec.ImageDigest,
		&manifestBytes,
		&rec.ApprovedByOperator,
		&rec.Enabled,
		&rec.ApprovedScopes,
		&rec.ApprovedHosts,
		&rec.ApprovedHostCapabilities,
		&approvedHooksBytes,
		&approvedBackendHooksBytes,
		&rec.OAuthClientID,
		&rec.OAuthClientSecretEncrypted,
		&rec.Status,
		&rec.LastError,
		&incompatBytes,
		&rec.CheckedCoreVersion,
		&rec.WasEnabledBeforeIncompat,
		&rec.DomainScope,
		&rec.AutoUpdate,
		&rec.InstallSource,
		&rec.SafeModeAckAt,
		&rec.ESMAuthorized,
		&rec.ESMAuthorizedPublisher,
		&rec.ESMRenderMode,
		&rec.InstalledAt,
		&rec.UpdatedAt,
		&rec.StagedVersion,
		&rec.HookApprovalRecorded,
	); err != nil {
		return PluginRecord{ID: rec.ID}, err
	}
	corrupt := func(err error) (PluginRecord, error) {
		return PluginRecord{ID: rec.ID}, &CorruptPluginRecordError{PluginID: rec.ID, Err: err}
	}
	if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
		return corrupt(fmt.Errorf("plugin: unmarshal manifest: %w", err))
	}
	if len(approvedHooksBytes) > 0 && string(approvedHooksBytes) != "null" {
		if err := json.Unmarshal(approvedHooksBytes, &rec.ApprovedHooks); err != nil {
			return corrupt(fmt.Errorf("plugin: unmarshal approved_hooks: %w", err))
		}
	}
	if len(approvedBackendHooksBytes) > 0 && string(approvedBackendHooksBytes) != "null" {
		if err := json.Unmarshal(approvedBackendHooksBytes, &rec.ApprovedBackendHooks); err != nil {
			return corrupt(fmt.Errorf("plugin: unmarshal approved_backend_hooks: %w", err))
		}
	}
	if len(incompatBytes) > 0 && string(incompatBytes) != "null" {
		var rep contracts.CompatibilityReport
		if err := json.Unmarshal(incompatBytes, &rep); err != nil {
			return corrupt(fmt.Errorf("plugin: unmarshal incompatible_reason: %w", err))
		}
		rec.IncompatibleReason = &rep
	}
	return rec, nil
}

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

func notifyPluginChanged(ctx context.Context, tx pgx.Tx, pluginID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, pluginChangedChannel, pluginID)
	return err
}

func syncEventSubscriptionsTx(ctx context.Context, tx pgx.Tx, pluginID string, events []string, enabled bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_event_subscriptions WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	for _, ev := range events {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_event_subscriptions (plugin_id, event_type, enabled)
			 VALUES ($1, $2, $3)
			 ON CONFLICT (plugin_id, event_type) DO UPDATE SET enabled = EXCLUDED.enabled`,
			pluginID, ev, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func syncPluginHooksTx(ctx context.Context, tx pgx.Tx, pluginID string, hooks []HookManifest, enabled bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_hooks WHERE plugin_id = $1`, pluginID); err != nil {
		return err
	}
	for _, h := range hooks {
		priority := h.Priority
		if priority == 0 {
			priority = 100
		}
		timeoutMS := h.TimeoutMS
		if timeoutMS <= 0 {
			timeoutMS = 1000
		}
		failPolicy := h.FailPolicy
		if failPolicy == "" {
			failPolicy = FailPolicyOpen
		}
		contractVer := parseContractVersion(h.Stage)
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_hooks
			 (plugin_id, stage, contract_version, priority, timeout_ms, fail_policy, security_critical, enabled)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT (plugin_id, stage) DO UPDATE SET
			   contract_version = EXCLUDED.contract_version,
			   priority = EXCLUDED.priority,
			   timeout_ms = EXCLUDED.timeout_ms,
			   fail_policy = EXCLUDED.fail_policy,
			   security_critical = EXCLUDED.security_critical,
			   enabled = EXCLUDED.enabled`,
			pluginID, h.Stage, contractVer, priority, timeoutMS, failPolicy, h.SecurityCritical, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func syncPluginCapabilitiesTx(ctx context.Context, tx pgx.Tx, pluginID string, provides []string, enabled bool) error {
	if len(provides) == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_capabilities WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		return nil
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM integration.plugin_capabilities WHERE plugin_id = $1 AND NOT (capability = ANY($2))`,
		pluginID, provides,
	); err != nil {
		return err
	}
	for _, capID := range provides {
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_capabilities (plugin_id, capability, is_default, priority, enabled)
			 VALUES ($1, $2, false, 100, $3)
			 ON CONFLICT (plugin_id, capability) DO UPDATE SET enabled = EXCLUDED.enabled`,
			pluginID, capID, enabled,
		); err != nil {
			return err
		}
	}
	return nil
}

func parseContractVersion(id string) int {
	if idx := strings.LastIndexByte(id, '@'); idx >= 0 && idx+1 < len(id) {
		if v, err := strconv.Atoi(id[idx+1:]); err == nil && v > 0 {
			return v
		}
	}
	return 1
}

func computePluginESMRenderMode(manifest Manifest) string {
	if manifest.Frontend != nil && strings.TrimSpace(manifest.Frontend.Entry) != "" && manifest.Frontend.RenderMode != "sandboxed_iframe" {
		return "esm"
	}
	return "iframe"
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

	return tx.Commit(ctx)
}

// GetPlugin returns a single plugin by ID.
func (s *PGStore) GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	rec, err := scanPluginRecord(s.pool.QueryRow(ctx,
		`SELECT `+pluginSelectColumns+`
		 FROM integration.plugins
		 WHERE id = $1`,
		pluginID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// CorruptPluginRow identifies an integration.plugins row that could not be decoded.
type CorruptPluginRow struct {
	PluginID string
	Err      error
}

// ListPlugins returns all installed plugins ordered by ID. A row that cannot be
// decoded is skipped (and logged once) instead of failing the whole listing, so a
// single corrupt plugin can never take down listing, boot reconcile or auth.
func (s *PGStore) ListPlugins(ctx context.Context) ([]PluginRecord, error) {
	out, _, err := s.ListPluginsTolerant(ctx)
	return out, err
}

// ListPluginsTolerant is ListPlugins that also reports the rows it had to skip.
func (s *PGStore) ListPluginsTolerant(ctx context.Context) ([]PluginRecord, []CorruptPluginRow, error) {
	if err := s.checkPool(); err != nil {
		return nil, nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+pluginSelectColumns+`
		 FROM integration.plugins
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var out []PluginRecord
	var corrupt []CorruptPluginRow
	for rows.Next() {
		rec, err := scanPluginRecord(rows)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, nil, ctxErr
			}
			id := rec.ID
			var cpe *CorruptPluginRecordError
			if errors.As(err, &cpe) {
				id = cpe.PluginID
			}
			corrupt = append(corrupt, CorruptPluginRow{PluginID: id, Err: err})
			s.logCorruptRow(id, err)
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, corrupt, nil
}

func (s *PGStore) logCorruptRow(pluginID string, err error) {
	if s == nil || s.logger == nil {
		return
	}
	key := pluginID + "\x00" + err.Error()
	if _, loaded := s.corruptLogged.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	s.logger.Error("plugin: skipping corrupt integration.plugins row",
		zap.String("plugin_id", pluginID), zap.Error(err))
}

// GetPluginByClientID returns the enabled-or-not plugin owning the given OAuth
// client id with a single indexed lookup (no full-table scan).
func (s *PGStore) GetPluginByClientID(ctx context.Context, clientID string) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return PluginRecord{}, ErrPluginNotFound
	}
	rec, err := scanPluginRecord(s.pool.QueryRow(ctx,
		`SELECT `+pluginSelectColumns+`
		 FROM integration.plugins
		 WHERE oauth_client_id = $1
		 ORDER BY enabled DESC, id ASC
		 LIMIT 1`,
		clientID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// QuarantineCorruptPlugin disables a plugin whose row cannot be decoded and parks it as
// disabled_incompatible with the decode error recorded in last_error, so that the
// rest of the system stops depending on it. The enabled state it had is kept in
// was_enabled_before_incompat, so once the row has been repaired the next boot
// reconcile restores the plugin (the regular disabled_incompatible reverse check).
// It is idempotent: a repeated call never clears the remembered state.
func (s *PGStore) QuarantineCorruptPlugin(ctx context.Context, pluginID, reason string) (bool, error) {
	if err := s.checkPool(); err != nil {
		return false, err
	}
	if pluginID == "" {
		return false, nil
	}
	if len(reason) > 500 {
		reason = reason[:500]
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE integration.plugins
		 SET was_enabled_before_incompat = CASE WHEN enabled THEN true ELSE COALESCE(was_enabled_before_incompat, false) END,
		     enabled = false,
		     status = 'disabled_incompatible',
		     last_error = $2,
		     updated_at = now()
		 WHERE id = $1
		   AND (enabled
		        OR status IS DISTINCT FROM 'disabled_incompatible'
		        OR last_error IS DISTINCT FROM $2)`,
		pluginID, reason,
	)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	for _, q := range []string{
		`UPDATE integration.plugin_hooks SET enabled = false WHERE plugin_id = $1`,
		`UPDATE integration.plugin_event_subscriptions SET enabled = false WHERE plugin_id = $1`,
		`UPDATE integration.plugin_capabilities SET enabled = false WHERE plugin_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, pluginID); err != nil {
			return false, err
		}
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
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

	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// DeletePlugin removes a plugin while preserving its config and KV data for reinstall.
func (s *PGStore) DeletePlugin(ctx context.Context, pluginID string) error {
	return s.DeletePluginWithOptions(ctx, pluginID, UninstallOptions{PurgeData: false})
}

// DeletePluginWithOptions removes a plugin, either snapshotting config/domain scope for future
// reinstall (PurgeData=false) or deleting all KV and preserved config data (PurgeData=true).
// In both cases every row that ties a user/mailbox to the plugin (account links, bind
// tokens, event subscriptions, approval challenges) is removed in the same transaction so
// a different plugin reinstalled under the same id can never inherit them.
func (s *PGStore) DeletePluginWithOptions(ctx context.Context, pluginID string, opts UninstallOptions) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var configEncrypted, domainScope, publisher string
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(config_encrypted, ''), COALESCE(NULLIF(domain_scope, ''), 'all'), COALESCE(publisher, '')
		 FROM integration.plugins
		 WHERE id = $1
		 FOR UPDATE`,
		pluginID,
	).Scan(&configEncrypted, &domainScope, &publisher)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPluginNotFound
	}
	if err != nil {
		return err
	}

	if !opts.PurgeData {
		rows, err := tx.Query(ctx,
			`SELECT domain_id FROM integration.plugin_domain_scopes WHERE plugin_id = $1 ORDER BY domain_id ASC`,
			pluginID,
		)
		if err != nil {
			return err
		}
		domainIDs := []int64{}
		for rows.Next() {
			var did int64
			if err := rows.Scan(&did); err != nil {
				rows.Close()
				return err
			}
			domainIDs = append(domainIDs, did)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugin_preserved_configs (plugin_id, config_encrypted, domain_scope, domain_ids, publisher, saved_at)
			 VALUES ($1, $2, $3, $4, $5, now())
			 ON CONFLICT (plugin_id) DO UPDATE SET
			   config_encrypted = EXCLUDED.config_encrypted,
			   domain_scope = EXCLUDED.domain_scope,
			   domain_ids = EXCLUDED.domain_ids,
			   publisher = EXCLUDED.publisher,
			   saved_at = now()`,
			pluginID, configEncrypted, domainScope, domainIDs, publisher,
		); err != nil {
			return err
		}
		// Account-binding secrets belong to the links removed below; the rest of the
		// KV data is intentionally kept for a same-publisher reinstall.
		if _, err := tx.Exec(ctx,
			`DELETE FROM integration.plugin_kv WHERE plugin_id = $1 AND key LIKE '\_bind\_secret:%'`, pluginID,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_kv WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_preserved_configs WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
		// A purging uninstall forgets the id entirely: stored packages carry the previous
		// owner's publisher and must not survive to be rolled back into by a later owner.
		if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_packages WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
	}

	// plugin_account_links / plugin_bind_tokens (and RLS-protected approval tables) are
	// tenant-scoped; the built-in single tenant is always id 1.
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(BuiltinTenantID, 10)); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM integration.plugin_account_links WHERE plugin_id = $1`,
		`DELETE FROM integration.plugin_bind_tokens WHERE plugin_id = $1`,
		`DELETE FROM integration.plugin_event_subscriptions WHERE plugin_id = $1`,
		`DELETE FROM identity.approval_challenge_tokens WHERE plugin_id = $1`,
		`DELETE FROM identity.approval_challenges WHERE plugin_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, pluginID); err != nil {
			return fmt.Errorf("plugin: uninstall cleanup: %w", err)
		}
	}

	tag, err := tx.Exec(ctx, `DELETE FROM integration.plugins WHERE id = $1`, pluginID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// preservedDataBelongsTo reports whether data preserved by preservedPublisher may be restored
// for a reinstall by installPublisher. Legacy rows (empty publisher) only restore for the
// official publisher.
func preservedDataBelongsTo(preservedPublisher, installPublisher string) bool {
	if preservedPublisher == "" {
		return installPublisher == OfficialPublisher
	}
	return preservedPublisher == installPublisher
}

// --- V2Store implementation ---

// SavePackage persists a .urplug package archive and updates integration.plugins.
func (s *PGStore) SavePackage(ctx context.Context, pkg PackageRecord) (PackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return PackageRecord{}, err
	}
	manifestBytes, err := json.Marshal(pkg.Manifest)
	if err != nil {
		return PackageRecord{}, fmt.Errorf("plugin: marshal manifest: %w", err)
	}
	installedAt := pkg.InstalledAt
	if installedAt.IsZero() {
		installedAt = time.Now().UTC()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PackageRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize every package write of one plugin id. The row lock below only protects
	// an existing plugin; the advisory lock also covers a brand-new id, so two
	// concurrent first installs by different publishers cannot both pass the ownership
	// check below (TOCTOU) and the loser fails with ErrPublisherMismatch.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "urmail.plugin_package:"+pkg.PluginID); err != nil {
		return PackageRecord{}, fmt.Errorf("plugin: lock plugin id: %w", err)
	}

	// Ownership guard: an installed plugin id can only be upgraded by the publisher that
	// owns it. There is deliberately no transfer path; the single exception is a legacy
	// row without a recorded publisher, which a signature-verified publisher may claim
	// once (pkg.ClaimLegacyOwner is only set after the signature was verified against a
	// trusted, non-revoked publisher key).
	var ownerPublisher string
	publisherClaimed := false
	pluginExists := false
	ownerErr := tx.QueryRow(ctx,
		`SELECT COALESCE(publisher, '') FROM integration.plugins WHERE id = $1 FOR UPDATE`,
		pkg.PluginID,
	).Scan(&ownerPublisher)
	switch {
	case ownerErr == nil:
		pluginExists = true
		switch {
		case ownerPublisher == pkg.Publisher:
		case ownerPublisher == "" && pkg.Publisher != "" && pkg.ClaimLegacyOwner:
			publisherClaimed = true
		case IsExtensionDevMode():
		default:
			return PackageRecord{}, fmt.Errorf("%w: %q is owned by publisher %q, got %q",
				ErrPublisherMismatch, pkg.PluginID, ownerPublisher, pkg.Publisher)
		}
	case !errors.Is(ownerErr, pgx.ErrNoRows):
		return PackageRecord{}, ownerErr
	}
	if !pluginExists {
		// A fresh install of the id: packages stored for it by a different publisher
		// (left behind by a config-preserving uninstall) are no longer reachable.
		if _, err := tx.Exec(ctx,
			`DELETE FROM integration.plugin_packages
			 WHERE plugin_id = $1 AND COALESCE(publisher, '') <> $2`,
			pkg.PluginID, pkg.Publisher,
		); err != nil {
			return PackageRecord{}, err
		}
	}
	if publisherClaimed && s.logger != nil {
		s.logger.Warn("plugin: legacy plugin without publisher claimed by trusted publisher",
			zap.String("plugin_id", pkg.PluginID), zap.String("publisher", pkg.Publisher),
			zap.String("version", pkg.Version))
	}

	// A stored (plugin, version) is immutable: re-uploading different bytes under the
	// same version would silently swap code that was already reviewed/approved.
	var existingDigest string
	digestErr := tx.QueryRow(ctx,
		`SELECT digest FROM integration.plugin_packages WHERE plugin_id = $1 AND version = $2`,
		pkg.PluginID, pkg.Version,
	).Scan(&existingDigest)
	switch {
	case digestErr == nil:
		if existingDigest != pkg.Digest && !IsExtensionDevMode() {
			return PackageRecord{}, fmt.Errorf("%w: %s@%s", ErrPackageDigestConflict, pkg.PluginID, pkg.Version)
		}
	case !errors.Is(digestErr, pgx.ErrNoRows):
		return PackageRecord{}, digestErr
	}

	var out PackageRecord
	var outManifestBytes []byte
	err = tx.QueryRow(ctx,
		`INSERT INTO integration.plugin_packages
		 (plugin_id, version, digest, package_bytes, signature, publisher, manifest, installed_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (plugin_id, version) DO UPDATE SET
		   digest = EXCLUDED.digest,
		   package_bytes = EXCLUDED.package_bytes,
		   signature = EXCLUDED.signature,
		   publisher = EXCLUDED.publisher,
		   manifest = EXCLUDED.manifest,
		   installed_at = EXCLUDED.installed_at
		 RETURNING id, plugin_id, version, digest, package_bytes, signature, publisher, manifest, installed_at`,
		pkg.PluginID, pkg.Version, pkg.Digest, pkg.PackageBytes, pkg.Signature, pkg.Publisher, manifestBytes, installedAt,
	).Scan(
		&out.ID, &out.PluginID, &out.Version, &out.Digest, &out.PackageBytes,
		&out.Signature, &out.Publisher, &outManifestBytes, &out.InstalledAt,
	)
	if err != nil {
		return PackageRecord{}, err
	}
	if err := json.Unmarshal(outManifestBytes, &out.Manifest); err != nil {
		return PackageRecord{}, fmt.Errorf("plugin: unmarshal manifest: %w", err)
	}
	out.PublisherClaimed = publisherClaimed

	autoUpdateDefault := pkg.Publisher == OfficialPublisher
	installSource := strings.TrimSpace(pkg.InstallSource)
	if installSource == "" {
		installSource = "unknown"
	}
	esmRenderMode := computePluginESMRenderMode(pkg.Manifest)
	if pkg.StagedOnly {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.plugins
			 SET version = $2,
			     install_source = $3,
			     updated_at = $4
			 WHERE id = $1`,
			pkg.PluginID, pkg.Version, installSource, installedAt,
		); err != nil {
			return PackageRecord{}, err
		}
		if publisherClaimed {
			if _, err := tx.Exec(ctx,
				`UPDATE integration.plugins SET publisher = $2 WHERE id = $1 AND COALESCE(publisher, '') = ''`,
				pkg.PluginID, pkg.Publisher,
			); err != nil {
				return PackageRecord{}, err
			}
		}
	} else {
		var existed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM integration.plugins WHERE id = $1)`, pkg.PluginID).Scan(&existed); err != nil {
			return PackageRecord{}, err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO integration.plugins
			 (id, version, active_version, image_digest, manifest, publisher, approved_by_operator, enabled, status, auto_update, install_source, esm_authorized, esm_authorized_publisher, esm_render_mode, installed_at, updated_at)
			 VALUES ($1, $2, $2, $3, $4, $5, false, false, 'stopped', $6, $7, false, '', $8, $9, $9)
			 ON CONFLICT (id) DO UPDATE SET
			   version = EXCLUDED.version,
			   active_version = EXCLUDED.active_version,
			   image_digest = EXCLUDED.image_digest,
			   manifest = EXCLUDED.manifest,
			   publisher = EXCLUDED.publisher,
			   install_source = EXCLUDED.install_source,
			   esm_authorized = CASE
			     WHEN integration.plugins.esm_authorized = true
			      AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			      AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			     THEN true
			     ELSE false
			   END,
			   esm_authorized_publisher = CASE
			     WHEN integration.plugins.esm_authorized = true
			      AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			      AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			     THEN integration.plugins.esm_authorized_publisher
			     ELSE ''
			   END,
			   esm_authorized_at = CASE
			     WHEN integration.plugins.esm_authorized = true
			      AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			      AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			     THEN integration.plugins.esm_authorized_at
			     ELSE NULL
			   END,
			   esm_authorized_by = CASE
			     WHEN integration.plugins.esm_authorized = true
			      AND integration.plugins.esm_authorized_publisher = EXCLUDED.publisher
			      AND NOT (COALESCE(integration.plugins.esm_render_mode, 'iframe') = 'iframe' AND EXCLUDED.esm_render_mode = 'esm')
			     THEN integration.plugins.esm_authorized_by
			     ELSE NULL
			   END,
			   esm_render_mode = EXCLUDED.esm_render_mode,
			   updated_at = EXCLUDED.updated_at`,
			pkg.PluginID, pkg.Version, pkg.Digest, manifestBytes, pkg.Publisher, autoUpdateDefault, installSource, esmRenderMode, installedAt,
		); err != nil {
			return PackageRecord{}, err
		}
		if !existed {
			var preservedConfig, preservedScope, preservedPublisher string
			var preservedDomainIDs []int64
			err := tx.QueryRow(ctx,
				`SELECT config_encrypted, domain_scope, domain_ids, COALESCE(publisher, '')
				 FROM integration.plugin_preserved_configs
				 WHERE plugin_id = $1`,
				pkg.PluginID,
			).Scan(&preservedConfig, &preservedScope, &preservedDomainIDs, &preservedPublisher)
			if err == nil && !preservedDataBelongsTo(preservedPublisher, pkg.Publisher) {
				// A different publisher is reusing the plugin id: never hand it the previous
				// owner's config, domain scope or KV data.
				for _, q := range []string{
					`DELETE FROM integration.plugin_preserved_configs WHERE plugin_id = $1`,
					`DELETE FROM integration.plugin_kv WHERE plugin_id = $1`,
				} {
					if _, delErr := tx.Exec(ctx, q, pkg.PluginID); delErr != nil {
						return PackageRecord{}, delErr
					}
				}
			} else if err == nil {
				if preservedScope == "" {
					preservedScope = "all"
				}
				if _, err := tx.Exec(ctx,
					`UPDATE integration.plugins
					 SET config_encrypted = $2,
					     domain_scope = $3,
					     updated_at = now()
					 WHERE id = $1`,
					pkg.PluginID, preservedConfig, preservedScope,
				); err != nil {
					return PackageRecord{}, err
				}
				if preservedScope == "selected" && len(preservedDomainIDs) > 0 {
					for _, did := range preservedDomainIDs {
						if _, err := tx.Exec(ctx,
							`INSERT INTO integration.plugin_domain_scopes (plugin_id, domain_id)
							 VALUES ($1, $2)
							 ON CONFLICT DO NOTHING`,
							pkg.PluginID, did,
						); err != nil {
							return PackageRecord{}, err
						}
					}
				}
				if _, err := tx.Exec(ctx,
					`DELETE FROM integration.plugin_preserved_configs WHERE plugin_id = $1`,
					pkg.PluginID,
				); err != nil {
					return PackageRecord{}, err
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return PackageRecord{}, err
			}
		}
	}

	if err := notifyPluginChanged(ctx, tx, pkg.PluginID); err != nil {
		return PackageRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PackageRecord{}, err
	}
	return out, nil
}

// ListPackages returns all stored .urplug versions for pluginID, newest first.
func (s *PGStore) ListPackages(ctx context.Context, pluginID string) ([]PackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, plugin_id, version, digest, signature, publisher, manifest, installed_at
		 FROM integration.plugin_packages
		 WHERE plugin_id = $1
		 ORDER BY installed_at DESC, id DESC`,
		pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PackageRecord
	for rows.Next() {
		var rec PackageRecord
		var manifestBytes []byte
		if err := rows.Scan(
			&rec.ID, &rec.PluginID, &rec.Version, &rec.Digest,
			&rec.Signature, &rec.Publisher, &manifestBytes, &rec.InstalledAt,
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

// GetPackage returns a specific .urplug version including package_bytes.
func (s *PGStore) GetPackage(ctx context.Context, pluginID, version string) (PackageRecord, error) {
	if err := s.checkPool(); err != nil {
		return PackageRecord{}, err
	}
	var rec PackageRecord
	var manifestBytes []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, plugin_id, version, digest, package_bytes, signature, publisher, manifest, installed_at
		 FROM integration.plugin_packages
		 WHERE plugin_id = $1 AND version = $2`,
		pluginID, version,
	).Scan(
		&rec.ID, &rec.PluginID, &rec.Version, &rec.Digest, &rec.PackageBytes,
		&rec.Signature, &rec.Publisher, &manifestBytes, &rec.InstalledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return PackageRecord{}, ErrPackageNotFound
	}
	if err != nil {
		return PackageRecord{}, err
	}
	if err := json.Unmarshal(manifestBytes, &rec.Manifest); err != nil {
		return PackageRecord{}, fmt.Errorf("plugin: unmarshal manifest: %w", err)
	}
	return rec, nil
}

// GetPluginV2 returns a plugin with all v2/v3 runtime, compatibility, and security columns.
func (s *PGStore) GetPluginV2(ctx context.Context, pluginID string) (PluginRecord, error) {
	return s.GetPlugin(ctx, pluginID)
}

// RollbackPlugin switches integration.plugins to a previously installed package version.
func (s *PGStore) RollbackPlugin(ctx context.Context, pluginID, targetVersion string) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the plugin row so the publisher check below and the update are atomic with
	// respect to a concurrent install or claim.
	var currentPublisher string
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(publisher, '') FROM integration.plugins WHERE id = $1 FOR UPDATE`,
		pluginID,
	).Scan(&currentPublisher)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}

	var pkgDigest, pkgPublisher string
	var pkgManifestBytes []byte
	err = tx.QueryRow(ctx,
		`SELECT digest, COALESCE(publisher, ''), manifest
		 FROM integration.plugin_packages
		 WHERE plugin_id = $1 AND version = $2`,
		pluginID, targetVersion,
	).Scan(&pkgDigest, &pkgPublisher, &pkgManifestBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPackageNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}

	// A stored package of another publisher (for example one left behind by a previous
	// owner of the id) must never become the active code of this plugin.
	if pkgPublisher != currentPublisher && !IsExtensionDevMode() {
		return PluginRecord{}, fmt.Errorf("%w: %q is owned by publisher %q, package %s is from %q",
			ErrPublisherMismatch, pluginID, currentPublisher, targetVersion, pkgPublisher)
	}

	var manifest Manifest
	if err := json.Unmarshal(pkgManifestBytes, &manifest); err != nil {
		return PluginRecord{}, fmt.Errorf("plugin: unmarshal manifest: %w", err)
	}

	rec, err := scanPluginRecord(tx.QueryRow(ctx,
		`UPDATE integration.plugins
		 SET version = $2,
		     active_version = $2,
		     image_digest = $3,
		     publisher = $4,
		     manifest = $5,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+pluginSelectColumns,
		pluginID, targetVersion, pkgDigest, pkgPublisher, pkgManifestBytes,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	rec.Manifest = manifest

	if err := syncEventSubscriptionsTx(ctx, tx, pluginID, manifest.Events, rec.Enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := syncPluginHooksTx(ctx, tx, pluginID, effectiveApprovedHooks(manifest.Hooks, rec.ApprovedHooks), rec.Enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := syncPluginCapabilitiesTx(ctx, tx, pluginID, manifest.Provides, rec.Enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return PluginRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// SetPluginEnabledV2 enables or disables a plugin, updates approved scopes/hosts/oauth_client_id,
// syncs integration.plugin_event_subscriptions, and notifies urmail_plugin_changed.
func (s *PGStore) SetPluginEnabledV2(ctx context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts []string, oauthClientID string) (PluginRecord, error) {
	return s.SetPluginEnabledWithApprovals(ctx, pluginID, enabled, approvedScopes, approvedHosts, nil, nil, nil, oauthClientID)
}

// SetPluginEnabledWithApprovals enables or disables a plugin with explicit approved_host_capabilities
// approved_hooks and approved_backend_hooks, syncing subscriptions/hooks/capabilities and
// notifying urmail_plugin_changed. Only the approved hook lists are activated: nil lists
// mean "everything the manifest declares" for legacy callers, while the Service always
// passes the explicit operator-approved (possibly empty) lists.
func (s *PGStore) SetPluginEnabledWithApprovals(ctx context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts, approvedHostCaps []string, approvedHooks []HookManifest, approvedBackendHooks []BackendHookManifest, oauthClientID string) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	if approvedScopes == nil {
		approvedScopes = []string{}
	}
	if approvedHosts == nil {
		approvedHosts = []string{}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	status := "stopped"
	if enabled {
		status = "running"
	}

	var rec PluginRecord
	if enabled {
		rec, err = scanPluginRecord(tx.QueryRow(ctx,
			`UPDATE integration.plugins
			 SET approved_by_operator = true,
			     enabled = true,
			     approved_scopes = $2,
			     approved_hosts = $3,
			     oauth_client_id = CASE WHEN $4 <> '' THEN $4 ELSE oauth_client_id END,
			     status = $5,
			     last_error = '',
			     incompatible_reason = NULL,
			     was_enabled_before_incompat = false,
			     updated_at = now()
			 WHERE id = $1
			 RETURNING `+pluginSelectColumns,
			pluginID, approvedScopes, approvedHosts, oauthClientID, status,
		))
	} else {
		rec, err = scanPluginRecord(tx.QueryRow(ctx,
			`UPDATE integration.plugins
			 SET enabled = false,
			     status = 'stopped',
			     was_enabled_before_incompat = false,
			     updated_at = now()
			 WHERE id = $1
			 RETURNING `+pluginSelectColumns,
			pluginID,
		))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}

	if enabled {
		capsToSave := approvedHostCaps
		if capsToSave == nil {
			capsToSave = slices.Clone(rec.Manifest.HostCapabilities)
		}
		if capsToSave == nil {
			capsToSave = []string{}
		}
		hooksToSave := approvedHooks
		if hooksToSave == nil {
			hooksToSave = rec.Manifest.Hooks
		}
		hooksJSON, err := json.Marshal(hooksToSave)
		if err != nil {
			return PluginRecord{}, err
		}
		if len(hooksToSave) == 0 {
			hooksJSON = []byte("[]")
		}
		backendHooksToSave := approvedBackendHooks
		if backendHooksToSave == nil {
			backendHooksToSave = rec.Manifest.BackendHooks
		}
		backendHooksJSON := []byte("[]")
		if len(backendHooksToSave) > 0 {
			backendHooksJSON, err = json.Marshal(backendHooksToSave)
			if err != nil {
				return PluginRecord{}, err
			}
		}
		rec, err = scanPluginRecord(tx.QueryRow(ctx,
			`UPDATE integration.plugins
			 SET approved_host_capabilities = $2,
			     approved_hooks = $3,
			     approved_backend_hooks = $4,
			     hook_approval_recorded = true
			 WHERE id = $1
			 RETURNING `+pluginSelectColumns,
			pluginID, capsToSave, hooksJSON, backendHooksJSON,
		))
		if err != nil {
			return PluginRecord{}, err
		}
	}

	if err := syncEventSubscriptionsTx(ctx, tx, pluginID, rec.Manifest.Events, enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := syncPluginHooksTx(ctx, tx, pluginID, effectiveApprovedHooks(rec.Manifest.Hooks, rec.ApprovedHooks), enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := syncPluginCapabilitiesTx(ctx, tx, pluginID, rec.Manifest.Provides, enabled); err != nil {
		return PluginRecord{}, err
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return PluginRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// GetConfigEncryptedV2 returns the encrypted config_encrypted column for a plugin.
func (s *PGStore) GetConfigEncryptedV2(ctx context.Context, pluginID string) (string, error) {
	if err := s.checkPool(); err != nil {
		return "", err
	}
	var encrypted string
	err := s.pool.QueryRow(ctx,
		`SELECT config_encrypted FROM integration.plugins WHERE id = $1`,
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

// SetConfigEncryptedV2 updates config_encrypted and notifies urmail_plugin_changed.
func (s *PGStore) SetConfigEncryptedV2(ctx context.Context, pluginID, encrypted string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE integration.plugins SET config_encrypted = $2, updated_at = now() WHERE id = $1`,
		pluginID, encrypted,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetPluginOAuthCredentials persists oauth_client_id and oauth_client_secret_encrypted
// and notifies urmail_plugin_changed.
func (s *PGStore) SetPluginOAuthCredentials(ctx context.Context, pluginID, oauthClientID, oauthClientSecretEncrypted string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE integration.plugins
		 SET oauth_client_id = $2,
		     oauth_client_secret_encrypted = $3,
		     updated_at = now()
		 WHERE id = $1`,
		pluginID, oauthClientID, oauthClientSecretEncrypted,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- Trusted Publishers ---

// UpsertTrustedPublisher inserts or updates a trusted plugin publisher key.
func (s *PGStore) UpsertTrustedPublisher(ctx context.Context, rec TrustedPublisherRecord) (TrustedPublisherRecord, error) {
	if err := s.checkPool(); err != nil {
		return TrustedPublisherRecord{}, err
	}
	addedAt := rec.AddedAt
	if addedAt.IsZero() {
		addedAt = time.Now().UTC()
	}
	var out TrustedPublisherRecord
	err := s.pool.QueryRow(ctx,
		`INSERT INTO integration.plugin_trusted_publishers (publisher, public_key_b64, builtin, added_by, added_at, revoked_at)
		 VALUES ($1, $2, $3, $4, $5, NULL)
		 ON CONFLICT (publisher) DO UPDATE SET
		   public_key_b64 = EXCLUDED.public_key_b64,
		   added_by = COALESCE(EXCLUDED.added_by, integration.plugin_trusted_publishers.added_by),
		   revoked_at = NULL
		 RETURNING publisher, public_key_b64, builtin, added_by, added_at, revoked_at`,
		rec.Publisher, rec.PublicKeyB64, rec.Builtin, rec.AddedBy, addedAt,
	).Scan(&out.Publisher, &out.PublicKeyB64, &out.Builtin, &out.AddedBy, &out.AddedAt, &out.RevokedAt)
	return out, err
}

// GetTrustedPublisher fetches a trusted publisher record by publisher name.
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
	return out, err
}

// ListTrustedPublishers returns all trusted plugin publishers.
func (s *PGStore) ListTrustedPublishers(ctx context.Context) ([]TrustedPublisherRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT publisher, public_key_b64, builtin, added_by, added_at, revoked_at
		 FROM integration.plugin_trusted_publishers
		 ORDER BY publisher ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TrustedPublisherRecord
	for rows.Next() {
		var rec TrustedPublisherRecord
		if err := rows.Scan(&rec.Publisher, &rec.PublicKeyB64, &rec.Builtin, &rec.AddedBy, &rec.AddedAt, &rec.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteTrustedPublisher deletes a non-builtin trusted publisher.
func (s *PGStore) DeleteTrustedPublisher(ctx context.Context, publisher string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	var builtin bool
	err := s.pool.QueryRow(ctx,
		`SELECT builtin FROM integration.plugin_trusted_publishers WHERE publisher = $1`,
		publisher,
	).Scan(&builtin)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUntrustedPublisher
	}
	if err != nil {
		return err
	}
	if builtin {
		return ErrBuiltinPublisherImmutable
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM integration.plugin_trusted_publishers WHERE publisher = $1`, publisher)
	return err
}

// --- Account Links (RLS) ---

// UpsertAccountLink inserts or updates an external account link for a tenant.
func (s *PGStore) UpsertAccountLink(ctx context.Context, rec AccountLinkRecord) (AccountLinkRecord, error) {
	prefs := rec.Preferences
	if len(prefs) == 0 {
		prefs = json.RawMessage(`{}`)
	}
	scopes := rec.DelegatedScopes
	if scopes == nil {
		scopes = []string{}
	}
	var out AccountLinkRecord
	err := s.withTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO integration.plugin_account_links
			 (tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			  delegated_scopes, is_active_selection, preferences)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT (tenant_id, plugin_id, mailbox_id, external_subject) WHERE revoked_at IS NULL
			 DO UPDATE SET
			   user_id = COALESCE(EXCLUDED.user_id, integration.plugin_account_links.user_id),
			   delegated_scopes = EXCLUDED.delegated_scopes,
			   is_active_selection = EXCLUDED.is_active_selection,
			   preferences = EXCLUDED.preferences
			 RETURNING id, tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			           delegated_scopes, is_active_selection, preferences, created_at, revoked_at`,
			rec.TenantID, rec.PluginID, rec.MailboxID, rec.UserID, rec.ExternalSubject,
			scopes, rec.IsActiveSelection, []byte(prefs),
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID, &out.ExternalSubject,
			&out.DelegatedScopes, &out.IsActiveSelection, &out.Preferences, &out.CreatedAt, &out.RevokedAt,
		)
	})
	return out, err
}

// GetAccountLink fetches an external account link by tenantID and linkID.
func (s *PGStore) GetAccountLink(ctx context.Context, tenantID, linkID int64) (AccountLinkRecord, error) {
	var out AccountLinkRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			        delegated_scopes, is_active_selection, preferences, created_at, revoked_at
			 FROM integration.plugin_account_links
			 WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`,
			tenantID, linkID,
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID, &out.ExternalSubject,
			&out.DelegatedScopes, &out.IsActiveSelection, &out.Preferences, &out.CreatedAt, &out.RevokedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountLinkNotFound
		}
		return err
	})
	return out, err
}

// ListAccountLinks returns external account links matching filter for tenantID.
func (s *PGStore) ListAccountLinks(ctx context.Context, tenantID int64, filter AccountLinkFilter) ([]AccountLinkRecord, error) {
	var out []AccountLinkRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			        delegated_scopes, is_active_selection, preferences, created_at, revoked_at
			 FROM integration.plugin_account_links
			 WHERE tenant_id = $1
			   AND revoked_at IS NULL
			   AND ($2 = '' OR plugin_id = $2)
			   AND ($3 = 0 OR mailbox_id = $3)
			   AND ($4 = '' OR external_subject = $4)
			 ORDER BY id ASC`,
			tenantID, filter.PluginID, filter.MailboxID, filter.ExternalSubject,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var rec AccountLinkRecord
			if err := rows.Scan(
				&rec.ID, &rec.TenantID, &rec.PluginID, &rec.MailboxID, &rec.UserID, &rec.ExternalSubject,
				&rec.DelegatedScopes, &rec.IsActiveSelection, &rec.Preferences, &rec.CreatedAt, &rec.RevokedAt,
			); err != nil {
				return err
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateAccountLink updates preferences and active selection for an account link.
func (s *PGStore) UpdateAccountLink(ctx context.Context, tenantID, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	return s.updateAccountLinkScoped(ctx, tenantID, "", linkID, preferences, isActiveSelection)
}

// UpdateAccountLinkForPlugin updates preferences and active selection for an account link
// only when the link belongs to pluginID.
func (s *PGStore) UpdateAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	if strings.TrimSpace(pluginID) == "" {
		return AccountLinkRecord{}, ErrAccountLinkNotFound
	}
	return s.updateAccountLinkScoped(ctx, tenantID, pluginID, linkID, preferences, isActiveSelection)
}

func (s *PGStore) updateAccountLinkScoped(ctx context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	var out AccountLinkRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if isActiveSelection != nil && *isActiveSelection {
			var foundPluginID, extSubj string
			err := tx.QueryRow(ctx,
				`SELECT plugin_id, external_subject
				 FROM integration.plugin_account_links
				 WHERE tenant_id = $1 AND id = $2 AND ($3 = '' OR plugin_id = $3) AND revoked_at IS NULL`,
				tenantID, linkID, pluginID,
			).Scan(&foundPluginID, &extSubj)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAccountLinkNotFound
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`UPDATE integration.plugin_account_links
				 SET is_active_selection = false
				 WHERE tenant_id = $1 AND plugin_id = $2 AND external_subject = $3 AND id <> $4 AND revoked_at IS NULL`,
				tenantID, foundPluginID, extSubj, linkID,
			); err != nil {
				return err
			}
		}

		var prefsArg []byte
		if trimmed := strings.TrimSpace(string(preferences)); trimmed != "" && trimmed != "null" {
			prefsArg = []byte(trimmed)
		}
		err := tx.QueryRow(ctx,
			`UPDATE integration.plugin_account_links
			 SET preferences = CASE
			         WHEN $3::jsonb IS NULL THEN preferences
			         ELSE COALESCE(preferences, '{}'::jsonb) || ($3::jsonb - 'sealed_mail_secret' - 'app_password_id')
			     END,
			     is_active_selection = COALESCE($4, is_active_selection)
			 WHERE tenant_id = $1 AND id = $2 AND ($5 = '' OR plugin_id = $5) AND revoked_at IS NULL
			 RETURNING id, tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			           delegated_scopes, is_active_selection, preferences, created_at, revoked_at`,
			tenantID, linkID, prefsArg, isActiveSelection, pluginID,
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID, &out.ExternalSubject,
			&out.DelegatedScopes, &out.IsActiveSelection, &out.Preferences, &out.CreatedAt, &out.RevokedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountLinkNotFound
		}
		return err
	})
	return out, err
}

// RevokeAccountLink revokes an external account link for tenantID.
func (s *PGStore) RevokeAccountLink(ctx context.Context, tenantID, linkID int64) error {
	return s.revokeAccountLinkScoped(ctx, tenantID, "", linkID)
}

// RevokeAccountLinkForPlugin revokes an external account link for tenantID only when owned by pluginID.
func (s *PGStore) RevokeAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64) error {
	if strings.TrimSpace(pluginID) == "" {
		return ErrAccountLinkNotFound
	}
	return s.revokeAccountLinkScoped(ctx, tenantID, pluginID, linkID)
}

func (s *PGStore) revokeAccountLinkScoped(ctx context.Context, tenantID int64, pluginID string, linkID int64) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var pluginFound, extSubj string
		var wasActive bool
		err := tx.QueryRow(ctx,
			`UPDATE integration.plugin_account_links
			 SET revoked_at = now()
			 WHERE tenant_id = $1 AND id = $2 AND ($3 = '' OR plugin_id = $3) AND revoked_at IS NULL
			 RETURNING plugin_id, external_subject, is_active_selection`,
			tenantID, linkID, pluginID,
		).Scan(&pluginFound, &extSubj, &wasActive)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountLinkNotFound
		}
		if err != nil {
			return err
		}
		if wasActive {
			if _, err := tx.Exec(ctx,
				`UPDATE integration.plugin_account_links
				 SET is_active_selection = true
				 WHERE id = (
					 SELECT id FROM integration.plugin_account_links
					 WHERE tenant_id = $1 AND plugin_id = $2 AND external_subject = $3 AND revoked_at IS NULL
					 ORDER BY id ASC
					 LIMIT 1
				 )`,
				tenantID, pluginFound, extSubj,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- Bind Tokens (RLS) ---

// CreateBindToken inserts a short-lived account bind token.
func (s *PGStore) CreateBindToken(ctx context.Context, rec BindTokenRecord) (BindTokenRecord, error) {
	scopes := rec.DelegatedScopes
	if scopes == nil {
		scopes = []string{}
	}
	var out BindTokenRecord
	err := s.withTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO integration.plugin_bind_tokens
			 (token_hash, tenant_id, plugin_id, mailbox_id, user_id, delegated_scopes, expires_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 RETURNING token_hash, tenant_id, plugin_id, mailbox_id, user_id, delegated_scopes, expires_at, consumed_at, created_at`,
			rec.TokenHash, rec.TenantID, rec.PluginID, rec.MailboxID, rec.UserID, scopes, rec.ExpiresAt,
		).Scan(
			&out.TokenHash, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID,
			&out.DelegatedScopes, &out.ExpiresAt, &out.ConsumedAt, &out.CreatedAt,
		)
	})
	return out, err
}

// GetBindToken fetches an unconsumed bind token by hash.
func (s *PGStore) GetBindToken(ctx context.Context, tenantID int64, tokenHash string) (BindTokenRecord, error) {
	var out BindTokenRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT token_hash, tenant_id, plugin_id, mailbox_id, user_id, delegated_scopes, expires_at, consumed_at, created_at
			 FROM integration.plugin_bind_tokens
			 WHERE tenant_id = $1 AND token_hash = $2`,
			tenantID, tokenHash,
		).Scan(
			&out.TokenHash, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID,
			&out.DelegatedScopes, &out.ExpiresAt, &out.ConsumedAt, &out.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBindTokenInvalid
		}
		return err
	})
	return out, err
}

// ConsumeBindToken atomically consumes a bind token and creates the account link.
func (s *PGStore) ConsumeBindToken(ctx context.Context, tenantID int64, tokenHash, externalSubject string, externalChatID *int64, preferences json.RawMessage) (AccountLinkRecord, error) {
	if len(preferences) == 0 {
		preferences = json.RawMessage(`{}`)
	}
	var out AccountLinkRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var tok BindTokenRecord
		err := tx.QueryRow(ctx,
			`UPDATE integration.plugin_bind_tokens
			 SET consumed_at = now()
			 WHERE tenant_id = $1 AND token_hash = $2 AND consumed_at IS NULL AND expires_at > now()
			 RETURNING token_hash, tenant_id, plugin_id, mailbox_id, user_id, delegated_scopes, expires_at, consumed_at, created_at`,
			tenantID, tokenHash,
		).Scan(
			&tok.TokenHash, &tok.TenantID, &tok.PluginID, &tok.MailboxID, &tok.UserID,
			&tok.DelegatedScopes, &tok.ExpiresAt, &tok.ConsumedAt, &tok.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBindTokenInvalid
		}
		if err != nil {
			return err
		}

		var hasDefault bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(
				SELECT 1 FROM integration.plugin_account_links
				WHERE tenant_id = $1 AND plugin_id = $2 AND external_subject = $3
				  AND is_active_selection = true AND revoked_at IS NULL
			)`,
			tok.TenantID, tok.PluginID, externalSubject,
		).Scan(&hasDefault); err != nil {
			return err
		}
		isDefault := !hasDefault

		scopes := tok.DelegatedScopes
		if scopes == nil {
			scopes = []string{}
		}
		_ = externalChatID
		return tx.QueryRow(ctx,
			`INSERT INTO integration.plugin_account_links
			 (tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			  delegated_scopes, is_active_selection, preferences)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT (tenant_id, plugin_id, mailbox_id, external_subject) WHERE revoked_at IS NULL
			 DO UPDATE SET
			   user_id = COALESCE(EXCLUDED.user_id, integration.plugin_account_links.user_id),
			   delegated_scopes = EXCLUDED.delegated_scopes,
			   is_active_selection = integration.plugin_account_links.is_active_selection OR EXCLUDED.is_active_selection,
			   preferences = EXCLUDED.preferences
			 RETURNING id, tenant_id, plugin_id, mailbox_id, user_id, external_subject,
			           delegated_scopes, is_active_selection, preferences, created_at, revoked_at`,
			tok.TenantID, tok.PluginID, tok.MailboxID, tok.UserID, externalSubject,
			scopes, isDefault, []byte(preferences),
		).Scan(
			&out.ID, &out.TenantID, &out.PluginID, &out.MailboxID, &out.UserID, &out.ExternalSubject,
			&out.DelegatedScopes, &out.IsActiveSelection, &out.Preferences, &out.CreatedAt, &out.RevokedAt,
		)
	})
	return out, err
}

// CancelBindToken cancels an unconsumed bind token.
func (s *PGStore) CancelBindToken(ctx context.Context, tenantID int64, tokenHash string) error {
	return s.cancelBindTokenScoped(ctx, tenantID, "", tokenHash)
}

// CancelBindTokenForPlugin cancels an unconsumed bind token only when owned by pluginID.
func (s *PGStore) CancelBindTokenForPlugin(ctx context.Context, tenantID int64, pluginID, tokenHash string) error {
	if strings.TrimSpace(pluginID) == "" {
		return ErrBindTokenInvalid
	}
	return s.cancelBindTokenScoped(ctx, tenantID, pluginID, tokenHash)
}

func (s *PGStore) cancelBindTokenScoped(ctx context.Context, tenantID int64, pluginID, tokenHash string) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM integration.plugin_bind_tokens
			 WHERE tenant_id = $1 AND token_hash = $2 AND ($3 = '' OR plugin_id = $3) AND consumed_at IS NULL`,
			tenantID, tokenHash, pluginID,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrBindTokenInvalid
		}
		return nil
	})
}

// --- Plugin KV ---

// KVGet fetches a plugin KV entry by pluginID and key.
func (s *PGStore) KVGet(ctx context.Context, pluginID, key string) (KVRecord, error) {
	if err := s.checkPool(); err != nil {
		return KVRecord{}, err
	}
	var rec KVRecord
	err := s.pool.QueryRow(ctx,
		`SELECT plugin_id, key, value, expires_at, updated_at
		 FROM integration.plugin_kv
		 WHERE plugin_id = $1 AND key = $2
		   AND (expires_at IS NULL OR expires_at > now())`,
		pluginID, key,
	).Scan(&rec.PluginID, &rec.Key, &rec.Value, &rec.ExpiresAt, &rec.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return KVRecord{}, ErrKVNotFound
	}
	return rec, err
}

const (
	defaultKVMaxKeyBytes   = 256
	defaultKVMaxValueBytes = 256 * 1024
	defaultKVMaxEntries    = 5000
	defaultKVMaxTotalBytes = 32 * 1024 * 1024
)

// ErrKVQuotaExceeded indicates a plugin exceeded its KV key, value, entry count, or total byte quota.
var ErrKVQuotaExceeded = errors.New("plugin kv quota exceeded")

func envInt64OrDefault(name string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// KVPut inserts or updates a plugin KV entry with an optional expiration, enforcing per-plugin quotas.
func (s *PGStore) KVPut(ctx context.Context, pluginID, key string, value []byte, expiresAt *time.Time) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	maxKey := int(envInt64OrDefault("URMAIL_PLUGIN_KV_MAX_KEY_BYTES", defaultKVMaxKeyBytes))
	maxVal := int(envInt64OrDefault("URMAIL_PLUGIN_KV_MAX_VALUE_BYTES", defaultKVMaxValueBytes))
	maxEntries := envInt64OrDefault("URMAIL_PLUGIN_KV_MAX_ENTRIES", defaultKVMaxEntries)
	maxTotal := envInt64OrDefault("URMAIL_PLUGIN_KV_MAX_TOTAL_BYTES", defaultKVMaxTotalBytes)

	if len(key) == 0 || len(key) > maxKey {
		return fmt.Errorf("%w: key length exceeds %d bytes", ErrKVQuotaExceeded, maxKey)
	}
	if len(value) > maxVal {
		return fmt.Errorf("%w: value size exceeds %d bytes", ErrKVQuotaExceeded, maxVal)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Clean up expired entries for this plugin before counting quota.
	if _, err := tx.Exec(ctx,
		`DELETE FROM integration.plugin_kv WHERE plugin_id = $1 AND expires_at IS NOT NULL AND expires_at <= now()`,
		pluginID,
	); err != nil {
		return err
	}

	var otherCount, otherBytes int64
	if err := tx.QueryRow(ctx,
		`SELECT COUNT(*) FILTER (WHERE key <> $2),
		        COALESCE(SUM(octet_length(value)) FILTER (WHERE key <> $2), 0)
		 FROM integration.plugin_kv
		 WHERE plugin_id = $1`,
		pluginID, key,
	).Scan(&otherCount, &otherBytes); err != nil {
		return err
	}
	if otherCount+1 > maxEntries {
		return fmt.Errorf("%w: entry count exceeds %d", ErrKVQuotaExceeded, maxEntries)
	}
	if otherBytes+int64(len(value)) > maxTotal {
		return fmt.Errorf("%w: total bytes exceeds %d", ErrKVQuotaExceeded, maxTotal)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO integration.plugin_kv (plugin_id, key, value, expires_at, updated_at)
		 VALUES ($1, $2, $3, $4, now())
		 ON CONFLICT (plugin_id, key) DO UPDATE SET
		   value = EXCLUDED.value,
		   expires_at = EXCLUDED.expires_at,
		   updated_at = now()`,
		pluginID, key, value, expiresAt,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// KVDelete removes a plugin KV entry.
func (s *PGStore) KVDelete(ctx context.Context, pluginID, key string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx,
		`DELETE FROM integration.plugin_kv WHERE plugin_id = $1 AND key = $2`,
		pluginID, key,
	)
	return err
}

// KVList lists plugin KV entries matching prefix up to limit.
func (s *PGStore) KVList(ctx context.Context, pluginID, prefix string, limit int) ([]KVRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx,
		`SELECT plugin_id, key, expires_at, updated_at
		 FROM integration.plugin_kv
		 WHERE plugin_id = $1
		   AND ($2 = '' OR key LIKE $2 || '%')
		   AND (expires_at IS NULL OR expires_at > now())
		 ORDER BY key ASC
		 LIMIT $3`,
		pluginID, prefix, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []KVRecord
	for rows.Next() {
		var rec KVRecord
		if err := rows.Scan(&rec.PluginID, &rec.Key, &rec.ExpiresAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// --- Approval Challenges ---

// CreateApprovalChallenge inserts a new approval challenge for a plugin action.
func (s *PGStore) CreateApprovalChallenge(ctx context.Context, rec ApprovalChallengeRecord) (ApprovalChallengeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ApprovalChallengeRecord{}, err
	}
	meta := rec.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	if rec.TenantID <= 0 {
		rec.TenantID = 1
	}
	var out ApprovalChallengeRecord
	err := s.pool.QueryRow(ctx,
		`INSERT INTO identity.approval_challenges
		 (id, tenant_id, user_id, mailbox_id, plugin_id, external_subject, token_hash, status, metadata, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9)
		 RETURNING id, tenant_id, user_id, mailbox_id, plugin_id, external_subject, token_hash, status, metadata, expires_at, responded_at, created_at`,
		rec.ID, rec.TenantID, rec.UserID, rec.MailboxID, rec.PluginID, rec.ExternalSubject, rec.TokenHash, []byte(meta), rec.ExpiresAt,
	).Scan(
		&out.ID, &out.TenantID, &out.UserID, &out.MailboxID, &out.PluginID, &out.ExternalSubject,
		&out.TokenHash, &out.Status, &out.Metadata, &out.ExpiresAt, &out.RespondedAt, &out.CreatedAt,
	)
	return out, err
}

// RespondApprovalChallenge records an approval or denial decision for a challenge,
// verifying per-plugin token ownership and an active delegated user binding.
func (s *PGStore) RespondApprovalChallenge(ctx context.Context, pluginID, externalSubject, challengeID, tokenHash, decision string) (ApprovalChallengeRecord, error) {
	if err := s.checkPool(); err != nil {
		return ApprovalChallengeRecord{}, err
	}
	pluginID = strings.TrimSpace(pluginID)
	externalSubject = strings.TrimSpace(externalSubject)
	if pluginID == "" || externalSubject == "" || strings.TrimSpace(challengeID) == "" || strings.TrimSpace(tokenHash) == "" {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ApprovalChallengeRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		userID *int64
		status string
	)
	err = tx.QueryRow(ctx,
		`SELECT c.user_id, c.status
		 FROM identity.approval_challenges c
		 JOIN identity.approval_challenge_tokens t
		   ON t.challenge_id = c.id
		 WHERE c.id = $1
		   AND t.plugin_id = $2
		   AND t.token_hash = $3
		   AND c.status = 'pending'
		   AND c.expires_at > now()
		 FOR UPDATE OF c`,
		challengeID, pluginID, tokenHash,
	).Scan(&userID, &status)
	if errors.Is(err, pgx.ErrNoRows) || userID == nil || *userID <= 0 {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}
	if err != nil {
		return ApprovalChallengeRecord{}, err
	}

	var hasBinding bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM integration.plugin_account_links l
			JOIN integration.plugins p ON p.id = l.plugin_id
			WHERE l.user_id = $1
			  AND l.plugin_id = $2
			  AND l.external_subject = $3
			  AND l.revoked_at IS NULL
			  AND p.enabled = true
			  AND 'auth:challenge:respond' = ANY(l.delegated_scopes)
		)`,
		*userID, pluginID, externalSubject,
	).Scan(&hasBinding); err != nil {
		return ApprovalChallengeRecord{}, err
	}
	if !hasBinding {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}

	var out ApprovalChallengeRecord
	err = tx.QueryRow(ctx,
		`UPDATE identity.approval_challenges
		 SET status = $2,
		     plugin_id = $3,
		     external_subject = $4,
		     responded_at = now()
		 WHERE id = $1
		   AND status = 'pending'
		   AND expires_at > now()
		 RETURNING id, tenant_id, user_id, mailbox_id, plugin_id, external_subject, token_hash, status, metadata, expires_at, responded_at, created_at`,
		challengeID, decision, pluginID, externalSubject,
	).Scan(
		&out.ID, &out.TenantID, &out.UserID, &out.MailboxID, &out.PluginID, &out.ExternalSubject,
		&out.TokenHash, &out.Status, &out.Metadata, &out.ExpiresAt, &out.RespondedAt, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}
	if err != nil {
		return ApprovalChallengeRecord{}, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM identity.approval_challenge_tokens WHERE challenge_id = $1`, challengeID); err != nil {
		return ApprovalChallengeRecord{}, err
	}

	detailBytes, _ := json.Marshal(map[string]any{
		"challenge_id":     challengeID,
		"decision":         decision,
		"user_id":          *userID,
		"external_subject": externalSubject,
	})
	if _, err := tx.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
		 VALUES ($1, 1, 'auth.approval_challenge.responded', $2, '', 'plugin_oauth', $3)`,
		*userID, pluginID, string(detailBytes),
	); err != nil {
		return ApprovalChallengeRecord{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return ApprovalChallengeRecord{}, err
	}
	return out, nil
}

// --- CompatStore implementation ---

// SetPluginCompatState updates v3 compatibility state, optional approved permissions,
// and optionally synchronizes event subscriptions, hooks, and capabilities.
func (s *PGStore) SetPluginCompatState(ctx context.Context, pluginID string, state CompatStateUpdate) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	var incompatParam any
	if state.IncompatibleReason != nil {
		b, err := json.Marshal(state.IncompatibleReason)
		if err != nil {
			return PluginRecord{}, fmt.Errorf("plugin: marshal incompatible_reason: %w", err)
		}
		incompatParam = b
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var rec PluginRecord
	if state.UpdateApprovedPermissions {
		scopes := state.ApprovedScopes
		if scopes == nil {
			scopes = []string{}
		}
		hosts := state.ApprovedHosts
		if hosts == nil {
			hosts = []string{}
		}
		hostCaps := state.ApprovedHostCapabilities
		if hostCaps == nil {
			hostCaps = []string{}
		}
		hooksJSON := []byte("[]")
		if len(state.ApprovedHooks) > 0 {
			hooksJSON, err = json.Marshal(state.ApprovedHooks)
			if err != nil {
				return PluginRecord{}, fmt.Errorf("plugin: marshal approved_hooks: %w", err)
			}
		}
		backendHooksJSON := []byte("[]")
		if len(state.ApprovedBackendHooks) > 0 {
			backendHooksJSON, err = json.Marshal(state.ApprovedBackendHooks)
			if err != nil {
				return PluginRecord{}, fmt.Errorf("plugin: marshal approved_backend_hooks: %w", err)
			}
		}
		rec, err = scanPluginRecord(tx.QueryRow(ctx,
			`UPDATE integration.plugins
			 SET status = $2,
			     enabled = $3,
			     approved_by_operator = COALESCE($4, approved_by_operator),
			     incompatible_reason = $5,
			     checked_core_version = $6,
			     was_enabled_before_incompat = $7,
			     last_error = CASE WHEN $2 = 'running' AND last_error LIKE 'corrupt\_record:%' THEN '' ELSE last_error END,
			     approved_scopes = $8,
			     approved_hosts = $9,
			     approved_host_capabilities = $10,
			     approved_hooks = $11,
			     approved_backend_hooks = $12,
			     hook_approval_recorded = true,
			     updated_at = now()
			 WHERE id = $1
			 RETURNING `+pluginSelectColumns,
			pluginID, state.Status, state.Enabled, state.ApprovedByOperator,
			incompatParam, state.CheckedCoreVersion, state.WasEnabledBeforeIncompat,
			scopes, hosts, hostCaps, hooksJSON, backendHooksJSON,
		))
	} else {
		rec, err = scanPluginRecord(tx.QueryRow(ctx,
			`UPDATE integration.plugins
			 SET status = $2,
			     enabled = $3,
			     approved_by_operator = COALESCE($4, approved_by_operator),
			     incompatible_reason = $5,
			     checked_core_version = $6,
			     was_enabled_before_incompat = $7,
			     last_error = CASE WHEN $2 = 'running' AND last_error LIKE 'corrupt\_record:%' THEN '' ELSE last_error END,
			     updated_at = now()
			 WHERE id = $1
			 RETURNING `+pluginSelectColumns,
			pluginID, state.Status, state.Enabled, state.ApprovedByOperator,
			incompatParam, state.CheckedCoreVersion, state.WasEnabledBeforeIncompat,
		))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}

	if state.SyncSubscriptionsAndHooks {
		if err := syncEventSubscriptionsTx(ctx, tx, pluginID, rec.Manifest.Events, state.Enabled); err != nil {
			return PluginRecord{}, err
		}
		if err := syncPluginHooksTx(ctx, tx, pluginID, effectiveApprovedHooks(rec.Manifest.Hooks, rec.ApprovedHooks), state.Enabled); err != nil {
			return PluginRecord{}, err
		}
		if err := syncPluginCapabilitiesTx(ctx, tx, pluginID, rec.Manifest.Provides, state.Enabled); err != nil {
			return PluginRecord{}, err
		}
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return PluginRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// SyncPluginHooksAndCapabilities synchronizes integration.plugin_hooks and integration.plugin_capabilities.
func (s *PGStore) SyncPluginHooksAndCapabilities(ctx context.Context, pluginID string, manifest Manifest, enabled bool) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Only hooks the operator approved (and that still fit inside the approval) are
	// ever activated; the manifest alone never grants hook registration.
	var approvedHooksRaw []byte
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(approved_hooks, '[]'::jsonb) FROM integration.plugins WHERE id = $1`, pluginID,
	).Scan(&approvedHooksRaw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPluginNotFound
		}
		return err
	}
	var approvedHooks []HookManifest
	if len(approvedHooksRaw) > 0 && string(approvedHooksRaw) != "null" {
		if err := json.Unmarshal(approvedHooksRaw, &approvedHooks); err != nil {
			return fmt.Errorf("plugin: unmarshal approved_hooks: %w", err)
		}
	}

	if err := syncEventSubscriptionsTx(ctx, tx, pluginID, manifest.Events, enabled); err != nil {
		return err
	}
	if err := syncPluginHooksTx(ctx, tx, pluginID, effectiveApprovedHooks(manifest.Hooks, approvedHooks), enabled); err != nil {
		return err
	}
	if err := syncPluginCapabilitiesTx(ctx, tx, pluginID, manifest.Provides, enabled); err != nil {
		return err
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpsertHookStageSafeMode activates or updates safe mode for a hook stage (D-E11).
func (s *PGStore) UpsertHookStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	if len(reason) == 0 {
		reason = json.RawMessage(`{}`)
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO integration.hook_stage_safe_mode (stage, reason, entered_at, acked_by, acked_at)
		 VALUES ($1, $2, now(), NULL, NULL)
		 ON CONFLICT (stage) DO UPDATE SET
		   reason = EXCLUDED.reason,
		   entered_at = now(),
		   acked_by = NULL,
		   acked_at = NULL`,
		stage, []byte(reason),
	)
	return err
}

// DeleteHookStageSafeMode clears safe mode for a hook stage.
func (s *PGStore) DeleteHookStageSafeMode(ctx context.Context, stage string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM integration.hook_stage_safe_mode WHERE stage = $1`, stage)
	return err
}

// ListHookStageSafeModes returns all hook stages currently in safe mode.
func (s *PGStore) ListHookStageSafeModes(ctx context.Context) ([]HookStageSafeModeRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT stage, reason, entered_at, acked_by, acked_at
		 FROM integration.hook_stage_safe_mode
		 ORDER BY stage ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HookStageSafeModeRecord
	for rows.Next() {
		var rec HookStageSafeModeRecord
		var reasonBytes []byte
		if err := rows.Scan(&rec.Stage, &reasonBytes, &rec.EnteredAt, &rec.AckedBy, &rec.AckedAt); err != nil {
			return nil, err
		}
		rec.Reason = json.RawMessage(reasonBytes)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// AckHookStageSafeMode records operator acknowledgement of a hook stage safe mode.
func (s *PGStore) AckHookStageSafeMode(ctx context.Context, stage string, actorUserID int64) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE integration.hook_stage_safe_mode
		 SET acked_by = $2, acked_at = now()
		 WHERE stage = $1`,
		stage, actorUserID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSafeModeStageNotFound
	}
	return nil
}

// RevokeTrustedPublisher marks a non-builtin trusted publisher as revoked, immediately
// disables all active plugins from that publisher along with their subscriptions, hooks,
// and capabilities, notifies urmail_plugin_changed, and returns the disabled plugin IDs.
func (s *PGStore) RevokeTrustedPublisher(ctx context.Context, publisher string) ([]string, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	if publisher == OfficialPublisher {
		return nil, ErrBuiltinPublisherImmutable
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var builtin bool
	err = tx.QueryRow(ctx,
		`SELECT builtin FROM integration.plugin_trusted_publishers WHERE publisher = $1 FOR UPDATE`,
		publisher,
	).Scan(&builtin)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUntrustedPublisher
	}
	if err != nil {
		return nil, err
	}
	if builtin {
		return nil, ErrBuiltinPublisherImmutable
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_trusted_publishers
		 SET revoked_at = now()
		 WHERE publisher = $1`,
		publisher,
	); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx,
		`UPDATE integration.plugins
		 SET enabled = false,
		     status = 'disabled_incompatible',
		     last_error = 'trusted publisher revoked',
		     updated_at = now()
		 WHERE publisher = $1 AND enabled = true
		 RETURNING id`,
		publisher,
	)
	if err != nil {
		return nil, err
	}
	var disabledIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		disabledIDs = append(disabledIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, id := range disabledIDs {
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_event_subscriptions SET enabled = false WHERE plugin_id = $1`, id); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_hooks SET enabled = false WHERE plugin_id = $1`, id); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE integration.plugin_capabilities SET enabled = false WHERE plugin_id = $1`, id); err != nil {
			return nil, err
		}
		if err := notifyPluginChanged(ctx, tx, id); err != nil {
			return nil, err
		}
	}

	themeRows, err := tx.Query(ctx,
		`UPDATE integration.themes
		 SET status = 'disabled_incompatible',
		     updated_at = now()
		 WHERE publisher = $1 AND is_builtin = false
		 RETURNING id`,
		publisher,
	)
	if err != nil {
		return nil, err
	}
	var revokedThemeIDs []string
	for themeRows.Next() {
		var tid string
		if err := themeRows.Scan(&tid); err != nil {
			themeRows.Close()
			return nil, err
		}
		revokedThemeIDs = append(revokedThemeIDs, tid)
	}
	if err := themeRows.Err(); err != nil {
		themeRows.Close()
		return nil, err
	}
	themeRows.Close()

	if len(revokedThemeIDs) > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE integration.appearance_settings
			 SET theme_id = CASE WHEN theme_id = ANY($1) THEN 'builtin-default' ELSE theme_id END,
			     draft_theme_id = CASE WHEN draft_theme_id = ANY($1) THEN NULL ELSE draft_theme_id END,
			     user_choice_theme_ids = ARRAY(
			         SELECT x FROM unnest(user_choice_theme_ids) AS x WHERE NOT (x = ANY($1))
			     ),
			     revision = revision + 1,
			     updated_at = now()
			 WHERE theme_id = ANY($1) OR draft_theme_id = ANY($1) OR user_choice_theme_ids && $1`,
			revokedThemeIDs,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return disabledIDs, nil
}

// SetPluginAutoUpdate updates a plugin's auto_update flag.
func (s *PGStore) SetPluginAutoUpdate(ctx context.Context, pluginID string, autoUpdate bool) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	rec, err := scanPluginRecord(s.pool.QueryRow(ctx,
		`UPDATE integration.plugins
		 SET auto_update = $2,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+pluginSelectColumns,
		pluginID, autoUpdate,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

func normalizeDomainIDs(domainIDs []int64) []int64 {
	if len(domainIDs) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(domainIDs))
	out := make([]int64, 0, len(domainIDs))
	for _, id := range domainIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// SetPluginDomainScope updates a plugin's domain_scope and replaces its integration.plugin_domain_scopes rows.
func (s *PGStore) SetPluginDomainScope(ctx context.Context, pluginID, scope string, domainIDs []int64) (PluginRecord, error) {
	if err := s.checkPool(); err != nil {
		return PluginRecord{}, err
	}
	if scope != "all" && scope != "selected" {
		return PluginRecord{}, ErrInvalidDomainScope
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rec, err := scanPluginRecord(tx.QueryRow(ctx,
		`UPDATE integration.plugins
		 SET domain_scope = $2,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING `+pluginSelectColumns,
		pluginID, scope,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginRecord{}, ErrPluginNotFound
	}
	if err != nil {
		return PluginRecord{}, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM integration.plugin_domain_scopes WHERE plugin_id = $1`, pluginID); err != nil {
		return PluginRecord{}, err
	}

	if scope == "selected" {
		cleanIDs := normalizeDomainIDs(domainIDs)
		for _, domainID := range cleanIDs {
			if _, err := tx.Exec(ctx,
				`INSERT INTO integration.plugin_domain_scopes (plugin_id, domain_id)
				 VALUES ($1, $2)
				 ON CONFLICT (plugin_id, domain_id) DO NOTHING`,
				pluginID, domainID,
			); err != nil {
				return PluginRecord{}, err
			}
		}
		rec.DomainIDs = cleanIDs
	}

	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return PluginRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PluginRecord{}, err
	}
	return rec, nil
}

// GetPluginDomainScope returns a plugin's domain_scope and allowed domain IDs.
func (s *PGStore) GetPluginDomainScope(ctx context.Context, pluginID string) (string, []int64, error) {
	if err := s.checkPool(); err != nil {
		return "", nil, err
	}
	var scope string
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(domain_scope, ''), 'all')
		 FROM integration.plugins
		 WHERE id = $1`,
		pluginID,
	).Scan(&scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrPluginNotFound
	}
	if err != nil {
		return "", nil, err
	}
	if scope != "selected" {
		return scope, nil, nil
	}

	rows, err := s.pool.Query(ctx,
		`SELECT domain_id
		 FROM integration.plugin_domain_scopes
		 WHERE plugin_id = $1
		 ORDER BY domain_id ASC`,
		pluginID,
	)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()

	var domainIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return "", nil, err
		}
		domainIDs = append(domainIDs, id)
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	return scope, domainIDs, nil
}

// IsPluginAllowedForDomain reports whether pluginID is allowed to operate on domainID.
func (s *PGStore) IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error) {
	if err := s.checkPool(); err != nil {
		return false, err
	}
	var scope string
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(domain_scope, ''), 'all')
		 FROM integration.plugins
		 WHERE id = $1`,
		pluginID,
	).Scan(&scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrPluginNotFound
	}
	if err != nil {
		return false, err
	}
	if scope == "" || scope == "all" {
		return true, nil
	}
	if domainID <= 0 {
		return false, nil
	}
	var allowed bool
	err = s.pool.QueryRow(ctx,
		`SELECT EXISTS (
			SELECT 1 FROM integration.plugin_domain_scopes
			WHERE plugin_id = $1 AND domain_id = $2
		)`,
		pluginID, domainID,
	).Scan(&allowed)
	return allowed, err
}

// ListCapabilityProviders returns active capability providers filtered by optional capability and domainID.
func (s *PGStore) ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]CapabilityProviderRecord, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT c.plugin_id,
		        COALESCE(NULLIF(p.active_version, ''), p.version),
		        c.capability,
		        c.is_default,
		        c.priority,
		        c.enabled,
		        COALESCE(NULLIF(p.domain_scope, ''), 'all')
		 FROM integration.plugin_capabilities c
		 JOIN integration.plugins p ON p.id = c.plugin_id
		 WHERE p.enabled = true
		   AND p.status IN ('running', 'degraded')
		   AND c.enabled = true
		   AND ($1 = '' OR c.capability = $1)
		   AND ($2 <= 0 OR COALESCE(NULLIF(p.domain_scope, ''), 'all') = 'all' OR EXISTS (
		       SELECT 1 FROM integration.plugin_domain_scopes ds
		       WHERE ds.plugin_id = p.id AND ds.domain_id = $2
		   ))
		 ORDER BY c.is_default DESC, c.priority ASC, p.id ASC`,
		capability, domainID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CapabilityProviderRecord
	for rows.Next() {
		var rec CapabilityProviderRecord
		if err := rows.Scan(
			&rec.PluginID,
			&rec.Version,
			&rec.Capability,
			&rec.IsDefault,
			&rec.Priority,
			&rec.Enabled,
			&rec.DomainScope,
		); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// SetDefaultCapabilityProvider marks pluginID as the default provider for capability.
func (s *PGStore) SetDefaultCapabilityProvider(ctx context.Context, capability, pluginID string) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists int
	err = tx.QueryRow(ctx,
		`SELECT 1 FROM integration.plugin_capabilities WHERE plugin_id = $1 AND capability = $2`,
		pluginID, capability,
	).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPluginNotFound
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_capabilities
		 SET is_default = false
		 WHERE capability = $1 AND plugin_id <> $2`,
		capability, pluginID,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE integration.plugin_capabilities
		 SET is_default = true
		 WHERE plugin_id = $1 AND capability = $2`,
		pluginID, capability,
	); err != nil {
		return err
	}
	if err := notifyPluginChanged(ctx, tx, pluginID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
