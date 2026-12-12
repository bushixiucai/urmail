package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// Store 是远程服务相关表的 PostgreSQL 存储（事务内 set_config 租户，禁止 session 级 SET）。
type Store struct {
	pool *pgxpool.Pool
}

// NewStore 创建存储。
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// HasCloudConsent reports whether mailboxID has granted cloud data processing consent for pluginID.
func (s *Store) HasCloudConsent(ctx context.Context, mailboxID int64, pluginID string) (bool, error) {
	if s == nil || s.pool == nil || mailboxID <= 0 || pluginID == "" {
		return false, nil
	}
	var granted bool
	err := s.tx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM workspace.ai_cloud_consents WHERE tenant_id = $1 AND mailbox_id = $2 AND app_id = $3 AND granted)`,
			plugin.BuiltinTenantID, mailboxID, pluginID).Scan(&granted)
	})
	return granted, err
}

func (s *Store) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(plugin.BuiltinTenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ServiceState 是 integration.app_remote_services 的一行（缺失时为零值默认：未启用、代数 1）。
type ServiceState struct {
	PluginID        string     `json:"plugin_id"`
	ServiceID       string     `json:"service_id"`
	Endpoint        string     `json:"endpoint"` // 管理员覆盖端点；空串表示使用清单默认值
	Enabled         bool       `json:"enabled"`
	CredentialEpoch int        `json:"credential_epoch"`
	LastTestAt      *time.Time `json:"last_test_at,omitempty"`
	LastTestOK      *bool      `json:"last_test_ok,omitempty"`
	LastTestStatus  string     `json:"last_test_status,omitempty"`
	LastTestMS      *int       `json:"last_test_ms,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

const serviceColumns = `plugin_id, service_id, endpoint, enabled, credential_epoch, last_test_at, last_test_ok, last_test_status, last_test_ms, updated_at`

func scanService(row pgx.Row) (ServiceState, error) {
	var st ServiceState
	err := row.Scan(&st.PluginID, &st.ServiceID, &st.Endpoint, &st.Enabled, &st.CredentialEpoch,
		&st.LastTestAt, &st.LastTestOK, &st.LastTestStatus, &st.LastTestMS, &st.UpdatedAt)
	return st, err
}

// GetService 返回服务状态；没有记录时返回默认状态与 found=false。
func (s *Store) GetService(ctx context.Context, pluginID, serviceID string) (ServiceState, bool, error) {
	st := ServiceState{PluginID: pluginID, ServiceID: serviceID, CredentialEpoch: 1}
	found := false
	err := s.tx(ctx, func(tx pgx.Tx) error {
		row, err := scanService(tx.QueryRow(ctx, `SELECT `+serviceColumns+` FROM integration.app_remote_services
			WHERE tenant_id = $1 AND plugin_id = $2 AND service_id = $3`, plugin.BuiltinTenantID, pluginID, serviceID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		st, found = row, true
		return nil
	})
	return st, found, err
}

// SetEndpointEnabled 创建或更新服务的覆盖端点与启停开关（endpoint 为 nil 表示不改）。
func (s *Store) SetEndpointEnabled(ctx context.Context, pluginID, serviceID string, endpoint *string, enabled *bool, by int64) (ServiceState, error) {
	var out ServiceState
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var byArg any
		if by > 0 {
			byArg = by
		}
		row, err := scanService(tx.QueryRow(ctx, `INSERT INTO integration.app_remote_services (tenant_id, plugin_id, service_id, endpoint, enabled, updated_by)
			VALUES ($1, $2, $3, COALESCE($4, ''), COALESCE($5, false), $6)
			ON CONFLICT (tenant_id, plugin_id, service_id) DO UPDATE SET
				endpoint = COALESCE($4, integration.app_remote_services.endpoint),
				enabled = COALESCE($5, integration.app_remote_services.enabled),
				updated_by = $6, updated_at = now()
			RETURNING `+serviceColumns, plugin.BuiltinTenantID, pluginID, serviceID, endpoint, enabled, byArg))
		out = row
		return err
	})
	return out, err
}

// BumpEpoch 递增服务的回调凭据代数：所有此前签发的回调令牌立即失效。
func (s *Store) BumpEpoch(ctx context.Context, pluginID, serviceID string, by int64) (int, error) {
	var epoch int
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var byArg any
		if by > 0 {
			byArg = by
		}
		return tx.QueryRow(ctx, `INSERT INTO integration.app_remote_services (tenant_id, plugin_id, service_id, credential_epoch, updated_by)
			VALUES ($1, $2, $3, 2, $4)
			ON CONFLICT (tenant_id, plugin_id, service_id) DO UPDATE SET
				credential_epoch = integration.app_remote_services.credential_epoch + 1, updated_by = $4, updated_at = now()
			RETURNING credential_epoch`, plugin.BuiltinTenantID, pluginID, serviceID, byArg).Scan(&epoch)
	})
	return epoch, err
}

// RecordTest 记录最近一次连通性测试结果。
func (s *Store) RecordTest(ctx context.Context, pluginID, serviceID string, ok bool, status string, ms int, at time.Time) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO integration.app_remote_services (tenant_id, plugin_id, service_id, last_test_at, last_test_ok, last_test_status, last_test_ms)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (tenant_id, plugin_id, service_id) DO UPDATE SET
				last_test_at = $4, last_test_ok = $5, last_test_status = $6, last_test_ms = $7`,
			plugin.BuiltinTenantID, pluginID, serviceID, at, ok, truncate(status, 64), ms)
		return err
	})
}

// ---- 白名单 ----

// AllowEntry 是一条出站白名单规则。
type AllowEntry struct {
	ID        int64     `json:"id"`
	PluginID  string    `json:"plugin_id"`
	Kind      string    `json:"kind"` // host | cidr
	Value     string    `json:"value"`
	Ports     []int     `json:"ports"`
	Note      string    `json:"note,omitempty"`
	CreatedBy *int64    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ListAllow 返回应用的全部白名单规则。
func (s *Store) ListAllow(ctx context.Context, pluginID string) ([]AllowEntry, error) {
	out := []AllowEntry{}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, plugin_id, kind, value, ports, note, created_by, created_at
			FROM integration.app_remote_allowlist WHERE tenant_id = $1 AND plugin_id = $2 ORDER BY id`, plugin.BuiltinTenantID, pluginID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e AllowEntry
			var ports []int32
			if err := rows.Scan(&e.ID, &e.PluginID, &e.Kind, &e.Value, &ports, &e.Note, &e.CreatedBy, &e.CreatedAt); err != nil {
				return err
			}
			e.Ports = make([]int, len(ports))
			for i, p := range ports {
				e.Ports[i] = int(p)
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// AddAllow 添加规则（同 kind+value 已存在时覆盖端口与备注）。
func (s *Store) AddAllow(ctx context.Context, e AllowEntry, by int64) (AllowEntry, error) {
	ports := make([]int32, len(e.Ports))
	for i, p := range e.Ports {
		if p < 1 || p > 65535 {
			return AllowEntry{}, fmt.Errorf("%w: port out of range", ErrInvalid)
		}
		ports[i] = int32(p)
	}
	var byArg any
	if by > 0 {
		byArg = by
	}
	var out AllowEntry
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var outPorts []int32
		err := tx.QueryRow(ctx, `INSERT INTO integration.app_remote_allowlist (tenant_id, plugin_id, kind, value, ports, note, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (tenant_id, plugin_id, kind, value) DO UPDATE SET ports = EXCLUDED.ports, note = EXCLUDED.note
			RETURNING id, plugin_id, kind, value, ports, note, created_by, created_at`,
			plugin.BuiltinTenantID, e.PluginID, e.Kind, e.Value, ports, truncate(e.Note, 256), byArg).
			Scan(&out.ID, &out.PluginID, &out.Kind, &out.Value, &outPorts, &out.Note, &out.CreatedBy, &out.CreatedAt)
		if err != nil {
			return err
		}
		out.Ports = make([]int, len(outPorts))
		for i, p := range outPorts {
			out.Ports[i] = int(p)
		}
		return nil
	})
	return out, err
}

// DeleteAllow 删除规则；不存在返回 ErrNotFound。
func (s *Store) DeleteAllow(ctx context.Context, pluginID string, id int64) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM integration.app_remote_allowlist WHERE tenant_id = $1 AND plugin_id = $2 AND id = $3`,
			plugin.BuiltinTenantID, pluginID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---- 回调凭据 ----

// Credential 是一条回调凭据（不含 secret）。
type Credential struct {
	CredID     string     `json:"cred_id"`
	PluginID   string     `json:"plugin_id"`
	ServiceID  string     `json:"service_id"`
	Label      string     `json:"label,omitempty"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	secretHash string
}

//nolint:gosec // G101: SQL column list, not a hardcoded credential.
const credColumns = `cred_id, plugin_id, service_id, label, scopes, expires_at, revoked_at, created_at, last_used_at, secret_hash`

func scanCredential(row pgx.Row) (Credential, error) {
	var c Credential
	err := row.Scan(&c.CredID, &c.PluginID, &c.ServiceID, &c.Label, &c.Scopes, &c.ExpiresAt, &c.RevokedAt, &c.CreatedAt, &c.LastUsedAt, &c.secretHash)
	if c.Scopes == nil {
		c.Scopes = []string{}
	}
	return c, err
}

// CreateCredential 保存新凭据（仅 secret 的哈希）。
func (s *Store) CreateCredential(ctx context.Context, c Credential, secretHash string, by int64) error {
	var byArg any
	if by > 0 {
		byArg = by
	}
	return s.tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO integration.app_remote_credentials
			(tenant_id, plugin_id, service_id, cred_id, secret_hash, label, scopes, expires_at, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			plugin.BuiltinTenantID, c.PluginID, c.ServiceID, c.CredID, secretHash, truncate(c.Label, 128), c.Scopes, c.ExpiresAt, byArg)
		return err
	})
}

// GetCredential 按 ID 读取凭据。
func (s *Store) GetCredential(ctx context.Context, credID string) (Credential, error) {
	var out Credential
	err := s.tx(ctx, func(tx pgx.Tx) error {
		c, err := scanCredential(tx.QueryRow(ctx, `SELECT `+credColumns+` FROM integration.app_remote_credentials
			WHERE tenant_id = $1 AND cred_id = $2`, plugin.BuiltinTenantID, credID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		out = c
		return err
	})
	return out, err
}

// ListCredentials 列出服务的凭据（含已撤销 / 已过期，便于审计）。
func (s *Store) ListCredentials(ctx context.Context, pluginID, serviceID string) ([]Credential, error) {
	out := []Credential{}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+credColumns+` FROM integration.app_remote_credentials
			WHERE tenant_id = $1 AND plugin_id = $2 AND service_id = $3 ORDER BY id DESC LIMIT 50`, plugin.BuiltinTenantID, pluginID, serviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCredential(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// RevokeCredential 撤销凭据；返回是否有行被撤销。
func (s *Store) RevokeCredential(ctx context.Context, pluginID, credID string) (bool, error) {
	revoked := false
	err := s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.app_remote_credentials SET revoked_at = now()
			WHERE tenant_id = $1 AND plugin_id = $2 AND cred_id = $3 AND revoked_at IS NULL`, plugin.BuiltinTenantID, pluginID, credID)
		revoked = tag.RowsAffected() > 0
		return err
	})
	return revoked, err
}

// RevokeServiceCredentials 撤销服务下全部凭据。
func (s *Store) RevokeServiceCredentials(ctx context.Context, pluginID, serviceID string) (int64, error) {
	var n int64
	err := s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE integration.app_remote_credentials SET revoked_at = now()
			WHERE tenant_id = $1 AND plugin_id = $2 AND service_id = $3 AND revoked_at IS NULL`, plugin.BuiltinTenantID, pluginID, serviceID)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// TouchCredential 记录最近使用时间。
func (s *Store) TouchCredential(ctx context.Context, credID string) {
	_ = s.tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE integration.app_remote_credentials SET last_used_at = now()
			WHERE tenant_id = $1 AND cred_id = $2`, plugin.BuiltinTenantID, credID)
		return err
	})
}

// HashSecret 返回 secret 的十六进制 SHA-256（凭据 secret 是 256 位随机数，无需慢哈希）。
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// ---- 统计 ----

// StatDelta 是一次调用对小时桶的增量。
type StatDelta struct {
	PluginID, ServiceID string
	Bucket              time.Time
	OK, Err, Blocked    bool
	Timeout, Breaker    bool
	DurationMS          int
	ErrorCode           string
}

// AddStat 把一次调用累加进小时桶。
func (s *Store) AddStat(ctx context.Context, d StatDelta) error {
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	bucket := d.Bucket.UTC().Truncate(time.Hour)
	return s.tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO integration.app_remote_stats
			(tenant_id, plugin_id, service_id, bucket, calls, ok, errors, blocked, timeouts, breaker_rejects, total_ms, max_ms, last_error)
			VALUES ($1, $2, $3, $4, 1, $5, $6, $7, $8, $9, $10::bigint, $10::integer, $11)
			ON CONFLICT (tenant_id, plugin_id, service_id, bucket) DO UPDATE SET
				calls = integration.app_remote_stats.calls + 1,
				ok = integration.app_remote_stats.ok + $5,
				errors = integration.app_remote_stats.errors + $6,
				blocked = integration.app_remote_stats.blocked + $7,
				timeouts = integration.app_remote_stats.timeouts + $8,
				breaker_rejects = integration.app_remote_stats.breaker_rejects + $9,
				total_ms = integration.app_remote_stats.total_ms + $10::bigint,
				max_ms = GREATEST(integration.app_remote_stats.max_ms, $10::integer),
				last_error = CASE WHEN $11 <> '' THEN $11 ELSE integration.app_remote_stats.last_error END`,
			plugin.BuiltinTenantID, d.PluginID, d.ServiceID, bucket,
			b2i(d.OK), b2i(d.Err), b2i(d.Blocked), b2i(d.Timeout), b2i(d.Breaker), d.DurationMS, truncate(d.ErrorCode, 64))
		return err
	})
}

// StatBucket 是一个小时桶的统计。
type StatBucket struct {
	Bucket         time.Time `json:"bucket"`
	Calls          int       `json:"calls"`
	OK             int       `json:"ok"`
	Errors         int       `json:"errors"`
	Blocked        int       `json:"blocked"`
	Timeouts       int       `json:"timeouts"`
	BreakerRejects int       `json:"breaker_rejects"`
	TotalMS        int64     `json:"total_ms"`
	MaxMS          int       `json:"max_ms"`
	LastError      string    `json:"last_error,omitempty"`
}

// Stats 返回 since 之后的小时桶（按时间倒序，最多 168 个）。
func (s *Store) Stats(ctx context.Context, pluginID, serviceID string, since time.Time) ([]StatBucket, error) {
	out := []StatBucket{}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT bucket, calls, ok, errors, blocked, timeouts, breaker_rejects, total_ms, max_ms, last_error
			FROM integration.app_remote_stats WHERE tenant_id = $1 AND plugin_id = $2 AND service_id = $3 AND bucket >= $4
			ORDER BY bucket DESC LIMIT 168`, plugin.BuiltinTenantID, pluginID, serviceID, since)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b StatBucket
			if err := rows.Scan(&b.Bucket, &b.Calls, &b.OK, &b.Errors, &b.Blocked, &b.Timeouts, &b.BreakerRejects, &b.TotalMS, &b.MaxMS, &b.LastError); err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

// truncate 按字符数（与 PG length() 一致）截断，不会切断多字节字符。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
