package trash

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
)

// 设备协议的 sync floor 判定（设计 §14.3）：清理（§4.7）会删除被清理资源的全部 mailbox_changes 行并提升
// mailbox_sync_floors；CalDAV / CardDAV / EAS 在解析设备游标时调用 CursorBelowFloor，游标过旧（落后于 floor）
// 即视为失效，设备按协议全量重同步，而不是悄悄丢失被清理资源的删除通知。

// ResourceType 取值与 mailbox_sync_floors.resource_type 的 CHECK 一致。
const (
	ResourceEvent       = "event"
	ResourceContact     = "contact"
	ResourceCalendar    = "calendar"
	ResourceAddressbook = "addressbook"
)

// ExtendedFreshBatch 是「设备从 0 开始全量同步且邮箱已有 floor」时 CalDAV / CardDAV 一次读取的 change 行数上限。
// 全量同步按 id 升序分页，若第一页的末尾 id 仍低于 floor，设备持有的续页游标会被判定失效，造成无限重同步；
// 因此在这种情形下一次读到 floor 之上（见 MintToken），超过该上限时才会退回普通分页。
const ExtendedFreshBatch = 20000

// FloorSource 读取邮箱的设备游标下限。
type FloorSource interface {
	// Floor 返回邮箱某类资源的 floor_change_id（无记录为 0）。
	Floor(ctx context.Context, owner Owner, resourceType string) (int64, error)
	// HasChanges 报告 (after, upTo] 内是否还存在该类资源的 change 行。
	HasChanges(ctx context.Context, owner Owner, resourceType string, after, upTo int64) (bool, error)
}

var floorSource atomic.Pointer[FloorSource]

// UseFloorSource 设置进程级的 floor 读取实现（urmaild 启动时设置；nil 关闭判定，供内存协议存储的测试使用），
// 返回恢复上一个实现的函数。
func UseFloorSource(src FloorSource) (restore func()) {
	var next *FloorSource
	if src != nil {
		next = &src
	}
	prev := floorSource.Swap(next)
	return func() { floorSource.Store(prev) }
}

func currentFloors() FloorSource {
	if p := floorSource.Load(); p != nil {
		return *p
	}
	return nil
}

// CursorBelowFloor 报告设备游标是否已落后于 floor（应视为失效）。
// 游标 0 表示「尚未持有任何变更位置」（全新或正在分页的全量同步），永远有效：它不可能丢失任何删除通知。
func CursorBelowFloor(ctx context.Context, owner Owner, resourceType string, changeID int64) (bool, error) {
	src := currentFloors()
	if src == nil || changeID <= 0 {
		return false, nil
	}
	floor, err := src.Floor(ctx, owner, resourceType)
	if err != nil {
		return false, err
	}
	return changeID < floor, nil
}

// CursorStale 报告游标相对任一资源类型的 floor 是否已过期（CalDAV 同时看 event+calendar，CardDAV 看 contact+addressbook）。
func CursorStale(ctx context.Context, owner Owner, changeID int64, resourceTypes ...string) (bool, error) {
	for _, rt := range resourceTypes {
		below, err := CursorBelowFloor(ctx, owner, rt, changeID)
		if err != nil || below {
			return below, err
		}
	}
	return false, nil
}

// FloorOf 返回当前 floor（未启用判定时为 0）。
func FloorOf(ctx context.Context, owner Owner, resourceType string) (int64, error) {
	src := currentFloors()
	if src == nil {
		return 0, nil
	}
	return src.Floor(ctx, owner, resourceType)
}

// MintToken 返回应当发给设备的游标：若 token 低于这些资源类型的最高 floor，且 (token, floor] 内已没有这些类型的 change 行
// （只剩被清理的空洞），把它推进到 floor，否则设备下一次请求会被自己刚拿到的游标判为失效。无损：空洞里没有任何变更。
func MintToken(ctx context.Context, owner Owner, token int64, resourceTypes ...string) (int64, error) {
	src := currentFloors()
	if src == nil {
		return token, nil
	}
	var floor int64
	for _, rt := range resourceTypes {
		f, err := src.Floor(ctx, owner, rt)
		if err != nil {
			return token, err
		}
		floor = max(floor, f)
	}
	if token >= floor {
		return token, nil
	}
	for _, rt := range resourceTypes {
		has, err := src.HasChanges(ctx, owner, rt, token, floor)
		if err != nil || has {
			return token, err
		}
	}
	return floor, nil
}

// PoolFloors 是基于数据库池的 FloorSource（生产实现；每次查询一个只读 MailboxTx）。
type PoolFloors struct{ Pool *db.Pool }

// NewPoolFloors 构造生产用的 FloorSource。
func NewPoolFloors(pool *db.Pool) *PoolFloors { return &PoolFloors{Pool: pool} }

// Floor 实现 FloorSource。
func (p *PoolFloors) Floor(ctx context.Context, owner Owner, resourceType string) (int64, error) {
	tx, err := p.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return QueryFloor(ctx, tx, owner, resourceType)
}

// HasChanges 实现 FloorSource。
func (p *PoolFloors) HasChanges(ctx context.Context, owner Owner, resourceType string, after, upTo int64) (bool, error) {
	tx, err := p.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return QueryHasChanges(ctx, tx, owner, resourceType, after, upTo)
}

// QueryFloor 在已有事务里读取 floor；测试与单事务夹具复用。
func QueryFloor(ctx context.Context, q pgx.Tx, owner Owner, resourceType string) (int64, error) {
	var floor int64
	err := q.QueryRow(ctx, `SELECT floor_change_id FROM mailbox_sync_floors WHERE tenant_id = $1 AND mailbox_id = $2 AND resource_type = $3`,
		owner.TenantID, owner.MailboxID, resourceType).Scan(&floor)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return floor, err
}

// QueryHasChanges 在已有事务里检查 (after, upTo] 内是否有 change 行。
func QueryHasChanges(ctx context.Context, q pgx.Tx, owner Owner, resourceType string, after, upTo int64) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailbox_changes WHERE tenant_id = $1 AND mailbox_id = $2
		AND resource_type = $3 AND id > $4 AND id <= $5)`, owner.TenantID, owner.MailboxID, resourceType, after, upTo).Scan(&has)
	return has, err
}

// TxFloors 是绑定到一个已有事务的 FloorSource（单事务测试夹具使用）。
type TxFloors struct{ Tx pgx.Tx }

// Floor 实现 FloorSource。
func (t TxFloors) Floor(ctx context.Context, owner Owner, resourceType string) (int64, error) {
	return QueryFloor(ctx, t.Tx, owner, resourceType)
}

// HasChanges 实现 FloorSource。
func (t TxFloors) HasChanges(ctx context.Context, owner Owner, resourceType string, after, upTo int64) (bool, error) {
	return QueryHasChanges(ctx, t.Tx, owner, resourceType, after, upTo)
}
