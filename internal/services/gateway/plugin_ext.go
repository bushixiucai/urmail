package gateway

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 应用扩展 M1-C（core:jobs@1、自定义事件、core:broker@1）在网关的装配。
//
// 业务与授权全部在 internal/services/integration/appext；本文件只负责把它接到网关：
// 一个按连接池记忆的装配单例（PluginCall 处理器、任务调度器、管理员路由共用同一份），
// 以及调度器的启动。装配只依赖平台库连接池，没有连接池（如部分单元测试）时整体跳过。

const defaultPluginHostURL = "http://urmail-plugin-host:18082"

// pluginExt 是 M1-C 的服务装配。
type pluginExt struct {
	jobs     *appext.JobService
	broker   *appext.BrokerService
	runner   *appext.JobRunner
	events   *appext.EventAuthorizer
	bindings appext.BindingStore
	activity appext.ActivityRecorder
	// reminders 是声明式应用提醒（EX-27）的扫描器：把即将到点的提醒经 core:jobs@1 排队；
	// 执行由 runner 路由给 declarative.JobExecutor（local.* 走核心内执行，其余转给插件宿主）。
	reminders *declarative.Scheduler
}

var (
	pluginExtMu     sync.Mutex
	pluginExtByPool = map[*pgxpool.Pool]*pluginExt{}
)

// pluginExtFor 返回 pool 对应的装配单例；pool 为 nil 时返回 nil。
func pluginExtFor(pool *pgxpool.Pool, logger *zap.Logger) *pluginExt {
	if pool == nil {
		return nil
	}
	pluginExtMu.Lock()
	defer pluginExtMu.Unlock()
	if ext, ok := pluginExtByPool[pool]; ok {
		return ext
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	hostURL := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_HOST_URL"))
	if hostURL == "" {
		hostURL = defaultPluginHostURL
	}
	host := &appext.HostClient{BaseURL: hostURL, ControlSecret: pluginsecret.HostControl(os.Getenv, nil), HTTP: &http.Client{}}
	plugins := plugin.NewPGStore(pool)
	access := plugin.NewPGWorkspaceAccessStore(pool)
	jobStore := appext.NewPGJobStore(pool)
	bindings := appext.NewPGBindingStore(pool)
	activity := &appext.PGActivityRecorder{Pool: pool, OnError: func(err error) {
		logger.Warn("plugin broker activity record failed", zap.Error(err))
	}}
	platform := &db.Pool{Pool: pool}
	jobs := &appext.JobService{Store: jobStore, Plugins: plugins, Access: access}
	// 声明式应用没有插件宿主：local.* 的任务在核心内执行，其余任务照旧交给宿主。
	var jobHost appext.JobExecutor = host
	if rr := declarative.NewPGReminderRunner(platform); rr != nil {
		jobHost = &declarative.JobExecutor{Fallback: host, Runner: rr}
	}
	ext := &pluginExt{
		jobs: jobs,
		reminders: &declarative.Scheduler{
			Apps: plugins, Scanner: collectionsvc.NewService(pool), Jobs: jobs,
			Directory: declarative.NewPGDirectory(pool), Logger: logger.Named("declarative-reminders"),
			Paused: config.RestoreQuarantined,
		},
		broker: &appext.BrokerService{
			Plugins: plugins, Access: access, Bindings: bindings, Host: host,
			Events: &appext.PGEventPublisher{Pool: pool}, Activity: activity, Breaker: &appext.Breaker{},
		},
		runner: &appext.JobRunner{
			Store: jobStore, Plugins: plugins, Access: access, Host: jobHost, Activity: activity,
			Logger: logger.Named("plugin-jobs"), Paused: config.RestoreQuarantined,
		},
		events:   &appext.EventAuthorizer{Plugins: plugins, Access: access},
		bindings: bindings,
		activity: activity,
	}
	pluginExtByPool[pool] = ext
	return ext
}

// startPluginExt 启动任务调度器（多个网关实例并行安全：认领用 FOR UPDATE SKIP LOCKED）。
func (s *Service) startPluginExt(ctx context.Context) {
	if s == nil || s.openAPI == nil || s.openAPI.PluginExt == nil || s.openAPI.PluginExt.runner == nil {
		return
	}
	go s.openAPI.PluginExt.runner.Run(ctx)
	if sch := s.openAPI.PluginExt.reminders; sch != nil {
		go sch.Run(ctx)
	}
}
