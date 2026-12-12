package trash

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/telemetry"
)

// 回收站分页默认值与上限。
const (
	DefaultListLimit = 50
	MaxListLimit     = 200

	purgeChunk = 500
)

// Service 是成员回收站服务。Pool 在生产里是平台池：每个事务都经 MailboxTx 绑定到调用方邮箱，
// 且每条 SQL 都显式带 tenant_id / mailbox_id 谓词（平台角色绕过 RLS，所以谓词是唯一的邮箱边界，有越权测试覆盖）。
type Service struct {
	Pool *db.Pool
	// Now 可在测试里注入；为空取 time.Now。
	Now func() time.Time
}

// NewService 构造服务。
func NewService(pool *db.Pool) *Service { return &Service{Pool: pool} }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) validate(owner Owner) error {
	if s == nil || s.Pool == nil || owner.TenantID <= 0 || owner.MailboxID <= 0 {
		return ErrInvalid
	}
	return nil
}

// kindSpec 把两类条目的差异收敛成表名 / 列名。
type kindSpec struct {
	table, collectionTable, collectionCol string
	linkKind                              string // workspace.dav_sources.kind
	resource                              string // mailbox_changes.resource_type
	titleCol                              string
	defaultName                           string
}

func specFor(k Kind) (kindSpec, error) {
	switch k {
	case KindEvent:
		return kindSpec{"mailbox_events", "mailbox_calendars", "calendar_id", "calendar", "event", "summary", defaultCalendarName}, nil
	case KindContact:
		return kindSpec{"mailbox_contacts", "mailbox_addressbooks", "addressbook_id", "contacts", "contact", "display_name", defaultAddressbookName}, nil
	default:
		return kindSpec{}, ErrInvalid
	}
}

// visible 是回收站对成员可见的行条件：已删除、已打标、未到期、不是不可见的存量墓碑。
func visibleWhere(alias string) string {
	return fmt.Sprintf(`%[1]s.deleted_at IS NOT NULL AND %[1]s.purge_after IS NOT NULL AND %[1]s.purge_after > now() AND %[1]s.trashed_by <> 'legacy_expired'`, alias)
}

// List 返回当前邮箱的回收站条目（最近删除的在前），按 (deleted_at, id) 键集分页。
func (s *Service) List(ctx context.Context, owner Owner, kind Kind, cursor string, limit int) (ListPage, error) {
	if err := s.validate(owner); err != nil {
		return ListPage{}, err
	}
	spec, err := specFor(kind)
	if err != nil {
		return ListPage{}, err
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	after, afterID, err := decodeCursor(cursor)
	if err != nil {
		return ListPage{}, err
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return ListPage{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	query := fmt.Sprintf(`SELECT t.id, t.%[1]s, c.name, coalesce(src.name, ''), t.deleted_at, t.purge_after, t.trashed_by
		FROM %[2]s t
		LEFT JOIN %[3]s c ON c.tenant_id = t.tenant_id AND c.mailbox_id = t.mailbox_id AND c.id = t.%[4]s
		LEFT JOIN workspace.dav_sources src ON src.tenant_id = t.tenant_id AND src.mailbox_id = t.mailbox_id
		       AND src.kind = '%[5]s' AND src.collection_id = t.%[4]s AND src.revoked_at IS NULL
		WHERE t.tenant_id = $1 AND t.mailbox_id = $2 AND %[6]s
		  AND ($3::timestamptz IS NULL OR (t.deleted_at, t.id) < ($3, $4))
		ORDER BY t.deleted_at DESC, t.id DESC
		LIMIT $5`, spec.titleCol, spec.table, spec.collectionTable, spec.collectionCol, spec.linkKind, visibleWhere("t"))
	var afterArg any
	if !after.IsZero() {
		afterArg = after
	}
	rows, err := tx.Query(ctx, query, owner.TenantID, owner.MailboxID, afterArg, afterID, limit+1)
	if err != nil {
		return ListPage{}, err
	}
	defer rows.Close()
	now := s.now()
	page := ListPage{Items: []Item{}}
	var lastDeleted time.Time
	var lastID int64
	for rows.Next() {
		var it Item
		var collection *string
		if err = rows.Scan(&it.ID, &it.Title, &collection, &it.SourceName, &it.DeletedAt, &it.PurgeAfter, &it.TrashedBy); err != nil {
			return ListPage{}, err
		}
		if len(page.Items) == limit {
			page.NextCursor = encodeCursor(lastDeleted, lastID)
			break
		}
		it.Kind = kind
		if collection != nil {
			it.CollectionName = *collection
		}
		it.DaysLeft = daysLeft(it.PurgeAfter, now)
		page.Items = append(page.Items, it)
		lastDeleted, lastID = it.DeletedAt, it.ID
	}
	if err = rows.Err(); err != nil {
		return ListPage{}, err
	}
	return page, nil
}

func daysLeft(purgeAfter, now time.Time) int {
	left := purgeAfter.Sub(now)
	if left <= 0 {
		return 0
	}
	return int((left + 24*time.Hour - 1) / (24 * time.Hour))
}

func encodeCursor(deleted time.Time, id int64) string {
	raw := strconv.FormatInt(deleted.UnixMicro(), 10) + "." + strconv.FormatInt(id, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, int64, error) {
	if cursor == "" {
		return time.Time{}, 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, 0, ErrInvalid
	}
	micro, id, ok := strings.Cut(string(raw), ".")
	if !ok {
		return time.Time{}, 0, ErrInvalid
	}
	m, err1 := strconv.ParseInt(micro, 10, 64)
	i, err2 := strconv.ParseInt(id, 10, 64)
	if err1 != nil || err2 != nil || i <= 0 {
		return time.Time{}, 0, ErrInvalid
	}
	return time.UnixMicro(m).UTC(), i, nil
}

// trashRow 是恢复 / 永久删除需要的墓碑快照（FOR UPDATE 加锁）。
type trashRow struct {
	deletedAt, purgeAfter *time.Time
	trashedBy             string
	collection            int64
	uid                   string // 仅事件
	prevStatus            string // 仅事件
	version               int64
}

func (s *Service) lockRow(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, id int64) (trashRow, error) {
	var row trashRow
	var query string
	if spec.resource == "event" {
		query = `SELECT deleted_at, purge_after, trashed_by, calendar_id, uid, trash_prev_status, version
			FROM mailbox_events WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 FOR UPDATE`
		err := tx.QueryRow(ctx, query, owner.TenantID, owner.MailboxID, id).Scan(
			&row.deletedAt, &row.purgeAfter, &row.trashedBy, &row.collection, &row.uid, &row.prevStatus, &row.version)
		return row, mapNoRows(err)
	}
	query = `SELECT deleted_at, purge_after, trashed_by, addressbook_id, version
		FROM mailbox_contacts WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 FOR UPDATE`
	err := tx.QueryRow(ctx, query, owner.TenantID, owner.MailboxID, id).Scan(
		&row.deletedAt, &row.purgeAfter, &row.trashedBy, &row.collection, &row.version)
	return row, mapNoRows(err)
}

func mapNoRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// checkTrashed 判定一行对成员是否是「可恢复 / 可永久删除」的回收站条目。
func checkTrashed(row trashRow, now time.Time) error {
	if row.deletedAt == nil || row.purgeAfter == nil || row.trashedBy == "legacy_expired" {
		return ErrNotFound // 未删除、未打标的存量墓碑、不可见的存量墓碑：对成员一律不存在
	}
	if !row.purgeAfter.After(now) {
		return ErrExpired
	}
	return nil
}

// linkInfo 是集合所属的外部来源链路。
type linkInfo struct {
	id        int64
	direction string
	revoked   bool
	state     string
}

func (s *Service) linkOf(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, collection int64) (*linkInfo, error) {
	var l linkInfo
	var revoked *time.Time
	err := tx.QueryRow(ctx, `SELECT id, direction, revoked_at, sync_state FROM workspace.dav_sources
		WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3 AND collection_id = $4`,
		owner.TenantID, owner.MailboxID, spec.linkKind, collection).Scan(&l.id, &l.direction, &revoked, &l.state)
	if err != nil {
		return nil, err
	}
	l.revoked = revoked != nil
	return &l, nil
}

func (s *Service) collectionAlive(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, collection int64) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NULL)`, spec.collectionTable),
		owner.TenantID, owner.MailboxID, collection).Scan(&ok)
	return ok, err
}

// defaultCollection 返回（必要时创建）默认日历 / 通讯录。
func (s *Service) defaultCollection(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT id FROM %s WHERE tenant_id = $1 AND mailbox_id = $2 AND deleted_at IS NULL AND lower(name) = lower($3)
		ORDER BY id LIMIT 1`, spec.collectionTable), owner.TenantID, owner.MailboxID, spec.defaultName).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	err = tx.QueryRow(ctx, fmt.Sprintf(`INSERT INTO %s(tenant_id, mailbox_id, name) VALUES($1, $2, $3) RETURNING id`, spec.collectionTable),
		owner.TenantID, owner.MailboxID, spec.defaultName).Scan(&id)
	return id, err
}

func setLocal(ctx context.Context, tx pgx.Tx, key, value string) error {
	_, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, key, value)
	return err
}

// Restore 把一条回收站条目恢复为存活条目（设计 §9.3）。
//
//   - 原地恢复：清 deleted_at（触发器清空 purge_after / trashed_by）、status=trash_prev_status、version+1，
//     并写 mailbox_changes(deleted=false)；设备端表现为「新增」；
//   - UID 冲突（同邮箱已有同 UID 的存活事件）→ ErrRestoreConflict；asCopy=true 时以新 UID 作为副本恢复，原墓碑留在回收站直至到期；
//   - 所属集合已删除或其来源链路已解除 → 只允许恢复到默认日历 / 通讯录（自动改挂）；
//   - 可写链路：映射 deleted/remote_gone → pending_create，由引擎在上游重建（RecreatedUpstream）；
//   - 只读（pull）镜像：以链路身份写入以通过只读守卫，不入出站队列；是否仍存在于上游由下一次拉取判定。
func (s *Service) Restore(ctx context.Context, owner Owner, kind Kind, id int64, asCopy bool) (RestoreResult, error) {
	if err := s.validate(owner); err != nil {
		return RestoreResult{}, err
	}
	if id <= 0 {
		return RestoreResult{}, ErrInvalid
	}
	spec, err := specFor(kind)
	if err != nil {
		return RestoreResult{}, err
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return RestoreResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row, err := s.lockRow(ctx, tx, owner, spec, id)
	if err != nil {
		return RestoreResult{}, err
	}
	if err = checkTrashed(row, s.now()); err != nil {
		return RestoreResult{}, err
	}

	result := RestoreResult{Restored: true}
	target := row.collection
	alive, err := s.collectionAlive(ctx, tx, owner, spec, target)
	if err != nil {
		return RestoreResult{}, err
	}
	link, err := s.linkOf(ctx, tx, owner, spec, target)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return RestoreResult{}, err
	}
	if !alive || (link != nil && link.revoked) {
		if target, err = s.defaultCollection(ctx, tx, owner, spec); err != nil {
			return RestoreResult{}, err
		}
		result.RelocatedToDefault = target != row.collection
		if link, err = s.linkOf(ctx, tx, owner, spec, target); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return RestoreResult{}, err
		}
		if link != nil && link.revoked {
			link = nil
		}
	}

	newUID := ""
	if kind == KindEvent {
		var conflict bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailbox_events WHERE tenant_id = $1 AND mailbox_id = $2 AND uid = $3 AND deleted_at IS NULL AND id <> $4)`,
			owner.TenantID, owner.MailboxID, row.uid, id).Scan(&conflict); err != nil {
			return RestoreResult{}, err
		}
		if conflict && !asCopy {
			return RestoreResult{}, ErrRestoreConflict
		}
		if asCopy {
			newUID = uuid.NewString() + "@urmail"
		}
	}

	// 只读镜像：以链路身份写入以通过 dav_sources_readonly 守卫（恢复不产生任何上游操作）。
	if link != nil && link.direction == "pull" {
		if err = setLocal(ctx, tx, synctypes.GUCDAVSourceID, strconv.FormatInt(link.id, 10)); err != nil {
			return RestoreResult{}, err
		}
	}

	var newID int64
	if asCopy {
		if newID, err = s.insertCopy(ctx, tx, owner, spec, id, target, newUID); err != nil {
			return RestoreResult{}, mapDBError(err)
		}
		result.CopiedToDefault = true
	} else {
		if newID, err = s.restoreInPlace(ctx, tx, owner, spec, id, target); err != nil {
			return RestoreResult{}, mapDBError(err)
		}
	}
	result.ID = newID

	if link != nil && link.direction != "pull" {
		// 可写链路：捕获触发器已为该本地行入队 upsert；映射 deleted/remote_gone → pending_create 让引擎在上游重建。
		if !asCopy {
			if _, err = tx.Exec(ctx, `UPDATE workspace.dav_source_items SET item_state = 'pending_create', last_error_code = ''
				WHERE tenant_id = $1 AND mailbox_id = $2 AND source_id = $3 AND resource_id = $4
				  AND item_state IN ('deleted', 'remote_gone')
				  AND NOT EXISTS (SELECT 1 FROM workspace.dav_source_items o WHERE o.source_id = $3 AND o.resource_id = $4 AND o.item_state NOT IN ('deleted', 'remote_gone'))`,
				owner.TenantID, owner.MailboxID, link.id, id); err != nil {
				return RestoreResult{}, err
			}
		}
		result.RecreatedUpstream = true
	}

	if err = writeAudit(ctx, tx, owner.TenantID, "sync.trash.restored", "trash", string(kind), map[string]any{
		"kind": string(kind), "count": 1, "ids": []int64{newID}, "mailbox_id": owner.MailboxID,
		"as_copy": asCopy, "relocated_to_default": result.RelocatedToDefault, "recreated_upstream": result.RecreatedUpstream,
	}); err != nil {
		return RestoreResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return RestoreResult{}, err
	}
	return result, nil
}

func (s *Service) restoreInPlace(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, id, target int64) (int64, error) {
	var version int64
	if spec.resource == "event" {
		err := tx.QueryRow(ctx, `UPDATE mailbox_events SET deleted_at = NULL, calendar_id = $4,
				status = CASE WHEN trash_prev_status <> '' THEN trash_prev_status ELSE 'confirmed' END,
				version = version + 1, updated_at = now()
			WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NOT NULL RETURNING version`,
			owner.TenantID, owner.MailboxID, id, target).Scan(&version)
		if err != nil {
			return 0, err
		}
	} else {
		err := tx.QueryRow(ctx, `UPDATE mailbox_contacts SET deleted_at = NULL, addressbook_id = $4, version = version + 1, updated_at = now()
			WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NOT NULL RETURNING version`,
			owner.TenantID, owner.MailboxID, id, target).Scan(&version)
		if err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mailbox_changes(tenant_id, mailbox_id, resource_type, resource_id, version, deleted) VALUES($1, $2, $3, $4, $5, false)`,
		owner.TenantID, owner.MailboxID, spec.resource, id, version); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Service) insertCopy(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, id, target int64, newUID string) (int64, error) {
	var newID, version int64
	if spec.resource == "event" {
		err := tx.QueryRow(ctx, `INSERT INTO mailbox_events(tenant_id, mailbox_id, calendar_id, uid, sequence, summary, description, location,
				starts_at, ends_at, all_day, timezone, rrule, status, attendees, recurrence_overrides, organizer, reminders)
			SELECT tenant_id, mailbox_id, $4, $5, 0, summary, description, location, starts_at, ends_at, all_day, timezone, rrule,
				CASE WHEN trash_prev_status <> '' THEN trash_prev_status ELSE 'confirmed' END,
				attendees, recurrence_overrides, organizer, reminders
			FROM mailbox_events WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NOT NULL
			RETURNING id, version`, owner.TenantID, owner.MailboxID, id, target, newUID).Scan(&newID, &version)
		if err != nil {
			return 0, err
		}
	} else {
		err := tx.QueryRow(ctx, `INSERT INTO mailbox_contacts(tenant_id, mailbox_id, addressbook_id, display_name, given_name, family_name,
				emails, phones, note, organization, job_title, addresses, birthday, photo, vcard_extra, department)
			SELECT tenant_id, mailbox_id, $4, display_name, given_name, family_name, emails, phones, note, organization, job_title,
				addresses, birthday, photo, vcard_extra, department
			FROM mailbox_contacts WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NOT NULL
			RETURNING id, version`, owner.TenantID, owner.MailboxID, id, target).Scan(&newID, &version)
		if err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mailbox_changes(tenant_id, mailbox_id, resource_type, resource_id, version, deleted) VALUES($1, $2, $3, $4, $5, false)`,
		owner.TenantID, owner.MailboxID, spec.resource, newID, version); err != nil {
		return 0, err
	}
	return newID, nil
}

// mapDBError 把数据库守卫错误（ERRCODE 42501 + CONSTRAINT 名 / 54000）转成稳定的包级错误。
func mapDBError(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch {
	case pg.Code == "42501" && pg.ConstraintName == synctypes.ConstraintDAVSourceReadOnly:
		return fmt.Errorf("%w: %w", ErrSourceReadOnly, err)
	case pg.Code == "42501" && pg.ConstraintName == synctypes.ConstraintSyncConfirmRequired:
		return fmt.Errorf("%w: %w", ErrConfirmRequired, err)
	case pg.Code == "42501" && pg.ConstraintName == synctypes.ConstraintSyncItemLocked:
		return fmt.Errorf("%w: %w", ErrItemLocked, err)
	case pg.Code == "42501" && pg.ConstraintName == synctypes.ConstraintSyncSchedulingLocked:
		return fmt.Errorf("%w: %w", ErrSchedulingLocked, err)
	case pg.Code == "54000":
		return fmt.Errorf("%w: %w", ErrBacklogFull, err)
	case pg.Code == "23505": // 并发创建了同 UID 的存活事件
		return fmt.Errorf("%w: %w", ErrRestoreConflict, err)
	}
	return err
}

// Purge 立即、不可逆地永久删除一条回收站条目（用户操作，§9.3）。
func (s *Service) Purge(ctx context.Context, owner Owner, kind Kind, id int64) error {
	if err := s.validate(owner); err != nil {
		return err
	}
	if id <= 0 {
		return ErrInvalid
	}
	spec, err := specFor(kind)
	if err != nil {
		return err
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row, err := s.lockRow(ctx, tx, owner, spec, id)
	if err != nil {
		return err
	}
	if row.deletedAt == nil || row.purgeAfter == nil || row.trashedBy == "legacy_expired" {
		return ErrNotFound
	}
	// 已过期但尚未被清理器处理的墓碑同样允许成员永久删除，不报 ErrExpired。
	if _, err = hardDelete(ctx, tx, owner, spec, []int64{id}, true); err != nil {
		return mapDBError(err)
	}
	if err = writeAudit(ctx, tx, owner.TenantID, "sync.trash.purged", "trash", string(kind), map[string]any{
		"kind": string(kind), "count": 1, "ids": []int64{id}, "mailbox_id": owner.MailboxID, "by": "member",
	}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	telemetry.TrashPurged(string(kind), 1)
	return nil
}

// Empty 清空当前邮箱某一类的全部可见回收站条目，返回删除条数。
func (s *Service) Empty(ctx context.Context, owner Owner, kind Kind) (int64, error) {
	if err := s.validate(owner); err != nil {
		return 0, err
	}
	spec, err := specFor(kind)
	if err != nil {
		return 0, err
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var total int64
	var sample []int64
	for {
		rows, qerr := tx.Query(ctx, fmt.Sprintf(`SELECT t.id FROM %s t WHERE t.tenant_id = $1 AND t.mailbox_id = $2 AND t.deleted_at IS NOT NULL
				AND t.purge_after IS NOT NULL AND t.trashed_by <> 'legacy_expired' ORDER BY t.id LIMIT $3 FOR UPDATE`, spec.table),
			owner.TenantID, owner.MailboxID, purgeChunk)
		if qerr != nil {
			return 0, qerr
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if qerr = rows.Scan(&id); qerr != nil {
				rows.Close()
				return 0, qerr
			}
			ids = append(ids, id)
		}
		rows.Close()
		if qerr = rows.Err(); qerr != nil {
			return 0, qerr
		}
		if len(ids) == 0 {
			break
		}
		n, derr := hardDelete(ctx, tx, owner, spec, ids, true)
		if derr != nil {
			return 0, mapDBError(derr)
		}
		total += n
		if len(sample) < 50 {
			sample = append(sample, ids[:min(len(ids), 50-len(sample))]...)
		}
	}
	if total > 0 {
		if err = writeAudit(ctx, tx, owner.TenantID, "sync.trash.purged", "trash", string(kind), map[string]any{
			"kind": string(kind), "count": total, "ids": sample, "mailbox_id": owner.MailboxID, "by": "member", "empty": true,
		}); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	telemetry.TrashPurged(string(kind), total)
	return total, nil
}
