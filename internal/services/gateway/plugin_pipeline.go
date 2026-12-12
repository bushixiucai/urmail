package gateway

import (
	"context"
	"os"
	"strings"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
)

// startPipeline 启动 M4 邮件管线的后台 worker：after_store / 规则 / 附件扫描任务与归档导出作业。
// 多个网关实例并行安全（SKIP LOCKED + 租约）；备份恢复隔离期暂停调度。
func (s *Service) startPipeline(ctx context.Context) {
	if s == nil || s.platformPool == nil {
		return
	}
	hostURL := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_HOST_URL"))
	if hostURL == "" {
		hostURL = defaultPluginHostURL
	}
	svc := pipeline.NewRuntimeService(s.platformPool, pipeline.RuntimeConfig{
		HostURL:       hostURL,
		ControlSecret: pluginsecret.HostControl(os.Getenv, nil),
		Mail:          s.pipelineMail,
		Logger:        s.logger.Named("mail-pipeline"),
	})
	go svc.Worker(config.RestoreQuarantined).Run(ctx)
	go (&pipeline.ExportRunner{S: svc, Paused: config.RestoreQuarantined}).Run(ctx)
}
