package api

import "testing"

// 路由注册冒烟（成员路由；管理员路由挂在需要 PlatformPool 的控制台分组上，由 handler 层测试覆盖）：参数名冲突会在 New 时 panic；这里同时确认 M5-T2 的同步路由都已挂载。
func TestSyncRoutesRegistered(t *testing.T) {
	engine := New(Options{DevMode: true})
	have := map[string]bool{}
	for _, r := range engine.Routes() {
		have[r.Method+" "+r.Path] = true
	}
	for _, want := range []string{
		"PATCH /api/v1/workspace/dav-sources/:id/sync",
		"POST /api/v1/workspace/dav-sources/:id/sync/run",
		"POST /api/v1/workspace/dav-sources/:id/sync/pause",
		"POST /api/v1/workspace/dav-sources/:id/sync/resume",
		"GET /api/v1/workspace/sync/issues",
		"POST /api/v1/workspace/sync/issues/:id/:action",
		"POST /api/v1/workspace/sync/outbox/:id/undo",
	} {
		if !have[want] {
			t.Errorf("route not registered: %s", want)
		}
	}
}
