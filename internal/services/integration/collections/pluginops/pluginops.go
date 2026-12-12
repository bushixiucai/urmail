// Package pluginops 向插件宿主进程（cmd/urmail-plugin-host）登记 core:collections@1 的转发 op。
//
// 宿主进程只负责把 host_call 转发给网关，因此只需要 op 名与 ReadOnly（决定同步钩子放行与
// request_id 要求）；真正的授权与业务在网关侧的集合服务。本包刻意不依赖服务层
// （避免宿主二进制链接数据库代码），表项由网关测试保证与实际 op 表一致。
package pluginops

import "github.com/bushixiucai/urmail/internal/pluginhost"

// Ops 是 core:collections@1 的全部 op（name → ReadOnly）。
var Ops = map[string]bool{
	"describe":  true,
	"get":       true,
	"query":     true,
	"count":     true,
	"aggregate": true,
	"insert":    false,
	"update":    false,
	"delete":    false,
}

// All 返回要登记的转发 op。
func All() map[string]pluginhost.HostCallOpMeta {
	out := make(map[string]pluginhost.HostCallOpMeta, len(Ops))
	for name, readOnly := range Ops {
		out[name] = pluginhost.HostCallOpMeta{ReadOnly: readOnly}
	}
	return out
}

func init() {
	pluginhost.RegisterForwardedOps(pluginhost.HostCapCollections, All())
}
