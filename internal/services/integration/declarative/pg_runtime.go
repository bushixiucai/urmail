package declarative

import (
	"errors"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// 以平台库连接池装配运行时。HTTP 处理器（成员数据面）与网关（提醒执行器）共用，避免两处各拼一份。

// NewPGRuntime 装配成员数据面运行时。pool 为空时返回错误。
func NewPGRuntime(platform *db.Pool) (*Runtime, error) {
	if platform == nil || platform.Pool == nil {
		return nil, errors.New("declarative: platform pool is required")
	}
	pool := platform.Pool
	orgStore := org.NewPGStore(pool)
	orgSvc, err := org.NewService(orgStore)
	if err != nil {
		return nil, err
	}
	plugins := plugin.NewPGStore(pool)
	access := plugin.NewPGWorkspaceAccessStore(pool)
	ws := pluginapi.New(pluginapi.Deps{
		Apps:      pluginapi.PluginAppDirectory{Plugins: plugins},
		Access:    access,
		Mailboxes: pluginapi.NewPGMailboxDirectory(pool),
		Grants:    pluginapi.NewPGGrantStore(pool),
		Idem:      pluginapi.NewPGIdempotencyStore(pool),
		Audit:     &pluginapi.PGAuditSink{Pool: pool},
		Workspace: workspace.NewService(workspace.NewPGStore(pool)),
		Org:       orgSvc,
		OrgStore:  orgStore,
		Scoper:    platform,
	})
	return &Runtime{
		Plugins:     plugins,
		Access:      access,
		Collections: collectionsvc.NewService(pool),
		Workspace:   ws,
		Notifier:    workspace.Notifications{Pool: platform, Access: access},
		Directory:   NewPGDirectory(pool),
		Audit:       &pluginapi.PGAuditSink{Pool: pool},
	}, nil
}

// NewPGReminderRunner 装配提醒执行器（运行期复核用）。
func NewPGReminderRunner(platform *db.Pool) *ReminderRunner {
	if platform == nil || platform.Pool == nil {
		return nil
	}
	pool := platform.Pool
	access := plugin.NewPGWorkspaceAccessStore(pool)
	return &ReminderRunner{
		Plugins:     plugin.NewPGStore(pool),
		Collections: collectionsvc.NewService(pool),
		Notifier:    workspace.Notifications{Pool: platform, Access: access},
		Directory:   NewPGDirectory(pool),
	}
}
