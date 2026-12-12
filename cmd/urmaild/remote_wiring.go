package main

import (
	"context"
	"os"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/integration/mcptools"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
)

// m3Runtime 汇总 M3 的运行时组件：远程 Provider、MCP 应用工具及其确认存储。
type m3Runtime struct {
	Remote        *remote.Service
	MCPTools      *mcptools.Provider
	Confirmations *mcptools.ConfirmStore
}

// platformPluginSource 以平台作用域读取应用记录（remote.PluginSource / mcptools.PluginSource）。
type platformPluginSource struct{ store *plugin.PGStore }

func (s platformPluginSource) scoped(ctx context.Context) context.Context {
	return isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
}

func (s platformPluginSource) GetPlugin(ctx context.Context, id string) (plugin.PluginRecord, error) {
	return s.store.GetPlugin(s.scoped(ctx), id)
}

func (s platformPluginSource) ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error) {
	return s.store.ListPlugins(s.scoped(ctx))
}

// buildM3Runtime 构造 M3 运行时并安装进程级远程调度器。
//
// 签名私钥必须经主密钥加密落库，因此没有主密钥（仅开发模式可能发生）时不启用远程 Provider；
// 回调令牌密钥由主密钥派生（带用途标签），多实例共享同一主密钥即共享同一令牌密钥。
func buildM3Runtime(platformPool *db.Pool, secretBox handlers.SecretsBox, baseURL string, logger *zap.Logger) *m3Runtime {
	rt := &m3Runtime{}
	pool := platformPool.Pool
	source := platformPluginSource{store: plugin.NewPGStore(pool)}
	rt.Confirmations = mcptools.NewConfirmStore(pool)

	if box, ok := secretBox.(*secrets.Box); ok && box != nil {
		if tokens, err := remote.NewTokenSigner(box.DeriveKey("plugin-remote-token-v1")); err == nil {
			store := remote.NewStore(pool)
			rt.Remote = remote.New(remote.Config{
				Store:       store,
				Keys:        remote.NewKeyManager(store, box),
				Plugins:     source,
				Tokens:      tokens,
				CallbackURL: baseURL + "/api/plugin/v1/call",
				Audit:       handlers.PluginRemoteAuditFunc(platformPool),
			})
			plugin.SetRemoteDispatcher(rt.Remote)
		} else {
			logger.Warn("remote provider disabled: cannot derive token secret", zap.Error(err))
		}
	} else {
		logger.Warn("remote provider disabled: no master key available")
	}

	rt.MCPTools = mcptools.New(mcptools.Config{
		Plugins:       source,
		Access:        plugin.NewPGWorkspaceAccessStore(pool),
		Caller:        plugin.ProviderClient{BaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginsecret.HostControl(os.Getenv, nil)},
		Confirmations: rt.Confirmations,
		Audit:         handlers.MCPToolAuditFunc(platformPool),
	})
	return rt
}

// runConfirmationPurge 每小时清理过期的 MCP 确认记录（含参数明文）。
func (rt *m3Runtime) runConfirmationPurge(ctx context.Context, logger *zap.Logger) {
	if rt == nil || rt.Confirmations == nil {
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := rt.Confirmations.Purge(ctx, time.Now()); err != nil {
				logger.Warn("purge mcp tool confirmations", zap.Error(err))
			}
		}
	}
}
