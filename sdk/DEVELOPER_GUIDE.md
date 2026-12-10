# urMail 官方应用开发指南

urMail 2.0 使用 Plugin Manifest v5、WASM Host ABI 3、Core SDK 3 和 UI 契约 2。此版本的扩展接口面向官方应用，第三方应用开发与分发暂未支持。UI 稳定属性和样式变量见 [UI 契约](UI_CONTRACT.md)。

## 应用包

应用包 `.urplug` 包含 `manifest.json`、`plugin.wasm` 及清单引用的 UI、静态资源和 i18n 文件。Go 应用使用 [plugin-go](plugin-go/) 的 WASM SDK。应用的 Go 模块和打包工具使用相同的核心版本，正式构建将 `URMAILCTL_REF` 固定为核心 tag。

清单示例适用于需要绑定账号的邮件来源。

```json
{
  "schema_version": 5,
  "kind": "plugin",
  "id": "sample-mail-source",
  "version": "1.0.0",
  "publisher": "urmail-official",
  "compatibility": {
    "urmail_version": ">=2.0.0 <3.0.0",
    "host_abi": "^3.0.0",
    "core_sdk": "^3.0.0",
    "ui_contract": 2
  },
  "scopes": [],
  "delegated_scopes": ["source.mail:read"],
  "providers": {
    "sources": [{ "kind": "mail", "id": "mail" }]
  },
  "config_schema": { "type": "object" }
}
```

包通过发布者签名和 digest 验证后才能安装。同一应用 ID 与版本的包内容必须保持一致。应用安装后先由管理员按全局、域、部门或组设置范围和批准所需权限，成员再通过应用授权入口授予 delegated scope。个人固定导航与授权独立，范围与授权在读取、调用和重试前都会重新判断。

```bash
make build-go
bin/urmailctl plugin pack --dir ./path/to/app --out /tmp/sample.urplug
```

以上命令生成本地候选包。正式工作流在发布机上签名并产出 GitHub Release 归档，再使用已验证的归档更新签名 Catalog。新权限经管理员批准后才启用。先验证旧包升级、范围迁移和新增权限的状态，再切换活动版本。

## Provider

[provider.go](plugin-go/provider.go) 定义调用信封。实现返回结构化 `ProviderResponse`，使用文本域提供本地化标题和错误。核心负责渲染表单、结构化结果和授权提示。后台执行应按 `request_id` 幂等，失败可重试的结果与终止错误应使用不同的协议状态。

| 能力 | 注册或 WASM 导出 |
| --- | --- |
| 导航、设置和能力发现 | `app.nav@1`、`settings.section@1`、`capability@1` |
| 首页小组件 | `dashboard.widget@1` → `on_widget` |
| 搜索 | `search.provider@1` → `on_search` |
| 通知来源、通知通道 | `notification.source@1`、`notification.channel@1` → `on_notify` |
| 事件订阅 | `event.subscribe@1` → `on_event` |
| 外部数据 | `source.mail@1`、`source.calendar@1`、`source.contacts@1` → `on_source` |
| 声明式操作 | `ui.action@1` → `on_ui_action` 或 iframe |
| AI 任务 | `ai.task@1` → `on_ai_task` |

- 邮件来源保留账号、文件夹、消息 ID 和分页游标。读取、标记和发送按原账号授权。
- 日历和联系人来源分别声明 `source.calendar:read`、`source.contacts:read` 成员权限，并在 `on_source` 处理 `snapshot` 操作。核心传入邮箱 ID 和空对象。成功时 `data` 为 `{"complete":true,"items":[{"key":"stable-id","content":"…"}]}`，每项包含唯一且稳定的上游标识和一个 iCalendar VEVENT 或 vCard 文档。空列表表示删除全部镜像条目。成员解除上游绑定时返回 `{"ok":false,"error":"SOURCE_FORBIDDEN"}`；临时故障应返回其他错误，核心保留上次完整快照。每个快照最多 2,500 项，整个宿主响应最多 8 MiB。
- 处理事件与通知时以核心给出的请求标识去重。通知通道仅发送用户绑定并开启的通知。核心安全通知的站内投递由核心定义。
- AI Provider 实现配置解析、执行和回执查询。任务路由、云端同意、付费方、用量和默认摘要由核心管理。业务日志和错误载荷应省去邮件正文、提示词、密钥及模型输出。
- 保留邮件阶段钩子 `hooks[]`、登录审批 `approval.channel@1` 和公开 HTTP `handle_http`。阶段钩子须声明超时和故障策略。

## 前端与主题

首页小组件声明 `id`、`size`（`1x1` 或 `2x1`）及可选 `refresh_seconds`。`on_widget` 收到 `operation: "read"` 后返回 `WidgetData`，包括纯文本标题、可选计数和图标，以及带工作台链接的条目。每个小组件独立刷新和重试。[WidgetData](plugin-go/widget.go)

声明式 UI 操作的 `point` 必须列在 UI 契约中。有 `page` 的操作由宿主打开 iframe，页面通过 `getContext().action_context` 获取所选对象 ID。其余操作调用 `on_ui_action`，`operation` 为 `invoke`。宿主设置 `mailbox_id` 并重新核对成员权限，传入上下文只含选中的文件夹、邮件 UID / UIDVALIDITY、任务或笔记 ID。

声明式扩展点见 [UI 契约](UI_CONTRACT.md)。应用面板由核心页面以不透明源 iframe 承载，浏览器脚本只在 iframe 内运行。宿主按窗口、操作和上下文校验 Bridge 请求。需要兼容已登记公开地址的交互应用，在清单中声明 `kind: "sandbox"` 路由，配套的 `bridge_path` 使用该应用下的公开 HTTP API。

主题包 `.urtheme` 使用 Theme Manifest v3。使用 `class: "base"` 声明互斥的基础主题，使用 `class: "supplement"` 声明可叠加主题。主题由有作用域的 CSS、Token、i18n、样式变体和可选配置表单构成。

```bash
bin/urmailctl theme pack --dir ./path/to/theme --out /tmp/sample.urtheme
```

准备发版时验证登录、控制台、已获准的内置应用、应用旧地址、权限撤销、全局安全模式，以及该包在没有其他插件时的行为。
