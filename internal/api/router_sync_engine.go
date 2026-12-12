package api

import (
	syncengine "github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
)

// bindSyncEngineGate 把调度确认服务（M5 T2b）接入同步引擎的调度闸。
// 引擎由 urmaild 先行构造（LateGate）；调度服务不可用（nil）时引擎保持保守的 NoopGate 语义。
func bindSyncEngineGate(eng *syncengine.Engine, svc *sched.Service) {
	if eng == nil || svc == nil {
		return
	}
	eng.SetGate(sched.NewGate(svc))
}
