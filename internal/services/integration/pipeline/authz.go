package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginSource 读取应用记录（plugin.PGStore 实现）。
type PluginSource interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

// AccessChecker 复核邮箱的应用启用范围与成员委托（plugin.PGWorkspaceAccessStore 实现）。
type AccessChecker interface {
	IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error)
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
}

// Authorizer 用「当前状态」判定应用能否参与某个管线阶段。每次调用应用之前都要重新判定（含重试），
// 因此撤销批准 / 关闭阶段 / 收回成员委托立即生效。
type Authorizer struct {
	Plugins  PluginSource
	Access   AccessChecker
	Settings SettingsStore
}

// Grant 是一次成功的应用级授权结果。
type Grant struct {
	Record   plugin.PluginRecord
	Settings Settings
}

// stageScopes 返回阶段要求「管理员已批准」的 scope（取自契约描述符，保持单一事实源）。
func stageScopes(stage string) []string {
	var ids []string
	switch stage {
	case StageAfterStore:
		ids = []string{plugingo.ProviderAfterStore}
	case StageRuleExt:
		ids = []string{plugingo.ProviderRuleCondition, plugingo.ProviderRuleAction}
	case StageComposeTemplate:
		ids = []string{plugingo.ProviderComposeTemplate}
	case StageAttachmentScan:
		ids = []string{plugingo.ProviderAttachmentScan}
	case StageArchiveExport:
		ids = []string{plugingo.ProviderArchiveExport}
	}
	var out []string
	for _, id := range ids {
		if d, ok := contracts.BuiltinDescriptors().Lookup(id); ok {
			for _, sc := range d.Scopes {
				if !slices.Contains(out, sc) {
					out = append(out, sc)
				}
			}
		}
	}
	return out
}

// App 判定应用级条件：应用存在、已启用并经运营方批准、是 App Platform 清单、声明了该阶段、
// 管理员启用了该阶段、且阶段需要的 scope 全部被批准。
func (a *Authorizer) App(ctx context.Context, pluginID, stage string) (Grant, error) {
	if a == nil || a.Plugins == nil || a.Settings == nil {
		return Grant{}, fmt.Errorf("%w: authorizer is not configured", ErrNotAuthorized)
	}
	rec, err := a.Plugins.GetPlugin(ctx, pluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return Grant{}, ErrNotAuthorized
	}
	if err != nil {
		return Grant{}, err
	}
	if !rec.Enabled || !rec.ApprovedByOperator || rec.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion {
		return Grant{}, ErrNotAuthorized
	}
	if !slices.Contains(DeclaredStages(rec.Manifest), stage) {
		return Grant{}, ErrNotAuthorized
	}
	for _, sc := range stageScopes(stage) {
		if !slices.Contains(rec.ApprovedScopes, sc) {
			return Grant{}, ErrNotAuthorized
		}
	}
	settings, err := a.Settings.Get(ctx, pluginID)
	if err != nil {
		return Grant{}, err
	}
	if !settings.StageEnabled(stage) {
		return Grant{}, ErrNotAuthorized
	}
	return Grant{Record: rec, Settings: settings}, nil
}

// Mailbox 判定邮箱级条件：应用对该邮箱已启用（可见性范围），且成员授予了 delegated 里的全部 scope。
func (a *Authorizer) Mailbox(ctx context.Context, g Grant, tenantID, mailboxID int64, delegated ...string) error {
	if a == nil || a.Access == nil || tenantID <= 0 || mailboxID <= 0 {
		return ErrNotAuthorized
	}
	enabled, err := a.Access.IsEnabled(ctx, plugin.AppPlugin, g.Record.ID, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrNotAuthorized
	}
	if len(delegated) == 0 {
		return nil
	}
	ok, err := a.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, g.Record.ID, delegated)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotAuthorized
	}
	return nil
}

// Declarations 返回应用在 contract 下声明的条目（id → 原始 JSON）。
func Declarations(m plugin.Manifest, contract string) map[string][]byte {
	out := map[string][]byte{}
	if m.Providers == nil {
		return out
	}
	for _, raw := range m.Providers.Ext[contract] {
		if id, ok := contracts.ExtDeclarationID(raw); ok {
			out[id] = raw
		}
	}
	return out
}
