package pluginapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 应用服务主体授权范围的取值。
const (
	RangeAll         = "all"
	RangeDomains     = "domains"
	RangeDepartments = "departments"
	RangeGroups      = "groups"
)

// Grant 是管理员为应用服务主体批准的范围与组织级 scope 集合（integration.app_service_grants）。
type Grant struct {
	ID            int64
	TenantID      int64
	AppID         string
	RangeKind     string
	DomainIDs     []int64
	DepartmentIDs []int64
	GroupIDs      []int64
	// AllowedScopes 是允许使用的组织级 scope（app:workspace.*）。
	AllowedScopes    []string
	ApprovedByUserID int64
	ApprovedAt       time.Time
	RevokedAt        *time.Time
}

// Contains 判定邮箱（以其域名 / 部门 / 群组成员关系表示）是否落在批准范围内。
// 未知的 range_kind 一律不在范围内（fail-closed）。
func (g *Grant) Contains(domainID int64, depts, groups []int64) bool {
	if g == nil || g.RevokedAt != nil {
		return false
	}
	switch g.RangeKind {
	case RangeAll:
		return true
	case RangeDomains:
		return domainID > 0 && slices.Contains(g.DomainIDs, domainID)
	case RangeDepartments:
		for _, d := range depts {
			if slices.Contains(g.DepartmentIDs, d) {
				return true
			}
		}
	case RangeGroups:
		for _, id := range groups {
			if slices.Contains(g.GroupIDs, id) {
				return true
			}
		}
	}
	return false
}

// Validate 检查授权在写入前的一致性：范围与 ID 对应、scope 必须是已登记的组织级 scope。
func (g Grant) Validate() error {
	if g.TenantID <= 0 || strings.TrimSpace(g.AppID) == "" {
		return errors.New("pluginapi: grant requires tenant and app")
	}
	switch g.RangeKind {
	case RangeAll:
		if len(g.DomainIDs)+len(g.DepartmentIDs)+len(g.GroupIDs) != 0 {
			return errors.New("pluginapi: range all must not list ids")
		}
	case RangeDomains:
		if len(g.DomainIDs) == 0 || len(g.DepartmentIDs)+len(g.GroupIDs) != 0 {
			return errors.New("pluginapi: range domains requires only domain_ids")
		}
	case RangeDepartments:
		if len(g.DepartmentIDs) == 0 || len(g.DomainIDs)+len(g.GroupIDs) != 0 {
			return errors.New("pluginapi: range departments requires only department_ids")
		}
	case RangeGroups:
		if len(g.GroupIDs) == 0 || len(g.DomainIDs)+len(g.DepartmentIDs) != 0 {
			return errors.New("pluginapi: range groups requires only group_ids")
		}
	default:
		return fmt.Errorf("pluginapi: unknown range_kind %q", g.RangeKind)
	}
	if len(g.AllowedScopes) == 0 {
		return errors.New("pluginapi: grant requires at least one organization scope")
	}
	for _, s := range g.AllowedScopes {
		if !plugin.IsOrgScope(s) {
			return fmt.Errorf("pluginapi: %q is not an organization scope", s)
		}
	}
	return nil
}

// GrantStore 读写应用服务主体授权。
type GrantStore interface {
	// ActiveGrant 返回当前未撤销的授权；没有时返回 (nil, nil)。
	ActiveGrant(ctx context.Context, tenantID int64, appID string) (*Grant, error)
	// UpsertGrant 以新授权替换该应用现有的有效授权（同一应用同一时刻只有一条）。
	UpsertGrant(ctx context.Context, g Grant) (Grant, error)
	// RevokeGrant 撤销该应用的有效授权，立即对后续访问生效。
	RevokeGrant(ctx context.Context, tenantID int64, appID string) error
}

// PGGrantStore 是基于 PostgreSQL 的 GrantStore。每次访问都经 TenantTx（SET LOCAL）。
type PGGrantStore struct{ Pool *db.Pool }

// NewPGGrantStore 构造授权存储。
func NewPGGrantStore(pool *pgxpool.Pool) *PGGrantStore {
	return &PGGrantStore{Pool: &db.Pool{Pool: pool}}
}

var _ GrantStore = (*PGGrantStore)(nil)

const grantColumns = `id, tenant_id, plugin_id, range_kind, domain_ids, department_ids, group_ids,
    allowed_scopes, approved_by_user_id, approved_at, revoked_at`

func scanGrant(row pgx.Row) (*Grant, error) {
	var g Grant
	if err := row.Scan(&g.ID, &g.TenantID, &g.AppID, &g.RangeKind, &g.DomainIDs, &g.DepartmentIDs,
		&g.GroupIDs, &g.AllowedScopes, &g.ApprovedByUserID, &g.ApprovedAt, &g.RevokedAt); err != nil {
		return nil, err
	}
	return &g, nil
}

// ActiveGrant implements GrantStore.
func (s *PGGrantStore) ActiveGrant(ctx context.Context, tenantID int64, appID string) (*Grant, error) {
	tx, err := s.Pool.TenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	g, err := scanGrant(tx.QueryRow(ctx, `SELECT `+grantColumns+` FROM integration.app_service_grants
        WHERE tenant_id=$1 AND plugin_id=$2 AND revoked_at IS NULL`, tenantID, appID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil grant means "none approved"
	}
	return g, err
}

// UpsertGrant implements GrantStore.
func (s *PGGrantStore) UpsertGrant(ctx context.Context, g Grant) (Grant, error) {
	if err := g.Validate(); err != nil {
		return Grant{}, err
	}
	scopes := slices.Clone(g.AllowedScopes)
	slices.Sort(scopes)
	scopes = slices.Compact(scopes)
	tx, err := s.Pool.TenantTx(ctx, g.TenantID)
	if err != nil {
		return Grant{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE integration.app_service_grants SET revoked_at=now(), updated_at=now()
        WHERE tenant_id=$1 AND plugin_id=$2 AND revoked_at IS NULL`, g.TenantID, g.AppID); err != nil {
		return Grant{}, err
	}
	out, err := scanGrant(tx.QueryRow(ctx, `INSERT INTO integration.app_service_grants
        (tenant_id, plugin_id, range_kind, domain_ids, department_ids, group_ids, allowed_scopes, approved_by_user_id)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+grantColumns,
		g.TenantID, g.AppID, g.RangeKind, nonNil(g.DomainIDs), nonNil(g.DepartmentIDs), nonNil(g.GroupIDs), scopes, g.ApprovedByUserID))
	if err != nil {
		return Grant{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Grant{}, err
	}
	return *out, nil
}

// RevokeGrant implements GrantStore.
func (s *PGGrantStore) RevokeGrant(ctx context.Context, tenantID int64, appID string) error {
	tx, err := s.Pool.TenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE integration.app_service_grants SET revoked_at=now(), updated_at=now()
        WHERE tenant_id=$1 AND plugin_id=$2 AND revoked_at IS NULL`, tenantID, appID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
