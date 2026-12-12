package appext

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 能力绑定（EX-14、设计 §5.5）：管理员批准「调用方 → 提供方 + 能力」后，调用方才能经 core:broker@1 调用该能力。
// 未绑定一律拒绝。绑定随任一方应用卸载级联删除；提供方升级后不再声明该能力时，调用在运行期被拒绝（不依赖绑定行）。

// 绑定状态。
const (
	BindingApproved = "approved"
	BindingRevoked  = "revoked"
)

// Binding 是 integration.plugin_capability_bindings 的一行。
type Binding struct {
	ID               int64      `json:"id"`
	CallerPluginID   string     `json:"caller_plugin_id"`
	ProviderPluginID string     `json:"provider_plugin_id"`
	Capability       string     `json:"capability"`
	Status           string     `json:"status"`
	ApprovedBy       *int64     `json:"approved_by,omitempty"`
	ApprovedAt       time.Time  `json:"approved_at"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
}

// BindingFilter 是绑定列表的过滤条件；空字段表示不限。
type BindingFilter struct {
	CallerPluginID   string
	ProviderPluginID string
	Status           string
	Capability       string
}

// BindingStore 是绑定的持久化接口（PGBindingStore 实现）。
type BindingStore interface {
	// Approve 批准（或重新批准）一个绑定，幂等。
	Approve(ctx context.Context, b Binding, now time.Time) (Binding, error)
	// Revoke 撤销绑定；绑定不存在返回 ErrBindingNotFound。
	Revoke(ctx context.Context, id int64, by int64, now time.Time) (Binding, error)
	// Approved 返回调用方对某能力当前已批准的绑定。
	Approved(ctx context.Context, caller, capability string) ([]Binding, error)
	List(ctx context.Context, f BindingFilter) ([]Binding, error)
}

// ErrBindingNotFound 表示绑定不存在。
var ErrBindingNotFound = NewError(CodeNotFound, "capability binding not found")

// PGBindingStore 是 BindingStore 的 PostgreSQL 实现（事务内 SET LOCAL 租户，禁止 session 级 SET）。
type PGBindingStore struct {
	pool *pgxpool.Pool
}

// NewPGBindingStore 创建绑定存储。
func NewPGBindingStore(pool *pgxpool.Pool) *PGBindingStore { return &PGBindingStore{pool: pool} }

const bindingColumns = `id, caller_plugin_id, provider_plugin_id, capability, status, approved_by, approved_at, revoked_at`

func scanBinding(row pgx.Row) (Binding, error) {
	var b Binding
	err := row.Scan(&b.ID, &b.CallerPluginID, &b.ProviderPluginID, &b.Capability, &b.Status, &b.ApprovedBy, &b.ApprovedAt, &b.RevokedAt)
	return b, err
}

func (s *PGBindingStore) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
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

// Approve 实现 BindingStore。
func (s *PGBindingStore) Approve(ctx context.Context, b Binding, now time.Time) (Binding, error) {
	var out Binding
	err := s.tx(ctx, func(tx pgx.Tx) error {
		row, err := scanBinding(tx.QueryRow(ctx, `INSERT INTO integration.plugin_capability_bindings
			(tenant_id, caller_plugin_id, provider_plugin_id, capability, status, approved_by, approved_at, revoked_by, revoked_at, updated_at)
			VALUES ($1, $2, $3, $4, 'approved', $5, $6, NULL, NULL, $6)
			ON CONFLICT (caller_plugin_id, provider_plugin_id, capability) DO UPDATE SET
				status = 'approved', approved_by = EXCLUDED.approved_by, approved_at = EXCLUDED.approved_at,
				revoked_by = NULL, revoked_at = NULL, updated_at = EXCLUDED.updated_at
			RETURNING `+bindingColumns, plugin.BuiltinTenantID, b.CallerPluginID, b.ProviderPluginID, b.Capability, b.ApprovedBy, now))
		out = row
		return err
	})
	return out, err
}

// Revoke 实现 BindingStore。
func (s *PGBindingStore) Revoke(ctx context.Context, id int64, by int64, now time.Time) (Binding, error) {
	var out Binding
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var byArg any
		if by > 0 {
			byArg = by
		}
		row, err := scanBinding(tx.QueryRow(ctx, `UPDATE integration.plugin_capability_bindings
			SET status = 'revoked', revoked_by = $2, revoked_at = $3, updated_at = $3
			WHERE id = $1 RETURNING `+bindingColumns, id, byArg, now))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBindingNotFound
		}
		out = row
		return err
	})
	return out, err
}

// Approved 实现 BindingStore。
func (s *PGBindingStore) Approved(ctx context.Context, caller, capability string) ([]Binding, error) {
	return s.List(ctx, BindingFilter{CallerPluginID: caller, Status: BindingApproved, Capability: capability})
}

// List 实现 BindingStore。
func (s *PGBindingStore) List(ctx context.Context, f BindingFilter) ([]Binding, error) {
	var out []Binding
	err := s.tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+bindingColumns+` FROM integration.plugin_capability_bindings
			WHERE ($1 = '' OR caller_plugin_id = $1) AND ($2 = '' OR provider_plugin_id = $2)
			  AND ($3 = '' OR status = $3) AND ($4 = '' OR capability = $4)
			ORDER BY id LIMIT 500`, f.CallerPluginID, f.ProviderPluginID, f.Status, f.Capability)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, err := scanBinding(rows)
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

var _ BindingStore = (*PGBindingStore)(nil)

// ---------------------------------------------------------------------------
// 绑定批准的校验（纯函数）
// ---------------------------------------------------------------------------

// ValidateBinding 校验一个待批准的绑定：双方都是已安装的 v5 应用，调用方在 requires[] 声明了该能力，
// 提供方在 provides[] 声明了该能力且能力属于提供方自己的命名空间。管理员批准的是这三者的交集，
// 因此既不能为未声明的能力建立绑定，也不能把能力绑定到非其所有者的应用上。
func ValidateBinding(caller, provider plugin.PluginRecord, capability string) error {
	if !contracts.IsExtensionCapabilityID(capability) {
		return NewError(CodeInvalidRequest, "%q is not a custom capability id", capability)
	}
	if caller.ID == provider.ID {
		return NewError(CodeInvalidRequest, "an application cannot bind a capability to itself")
	}
	for _, rec := range []plugin.PluginRecord{caller, provider} {
		if rec.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion {
			return NewError(CodeInvalidRequest, "application %q does not use the application manifest", rec.ID)
		}
	}
	if !slices.Contains(caller.Manifest.Requires, capability) {
		return NewError(CodeCapabilityNotRequired, "application %q does not declare %q in requires", caller.ID, capability)
	}
	if !slices.Contains(provider.Manifest.Provides, capability) || !contracts.HasCapabilityNamespace(capability, provider.ID) {
		return NewError(CodeCapabilityUnavailable, "application %q does not provide %q", provider.ID, capability)
	}
	return nil
}
