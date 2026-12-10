# urMail 扩展开发者指南（插件 + 主题）

> 适用版本：核心 **v1.3.0** 及以后（插件宿主 ABI `2.0.0`、Core SDK `2.0.0`、UI 契约 `1`）。
> 本文只描述 **当前代码的实际行为**。旧契约（Plugin Manifest v1/v2/v3、Theme Manifest v1、`ui_slots`、`nav_placement`、`command_actions`、`home_widgets`、`skin`/`app` 主题类型等）已被删除，**不再提供兼容说明**；遇到旧包请按本文迁移。
> 配套文档：
> - [`sdk/UI_CONTRACT.md`](UI_CONTRACT.md)：主题/插件 CSS 可依赖的 `data-um-*` 属性与 `--um-*` 变量清单（机器可读版本 `sdk/ui-contract.json`）。
> - [`docs/plugin-release-runbook.md`](../docs/plugin-release-runbook.md)：签名、发布、Catalog 运行手册。
> - [`docs/extension-incident-playbook.md`](../docs/extension-incident-playbook.md)：扩展故障应急手册。
> - [`docs/core-extension-isolation-plan-2026-12-10.md`](../docs/core-extension-isolation-plan-2026-12-10.md)：隔离加固方案与决策（D1–D10）。

---

## 目录

1. [总览与信任模型](#1-总览与信任模型)
2. [包结构：`.urplug` 与 `.urtheme`](#2-包结构urplug-与-urtheme)
3. [插件 Manifest v4](#3-插件-manifest-v4)
4. [插件后端（Go + WASM）](#4-插件后端go--wasm)
5. [HTTP 路由：`/_plugin/<id>/…`](#5-http-路由_pluginid)
6. [后端 Hook 模型](#6-后端-hook-模型)
7. [前端 ESM 扩展](#7-前端-esm-扩展)
8. [主题（Theme Manifest v2）](#8-主题theme-manifest-v2)
9. [UI 契约与 `compatibility.ui_contract`](#9-ui-契约与-compatibilityui_contract)
10. [安全模式、看门狗与调试](#10-安全模式看门狗与调试)
11. [构建、打包、签名与发布](#11-构建打包签名与发布)
12. [常见错误与排障](#12-常见错误与排障)
13. [版本对照与迁移清单](#13-版本对照与迁移清单)

---

## 1. 总览与信任模型

urMail 采用 **极简核心 + 扩展** 架构：核心只保证登录、控制台、工作台壳以及五个内置应用（Mail / Calendar / Contacts / Tasks / Notes）可独立运行；插件与主题通过统一的 Hook / Region / Textdomain 机制参与，核心不依赖任何具体扩展。

| 扩展形态 | 运行位置 | 信任边界 |
|---|---|---|
| 插件后端 | `urmail-plugin-host` 内的 WASM 沙箱（Extism） | 受 `scopes` / `allowed_hosts` / `host_capabilities` 约束；权限快照需超管 Step-Up 批准 |
| 插件前端（`render_mode: "esm"`） | 浏览器 `/workspace/*` 同源 ESM | **同源执行 = 与工作台页面同权**，必须通过验签 + 超管逐个批准（`esm_authorized`） |
| 插件前端（`render_mode: "sandboxed_iframe"`） | 不透明源 iframe + 消息桥 | 低信任；不能访问宿主 DOM |
| 主题样式 | `/api/v1/themes/…` 下发的净化后 CSS | 服务端 CSS 净化器强制限域，见 [§8.4](#84-css-净化与作用域规则) |
| 主题 ESM（可选模板/Region） | 同 `/workspace/*` 同源 ESM | 与插件 ESM 相同，需超管批准 |

关键事实（均来自代码）：

- **同源 ESM 只在 `/workspace/*` 执行**。登录页（`/login`）与控制台（`/console`）只渲染核心声明与隔离 iframe，不会加载任何扩展 ESM。
- **离开工作台必须整页导航**：若已加载过扩展 ESM，离开 `/workspace/*`（进入 `/console`、登录页等）会使用 `window.location.assign`，以便得到一个干净的宿主文档，而不是 SPA 内路由跳转（见 `web/packages/sdk/leave-workspace.ts`）。
- **ESM 资源 URL 带内容摘要**：`/_ext/{plugins|themes}/:id/:version/:digest/*`，`digest` 为包 sha256 的前 16 个十六进制字符；每次请求都会重新校验启用、批准与发布者状态，撤权后立即停止下发。
- **扩展命名空间固定**：插件 `plugin:<id>`，主题 `theme:<id>`；核心为 `core`。注册 Hook / Region / i18n 都必须使用本扩展自己的命名空间（SDK 的 `ctx` 已自动绑定，不要手写别人的命名空间）。
- **包不可变**：同一 `(id, version)` 不允许用不同 digest 覆盖（插件与主题均如此，见 [§11.4](#114-供应链规则)）。

---

## 2. 包结构：`.urplug` 与 `.urtheme`

两者都是 **tar 归档**，`manifest.json` 之外的条目名白名单固定，路径不得含 `..`、绝对路径或符号链接。**单条目上限 32 MiB，解压总量上限 64 MiB**（插件）。

### 2.1 `.urplug`

| 条目 | 说明 |
|---|---|
| `manifest.json` | 必需，Plugin Manifest v4 |
| `plugin.wasm` | 必需，非空 |
| `dist/**` | 前端 ESM 构建产物（`frontend.entry`、`frontend.stylesheets`） |
| `static/**` | `routes[].kind = "static"` 提供的静态文件 |
| `ui/**` | 隔离 iframe 的页面资源（`render_mode: "sandboxed_iframe"`） |
| `i18n/*.json` | 文案词典（`i18n.locales_dir`，通常 `i18n/`） |
| `signature` | 可选，对规范化目录摘要的 Ed25519 签名（base64） |

### 2.2 `.urtheme`

| 条目 | 说明 |
|---|---|
| `manifest.json` | 必需，Theme Manifest v2 |
| `tokens.json` | 可选，设计 Token（见 [§8.3](#83-token-规则)） |
| `assets/**` | 样式表与静态资源（图片类型按魔数校验） |
| `dist/theme.mjs` | 可选，主题 ESM（模板/Region） |
| `i18n/*.json` | 主题文案 |
| `preview.png` | 预览图 |
| `signature` | 可选，Ed25519 签名 |

打包命令见 [§11](#11-构建打包签名与发布)。

---

## 3. 插件 Manifest v4

`schema_version` 必须为 `4`；缺失或为其他值会被拒绝，并提示按本文迁移。`kind` 只能为 `"plugin"` 或省略。解析时对未知字段严格拒绝，且不允许尾随 JSON。

### 3.1 完整示例

```json
{
  "schema_version": 4,
  "kind": "plugin",
  "id": "my-plugin",
  "name": "My Plugin",
  "version": "1.0.0",
  "publisher": "acme",
  "description": "Example urMail plugin",
  "license": "Apache-2.0",
  "compatibility": {
    "host_abi": "^2.0.0",
    "host_api": "^1.0.0",
    "core_sdk": "^2.0.0",
    "urmail_version": ">=1.3.0 <2.0.0",
    "tested_up_to": "1.3.0",
    "ui_contract": 1
  },
  "i18n": { "textdomain": "plugin:my-plugin", "locales_dir": "i18n" },
  "frontend": {
    "entry": "dist/index.mjs",
    "stylesheets": ["dist/style.css"],
    "render_mode": "esm"
  },
  "wasm": { "memory_max_mb": 64, "call_timeout_ms": 5000, "tick_timeout_ms": 5000, "max_instances": 4 },
  "host_capabilities": ["core:api@1", "core:kv@1", "net:http@1"],
  "allowed_hosts": ["api.example.com"],
  "scopes": ["ops:read"],
  "delegated_scopes": ["mail:read"],
  "events": ["message.received.v1"],
  "routes": [
    { "path": "/webhook", "kind": "http", "auth": "public" },
    { "path": "/app", "kind": "static", "allowed_script_origins": ["https://cdn.example.com"] }
  ],
  "ticks": [{ "name": "sync", "interval": "5m" }],
  "actions": [{ "id": "send_test", "label_key": "actions.send_test" }],
  "hooks": [
    { "stage": "smtp.inbound@1", "priority": 50, "timeout_ms": 500, "fail_policy": "fail-open" }
  ],
  "backend_hooks": [
    { "hook": "mail.message.render_meta", "type": "filter", "priority": 20 }
  ],
  "console_menus": [
    { "id": "main", "label_key": "console.menu.main", "path": "/app", "permission": "plugins:read" }
  ],
  "config_schema": { "type": "object", "properties": {} },
  "user_settings_schema": { "type": "object", "properties": {} }
}
```

### 3.2 字段说明

| 字段 | 必需 | 说明 |
|---|---|---|
| `id` | 是 | 小写 slug：2–49 字符，`[a-z0-9-]` |
| `version` | 是 | SemVer |
| `publisher` | 否 | 发布者标识；与信任发布者表联动（官方为 `urmail-official`） |
| `compatibility.core_sdk` | **是** | SemVer 范围，如 `^2.0.0`；缺失则 manifest 无效 |
| `compatibility.host_abi` / `host_api` | 否 | 声明则校验（当前 ABI `2.0.0`、API `1.0.0`） |
| `compatibility.urmail_version` / `tested_up_to` | 否 | 声明则校验 |
| `compatibility.ui_contract` | 否 | 前端所依赖的最小 UI 契约版本，省略视为 `1`；大于核心当前版本时扩展被判定为不兼容、不会加载 |
| `i18n.textdomain` | 是（有 `i18n` 块时） | 通常为 `plugin:<id>` |
| `frontend.render_mode` | 否 | 仅 `"esm"` 或 `"sandboxed_iframe"` |
| `frontend.entry` / `stylesheets` | 否 | 相对包内路径；样式必须是 `.css` |
| `wasm.*` | 否 | 资源配额，上限：内存 256 MiB、call/tick 超时 60000 ms、`hook_timeout_ms` ≤ 1500、`max_instances` ≤ 64；默认内存 64 MiB、超时 5000 ms、实例 4 |
| `host_capabilities` | 否 | 取值范围：`core:api@1`、`core:kv@1`、`net:http@1`、`net:imap_smtp@1` |
| `allowed_hosts` | 否 | 出站 HTTP 主机白名单，需超管批准 |
| `scopes` / `delegated_scopes` | 否 | 平台范围与用户委托范围；写入批准快照 |
| `events` | 否 | 订阅的事件，如 `message.received.v1`、`auth.login_challenge.v1` 等 |
| `routes[]` | 否 | 见 [§5](#5-http-路由_pluginid)；`kind` 仅 `http` / `static`，`auth` 仅 `""` 或 `public` |
| `ticks[]` | 否 | 最多 8 个，`interval` ≥ 1s |
| `actions[]` | 否 | 插件命令，需 `label_key` |
| `hooks[]` | 否 | **阶段型钩子**（SMTP/认证管线），见 [§6](#6-后端-hook-模型) |
| `backend_hooks[]` | 否 | **Filter/Action 钩子**，`type` 为 `filter` 或 `action` |
| `console_menus[]` | 否 | 控制台菜单项 |
| `config_schema` | **是** | JSON 对象（可为 `{"type":"object"}`） |
| `user_settings_schema` / `platform_config_schema` | 否 | JSON 对象 |
| `account_linking` | 否 | 是否需要账号绑定 |

> 没有 `ui_slots`、`nav_placement`、`command_actions`、`home_widgets` 等字段。导航、命令、首页卡片等全部改为前端在 Region/Hook 上注册（[§7](#7-前端-esm-扩展)）。

### 3.3 权限批准快照

安装后插件默认 **未启用**。超管在控制台（需 Step-Up）启用时会生成批准快照：`approved_scopes`、`approved_hosts`、`approved_host_capabilities`、`approved_hooks`（阶段型）、`approved_backend_hooks`。运行时只执行「声明 ∩ 批准」的内容：升级后新增或提升（例如改成 `security_critical` / `fail-closed`、调整 `priority`、调大 `timeout_ms`、扩大 `allowed_hosts`）的项会被丢弃，直到重新批准。

---

## 4. 插件后端（Go + WASM）

### 4.1 工具链

```bash
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
```

SDK 位于 `sdk/plugin-go`（包 `plugingo`，Apache-2.0）。官方插件 `plugins/telegram-bot`、`plugins/urmail-ai`、`plugins/external-mail` 可作为完整参照。

### 4.2 导出函数

| 导出 | 输入 / 输出类型 | 触发 |
|---|---|---|
| `handle_http` | `HTTPRequest` → `HTTPResponse` | 插件 HTTP 路由、认证 RPC 桥 |
| `on_event` | `EventEnvelope` → `EventResponse` | 订阅的事件 |
| `on_tick` | `TickRequest` → `TickResponse` | `ticks[]` 定时 |
| `on_action` | `ActionRequest` → `ActionResponse` | `actions[]` 命令 |
| `on_hook` | `HookRequest` → `HookResponse` | 阶段型钩子（`hooks[]`） |
| `on_filter` / `on_hook_action` | `HookInvocation` → `FilterResult` / `HookActionResult` | `backend_hooks[]`；用 `RegisterFilter` / `RegisterHookAction` 注册，SDK 已内置这两个导出 |
| `on_config_changed` | 配置 JSON → `StatusResponse` | 配置变更 |
| `on_upgrade` | `UpgradeRequest` → `UpgradeResponse` | 版本升级后 |
| `on_activate` / `on_deactivate` / `on_uninstall` | `LifecycleEventRequest` → `LifecycleEventResponse` | 生命周期 |

不需要的导出可以不实现；宿主在能力缺失时跳过。**所有导出入口都应 `recover()`**（官方插件有 `TestEveryWASMExportRecovers` 守卫测试）。

### 4.3 宿主函数（`sdk/plugin-go/sdk.go`）

| 函数 | 说明 | 需要的 `host_capabilities` |
|---|---|---|
| `HostAPICall(HostAPICallRequest)` | 以委托身份调用核心 API | `core:api@1` |
| `DoHTTPRequest(OutboundHTTPRequest)` | 出站 HTTP，只能访问已批准的 `allowed_hosts` | `net:http@1` |
| `KVGet(key)` / `KVPut(KVPutRequest)` / `KVDelete(key)` / `KVList(KVListRequest)` | 插件私有 KV（可带 `TTLSeconds`） | `core:kv@1` |
| `MailIMAPOp(IMAPOpRequest)` / `MailSMTPSend(SMTPSendRequest)` | 邮箱 IMAP/SMTP 操作 | `net:imap_smtp@1` |
| `Log(level, msg, fields)` / `NowUnix()` / `RandomBytes(n)` | 基础工具 | 无 |
| `InputJSON` / `OutputJSON` | 读取/写出 JSON | 无 |

### 4.4 最小示例

```go
package main

import (
	"encoding/base64"
	"encoding/json"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func main() {}

//go:wasmexport handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 400})
	}
	// req.Path 是相对路径（相对 /_plugin/<id>），req.BasePath == "/_plugin/<id>"。
	switch req.Path {
	case "/healthz":
		body, _ := json.Marshal(map[string]any{"ok": true, "base_path": req.BasePath})
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  200,
			Headers: map[string]string{"Content-Type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString(body),
		})
	default:
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 404})
	}
}

func init() {
	// 可选：Filter / Action 钩子（需在 manifest.backend_hooks 中声明并被批准）。
	plugingo.RegisterFilter("mail.message.render_meta", func(inv plugingo.HookInvocation) plugingo.FilterResult {
		return plugingo.FilterResult{Value: inv.Value} // 原样透传
	})
}
```

---

## 5. HTTP 路由：`/_plugin/<id>/…`

### 5.1 命名空间

插件的 HTTP 入口 **只有一个对外命名空间**：`/_plugin/<plugin_id>`。`manifest.routes[].path` 是相对该命名空间的路径：

| manifest | 外部 URL |
|---|---|
| `{ "path": "/webhook", "kind": "http" }` | `https://<host>/_plugin/<id>/webhook` |
| `{ "path": "/app", "kind": "static" }` | `https://<host>/_plugin/<id>/app/…`（来自包内 `static/`） |

`routes[].path` 规则：以 `/` 开头，字符集 `[A-Za-z0-9._~/-]`，不得含 `..` 或 `//`，最长 128 字符。`auth` 只能是 `"public"`（或省略）——**路由本身不做核心鉴权，插件必须自行校验调用方**（例如 Webhook 的 secret token）。

### 5.2 `HTTPRequest` 约定

```go
type HTTPRequest struct {
	Method   string            // GET/POST/...
	Path     string            // 相对路径，例如 "/webhook"（不含 /_plugin/<id>）
	BasePath string            // "/_plugin/<id>"；生成绝对链接时必须作为前缀
	Query    string
	Headers  map[string]string // 已按白名单过滤
	BodyB64  string
}
```

- `Path` 一律是 **相对路径**。插件不应再硬编码 `/_plugin/<id>`、`/api/plugin/<id>` 等前缀；需要绝对 URL（回调地址、静态页链接）时用 `BasePath + "/..."`。
- 老版本宿主可能不填 `BasePath`（字段 `omitempty`）；需要兼容时回退到 `"/_plugin/" + pluginID`。

### 5.3 入站请求头白名单

转发给插件的请求头仅保留：`Content-Type`、`Content-Length`、`Accept`、`Accept-Language`、`User-Agent`、`X-Request-Id`、`If-None-Match`、`If-Modified-Since`、`Range`、`Origin`、`Referer`。

**`Cookie`、`Authorization`、`X-Forwarded-*`、所有 `X-Urmail-*` 都不会到达插件。** 因此：

- 公共路由里拿不到会话身份；需要用户身份时，请走下面的认证 RPC 桥。
- 因携带 `Origin`/`Referer`，状态变更型公共接口应自行做来源校验或使用一次性令牌。

### 5.4 认证 RPC 桥（工作台前端 → 插件后端）

前端用 `ctx.api`（只能访问 `/api/…`）调用：

```
/api/v1/mailbox/plugins/<plugin_id>/rpc/<sub-path>
```

核心验证邮箱会话、域范围与插件启用状态后转发给插件的 `handle_http`：`Path` 为 `/<sub-path>`（不含 `rpc` 前缀，也不设 `BasePath`），仅透传 `Content-Type`/`Accept`，并附加核心注入的身份头：`X-Urmail-Mailbox-ID`、`X-Urmail-Tenant-ID`、`X-Urmail-Domain`、`X-Urmail-Mailbox-Address`（以及兼容头 `X-Mailbox-ID`、`X-Tenant-ID`、`X-Mailbox-Email`）。**客户端自带的 `X-Urmail-*` 会被丢弃**，插件可以信任这些头。

### 5.5 控制面不可达

核心与插件宿主之间的控制面是 `/api/plugin/v1/_host/*`：它只在 gateway 的插件专用 unix socket 上提供，公网 Caddy 对该前缀**一律返回 404**（先于所有 `/api/*` 反代规则）；插件 ID 只能是 `[a-z0-9-]`，不可能与带下划线的保留段冲突。开发者无需也不应依赖该路径（部署侧要求与验证命令见 [deployment-runbook](../docs/deployment-runbook.md)）。

---

## 6. 后端 Hook 模型

插件有两类后端钩子，共用同一套「批准 → 调度 → 熔断」规则。

### 6.1 两类钩子

**阶段型（`hooks[]`）**——同步管线，插件实现 `on_hook(HookRequest) → HookResponse`：

| `stage` | 触发 |
|---|---|
| `smtp.inbound@1` | 入站 SMTP（milter） |
| `smtp.submission@1` | 提交/发信 SMTP |
| `message.before_store@1` | 入库前（与 `smtp.inbound@1` 同一次 milter 评估） |
| `auth.before_login@1` | 密码/SSO 校验后、签发会话前 |
| `mail.compose.before_send@1` | 写信发送前 |

`HookResponse.Action` 常见取值：`allow`（默认）、`tag`、`reject`、`defer`、`deny`、`require_challenge`、`quarantine` 等；`Headers`/`SetHeaders`/`Tags`/`Folder`/`Reason`/`ChallengeID` 用于改写或解释。

**Filter/Action 型（`backend_hooks[]`）**——`type: "filter"` 用 `RegisterFilter`，`type: "action"` 用 `RegisterHookAction`。当前开放给插件绑定的核心钩子是 `mail.message.render_meta`（Filter）。声明了注册表里不存在的 hook 或类型不匹配会在 manifest 校验阶段被拒绝。

> Filter 返回 `FilterResult{Value: ...}` 作为下一个插件的输入（替换值需通过结构校验，否则忽略）；`Cancel: true` 只在已批准的 `security_critical` 钩子上生效，其余钩子的取消请求被忽略。

### 6.2 `security_critical`、批准与终止权

- **只有「超管已批准的 `security_critical: true` 钩子」才拥有终止权**（可令管线 `reject` / `defer` / `quarantine` 等终止动作生效）。非 `security_critical` 钩子即使返回终止动作也会被降级为透传/忽略。
- `fail_policy`：`"fail-open"`（默认）或 `"fail-closed"`；**`fail-closed` 必须同时声明 `security_critical: true`**，否则 manifest 校验失败。
- 钩子须经超管在启用时批准（`approved_hooks` / `approved_backend_hooks`）；升级后新增或被提升到 `security_critical` 的钩子需重新批准。

### 6.3 超时与预算

| 项 | 值 |
|---|---|
| `timeout_ms` 声明范围 | `0–1500` |
| 非 `security_critical` 钩子的单次预算 | 上限 **500 ms** |
| `security_critical` 钩子的单次预算 | 上限 **1500 ms** |
| 管线调度顺序 | `(priority ASC, plugin_id ASC)`，`priority` 默认 10 |

超时或 panic 时：`fail-open` 记录降级并透传上一节点结果；只有 `security_critical` 且 `fail-closed` 的钩子才会阻断请求——`auth.before_login@1` 阶段为 `deny`（`security hook unavailable`），其余阶段（SMTP 等）为 `defer`（`451 4.7.1`）。

### 6.4 熔断与降级

多层保护，开发时应了解以免误判：

1. **拒绝率熔断（宿主）**：某阶段上钩子的拒绝比例异常时自动旁路，防止「误杀洪水」。**例外**：SMTP 摄取阶段（`smtp.inbound@1`、`smtp.submission@1`、`message.before_store@1`）上、已批准且有终止权的 `security_critical` 钩子 **不受该熔断约束**；`auth.*`、`console.*`、`login.*` 阶段的钩子仍受熔断管理。
2. **运行时降级（宿主）**：同一插件连续失败/崩溃循环会进入退避，再进入「降级」状态，期间调用被跳过并计入 `degraded_plugins`。
3. **核心侧熔断与阶段策略缓存（核心）**：核心缓存每个阶段最近一次宿主返回的 `fail_closed` 标志（`HookPipelineResponse.FailClosed`）。当 **宿主不可达** 时：
   - **SMTP 阶段**：若该阶段存在已批准的 `security_critical` fail-closed 钩子 → **fail-closed**，返回 `451` 临时拒绝（`defer`），邮件由对端重试，不丢信；
   - **认证阶段（`auth.before_login@1`）**：**fail-open**，登录不被扩展故障阻塞；
   - 控制台与旁路（bypass）路径不受影响。
4. **阶段级安全模式**：受保护阶段失去其 `security_critical` fail-closed 钩子（插件被禁用或发布者被撤销等）后，该阶段被自动旁路（记录于 `integration.hook_stage_safe_mode`），需要超管在控制台确认后才恢复（Open API：`GET /api/open/v1/plugins/safe-mode` 列表、`POST /api/open/v1/plugins/safe-mode/<stage>/ack` 确认，需 `plugins:write` 与 Step-Up）。
5. **全局恢复模式**：`urmailctl safe-mode`，见 [§10](#10-安全模式看门狗与调试)。

### 6.5 数据与授权

宿主在传入数据前检查：扩展启用状态、域范围、邮箱可见性、用户授权与委托 scope。需要用户上下文但缺少主体或授权时，该钩子会被跳过。请遵循最小数据原则，不要依赖未在 `HookRequest`/`HookInvocation` 中给出的字段。

---

## 7. 前端 ESM 扩展

### 7.1 信任与加载

- 仅在 `/workspace/*` 加载；超管批准的包才会下发（`esm_authorized`）。常规升级沿用授权；**发布者变更、或从隔离 iframe 改为 ESM** 需重新批准。
- 同源执行需要 `esm_authorized=true` 且记录了授权时的发布者；发布者被撤销、或不再是官方/受信发布者时，授权立即失效（`/_ext` 每次请求都复核）。官方包的授权是在安装/启用流程中随超管批准写入，还是另有单独入口，以控制台实际流程为准（待核）。
- 工作台获取清单：`GET /api/v1/workspace/extensions`，响应含 `safe_mode` 字段；查询参数 `?safe_mode=1` 强制安全模式（不返回任何扩展入口）。

### 7.2 构建约定

宿主通过 Import Map 暴露唯一共享运行时，扩展构建时必须把下列模块 **external**：

`react`、`react-dom`、`react/jsx-runtime`、`@urmail/sdk`、`@urmail/hooks`、`@urmail/ui`、`@urmail/i18n`

不要把 React 打进包里，否则会出现双 React 实例。Frost 的 `build-esm.mjs` 是一个可直接参考的 esbuild 配置。

### 7.3 插件入口

```ts
import type { UrMailPluginContext } from "@urmail/sdk";
import { Button } from "@urmail/ui";

export default {
  id: "my-plugin",
  register(ctx: UrMailPluginContext) {
    // ctx.namespace === "plugin:my-plugin"

    // 1) 往 Region 注册内容
    ctx.regions.register("workspace.app.my-plugin", {
      id: "main",
      render: () => <MyApp ctx={ctx} />,
    });

    // 2) Filter / Action（自动绑定命名空间）
    ctx.hooks.addFilter("workspace.home.widgets", (widgets: unknown[]) => [
      ...widgets,
      { id: "my-card", render: () => <div>hello</div> },
    ]);

    // 3) 调后端：只能访问同源 /api/…
    ctx.api.get("/api/v1/mailbox/plugins/my-plugin/rpc/status");
  },
  unregister() {
    // 可选：清理宿主注册表之外的资源（定时器、全局监听等）
  },
};
```

`UrMailPluginContext` 字段：`pluginId`、`namespace`、`hooks`、`regions`、`i18n`、`api`、`router`。

- **`ctx.api`**：只允许同源 `/api/…`，且拒绝敏感前缀（`/api/v1/auth`、`/api/v1/console`、`/api/v1/admin(s)`、`/api/v1/system`、`/api/v1/oauth`、`/api/v1/internal`、`/api/v1/{domains,mailboxes,aliases,dns,compliance,mail,audit,notifications,support,themes,appearance,onboarding,tls-reports,roundcube,eas,branding,carddav,caldav}`、`/api/v1/mailbox/{password,mfa,app-passwords,session,forwarding-targets,rules,sieve,eas,data,identities,carddav,caldav}`、`/api/open`、`/api/plugin`）。另外：`/api/v1/mailbox/plugins/<id>/rpc/*` 只能打到**自身**插件 id；`/api/v1/mailbox/connected-apps` 仅允许自身的 `/<id>/bind-token`。这只是 **护栏**：同源 ESM 理论上能直接 `fetch`，所以它的前提是超管已批准。
- **`ctx.router.navigate`**：只允许以 `/` 开头的同源绝对路径，拒绝外部 URL 和 `javascript:`。
- **租约（lease）**：加载超时、失败或卸载后，该扩展的 `ctx.hooks` / `ctx.regions` / `ctx.api` / `ctx.router` 全部失效，迟到的模块代码不会再产生副作用。

### 7.4 `@urmail/hooks` 公共门面

扩展侧导入的 `@urmail/hooks` 是 **只读门面**（`window.__URMAIL_RUNTIME__`），只暴露：

- 触发：`applyFilters` / `applyFiltersAsync` / `doAction` / `doActionAsync`
- 查询：`hasFilter` / `hasAction`
- React：`useFilteredValue`

**不暴露任何注册能力**（`addFilter` / `addAction` / …）以及 `removeAllByNamespace`、按任意命名空间 `removeFilter/removeAction`、`defaultHookRegistry` 等管理能力。注册**只能**走 `activate(ctx)` 拿到的 `ctx.hooks`（命名空间与租约由宿主绑定）；共享门面若允许传入任意命名空间字符串，已加载的 `theme:<id>` 会被别的插件借用去注册 `theme.template:*`。

排序键 `(priority ASC, namespace ASC, insertionSeq ASC)`；任一回调抛错只记录诊断并保留上一个有效值，不会拖垮核心管线。宿主消费扩展 Filter 时使用 `applyFiltersChecked` / `applyFiltersAsyncChecked`（类型不符回退到初值并 `console.warn`）。

### 7.5 Region

Region 是核心与主题声明、扩展注入内容的挂载点：

```tsx
import { Region } from "@urmail/ui";

<Region name="theme.frost.workspace.hero" context={{ user }} layout="vertical" allowOverride />
```

| 层级 | 机制 |
|---|---|
| 1 | `ctx.regions.register(regionName, item)`：`item = { id, priority?, when?, render, fallbackRegions? }` |
| 2 | Filter `region.items:<name>`：过滤/重排条目 |
| 3 | `<Region>` 属性约束：`namespaceFilter`（只渲染指定命名空间）、`maxItemsPerNamespace`、`itemOrder` |
| 4 | Filter `region.override:<name>`：整体替换，**仅 `allowOverride` 的 Region 生效**（默认 `false`；通常由主题在 `manifest.regions` 备案的自定义 Region 开启） |

Region 名称清单和必备/可选分级以 [`sdk/UI_CONTRACT.md`](UI_CONTRACT.md) 与各模板契约为准（核心区域形如 `workspace.shell.nav`、`workspace.home.widgets`、`workspace.mail.reading.sidebar`、`workspace.app.<plugin_id>`、`workspace.settings.tabs`；主题自定义区域必须形如 `theme.<theme_id>.<area>`）。

### 7.6 i18n Textdomain

- 核心 `core`、插件 `plugin:<id>`、主题 `theme:<id>` 各自独立，互不覆盖。
- 词典放在包内 `i18n/<locale>.json`（扁平 key → 字符串）；`manifest.i18n = { textdomain, locales_dir }`。
- React 内用 `useExtensionTranslation("plugin:my-plugin")`（来自 `@urmail/i18n`）取 `t`；`ctx.i18n.t(key, default?, params?)` 在 `register` 中可用。

### 7.7 主题专用能力

- **`theme.template:*` 仅主题可注册**：`ctx.registerTemplate(name, Component)` 覆写工作台壳/页面模板；也可以用 `ctx.hooks.addFilter("theme.template:workspace.home", …)` 包装默认模板。插件试图注册 `theme.template:*` 会被拒绝。模板必须保留核心必备 Region，可省略可选 Region。
- 登录与控制台由核心锁定渲染，**主题与插件都不能接管**。

---

## 8. 主题（Theme Manifest v2）

主题分两层：**轻量主题**只提供 Token 与 CSS；**模板主题**再提供 ESM（`dist/theme.mjs`）自定义工作台壳/页面与自己的 Region。

### 8.1 Manifest

`schema_version` 必须为 `2`，`kind` 为 `"theme"`。

```json
{
  "schema_version": 2,
  "kind": "theme",
  "id": "my-theme",
  "name": "My Theme",
  "version": "1.0.0",
  "publisher": "acme",
  "compatibility": { "core_sdk": "^2.0.0", "urmail_version": "*", "ui_contract": 1 },
  "stylesheets": ["assets/theme.css"],
  "frontend": { "entry": "dist/theme.mjs" },
  "regions": [
    { "id": "theme.my-theme.workspace.hero", "description": "顶部欢迎横幅" }
  ],
  "i18n": { "textdomain": "theme:my-theme", "locales_dir": "i18n" },
  "default_options": { "radius": "sharp", "style_variation": "glacier" },
  "style_variations": [
    { "id": "glacier", "name": "Glacier", "tokens": { "light": { "--um-color-primary": "#2563eb" } } }
  ],
  "config_schema": { "type": "object" }
}
```

要点：

- **不再有** `supported_ui_slots`、`supported_capabilities`、`extension_layout`、`theme_type`（`skin`/`theme`/`app`）；空字段、废弃字段一律不要保留。轻量主题省略 `frontend` 即可。
- `compatibility.ui_contract`：声明样式所依赖的 UI 契约版本（当前 `1`）。高于核心当前版本的主题判定为不兼容、不会激活（回退到内置默认主题）。
- 自定义 Region 必须在 `regions[]` 备案，名称形如 `theme.<theme_id>.<area>`。

### 8.2 版本一致性

`manifest.json`、`package.json`、README、构建脚本里的版本号需一致（Frost 的 `scripts/validate.mjs` 即检查此项）。

### 8.3 Token 规则

- Token 名必须匹配 `--um-*`（旧的 `--brand-*` 仍被 Token 校验接受，但新主题应只用 `--um-*`；不再接受 `--vellum-*`）。
- 值必须是安全的简单 CSS 值；含可注入内容（如 `url(`、`;`、`{`、`}`）或名称不合规的 Token 会在 `SanitizeThemeTokens` 中被丢弃。`tokens.json` 必须是 `{"light":{…},"dark":{…}}` 嵌套格式，扁平映射会被拒绝。
- `tokens.json` 分 `light` / `dark` 两组；`style_variations[].tokens` 与 `default_options` 参与「核心默认 → 插件 → 主题 → 用户」四层合并。
- 用户级选项经核心 Customizer 暴露，主题通过 `config_schema` / `token_bindings` 声明可调项。

### 8.4 CSS 净化与作用域规则

主题 CSS 在 **打包、安装、下发三个环节** 都会过同一套服务端净化器（`internal/services/integration/theme/css_sanitize.go`），违规即拒绝：

1. **全部选择器必须限域在 `[data-urmail-skin="active"]` 之下**：选择器（含逗号分隔的每一段）的 **第一个复合选择器** 必须带该属性。例如：
   ```css
   /* ✅ */
   [data-urmail-skin="active"] [data-um-sidebar] { … }
   :root[data-urmail-skin="active"] { --um-color-primary: … }
   /* 暗色（推荐写法） */
   :root[data-urmail-skin="active"].dark,
   [data-urmail-skin="active"] .dark { … }

   /* ❌ 无作用域 / 作用域不在第一个复合选择器 */
   header { … }
   .btn [data-urmail-skin="active"] { … }
   ```
2. **at-rule 限制**：允许 `@media`、`@supports`、`@container`、`@layer`、`@keyframes`（含 `-webkit-`/`-moz-` 前缀）、`@font-face`（其内部规则同样受 URL 策略约束）；**禁止 `@import` 与 `@namespace`**。净化器是真正的词法扫描（含注释剥离与转义解码），`@\69mport`、`url(\68ttps://…)` 之类转义绕过无效。
3. **URL 策略**：`url()` 只允许 **包内相对路径**（不得含反斜杠、不得穿越出包）或白名单 `data:`（png/jpeg/webp/gif/avif/ico 图片与 woff/woff2/ttf/otf 字体）；禁止 `http(s):`、`//`、`javascript:` 等外部或绝对地址；同一声明中不得把 `attr()` 与 `url()`/`image-set()` 组合。
4. **大小上限**：单个样式表 2 MiB、词法 token 数 40 万、规则嵌套深度 16；包体积与资源上限见 `package_limits.go`。
5. 资源文件按魔数校验类型（图片 / 字体），后缀与内容不符会被拒绝。

**不要依赖核心内部实现细节**：不要选择 `[data-slot="card"]`、裸 `header`、shadcn/Tailwind 工具类、DOM 层级等。只使用 UI 契约暴露的稳定接口：`data-um-*` 属性（如 `[data-um-workspace]`、`[data-um-topbar]`、`[data-um-sidebar]`、`[data-um-mail-row]`）、状态属性（如 `data-selected`、`data-active`、`data-collapsed`）和 `--um-*` 变量。**完整清单以 [`sdk/UI_CONTRACT.md`](UI_CONTRACT.md) 为准**，可用 `node web/scripts/check-ui-contract.mjs <assets-dir>` 检查主题资源。

### 8.5 ESM 主题

```ts
import type { UrMailThemeContext } from "@urmail/sdk";
import { Region } from "@urmail/ui";

export default {
  id: "my-theme",
  register(ctx: UrMailThemeContext) {
    ctx.hooks.addFilter("theme.template:workspace.home", (Original) => function Home(props) {
      return (<><Region name="theme.my-theme.workspace.hero" /><Original {...props} /></>);
    });
  },
};
```

参考实现：`themes/frost`（`src/theme.tsx`）。

---

## 9. UI 契约与 `compatibility.ui_contract`

UI 契约是核心对扩展承诺的稳定 UI 表面：一组 `data-um-*` 属性与 `--um-*` CSS 变量。核心当前版本 **`CurrentUIContract = 1`**；扩展在 `compatibility.ui_contract` 声明所需的最小版本，省略等价于 `1`。

- 声明值 **大于** 核心当前版本 → 扩展不兼容，不会加载/激活。
- 核心新增契约项只会 **加不删**；删除或语义变化会提升契约版本。
- 契约清单与检查：[`sdk/UI_CONTRACT.md`](UI_CONTRACT.md)、`sdk/ui-contract.json`、`node web/scripts/check-ui-contract.mjs`。

---

## 10. 安全模式、看门狗与调试

### 10.1 三种「安全模式」

| 种类 | 范围 | 如何触发 / 退出 |
|---|---|---|
| **请求级安全模式** | 当前页面 | URL 加 `?safe_mode=1`；`GET /api/v1/workspace/extensions?safe_mode=1` 返回空扩展清单，主题回退内置默认，公共恢复页提供「退出安全模式」 |
| **全局恢复模式** | 整个平台的扩展加载 | `urmailctl safe-mode enable --reason "<原因>"` / `disable` / `status [--json]`（需宿主机 shell 与数据库权限；状态存于 `ops.recovery_mode_state`，工作台清单响应里 `safe_mode: true`） |
| **阶段级安全模式** | 单个后端钩子阶段 | 当某阶段受已批准的 `security_critical` fail-closed 钩子保护、而该插件被运行时禁用（崩溃循环、不兼容）或因发布者被撤销而停用时，该阶段自动进入安全模式（记录于 `integration.hook_stage_safe_mode` 并触发严重运维告警），避免阶段失去保护后静默放行；控制台列出并由超管 Step-Up 确认（ack）后恢复 |

全局恢复模式（`ops.recovery_mode_state`）下的行为：

- **前端**：不下发任何扩展 ESM，主题回退内置默认主题；认证、控制台与核心邮件功能照常运行。
- **后端钩子**：`auth.*`、`console.*`、`login.*` 阶段的插件钩子被旁路（应答 `allow`，故障扩展永远锁不住用户和管理员）；Filter/Action 型钩子中非 `security_critical` 的被旁路。**SMTP / 入库阶段（`smtp.inbound@1`、`smtp.submission@1`、`message.before_store@1`）不会因全局恢复模式被旁路**，仍按已批准的钩子运行。
- 对比：**阶段级安全模式**（未确认的 `hook_stage_safe_mode`）对 SMTP 类阶段应答 `defer`（`451 4.7.1`，对端重试、不丢信），对其余阶段应答 `allow`——这是有意的不对称。

### 10.2 前端启动看门狗

工作台启动时会在 `localStorage` 写入标记 `urmail.ext.boot`；若扩展加载导致白屏/崩溃，**连续 2 次** 启动失败后（`EXT_BOOT_FAILURE_THRESHOLD = 2`）下次进入自动以安全模式启动，并提示用户。标记在页面稳定 **2000 ms** 后清除（`EXT_BOOT_IDLE_CLEAR_MS`）。服务端返回 `safe_mode: true` 时也会进入同样的恢复界面。

### 10.3 调试技巧

- 先用 `?safe_mode=1` 确认问题是否来自扩展；再逐个禁用。
- 开发期可用 `URMAIL_EXTENSION_DEV_MODE=1` + `urmailctl plugin install --allow-unsigned`、`urmailctl theme install --allow-unsigned` 安装未签名包。**生产环境严禁开启**。
- 浏览器控制台关键字：`[sdk/extension]`（越权导航/API 被拦）、`[sdk/regions]`、`ExtensionTimeoutError`（加载超时）。
- 后端日志可搜：`pluginhost`、`hook`、`breaker`、`degraded`、`safe_mode`。
- 同一问题的完整应急步骤见 [`extension-incident-playbook`](../docs/extension-incident-playbook.md)。

---

## 11. 构建、打包、签名与发布

### 11.1 本地构建与打包

```bash
# 构建 urmailctl（本地核心源码）
cd urmail && go build -o /tmp/urmailctl ./cmd/urmailctl

# 插件：wasm + 前端 ESM
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
npm --prefix <前端目录> ci && npm --prefix <前端目录> run build   # 产出 dist/（目录名因插件而异）

# 打包（未签名，输出到临时目录；加 --key <私钥base64或文件路径> 才会签名）
/tmp/urmailctl plugin pack --dir . --out /tmp/my-plugin-1.0.0.urplug
/tmp/urmailctl theme pack --dir . --out /tmp/my-theme-1.0.0.urtheme   # 目录需含 manifest.json 与 dist/（可选 tokens.json、assets/、i18n/）

# 本地开发安装（仅开发环境）
URMAIL_EXTENSION_DEV_MODE=1 /tmp/urmailctl plugin install --allow-unsigned /tmp/my-plugin-1.0.0.urplug
```

`pack` 会按本核心的同一套校验（Manifest、CSS 净化、资源魔数、体积上限）检查包，**不通过就不会产出包**，所以本地 `pack` 通过即基本保证安装不会因格式被拒。

### 11.2 签名

发布者使用 Ed25519 私钥对规范化目录摘要签名，签名写入包内 `signature`。生产环境只接受受信发布者（`urmailctl plugin trust add|list|remove|revoke`）的签名；官方发布者 `urmail-official` 为内置，不能被移除或撤销。**私钥只存在于发布流水线的 secret，永不写入文档、仓库或日志**。

### 11.3 Catalog（目录）

官方分发通过已签名的 Catalog 索引（`urmailctl plugin catalog sign|verify`）。每个条目必须带 **`digest`**（`sha256:…`）；下载后核心会校验 digest，不一致报 `catalog: package digest mismatch`。索引携带单调递增的 `sequence` 与 `expires_at`：客户端拒绝低于已见 `sequence` 的回滚索引和已过期索引。完整流程与运维见 [`docs/plugin-release-runbook.md`](../docs/plugin-release-runbook.md)。

### 11.4 供应链规则

| 规则 | 行为 |
|---|---|
| digest 必填 | Catalog 条目没有 digest 即视为无效 |
| 同版本不可覆盖 | 同一 `(id, version)` 以不同 digest 再次安装被拒绝（插件与主题均如此）；改代码必须升版本号 |
| `sequence` 单调 | 防回滚 |
| `expires_at` | 过期 Catalog 不被采信 |
| 发布流水线固定 `URMAILCTL_REF` | 官方扩展仓库的发布 workflow 固定使用 core `v1.3.0` 构建 `urmailctl`，避免随 `main` 漂移 |
| 已知风险 | 目前未做「Catalog 签名密钥」与「包签名密钥」的拆分，见隔离方案 D9；密钥泄露的影响面是两者同时失效 |

### 11.5 发布顺序（3.1.0 / core v1.3.0）

1. core 打 `v1.3.0` tag（产出 `urmailctl` 构建链所需版本）；
2. 插件 / 主题仓库各自打 tag，CI 用固定的 `URMAILCTL_REF=v1.3.0` 构建、打包、签名；
3. 最后更新并签名 Catalog。

细节见 runbook。

---

## 12. 常见错误与排障

| 现象 / 错误 | 原因 | 处理 |
|---|---|---|
| `plugin: invalid manifest: schema_version … no longer supported` | 使用了 v1/v2/v3 清单 | 升级到 v4（补 `compatibility.core_sdk`、`frontend`/`backend_hooks`，删除 `ui_slots` 等） |
| `compatibility.core_sdk is required` | v4 必填 | 补 `"core_sdk": "^2.0.0"` |
| `hooks[i] fail-closed requires security_critical: true` | 声明了 `fail-closed` 但不是安全关键 | 去掉 `fail-closed`，或同时声明 `security_critical: true` 并取得批准 |
| `routes[i] auth "x" must be public` | 路由鉴权只支持 `public` | 删除 `auth` 或设为 `public`，在插件内自行鉴权 |
| 插件拿不到 `Cookie`/`Authorization`/`X-Urmail-*` | 公共路由请求头按白名单过滤 | 用认证 RPC 桥（§5.4）获取身份头 |
| 插件把 `req.Path` 当绝对路径拼接导致 404 | `Path` 现在是相对路径 | 用 `BasePath` 前缀拼绝对 URL |
| 主题安装失败：选择器未限域 | CSS 未带 `[data-urmail-skin="active"]` | 为每条选择器的第一个复合选择器加作用域 |
| 主题安装失败：外部资源 / `@import` | 违反 URL 策略 | 资源放进包内 `assets/`，相对路径引用 |
| 主题被判定不兼容、回退默认主题 | `compatibility.ui_contract` 大于核心版本，或 `core_sdk` 不满足 | 降低声明或升级核心 |
| `catalog: package digest mismatch` | 包内容与 Catalog 记录的 digest 不一致 | 重新打包并重签 Catalog，不要手改包 |
| 同版本重新安装被拒绝 | 包不可变 | 升版本号 |
| ESM 扩展不执行 | 未批准 `esm_authorized`、发布者变更、处于安全模式、或离开了 `/workspace/*` | 控制台批准；检查 `?safe_mode=1` 与 `safe_mode` 字段 |
| 工作台反复进入安全模式 | 启动看门狗命中（连续 2 次启动失败） | 修复扩展错误或禁用该扩展，再「退出安全模式」 |
| 收信变慢 / 大量 `451 4.7.1` | SMTP 阶段有已批准的 `security_critical` fail-closed 钩子且宿主不可达/超时，或该阶段处于未确认的阶段级安全模式 | 先恢复 plugin-host / 修复插件；确需放行时在控制台对该阶段做安全模式确认（ack），见 playbook |
| `ctx.api` 报 `Disallowed extension API URL` | 路径不在 `/api/` 或命中敏感前缀 | 使用认证 RPC 桥 `/api/v1/mailbox/plugins/<id>/rpc/…` |

---

## 13. 版本对照与迁移清单

| 项 | 旧 | 当前 |
|---|---|---|
| 插件 Manifest | v1 / v2 / v3 | **仅 v4** |
| 主题 Manifest | schema 1、`theme_type: skin/theme/app` | **仅 v2**，无 `theme_type` |
| 插件 HTTP 入口 | `/api/plugin/<id>/…` 等多入口，`Path` 含前缀 | **`/_plugin/<id>/…`**，`Path` 相对，`BasePath` 前缀 |
| 前端扩展点 | `ui_slots` / `nav_placement` / `command_actions` / `home_widgets` | Region + `@urmail/hooks`（注册进 Region/Filter） |
| 主题 CSS 变量 | `--vellum-*` | `--um-*` |
| 主题 CSS 选择器 | 可依赖核心内部结构 | 仅 `[data-urmail-skin="active"]` 限域 + `data-um-*` |
| 兼容声明 | `compatibility.core_sdk` | 额外 `compatibility.ui_contract`（当前 `1`） |
| 官方扩展版本 | 插件 3.0.x / Frost 3.0.x | 插件 / Frost **3.1.0**，核心 **v1.3.0** |

迁移插件（v3 → v4 / 本轮）：

1. `schema_version` 改为 `4`，补齐 `compatibility`（含 `core_sdk`），声明 `ui_contract: 1`；
2. 把 `ui_slots` / `nav_placement` / `command_actions` / `home_widgets` 改成 ESM 里的 `ctx.regions.register(...)` 与 `ctx.hooks.addFilter(...)`；
3. 后端处理 `HTTPRequest.Path` 的相对路径，使用 `BasePath`；
4. 检查是否依赖 `Cookie`/`Authorization`/`X-Urmail-*` 公共路由头（不会再送达）；
5. 如有安全类钩子，明确 `security_critical` / `fail_policy` / `timeout_ms`，并在升级说明中提示超管重新批准；
6. `urmailctl plugin pack` 本地通过后再发版。

迁移主题（Frost 3.0.x → 3.1.0 即这样做）：

1. 保持 Theme Manifest v2，新增 `compatibility.ui_contract: 1`，删除空字段与废弃字段；
2. CSS 中所有选择器改为 `[data-urmail-skin="active"]` 限域，暗色改用 `:root[data-urmail-skin="active"].dark, [data-urmail-skin="active"] .dark`；
3. 去掉对 `[data-slot="…"]`、裸标签（如 `header`）、框架 class 的依赖，改用 `data-um-*`；
4. 版本号在 manifest / package.json / README / 脚本中统一；
5. `urmailctl theme pack` 通过后发布。
