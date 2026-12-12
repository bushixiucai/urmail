# `github.com/urApps-app/urmail/sdk/plugin-go`

面向 urMail `.urplug` 官方应用的 Go `wasip1` SDK，运行于 `urmail-plugin-host` 的 WASM 沙箱。

> Plugin Manifest v5、Provider、声明式 UI、`/_plugin/<id>/…` 路由与发布契约见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)。

## 依赖

- Go 1.24+
- `urmailctl`（用于校验、打包、签名 `.urplug`；本地可用 `go build -o /tmp/urmailctl ./cmd/urmailctl` 从核心源码构建）

## 快速开始

### 1. 初始化模块

```bash
mkdir my-plugin && cd my-plugin
go mod init example.com/my-plugin
go get github.com/urApps-app/urmail/sdk/plugin-go@v1.2.0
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

`manifest.json` 使用 `schema_version: 5`，并声明 WASM Host ABI 3、Core SDK 3 和 UI 契约 2。

## 与宿主的约定要点

- **路由**：插件只有 `/_plugin/<id>/…` 一个公共命名空间；`HTTPRequest.Path` 相对该命名空间，`BasePath` 是外部前缀。公共路由不会收到 `Cookie` / `Authorization` / `X-Urmail-*`，请求头按白名单过滤；需要用户身份时通过工作台的认证 RPC 桥 `/api/v1/mailbox/plugins/<id>/rpc/…`（核心注入 `X-Urmail-*` 身份头）。
- **Provider**：使用 `ProviderRequest` 接收核心校验后的调用，按清单声明导出 Provider 函数并返回 `ProviderResponse`。声明式 UI 通过核心渲染或隔离 iframe 加载。
- **邮件阶段钩子**：使用 `hooks[]` 声明阶段策略并导出 `on_hook`。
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

`handle_http`、`on_event`、`on_tick`、`on_action`、`on_hook`、`on_config_changed`、`on_upgrade`、`on_activate`、`on_deactivate`、`on_uninstall`。Provider 导出包括 `on_widget`、`on_search`、`on_notify`、`on_source`、`on_ui_action` 和 `on_ai_task`。类型定义见 [`types.go`](types.go) 和 [`provider.go`](provider.go)。

官方示例：`plugins/telegram-bot`、`plugins/urmail-ai`、`plugins/external-mail`。

## 远程服务验签（`remotesig`）

实现 `remote.service@1` 的 HTTPS 服务用 [`remotesig`](remotesig) 验证核心的 Ed25519 出站签名（`Verifier` / `VerifyRequest`，重放窗口 ≤60 秒，含 nonce 缓存），测试向量见 `remotesig/testdata/remote_signature_vectors.json`。请求 / 回调类型见 [`remote.go`](remote.go)，完整协议见 [`DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)「远程 Provider 与 MCP 插件工具」一章。
