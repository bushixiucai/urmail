package sched

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
)

// UndoInfo 是删除落地后返回给成员的「撤销入口」：outbox_id 交给 POST /workspace/sync/outbox/{id}/undo，
// undo_until 是撤销窗口终点（保留中的批量删除没有窗口终点，此时为 nil，仍可撤销）。
type UndoInfo struct {
	OutboxID  int64      `json:"outbox_id"`
	UndoUntil *time.Time `json:"undo_until,omitempty"`
}

// ErrNoUndo 表示该条目当前没有可用的删除撤销窗口。
var ErrNoUndo = errors.New("no undo available")

// DeleteUndo 返回某日历事件刚产生的「删除」出站项的撤销入口；没有（未被可写链路覆盖 / 窗口已过 / 已推送）返回 ErrNoUndo。
// 只读：不开启事务写入；查询带租户 + 邮箱谓词。
func (s *Service) DeleteUndo(ctx context.Context, tenantID, mailboxID, eventID int64) (*UndoInfo, error) {
	if s == nil {
		return nil, ErrNoUndo
	}
	return LookupDeleteUndo(ctx, s.Pool, "calendar", tenantID, mailboxID, eventID)
}

// LookupDeleteUndo 是 DeleteUndo 的通用形态（kind = calendar | contacts；pool 必须是平台池）。
func LookupDeleteUndo(ctx context.Context, pool *db.Pool, kind string, tenantID, mailboxID, localID int64) (*UndoInfo, error) {
	if pool == nil || pool.Pool == nil {
		return nil, ErrNoUndo
	}
	var info UndoInfo
	var notBefore time.Time
	var status string
	err := pool.Pool.QueryRow(ctx, `SELECT id, not_before, status FROM workspace.sync_outbox
		WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $4 AND local_id = $3 AND op_hint = 'delete' AND status IN ('pending', 'held')
		ORDER BY id DESC LIMIT 1`, tenantID, mailboxID, localID, kind).Scan(&info.OutboxID, &notBefore, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoUndo
	}
	if err != nil {
		return nil, err
	}
	if notBefore.After(time.Now()) {
		nb := notBefore.UTC()
		info.UndoUntil = &nb
	} else if status != "held" {
		return nil, ErrNoUndo
	}
	return &info, nil
}
