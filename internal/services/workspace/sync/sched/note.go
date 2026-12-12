package sched

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// MaxLocalNoteRunes 是本地备注的上限（与表 CHECK(length(note) <= 2000) 一致）。
const MaxLocalNoteRunes = 2000

// SetLocalNote 写入参会人类事件的「本地备注」：只存 urMail，永不回写上游、永不进审计 / 日志 / 导出。
// 备注属于邮箱本人，事件须是本邮箱的存活事件；返回 false 表示事件不存在。
func (s *Service) SetLocalNote(ctx context.Context, sess Session, eventID int64, note string) (bool, error) {
	if utf8.RuneCountInString(note) > MaxLocalNoteRunes {
		return false, errWith("INVALID_PARAMS")
	}
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return false, wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if !liveEvent(ctx, tx, sess, eventID) {
		return false, nil
	}
	if _, err = tx.Exec(ctx, `INSERT INTO workspace.event_local_notes(tenant_id, mailbox_id, event_id, note)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (tenant_id, mailbox_id, event_id) DO UPDATE SET note = EXCLUDED.note, updated_at = now()`,
		sess.TenantID, sess.MailboxID, eventID, note); err != nil {
		return false, wrapInternal(err)
	}
	return true, commitErr(tx.Commit(ctx))
}

// DeleteLocalNote 删除本地备注；事件不存在返回 false，备注本就不存在也算成功。
func (s *Service) DeleteLocalNote(ctx context.Context, sess Session, eventID int64) (bool, error) {
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return false, wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if !liveEvent(ctx, tx, sess, eventID) {
		return false, nil
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workspace.event_local_notes WHERE tenant_id = $1 AND mailbox_id = $2 AND event_id = $3`,
		sess.TenantID, sess.MailboxID, eventID); err != nil {
		return false, wrapInternal(err)
	}
	return true, commitErr(tx.Commit(ctx))
}

// LocalNote 读取本地备注（不存在返回空串）。
func (s *Service) LocalNote(ctx context.Context, sess Session, eventID int64) (string, error) {
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return "", wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var note string
	err = tx.QueryRow(ctx, `SELECT note FROM workspace.event_local_notes WHERE tenant_id = $1 AND mailbox_id = $2 AND event_id = $3`,
		sess.TenantID, sess.MailboxID, eventID).Scan(&note)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", wrapInternal(err)
	}
	return note, nil
}

func liveEvent(ctx context.Context, tx pgx.Tx, sess Session, id int64) bool {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM public.mailbox_events WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3 AND deleted_at IS NULL`,
		sess.TenantID, sess.MailboxID, id).Scan(&one)
	return err == nil
}

// commitErr 把提交错误包成 *Error；nil 保持为真正的 nil 接口（避免「带类型的 nil 指针」被当成错误）。
func commitErr(err error) error {
	if err == nil {
		return nil
	}
	return wrapInternal(err)
}
