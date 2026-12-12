package workspace

import (
	"context"
	"errors"
	"slices"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 声明式应用（local.*，EX-27 / EX-30）的站内通知。
//
// 声明式应用没有进程也没有 Provider，通知由核心代它生成：来源恒为 plugin:<app_id>，类型必须是清单声明的
// notification_sources（或提醒隐含的 reminder.<id>），渠道只有站内。每次创建都重新核对：
// 应用仍在运行且已获批准、对收件邮箱仍启用（受众 / 域名范围）、收件人仍授予了应用读取集合的 scope。
// 因此停用应用、撤销授权、收件人移出受众后，已排队的提醒不会再产生通知。

// declarativeNotifyScope 是收件人必须已授予的最小 scope：提醒只读取记录，不需要写入权。
const declarativeNotifyScope = "collections:read"

// registerDeclarativeTypes 把声明式应用的通知类型登记到类型表，使其出现在成员的通知偏好里。
func (s Notifications) registerDeclarativeTypes(ctx context.Context, tenantID, mailboxID int64, rec plugin.PluginRecord) error {
	source := "plugin:" + rec.ID
	on, err := s.allowed(ctx, tenantID, mailboxID, source)
	if err != nil || !on {
		return err
	}
	for _, decl := range rec.Manifest.DeclarativeNotificationTypes() {
		inapp, _ := rec.Manifest.DeclarativeNotificationSourceFor(decl.Type)
		if _, err := s.Pool.Exec(ctx, `INSERT INTO workspace.notification_types(source_app,type_id,default_inapp) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`,
			source, decl.Type, inapp); err != nil {
			return err
		}
	}
	return nil
}

// CreateFromDeclarativeApp 以声明式应用的身份给 mailboxID 创建一条站内通知。
// 来源与租户由核心决定，调用方只能提供类型与展示内容；任何一项核对失败返回 ErrForbidden。
func (s Notifications) CreateFromDeclarativeApp(ctx context.Context, appID string, tenantID, mailboxID int64, n NewNotification) (int64, error) {
	if s.Pool == nil || s.Pool.Pool == nil || s.Access == nil || tenantID <= 0 || mailboxID <= 0 || !plugin.IsValidLocalAppID(appID) {
		return 0, ErrForbidden
	}
	rec, err := plugin.NewPGStore(s.Pool.Pool).GetPlugin(ctx, appID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return 0, ErrForbidden
	}
	if err != nil {
		return 0, err
	}
	if !rec.Enabled || !rec.ApprovedByOperator || !rec.Manifest.IsDeclarative() || rec.Publisher != plugin.LocalPublisher {
		return 0, ErrForbidden
	}
	if !slices.Contains(rec.ApprovedScopes, declarativeNotifyScope) || !slices.Contains(rec.Manifest.DelegatedScopes, declarativeNotifyScope) {
		return 0, ErrForbidden
	}
	inapp, declared := rec.Manifest.DeclarativeNotificationSourceFor(n.TypeID)
	if !declared {
		return 0, ErrForbidden
	}
	n.SourceApp = "plugin:" + appID
	// 对收件邮箱仍启用（受众、域名范围、运行状态）并已授予读取 scope。
	allowed, err := s.allowed(ctx, tenantID, mailboxID, n.SourceApp)
	if err != nil {
		return 0, err
	}
	if !allowed {
		return 0, ErrForbidden
	}
	granted, err := s.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, appID, []string{declarativeNotifyScope})
	if err != nil {
		return 0, err
	}
	if !granted {
		return 0, ErrForbidden
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO workspace.notification_types(source_app,type_id,default_inapp)
		VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, n.SourceApp, n.TypeID, inapp); err != nil {
		return 0, err
	}
	return s.Create(ctx, tenantID, mailboxID, n)
}
