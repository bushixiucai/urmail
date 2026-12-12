package plugin

import (
	"context"
	"fmt"

	"github.com/bushixiucai/urmail/internal/domain/collections"
)

// 声明式集合（core:collections@1，EX-12 / EX-13）与应用生命周期的衔接。
//
// 清单里的 collections[] 在应用「变为可运行」的时刻与集合定义表对账：启用、从不兼容状态恢复、
// 回滚到旧版本、原地升级。对账失败（例如破坏性 schema 变更、槽位超限）会拒绝该次操作并返回
// 清晰的错误，避免运行中的应用对着不匹配的存储。卸载 / 停用不触碰数据：数据只由显式清除接口
// 在超级管理员 + Step-Up 下删除。

// CollectionReconciler 把清单声明的集合与存储对账。实现在 internal/services/integration/collections
// （本包不依赖它，避免循环依赖与不必要的链接）。
type CollectionReconciler interface {
	// ReconcileCollections 让 appID 的集合与 decls 一致；decls 为空表示应用不再声明任何集合
	// （已有集合标记为 retired，数据保留）。
	ReconcileCollections(ctx context.Context, appID, appVersion string, decls []*collections.Collection) error
}

// CollectionValidator is an optional interface implemented by CollectionReconciler
// to validate collection schema compatibility before mutating plugin state.
type CollectionValidator interface {
	ValidateCollections(ctx context.Context, appID, appVersion string, decls []*collections.Collection) error
}

// validateOrReconcileCollections runs before plugin state is persisted.
//
// When the reconciler supports dry-run validation (CollectionValidator) it only
// validates; the caller then reconciles after its state change commits, so a
// failed install, rollback or activation race never mutates collection
// definitions. A reconciler without that support keeps the original contract
// and reconciles up front, in which case the caller must not reconcile again.
// The bool reports whether the definitions were already reconciled.
func (s *Service) validateOrReconcileCollections(ctx context.Context, m Manifest) (bool, error) {
	if s == nil || s.collectionReconciler == nil {
		return false, nil
	}
	decls, err := m.ParsedCollections()
	if err != nil {
		return false, err
	}
	if v, ok := s.collectionReconciler.(CollectionValidator); ok {
		if err := v.ValidateCollections(ctx, m.ID, m.Version, decls); err != nil {
			return false, fmt.Errorf("plugin %q: collections: %w", m.ID, err)
		}
		return false, nil
	}
	if err := s.collectionReconciler.ReconcileCollections(ctx, m.ID, m.Version, decls); err != nil {
		return false, fmt.Errorf("plugin %q: collections: %w", m.ID, err)
	}
	return true, nil
}

// SetCollectionReconciler 注册集合对账器；为空（默认）时不做任何对账，三个官方应用与既有行为不变。
func (s *Service) SetCollectionReconciler(r CollectionReconciler) {
	if s == nil {
		return
	}
	s.collectionReconciler = r
}

// reconcileCollections 对账一份清单的集合声明。
func (s *Service) reconcileCollections(ctx context.Context, m Manifest) error {
	if s == nil || s.collectionReconciler == nil {
		return nil
	}
	decls, err := m.ParsedCollections()
	if err != nil {
		return err
	}
	if err := s.collectionReconciler.ReconcileCollections(ctx, m.ID, m.Version, decls); err != nil {
		return fmt.Errorf("plugin %q: collections: %w", m.ID, err)
	}
	return nil
}

// ReconcileEnabledCollections 在启动时为所有已启用且声明了集合的应用补做对账（幂等）。
// 覆盖没有经过上述生命周期入口的版本切换（如自动升级）与「对账之后崩溃」的恢复。
// 单个应用失败只记入返回的 errors，不影响其它应用。
func (s *Service) ReconcileEnabledCollections(ctx context.Context) []error {
	if s == nil || s.collectionReconciler == nil {
		return nil
	}
	all, err := s.store.ListPlugins(ctx)
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, p := range all {
		if !p.Enabled || len(p.Manifest.Collections) == 0 {
			continue
		}
		if err := s.reconcileCollections(ctx, p.Manifest); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
