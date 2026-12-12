// Package pluginops 向插件宿主进程（cmd/urmail-plugin-host）登记 core:workspace@1 的转发 op。
//
// 宿主进程只负责把 host_call 转发给网关，因此只需要 op 名与 ReadOnly（决定同步钩子放行与
// request_id 要求）；真正的授权与业务在网关侧的 pluginapi。本包刻意不依赖 pluginapi
// （避免宿主二进制链接工作台服务层），表项由 pluginapi 的测试保证与实际 op 表一致。
package pluginops

import (
	"github.com/bushixiucai/urmail/internal/pluginhost"
)

// ServicePrefix 是应用服务主体（只读）变体的 op 前缀，见 gateway/plugin_workspace.go。
const ServicePrefix = "service."

// Ops 是成员委托 / 应用发起可用的全部 op（name → ReadOnly）。
var Ops = map[string]bool{
	"tasks.list":             true,
	"tasks.get":              true,
	"tasks.create":           false,
	"tasks.update":           false,
	"tasks.delete":           false,
	"tasks.create_batch":     false,
	"notes.spaces.list":      true,
	"notes.list":             true,
	"notes.get":              true,
	"notes.create":           false,
	"notes.update":           false,
	"notes.delete":           false,
	"calendar.events.list":   true,
	"calendar.events.get":    true,
	"calendar.events.create": false,
	"calendar.events.update": false,
	"calendar.events.delete": false,
	"contacts.list":          true,
	"contacts.get":           true,
	"contacts.create":        false,
	"contacts.update":        false,
	"contacts.delete":        false,
	"contacts.create_batch":  false,
	"directory.people.list":  true,
	"directory.people.get":   true,
}

// All 返回要登记的转发 op：Ops 加上只读 op 的 service.* 变体。
func All() map[string]pluginhost.HostCallOpMeta {
	out := make(map[string]pluginhost.HostCallOpMeta, len(Ops)*2)
	for name, readOnly := range Ops {
		out[name] = pluginhost.HostCallOpMeta{ReadOnly: readOnly}
		if readOnly {
			out[ServicePrefix+name] = pluginhost.HostCallOpMeta{ReadOnly: true}
		}
	}
	return out
}

func init() {
	pluginhost.RegisterForwardedOps(pluginhost.HostCapWorkspace, All())
}
