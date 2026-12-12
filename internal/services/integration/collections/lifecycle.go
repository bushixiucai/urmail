package collections

import (
	"context"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

const (
	purgeBatch = 1000
	// RequestLedgerRetention 是幂等账本的保留期：超过后同一 request_id 不再被识别为重复。
	RequestLedgerRetention = 7 * 24 * time.Hour
)

// PurgeExpired 物理清除超过保留期（collection_defs.soft_delete_days）的软删除记录，
// 并清理过期的幂等账本。由调度器周期调用；幂等，可重复执行。返回清除的记录数。
func (s *Service) PurgeExpired(ctx context.Context) (int64, error) {
	now := s.now().UTC()
	var total int64
	for {
		tx, err := s.platformTx(ctx)
		if err != nil {
			return total, err
		}
		tag, err := tx.Exec(ctx, `
			WITH doomed AS (
			    SELECT r.tenant_id, r.app_id, r.collection, r.id
			      FROM integration.collection_records r
			      JOIN integration.collection_defs d ON (d.tenant_id, d.app_id, d.name) = (r.tenant_id, r.app_id, r.collection)
			     WHERE r.deleted_at IS NOT NULL
			       AND r.deleted_at < $1::timestamptz - make_interval(days => d.soft_delete_days)
			     ORDER BY r.deleted_at
			     LIMIT $2
			)
			DELETE FROM integration.collection_records r USING doomed x
			 WHERE (r.tenant_id, r.app_id, r.collection, r.id) = (x.tenant_id, x.app_id, x.collection, x.id)`, now, purgeBatch)
		if err != nil {
			rollback(ctx, tx)
			return total, mapError(err)
		}
		if err = tx.Commit(ctx); err != nil {
			return total, mapError(err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < purgeBatch {
			break
		}
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return total, err
	}
	defer rollback(ctx, tx)
	if _, err = tx.Exec(ctx, `DELETE FROM integration.collection_requests WHERE created_at < $1::timestamptz`, now.Add(-RequestLedgerRetention)); err != nil {
		return total, mapError(err)
	}
	return total, mapError(tx.Commit(ctx))
}

// PurgeAuthorization 是显式清除所需的授权证明。HTTP 层必须在验证超级管理员身份与 Step-Up 令牌之后
// 才能构造它；服务层再次强制两项都为真，避免「忘了校验」的调用路径。
type PurgeAuthorization struct {
	ActorUserID    int64
	SuperAdmin     bool
	StepUpVerified bool
}

// PurgeResult 是清除结果（仅计数，不含内容）。
type PurgeResult struct {
	Collections int64 `json:"collections"`
	Records     int64 `json:"records"`
}

// PurgeApp 物理删除一个应用的全部集合定义与数据（EX-22）。
//
// 卸载 / 停用应用不会触发它：那两条路径只保留数据。该函数是唯一的「删数据」入口，
// 要求超级管理员 + Step-Up，调用方负责写审计（只记应用 ID 与计数，不记内容）。
func (s *Service) PurgeApp(ctx context.Context, auth PurgeAuthorization, tenantID int64, appID string) (*PurgeResult, error) {
	if !auth.SuperAdmin || !auth.StepUpVerified || auth.ActorUserID <= 0 {
		return nil, dc.NewError(dc.CodeForbidden, "purging collection data requires a super administrator with step-up verification")
	}
	if tenantID <= 0 || appID == "" {
		return nil, dc.NewError(dc.CodeInvalidRequest, "tenant and app are required")
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)
	res := &PurgeResult{}
	tag, err := tx.Exec(ctx, `DELETE FROM integration.collection_records WHERE tenant_id = $1 AND app_id = $2`, tenantID, appID)
	if err != nil {
		return nil, mapError(err)
	}
	res.Records = tag.RowsAffected()
	if _, err = tx.Exec(ctx, `DELETE FROM integration.collection_requests WHERE tenant_id = $1 AND app_id = $2`, tenantID, appID); err != nil {
		return nil, mapError(err)
	}
	tag, err = tx.Exec(ctx, `DELETE FROM integration.collection_defs WHERE tenant_id = $1 AND app_id = $2`, tenantID, appID)
	if err != nil {
		return nil, mapError(err)
	}
	res.Collections = tag.RowsAffected()
	if err = tx.Commit(ctx); err != nil {
		return nil, mapError(err)
	}
	return res, nil
}
