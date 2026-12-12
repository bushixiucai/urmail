package collections

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// 控制台管理面（M1-E）：集合清单（含用量 / 配额）与单集合的显式清除。
//
// 这里的方法都使用平台事务（BYPASSRLS），只返回计数、状态与配额，**绝不**返回任何记录内容；
// 授权（超管 + Step-Up + 二次确认）与审计由 HTTP 层负责，破坏性方法在服务层再次强制授权证明。

// 集合状态（控制台展示）。
const (
	StatusActive   = "active"
	StatusReadOnly = "readonly"
	StatusRetired  = "retired"
)

// AdminCollection 是控制台集合清单的一行。
type AdminCollection struct {
	Name           string          `json:"name"`
	Status         string          `json:"status"`
	ReadOnlyReason string          `json:"read_only_reason,omitempty"`
	SchemaVersion  int             `json:"schema_version"`
	AppVersion     string          `json:"app_version,omitempty"`
	Visibility     []dc.Visibility `json:"visibility"`
	SoftDeleteDays int             `json:"soft_delete_days"`
	PendingFields  []string        `json:"pending_fields"`
	// RecordCount 只计未软删除的记录；ByteCount 计全部未清除记录（含保留期内的软删除记录）。
	RecordCount int64 `json:"record_count"`
	ByteCount   int64 `json:"byte_count"`
	// MaxRecords / MaxBytes 是生效配额；Declared* 是清单声明值；QuotaOverridden 表示管理员覆盖过。
	MaxRecords         int64     `json:"max_records"`
	MaxBytes           int64     `json:"max_bytes"`
	DeclaredMaxRecords int64     `json:"declared_max_records"`
	DeclaredMaxBytes   int64     `json:"declared_max_bytes"`
	QuotaOverridden    bool      `json:"quota_overridden"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func adminStatus(readOnly, retired bool) string {
	switch {
	case retired:
		return StatusRetired
	case readOnly:
		return StatusReadOnly
	default:
		return StatusActive
	}
}

// ListAdmin 列出某应用的全部集合（含已退役 / 只读）及用量与配额。应用已卸载但数据仍保留时同样可列出，
// 以便管理员显式清除。
func (s *Service) ListAdmin(ctx context.Context, tenantID int64, appID string) ([]AdminCollection, error) {
	if tenantID <= 0 || appID == "" {
		return nil, dc.NewError(dc.CodeInvalidRequest, "tenant and app are required")
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	rows, err := tx.Query(ctx, `
		SELECT d.name, d.read_only, d.read_only_reason, d.retired, d.schema_version, d.app_version,
		       d.visibility_modes, d.soft_delete_days, d.pending_fields, d.updated_at,
		       u.record_count, u.byte_count, u.max_records, u.max_bytes,
		       u.declared_max_records, u.declared_max_bytes, u.quota_overridden
		  FROM integration.collection_defs d
		  JOIN integration.collection_usage u ON (u.tenant_id, u.app_id, u.collection) = (d.tenant_id, d.app_id, d.name)
		 WHERE d.tenant_id = $1 AND d.app_id = $2
		 ORDER BY d.name`, tenantID, appID)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	out := []AdminCollection{}
	for rows.Next() {
		var (
			c                 AdminCollection
			readOnly, retired bool
			modes             []string
		)
		if err = rows.Scan(&c.Name, &readOnly, &c.ReadOnlyReason, &retired, &c.SchemaVersion, &c.AppVersion,
			&modes, &c.SoftDeleteDays, &c.PendingFields, &c.UpdatedAt,
			&c.RecordCount, &c.ByteCount, &c.MaxRecords, &c.MaxBytes,
			&c.DeclaredMaxRecords, &c.DeclaredMaxBytes, &c.QuotaOverridden); err != nil {
			return nil, mapError(err)
		}
		c.Status = adminStatus(readOnly, retired)
		c.Visibility = make([]dc.Visibility, len(modes))
		for i, m := range modes {
			c.Visibility[i] = dc.Visibility(m)
		}
		if c.PendingFields == nil {
			c.PendingFields = []string{}
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, mapError(err)
	}
	return out, nil
}

// PurgeCollection 物理删除应用的一个集合（定义、用量、全部记录与幂等账本）。授权要求同 PurgeApp。
// 返回的计数里 Collections 恒为 1；集合不存在返回 COLLECTION_NOT_FOUND。
func (s *Service) PurgeCollection(ctx context.Context, auth PurgeAuthorization, tenantID int64, appID, name string) (*PurgeResult, error) {
	if !auth.SuperAdmin || !auth.StepUpVerified || auth.ActorUserID <= 0 {
		return nil, dc.NewError(dc.CodeForbidden, "purging collection data requires a super administrator with step-up verification")
	}
	if tenantID <= 0 || appID == "" || name == "" {
		return nil, dc.NewError(dc.CodeInvalidRequest, "tenant, app and collection are required")
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	res := &PurgeResult{}
	// 先确认集合存在并锁住定义行，使并发的 reconcile / 清除串行化。
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT true FROM integration.collection_defs WHERE tenant_id = $1 AND app_id = $2 AND name = $3 FOR UPDATE`,
		tenantID, appID, name).Scan(&exists); err != nil {
		return nil, notFoundOr(err, name)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM integration.collection_records WHERE tenant_id = $1 AND app_id = $2 AND collection = $3`, tenantID, appID, name)
	if err != nil {
		return nil, mapError(err)
	}
	res.Records = tag.RowsAffected()
	if _, err = tx.Exec(ctx, `DELETE FROM integration.collection_requests WHERE tenant_id = $1 AND app_id = $2 AND collection = $3`, tenantID, appID, name); err != nil {
		return nil, mapError(err)
	}
	tag, err = tx.Exec(ctx, `DELETE FROM integration.collection_defs WHERE tenant_id = $1 AND app_id = $2 AND name = $3`, tenantID, appID, name)
	if err != nil {
		return nil, mapError(err)
	}
	res.Collections = tag.RowsAffected()
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	return res, nil
}

func notFoundOr(err error, name string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dc.NewError(dc.CodeCollectionNotFound, "collection %q is not declared by this app", name)
	}
	return mapError(err)
}
