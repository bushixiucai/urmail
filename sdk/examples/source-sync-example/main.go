//go:build wasip1

// source-sync-example 是 urMail 可写来源（M5，source.calendar.sync@1 / source.contacts.sync@1）的最小参考提供方。
//
// 它在内存里维护每个邮箱的一份日历 / 通讯录，用来：
//   - 演示提供方需要实现的五个操作（describe / changes / fetch / upsert / delete）；
//   - 通过 `urmailctl provider conformance --package` 的一致性校验；
//   - 作为核心 PG 集成测试里的 WASM 夹具。
//
// 生产提供方应把 MemorySourceSync 换成自己的后端（保持协议语义不变）。
// 构建：GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
package main

import (
	"encoding/json"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// 同一模块同时声明日历与通讯录两个可写来源；各自一份独立的内存存储。
var (
	calendar = plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{
		AccountHint: "example calendar",
		Scheduling:  &plugingo.SourceSyncScheduling{Mode: "none"},
	})
	contacts = plugingo.NewMemorySourceSync(plugingo.MemorySourceSyncConfig{AccountHint: "example contacts"})
)

//go:wasmexport on_source_sync
func onSourceSync() int32 {
	var req plugingo.ProviderRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.ProviderResponse{Error: plugingo.SourceSyncErrRejected})
	}
	h := plugingo.SourceSyncHandler(calendar)
	if req.Contract == plugingo.ProviderContactsSync {
		h = contacts
	}
	return plugingo.OutputJSON(plugingo.HandleSourceSync(req, h))
}

// on_source 是只读镜像契约（source.calendar@1 / source.contacts@1）的快照导出：
// 可写来源的 source_id 引用同一清单 providers.sources[] 里的来源声明，因此清单要求这个导出存在。
// 返回完整列表（complete=true），与 on_source_sync 读到的是同一份数据。
//
//go:wasmexport on_source
func onSource() int32 {
	var req plugingo.ProviderRequest
	if err := plugingo.InputJSON(&req); err != nil || req.Operation != "snapshot" {
		return plugingo.OutputJSON(plugingo.ProviderResponse{Error: "INVALID_PARAMS"})
	}
	var store *plugingo.MemorySourceSync
	switch req.Contract {
	case plugingo.ProviderCalendarSource:
		store = calendar
	case plugingo.ProviderContactsSource:
		store = contacts
	default:
		return plugingo.OutputJSON(plugingo.ProviderResponse{Error: "SOURCE_FORBIDDEN"})
	}
	items := make([]map[string]string, 0)
	for _, it := range store.Snapshot(req.MailboxID) {
		if len(items) == plugingo.SourceSyncMaxChangesLimit {
			return plugingo.OutputJSON(plugingo.ProviderResponse{Error: "TOO_LARGE"})
		}
		items = append(items, map[string]string{"key": it.Key, "content": it.Content})
	}
	data, _ := json.Marshal(map[string]any{"complete": true, "items": items})
	return plugingo.OutputJSON(plugingo.ProviderResponse{OK: true, Data: data})
}

func main() {}
