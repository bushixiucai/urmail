package marketplace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements StateStore against PostgreSQL integration.plugins,
// integration.tenant_plugins, and identity.oauth_clients.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed marketplace StateStore.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

var _ StateStore = (*PGStore)(nil)

func (s *PGStore) checkPool() error {
	if s == nil || s.pool == nil {
		return errors.New("marketplace: nil postgres pool")
	}
	return nil
}

func parseTenantID(tenantID string) (int64, error) {
	trimmed := strings.TrimSpace(tenantID)
	if trimmed == "" {
		return 0, ErrInvalidTenantID
	}
	tid, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || tid <= 0 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidTenantID, tenantID)
	}
	return tid, nil
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if err := s.checkPool(); err != nil {
		return err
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

// ListInstalledPlugins returns all operator-installed plugins from integration.plugins.
func (s *PGStore) ListInstalledPlugins(ctx context.Context) ([]PluginInstallation, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, COALESCE(NULLIF(active_version, ''), version), image_digest, manifest, installed_at
		 FROM integration.plugins
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PluginInstallation
	for rows.Next() {
		var inst PluginInstallation
		var manifestRaw []byte
		if err := rows.Scan(&inst.PluginID, &inst.Version, &inst.Digest, &manifestRaw, &inst.InstalledAt); err != nil {
			return nil, err
		}
		if len(manifestRaw) > 0 {
			var manifest struct {
				Name            string   `json:"name"`
				Description     string   `json:"description"`
				Scopes          []string `json:"scopes"`
				DelegatedScopes []string `json:"delegated_scopes"`
			}
			if json.Unmarshal(manifestRaw, &manifest) == nil {
				inst.Name = strings.TrimSpace(manifest.Name)
				inst.Description = strings.TrimSpace(manifest.Description)
				if len(manifest.Scopes) > 0 || len(manifest.DelegatedScopes) > 0 {
					seen := make(map[string]struct{}, len(manifest.Scopes)+len(manifest.DelegatedScopes))
					for _, sc := range append(append([]string(nil), manifest.Scopes...), manifest.DelegatedScopes...) {
						sc = strings.TrimSpace(sc)
						if sc != "" {
							if _, dup := seen[sc]; !dup {
								seen[sc] = struct{}{}
								inst.Scopes = append(inst.Scopes, sc)
							}
						}
					}
				}
			}
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

// ListTenantPluginStates returns plugin enablement states from integration.plugins.
func (s *PGStore) ListTenantPluginStates(ctx context.Context, tenantID string) ([]TenantPluginState, error) {
	if _, err := parseTenantID(tenantID); err != nil {
		return nil, err
	}
	if err := s.checkPool(); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx,
		`SELECT id, enabled, COALESCE(updated_at, installed_at)
		 FROM integration.plugins
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TenantPluginState
	for rows.Next() {
		var st TenantPluginState
		if err := rows.Scan(&st.PluginID, &st.Enabled, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.TenantID = strings.TrimSpace(tenantID)
		out = append(out, st)
	}
	return out, rows.Err()
}

// ListTenantOAuthApps returns tenant-scoped OAuth client authorizations from identity.oauth_clients.
func (s *PGStore) ListTenantOAuthApps(ctx context.Context, tenantID string) ([]OAuthAppAuthorization, error) {
	tid, err := parseTenantID(tenantID)
	if err != nil {
		return nil, err
	}

	var out []OAuthAppAuthorization
	err = s.withTenantTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT client_id, name, allowed_scopes, approved, revoked_at, created_at
			 FROM identity.oauth_clients
			 WHERE tenant_id = $1 AND name NOT LIKE 'plugin:%'
			 ORDER BY id ASC`,
			tid,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var clientID, name string
			var scopes []string
			var approved bool
			var revokedAt *time.Time
			var createdAt time.Time
			if err := rows.Scan(&clientID, &name, &scopes, &approved, &revokedAt, &createdAt); err != nil {
				return err
			}
			out = append(out, OAuthAppAuthorization{
				TenantID:     strconv.FormatInt(tid, 10),
				AppID:        clientID,
				ClientID:     clientID,
				Name:         name,
				Scopes:       scopes,
				Authorized:   approved && revokedAt == nil,
				AuthorizedAt: createdAt,
			})
		}
		return rows.Err()
	})
	return out, err
}

// ListRemoteIndexes returns all subscribed remote marketplace indexes.
func (s *PGStore) ListRemoteIndexes(ctx context.Context) ([]RemoteIndexSubscription, error) {
	if err := s.checkPool(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, index_url, public_key_b64, enabled, last_synced_at,
		        COALESCE(last_error, ''), cached_entries, created_at, updated_at
		 FROM integration.marketplace_indexes
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteIndexSubscription
	for rows.Next() {
		var sub RemoteIndexSubscription
		var rawEntries []byte
		if err := rows.Scan(
			&sub.ID, &sub.Name, &sub.IndexURL, &sub.PublicKeyB64, &sub.Enabled,
			&sub.LastSyncedAt, &sub.LastError, &rawEntries, &sub.CreatedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(rawEntries) > 0 {
			_ = json.Unmarshal(rawEntries, &sub.CachedEntries)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// AddRemoteIndex subscribes to a new remote marketplace index.
func (s *PGStore) AddRemoteIndex(ctx context.Context, name, indexURL, publicKeyB64 string, entries []IndexEntry) (RemoteIndexSubscription, error) {
	if err := s.checkPool(); err != nil {
		return RemoteIndexSubscription{}, err
	}
	if entries == nil {
		entries = []IndexEntry{}
	}
	rawEntries, err := json.Marshal(entries)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	var sub RemoteIndexSubscription
	var scannedEntries []byte
	err = s.pool.QueryRow(ctx,
		`INSERT INTO integration.marketplace_indexes (name, index_url, public_key_b64, cached_entries)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, name, index_url, public_key_b64, enabled, last_synced_at,
		           COALESCE(last_error, ''), cached_entries, created_at, updated_at`,
		name, indexURL, publicKeyB64, rawEntries,
	).Scan(
		&sub.ID, &sub.Name, &sub.IndexURL, &sub.PublicKeyB64, &sub.Enabled,
		&sub.LastSyncedAt, &sub.LastError, &scannedEntries, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	if len(scannedEntries) > 0 {
		_ = json.Unmarshal(scannedEntries, &sub.CachedEntries)
	}
	return sub, nil
}

// GetRemoteIndex fetches a remote index subscription by ID.
func (s *PGStore) GetRemoteIndex(ctx context.Context, id int64) (RemoteIndexSubscription, error) {
	if err := s.checkPool(); err != nil {
		return RemoteIndexSubscription{}, err
	}
	var sub RemoteIndexSubscription
	var scannedEntries []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, index_url, public_key_b64, enabled, last_synced_at,
		        COALESCE(last_error, ''), cached_entries, created_at, updated_at
		 FROM integration.marketplace_indexes
		 WHERE id = $1`,
		id,
	).Scan(
		&sub.ID, &sub.Name, &sub.IndexURL, &sub.PublicKeyB64, &sub.Enabled,
		&sub.LastSyncedAt, &sub.LastError, &scannedEntries, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	if len(scannedEntries) > 0 {
		_ = json.Unmarshal(scannedEntries, &sub.CachedEntries)
	}
	return sub, nil
}

// UpdateRemoteIndexSync updates cached entries and sync status for a remote index.
func (s *PGStore) UpdateRemoteIndexSync(ctx context.Context, id int64, entries []IndexEntry, syncErr string, syncedAt time.Time) (RemoteIndexSubscription, error) {
	if err := s.checkPool(); err != nil {
		return RemoteIndexSubscription{}, err
	}
	if entries == nil {
		entries = []IndexEntry{}
	}
	rawEntries, err := json.Marshal(entries)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	var sub RemoteIndexSubscription
	var scannedEntries []byte
	err = s.pool.QueryRow(ctx,
		`UPDATE integration.marketplace_indexes
		 SET cached_entries = $2,
		     last_error = $3,
		     last_synced_at = $4,
		     updated_at = now()
		 WHERE id = $1
		 RETURNING id, name, index_url, public_key_b64, enabled, last_synced_at,
		           COALESCE(last_error, ''), cached_entries, created_at, updated_at`,
		id, rawEntries, syncErr, syncedAt,
	).Scan(
		&sub.ID, &sub.Name, &sub.IndexURL, &sub.PublicKeyB64, &sub.Enabled,
		&sub.LastSyncedAt, &sub.LastError, &scannedEntries, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	if len(scannedEntries) > 0 {
		_ = json.Unmarshal(scannedEntries, &sub.CachedEntries)
	}
	return sub, nil
}

// DeleteRemoteIndex removes a remote index subscription by ID.
func (s *PGStore) DeleteRemoteIndex(ctx context.Context, id int64) error {
	if err := s.checkPool(); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM integration.marketplace_indexes WHERE id = $1`, id)
	return err
}
