package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Item 是映射行（workspace.dav_source_items）的引擎视图。RemoteRaw 含用户内容，只在内存里短暂停留，不进日志。
type Item struct {
	ID               int64
	SourceID         int64
	Key              string // upstream_path
	ContentDigest    string
	ResourceID       int64
	RemoteUID        string
	RemoteETag       string
	RemoteRaw        []byte
	RemoteModifiedAt *time.Time
	BaseVersion      int64
	BaseModelDigest  string
	State            string
	Origin           string
	FlipCount        int
	FlipWindowStart  *time.Time
	LastErrorCode    string
	LastSyncedAt     *time.Time
	VCardVersion     string
	SchedClass       string
	LockReason       string
	AttendeeCount    int
}

const itemCols = `id,source_id,upstream_path,content_digest,resource_id,remote_uid,remote_etag,remote_raw,remote_modified_at,
 base_version,base_model_digest,item_state,origin,flip_count,flip_window_start,last_error_code,last_synced_at,
 remote_vcard_version,sched_class,lock_reason,attendee_count`

func scanItem(row pgx.Row) (*Item, error) {
	var it Item
	err := row.Scan(&it.ID, &it.SourceID, &it.Key, &it.ContentDigest, &it.ResourceID, &it.RemoteUID, &it.RemoteETag, &it.RemoteRaw,
		&it.RemoteModifiedAt, &it.BaseVersion, &it.BaseModelDigest, &it.State, &it.Origin, &it.FlipCount, &it.FlipWindowStart,
		&it.LastErrorCode, &it.LastSyncedAt, &it.VCardVersion, &it.SchedClass, &it.LockReason, &it.AttendeeCount)
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// getItemByKey 读取映射（不存在返回 nil, false, nil）。
func getItemByKey(ctx context.Context, tx pgx.Tx, linkID int64, key string, lock bool) (*Item, bool, error) {
	q := `SELECT ` + itemCols + ` FROM workspace.dav_source_items WHERE source_id=$1 AND upstream_path=$2`
	if lock {
		q += ` FOR UPDATE`
	}
	it, err := scanItem(tx.QueryRow(ctx, q, linkID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return it, true, nil
}

// getItemByResource 读取指向本地行的活动映射（不存在返回 nil, false, nil）。
func getItemByResource(ctx context.Context, tx pgx.Tx, linkID, resourceID int64, lock bool) (*Item, bool, error) {
	q := `SELECT ` + itemCols + ` FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id=$2 AND item_state<>'deleted'`
	if lock {
		q += ` FOR UPDATE`
	}
	it, err := scanItem(tx.QueryRow(ctx, q, linkID, resourceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return it, true, nil
}

func insertItem(ctx context.Context, tx pgx.Tx, l *Link, it *Item) error {
	return tx.QueryRow(ctx, `INSERT INTO workspace.dav_source_items(tenant_id,mailbox_id,source_id,upstream_path,content_digest,resource_id,
		remote_uid,remote_etag,remote_raw,remote_modified_at,base_version,base_model_digest,item_state,origin,flip_count,flip_window_start,
		last_error_code,last_synced_at,remote_vcard_version,sched_class,lock_reason,attendee_count)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22) RETURNING id`,
		l.TenantID, l.MailboxID, l.ID, it.Key, it.ContentDigest, it.ResourceID, it.RemoteUID, it.RemoteETag, nilIfEmpty(it.RemoteRaw),
		it.RemoteModifiedAt, it.BaseVersion, it.BaseModelDigest, it.State, it.Origin, it.FlipCount, it.FlipWindowStart,
		it.LastErrorCode, it.LastSyncedAt, it.VCardVersion, nonEmpty(it.SchedClass, "personal"), it.LockReason, it.AttendeeCount).Scan(&it.ID)
}

func updateItem(ctx context.Context, tx pgx.Tx, it *Item) error {
	_, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET content_digest=$2, resource_id=$3, remote_uid=$4, remote_etag=$5,
		remote_raw=$6, remote_modified_at=$7, base_version=$8, base_model_digest=$9, item_state=$10, origin=$11, flip_count=$12,
		flip_window_start=$13, last_error_code=$14, last_synced_at=$15, remote_vcard_version=$16, sched_class=$17, lock_reason=$18,
		attendee_count=$19, upstream_path=$20 WHERE id=$1`,
		it.ID, it.ContentDigest, it.ResourceID, it.RemoteUID, it.RemoteETag, nilIfEmpty(it.RemoteRaw), it.RemoteModifiedAt,
		it.BaseVersion, it.BaseModelDigest, it.State, it.Origin, it.FlipCount, it.FlipWindowStart, it.LastErrorCode, it.LastSyncedAt,
		it.VCardVersion, nonEmpty(it.SchedClass, "personal"), it.LockReason, it.AttendeeCount, it.Key)
	return err
}

func nilIfEmpty(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}

func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// OutboxRow 是 workspace.sync_outbox 的引擎视图。
type OutboxRow struct {
	ID            int64
	Kind          synctypes.Kind
	LocalID       int64
	OpHint        string
	LocalVersion  int64
	DirtyGen      int64
	Status        string
	Attempts      int
	NextAttemptAt time.Time
	NotBefore     time.Time
	Intent        []byte
	IdemKey       string
	HoldReason    string
	ConfirmIDs    []int64
	LastError     string
	FirstEnqueued time.Time
}

const outboxCols = `id,kind,local_id,op_hint,local_version,dirty_gen,status,attempts,next_attempt_at,not_before,inflight_intent,
 idempotency_key::text,hold_reason,confirm_ids,last_error_code,first_enqueued_at`

func scanOutbox(row pgx.Row) (*OutboxRow, error) {
	var o OutboxRow
	var kind string
	if err := row.Scan(&o.ID, &kind, &o.LocalID, &o.OpHint, &o.LocalVersion, &o.DirtyGen, &o.Status, &o.Attempts, &o.NextAttemptAt,
		&o.NotBefore, &o.Intent, &o.IdemKey, &o.HoldReason, &o.ConfirmIDs, &o.LastError, &o.FirstEnqueued); err != nil {
		return nil, err
	}
	o.Kind = synctypes.Kind(kind)
	return &o, nil
}

// getOutbox 读取指向某本地行的出站项（不存在返回 nil, false, nil）。
func getOutbox(ctx context.Context, tx pgx.Tx, linkID int64, kind synctypes.Kind, localID int64, lock bool) (*OutboxRow, bool, error) {
	q := `SELECT ` + outboxCols + ` FROM workspace.sync_outbox WHERE source_id=$1 AND kind=$2 AND local_id=$3`
	if lock {
		q += ` FOR UPDATE`
	}
	o, err := scanOutbox(tx.QueryRow(ctx, q, linkID, string(kind), localID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return o, true, nil
}

// deleteOutbox 删除某本地行的出站项（本地版本被远端覆盖 / 撤销 / 恢复时）。
func deleteOutbox(ctx context.Context, tx pgx.Tx, linkID int64, kind synctypes.Kind, localID int64) error {
	_, err := tx.Exec(ctx, `DELETE FROM workspace.sync_outbox WHERE source_id=$1 AND kind=$2 AND local_id=$3`, linkID, string(kind), localID)
	return err
}

// ensureOutbox 保证有一条待推送出站项（拉取分类认定本地版本需要上推、而捕获行缺失时的补偿）。
func ensureOutbox(ctx context.Context, tx pgx.Tx, l *Link, kind synctypes.Kind, localID int64, hint string, version int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (source_id,kind,local_id) DO NOTHING`,
		l.TenantID, l.MailboxID, l.ID, string(kind), localID, hint, version)
	return err
}

// holdOutbox 把出站项转为 held（不改变其 attempts / 幂等键）。
func holdOutbox(ctx context.Context, tx pgx.Tx, linkID int64, kind synctypes.Kind, localID int64, reason string) error {
	_, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='held', hold_reason=$4 WHERE source_id=$1 AND kind=$2 AND local_id=$3`,
		linkID, string(kind), localID, reason)
	return err
}

// newKey 为本地新建的条目预分配上游 key（裸资源名，由适配器相对集合解析）与远端 UID。
func newKey(kind synctypes.Kind, localUID string) (key, remoteUID string) {
	ext := "ics"
	uid := localUID
	if kind == synctypes.KindContacts {
		ext = "vcf"
		uid = newUUID()
	}
	sum := sha256.Sum256([]byte(uid))
	return fmt.Sprintf("urmail-%s.%s", hex.EncodeToString(sum[:8]), ext), uid
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NextFlip 实现乒乓检测的计数（§8）：origin 在窗口内每翻转一次计数 +1；窗口过期则重新计数。
// 返回新的计数 / 窗口起点以及是否触发（≥ PingPongFlips）。
func NextFlip(prevOrigin, newOrigin string, count int, windowStart *time.Time, now time.Time) (int, *time.Time, bool) {
	if prevOrigin == newOrigin {
		return count, windowStart, false
	}
	if windowStart == nil || now.Sub(*windowStart) > PingPongWindow {
		ws := now
		return 1, &ws, false
	}
	count++
	return count, windowStart, count >= PingPongFlips
}

// 乒乓检测阈值：30 分钟内 origin 翻转 6 次。
const (
	PingPongWindow = 30 * time.Minute
	PingPongFlips  = 6
)
