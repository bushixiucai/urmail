package pluginapi

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginGetter 是 plugin.PGStore 的子集。
type PluginGetter interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

// PluginAppDirectory 把已批准的应用记录适配为 AppDirectory。授权只信任管理员批准的记录
// （approved_scopes），不信任清单自述或调用方自述。
type PluginAppDirectory struct{ Plugins PluginGetter }

var _ AppDirectory = PluginAppDirectory{}

// GetApp implements AppDirectory.
func (d PluginAppDirectory) GetApp(ctx context.Context, appID string) (AppInfo, error) {
	rec, err := d.Plugins.GetPlugin(ctx, appID)
	if err != nil {
		return AppInfo{}, err
	}
	// 与 PGWorkspaceAccessStore.IsEnabled 的运行态判定保持一致，。
	active := rec.Enabled &&
		(rec.Status == "running" || (rec.Status == "pending_reapproval" && rec.ActiveVersion != "" && rec.ApprovedByOperator))
	return AppInfo{
		ID: rec.ID, Active: active,
		ApprovedScopes: rec.ApprovedScopes, DeclaredScopes: rec.Manifest.Scopes, DelegatedScopes: rec.Manifest.DelegatedScopes,
		DomainScope: rec.DomainScope, DomainIDs: rec.DomainIDs,
	}, nil
}

// PGMailboxDirectory 查询活跃邮箱地址。
type PGMailboxDirectory struct{ Pool *db.Pool }

var _ MailboxDirectory = (*PGMailboxDirectory)(nil)

// NewPGMailboxDirectory 构造邮箱目录。
func NewPGMailboxDirectory(pool *pgxpool.Pool) *PGMailboxDirectory {
	return &PGMailboxDirectory{Pool: &db.Pool{Pool: pool}}
}

// MailboxAddress implements MailboxDirectory.
func (d *PGMailboxDirectory) MailboxAddress(ctx context.Context, tenantID, mailboxID int64) (string, bool, error) {
	if tenantID <= 0 || mailboxID <= 0 {
		return "", false, nil
	}
	tx, err := d.Pool.TenantTx(ctx, tenantID)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var addr string
	err = tx.QueryRow(ctx, `SELECT address FROM public.mailboxes WHERE id=$1 AND tenant_id=$2 AND status='active'`,
		mailboxID, tenantID).Scan(&addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return addr, true, nil
}
