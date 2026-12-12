// Package batchgate 是 M5 T7 通讯录的批量闸（设计 §9.2 / §16 / RV-17）。
//
// 批量入口（CSV 导入 / 重复项合并 / 批量删除）在目标集合属于可写链路时：
//   - 一次确认「将影响 N 项并同步到 <来源>」——本包只提供判定与错误；确认对话框由 UI / 请求头承担；
//   - 10 分钟内对同链路写入 >200 项 ⇒ 出站项转 held(USER_REVIEW)；
//   - 重复项合并产生的删除**永不**自动传播，一律 held(USER_REVIEW)。
//
// 引擎的 IssueAction 只认识 MASS_DELETE / RESTORE 的 confirm；USER_REVIEW 的放行 / 保留上游由本包提供
// （Confirm / KeepUpstream），由 HTTP 层单独路由。不改 engine/**、不增迁移。
package batchgate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 阈值（设计 §9.2）：10 分钟窗口内同链路写入 >200 项触发 USER_REVIEW；单次硬上限 500（再大直接拒）。
const (
	Window          = 10 * time.Minute
	ReviewThreshold = 200
	HardCap         = 500
	HoldUserReview  = "USER_REVIEW"
)

// ErrConfirmRequired 表示批量写入需要成员确认（HTTP 428 SYNC_CONFIRM_REQUIRED）。
var ErrConfirmRequired = errors.New("batchgate: confirmation required")

// ErrTooLarge 表示单次批量过大（HTTP 422 SYNC_BATCH_TOO_LARGE）。
var ErrTooLarge = errors.New("batchgate: batch too large")

// ErrNotFound / ErrInvalidState 是放行 / 保留上游的本地错误。
var (
	ErrNotFound     = errors.New("batchgate: not found")
	ErrInvalidState = errors.New("batchgate: invalid state")
)

// Coverage 描述一条覆盖指定通讯录集合的可写链路。
type Coverage struct {
	LinkID int64
	Name   string
}

// CoveringTx returns the writable contacts link covering bookID within an
// existing transaction.
func CoveringTx(ctx context.Context, tx pgx.Tx, tenantID, mailboxID, bookID int64) (Coverage, bool, error) {
	if tx == nil || bookID <= 0 {
		return Coverage{}, false, nil
	}
	var c Coverage
	err := tx.QueryRow(ctx, `SELECT id, name FROM workspace.dav_sources
		WHERE tenant_id=$1 AND mailbox_id=$2 AND kind='contacts' AND collection_id=$3
		  AND revoked_at IS NULL AND direction IN ('both','push')
		ORDER BY id LIMIT 1`, tenantID, mailboxID, bookID).Scan(&c.LinkID, &c.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return Coverage{}, false, nil
	}
	if err != nil {
		return Coverage{}, false, err
	}
	return c, true, nil
}

// Covering 返回覆盖 bookID 的可写通讯录链路（direction∈{both,push}、未吊销）。没有 ⇒ ok=false。
// 默认「Contacts」地址簿在实践中几乎不会被可写链路覆盖；本函数是防御性的。
func Covering(ctx context.Context, pool *db.Pool, tenantID, mailboxID, bookID int64) (Coverage, bool, error) {
	if pool == nil || bookID <= 0 {
		return Coverage{}, false, nil
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return Coverage{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return CoveringTx(ctx, tx, tenantID, mailboxID, bookID)
}

// RecentWrites 返回窗口内该链路已入队的出站项数（含 held / pending / inflight / dead；不含已删除的行）。
func RecentWrites(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64, window time.Duration) (int, error) {
	if pool == nil || linkID <= 0 {
		return 0, nil
	}
	if window <= 0 {
		window = Window
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var n int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM workspace.sync_outbox
		WHERE source_id=$1 AND last_enqueued_at > now() - make_interval(secs => $2)`,
		linkID, int(window.Seconds())).Scan(&n)
	return n, err
}

// Decision 是一次批量写入前的闸门结论。
type Decision struct {
	Covered   bool
	LinkID    int64
	LinkName  string
	BatchSize int
	Recent    int
	// RequireConfirm：调用方必须看到确认（UI 对话框 / 请求头）才能继续。
	RequireConfirm bool
	// HoldAfter：写入完成后，把本次产生的出站项转 held(USER_REVIEW)。
	HoldAfter bool
}

// Evaluate 判定一次即将发生的批量写：硬上限 / 确认 / 事后保留。
// confirmed=true 表示调用方已拿到成员确认（例如请求头 X-UrMail-Batch-Confirm: 1）。
func Evaluate(ctx context.Context, pool *db.Pool, tenantID, mailboxID, bookID int64, batchSize int, confirmed bool) (Decision, error) {
	d := Decision{BatchSize: batchSize}
	if batchSize <= 0 {
		return d, nil
	}
	if batchSize > HardCap {
		return d, fmt.Errorf("%w: %d > %d", ErrTooLarge, batchSize, HardCap)
	}
	cov, ok, err := Covering(ctx, pool, tenantID, mailboxID, bookID)
	if err != nil || !ok {
		return d, err
	}
	d.Covered, d.LinkID, d.LinkName = true, cov.LinkID, cov.Name
	recent, err := RecentWrites(ctx, pool, tenantID, mailboxID, cov.LinkID, Window)
	if err != nil {
		return d, err
	}
	d.Recent = recent
	// 覆盖可写链路时：任何批量都需要一次确认（UI 提示「将同步到 <来源>」）；未确认 ⇒ 428。
	if !confirmed {
		d.RequireConfirm = true
		return d, ErrConfirmRequired
	}
	if recent+batchSize > ReviewThreshold {
		d.HoldAfter = true
	}
	return d, nil
}

// HoldDeletesTx marks pending contact delete outbox entries as held for user review within tx.
func HoldDeletesTx(ctx context.Context, tx pgx.Tx, linkID int64, localIDs []int64) (int, error) {
	return holdTx(ctx, tx, linkID, localIDs, "delete")
}

// HoldUpsertsTx marks pending contact upsert outbox entries as held for user review within tx.
func HoldUpsertsTx(ctx context.Context, tx pgx.Tx, linkID int64, localIDs []int64) (int, error) {
	return holdTx(ctx, tx, linkID, localIDs, "upsert")
}

func holdTx(ctx context.Context, tx pgx.Tx, linkID int64, localIDs []int64, hint string) (int, error) {
	if tx == nil || linkID <= 0 || len(localIDs) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='held', hold_reason=$3
		WHERE source_id=$1 AND kind='contacts' AND op_hint=$4 AND local_id = ANY($2)
		  AND status IN ('pending','retry')`, linkID, localIDs, HoldUserReview, hint)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// HoldDeletes marks pending contact delete outbox entries as held for user review.
func HoldDeletes(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64, localIDs []int64) (int, error) {
	return hold(ctx, pool, tenantID, mailboxID, linkID, localIDs, "delete")
}

// HoldUpserts marks pending contact upsert outbox entries as held for user review.
func HoldUpserts(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64, localIDs []int64) (int, error) {
	return hold(ctx, pool, tenantID, mailboxID, linkID, localIDs, "upsert")
}

func hold(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64, localIDs []int64, hint string) (int, error) {
	if pool == nil || linkID <= 0 || len(localIDs) == 0 {
		return 0, nil
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n, err := holdTx(ctx, tx, linkID, localIDs, hint)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

// HoldAllPendingTx marks pending/retry outbox items enqueued since `since` as
// held(USER_REVIEW) inside the caller's transaction.
func HoldAllPendingTx(ctx context.Context, tx pgx.Tx, linkID int64, since time.Time) (int, error) {
	if tx == nil || linkID <= 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='held', hold_reason=$2
		WHERE source_id=$1 AND kind='contacts' AND status IN ('pending','retry')
		  AND last_enqueued_at >= $3`, linkID, HoldUserReview, since.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// HoldAllPending 把链路上窗口内所有 pending/retry 出站项转 held(USER_REVIEW)（CSV 导入后不知道具体 id 时的兜底）。
func HoldAllPending(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64, since time.Time) (int, error) {
	if pool == nil || linkID <= 0 {
		return 0, nil
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n, err := HoldAllPendingTx(ctx, tx, linkID, since)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

// Confirm 放行一条 USER_REVIEW 保留项：转 pending，下次运行推送。
func Confirm(ctx context.Context, pool *db.Pool, tenantID, mailboxID, outboxID int64) error {
	if pool == nil {
		return ErrNotFound
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='pending', hold_reason='', attempts=0,
		next_attempt_at=now(), not_before=now(), last_error_code='', idempotency_key=gen_random_uuid()
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status='held' AND hold_reason=$4`,
		outboxID, tenantID, mailboxID, HoldUserReview)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

// KeepUpstream 放弃一条 USER_REVIEW 保留的删除：丢掉出站项，本地保持软删，上游条目保留。
// （与引擎 Undo 不同：Undo 会恢复本地行；合并场景下那会撤销整理。）
func KeepUpstream(ctx context.Context, pool *db.Pool, tenantID, mailboxID, outboxID int64) error {
	if pool == nil {
		return ErrNotFound
	}
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var op string
	err = tx.QueryRow(ctx, `SELECT op_hint FROM workspace.sync_outbox
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status='held' AND hold_reason=$4`,
		outboxID, tenantID, mailboxID, HoldUserReview).Scan(&op)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if op != "delete" {
		return ErrInvalidState
	}
	tag, err := tx.Exec(ctx, `DELETE FROM workspace.sync_outbox
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status='held' AND hold_reason=$4 AND op_hint='delete'`,
		outboxID, tenantID, mailboxID, HoldUserReview)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

// ConfirmAll / KeepUpstreamAll 按链路批量处理 USER_REVIEW（用于「全部放行 / 全部保留上游」）。
func ConfirmAll(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64) (int, error) {
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='pending', hold_reason='', attempts=0,
		next_attempt_at=now(), not_before=now(), last_error_code='', idempotency_key=gen_random_uuid()
		WHERE source_id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status='held' AND hold_reason=$4`,
		linkID, tenantID, mailboxID, HoldUserReview)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// KeepUpstreamAll discards all held delete outbox entries for a link so upstream items are kept.
func KeepUpstreamAll(ctx context.Context, pool *db.Pool, tenantID, mailboxID, linkID int64) (int, error) {
	tx, err := pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM workspace.sync_outbox
		WHERE source_id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status='held' AND hold_reason=$4 AND op_hint='delete'`,
		linkID, tenantID, mailboxID, HoldUserReview)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// APICode 把本包错误折成冻结的 API 错误码。
func APICode(err error) string {
	switch {
	case errors.Is(err, ErrConfirmRequired):
		return synctypes.CodeSyncConfirmRequired
	case errors.Is(err, ErrTooLarge):
		return synctypes.CodeSyncBatchTooLarge
	}
	return ""
}
