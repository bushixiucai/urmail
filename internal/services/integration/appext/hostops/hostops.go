// Package hostops 向插件宿主进程（cmd/urmail-plugin-host）登记 core:jobs@1 与 core:broker@1 的转发 op。
//
// 宿主进程只负责把 host_call 转发给网关，因此只需要 op 名与 ReadOnly（决定同步钩子放行与
// request_id 要求）；授权与业务全在网关侧的 appext。本包刻意不依赖 appext（避免宿主二进制链接
// 业务层）；表项与网关处理器 Op() 的一致性由 gateway 的测试保证。
package hostops

import "github.com/bushixiucai/urmail/internal/pluginhost"

// JobsOps 是 core:jobs@1 的 op（name → ReadOnly）。
var JobsOps = map[string]bool{
	"enqueue": false,
	"cancel":  false,
	"list":    true,
	"status":  true,
}

// BrokerOps 是 core:broker@1 的 op（name → ReadOnly）。call 可能有副作用，按写 op 处理（必须带 request_id）。
var BrokerOps = map[string]bool{
	"call":          false,
	"publish":       false,
	"list_bindings": true,
}

func metas(ops map[string]bool) map[string]pluginhost.HostCallOpMeta {
	out := make(map[string]pluginhost.HostCallOpMeta, len(ops))
	for name, readOnly := range ops {
		out[name] = pluginhost.HostCallOpMeta{ReadOnly: readOnly}
	}
	return out
}

func init() {
	pluginhost.RegisterForwardedOps(pluginhost.HostCapJobs, metas(JobsOps))
	pluginhost.RegisterForwardedOps(pluginhost.HostCapBroker, metas(BrokerOps))
}
