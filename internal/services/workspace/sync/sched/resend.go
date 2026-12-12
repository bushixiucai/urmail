package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// resendJob 是已消费令牌的重新发送（client 模式；op=resend）。
type resendJob struct {
	eval    *evaluation
	confirm int64
	cred    string
}

func resendKey(eventID int64, uid string, version int64, method string, ledgerID int64) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%d|%s|%d|%s|resend|%d", eventID, uid, version, method, ledgerID))
	return hex.EncodeToString(h[:])
}

// markResend 在令牌事务内把账本行重新置为 planned（绑定新令牌），随后由 resendNow 在提交后发送。
func (s *Service) markResend(ctx context.Context, tx pgx.Tx, sess Session, e *evaluation, confirmID int64) error {
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_notify_ledger SET status = 'planned', confirm_id = $4, planned_at = now(), resolved_at = NULL
		WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3 AND status IN ('failed', 'uncertain')`,
		e.ledger.ID, sess.TenantID, sess.MailboxID, confirmID)
	if err != nil {
		return wrapInternal(err)
	}
	if tag.RowsAffected() != 1 {
		return errWith(synctypes.CodeSyncConfirmStale)
	}
	s.audit(ctx, tx, sess.TenantID, "sync.notify.resend", "dav_source", e.link.ID, map[string]any{"method": e.ledger.Method})
	return nil
}

// resendNow 在令牌事务提交之后发送并落账。
func (s *Service) resendNow(ctx context.Context, sess Session, job resendJob) error {
	e := job.eval
	o := sess.owner()
	rec := e.recipients[0]
	itip, kind := methodOf(rec.Method)
	tx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return wrapInternal(err)
	}
	row, gerr := db.Queries(tx).PlatformGetEventAny(ctx, store.PlatformGetEventAnyParams{TenantID: o.TenantID, MailboxID: o.MailboxID, ID: e.row.ID})
	_ = tx.Rollback(context.WithoutCancel(ctx))
	if gerr != nil {
		return wrapInternal(gerr)
	}
	event, _, eerr := appcollab.EventFromRow(row)
	if eerr != nil {
		return wrapInternal(eerr)
	}
	plan := notifyPlan{Sender: e.senderAddr, Cred: job.cred}
	if itip == collab.MethodReply {
		plan.PartStat = event.AttendeeStatus[e.senderAddr]
	}
	pr := planRecipient{Address: rec.Address, Method: rec.Method, Hash: hex.EncodeToString(rec.hash[:])}
	st := outboxState{plan: plan}
	key := resendKey(row.ID, row.Uid, row.Version, itip, e.ledger.ID)
	status := s.sendReceipted(ctx, o, kind, key, pr.Hash, func() (Message, error) { return s.buildMessage(st, row, event, pr, itip) })
	ftx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return wrapInternal(err)
	}
	defer func() { _ = ftx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = ftx.Exec(ctx, `UPDATE workspace.sync_notify_ledger SET status = $4, resolved_at = now()
		WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3 AND status = 'planned'`, e.ledger.ID, o.TenantID, o.MailboxID, status); err != nil {
		return wrapInternal(err)
	}
	s.finishOutcome(ctx, ftx, o, e.link.ID, ModeClient, synctypes.NotifyOutcome{Status: status, Sent: boolInt(status == "sent_client"), Failed: boolInt(status == "failed")})
	if err = ftx.Commit(ctx); err != nil {
		return wrapInternal(err)
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ResendSpec 由账本行 ID 构造重发操作的确认单位（事件 ID 与当前版本取自账本与事件行；账本不属于本邮箱 ⇒ EVENT_NOT_FOUND）。
func (s *Service) ResendSpec(ctx context.Context, sess Session, ledgerID int64) (ItemSpec, error) {
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return ItemSpec{}, wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	lr, _, err := loadLedger(ctx, tx, sess, ledgerID)
	if err != nil {
		return ItemSpec{}, wrapInternal(err)
	}
	if lr == nil || lr.LocalID <= 0 {
		return ItemSpec{}, errWith("EVENT_NOT_FOUND")
	}
	var version int64
	if err = tx.QueryRow(ctx, `SELECT version FROM public.mailbox_events WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3`,
		sess.TenantID, sess.MailboxID, lr.LocalID).Scan(&version); err != nil {
		return ItemSpec{}, errWith("EVENT_NOT_FOUND")
	}
	return ItemSpec{Op: OpResend, EventID: lr.LocalID, Version: version, LedgerID: ledgerID}, nil
}
