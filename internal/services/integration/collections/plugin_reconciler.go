package collections

import (
	"context"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// PluginReconciler 把 Service.Reconcile 适配为 plugin.CollectionReconciler（固定租户）。
// 放在本包是为了让 plugin 包不依赖服务层；装配见 gateway/bootstrap.go。
type PluginReconciler struct {
	Service  *Service
	TenantID int64
}

// ReconcileCollections 实现 plugin.CollectionReconciler。
func (r PluginReconciler) ReconcileCollections(ctx context.Context, appID, appVersion string, decls []*dc.Collection) error {
	_, err := r.Service.Reconcile(ctx, r.TenantID, appID, appVersion, decls)
	return err
}

// ValidateCollections implements plugin.CollectionValidator (dry-run validation
// without mutating collection definitions).
func (r PluginReconciler) ValidateCollections(ctx context.Context, appID, appVersion string, decls []*dc.Collection) error {
	return r.Service.ValidateReconcile(ctx, r.TenantID, appID, appVersion, decls)
}
