package plugin

import (
	"context"
	"slices"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 服务端注册表快照（EX-29）：由已安装应用的清单声明生成 contracts.ExtensionSnapshot。
// 契约注册表本身保持纯函数，这里只负责把「安装现场」的事实作为显式参数交给
// contracts.CurrentContracts；快照取不到时降级为仅内建契约（不会比含快照的评估更严格）。

var _ contracts.SnapshotProvider = (*Service)(nil)

// SnapshotFromRecords 从已安装应用生成快照：每个应用的 events_published 与 cap: provides
// 作为其命名空间内的自定义事件 / 能力，所有已安装应用 ID 进入 Apps（其清单对自己的命名空间权威）。
// 不合法的声明（理论上已被 ParseManifest 拒绝；存量脏数据）被跳过，不会进入快照。
func SnapshotFromRecords(records []PluginRecord) contracts.ExtensionSnapshot {
	snap := contracts.ExtensionSnapshot{}
	for _, rec := range records {
		id := rec.ID
		if id == "" {
			id = rec.Manifest.ID
		}
		if id == "" {
			continue
		}
		snap.Apps = append(snap.Apps, id)
		for _, ev := range rec.Manifest.EventsPublished {
			eventID, err := contracts.ResolvePublishedEventID(id, ev)
			if err != nil {
				continue
			}
			snap.Events = append(snap.Events, contracts.ExtensionEvent{
				ID: eventID, Owner: id, Subject: ev.Subject, Schema: slices.Clone(ev.Schema), State: contracts.StateActive,
			})
		}
		for _, provided := range rec.Manifest.Provides {
			if contracts.HasCapabilityNamespace(provided, id) {
				snap.Capabilities = append(snap.Capabilities, contracts.ExtensionCapability{ID: provided, Owner: id, State: contracts.StateActive})
			}
		}
	}
	return snap
}

// ExtensionSnapshot 实现 contracts.SnapshotProvider（基于已安装应用的声明）。
func (s *Service) ExtensionSnapshot(ctx context.Context) (contracts.ExtensionSnapshot, error) {
	if s == nil || s.store == nil {
		return contracts.ExtensionSnapshot{}, ErrNilStore
	}
	records, err := s.store.ListPlugins(ctx)
	if err != nil {
		return contracts.ExtensionSnapshot{}, err
	}
	return SnapshotFromRecords(records), nil
}

// CoreContractsCtx 返回含注册表快照的核心契约（服务端安装 / 启用 / 回滚 / 恢复评估使用）。
// 取快照失败时降级为仅内建契约（等同 CoreContracts）。
func (s *Service) CoreContractsCtx(ctx context.Context) contracts.CoreContracts {
	return s.ContractsFor(ctx, s.configuredCoreVersion())
}

// ContractsFor 返回指定核心版本、含快照的契约；s 为 nil 或取快照失败时降级为仅内建契约。
func (s *Service) ContractsFor(ctx context.Context, coreVersion string) contracts.CoreContracts {
	version := contracts.NormalizeCoreVersion(coreVersion)
	if s == nil {
		return contracts.CurrentCoreContracts(version)
	}
	// 降级是有意的：仅内建评估不会比含快照评估更严格，错误不应阻断安装 / 启动。
	core, _ := contracts.FromProvider(ctx, version, s)
	return core
}

func (s *Service) configuredCoreVersion() string {
	if s == nil {
		return ""
	}
	return s.coreVersion
}

// 评估口径标注（EX-29）。
const (
	// EvaluationBasisBuiltinLowerBound 表示只使用内建契约的「下限评估」（离线 CLI 的口径）。
	EvaluationBasisBuiltinLowerBound = "builtin_lower_bound"
	// EvaluationBasisWithSnapshot 表示叠加了已安装应用声明的注册表快照。
	EvaluationBasisWithSnapshot = "with_snapshot"
)

// EvaluationBasisFor 返回评估所用契约的口径标注。
func EvaluationBasisFor(core contracts.CoreContracts) string {
	if core.Extension == nil {
		return EvaluationBasisBuiltinLowerBound
	}
	return EvaluationBasisWithSnapshot
}
