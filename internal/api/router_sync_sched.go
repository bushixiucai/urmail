package api

import (
	"context"
	"errors"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/telemetry"
)

// newSyncSchedService 组装 M5 T2b 的调度确认服务（单行接入点，见 router.go）。
//
// 收件人哈希的盐由实例级秘密派生（pluginHostControlSecret，与 ical 补丁器同源）；没有该秘密时返回 nil，
// 此时被可写链路覆盖的日历上，所有触达他人的写入只会被数据库守卫拒绝（428 / 403 / 423），不会静默放行。
// client 模式的 iMIP 发送复用既有 webmail.Submitter；口令取自随计划保存的加密凭据（发送完成或撤销后擦除）。
func newSyncSchedService(opts Options, native *handlers.MailboxNativeHandler) *sched.Service {
	if opts.PlatformPool == nil || native == nil {
		return nil
	}
	secret := pluginHostControlSecret(opts)
	if secret == "" {
		return nil
	}
	saltFor := sched.SaltFunc(secret) // 与 T3a 补丁器共用的派生约定（见 sched/salt.go）
	svc := &sched.Service{
		Pool:     opts.PlatformPool,
		Salt:     saltFor(0),
		SaltFor:  saltFor,
		MaySend:  native.MaySend,
		Observer: telemetry.SyncSchedMetrics{},
	}
	if native.Submitter != nil {
		svc.Sender = sched.SubmitterSender{
			Submitter: native.Submitter,
			Open: func(_ context.Context, _ synctypes.Owner, sealed string) (string, error) {
				if sealed == "" || opts.Secrets == nil {
					return "", errors.New("no sealed iMIP credential")
				}
				return opts.Secrets.DecryptString(sealed)
			},
		}
	}
	return svc
}
