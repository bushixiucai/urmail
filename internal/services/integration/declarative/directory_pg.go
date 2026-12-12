package declarative

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// PGDirectory 用平台连接池解析成员目录信息。它只在核心定时任务与审计里使用（候选收件人、时区、地址），
// 不做任何可见性判定——可见性始终由成员事务里的 RLS 决定。
type PGDirectory struct {
	Pool      *pgxpool.Pool
	mailboxes *pluginapi.PGMailboxDirectory
}

// NewPGDirectory 构造 PGDirectory。
func NewPGDirectory(pool *pgxpool.Pool) *PGDirectory {
	return &PGDirectory{Pool: pool, mailboxes: pluginapi.NewPGMailboxDirectory(pool)}
}

var (
	_ Directory          = (*PGDirectory)(nil)
	_ RecipientDirectory = (*PGDirectory)(nil)
)

// MailboxAddress implements Directory。
func (d *PGDirectory) MailboxAddress(ctx context.Context, tenantID, mailboxID int64) (string, bool, error) {
	return d.mailboxes.MailboxAddress(ctx, tenantID, mailboxID)
}

// MemberTimezone 返回成员日历的时区，回落到租户业务时区；都没有时返回空串。
func (d *PGDirectory) MemberTimezone(ctx context.Context, tenantID, mailboxID int64) (string, error) {
	var tz string
	err := d.Pool.QueryRow(ctx, `
		SELECT COALESCE(
		  (SELECT timezone FROM public.mailbox_calendars
		    WHERE tenant_id = $1 AND mailbox_id = $2 AND deleted_at IS NULL ORDER BY id LIMIT 1),
		  public.urmail_business_timezone($1), '')`, tenantID, mailboxID).Scan(&tz)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return tz, err
}

// Recipients 解析提醒的候选收件人：
//   - notify=owner：记录所有者（须为活跃邮箱）；
//   - notify=scoped：按记录可见性展开——owner → 所有者；app → 租户内活跃邮箱；
//     scoped → 范围（域名 / 部门 / 群组）内的活跃邮箱。
//
// 结果是候选超集：未启用应用、未授予 scope、不在受众内的成员会在入队（AuthorizeJob / Enqueue）与
// 执行（RLS 读取）两道关卡被过滤。
func (d *PGDirectory) Recipients(ctx context.Context, tenantID int64, rec collectionsvc.DueRecord, notify string, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = maxRecipientsPerRecord
	}
	var (
		sql  string
		args []any
	)
	switch {
	case notify == plugin.ReminderNotifyOwner || rec.Visibility == dc.VisibilityOwner:
		sql = `SELECT id FROM public.mailboxes WHERE tenant_id = $1 AND id = $2 AND status = 'active'`
		args = []any{tenantID, rec.OwnerMailboxID}
	case rec.Visibility == dc.VisibilityApp:
		sql = `SELECT id FROM public.mailboxes WHERE tenant_id = $1 AND status = 'active' ORDER BY id LIMIT $2`
		args = []any{tenantID, limit}
	case rec.Visibility == dc.VisibilityScoped && rec.Scope != nil:
		switch rec.Scope.Kind {
		case dc.ScopeDomain:
			sql = `SELECT id FROM public.mailboxes WHERE tenant_id = $1 AND status = 'active' AND domain_id = $2 ORDER BY id LIMIT $3`
		case dc.ScopeDepartment:
			sql = `SELECT m.id FROM public.mailboxes m
			         JOIN identity.department_members dm ON dm.mailbox_id = m.id
			         JOIN identity.departments dp ON dp.id = dm.department_id AND dp.tenant_id = m.tenant_id
			        WHERE m.tenant_id = $1 AND m.status = 'active' AND dm.department_id = $2 ORDER BY m.id LIMIT $3`
		case dc.ScopeGroup:
			sql = `SELECT m.id FROM public.mailboxes m
			         JOIN identity.group_members gm ON gm.mailbox_id = m.id
			         JOIN identity.groups g ON g.id = gm.group_id AND g.tenant_id = m.tenant_id
			        WHERE m.tenant_id = $1 AND m.status = 'active' AND gm.group_id = $2 ORDER BY m.id LIMIT $3`
		default:
			return nil, nil
		}
		args = []any{tenantID, rec.Scope.Ref, limit}
	default:
		return nil, nil
	}
	rows, err := d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
