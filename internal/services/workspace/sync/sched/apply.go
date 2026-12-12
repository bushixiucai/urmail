package sched

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// UnitResult 是一个确认单位的落地结果。
type UnitResult struct {
	Op           Op
	Scope        string
	RecurrenceID string
	Row          store.MailboxEvents
	Notification *Notification // 仅在该单位真正会通知（required）时非空
}

// ApplyResult 是 Apply 的结果（按展开后的单位顺序）。
type ApplyResult struct {
	Units []UnitResult
}

func platformScope(ctx context.Context) context.Context {
	return isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
}

// MapDBError 把数据库守卫错误（42501 + CONSTRAINT）与常见写错误映射成 *Error；无法识别返回 nil。
func MapDBError(err error) *Error {
	if err == nil {
		return nil
	}
	var se *Error
	if errors.As(err, &se) {
		return se
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42501" {
		switch pg.ConstraintName {
		case synctypes.ConstraintSyncConfirmRequired:
			return errWith(synctypes.CodeSyncConfirmRequired)
		case synctypes.ConstraintSyncItemLocked:
			return errWith(synctypes.CodeSyncItemLocked, "lock_reason", pg.Detail)
		case synctypes.ConstraintSyncSchedulingLocked:
			return errWith(synctypes.CodeSyncSchedulingLocked)
		case synctypes.ConstraintDAVSourceReadOnly:
			return NewError("READ_ONLY_SOURCE")
		}
	}
	switch {
	case errors.Is(err, collab.ErrInvalidEvent):
		return errWith("INVALID_PARAMS")
	case errors.Is(err, appcollab.ErrConflict), errors.Is(err, pgx.ErrNoRows):
		return errWith("EVENT_CONFLICT")
	}
	return nil
}

// Apply 在一个邮箱事务里完成「消费令牌 → 写入 → 登记账本 / 计划」：
//   - 令牌与写入同事务：写入失败（含数据库守卫拒绝）整体回滚，令牌不被烧掉；
//   - 每个单位写入前把令牌 ID 放进事务级 GUC，由 sync_sched_guard 复核；
//   - 无需令牌的单位（个人事件 / 仅提醒）照常写入；个人类 thisandfuture 会带配对标记 GUC（无通知）。
func (s *Service) Apply(ctx context.Context, sess Session, token string, ack Ack, specs []ItemSpec, extra RecordExtra) (*ApplyResult, error) {
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return nil, wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	res, resends, err := s.applyTx(ctx, tx, sess, token, ack, specs, extra)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, wrapInternal(err)
	}
	for _, r := range resends {
		if rerr := s.resendNow(ctx, sess, r); rerr != nil {
			return res, rerr
		}
	}
	return res, nil
}

// applyTx 是 Apply 的事务内部分（也供需要自管事务的调用方使用）。
func (s *Service) applyTx(ctx context.Context, tx pgx.Tx, sess Session, token string, ack Ack, specs []ItemSpec, extra RecordExtra) (*ApplyResult, []resendJob, error) {
	c, err := s.Consume(ctx, tx, sess, token, ack, specs)
	if err != nil {
		return nil, nil, err
	}
	svc := appcollab.Service{Q: db.Queries(tx)}
	q := db.Queries(tx)
	p := appcollab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID}
	res := &ApplyResult{}
	var resends []resendJob
	for i, it := range c.Items {
		e := it.Eval
		if err := c.Activate(ctx, tx, i); err != nil {
			return nil, nil, wrapInternal(err)
		}
		var row store.MailboxEvents
		var werr error
		switch e.op {
		case OpCreate:
			if e.event == nil {
				return nil, nil, errWith("INVALID_PARAMS")
			}
			var r store.PlatformInsertEventRow
			r, werr = svc.CreateEvent(ctx, p, e.spec.CalendarID, e.uid, *e.event)
			row = store.MailboxEvents(r)
		case OpUpdate, OpRSVP:
			if e.event == nil {
				return nil, nil, errWith("INVALID_PARAMS")
			}
			var r store.PlatformUpdateEventRow
			r, werr = svc.UpdateEvent(ctx, p, e.spec.EventID, e.spec.Version, *e.event)
			row = store.MailboxEvents(r)
		case OpDelete:
			if e.scope == ScopeThis {
				if e.event == nil {
					return nil, nil, errWith("INVALID_PARAMS")
				}
				var r store.PlatformUpdateEventRow
				r, werr = svc.UpdateEvent(ctx, p, e.spec.EventID, e.spec.Version, *e.event)
				row = store.MailboxEvents(r)
			} else {
				var r store.PlatformDeleteEventRow
				r, werr = q.PlatformDeleteEvent(ctx, store.PlatformDeleteEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: e.spec.EventID, Version: e.spec.Version})
				row = store.MailboxEvents(r)
			}
		case OpResend:
			if e.row != nil {
				row = *e.row
			}
			if werr = s.markResend(ctx, tx, sess, e, it.ConfirmID); werr != nil {
				return nil, nil, werr
			}
		default:
			return nil, nil, errWith("INVALID_PARAMS")
		}
		if werr != nil {
			if me := MapDBError(werr); me != nil {
				if me.Code == synctypes.CodeSyncConfirmRequired || me.Code == synctypes.CodeSyncItemLocked || me.Code == synctypes.CodeSyncSchedulingLocked {
					s.obs().GuardDenied(me.Code)
				}
				return nil, nil, me
			}
			return nil, nil, wrapInternal(werr)
		}
		ur := UnitResult{Op: e.op, Scope: e.scope, RecurrenceID: e.rid, Row: row}
		if e.required && e.op == OpResend {
			resends = append(resends, resendJob{eval: e, confirm: it.ConfirmID, cred: extra.SealedCredential})
		} else if e.required {
			n, rerr := c.Record(ctx, tx, i, row, extra)
			if rerr != nil {
				return nil, nil, rerr
			}
			ur.Notification = &n
		}
		res.Units = append(res.Units, ur)
	}
	if err := c.Clear(ctx, tx); err != nil {
		return nil, nil, wrapInternal(err)
	}
	return res, resends, nil
}
