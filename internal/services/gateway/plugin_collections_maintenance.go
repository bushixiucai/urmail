package gateway

import (
	"context"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/config"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
)

// 集合维护调度（M1-E，EX-13）：每日执行一次 PurgeExpired——物理清除超过保留期（soft_delete_days）的
// 软删除记录，并清理过期的幂等账本。
//
// 失败只记日志、等待下一个周期，绝不阻塞网关其它后台任务；多个网关实例并行执行是安全的
// （PurgeExpired 幂等，按批删除，重复删除同一批行只会让后到者空操作）。
const (
	collectionMaintenanceInterval = 24 * time.Hour
	// 启动后延迟首次执行，避开启动期的迁移 / reconcile / 回填高峰。
	collectionMaintenanceInitialDelay = 10 * time.Minute
)

// collectionPurger 是维护任务需要的最小服务接口（*collectionsvc.Service 满足）。
type collectionPurger interface {
	PurgeExpired(ctx context.Context) (int64, error)
}

var _ collectionPurger = (*collectionsvc.Service)(nil)

// runCollectionMaintenance 阻塞运行直到 ctx 取消。paused 返回 true（如恢复隔离期）时跳过本轮。
func runCollectionMaintenance(ctx context.Context, svc collectionPurger, logger *zap.Logger, initialDelay, interval time.Duration, paused func() bool) {
	if svc == nil {
		return
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	timer := time.NewTimer(initialDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if paused == nil || !paused() {
			runCollectionMaintenanceOnce(ctx, svc, logger)
		}
		timer.Reset(interval)
	}
}

func runCollectionMaintenanceOnce(ctx context.Context, svc collectionPurger, logger *zap.Logger) {
	defer func() {
		// 维护任务的 panic 不得拖垮网关进程。
		if rec := recover(); rec != nil {
			logger.Error("collection retention purge panicked", zap.Any("panic", rec))
		}
	}()
	purgeCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	n, err := svc.PurgeExpired(purgeCtx)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("collection retention purge failed", zap.Int64("purged", n), zap.Error(err))
		}
		return
	}
	if n > 0 {
		logger.Info("collection retention purge completed", zap.Int64("purged", n))
	}
}

// startCollectionMaintenance 在网关后台启动集合维护调度（没有平台库连接池时跳过）。
func (s *Service) startCollectionMaintenance(ctx context.Context) {
	if s == nil || s.platformPool == nil {
		return
	}
	go runCollectionMaintenance(ctx, collectionsvc.NewService(s.platformPool), s.logger.Named("collections"),
		collectionMaintenanceInitialDelay, collectionMaintenanceInterval, config.RestoreQuarantined)
}
