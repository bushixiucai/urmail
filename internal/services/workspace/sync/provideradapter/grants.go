package provideradapter

import (
	"context"
	"errors"
	"slices"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 授权层的哨兵错误。适配器把它们统一折算成 synctypes.ErrSourceForbidden / ErrTemporary，
// 绝不把它们（或其中的应用 / 邮箱信息）当成提供方的回答。
var (
	// ErrGrantRevoked 表示应用已不再被允许代该邮箱访问这个来源（撤权、移出启用范围、清单不再声明、写 scope 失效）。
	ErrGrantRevoked = errors.New("provideradapter: grant revoked")
	// ErrSafeMode 表示核心处于安全模式（恢复模式）：不得调用任何应用代码。
	ErrSafeMode = errors.New("provideradapter: safe mode is active")
	// ErrExportMissing 表示提供方没有实现 on_source_sync（EXPORT_MISSING）：视为未声明该能力。
	ErrExportMissing = errors.New("provideradapter: provider export missing")
)

// Binding 是一条链路到提供方声明的解析结果：哪个应用、哪个来源、哪条同步声明。
type Binding struct {
	PluginID string
	SourceID string
	Kind     synctypes.Kind
	Contract string
	Decl     plugingo.SourceSyncDecl
}

// GrantChecker 在每次调用前后复核授权（设计 §10：四层 AND 中的 L2 应用层 + 来源绑定）。
// 实现必须每次都读取最新状态（撤权后的下一次调用被拒），不得缓存授权结论。
type GrantChecker interface {
	// Resolve 把链路的 provider://<plugin_id>/<source_id> 解析为清单里的同步声明
	// （source_id 必须与声明的 source_id 精确相等，防止声明被改指到别的来源）。
	Resolve(ctx context.Context, owner synctypes.Owner, kind synctypes.Kind, pluginID, sourceID string) (Binding, error)
	// Check 复核授权；write=true 时（upsert / delete）另需成员对写 scope 的委托。
	Check(ctx context.Context, owner synctypes.Owner, b Binding, write bool) error
}

// SyncContract 返回 kind 对应的同步契约与读 / 写 scope。
func SyncContract(kind synctypes.Kind) (contract, readScope, writeScope string) {
	if kind == synctypes.KindContacts {
		return plugingo.ProviderContactsSync, "source.contacts:read", plugingo.ScopeSourceContactsWrite
	}
	return plugingo.ProviderCalendarSync, "source.calendar:read", plugingo.ScopeSourceCalendarWrite
}

// PGGrants 是基于 PostgreSQL 的 GrantChecker（与 davsource.providerAllowed、engine 的写授权判定同源）。
type PGGrants struct {
	Pool *db.Pool
}

var _ GrantChecker = PGGrants{}

func (g PGGrants) store() *plugin.PGStore { return plugin.NewPGStore(g.Pool.Pool) }

// Resolve 实现 GrantChecker。
func (g PGGrants) Resolve(ctx context.Context, _ synctypes.Owner, kind synctypes.Kind, pluginID, sourceID string) (Binding, error) {
	if g.Pool == nil {
		return Binding{}, db.ErrNilPool
	}
	rec, err := g.store().GetPlugin(ctx, pluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return Binding{}, ErrGrantRevoked
	}
	if err != nil {
		return Binding{}, err
	}
	return resolveBinding(rec, kind, sourceID)
}

func resolveBinding(rec plugin.PluginRecord, kind synctypes.Kind, sourceID string) (Binding, error) {
	contract, _, _ := SyncContract(kind)
	if rec.Manifest.Providers == nil {
		return Binding{}, ErrGrantRevoked
	}
	for _, d := range rec.Manifest.Providers.SyncDecls(contract) {
		if d.SourceID != sourceID {
			continue
		}
		// 来源本身也必须仍在同清单同 kind 的 providers.sources[] 里。
		if !slices.ContainsFunc(rec.Manifest.Providers.Sources, func(s contracts.SourceProvider) bool {
			return s.ID == sourceID && s.Kind == string(kind)
		}) || !rec.Manifest.Providers.Declares(contract, d.ID) {
			return Binding{}, ErrGrantRevoked
		}
		return Binding{PluginID: rec.ID, SourceID: sourceID, Kind: kind, Contract: contract, Decl: d}, nil
	}
	return Binding{}, ErrGrantRevoked
}

// Check 实现 GrantChecker。
func (g PGGrants) Check(ctx context.Context, owner synctypes.Owner, b Binding, write bool) error {
	if g.Pool == nil {
		return db.ErrNilPool
	}
	rec, err := g.store().GetPlugin(ctx, b.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return ErrGrantRevoked
	}
	if err != nil {
		return err
	}
	cur, err := resolveBinding(rec, b.Kind, b.SourceID)
	if err != nil {
		return err
	}
	// 声明被改指 / 换 id：本次调用对象已不是当初授权的那条声明。
	if cur.Decl.ID != b.Decl.ID {
		return ErrGrantRevoked
	}
	_, readScope, writeScope := SyncContract(b.Kind)
	if !rec.ApprovedByOperator || !rec.Enabled ||
		!slices.Contains(rec.ApprovedScopes, readScope) || !slices.Contains(rec.Manifest.DelegatedScopes, readScope) ||
		!slices.Contains(rec.ApprovedScopes, writeScope) || !slices.Contains(rec.Manifest.DelegatedScopes, writeScope) {
		return ErrGrantRevoked
	}
	access := plugin.NewPGWorkspaceAccessStore(g.Pool.Pool)
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrGrantRevoked
	}
	scopes := []string{readScope}
	if write {
		scopes = append(scopes, writeScope)
	}
	ok, err := access.HasDelegatedScopes(ctx, owner.TenantID, owner.MailboxID, rec.ID, scopes)
	if err != nil {
		return err
	}
	if !ok {
		return ErrGrantRevoked
	}
	return nil
}

// PGSafeMode 返回读取 ops.recovery_mode_state 的安全模式探针（与插件宿主 / 扩展恢复同一事实来源）。
func PGSafeMode(pool *db.Pool) func(ctx context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		if pool == nil {
			return false, db.ErrNilPool
		}
		ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
		var active bool
		err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT active FROM ops.recovery_mode_state WHERE id = 1), false)`).Scan(&active)
		return active, err
	}
}
