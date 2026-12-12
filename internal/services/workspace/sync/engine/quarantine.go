package engine

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 本文件：条目级错误的隔离（M5 C.5「条目级错误不拖累整次运行」）。
//
// 无法解析 / 超限 / 单条写失败的远端条目，不再使整次运行 partial（那会让链路永远停在 initial_sync、本地编辑被
// 0262 拒绝）；而是在映射表里为它登记一条**隔离记录**：
//
//	item_state='readonly_item'、lock_reason=<稳定码>、last_error_code=<稳定码>、resource_id=<负的合成 id>、remote_etag=<观测到的 ETag>
//
// 没有迁移（号段已用完）：复用 readonly_item（「被锁」语义）与既有列。隔离记录**没有本地行**，resource_id 取由 key 稳定派生的
// 负数（与真实本地 id 永不相交，且保证 (source_id, resource_id) 唯一索引不冲突）。其行为：
//   - ETag 未变（且非弱）→ 下一轮不再取正文；ETag 变化 → 重新评估（成功则隔离记录被正常映射取代，仍失败则刷新记录）；
//   - 远端条目消失 → 隔离记录被清除，不计入批量删除熔断；
//   - 出现在成员「需处理」问题列表（kind=failed，id 前缀 q，原因码 = lock_reason）；可「重试」（清记录，下轮重新取回）或「忽略」。

// quarantineID 返回隔离记录的合成 resource_id：永远为负，按 key 稳定。
func quarantineID(key string) int64 {
	sum := sha256.Sum256([]byte("urmail.sync.quarantine.v1\x00" + key))
	return -int64(binary.BigEndian.Uint64(sum[:8])>>2) - 1
}

// quarantined 报告映射是否为隔离记录（没有本地行）。
func (it *Item) quarantined() bool { return it.ResourceID < 0 }

// dismissedMark 写在隔离记录的 base_model_digest 里：成员「忽略」后不再出现在问题列表；条目重新评估时被覆盖。
const dismissedMark = "dismissed"

// quarantine 记录一条条目级错误并立即返回：不使运行 partial，不拖住 initial_sync。
//   - 无映射 → 建一条隔离记录；
//   - 已是隔离记录 → 刷新 ETag / 码；
//   - 已有映射且有本地行 → 只在映射上记错误码（不动内容基线与本地行）。
//
// 首次出现的 APPLY_FAILED 会让下一轮做一次全量对账重试（pullResult.retryFull）；再次失败不再重试，条目保持隔离。
func (r *runCtx) quarantine(ctx context.Context, o obs, code string, res *pullResult) error {
	l := r.l
	r.counts["item_errors"]++
	first := false
	err := r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
		it, _, err := getItemByKey(ctx, tx, l.ID, o.Key, true)
		if err != nil {
			return err
		}
		now := r.e.now()
		switch {
		case it == nil:
			first = true
			return insertItem(ctx, tx, l, &Item{Key: o.Key, ResourceID: quarantineID(o.Key), State: ItemReadonly, Origin: "remote",
				RemoteETag: o.ETag, LastErrorCode: code, LockReason: code, LastSyncedAt: &now, SchedClass: "personal"})
		case it.quarantined():
			if it.LastErrorCode == code && it.RemoteETag == o.ETag && it.BaseModelDigest != dismissedMark {
				return nil
			}
			first = it.LastErrorCode != code
			it.LastErrorCode, it.LockReason, it.RemoteETag, it.BaseModelDigest, it.LastSyncedAt = code, code, o.ETag, "", &now
			return updateItem(ctx, tx, it)
		case it.State == ItemSuppressed || it.State == ItemBlocked:
			return nil
		default:
			if it.LastErrorCode == code {
				return nil
			}
			first = true
			it.LastErrorCode = code
			return updateItem(ctx, tx, it)
		}
	})
	if err != nil {
		return err
	}
	if !first {
		return nil
	}
	r.counts["quarantined"]++
	r.log("item quarantined", "code", code)
	r.e.audit.Record(ctx, AuditEvent{TenantID: l.TenantID, MailboxID: l.MailboxID, Action: "sync.item.quarantined", TargetType: "sync_link",
		TargetID: itoa(l.ID), Detail: map[string]any{"code": code}})
	if code == itemCodeApplyFailed {
		res.retryFull = true
	}
	return nil
}

// quarantineIssueAction 处理隔离记录的问题（id 前缀 q）：retry = 清除记录并让链路尽快再取回该条目；dismiss / discard = 忽略。
func (e *Engine) quarantineIssueAction(ctx context.Context, owner synctypes.Owner, id int64, action string) error {
	switch action {
	case "retry":
		return e.pgxTx(ctx, owner, func(tx pgx.Tx) error {
			var sourceID int64
			err := tx.QueryRow(ctx, `DELETE FROM workspace.dav_source_items WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3
				AND resource_id < 0 AND item_state='readonly_item' RETURNING source_id`, id, owner.TenantID, owner.MailboxID).Scan(&sourceID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE workspace.dav_sources SET next_sync_at=now(),
				stats = stats || '{"force_full": true}'::jsonb WHERE id=$1`, sourceID)
			return err
		})
	case "discard", "dismiss":
		tag, err := e.pool.Exec(ctx, `UPDATE workspace.dav_source_items SET base_model_digest=$4 WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3
			AND resource_id < 0 AND item_state='readonly_item'`, id, owner.TenantID, owner.MailboxID, dismissedMark)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	}
	return ErrInvalidState
}
