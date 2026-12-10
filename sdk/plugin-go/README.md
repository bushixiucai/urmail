# `github.com/urApps-app/urmail/sdk/plugin-go`

面向 urMail `.urplug` 插件的 Go `wasip1` PDK，运行于 `urmail-plugin-host` 的 WASM 沙箱。

> 完整契约（Plugin Manifest v4、`/_plugin/<id>/…` 路由、Hook 模型、前端 ESM、打包与发布）见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)。本文只给出这个 Go 包本身的最小用法。

## 依赖

- Go 1.24+
- `urmailctl`（用于校验、打包、签名 `.urplug`；本地可用 `go build -o /tmp/urmailctl ./cmd/urmailctl` 从核心源码构建）

## 快速开始

### 1. 初始化模块

```bash
mkdir my-plugin && cd my-plugin
go mod init example.com/my-plugin
go get github.com/urApps-app/urmail/sdk/plugin-go
```

### 2. 编写 `main.go`

```go
package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func main() {}

//go:wasmexport handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: http.StatusBadRequest})
	}

	// req.Path 是相对路径（外部 URL 为 BasePath + Path，BasePath == "/_plugin/<id>"）。
	payload, _ := json.Marshal(map[string]any{
		"ok":        true,
		"path":      req.Path,
		"base_path": req.BasePath,
		"now":       plugingo.NowUnix(),
	})
	return plugingo.OutputJSON(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(payload),
	})
}
```

### 3. 构建与打包

```bash
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .

# 未签名打包到临时目录（生产发布加 --key，见发布 runbook）
urmailctl plugin pack --dir . --out /tmp/my-plugin-1.0.0.urplug

# 仅开发环境：本地安装未签名包
URMAIL_EXTENSION_DEV_MODE=1 urmailctl plugin install --allow-unsigned /tmp/my-plugin-1.0.0.urplug
```

`manifest.json` 必须是 Plugin Manifest v4（`schema_version: 4`，含 `compatibility.core_sdk`）。

## 与宿主的约定要点

- **路由**：插件只有 `/_plugin/<id>/…` 一个公共命名空间；`HTTPRequest.Path` 相对该命名空间，`BasePath` 是外部前缀。公共路由不会收到 `Cookie` / `Authorization` / `X-Urmail-*`，请求头按白名单过滤；需要用户身份时通过工作台的认证 RPC 桥 `/api/v1/mailbox/plugins/<id>/rpc/…`（核心注入 `X-Urmail-*` 身份头）。
- **Hook**：`RegisterFilter` / `RegisterHookAction` 用于 `backend_hooks[]`；阶段型钩子自行导出 `on_hook`。只有被超管批准的 `security_critical` 钩子才有终止权，`fail-closed` 必须同时声明 `security_critical: true`。
- **导出函数里请 `recover()`**，避免 panic 触发宿主的熔断与降级。

## 宿主函数

| Go 函数 | 宿主函数 | 说明 | 所需 `host_capabilities` |
| :--- | :--- | :--- | :--- |
| `HostAPICall` | `host_api_call` | 以宿主注入的插件 OAuth 令牌调用 `/api/plugin/v1/*` | `core:api@1` |
| `DoHTTPRequest` | `http_request` | 出站 HTTP(S)，经 SSRF 防护并受已批准的 `allowed_hosts` 限制 | `net:http@1` |
| `KVGet` / `KVPut` / `KVDelete` / `KVList` | `kv_*` | 插件私有键值存储 | `core:kv@1` |
| `MailIMAPOp` / `MailSMTPSend` | `mail_*` | 受限、经 SSRF 防护的 IMAP / SMTP | `net:imap_smtp@1` |
| `Log` | `log` | 向 `urmail-plugin-host` 输出结构化日志 | — |
| `NowUnix` / `RandomBytes` | `now_unix` / `random_bytes` | 时间与密码学随机数 | — |

## 导出函数

`handle_http`、`on_event`、`on_tick`、`on_action`、`on_hook`、`on_filter` / `on_hook_action`（由 `RegisterFilter` / `RegisterHookAction` 提供）、`on_config_changed`、`on_upgrade`、`on_activate` / `on_deactivate` / `on_uninstall`。类型定义见本目录 [`types.go`](types.go)。

官方示例：`plugins/telegram-bot`、`plugins/urmail-ai`、`plugins/external-mail`。
