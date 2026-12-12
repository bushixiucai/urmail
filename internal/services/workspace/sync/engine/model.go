package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// MaxItemBytes 是单条目大小上限（SY-24：256 KiB）。
const MaxItemBytes = 262144

// LocalUID 返回远端 UID 在本地的改写形式：dav-<sha256(sourceID/uid)>@urmail。
// 与既有只读镜像（davsource.writeItem）保持一致：公共 CalDAV 集合聚合所有日历，改写使不同来源里相同 UID 不冲突。
func LocalUID(sourceID int64, remoteUID string) string {
	return fmt.Sprintf("dav-%x@urmail", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", sourceID, remoteUID))))
}

// RawDigest 返回原文的 sha256（十六进制）：映射里的 content_digest，与既有只读镜像同口径。
func RawDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// eventView 是参与摘要的「本地可保真」字段子集。UID / Organizer / Sequence 不入摘要：
// UID 在本地被改写，Organizer 与 Sequence 不由拉取路径写入本地列（既有镜像行为），入摘要会造成永久「不相等」。
type eventView struct {
	Summary     string         `json:"summary"`
	Description string         `json:"description"`
	Location    string         `json:"location"`
	StartsAt    int64          `json:"starts_at"`
	EndsAt      int64          `json:"ends_at"`
	AllDay      bool           `json:"all_day"`
	Timezone    string         `json:"timezone"`
	RRule       string         `json:"rrule"`
	Status      string         `json:"status"`
	Attendees   []string       `json:"attendees"`
	PartStat    [][2]string    `json:"partstat"`
	Overrides   []overrideView `json:"overrides"`
	Reminders   []int          `json:"reminders"`
}

type overrideView struct {
	RecurrenceID int64  `json:"rid"`
	Summary      string `json:"s"`
	Description  string `json:"d"`
	Location     string `json:"l"`
	StartsAt     int64  `json:"st"`
	EndsAt       int64  `json:"en"`
	AllDay       bool   `json:"ad"`
	Status       string `json:"x"`
	PartStat     string `json:"p"`
}

// DigestEvent 返回事件规范化模型的摘要（用于等价判定 / 回环抑制 / 基线）。
func DigestEvent(e collab.Event) string {
	if n, err := collab.NormalizeEvent(e); err == nil {
		e = n
	}
	v := eventView{
		Summary: e.Summary, Description: e.Description, Location: e.Location,
		StartsAt: e.StartsAt.UTC().UnixMicro(), EndsAt: e.EndsAt.UTC().UnixMicro(), AllDay: e.AllDay,
		Timezone: e.Timezone, RRule: e.RRule, Status: e.Status,
		Attendees: lowerSorted(e.Attendees), Reminders: sortedInts(e.ReminderMinutes),
	}
	for _, a := range v.Attendees {
		if st := e.AttendeeStatus[a]; st != "" && st != "needs-action" {
			v.PartStat = append(v.PartStat, [2]string{a, st})
		}
	}
	for _, o := range e.Overrides {
		v.Overrides = append(v.Overrides, overrideView{
			RecurrenceID: o.RecurrenceID.UTC().UnixMicro(), Summary: o.Summary, Description: o.Description, Location: o.Location,
			StartsAt: o.StartsAt.UTC().UnixMicro(), EndsAt: o.EndsAt.UTC().UnixMicro(), AllDay: o.AllDay, Status: o.Status, PartStat: o.PartStat,
		})
	}
	sort.Slice(v.Overrides, func(i, j int) bool { return v.Overrides[i].RecurrenceID < v.Overrides[j].RecurrenceID })
	return hashJSON(v)
}

// DigestContact 返回联系人规范化模型的摘要。
func DigestContact(c collab.Contact) string {
	if n, err := collab.NormalizeContact(c); err == nil {
		c = n
	}
	return hashJSON(c)
}

func hashJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func lowerSorted(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.ToLower(strings.TrimSpace(s)))
	}
	sort.Strings(out)
	return out
}

func sortedInts(in []int) []int {
	if len(in) == 0 {
		return nil // nil 与空切片必须摘要一致
	}
	out := slices.Clone(in)
	sort.Ints(out)
	return out
}

// remoteModel 是远端原文解析并规范化后的结果。
type remoteModel struct {
	Event   *collab.Event
	Contact *collab.Contact
	Digest  string
	UID     string // 远端 UID（事件）；联系人为空（联系人 UID 只存在映射里）
}

// parseRemote 解析远端原文；失败（含超限）返回错误，由调用方把条目记为 UNPARSEABLE / TOO_LARGE，不拖垮整次运行。
func parseRemote(kind synctypes.Kind, raw []byte) (remoteModel, error) {
	if len(raw) > MaxItemBytes {
		return remoteModel{}, errTooLarge
	}
	switch kind {
	case synctypes.KindCalendar:
		e, err := collab.ParseICalendar(string(raw))
		if err != nil {
			return remoteModel{}, errUnparseable
		}
		return remoteModel{Event: &e, Digest: DigestEvent(e), UID: e.UID}, nil
	case synctypes.KindContacts:
		c, err := collab.ParseVCard(string(raw))
		if err != nil {
			return remoteModel{}, errUnparseable
		}
		return remoteModel{Contact: &c, Digest: DigestContact(c)}, nil
	}
	return remoteModel{}, errUnparseable
}

var (
	errTooLarge    = errors.New("remote item too large")
	errUnparseable = errors.New("remote item unparseable")
)

// localItem 是一个本地日程 / 联系人行的引擎视图。
type localItem struct {
	Kind            synctypes.Kind
	ID              int64
	Version         int64
	CollectionID    int64
	UID             string // 事件的本地 UID（联系人为空）
	Deleted         bool
	DeletedAt       time.Time
	UpdatedAt       time.Time
	TrashPrevStatus string
	Event           *collab.Event
	Contact         *collab.Contact
	// Attendees / Organizer 用于调度类的本地分类（行级）。
	Organizer string
	Digest    string
}

func microTime(m int64) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return time.UnixMicro(m).UTC()
}

// loadLocal 读取本地行（含已删除）；lock 为真时 FOR UPDATE。行不存在返回 pgx.ErrNoRows。
func loadLocal(ctx context.Context, tx pgx.Tx, kind synctypes.Kind, tenantID, mailboxID, id int64, lock bool) (*localItem, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	if kind == synctypes.KindCalendar {
		rows, err := tx.Query(ctx, `SELECT * FROM public.mailbox_events WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3`+suffix, tenantID, mailboxID, id)
		if err != nil {
			return nil, err
		}
		row, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[store.MailboxEvents])
		if err != nil {
			return nil, err
		}
		ev, _, err := appcollab.EventFromRow(row)
		if err != nil {
			return nil, err
		}
		it := &localItem{Kind: kind, ID: row.ID, Version: row.Version, CollectionID: row.CalendarID, UID: row.Uid,
			Deleted: row.DeletedAt != 0, DeletedAt: microTime(row.DeletedAt), UpdatedAt: microTime(row.UpdatedAt),
			TrashPrevStatus: row.TrashPrevStatus, Event: &ev, Organizer: row.Organizer}
		it.Digest = DigestEvent(ev)
		return it, nil
	}
	rows, err := tx.Query(ctx, `SELECT * FROM public.mailbox_contacts WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3`+suffix, tenantID, mailboxID, id)
	if err != nil {
		return nil, err
	}
	row, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[store.MailboxContacts])
	if err != nil {
		return nil, err
	}
	c := appcollab.ContactFromRow(row)
	it := &localItem{Kind: kind, ID: row.ID, Version: row.Version, CollectionID: row.AddressbookID,
		Deleted: row.DeletedAt != 0, DeletedAt: microTime(row.DeletedAt), UpdatedAt: microTime(row.UpdatedAt), Contact: &c}
	it.Digest = DigestContact(c)
	return it, nil
}

// writeLocalCreate 在事务内新建本地行（事务已设置写者 GUC）。返回新行 ID 与 version。
func writeLocalCreate(ctx context.Context, tx pgx.Tx, p appcollab.Principal, kind synctypes.Kind, collectionID int64, uid string, m remoteModel) (id, version int64, err error) {
	svc := appcollab.Service{Q: store.New(tx)}
	if kind == synctypes.KindCalendar {
		ev := *m.Event
		ev.UID = uid
		row, err := svc.CreateEvent(ctx, p, collectionID, uid, ev)
		return row.ID, row.Version, err
	}
	row, err := svc.CreateContact(ctx, p, collectionID, *m.Contact)
	return row.ID, row.Version, err
}

// writeLocalUpdate 用远端模型更新本地行（乐观版本）。
func writeLocalUpdate(ctx context.Context, tx pgx.Tx, p appcollab.Principal, cur *localItem, m remoteModel) (version int64, err error) {
	svc := appcollab.Service{Q: store.New(tx)}
	if cur.Kind == synctypes.KindCalendar {
		ev := *m.Event
		ev.UID = cur.UID
		row, err := svc.UpdateEvent(ctx, p, cur.ID, cur.Version, ev)
		return row.Version, err
	}
	row, err := svc.UpdateContact(ctx, p, cur.ID, cur.Version, *m.Contact)
	return row.Version, err
}

// writeLocalDelete 软删除本地行（回收站语义由触发器赋 purge_after / trashed_by，GUC urmail.trash_actor 由调用方设置）。
func writeLocalDelete(ctx context.Context, tx pgx.Tx, p appcollab.Principal, cur *localItem) (version int64, err error) {
	q := store.New(tx)
	if cur.Kind == synctypes.KindCalendar {
		row, err := q.PlatformDeleteEvent(ctx, store.PlatformDeleteEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cur.ID, Version: cur.Version})
		return row.Version, err
	}
	row, err := q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cur.ID, Version: cur.Version})
	return row.Version, err
}

// writeLocalRestore 撤销本地软删除（清 deleted_at、还原 status、version+1、记 mailbox_changes(deleted=false)）。
func writeLocalRestore(ctx context.Context, tx pgx.Tx, p appcollab.Principal, cur *localItem) (version int64, err error) {
	if cur.Kind == synctypes.KindCalendar {
		err = tx.QueryRow(ctx, `WITH next AS (UPDATE public.mailbox_events SET deleted_at=NULL,
			status=CASE WHEN trash_prev_status<>'' THEN trash_prev_status ELSE 'confirmed' END,
			version=version+1, updated_at=now()
			WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND deleted_at IS NOT NULL RETURNING tenant_id,mailbox_id,id,version),
			logged AS (INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
			SELECT tenant_id,mailbox_id,'event',id,version,false FROM next)
			SELECT version FROM next`, p.TenantID, p.MailboxID, cur.ID).Scan(&version)
		return version, err
	}
	err = tx.QueryRow(ctx, `WITH next AS (UPDATE public.mailbox_contacts SET deleted_at=NULL, version=version+1, updated_at=now()
		WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND deleted_at IS NOT NULL RETURNING tenant_id,mailbox_id,id,version),
		logged AS (INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
		SELECT tenant_id,mailbox_id,'contact',id,version,false FROM next)
		SELECT version FROM next`, p.TenantID, p.MailboxID, cur.ID).Scan(&version)
	return version, err
}
