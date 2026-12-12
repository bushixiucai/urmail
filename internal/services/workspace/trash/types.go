// Package trash 实现 M5（2.7.0）的统一回收站（设计 §9.3）、清理器（§4.7）、设备游标下限 sync floor（§14.3）
// 与存量墓碑清理器 TrashBackfill（§9.3.1）。
//
// 软删除的 purge_after / trashed_by 由迁移 0264 的 BEFORE 触发器统一赋值，因此 Web、CalDAV、CardDAV、EAS、
// 插件 API、同步引擎应用远端删除与批量操作任何一条路径都进入同一个 30 天回收站；本包只负责「看」「恢复」
// 「永久删除」「到期清理」「游标失效」与「存量墓碑」。
//
// 隐私红线：日志、审计与指标只含标识与数量，绝不含日程 / 联系人内容。
package trash

import (
	"errors"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Owner 标识一个邮箱（与引擎冻结类型一致）。
type Owner = synctypes.Owner

// Kind 是回收站条目类型。
type Kind string

// 回收站条目类型。
const (
	KindEvent   Kind = "event"
	KindContact Kind = "contact"
)

// ParseKind 解析 API 里的 kind 参数；未知值返回 ErrInvalid。
func ParseKind(raw string) (Kind, error) {
	switch Kind(raw) {
	case KindEvent, KindContact:
		return Kind(raw), nil
	default:
		return "", ErrInvalid
	}
}

// 回收站的稳定错误（处理器映射到冻结的 API 错误码）。
var (
	// ErrInvalid 参数不合法。
	ErrInvalid = errors.New("trash: invalid argument")
	// ErrNotFound 条目不存在、不属于该邮箱、不在回收站，或属于不可见的存量墓碑。
	ErrNotFound = errors.New("trash: item not found")
	// ErrExpired 条目已过保留期，不可再恢复（410 TRASH_EXPIRED）。
	ErrExpired = errors.New("trash: item expired")
	// ErrRestoreConflict 同 UID 的存活事件已存在（409 TRASH_RESTORE_CONFLICT）。
	ErrRestoreConflict = errors.New("trash: restore conflicts with a live item")
	// ErrSourceReadOnly 目标集合是只读 / 已暂停的外部来源镜像，数据库守卫拒绝恢复（42501 dav_sources_readonly）。
	ErrSourceReadOnly = errors.New("trash: target collection is read-only")
	// ErrConfirmRequired 恢复一个会触发参会人通知的事件需要确认令牌（42501 sync_confirm_required）。
	ErrConfirmRequired = errors.New("trash: scheduling confirmation required")
	// ErrItemLocked 条目被调度守卫锁定（42501 sync_item_locked）。
	ErrItemLocked = errors.New("trash: item locked")
	// ErrSchedulingLocked 链路调度被锁定（42501 sync_scheduling_locked）。
	ErrSchedulingLocked = errors.New("trash: scheduling locked")
	// ErrBacklogFull 出站积压已满（54000）。
	ErrBacklogFull = errors.New("trash: outbound backlog full")
)

// RetentionDays 是回收站保留天数（与迁移 0264 触发器一致）。
const RetentionDays = 30

// Item 是回收站里的一条可见条目。
type Item struct {
	ID             int64     `json:"id"`
	Kind           Kind      `json:"kind"`
	Title          string    `json:"title"`
	CollectionName string    `json:"collection_name"`
	SourceName     string    `json:"source_name,omitempty"`
	DeletedAt      time.Time `json:"deleted_at"`
	PurgeAfter     time.Time `json:"purge_after"`
	DaysLeft       int       `json:"days_left"`
	TrashedBy      string    `json:"trashed_by"`
}

// ListPage 是一页回收站条目。
type ListPage struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// RestoreResult 是恢复结果。
type RestoreResult struct {
	ID                 int64 `json:"id"`
	Restored           bool  `json:"restored"`
	RecreatedUpstream  bool  `json:"recreated_upstream"`
	CopiedToDefault    bool  `json:"copied_to_default,omitempty"`
	RelocatedToDefault bool  `json:"relocated_to_default,omitempty"`
}

// 默认集合名（与 CalDAV / davsource 的默认集合一致）。
const (
	defaultCalendarName    = "Calendar"
	defaultAddressbookName = "Contacts"
)
