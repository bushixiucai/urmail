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

| 能力                 | 注册或 WASM 导出                                                        |
| -------------------- | ----------------------------------------------------------------------- |
| 导航、设置和能力发现 | `app.nav@1`、`settings.section@1`、`capability@1`                       |
| 首页小组件           | `dashboard.widget@1` → `on_widget`                                      |
| 搜索                 | `search.provider@1` → `on_search`                                       |
| 通知来源、通知通道   | `notification.source@1`、`notification.channel@1` → `on_notify`         |
| 事件订阅             | `event.subscribe@1` → `on_event`                                        |
| 外部数据             | `source.mail@1`、`source.calendar@1`、`source.contacts@1` → `on_source` |
| 声明式操作           | `ui.action@1` → `on_ui_action` 或 iframe                                |
| AI 任务              | `ai.task@1` → `on_ai_task`                                              |

- 邮件来源保留账号、文件夹、消息 ID 和分页游标。读取、标记和发送按原账号授权。
- 日历和联系人来源分别声明 `source.calendar:read`、`source.contacts:read` 成员权限，并在 `on_source` 处理 `snapshot` 操作。核心传入邮箱 ID 和空对象。成功时 `data` 为 `{"complete":true,"items":[{"key":"stable-id","content":"…"}]}`，每项包含唯一且稳定的上游标识和一个 iCalendar VEVENT 或 vCard 文档。空列表表示删除全部镜像条目。成员解除上游绑定时返回 `{"ok":false,"error":"SOURCE_FORBIDDEN"}`；临时故障应返回其他错误，核心保留上次完整快照。每个快照最多 2,500 项，整个宿主响应最多 8 MiB。
- 处理事件与通知时以核心给出的请求标识去重。通知通道仅发送用户绑定并开启的通知。核心安全通知的站内投递由核心定义。
- AI Provider 实现配置解析、执行和回执查询。任务路由、云端同意、付费方、用量和默认摘要由核心管理。业务日志和错误载荷应省去邮件正文、提示词、密钥及模型输出。
- 保留邮件阶段钩子 `hooks[]`、登录审批 `approval.channel@1` 和公开 HTTP `handle_http`。阶段钩子须声明超时和故障策略。

## Provider 类别与契约对照（10 类 / 13 契约）

设计文档常说「10 类 Provider」，代码中登记的是 13 个契约（`ProviderXxx` 常量，位于 [provider.go](plugin-go/provider.go)）。差异来自通知（来源 + 通道）与外部数据源（邮件 / 日历 / 联系人）各合并为一类：

| 类别（设计文档）     | 代码契约（`name@N`）                                      | Go 常量                                                                  |
| -------------------- | --------------------------------------------------------- | ------------------------------------------------------------------------ |
| 导航与整页应用       | `app.nav@1`                                               | `ProviderNavigation`                                                     |
| 首页小组件           | `dashboard.widget@1`                                      | `ProviderWidget`                                                         |
| 声明式设置           | `settings.section@1`                                      | `ProviderSettings`                                                       |
| 统一搜索             | `search.provider@1`                                       | `ProviderSearch`                                                         |
| 通知（来源 + 通道）  | `notification.source@1`、`notification.channel@1`         | `ProviderNotificationSource`、`ProviderNotificationChannel`              |
| 事件订阅             | `event.subscribe@1`                                       | `ProviderEvent`                                                          |
| 外部数据源           | `source.mail@1`、`source.calendar@1`、`source.contacts@1` | `ProviderMailSource`、`ProviderCalendarSource`、`ProviderContactsSource` |
| 命令动作与 UI 扩展点 | `ui.action@1`                                             | `ProviderUIAction`                                                       |
| Capabilities         | `capability@1`                                            | `ProviderCapability`                                                     |
| AI 任务              | `ai.task@1`                                               | `ProviderAITask`                                                         |

- 10 类 = 13 个契约（通知 ×2、数据源 ×3）。清单里按契约名（`name@N`）声明，而不是按「类别」。
- 新增 Provider 类型沿用同一命名规则；在契约包（`.urpack`）后置之前，随核心版本以内建描述符登记（见 [应用扩展性设计](../docs/urmailcn-app-extensibility-design.md) 附录 B）。
- 邮件管线阶段钩子（`hooks[]`）不属于 Provider 契约，单独登记在契约注册表的 `Hooks` 中。

## host_call（ABI 3.1.0）

ABI 3.1.0 新增宿主函数 `host_call`，是后续所有宿主能力的**唯一新增入口**：新能力只在核心增加一个 `capability@N` 处理器，不再新增 WASM 导出函数。既有宿主函数（`host_api_call`、`http_request`、`kv_*`、`mail_imap_op`、`mail_smtp_send`、`log`、`now_unix`、`random_bytes`）保持不变。使用 `host_call` 的应用必须在清单中声明 `compatibility.host_abi` 为 `^3.1.0`（导入了 `host_call` 的模块无法在 3.0 宿主上实例化，由兼容性检查拒绝安装）。

Go 应用使用 [host_call.go](plugin-go/host_call.go)：

```go
var out struct{ Items []json.RawMessage `json:"items"` }
err := plugingo.HostCall("core:workspace@1", "tasks.list", map[string]any{"limit": 20}, &out)
var hce *plugingo.HostCallError
switch {
case err == nil:
case errors.Is(err, plugingo.ErrHostCallUnsupported): // 宿主不支持 host_call，降级
case errors.As(err, &hce): // hce.Code、hce.MessageKey
}
```

`HostCall` 自动生成 `request_id`；需要重试且保证幂等时用 `HostCallWithRequestID` 在各次重试间复用同一个键。

**输入**（JSON）：`{"capability":"core:workspace@1","op":"tasks.list","request_id":"…","payload":{…}}`。`capability` 与 `op` 必填；`request_id` 为 ≤128 字符的无控制字符字符串，**写 op 必填**，只读 op 可省略。`op` 的命名空间由对应能力定义。

**输出**（JSON）：`{"ok":true,"data":{…}}` 或 `{"ok":false,"error":"<错误码>","message_key":"<i18n 键>"}`。失败响应可带仅供诊断的 `message`（不含内部细节），并回显 `request_id`。`message_key` 必须经文本域渲染，不直接展示 `message`。

| 错误码                   | 含义                                                                                                                                           | 处理建议                          |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------- |
| `HOST_CAPABILITY_DENIED` | 能力未在清单 `host_capabilities` 声明，或管理员未批准（语义同宿主的 `ErrHostCapabilityDenied`）                                                | 不重试；提示管理员批准            |
| `CAPABILITY_UNAVAILABLE` | 能力已批准，但当前核心没有该能力的处理器（占位能力 `core:workspace@1`、`core:collections@1`、`core:jobs@1`、`core:broker@1` 在 M1 之前均如此） | 降级，不重试                      |
| `SYNC_HOOK_FORBIDDEN`    | 在同步钩子阶段调用了被禁止的能力或写 op（见下）                                                                                                | 把工作移到事件、jobs 或后台任务   |
| `FORBIDDEN`              | 核心拒绝了调用主体：所需 scope 未获管理员批准、成员未授予、应用未对该邮箱启用，或调用上下文无效（见「调用上下文与主体模型」）                  | 不重试；提示管理员或成员授权      |
| `RATE_LIMITED`           | 该应用并发在途数已达上限                                                                                                                       | 退避后重试（同一个 `request_id`） |
| `EXPORT_MISSING`         | 宿主要调用插件的可选导出，但插件未导出（见下）                                                                                                 | 视为未声明对应能力，不是故障      |
| `INVALID_REQUEST`        | 请求 JSON 或字段非法、请求体超过 8 MiB、写 op 缺少 `request_id`                                                                                | 修正请求                          |
| `OP_UNKNOWN`             | 该能力不支持此 `op`                                                                                                                            | 修正请求                          |
| `RESPONSE_TOO_LARGE`     | 响应超过 8 MiB                                                                                                                                 | 缩小范围或分页                    |
| `INTERNAL`               | 处理器内部错误（细节仅写宿主日志）                                                                                                             | 可有限重试                        |

处理器可以返回自己定义的其他稳定错误码（例如配额类），同样带 `message_key`。SDK 把全部失败映射为 `*plugingo.HostCallError{Code, MessageKey, Message}`，并让 `errors.Is` 可匹配 `ErrHostCapabilityDenied`、`ErrCapabilityUnavailable`、`ErrSyncHookForbidden`、`ErrRateLimited`、`ErrForbidden`。

**幂等**：`request_id` 原样透传给处理器作为幂等键。同一应用对同一能力、同一 `request_id` 的重复写调用，处理器必须返回首次的结果而不是重复执行；这使 `RATE_LIMITED`、超时或实例崩溃后的重试安全。

**响应上限**：序列化后的完整响应不超过 8 MiB；超出时返回 `RESPONSE_TOO_LARGE` 而不是截断。各能力可以定义更小的上限（例如 `core:broker@1` 为 1 MiB）。

**同步钩子限制（EX-32）**：在 `smtp.inbound`、`message.before_store`、`smtp.submission`、`auth.before_login`、`mail.compose.before_send` 等同步阶段内，`host_call` 只允许极短的**只读** op。`core:jobs@1`、`core:broker@1` 以及任何写 op 一律返回 `SYNC_HOOK_FORBIDDEN`，处理器不会被调用。写 op 由处理器声明的 op 元数据（`ReadOnly`）判定，调用方无法自报。同步阶段内 `host_api_call` 的 POST 请求仍按既有规则拒绝。

**并发在途上限**：每个应用对实例池设并发在途上限，默认为 `wasm.max_instances` 的一半（至少 1）。`host_call`、`core:broker@1` 与事件广播共用同一额度；超额立即返回 `RATE_LIMITED`，不排队，以免实例池被耗尽。

**调用上下文与主体模型（EX-31）**：`core:workspace@1`、`core:collections@1`、`core:jobs@1`、`core:broker@1` 的处理器运行在核心网关；插件宿主把 `host_call` 经 `POST /api/plugin/v1/call` 转发给网关，并附带**核心签名的调用上下文**（头 `X-Urmail-Call-Context`，短时有效，绑定应用、请求体、同步钩子标志与 broker 深度；复用既有 `URMAIL_PLUGIN_HOST_CONTROL_SECRET`，不引入新密钥）。应用既不能伪造该头，也不能经 `host_api_call` 访问 `/api/plugin/v1/call`。网关据此判定三类调用主体，每次调用都重新复核应用启用状态：

| 主体                        | 何时成立                                                                                                            | 邮箱来源                                                                         | 授权检查                                                                                                                       |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `delegated`（成员委托）     | 核心发起的调用（Provider 调度、事件、jobs）：宿主带着核心签名的邮箱上下文转发                                       | 核心签名的调用上下文，应用无法自行断言；请求里的 `mailbox_id` 若给出必须与之一致 | 应用对该邮箱已启用（启用范围）；op 所需 scope 已获管理员批准，且该成员已授予（组织级 scope 只需管理员批准）                    |
| `app_initiated`（应用发起） | 无核心上下文，调用方在请求中给出 `mailbox_id`（如由外部事件驱动的 Telegram 流程，用 `plugingo.HostCallForMailbox`） | 应用提供，核心逐项校验                                                           | 与既有邮箱数据面相同：管理员批准的 scope ∩ 成员授予 scope ∩ 账号链接 / 同意未撤销 ∩ 域名范围与可见性，并复核应用对该邮箱已启用 |
| `app_service`（应用服务）   | 无邮箱，op 声明允许                                                                                                 | 无                                                                               | op 所需 scope 必须全部是管理员批准的**组织级 scope**（默认前缀 `app:`，完整目录见 scope 目录）                                 |

分发顺序：认证 → 能力已获管理员批准（否则 `HOST_CAPABILITY_DENIED`）→ 处理器存在（否则 `CAPABILITY_UNAVAILABLE`）→ op 存在（否则 `OP_UNKNOWN`）→ 同步钩子与 `request_id` 规则 → 主体判定与 scope 检查（不满足返回 `FORBIDDEN`）→ 调用处理器。应用代码**不要**在 payload 里携带身份或邮箱字段；邮箱只通过核心上下文或 `HostCallForMailbox` 表达，并且永远会被核心复核。`FORBIDDEN` 不区分具体原因，避免泄露授权拓扑。

**可选导出探测**：ABI 3.1.0 新增的可选导出 `on_provider`、`on_job`、`on_mcp_tool`、`on_rule_condition`、`on_rule_action` 不是必需的。宿主调用前通过统一的探测辅助函数检查：插件缺少该导出时返回 `EXPORT_MISSING`，既不崩溃，也不计入插件失败或熔断统计，其余功能不受影响。应用只需导出自己声明了的能力对应的函数。

## 工作台数据 API（`core:workspace@1`）

应用经 `host_call("core:workspace@1", op, payload)` 读写成员的任务、笔记、日历事件、联系人，并读取组织通讯录。它不是第二套数据层：所有读写走与工作台 UI 相同的服务层，因此成员权限、范围、行级安全与业务校验与 UI 完全一致，审计也进入既有审计管线。使用前须在清单 `host_capabilities` 声明 `core:workspace@1` 并获管理员批准。

### scope 目录

| 资源       | 成员 scope（`delegated_scopes[]`，成员授予）                     | 组织级 scope（`scopes[]`，管理员批准，仅应用服务主体）               |
| ---------- | ---------------------------------------------------------------- | -------------------------------------------------------------------- |
| 任务       | `workspace.tasks:read` / `:write` / `:delete` / `:bulk_write`    | `app:workspace.tasks.read` / `.write` / `.delete` / `.bulk_write`    |
| 笔记       | `workspace.notes:read` / `:write` / `:delete`                    | `app:workspace.notes.read` / `.write` / `.delete`                    |
| 日历       | `workspace.calendar:read` / `:write` / `:delete`                 | `app:workspace.calendar.read` / `.write` / `.delete`                 |
| 联系人     | `workspace.contacts:read` / `:write` / `:delete` / `:bulk_write` | `app:workspace.contacts.read` / `.write` / `.delete` / `.bulk_write` |
| 组织通讯录 | `workspace.directory:read`（**没有写 scope**）                   | `app:workspace.directory.read`                                       |

调用数据 API 时，成员 scope 须同时获得管理员批准（`scopes[]`，上限）和成员授予（`delegated_scopes[]` 声明 + 成员同意），缺一不可；组织级 scope 只能写在 `scopes[]`，写进 `delegated_scopes[]` 或使用未登记的 `workspace.*` / `app:workspace.*` 名称会被清单校验拒绝。删除、批量写入，以及全部组织级 scope 属于高风险 scope，安装 / 升级审批时单独标出。

### op

读：`tasks.list` / `tasks.get`、`notes.spaces.list` / `notes.list` / `notes.get`、`calendar.events.list` / `calendar.events.get`、`contacts.list` / `contacts.get`、`directory.people.list` / `directory.people.get`。
写：`tasks.create` / `update` / `delete` / `create_batch`、`notes.create` / `update` / `delete`、`calendar.events.create` / `update` / `delete`、`contacts.create` / `update` / `delete` / `create_batch`。

- 列表一律游标分页：`{"limit":50,"cursor":0}`（默认 50，上限 200），返回 `{"items":[…],"next_cursor":N}`，`next_cursor` 为 0 表示没有更多。
- 载荷是严格 JSON：出现未知字段返回 `INVALID_PARAMS`。事件和联系人的更新、删除须带 `version`（乐观并发），版本过期返回 `CONFLICT`。
- 软删除：联系人、事件删除后不可读；笔记与任务按 UI 现有语义删除。
- 批量上限 50 条（`BATCH_TOO_LARGE`）；批量按条独立执行并逐条返回结果，崩溃重试是「至少一次」，应配合业务去重。
- 日历列表默认返回当月；重复事件按存储形态返回（不展开实例）。笔记正文（`content_md`）只在 `get` / 写入响应中出现，列表不带正文。

### 三类主体

| 主体                        | 成立条件                                                                                                        | 数据范围                                                                                                  |
| --------------------------- | --------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| `delegated`（成员委托）     | 核心发起的调用（Provider / 事件 / jobs），邮箱来自核心签名上下文                                                | 该成员自己的数据；应用已对其启用、成员已授予所需 delegated scope                                          |
| `app_initiated`（应用发起） | 应用在请求里带 `mailbox_id`（`HostCallForMailbox` 或 REST 的 `?mailbox_id=`），核心按邮箱数据面同等规则逐项校验 | 同上                                                                                                      |
| `app_service`（应用服务）   | op 名加前缀 `service.`（如 `service.tasks.list`）；管理员为该应用批准了**范围 + scope 集合**（见下）            | 只读；必须在 payload 的 `mailbox_id` 指定被读取的邮箱（目录除外），且该邮箱在批准范围与应用安装域名范围内 |

要点：

- **没有「代他人写入」**：成员委托与应用发起的写入，owner 恒为主体邮箱；任务指派人只能是自己（`ASSIGNEE_NOT_SELF`）。主体邮箱之外的 `mailbox_id` 一律是 `CROSS_MAILBOX_DENIED`（不会被静默忽略）。
- **应用服务主体一律不能写**（`service.*` 只有只读 op，其余返回 `SERVICE_WRITE_DENIED` / `OP_UNKNOWN`）。首期没有「目录导入」之类的服务端写白名单；需要写入成员数据的场景请使用成员委托。
- 应用服务主体的范围由管理员在控制台设置：`PUT /api/v1/plugins/{id}/service-grant`，请求 `{"range_kind":"all|domains|departments|groups","domain_ids":[],"department_ids":[],"group_ids":[],"allowed_scopes":["app:workspace.tasks.read"]}`；`allowed_scopes` 必须是应用已获批准的组织级 scope。`DELETE` 撤销，立即生效。每次访问都会重新核对应用启用状态、授权范围、邮箱启用范围与域名范围。目录结果同样按该范围过滤。
- 团队范围（`scope_type=team`）的任务与 UI 一致，对全体活跃成员可见。

### 幂等、限速与错误

- 写 op 必须带 `request_id`（≤128 字符的可见 ASCII）。同一 `request_id` 重放返回首次创建的资源（核心只保存资源引用，重放时重新读取，不保存请求或响应正文）；幂等键按「租户 + 应用 + 主体邮箱」隔离：不同邮箱可以使用相同的 `request_id`（确定性 ID 的应用可跨邮箱写入），各自独立、互不重放；同一邮箱内同一键配不同载荷返回 `IDEMPOTENCY_KEY_REUSED`；首次尚在执行返回 `IDEMPOTENCY_IN_PROGRESS`。失败不占用键，修正后可复用同一键。幂等记录保留 24 小时。
- 按应用限速：读 600 次/分钟、写 120 次/分钟，超出返回 `RATE_LIMITED`（带 `Retry-After`）。
- 授权类失败经 `host_call` 统一为 `FORBIDDEN`，`message` 给出细分码：`APP_DISABLED`、`SCOPE_DENIED`、`DELEGATED_SCOPE_DENIED`、`CROSS_MAILBOX_DENIED`、`MAILBOX_NOT_ALLOWED`、`SERVICE_GRANT_REQUIRED`、`SERVICE_SCOPE_DENIED`、`OUT_OF_RANGE`、`SERVICE_WRITE_DENIED`、`ASSIGNEE_NOT_SELF`、`READ_ONLY_SOURCE`（只读来源的日历 / 联系人，如订阅日历）。其余码：`NOT_FOUND`、`CONFLICT`、`INVALID_REQUEST`、`BATCH_TOO_LARGE`、`RATE_LIMITED`。核心不区分「资源不存在」与「无权访问」之外的细节。

### REST 等价入口

不使用 `host_call` 的应用可通过 `host_api_call` 调用 `POST /api/plugin/v1/workspace/{op}`：请求体即 payload，幂等键放请求头 `Idempotency-Key`（或 `?request_id=`），默认是应用发起主体（必须带 `?mailbox_id=`），`?principal=app_service` 为应用服务主体。响应成功体即数据本身（重放时带 `Idempotent-Replayed: true`），失败为 problem JSON。REST 与 `host_call` 共用同一服务层与同一套校验，且同样要求 `core:workspace@1` 已获批准。

### 审计

每次成功调用（含读）和被拒绝的调用（限速除外）写入审计日志（`compliance.plugin_audit_logs`），新增字段 `acting_app`（调用的应用）、`on_behalf_of`（成员委托 / 应用发起时为成员邮箱地址；应用服务主体为空）、`actor_kind`（`member` / `system`）。审计只记录操作、主体、资源 ID、`request_id` 与错误码，**不含标题、正文或联系人内容**。

## 声明式集合（`core:collections@1`）

应用在清单里**声明**自己的结构化数据集合（schema、索引、可见性、保留期、配额），核心负责存储、授权、校验、配额与变更事件；应用经 `host_call("core:collections@1", op, payload)` 读写，不需要自带数据库。使用前须在清单声明 `host_capabilities: ["core:collections@1"]` 并获管理员批准；使用 `collections[]` 的清单必须是 Manifest v5，且 `compatibility.urmail_version` 下限不低于 `2.7.0`（旧核心会过滤掉它）。

### 清单声明

```json
"collections": [{
  "name": "deals",
  "schema_version": 1,
  "schema": {
    "type": "object",
    "required": ["title", "stage"],
    "properties": {
      "title":  {"type": "string", "maxLength": 200, "searchable": true},
      "stage":  {"type": "string", "enum": ["lead", "won", "lost"]},
      "amount": {"type": "integer", "minimum": 0},
      "due":    {"type": "string", "format": "date-time"},
      "code":   {"type": "string", "maxLength": 40}
    }
  },
  "indexes": [
    {"name": "by_stage_due", "fields": ["stage", "due"]},
    {"name": "by_amount",    "fields": ["amount"]},
    {"name": "by_code",      "fields": ["code"], "unique": true}
  ],
  "visibility": ["owner", "app", "scoped"],
  "retention": {"soft_delete_days": 30},
  "quota": {"max_records": 100000, "max_bytes": 104857600}
}]
```

- **schema** 是 JSON Schema 2020-12 的受限子集：`object` / `string` / `number` / `integer` / `boolean` / `array`（元素为标量）；支持 `required`、`enum`、`minimum` / `maximum`、`minLength` / `maxLength`、`pattern`、`format`（`date`、`date-time`、`email`）、`additionalProperties`。嵌套深度 ≤ 3，属性 ≤ 64，节点 ≤ 512；单条记录 ≤ 256 KiB。不认识的关键字会被拒绝，而不是被忽略。
- **indexes**：只有在 `indexes[]` 里声明的字段才能用于过滤、排序、分组与聚合。每个索引 ≤ 2 个字段，每个集合 ≤ 8 个索引，每个应用 ≤ 16 个集合。被索引字段必须是 schema 里已声明的**顶层标量字段**。核心不会为应用运行任何 DDL：数据存放在固定的类型化槽位列上（每个集合最多 4 个文本、4 个数值、4 个时间戳、2 个布尔被索引字段），并使用固定的复合索引。超出槽位容量的声明在安装时被拒绝。文本索引字段默认 `maxLength` 为 512。
- **unique**：在 `owner` 可见性下按（所有者）唯一，`app` 下全应用唯一，`scoped` 下按范围唯一；软删除后释放。**只能在新集合的首个版本声明**，之后不能给已有数据的集合新增唯一索引。
- **visibility**：允许的可见性模式（缺省仅 `owner`）。记录创建时选定可见性，**之后不可更改**：
    - `owner`：仅创建者邮箱可见；
    - `app`：应用启用范围内的全部成员可见（复用应用的启用范围，即 `app_access_policies`）；
    - `scoped`：创建时给出 `scope: {"kind": "domain|department|group", "ref": <id>}`，范围内的成员可见；成员离开范围即刻失去访问（按成员**当前**范围实时计算）。
- **retention.soft_delete_days**：软删除后保留天数（默认 30，最大 3650），到期后物理清除。
- **quota**：`max_records`（默认 10 万，上限 1000 万）、`max_bytes`（默认 100 MiB，上限 10 GiB）。超限返回 `COLLECTION_QUOTA_RECORDS_EXCEEDED` / `COLLECTION_QUOTA_BYTES_EXCEEDED`。运维可以按集合覆盖配额（服务层 `SetQuotaOverride`，控制台入口后续提供）。
- **searchable**：在 schema 的字符串属性上加 `"searchable": true`（每个集合 ≤ 4 个，不含日期）即可进入工作台统一搜索，结果类型为 `record`。搜索只匹配调用成员**可见**的记录，成员须已授予 `collections:read`；搜索词不会发给任何插件，也不会写入日志。`searchable` 字段没有索引，适合中小规模集合。

### 演进与降级

升级应用时核心对账 `collections[]`，**只允许纯增量演进**：新增可选字段、新增索引、放宽约束、新增可见性模式。以下属于破坏性变更，会让启用 / 升级被拒绝并返回 `COLLECTION_BREAKING_CHANGE`：删除字段、改变字段类型或 `format`、新增必填字段、收紧范围或长度约束、删除 `enum` 值或给已有字段新增 `enum`、新增或修改 `pattern`、`additionalProperties` 由 `true` 改为 `false`、不提升 `schema_version` 就修改 schema、`schema_version` 变小、移除可见性模式。新增被索引字段会对存量记录回填，回填完成前该字段返回 `COLLECTION_INDEX_BUILDING`。

回滚到更低 `schema_version` 的应用版本时，集合变为**只读**（写返回 `COLLECTION_READ_ONLY`，读仍然可用），数据不动；新版本不再声明的集合标记为退役（`COLLECTION_RETIRED`），数据保留，重新声明后恢复。卸载与停用都**不删除数据**；清除数据只能走显式的清除函数（服务层 `PurgeApp`），它要求超级管理员并通过 Step-Up 验证（HTTP 入口后续提供）。

### scope 与 op

| scope（`scopes[]` 批准 ∩ `delegated_scopes[]` 成员授予） | 允许的 op                                    |
| -------------------------------------------------------- | -------------------------------------------- |
| `collections:read`                                       | `describe` `get` `query` `count` `aggregate` |
| `collections:write`                                      | `insert` `delete`                            |
| `collections:read` + `collections:write`                 | `update`（会回传合并后的记录）               |

集合数据始终属于**成员**：只接受 `delegated`（核心签名上下文）与 `app_initiated`（带 `mailbox_id`，核心逐项校验）主体，应用服务主体一律 `FORBIDDEN`。所有读写都在数据库行级安全约束下执行，可见性判定由数据库完成，应用无法绕过。

| op          | payload                                                                                                | 返回                                  |
| ----------- | ------------------------------------------------------------------------------------------------------ | ------------------------------------- |
| `insert`    | `{collection, data, visibility?, scope?}`（写，需 `request_id`）                                       | 记录                                  |
| `get`       | `{collection, id}`                                                                                     | 记录                                  |
| `update`    | `{collection, id, data, merge?, if_version?}`（写）；`merge=true` 按顶层键合并，值为 `null` 的键被移除 | 记录（`version` 加一）                |
| `delete`    | `{collection, id, if_version?}`（写）                                                                  | `{id, version, deleted:true}`，软删除 |
| `query`     | `{collection, filter?, sort?, limit?, cursor?}`                                                        | `{records, next_cursor?}`             |
| `count`     | `{collection, filter?}`                                                                                | `{count}`                             |
| `aggregate` | `{collection, filter?, group_by?, aggregates:[{fn, field?, as?}]}`                                     | `{groups, truncated?}`                |
| `describe`  | `{}`                                                                                                   | 本应用可见的集合声明、用量与配额      |

- **过滤**：`{"field":"stage","op":"eq|in|range|prefix|contains","value":…}`，`in` 用 `values`（≤ 100），`range` 用 `gt` / `gte` / `lt` / `lte`；每次最多 16 个条件。`prefix` 走索引，`contains` 是子串匹配、**没有索引**，只应与其他索引条件组合使用。系统字段 `_created_at`、`_updated_at`、`_visibility`、`_owner` 总是可用。使用未在 `indexes[]` 声明的字段返回 `COLLECTION_FIELD_NOT_INDEXED`。
- **排序与分页**：`sort` ≤ 2 个键（缺省 `_updated_at` 降序，并以 `id` 作稳定的次序）；`limit` 默认 50、上限 200；返回的 `next_cursor` 是绑定了该查询的游标，换了过滤 / 排序再使用会返回 `COLLECTION_INVALID_CURSOR`。按槽位字段排序时，该字段为空的记录不出现在结果里。
- **聚合**：`fn` 为 `count` / `sum` / `min` / `max` / `avg`，最多 8 项，`group_by` ≤ 2 个被索引字段，结果最多 1000 组（超出时 `truncated: true`）。
- **写**：`data` 先按 schema 校验（错误只含字段路径与规则，不含值）。`request_id` 是幂等键：同一键重放返回首次结果（`replayed: true`），同一键配不同内容返回 `COLLECTION_REQUEST_ID_REUSED`；幂等账本保留 7 天，只存请求摘要。`if_version` 启用乐观并发，版本不一致返回 `COLLECTION_VERSION_CONFLICT`。

### 变更事件

每次写入由数据库触发器在同一事务内写入 outbox：`collection.<app_id>.<name>.created|updated|deleted`。事件载荷**只含**记录 ID、版本、所有者邮箱 ID、可见性与范围标识和时间，不含集合内容。事件目前只写入 outbox，不会投递给外部 webhook 或通用事件订阅（避免绕过集合的可见性规则）；面向应用的订阅投递随后续里程碑提供。邮箱删除时该邮箱的 `owner` 记录会被软删除并产生 `deleted` 事件。

### 错误码

稳定的集合错误码（可依赖）：`COLLECTION_NOT_FOUND`、`COLLECTION_RECORD_NOT_FOUND`（记录不存在与无权访问不可区分）、`COLLECTION_FIELD_NOT_INDEXED`、`COLLECTION_INVALID_QUERY`、`COLLECTION_INVALID_CURSOR`、`COLLECTION_INDEX_BUILDING`、`COLLECTION_SCHEMA_VIOLATION`、`COLLECTION_RECORD_TOO_LARGE`、`COLLECTION_VISIBILITY_NOT_ALLOWED`、`COLLECTION_UNIQUE_VIOLATION`、`COLLECTION_VERSION_CONFLICT`、`COLLECTION_REQUEST_ID_REUSED`、`COLLECTION_QUOTA_RECORDS_EXCEEDED`、`COLLECTION_QUOTA_BYTES_EXCEEDED`、`COLLECTION_READ_ONLY`、`COLLECTION_RETIRED`、`COLLECTION_BREAKING_CHANGE`（仅安装 / 升级时）；授权类失败统一为 `FORBIDDEN`，请求非法为 `INVALID_REQUEST`。错误信息只含字段路径、规则与错误码，**不含集合内容**；审计同样不记录集合内容。

## jobs / 自定义事件 / 能力调用

三者都走 `host_call`（见上），使用前在清单 `host_capabilities` 声明 `core:jobs@1` / `core:broker@1` 并获管理员批准。三者都**不能**在同步钩子内调用；调用链（事件 → 任务 → 能力调用 → 事件…）深度上限为 **3**，超出返回 `DEPTH_EXCEEDED`，用于终止环形调用。SDK 封装见 [jobs.go](plugin-go/jobs.go)。

### jobs（`core:jobs@1`）

| op                | 说明                                                                                                                                           |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `enqueue`（写）   | `at`（RFC 3339）、`delay`（如 `"90s"`）、`cron`（5 段）**恰好填写一个**；另有 `export`、`payload`、`idempotency_key`、`scopes`、`max_attempts` |
| `cancel`（写）    | 取消排队中或执行中的任务；已结束的任务重复取消是幂等的                                                                                         |
| `list` / `status` | 只读；成员委托主体只能看到自己邮箱的任务，应用级主体看到本应用全部任务                                                                         |

- **PostgreSQL 是唯一事实源**：调度器用 `SELECT … FOR UPDATE SKIP LOCKED` 认领到期任务，多实例互不重复；执行租约（默认 2 分钟）过期会被回收重排。投递语义是**至少一次**，`on_job` 必须幂等（`JobRequest.JobID` 与 `Attempt` 可用于去重）。
- **执行**：核心调用应用的可选导出 `on_job`（输入 `plugingo.JobRequest`，输出 `plugingo.JobResponse`）。未导出时任务以 `EXPORT_MISSING` 失败，**不重试、不计入熔断**。`ok=false` 按指数退避重试（默认 30 秒起、上限 1 小时，默认最多 5 次、可申请至 20 次）；`retry=false` 表示不再重试。`error` 只写稳定的大写错误码，**不要放邮件正文或任何内容**（它会被记录）。
- **撤权**：任务保存入队时的邮箱主体。**每次执行前**核心重新复核应用已批准且启用、`core:jobs@1` 仍获批准、应用仍对该邮箱启用、`scopes` 里列出的成员委托 scope 仍被授予；任何一项不再满足，任务直接失败（`ACCESS_DENIED`），应用代码不会被调用。应用被停用或繁忙 / 熔断时任务顺延，不消耗重试次数，累计超过 24 小时放弃。
- **配额**：每应用未结束任务总数 1000，每（应用，邮箱）100，每应用同时执行 4 个；`payload` ≤ 64 KiB，`at` / `delay` 最远 366 天；超限返回 `QUOTA_EXCEEDED`。同一 `idempotency_key`（缺省取 `request_id`）重复入队返回同一个任务。
- **cron**：5 段 `分 时 日 月 周`，支持 `*`、列表、范围、步长（`*/15`、`5-30/5`）、月 / 周的英文缩写与 `7 = 周日`；日与周同时限定时取「或」。默认 UTC，可在 `timezone` 填 IANA 时区。周期任务每次触发后排入下一个触发点；重试用尽不会终止周期任务，撤权才会。
- 清单 `ticks[]` 的行为不变；jobs 是它的补充，不是替代。

### 自定义事件

- **发布**：在清单 `events_published[]` 声明 `{name, version, subject, schema}`。事件 ID 恒为 `plugin.<app_id>.<name>.v<N>`，`subject` 为 `mailbox`（由核心填入邮箱）或 `admin`。`schema` 是可选的载荷 JSON Schema（受限子集），发布时校验。通过 `host_call("core:broker@1", "publish", {"event": "deal.won", "payload": {…}})` 发布；成员委托主体的邮箱取自核心上下文，应用级主体可在 `mailbox_id` 指定邮箱，但该邮箱必须已对本应用启用。
- **命名空间**：只能发布自己命名空间下**已声明**的事件；他人命名空间（`NAMESPACE_VIOLATION`）、内建事件或未声明事件（`EVENT_NOT_DECLARED`）一律拒绝。载荷 ≤ 64 KiB。发布者、主体与深度由核心写入信封，应用不能伪造。
- **订阅**：在 `providers.event_subscriptions` 声明完整事件 ID。订阅方 `on_event` 收到的 `payload` 是信封 `{event, publisher, subject:{kind, mailbox_id}, depth, data}`。
- **授权**：每次投递（含重试）前核心按**当前状态**复核。`mailbox` 事件要求订阅方**和**发布方都仍对该邮箱启用，被移出范围的邮箱不再收到事件；`admin` 事件要求订阅方 `domain_scope=all` 且已批准 `ops:read`。复核不通过的投递不重试。
- **语义**：沿用 outbox 与投递表，**至少一次**、不保证跨事件顺序；订阅方须以信封中的事件 ID 与业务键去重。自定义事件与能力调用、任务共用每应用的并发在途额度，额度不足时投递退避重试。

### 能力调用（`core:broker@1`，op `call`）

1. 提供方在清单 `provides[]` 声明自定义能力 `cap:<提供方 app_id>.<name>@N`（只能声明自己命名空间的能力），并经 `handle_http` 处理调用；可在 `providers.capabilities` 以能力 ID 为 `key`、`{"timeout_ms": N}` 为 `value` 声明超时（默认 5 秒，范围 100 毫秒到 30 秒）。
2. 调用方在清单 `requires[]` 声明依赖。
3. **管理员批准绑定**（`POST /api/open/v1/plugins/capability-bindings`，仅超级管理员且需 step-up；`GET` 可查看每个 `requires` 是 `approved`、`unbound` 还是 `provider_missing`）。批准的是「调用方 → 提供方 + 能力」三元组，卸载任一方应用绑定即清除。`events_published`、`provides`、`requires` 的新增都计入升级权限差异，需要重新批准。
4. 调用方 `host_call("core:broker@1", "call", {"capability":"cap:billing.quote@1","method":"POST","path":"/quote","headers":{…},"body_b64":"…"})`（写 op，需 `request_id`）；未绑定返回 `CAPABILITY_UNBOUND`，未声明 `requires` 返回 `CAPABILITY_NOT_REQUIRED`。

核心**中继**调用，应用之间不直连：核心把调用方的邮箱主体传播给提供方，提供方在 `handle_http` 里收到核心注入的头 `X-Urmail-Capability`、`X-Urmail-Caller-Plugin`、`X-Urmail-Mailbox-Id`、`X-Urmail-Tenant-Id`、`X-Urmail-Call-Depth`（调用方自带的任何 `X-Urmail-*` 头都会被剥离，可以信任）。邮箱主体下，调用方与提供方都必须对该邮箱启用，否则 `ACCESS_DENIED`。提供方再发起的 `host_call` 会带着传播后的邮箱与加一的深度。请求与响应体各 ≤ 1 MiB（`REQUEST_TOO_LARGE` / `RESPONSE_TOO_LARGE`）；提供方连续故障会打开熔断（`PROVIDER_DEGRADED`，冷却后半开探测），限流与调用方自身错误不计入。旧的 `/api/plugin/v1/capabilities/:capability/*path` 路径与内建能力不受影响，`cap:` 能力不会进入旧能力注册表。

运行记录只含元数据（谁、对谁、能力 / 事件 / 任务名、结果码、耗时、字节数），保留 30 天，**不含**请求、响应、事件载荷或任务 payload。

## 前端

首页小组件声明 `id`、`size`（`1x1` 或 `2x1`）及可选 `refresh_seconds`。`on_widget` 收到 `operation: "read"` 后返回 `WidgetData`，包括纯文本标题、可选计数和图标，以及带工作台链接的条目。每个小组件独立刷新和重试。[WidgetData](plugin-go/widget.go)

声明式 UI 操作的 `point` 必须列在 UI 契约中。有 `page` 的操作由宿主打开 iframe，页面通过 `getContext().action_context` 获取所选对象 ID。其余操作调用 `on_ui_action`，`operation` 为 `invoke`。宿主设置 `mailbox_id` 并重新核对成员权限，传入上下文只含选中的文件夹、邮件 UID / UIDVALIDITY、任务或笔记 ID。

声明式扩展点见 [UI 契约](UI_CONTRACT.md)。应用面板由核心页面以不透明源 iframe 承载，浏览器脚本只在 iframe 内运行。宿主按窗口、操作和上下文校验 Bridge 请求。需要兼容已登记公开地址的交互应用，在清单中声明 `kind: "sandbox"` 路由，配套的 `bridge_path` 使用该应用下的公开 HTTP API。

准备发版时验证登录、控制台、已获准的内置应用、应用旧地址、权限撤销、全局安全模式，以及该包在没有其他插件时的行为。

## 插槽、Host Bridge 与 UI Kit

### 插槽

`providers.ui_actions[].point` 取自 [UI 契约](UI_CONTRACT.md) 的 19 个扩展点（契约 2 内增量新增了 12 个：`mail.message.row.badge`、`mail.message.banner`、`mail.folder.actions`、`contacts.card`、`contacts.actions`、`calendar.event.detail`、`calendar.event.actions`、`tasks.item.detail`、`notes.note.sidebar`、`directory.person.card`、`search.result.actions`、`home.widgets`）。每个扩展点有 `surface`：

- `button`：宿主渲染成按钮。无 `page` 的操作调用 Provider 的 `on_ui_action`（`operation: "invoke"`，传入该槽位的 `context` 字段）；有 `page` 的操作在对话框里打开 iframe。
- `panel`：有 `page` 的操作直接内联渲染为隔离 iframe（初始高度较小，页面用 `bridge.resize(height)` 调整，宿主限制在 120–2400 px）；无 `page` 的操作仍是按钮。
- `badge`：仅 `mail.message.row.badge`，见下。

iframe 页面经 `bridge.getContext()` 读取 `action_context`，字段正是该扩展点 `uiSlots[].context` 中列出的（TypeScript 类型见 `sdk/plugin-ui` 的 `UISlotContextMap`）。注意 `contact_id` 是**字符串**；缺失字段为 `undefined`。应用在成员未启用或权限被撤销时不会出现在任何插槽里，调用时仍会重新核对。

**行徽标** 不能逐行调用：宿主对已加载页的前 100 封邮件发一次批量请求，你的 `on_ui_action` 以 `operation: "badges"` 收到 `{folder, uid_validity, uids[]}`，返回 `{"badges":{"<uid>":{"label_key":"…","tone":"neutral|info|success|warning|danger"}}}`（见 `sdk/plugin-ui` 的 `UIRowBadgesRequest` / `UIRowBadgesResponse`）。核心缓存 60 秒，并限制为每个（邮箱、应用、操作）每分钟 20 次真实调用、单次 1.5 秒超时；超限返回 `429 BADGE_BUDGET_EXCEEDED`，宿主会静默忽略。更重的计算请预先写入你的集合索引，在 `badges` 里只做查表。

### Host Bridge

`createPluginUIBridge()`（`sdk/plugin-ui`）通过 `postMessage` 与宿主通信。本章新增的方法：

```ts
// 读：成员委托身份，范围 = 管理员批准 ∩ 清单 delegated_scopes ∩ 成员授予
const tasks = await bridge.dataQuery({
    target: "workspace",
    op: "tasks.list",
    payload: { limit: 20 },
});
const deals = await bridge.dataQuery({
    target: "collections",
    op: "query",
    payload: { collection: "deals", limit: 50 },
});

// 写：必须在点击 / 按键等用户手势的同一次交互里调用
button.addEventListener("click", async () => {
    await bridge.dataWrite({
        target: "collections",
        op: "insert",
        request_id: crypto.randomUUID(), // 省略时 SDK 自动生成；重试同一操作请复用
        payload: { collection: "deals", data: { name: "Acme" } },
    });
});

await bridge.openMessage({ folder, uid }); // 打开邮件
await bridge.openComposer({ to: "a@x.test", subject: "Hi", body: "…" }); // 预填草稿，不会自动发送
await bridge.navigate("/workspace/tasks"); // 仅限 /workspace 站内路径
```

| 约束       | 行为                                                                                                                                                                                                                  |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 身份与令牌 | 走成员会话的服务端路由 `/api/v1/mailbox/plugins/<id>/bridge/data.(query\|write)`；iframe 拿不到任何令牌。`mailbox`、`tenant_id`、`on_behalf_of` 等字段一律拒绝，与会话不符的 `mailbox_id` 返回 `CROSS_MAILBOX_DENIED` |
| 授权       | 每次调用重新校验应用启用状态、已批准的 scope 与成员授予的 delegated scope；未启用 / scope 不足分别返回 `APP_DISABLED` / `SCOPE_DENIED` / `DELEGATED_SCOPE_DENIED`。全局安全模式下全部拒绝                             |
| 可用 op    | `workspace`：[工作台数据 API](#工作台数据-apicoreworkspace1) 的成员 op；`collections`：`describe` `get` `query` `count` `aggregate`（读）、`insert` `update`（写）、`delete`（写，高风险）                            |
| 用户激活   | `data.write` 要求浏览器的用户激活仍有效且焦点在该 iframe 内（约 5 秒内的点击 / 按键）；否则返回 `USER_ACTIVATION_REQUIRED`，不会发出请求                                                                              |
| 高风险写入 | 删除与批量写入首次返回 428 `CONFIRMATION_REQUIRED`，宿主弹出核心确认框；用户取消时返回 `CONFIRMATION_DECLINED`，确认后才带 `confirmed` 重发                                                                           |
| 幂等       | 写入必须带 `request_id`（≤128 字符），重放返回首次结果                                                                                                                                                                |
| 限速与大小 | 每个（邮箱、应用）每分钟 120 次读 / 30 次写（宿主与服务端各自计数），请求体 ≤ 256 KiB（`PAYLOAD_TOO_LARGE` / `REQUEST_BODY_TOO_LARGE`）                                                                               |
| 错误       | 被拒绝的调用以带 `code` 的 `Error` 抛出（`err.code`），如 `RATE_LIMITED`、`INVALID_ARGUMENT`                                                                                                                          |

`openComposer` 只预填 `to` / `cc` / `bcc` / `subject` / `body`（长度分别限制为 2048 / 2048 / 2048 / 998 / 16000 字符），打开的是写信页，用户检查后自行发送；不支持附件和自动发送。

### UI Kit（`sdk/plugin-ui/ui-kit`）

`@urmail/plugin-ui-kit` 提供框架无关的 Shadow DOM 自定义元素：`<ur-button>`、`<ur-card>`、`<ur-list>` / `<ur-list-item>`、`<ur-input>`、`<ur-badge>`、`<ur-empty>`，只使用 UI 契约中 `plugin-page` 范围的 `--um-*` 变量（有兜底值）。

```ts
import { createPluginUIBridge } from "@urmail/plugin-ui-sdk";
import { initUIKit } from "@urmail/plugin-ui-kit";

const bridge = createPluginUIBridge();
await initUIKit({ bridge }); // 注册元素 + 同步宿主主题 Token，并跟随明暗 / 品牌切换
```

```html
<ur-card heading="Deals">
    <ur-input label="Name" placeholder="Acme"></ur-input>
    <ur-button slot="footer" variant="primary">Save</ur-button>
</ur-card>
```

核心不在 `/_plugin-sdk/*` 托管 UI Kit 脚本，请把它与页面一起打包进 `.urplug` 的 `ui/` 目录。属性、事件与完整示例见 [`plugin-ui/ui-kit/README.md`](plugin-ui/ui-kit/README.md)。

## 视图 DSL v1

声明式应用（以及任何不想自带前端的应用）用**视图 DSL**描述界面：一份平台中立的 JSON，核心渲染器负责渲染。文档里**没有 HTML、JS、样式或任意表达式**；唯一的动态能力是受限表达式 `{"$expr": "…"}`。完整规范、Schema 与夹具见 [`dsl/README.md`](dsl/README.md)、[`dsl/dsl.schema.json`](dsl/dsl.schema.json)；TS 类型与校验器见 [`dsl/index.ts`](dsl/index.ts)（`validateDocument`），Go 校验器为 `internal/domain/dsl`。

```json
{
  "dsl": 1,
  "slot": "home.widgets",
  "data": { "deals": { "kind": "collection", "collection": "deals", "sort": [{ "field": "amount", "dir": "desc" }], "limit": 20 } },
  "root": { "type": "list", "source": "deals", "item": { "title": { "$expr": "row.name" } } }
}
```

### 原语

| 类别 | 节点 `type` |
| --- | --- |
| 布局 | `stack` `grid` `tabs` `split` `card` `section` |
| 数据 | `list` `table` `detail` `stat` `chart`（bar / line / pie） `board` `timeline` |
| 输入 | `form`（text / textarea / number / select / multiselect / date / datetime / checkbox / member / contact / mail_ref / markdown） |
| 内容 | `text` `markdown` `badge` `link` `divider` `empty` `alert` `image` |
| 动作 | `button` `menu` |

### 数据绑定

| `kind` | 说明 |
| --- | --- |
| `collection` | 应用集合；过滤 / 排序 / 聚合**只允许已声明索引的字段**（`DSL_FIELD_NOT_INDEXED`） |
| `provider` | 应用已声明的 provider 契约：`contract` + `op` + `params` |
| `workspace` | 成员自己的任务 / 笔记 / 日历 / 联系人 / 目录 |
| `static` | 字面量 |
| 本地状态 | 文档顶层 `state`，`set_state` 修改，表达式 `state.<key>` 读取 |

节点用 `source` 引用命名数据源；表达式用 `data.<name>.items` / `.value` / `.count`。

### 动作

固定集合：`navigate` · `open_dialog` · `submit_form` · `invoke`（仅限已声明的导出函数 / `ui_action`）· `notify` · `set_state` · `open_composer`。`open_composer` 只预填草稿，永不自动发送。

### 表达式

只有函数调用与路径取值（根：`state` `row` `input` `user` `data` `ctx`），没有运算符、循环与赋值；解析不使用正则。

| 函数 | 说明 |
| --- | --- |
| `eq` `ne` `lt` `lte` `gt` `gte` | 比较（同类型标量） |
| `and` `or` `not` `if` `coalesce` | 逻辑 / 取默认（短路） |
| `concat` `upper` `lower` `trim` `len` `contains` `starts_with` `is_empty` | 文本与集合 |
| `add` `sub` `mul` `div` | 算术（除零报错） |
| `format_number` `format_date` `now` | 格式化与当前时间 |

上限：源文本 2048 字节、嵌套 8、128 个 AST 节点、1000 步求值；路径缺失得 `null`，`__proto__` / `constructor` 等键被拒绝。

### 内容安全

- `markdown` 必须声明 `sanitized: true`，核心净化且永不自动加载远程图片。
- `image` 只接受集合附件引用或已批准的内置资源，不接受 URL。
- 站内路由可直接用于 `link` / `navigate`；外链必须 `external: true`，渲染器一律走离站确认；`javascript:` / `data:` 被拒绝。
- 文档预算：默认 256 KiB / 500 节点 / 深度 16 / 1000 个表达式（硬上限 1 MiB / 2000 / 32 / 4000）。

### 版本与降级

`compatibility.dsl` 是对核心渲染器版本（当前 `1.0.0`）的 SemVer 范围，例如 `">=1 <2"`。文档字段 `dsl` 是主版本，高于核心支持的版本会被整份拒绝（`DSL_UNSUPPORTED_VERSION`）。同一主版本内只增不改：未知可选属性被忽略；未知节点类型报 `DSL_UNKNOWN_NODE`，渲染器**降级**该节点（而不是整页失败）。

### 渲染器与挂载

Web / PWA 端的渲染器在 `web/src/features/dsl-renderer/`（Telegram Mini App 沿用自带 iframe，不使用它）。它只做一件事：把**已通过校验**的文档画出来，所有网络与路由都经由宿主接口（`DslHost`）。

- **安全模型**：文档内容一律按不可信输入处理。不使用 `dangerouslySetInnerHTML`、`eval`、`new Function`；文本、标签、选项、单元格都以文本节点渲染；`markdown` 走严格模式（原始 HTML 当文本，图片退化为替代文字，链接不自动跳转）；外链先显示完整目标地址并确认，`javascript:` / `data:` / `//host` 等保持不可点击；`image` 只经 `host.resolveImage` 取得 `blob:` URL，远程地址永远不会进入 `<img>`。每个节点有独立的错误边界，表达式出错得到空值并回调 `onExprError`，不会让整页崩溃。
- **降级**：`DSL_UNKNOWN_NODE` 的节点显示「当前版本不支持此视图」卡片，其余内容照常渲染；`DSL_UNSUPPORTED_VERSION` 整份显示该卡片；其它校验错误显示「无法显示此视图」。
- **请求形状**：核心运行时只信任它保存的已批准文档，表达式也由服务端求值。因此渲染器只发送纯数据：
  - 查询 `POST /api/v1/mailbox/apps/{id}/query` — `{view, source, state, cursor, limit}`；返回 `{items, count, value, next_cursor}`，分页按游标「加载更多」。
  - 动作 `POST /api/v1/mailbox/apps/{id}/actions` — `{view, path, state, input, row, request_id, confirmed}`。`path` 是动作在文档里的 JSON Pointer（根为 `/root`，例如 `/root/children/1/on_click/0`），`input` 是表单值（看板移动时为 `{id, to}`，无表单），`row` 只含标量字段。服务端按 `path` 找回已批准的动作，不接受客户端自述的集合或目标。
  - 删除类动作返回 428 `CONFIRMATION_REQUIRED` 时，渲染器弹出确认框，确认后用**同一个** `request_id` 并带 `confirmed: true` 重试。
  - 视图清单 `GET /api/v1/mailbox/apps/{id}/views` — `{app, views[{id,title,description,dsl}], nav, dashboard_widgets, granted, …}`。
- **动作落地**：`navigate`（站内路由；`/apps/…` 映射到 `/workspace/apps/…`，工作台之外的路径被拒绝）、`open_dialog`、`notify`、`set_state` 与 `open_composer`（只预填草稿）在浏览器内完成；`submit_form` 交给服务端；声明式应用没有可调用的代码，`invoke` 一律失败。`image` 节点目前**没有可用的图片来源**（集合只存 JSON、声明式应用没有已批准的内置资源，也没有 `/image` 端点），宿主的 `resolveImage` 直接拒绝，不发任何请求，节点退化为替代文字。
- **挂载点**：
  - `app.nav`：整页 `/workspace/apps/:pluginId/:view`。应用列表项（`GET /api/v1/mailbox/workspace/apps`）带 `render_mode: "declarative"`（同时 `unsigned: true`；没有 `runtime` 字段）时，应用页用渲染器替换 iframe；顶部视图切换由清单 `nav`（按 `order`）生成，未声明 `nav` 时每个视图一项。
  - `dashboard.widget`：清单 `dashboard_widgets` 变成工作台首页小组件（尺寸 `1x1` / `2x1`）。
  - `ui.action`：`GET /api/v1/mailbox/workspace/ui-actions` 对声明式应用的槽位视图返回 `{plugin_id, id: "view-<视图ID>", point, view, title}`（没有 `page`）；动作带 `view` 字段时，面板用渲染器显示该视图（其它动作仍是 iframe 页面）。槽位视图只能列出，不能经 `POST …/ui-actions/{plugin}/{action}` 调用。
  - 安全模式（`?safe_mode=1`）下以上三处都不加载，也不发任何请求；应用是否对当前邮箱启用由服务端 AppAccess 决定，被停用的应用只会得到 `APP_DISABLED`。
- **控制台**：「应用 → 自建应用」页（`/console/plugins/declarative`）：导入 JSON（文件或粘贴）→ 预检（DSL 问题列表与权限 / 集合 / 事件差异）→ 确认导入；批准（超级管理员 + Step-Up，批准前展示数据范围、集合与对外事件，并绑定所审核版本的摘要）、启停、版本历史与回滚、导出、卸载（保留数据，清除数据走集合清除能力）；视图用示例数据预览，不读写真实数据。非超级管理员只读。

## 声明式应用

声明式应用是**没有任何可执行内容**的应用：一份 JSON 清单加若干集合、视图（DSL）、表单与白名单操作，由核心直接运行。它没有 wasm、没有 HTTP / 沙箱路由、没有 iframe 页面，也不访问任何外部主机，因此不需要插件宿主。适合内部小工具（轻量 CRM、跟进清单、活动登记）。

### 清单

```json
{
  "schema_version": 5, "kind": "plugin", "runtime": "declarative",
  "id": "local.crm", "name": "轻量 CRM", "version": "1.0.0", "publisher": "local",
  "compatibility": { "urmail_version": ">=2.7.0", "dsl": ">=1.0.0" },
  "collections": [ { "name": "customers", "schema_version": 1, "schema": { "…": "…" }, "indexes": [], "visibility": ["owner", "app"] } ],
  "views": [ { "id": "customers", "title": "客户", "dsl": { "dsl": 1, "data": { "…": "…" }, "root": { "…": "…" } } } ],
  "operations": [ { "id": "add_customer", "kind": "collection.insert", "collection": "customers", "fields": ["name"], "fixed": { "stage": "lead" } } ],
  "nav": [ { "id": "home", "label": "客户", "view": "customers", "order": 1 } ],
  "reminders": [ { "id": "followup_due", "collection": "followups", "date_field": "due_at", "lead": "1d", "title_template": "跟进到期：{customer}", "notify": "owner" } ]
}
```

- `id` 恒为 `local.<slug>`，`publisher` 恒为 `local`，**没有签名**；`urmail_version` 下限必须 `>=2.7.0`（与 `DeclarativeMinCoreVersion` / `NewFieldsMinCoreVersion` 一致；更低版本的核心会判定为不兼容）。
- 允许的段：`collections`、`views`（DSL）、`forms`、`nav`、`dashboard_widgets`、`search`、`notification_sources`、`events_published`、`reminders`、`operations`。出现 `wasm`、`routes`、`allowed_hosts`、远程传输、`frontend` / iframe 页面或任何其他可执行内容，**整份清单被拒绝**，并给出逐条问题（路径 + 机器码 + 说明）。
- 权限由核心根据清单**推导**，不能自行声明：用到集合的读 / 写、`core:workspace@1` 的任务 / 笔记 / 日历写入、通知等，会变成待批准的 scope 与能力，并出现在批准页的权限清单与 `PermissionDiff` 里。
- 上限（超出即拒绝，不截断）：清单 256 KiB；集合 16；视图 32、每个视图 DSL 64 KiB / 500 节点、全应用 3000 节点；表单 32（每表单 32 字段）；导航 16；仪表盘组件 8；操作 64；提醒 8；通知来源 8。

### 白名单操作

`operations[]` 是应用能执行的**全部**写动作，客户端只能按 `id` 调用：

| `kind` | 说明 |
| --- | --- |
| `collection.insert` / `update` / `delete` | 集合 CRUD。`fields` 是允许客户端提供的字段；`fixed` 是服务端强制写入的值，客户端提供同名键会被拒绝；`delete` 必须带用户确认 |
| `workspace.task.create/update` · `workspace.note.create/update` · `workspace.event.create/update` | 以**成员委托身份**写工作台数据（`core:workspace@1`），只能写成员自己的数据 |
| `notify` | 给操作者本人发站内通知（只用清单里的 `title` 与 `notification_type`） |
| `navigate` | 跳转到清单声明的视图 |
| `open_composer` | 只预填写信草稿，永不自动发送 |

视图 DSL 里的 `submit_form` 同样受限：它只能写本应用已声明的集合；运行时还会核对被调用的动作确实出现在**已批准的视图文档**里，客户端无法凭空指定集合。

### 独立安装轨道与批准

声明式应用走独立于 `.urplug` 的安装轨道，但复用同一套摘要、权限差异、对账、审计、`AppAccess` 与 safe mode：

1. **预览（dry-run）**：`POST /api/open/v1/declarative-apps/preview`（管理员，`plugins:write`），返回 `valid`、`issues[]`、`digest`、推导出的权限与 `permission_diff`、兼容性报告、与已装应用 / Catalog 的冲突，不写任何数据。
2. **导入**：`POST /api/open/v1/declarative-apps`，body `{"manifest": {…}, "digest": "<预览返回的摘要>"}`（超级管理员）。落库后应用**未批准、不可用**；对运行中的应用则把新版本**暂存**，旧版本继续运行。ID 与已装应用、内建应用或 Catalog 条目冲突一律拒绝。
3. **批准**：`POST /api/open/v1/declarative-apps/{id}/approve`，body `{"digest": "…"}`（超级管理员 + Step-Up）。摘要必须等于待批准版本的摘要，防止「预览一份、批准另一份」。通用的 `/plugins/{id}/enable|approve|restore|rollback` 对 `local.*` 一律返回 `409 DECLARATIVE_MANAGED`。
4. 其余：`GET /declarative-apps`、`GET /declarative-apps/{id}`（`{plugin, unsigned, pending_digest?, pending_version?, pending_permissions?}`；暂存新版本期间 `plugin.manifest` 仍是运行中的版本，待批准版本的摘要 / 版本号 / 权限在 `pending_*` 里，**没有**单独的 `/pending` 端点；批准对话框展示这些并把 `pending_digest` 原样回传）、`POST …/enable`（超管 + Step-Up）、`POST …/disable`、`GET …/versions`（`{versions[]}`）、`POST …/rollback`（超管 + Step-Up，body `{"version": "…"}`）、`DELETE …`（卸载，超管 + Step-Up）、`GET …/export`（`{plugin_id, version, digest, manifest}`）。`GET /declarative-apps` 返回 `{apps[]}`（不分页），预览返回 `{preview}`，导入返回 `{plugin, package, staged, unchanged}`；管理端错误是 problem+json，`code` 取自 `DECLARATIVE_INVALID`、`DECLARATIVE_ID_CONFLICT`、`DECLARATIVE_MANAGED`、`DIGEST_REQUIRED`、`DIGEST_MISMATCH`、`APPROVAL_REQUIRED`、`MANIFEST_REQUIRED`、`REQUEST_TOO_LARGE` 等。Step-Up 令牌放在请求头 `X-UrMail-Step-Up`；导入（`POST /declarative-apps`）只要求超级管理员，不要求 Step-Up。

整个界面与接口都把它标为 **「自建（未签名）」**：`unsigned: true`、`publisher: "local"`。**卸载保留集合数据与版本历史**；物理删除只能走 `DELETE /plugins/{id}/data?confirm={id}`（超级管理员 + Step-Up + 确认，应用须已停用）。安全模式或应用被停用后，数据面与提醒立即失效。

### 成员数据面

成员（邮箱会话）经三个端点使用已启用的声明式应用，权限为「管理员批准 ∩ 清单声明 ∩ 成员授予」三方交集，**每次调用都重新校验**，不缓存：

| 端点 | 说明 |
| --- | --- |
| `GET /api/v1/mailbox/apps/{id}/views` | 视图、表单、导航、仪表盘组件与可调用操作（不含 `fixed` 值）的只读投影 |
| `POST /api/v1/mailbox/apps/{id}/query` | `{"view","source","state","cursor","limit"}`：执行视图里声明的数据源；过滤器由清单（及声明过的 `state` 键）决定，客户端只能收紧页大小 |
| `POST /api/v1/mailbox/apps/{id}/actions` | `{"operation","params","request_id","confirmed"}` 或 `{"view","path",…}`（执行视图中某个 `submit_form` 动作）；写入必须带 `request_id`（幂等），删除必须 `confirmed` |

看板 `on_move` 的 `input` 只能是 `{"id","to"}`：`to` 必须是该看板某个已声明泳道的值（`columns[].value`），`id` 必须是当前成员**可见**的记录（不可见与不存在等价，返回 `COLLECTION_RECORD_NOT_FOUND`），并与动作 `target.id` 表达式求出的记录一致；其它键一律 `INVALID_PARAMS`。`mode: "delete"` 的 `submit_form` 只要 `target.id`，**不需要** `form` 或 `values`（Go 与 TS 校验器一致）。公开错误码（`UNKNOWN_VIEW`、`UNKNOWN_SOURCE`、`UNKNOWN_OPERATION`、`UNSUPPORTED_ACTION` 等）都有 `error.<CODE>` 的中英文文案。

请求体按严格模式解析：出现 `collection`、`filter`、`tenant_id`、`mailbox_id` 等任何未声明字段，返回 `400 INVALID_PARAMS`，而不是被忽略。主体只来自会话；写入审计带 `acting_app` 与 `on_behalf_of`（成员地址），动作 `declarative.<kind>`，被拒绝的写入记为 `declarative.<kind>.denied`。限速：每 (邮箱, 应用) 每分钟 120 次查询、30 次写入（`429` + `Retry-After`）。工作台应用列表 `GET /api/v1/mailbox/workspace/apps` 对这类应用返回 `render_mode: "declarative"` 与 `unsigned: true`。

### 提醒（EX-27）

```json
{ "id": "followup_due", "collection": "followups", "date_field": "due_at", "lead": "1d",
  "title_template": "跟进到期：{customer}", "notify": "owner" }
```

- `lead` 是提前量：`<n>m` / `<n>h` / `<n>d`，最长 30 天；`title_template` 只允许 `{字段名}`（集合 schema 的顶层标量字段），值由核心转义，不会再次插值。
- `notify`：`owner`（记录所有者）或 `scoped`（记录可见范围内、已启用该应用并授予 scope 的成员）。没有条件、没有动作链：提醒**只会生成站内通知**，不能写入或外发。
- 提醒时刻 = 到期时刻 − `lead`。`date` 字段的到期时刻是**成员时区**（`mailbox_calendars.timezone`，其次是业务时区，最后 UTC）当天 09:00；`date-time` 字段按绝对时刻。
- 核心每 5 分钟扫描一次，只排「提醒时刻落在未来约 10 分钟内、或最近 1 小时内错过」的任务；多实例并行安全（幂等键 = 应用 + 提醒 + 记录 + 到期值 + 邮箱）。超过到期时刻 1 小时仍未发出的提醒作废。
- **执行时再次校验**：应用仍启用且清单仍含该提醒、该邮箱仍启用该应用，并**以该成员身份**读取记录（RLS 决定可见性）；记录已删除、不可见、或日期值已改变则静默放弃（改期后下一轮会按新日期重新排队）。每个应用的待执行任务量受 `core:jobs@1` 配额约束，超限时该应用本轮停止排队。

### 集合变更事件

声明式应用的集合变更事件属于应用自己的命名空间：`collection.local.<slug>.<集合>.<created|updated|deleted>`，载荷只含标识符（`record_id`、`version`、可见性等），**绝不含记录内容**。事件投递沿用既有的 outbox 中继与订阅批准机制。

### 声明式应用与 CRM 参考

`sdk/examples/declarative-crm/` 是一份完整可导入的参考应用（`local.crm`，三个集合 / 九个视图 / 十个白名单操作 / 两个表单 / 提醒），逐项说明见该目录的 `README.md`。它同时是回归基准：Go 清单校验、TypeScript DSL 校验与真实 PostgreSQL 端到端三方都会读取它，任何一方判定无效构建即失败。

```bash
# 离线校验一份清单（与服务端使用同一校验器，不写任何数据）
go test ./internal/services/integration/plugin -run TestCRMExample
cd web && npx vitest run --root ../sdk/dsl            # TS DSL 校验 + 共享 fixtures
```

**把视图挂进核心界面（插槽）**：视图文档的顶层 `"slot"` 取下列之一，核心前端直接渲染 DSL（面板或对话框），不经过任何应用代码：`mail.reading.sidebar`、`mail.message.toolbar`、`mail.message.banner`、`contacts.card`、`contacts.actions`、`directory.person.card`、`calendar.event.detail`、`tasks.item.detail`、`notes.note.sidebar`、`home.widgets`。不含 `mail.message.row.badge`（徽标需要 Provider 的批量协议）、`command.actions` 与 `settings.tabs`。

插槽上下文（`ctx`）来自 `ui-contract.json` 的 `uiSlots[].context`，运行时按白名单只接受标量键，并且和 `state` 一样**不可信**：它只能作为过滤值使用（例如 `ctx.from_email` 匹配发件人），不能指定集合、字段或邮箱。`ctx.locale` 在客户端可用，用于中英文文案分支（`zh` / `en`）。首页组件（`dashboard_widgets[]`）尺寸为 `1x1` / `2x1`（旧写法 `small` / `medium` / `large` 仍接受并按 `2x1` 渲染）。

**安全边界（M2 渗透后固化）**

- 数据面只有 `declarative.Runtime`：集合、过滤、排序、字段映射都取自**已批准的清单**，请求体任何自述的集合 / 过滤 / 邮箱 / 租户都被拒绝；`local.*` 不经通用 Host Bridge（`/plugins/{id}/bridge/…`）与通用 `/plugins/{id}/enable|approve|restore|rollback|auto-update|config` 入口，这些入口返回 `409 DECLARATIVE_MANAGED`（或 400 / 403）。
- 批准绑定摘要与**被核对的那个版本**：批准时重新对存储的字节取摘要并与记录比对，并把「待批准版本」钉在激活事务里；预览与批准之间被替换、存储字节被篡改、暂存版本被换掉，都以 `DIGEST_MISMATCH` 拒绝。同一版本号的内容不可变。
- 通用卸载（`DELETE /plugins/{id}`）对 `local.*` 恒保留集合数据（忽略 `purge_data`）；物理清除只有 `collections.Service.PurgeApp`（超级管理员 + Step-Up）。
- Host Bridge 的 `data.write` 必须带宿主据浏览器用户激活置位的 `user_activation`，iframe 自带的同名字段会被忽略；宿主 `navigate` 对 URL 归一化之后再判定，`/workspace/../console`、`%2e%2e`、反斜杠、控制字符都被拒绝。
- DSL 文本一律按纯文本渲染（`markdown` 必须 `sanitized: true`），提醒标题在核心侧清洗控制字符与双向覆盖字符并限长 200 字；UI Kit 的 Shadow DOM 元素只用 `textContent` 与固定属性写入，`tone` 等枚举属性被钳制到白名单（`sdk/plugin-ui` 另有源码级禁用 HTML sink 的静态测试）。
- 提醒：每次扫描对同一提醒按页（500 条）翻页直到窗口内的记录全部排完（单提醒单次最多 20 页），重复扫描幂等；应用任务配额用尽时本轮停止、下一轮继续。

**测试**：对抗性用例在 `*_pentest_test.go`（Go）与 `*-pentest.test.ts(x)`（TypeScript）里，`sdk/dsl/fixtures/documents/*-pentest-*.json` 与 `fixtures/pentest-expressions.json` 是 Go / TS 共享的对抗 fixtures，两套校验器必须给出相同的错误码与路径。

## 可写来源与双向同步（2.7.0）

> 定稿（T8）。依据：`docs/urmailcn-m5-writable-sources-sync-design.md` 附录 C.0；运维见 `docs/deployment-runbook.md` §8；事故处置见 `docs/extension-incident-playbook.md` §10；验收矩阵见 `docs/acceptance/m5-sync-acceptance.md`。

2.7.0 让**外部日历与通讯录来源可被回写**：成员显式开启后，本地的新增 / 修改 / 删除会同步回来源（双向同步）。直连 CalDAV / CardDAV 由核心内置适配器处理；应用来源通过两个新契约实现。**升级后所有现存来源保持只读镜像（`direction='pull'`），既有 `source.calendar@1` / `source.contacts@1` 契约与三个官方应用零改动。**

### 总览与授权模型

可写需要四层同时满足，缺一即只读；数据库触发器是最终执法点，前端灰显只是体验。

| 层 | 控制 | 谁 |
|---|---|---|
| L0 实例 | 环境变量 `URMAIL_SYNC_WRITABLE_ENABLED`（默认关）；通讯录另需 `URMAIL_SYNC_CONTACTS_WRITABLE`（默认关） | 运维 |
| L1 租户 | `sync_policy.writable_enabled`；直连 DAV 另需 `direct_dav_writable=allowlist` 与主机白名单 | 管理员（`plugins:write` + Step-Up） |
| L2 应用 | `source.calendar:write` / `source.contacts:write`（**高风险 scope**，升级新增需重新批准）+ 应用对该邮箱启用 | 管理员（Step-Up） |
| L3 成员 | 每来源「允许回写」，记录同意文本版本与 sha256；管理员不能代开 | 成员 |

### 通讯录写回（T7，2.7.0）

- 直连 CardDAV 由核心适配器处理（与 CalDAV 同一安全层：拒绝全部 3xx、凭据钉死集合 `host:port`、条件请求、写后读回作基线、412 恢复）。新建联系人资源名 `urmail-<16 hex>.vcf`，UID 独立随机；写入默认 vCard 3.0。
- 属性级补丁：`syncpatch.New(salt)` 按 `Kind` 分派（日历 → iCalendar，通讯录 → vCard）。未改字段逐字节保留（含 X- 属性 / PHOTO / 多值 / 分组属性 / 折行）；`VcardExtra` 永不写回。联系人分组（`KIND:group` / `X-ADDRESSBOOKSERVER-KIND:group`）不导入。
- 实例开关 `URMAIL_SYNC_CONTACTS_WRITABLE` 默认关：关闭时通讯录链路只拉不写；vCard 写回不产生任何通知 / 确认令牌。
- 批量闸：CSV 导入 / 批量删除在可写集合上需请求头 `X-UrMail-Batch-Confirm: 1`（否则 428 `SYNC_CONFIRM_REQUIRED`）；合并产生的删除转 `USER_REVIEW`，放行 / 保留上游见 `POST /api/v1/workspace/sync/outbox/{id}/release` 与 `…/keep-upstream`。

### 可写来源契约 `source.*.sync@1`

- 契约：`source.calendar.sync@1`、`source.contacts.sync@1`，声明在清单 `providers.ext` 下；WASM 导出 `on_source_sync`，超时 `20000` ms；scope 分别为 `source.calendar:write`、`source.contacts:write`（另需同清单同 `kind` 的 `source.<kind>:read` 与 `providers.sources[]` 中对应的 `source_id`）。
- 版本门：使用这些契约的清单必须在 `compatibility.urmail_version` 要求 `>=2.7.0`（常量 `contracts.SyncMinCoreVersion`），否则安装被拒、旧核心的目录会过滤该发布。
- 提供方侧类型与辅助：[source_sync.go](plugin-go/source_sync.go)。引擎与适配器之间的接口为 Go 包 `internal/services/workspace/sync/synctypes`（`SpokeAdapter`：`Describe` / `Changes` / `Fetch` / `Upsert` / `Delete`）。
- 清单示例见 [`sdk/examples/source-sync-example/manifest.json`](examples/source-sync-example/manifest.json)（同时声明 `scopes` 与 `delegated_scopes` 的读 / 写 scope、`providers.sources[]` 与 `providers.ext` 的同步声明；声明了同步的来源还须导出只读镜像契约的 `on_source`）；`describe` 能力与请求 / 响应信封见下文。更细的清单校验与权限差异见文末「契约附录」小节。

### 操作

| 操作 | 语义（摘要） |
|---|---|
| `describe` | 返回 `Capabilities`；核心每 6 小时重探，`scheduling.upstream` 变化会使已排队的调度类出站项重新确认 |
| `changes` | 按游标返回增量（`delta`）或全量（`full`）；`full_complete=false` 时**禁止**据此推导任何删除；`cursor_reset` 触发全量对账 |
| `fetch` | 按键批量读取正文与 etag |
| `upsert` | 创建 / 更新；创建带 `if_none_match`，更新带 `if_match`；返回新 etag 与（可选）规范化读回内容 |
| `delete` | 删除，带 `if_match`；对已不存在的键返回 `already_deleted`（视为成功） |

**调用信封**：核心用 `ProviderRequest{contract, id, operation, request_id, mailbox_id, payload}` 调用导出 `on_source_sync`（`id` 是 `providers.ext` 里同步声明的 `id`；**`mailbox_id` 由核心填入，不要信任 payload 里的任何邮箱**）。响应是 `ProviderResponse{ok, data | error}`；SDK 的 `plugingo.HandleSourceSync(req, handler)` 负责分发与错误码收敛，提供方只需实现 `SourceSyncHandler` 的五个方法。同一份实现既可作为 WASM 应用，也可作为 M3 远程服务（`remote.service@1` 的 `contracts` 里列出本契约，请求体见 `RemoteRequest`），核心侧适配器对两种传输一视同仁。

| 操作 | payload | data |
|---|---|---|
| `describe` | `{}` | `can_write`、`features`、`account_hint`（仅展示）、`max_item_bytes`、`scheduling{mode(server\|none), self_addresses[≤20], schedule_status_in_content, suppress_notifications}` |
| `changes` | `cursor`、`limit(≤200)` | `mode(delta\|full)`、`items[{key,etag,content?,modified_at?}]`、`removed[key]`、`next_cursor`、`has_more`、`full_complete`、`cursor_reset` |
| `fetch` | `keys[≤50]` | `items[{key,etag,content,modified_at?}]`（只返回请求过的键；缺失的键直接省略） |
| `upsert` | `key?`、`if_match?`、`if_none_match?`、`content`、`request_id`、`scheduling?{notify(default\|suppress),scope(this\|all),confirm_id}` | `key`、`etag`、`content?`、`status(created\|updated\|unchanged)`、`schedule_results[{address,status(delivered\|failed\|unknown)}]` |
| `delete` | `key`、`if_match?`、`request_id`、`scheduling?` | `status(deleted\|already_deleted)`、`schedule_results?` |

核心对**任何**响应都按下列硬限制校验，**一项违反即整批拒收（不部分应用）**：响应 ≤ 8 MiB；单条内容 ≤ 256 KiB（且不得含 NUL）；键 ≤ 2048 字节、非空、无控制字符、同一响应内不得重复、同一键不得既在 `items` 又在 `removed`；etag ≤ 256 字节；cursor ≤ 2 KiB；每响应 ≤ 200 项；`has_more=true` 必须带 `next_cursor`；`mode=full` 不得带 `removed`；`fetch` 响应里不得出现未请求的键。**形状错误**按 `INCOMPLETE`（链路对账、不推导删除）处理，**超限**按 `TOO_LARGE` 处理（链路进入「需处理」）。

最小实现与可运行示例：[`plugingo.MemorySourceSync`](plugin-go/source_sync_memory.go)（内存参考实现，已覆盖游标、幂等、条件写、`cursor_reset`、分页与 `full_complete`）与 [`sdk/examples/source-sync-example`](examples/source-sync-example/)（把它挂到 `on_source_sync` 的完整 WASM 应用，含清单）。

**增量与删除语义（最容易写错的三条）**
- `cursor_reset`：游标无法识别（过期、被重置、来自别的邮箱）时返回 `cursor_reset=true`，**不要猜**。核心据此丢弃游标并做一次全量对账；该响应里夹带的 `items` / `removed` 会被忽略。
- `full_complete`：只有 `mode=full` 的**最后一页**才设 `true`。核心只在「完整列表」上推导远端删除；`false`（或缺省，或带 `has_more`）一律不删——提供方不确定时宁可不声明。
- `request_id` 幂等：`upsert` / `delete` 重放必须返回**第一次**的结果（含 `key`、`etag`、`status`、`schedule_results`），不得再次创建、再次删除或再次发送通知；这是核心在超时后「读回对账」而不盲目重放的前提。

### 错误码

提供方只能返回下列稳定码（映射为 `AdapterError.Code`）。**未知码一律按 `TEMPORARY` 处理，错误文本永不进入核心的日志与审计**；传输层失败（超时、宿主 5xx、远程服务熔断 / 限流 / 被 SSRF 策略拒绝）也由适配器统一折算，对 WASM 与 M3 远程一视同仁（写请求超时标记 `Uncertain`；请求根本没发出去的失败不标）。线上码如下（`EXPORT_MISSING` 由宿主产生，表示应用没有导出 `on_source_sync`，按 `UNSUPPORTED` 处理）：

| 码 | 含义与核心的处理 |
|---|---|
| `AUTH_EXPIRED` | 凭据失效。线上码叫 `AUTH_EXPIRED`，核心映射为 `AUTH_FAILED`（API 码 `SYNC_AUTH_FAILED`）：链路 `needs_attention`，**不重试、不吊销授权**；与 `SOURCE_FORBIDDEN` 严格区分 |
| `WRITE_FORBIDDEN` | 无写权限：降级为只读，未同步编辑转入冲突区 |
| `SOURCE_FORBIDDEN` | 成员解除了上游绑定：与既有只读镜像语义一致 |
| `PRECONDITION_FAILED` | etag 不匹配（412）：进入冲突流程；调度类条目转 `held_sched(SCHED_REBASE)` |
| `RATE_LIMITED` | 限流，带 `RetryAfter`（封顶 6 小时） |
| `TOO_LARGE` / `REJECTED` / `UNSUPPORTED` | 永久错误：条目 `blocked`，不重试 |
| `TEMPORARY` / `TIMEOUT` | 可重试；`TIMEOUT` 必须标记 `Uncertain`（写可能已被应用），核心不会盲目重放，下一轮读回对账 |
| `REDIRECT` | 写请求**不跟随重定向**，视为错误 |
| `INCOMPLETE` / `CURSOR_RESET` | 列表不完整 / 游标失效：全量对账且不得推导删除 |

用户面向的 HTTP 错误码（`SYNC_*` / `TRASH_*`）已进入 `error.<CODE>` 目录键。常用映射：

| 码 | HTTP | 含义 |
|---|---|---|
| `SYNC_NOT_CONSENTED` / `SYNC_DISABLED` | 403 | 未同意回写 / 实例或策略关闭 |
| `SYNC_CONFIRM_REQUIRED` | 428 | 需二次确认令牌（`X-Urmail-Sync-Confirm`）或通讯录批量闸头 |
| `SYNC_ITEM_LOCKED` | 403 | 条目被锁（foreign / attendee 等） |
| `SYNC_SCHEDULING_LOCKED` | 423 | 链路调度锁定 |
| `SYNC_SOURCE_READ_ONLY` / `SYNC_AUTH_FAILED` / `SYNC_SOURCE_TOO_LARGE` / `SYNC_TOPOLOGY_*` | 422 | 只读 / 凭据 / 过大 / 拓扑 |
| `SYNC_UNDO_EXPIRED` | 409 | 撤销窗口已过 |
| `SYNC_RATE_LIMITED` / `SYNC_NOTIFY_RATE_LIMITED` | 429 | 手动同步冷却 / 预览或外发限额（含 `Retry-After`） |
| `SYNC_BACKLOG_FULL` | 503 | 出站积压满 |
| `TRASH_RESTORE_CONFLICT` / `TRASH_EXPIRED` | 409 / 410 | 回收站恢复冲突 / 已过期 |

### 幂等与一致性要求

- 同一出站项各次重试复用同一 `request_id`（`sync_outbox.idempotency_key`）；提供方**必须**对 `request_id` 幂等（重复请求返回首次结果，不得重复创建、重复删除或重复发送通知）。
- 创建用 `if_none_match`，更新 / 删除用 `if_match`；超时重试遇冲突时，核心读回并与 `intended_digest` 比较，一致即视为成功。
- 响应与请求限长读取；单项 ≤256 KiB，单批 ≤50 项；键（≤2048 字节、无控制字符）与 etag（≤256，弱 etag 原样保留 `W/` 前缀）必须稳定。
- 不得把日程 / 联系人内容、参会人地址、令牌写入日志与错误文本；错误只返回稳定码。
- 一致性夹具：`internal/testsupport/davfixture` 提供可注入故障的内存 CalDAV / CardDAV 服务器、进程内提供方夹具（`NewProviderFixture`，实现 `synctypes.SpokeAdapter`）与 iMIP 汇点（`ConsistencyCheck` 断言每位收件人每版本每方法的通知总数 ∈ {0,1}）；第三方实现者用 `urmailctl provider conformance` 自检（见下一节）。

### 一致性校验：`urmailctl provider conformance`

```bash
urmailctl provider conformance --builtin                                   # 校验 SDK 参考实现本身
urmailctl provider conformance --package my-app.urplug --strict            # 本地装载 .urplug 到进程内 WASM 宿主（不安装、不联网）
urmailctl provider conformance --host-url http://127.0.0.1:8099 --plugin-id my-app --provider-id agenda_sync --contract calendar
```

选项：`--contract source.calendar.sync@1|source.contacts.sync@1|all`、`--provider-id`（声明 `id`；`--package` 缺省取包里的第一条）、`--mailbox`、`--strict`、`--json`。`--host-url` 模式的控制密钥取自环境（`URMAIL_PLUGIN_HOST_CONTROL_SECRET`，缺省回退 `URMAIL_PLUGIN_INTERNAL_SECRET`）。套件会在被测来源里写入并删除带标记的条目，请用专用邮箱 / 账号，不要对生产数据运行。

`must` 失败 = 核心不会接受该提供方；`should` 失败 = 建议修复（`--strict` 下也算失败）。报告不含条目内容、键与地址。覆盖的行为：

| 检查 | 级别 | 含义 |
|---|---|---|
| `describe` / `unknown_operation_rejected` | must | 能力可解析；未知操作被拒绝 |
| `changes.initial_listing` / `changes.cursor_reset_on_unknown_cursor` | must | 能分页列全；未知游标返回 `cursor_reset`（或全量） |
| `changes.full_complete_on_last_page` / `changes.limit_respected` | should | 全量的最后一页声明完整；尊重 `limit` |
| `upsert.create` / `upsert.idempotent_request_id` | must | 创建返回 `created` + etag；同一 `request_id` 重放不产生第二条 |
| `upsert.if_match_stale_rejected` / `upsert.if_none_match_existing_rejected` / `upsert.update_with_if_match` | must | 条件写语义 |
| `upsert.oversize_rejected` / `upsert.invalid_key_rejected` | must / should | 超 256 KiB 拒绝；控制字符键拒绝 |
| `upsert.no_notification_without_scheduling` | must | 没有 `scheduling` 确认的写入不产生任何投递结果 |
| `fetch.roundtrip` / `changes.delta_reports_upsert` / `changes.delta_reports_delete` | must | 读回、增量可见性 |
| `delete.idempotent_request_id` | must | 删除幂等；对缺失键返回 `already_deleted` |
| `mailbox_isolation` | must | 邮箱 A 写入的条目对邮箱 B 不可见 |
| `errors.stable_codes` / `responses.bounded` | must | 只使用契约规定的错误码；响应不超 8 MiB |
| `read_only.writes_forbidden` | must | `can_write=false` 的提供方对写操作返回 `WRITE_FORBIDDEN` |

套件能发现的是协议违规，**发现不了的**是「声称完整却被截断」这类谎报（`full_complete=true` 但漏了条目）：核心靠引擎的「两次观察」规则与批量删除熔断兜底，提供方务必保证列表完整性。

### 调度事件与通知（单一发送方）

含参会人的日历事件由核心统一治理：每次会通知他人的编辑先 `sync-preview`（服务端计算名单 / 发送方 / 变更摘要），再凭单次确认令牌落地；通知**只有一个发送方**——`scheduling.upstream = "server"` 时由来源服务器发，urMail 永不自发；`"none"` 时若成员发件身份可用则由 urMail 经既有 iMIP 管线发，否则明示「不会通知任何人」。提供方在 `describe` 里如实声明 `scheduling`（`upstream`、`self_addresses`、`schedule_status_in_content`、`suppress_notifications`），`upsert` / `delete` 的 `scheduling.notify` 仅在声明 `suppress_notifications` 时才允许 `suppress`。提供方需如实声明 `scheduling`；细节见下。


**T2b 落地事实（提供方 / 插件作者须知）**：
- **令牌只给 Web 会话**：确认令牌绑定邮箱会话哈希，插件 / OAuth / API Key / CalDAV / EAS 拿不到令牌；它们对「会通知他人」的写入只会被数据库守卫拒绝，映射为插件 API 错误 `SYNC_CONFIRM_REQUIRED`（428）、`SYNC_ITEM_LOCKED`（403）、`SYNC_SCHEDULING_LOCKED`（423）。这类写入请改为在 Web 端发起，或把变更交给用户确认。
- **读回证据**：核心在上游写入成功后读回事件，按每位参会人的 `SCHEDULE-STATUS` 参数判定该人的结果：`2.x` 视为「来源已发送」，其余码视为失败，缺失视为「未知」并计入「证据缺失」计数（连续缺失会把链路标为 `scheduling_unverified` 并通知成员）。因此声明 `upstream="server"` 的提供方应在读回内容里保留每位参会人的 `SCHEDULE-STATUS`（`describe.scheduling.schedule_status_in_content=true`）。
- **双发保护**：`upstream="none"`（urMail 发送）时，若读回里却出现 `SCHEDULE-STATUS`，说明来源其实也在发——核心按「疑似双发」处理，锁定该链路的调度编辑（`SYNC_SCHEDULING_LOCKED`）并通知成员，需管理员核查后解锁。读回无法证明上游是否发送时按「不确定」处理：不补发、写入账本并通知成员，成员可在账本中手动「重新发送」。
- **只能收紧**：核心对外发有每邮箱 / 每租户日限额、冷收件人、突发与熔断；提供方无法绕过。单次预览 ≤20 个事件、≤100 个收件人。

### 回收站与删除语义

本地删除统一进入 30 天回收站并默认同步为上游删除（撤销窗口默认 10 分钟，批量删除有熔断）；解除链接、集合删除、清理任务**永不**产生上游删除。设备游标因回收站清理而失效时，CalDAV / CardDAV 返回 `valid-sync-token` 错误、EAS 返回无效 SyncKey，客户端自行全量重同步。提供方侧：本地删除 → 核心发 `delete`（带 `request_id` 与 `if_match`）；从回收站恢复 → 若上游已删除，核心按「重建」发一次 `upsert`（`if_none_match`，新的 `request_id`，由提供方分配新键）。`already_deleted` 视为成功。

### HTTP 接口摘要（控制台 / 成员，均不属于 `/api/open/v1`）

- 成员：`PATCH /api/v1/workspace/dav-sources/{id}/sync`、`…/sync/{run,pause,resume}`、`/api/v1/workspace/sync/{issues,outbox,notifications}[…]`、`/api/v1/workspace/trash[…]`、`/api/v1/mailbox/calendars/events/{sync-preview,batch-sync-preview}`（落地沿用原端点并带 `X-Urmail-Sync-Confirm`）。调度确认接口**不对插件 / OAuth / API Key 开放**。
- 控制台：`/api/v1/console/workspace-sync/{policy,links,trash-backfill}[…]`、`POST /api/v1/console/plugins/{id}/sync/pause`。
- 运维命令：`urmailctl sync status|pause|resume|disable-writable`、`urmailctl trash backfill status|pause|resume|abort`；运维与故障手册见 `docs/deployment-runbook.md` §8、`docs/extension-incident-playbook.md` §10。

### 前后端对齐补充（M5 收尾，面向前端 / 控制台集成方）

- **同意文本 `m5-v1` 已冻结**：条目 id `scope, delete_default, undo_10m, trash_30d, notify_attendees`，摘要 `sha256("urmail.sync.consent:m5-v1:scope,delete_default,undo_10m,trash_30d,notify_attendees")`；`PATCH …/sync` 带 `consent` 时服务端重新计算并比对，未知版本或摘要不符 → 403 `SYNC_NOT_CONSENTED`。改任何一条说明都要新增版本号。
- **事件 `sync` 块**：日历被可写链路覆盖时，`GET /mailbox/calendars/events` 的每个事件带 `sync{class, lock_reason, link_id, writable}`（`class` ∈ personal / organizer / attendee / foreign；`lock_reason` ∈ TOO_MANY_ATTENDEES / TOO_MANY_OVERRIDES / FOREIGN / 空）。客户端按它置只读，不要自行重新分类。
- **删除撤销**：事件整条删除与联系人删除的响应带 `outbox_id` 与 `undo_until`，撤销走 `POST /workspace/sync/outbox/{id}/undo`；撤销会在同一事务内取消尚未发出的外发通知。
- **重复事件「此次及之后」**：一次 `PUT` 带 `scope:"thisandfuture"` + `recurrence_id`，**不要**带 `recurrence_overrides`；`DELETE` 不支持该范围。
- **429**：`sync-preview` 自身受 `preview_rate` 限流（429 `SYNC_NOTIFY_RATE_LIMITED` + `Retry-After`），不烧令牌；客户端提示稍后重试即可。
- **批量删除确认的口令**：保留的删除 >200 项时确认必须带 `reauth_password`；带了就一定被核验；`batch_ids` 被忽略（按链路整体放行）。
- **管理员诊断**：`GET /console/workspace-sync/diagnostics`（熔断器 / 保护中的链路 / 死信，已脱敏）、`POST /console/workspace-sync/dead-letters/{id}/replay`（超管 + Step-Up + 审计 `sync.dead_letter.replayed`；调度类死信不可重放）。
- **地址哈希盐（核心内部约定，适配器作者须知）**：外发账本与读回证据使用同一个租户盐，唯一派生入口是 `sched.SaltFunc(secret)`（`HMAC-SHA256(AddrHashKey(secret), "urmail.sync.addr-hash.v1|"+tenantID)`）；适配器 / Patcher 不要自行实现，否则单一发送方的读回比对会失败。
- **隔离条目**：无法解析 / 超限的远端条目进入问题列表（id 前缀 `q`），不阻塞链路进入 `active`；提供方应保证正文可被核心解析（日历 ICS / 通讯录 vCard 3.0）。
- **CI 建议**：仓库门禁建议定期跑 `go test -race -run 'Pentest|Chaos' ./internal/services/workspace/sync/...` 与 `-fuzztime=300s` 的补丁器 / 令牌模糊（见 `docs/security/m5-sync-pentest-report.md`）；应用作者侧用 `urmailctl provider conformance`。

### 不要这样做

- 不要在 `describe` 里把只读来源声明为 `can_write=true`，也不要在不具备调度能力时声明 `scheduling.upstream="server"`——这会让 urMail 不发通知而来源也不发。
- 不要对写请求跟随重定向，不要在 `Uncertain` 之外的错误里吞掉「请求可能已应用」的信息。
- 不要依赖「空列表 = 全部删除」：可写链路上空 / 极小快照不会被当作删除。
- 不要把确认令牌、本地备注、参会人地址或来源 URL 写进日志、审计与指标。

## 邮件管线（2.7.0）

邮件管线让应用在邮件的**到达、规则、撰写、附件、归档**五个环节扩展核心，全部走开放契约注册表（`ContractDescriptor`，声明在清单 `providers.ext` 下）。使用任何管线契约的清单必须在 `compatibility.urmail_version` 里要求 `>=2.7.0`，否则清单被拒绝；不使用管线契约的应用零改动。契约 ID、请求 / 响应类型与 Go 常量见 [pipeline.go](plugin-go/pipeline.go)。

### 总览与授权模型

| 阶段（管线设置 `stages`） | 契约                                                    | 执行方式                                  | 需要的 scope                                           |
| ------------------------- | ------------------------------------------------------- | ----------------------------------------- | ------------------------------------------------------ |
| `after_store`             | `message.after_store@1`                                 | 异步任务，邮件入库提交之后                | `mail:read`（成员委托）；摘要另需 `mail.snippet:read`  |
| `rule_ext`                | `mail.rule.condition@1`、`mail.rule.action@1`           | 条件：受限同步调用；动作：异步任务        | `mail.rules:extend`                                    |
| `compose_template`        | `mail.compose.template@1`（声明式）                     | 静态模板直接渲染；动态模板调用 `action`   | `compose:template`                                     |
| `attachment_scan`         | `attachment.scan@1`（Provider 与 `hooks[]` 阶段钩子）   | 同步（milter 内联）或异步                 | `attachment:scan`；内容另需 `attachment:scan_content`  |
| `archive_export`          | `archive.export@1`                                      | 核心后台作业，具备内容权限的管理员发起    | `archive:export`（控制台另需 `archive:content`）        |

通用规则（五个阶段都适用）：

- **三层授权，缺一不可**：清单声明了契约 → 超级管理员在应用的「邮件管线」面板启用该阶段并批准 scope → 邮箱层面应用已启用（成员授权的 scope 以委托为准）。授权在**每次调用前**重新核对，包括重试；撤权后排队中的任务被**取消**（`canceled`），不会进死信，也不会再调用应用。
- **租户 / 邮箱隔离**：任务、规则、模板、导出、扫描发现都带租户并受 PostgreSQL 行级安全约束；应用只能拿到「它被授权的那个邮箱」触发的那一封邮件，邮箱 A 的邮件不会出现在邮箱 B 的调用里；成员接口对「存在但无权」与「不存在」都返回 404。
- **不阻塞投递**：`after_store`、规则动作、导出全部异步，核心投递路径不等待应用；应用慢、挂、返回错误只会影响它自己的任务。
- **预算**：管理员可设每分钟调用上限与每日预算（默认 120 / 100 000），超限的任务被**延后**而不消耗重试次数，也不进死信；每应用并发另有上限。
- **应用侧不能扩权**：规则动作只能返回白名单效果；应用没有读取正文的通用通道；管理员对内容访问的授权独立于 scope 批准。

### 任务、幂等与死信

`integration.pipeline_tasks` 是唯一队列：`SKIP LOCKED` 认领，租约过期恢复（进程崩溃不丢任务），指数退避（15 秒起、每次翻倍、封顶 30 分钟），默认最多 6 次，用尽后进入死信（`dead`）。管理员可在面板「重放死信」。

- **幂等**：任务按 `(kind, 幂等键)` 唯一，幂等键由「租户 + 邮箱 + 应用 + 阶段引用 + Message-ID / UIDVALIDITY / UID」派生；水位线重放、多实例竞争只会入队一次。调用应用时的 `request_id` 就是这个键，**所有重试复用同一个 `request_id`**，应用应据此去重（`message_id + hook` 级幂等）。
- 应用返回 `ok:false`、超时或宿主错误都按失败重试；返回的错误码写入 `last_error_code`，**不记录载荷内容**。

### `message.after_store`

邮件入库提交后，核心向声明了此契约的应用异步发送通知（**仅 INBOX**；移动 / 规则产生的二次投递不触发）。

```json
{ "providers": { "ext": { "message.after_store@1": [ { "id": "audit", "include_snippet": false, "folders": ["INBOX"], "max_per_minute": 60 } ] } } }
```

- 载荷（`AfterStoreRequest`）只有元数据：`message_id`、`mailbox_id`、`folder`、`uid`、`uid_validity`、`from`、`to`、`subject`、`received_at`、`size`、`has_attachments`、`flags`，另有 `idempotency_key` 与 `attempt`；**不含正文、HTML 与附件**。声明 `include_snippet` 且成员委托了 `mail.snippet:read` 时才附带最多 240 字符的纯文本摘要。
- 应用可经 `core:workspace` / `core:jobs` 产生副作用（以该成员的委托身份），但本契约本身是**只读通知**，响应体被忽略。
- 管线设置里有 `timeout_ms`（0–30000）、每分钟与每日预算。

### 规则条件 / 动作扩展

应用声明 `mail.rule.condition@1` / `mail.rule.action@1`，核心把它们登记成命名空间类型 `plugin.<app_id>.<name>`，出现在成员的规则编辑器里；参数表单由声明里的 `params_schema`（JSON Schema 受限子集：string / integer / number / boolean / enum）渲染，**核心在保存与执行时都按该 Schema 校验**。

- **条件**是受限同步调用（`WithSyncHookContext`，等同 `SYNC_HOOK_FORBIDDEN` 的限制：不得再调用其它同步能力、超时 800 ms）。**失败（超时 / 错误 / 响应非法）= 不匹配**并记日志，规则不触发；一封邮件最多触发 16 次应用条件调用。
- **动作**是异步任务。应用返回的 `RuleActionResult.effects` 只能是白名单：`mark_read`、`star`、`label`（`[A-Za-z0-9_-]{1,32}`）、`move`（目标文件夹名，禁止控制字符）；一次最多 5 个效果。**任何一个效果不合法则整个响应作废**（任务进死信，不应用任何效果）。效果只作用于触发规则的那一封邮件，应用不能指定别的 UID / 邮箱。
- 规则按邮箱隔离（`RuleStore` 带租户 + 邮箱），每邮箱最多 50 条；每条规则最多 8 个条件、5 个动作、参数 2 KiB。仅含内建类型的规则不走本管线。
- 动作入队后若规则被删除、应用被撤权或邮箱被移出启用范围，任务被取消而不执行。

### `mail.compose.template`

- **静态模板**：`subject` / `body_text` 里的 `{{变量}}` 由核心渲染；**动态模板**（`kind: "dynamic"`）调用 `action` 对应的导出生成内容。
- 渲染是**单遍**替换：变量值里的 `{{…}}` 不会被再次展开；调用方传入的变量只接受声明过的名字，**不能覆盖内建变量**（`mailbox_email`、`display_name`、`date` 等）；主题强制单行（去掉 CR/LF，防头注入）；HTML 正文由纯文本整体转义后用 `<br>` 换行生成，应用输出的任何标签都按文本显示——没有脚本通道。
- 限额：每应用最多 24 个模板、subject 200 字符、正文 16 000 字符、变量最多 16 个。模板只对应用已对其启用的邮箱可见；写信窗口的模板选择器从 `GET /api/v1/mailbox/pipeline/compose-templates` 取列表，`POST …/render` 渲染。

### `attachment.scan`

- 两种路径：**内联**（milter 在投递前经 `hooks[]` 的 `attachment.scan@1` 阶段同步调用，受 `SYNC_HOOK_FORBIDDEN` 与超时约束）与**延后**（入库后异步任务，`modes` 含 `deferred`）。每封邮件最多送扫 8 个附件。
- 响应 `verdicts[]`：`clean` / `suspicious` / `infected` / `error`。`infected` 与 `suspicious` 复用现有垃圾 / 病毒流程：隔离到 Junk 并记一条扫描发现（`GET /api/v1/plugins/{id}/pipeline/findings`）；`error` 与调用失败按管理员为**每个应用**设置的 `scan_fail_mode` 处理——`open`（放行）或 `closed`（隔离）。重试用尽后才按该策略处置。
- **SHA-256 判决缓存**：同租户、同应用、同哈希的 `clean` 判决 24 小时内不重复送扫；缓存按租户隔离，不跨租户共享。
- **内容不外泄**：默认只发元数据（文件名、类型、大小、`sha256`）。附件字节同时需要：清单声明 `content: true`、批准 scope `attachment:scan_content`、管理员在管线设置里开启 `content_granted`。三者缺一，核心**连附件都不会去下载**；内联路径在插件宿主（`scopeRequestForHook`）再强制一次。单个附件的字节上限由声明的 `max_bytes`（默认 8 MiB）限制。

### `archive.export`

- 应用声明目标（`id`）、格式（`formats`）与是否需要附件（`include_attachments`）。**具备内容权限的管理员**在控制台发起导出：控制台权限 `archive:content` + Step-Up，且不受「仅限部分域名」限制（导出会跨邮箱读取成员邮件正文，因此不随 `system:manage` 下放；`ops_admin` 预设不含该权限，需要时由超级管理员单独授予）。发起时选目标、格式、邮箱、文件夹、日期范围、最大封数。
- 申请被整体校验：目标 / 格式必须是声明过的、邮箱必须全部属于本租户且应用已对其启用，任何一项不满足整个申请被拒绝，不做部分导出；包含附件需要 `content_granted` 与已批准的 `attachment:scan_content`。每租户最多 3 个进行中的导出，最多 50 个邮箱、100 000 封、32 MiB 产物。
- 作业由核心后台 runner 执行：按批（≤20 封 / ≤4 MiB）以 `batch` 调用应用，最后 `finish` 取回下载物（`ArchiveDownload`，文件名由核心清洗）。作业认领后、打开每个邮箱前、读取每一批邮件前以及每次调用应用前都会复核授权：应用的阶段启用 / 批准 scope / `content_granted`、清单是否仍声明该目标与格式、邮箱启用范围，以及发起管理员是否仍持有 `archive:content`。撤权后立即中止（`failed` / `not_authorized`），作业已入队或发生在两批之间的撤权同样生效。产物保留 24 小时，之后过期清除；取消会立即清掉产物。
- **受限下载**：`POST /api/v1/archive-exports/{id}/download`（POST 以经过平台审计与 CSRF 校验），只有发起租户内具备 `archive:content` 的管理员能下载；跨租户、已取消、已过期一律 404。创建 / 取消 / 下载都写审计，审计只含计数与 ID，不含邮件内容。
- 导出使用独立的 `integration.archive_exports` 表（不复用 `core:jobs`）。`archive:export` 是应用侧 scope；列出、发起、取消与下载导出统一要求控制台权限 `archive:content`。

### 控制台与成员界面

- **应用详情 →「邮件管线」面板**（`web/src/features/plugins/`）：显示应用声明了哪些阶段，超级管理员（Step-Up）可启停阶段、设置超时、扫描失败策略（开放 / 关闭）、内容授权、预算，查看最近 24 小时统计（已投递 / 待处理 / 死信、规则动作、扫描发现与隔离、导出成败）、最近扫描发现，并可重放死信。非超级管理员只读。
- **规则编辑器**（webmail 设置）：在内建条件 / 动作之外列出 `GET /api/v1/mailbox/pipeline/rule-extensions` 返回的应用类型，参数表单来自应用的 `params_schema`，标签通过应用文案域（`plugin:<id>`）本地化；接口不可用时该区块静默隐藏。
- **写信窗口**：模板选择器列出应用模板，选择后渲染并填入主题与正文（不会自动发送）。

### HTTP 接口摘要（控制台 / 成员，均不属于 `/api/open/v1`）

| 方法与路径                                         | 权限                                   |
| -------------------------------------------------- | -------------------------------------- |
| `GET /api/v1/plugins/{id}/pipeline`                | `plugins:read`                         |
| `PUT /api/v1/plugins/{id}/pipeline`                | 超级管理员 + Step-Up                   |
| `POST /api/v1/plugins/{id}/pipeline/requeue`       | 超级管理员 + Step-Up                   |
| `GET /api/v1/plugins/{id}/pipeline/findings`       | `plugins:read`                         |
| `GET /api/v1/archive-exports[/targets]`            | `archive:content`                      |
| `POST /api/v1/archive-exports`、`DELETE …/{id}`、`POST …/{id}/download` | `archive:content` + Step-Up，且不受域名范围限制 |
| `GET/POST/PUT/DELETE /api/v1/mailbox/pipeline/rules`、`GET …/rule-extensions` | 邮箱会话                |
| `GET /api/v1/mailbox/pipeline/compose-templates`、`POST …/render` | 邮箱会话                |

错误体沿用 `{"error":{"code","message","details"}}`。

### 不要这样做

- 不要在 `after_store` 里期待正文：管线不提供正文，只给元数据与（经授权的）摘要。
- 不要把 `request_id` 当作每次重试都变的值：它是幂等键。
- 规则动作与通知至少投递一次，可能被重放，应用必须按 `request_id` / `idempotency_key` 去重。

## 远程 Provider 与 MCP 插件工具（2.7.0）

M3 增加两个开放契约（走契约注册表，声明在 `providers.ext`）：`remote.service@1`（把契约调用交给你自己的 HTTPS 服务）与 `mcp.tool@1`（向 MCP 客户端暴露工具）。两者都要求清单声明 `compatibility.urmail_version` 下限 `>=2.7.0`，否则安装被拒；旧核心的目录会过滤它们，协议版本不被当前核心支持的远程服务安装后处于 `unsupported`。**远程服务目前仅限官方签名发布者（`urmail-official`）使用**，其它发布者的清单会被拒绝。

### 声明远程服务

```json
{
  "compatibility": { "urmail_version": ">=2.7.0" },
  "permissions": { "scopes": ["remote.service:use", "mcp.tool:expose"] },
  "providers": {
    "ext": {
      "remote.service@1": [
        {
          "id": "crm",
          "endpoint": "https://crm.example.com/base",
          "protocol": "urmail-remote-v1",
          "locality": "cloud",
          "data_classes": ["mail", "contacts"],
          "contracts": ["search.provider@1"],
          "timeout_ms": 5000,
          "max_concurrency": 8
        }
      ]
    }
  }
}
```

- `contracts[]` 列出由该服务（而不是 WASM）实现的 callable 契约；`endpoint` 只是默认值，管理员可在控制台「远程服务」面板改写。每个应用最多 4 个远程服务。
- `locality`（可选，`local` / `cloud`）声明服务运行在成员/企业内网还是云端，`data_classes[]`（可选，最多 16 项，小写标识）声明处理的数据类别。两者用于云端同意与外发审计：**核心在向远程服务发送成员数据前统一校验**，与 AI 任务的 locality + Consent 语义一致，应用无法绕过：
  - 应用未持有已批准的 `remote.service:use`、未启用或未经运营批准时，调用被拒（`REMOTE_UNAUTHORIZED` / `REMOTE_DISABLED`），每次调用都按应用的当前状态复核；
  - `locality` 为 `cloud` 时，发起成员必须已为该应用授予云端同意，否则被拒（`REMOTE_CONSENT_REQUIRED`），不出站；
  - `locality` 为 `local` 或省略时，若实际解析到的目的地是公网地址，同样要求云端同意。把契约（含 `ai.task@1`）改道到远程服务不会放宽同意要求：AI 任务解析为 `local` 却经远程服务发往公网时，没有云端同意一律拒绝。内网 / 回环目的地仍受白名单与 Step-Up 约束。
  - 既有清单未声明这两个字段时仍可安装与运行；需要向云端发送成员数据的服务应显式声明 `locality` 与 `data_classes`，控制台「远程服务」面板会展示它们。
- 核心向 `<endpoint>/urmail/v1/provider` 发送 `POST`（JSON，类型见 `sdk/plugin-go/remote.go` 的 `RemoteRequest`），连通性测试走 `<endpoint>/urmail/v1/ping`。响应沿用 `ProviderResponse` 约定。
- 服务启用前要先由 **超级管理员 + Step-Up** 设置端点并启用；停用、撤销凭据、删除白名单等「收紧」操作只需 `plugins:write`。

### 出站签名（`urmail-remote-v1`）

核心为每个应用生成 Ed25519 密钥对，私钥在数据库中经主密钥封装存放，从不出库、从不展示；公钥在控制台展示（密钥轮换时新旧并存，旧钥可单独撤销）。每个出站请求带有：

| 请求头                     | 含义                              |
| -------------------------- | --------------------------------- |
| `X-Urmail-Key-Id`          | 签名公钥 ID                       |
| `X-Urmail-App`             | 应用 ID，必须与你的应用一致       |
| `X-Urmail-Timestamp`       | Unix 秒                           |
| `X-Urmail-Nonce`           | 16–64 字符的 base64url 随机数     |
| `X-Urmail-Content-SHA256`  | 请求体 SHA-256（小写十六进制）    |
| `X-Urmail-Signature`       | 对规范字符串的 Ed25519 签名（base64url） |

规范字符串（以 `\n` 连接）：`urmail-remote-v1`、大写方法、请求目标（带转义的路径 + 可选 `?query`）、应用 ID、key id、时间戳、nonce、body 摘要。**验签方必须**：校验 key id 已知、应用 ID 一致、`|now − timestamp| ≤ 60s`、body 摘要与实际请求体一致、签名有效，并在窗口内拒绝重复 nonce。

用 `sdk/plugin-go/remotesig` 一步完成：

```go
v := &remotesig.Verifier{
    AppID: "com.example.crm",
    Keys:  remotesig.StaticKeys(map[string]ed25519.PublicKey{"k1": pub}), // 控制台复制的公钥
}
http.HandleFunc("/urmail/v1/provider", func(w http.ResponseWriter, r *http.Request) {
    body, _, err := v.VerifyRequest(r) // 失败一律回 401，不要回显原因
    if err != nil { http.Error(w, "unauthorized", http.StatusUnauthorized); return }
    // …处理 body（plugingo.RemoteRequest）…
})
```

- 每个已签名请求头只能出现一次（重复头一律拒绝，防止头部走私歧义）；方法必须是大写；`Window` 默认且最大 60 秒；`Verifier` 内含 nonce 缓存，一个应用一个实例即可。
- 测试向量：`sdk/plugin-go/remotesig/testdata/remote_signature_vectors.json`（固定种子派生的测试私钥 + 规范字符串 + 签名）。用其它语言实现验签时，对着向量验证即可。

### 回调核心（`/api/plugin/v1/call`）

请求体里的 `callback` 带一枚 **调用令牌**（`urp_rmt.…`）：绑定本次调用的成员主体与请求，≤120 秒，只能调用 `POST /api/plugin/v1/call`，权限只会比应用已获批准的 scope 更窄。需要在调用之外（后台任务等）访问核心时，管理员在控制台创建 **回调凭据**（`rc_…` + 一次性展示的 `rs_…`，必须显式选择至少一个 scope（应用已批准 scope 的子集）并设置有效期），你的服务用它换短期令牌：

```
POST /api/plugin/v1/remote/token
{"credential_id":"rc_…","secret":"rs_…"}
→ {"access_token":"urp_rmt.…","token_type":"Bearer","expires_in":900}
```

换得的令牌 ≤15 分钟。撤销单个凭据、全部撤销、停用服务或改端点都会让已发出的令牌立即失效（服务 epoch 递增）。该接口按来源 IP 与凭据 ID 限速失败尝试。远程令牌不能访问 `/call` 以外的任何接口，也不能携带上下文头伪造成员身份。

### SSRF 与出站策略

- 只允许 HTTPS，端点不能带 userinfo；主机名统一小写，十进制 / 八进制 / 十六进制 IP、IPv4 映射 IPv6、IPv6 区域标识等写法一律拒绝或归一后校验。
- 解析出的 **每个** 地址都必须通过检查，随后直接拨号到字面 IP，并在拨号时（`net.Dialer.Control`）再次校验，杜绝 DNS 重绑定；任一地址落入禁止范围则整次调用失败。
- 禁止重定向、禁止代理、禁用压缩；响应上限 4 MiB、请求上限 2 MiB；每服务并发上限与超时（默认 / 声明值）；连续 5 次失败后熔断，冷却期内直接拒绝（熔断状态按进程保存）。
- 地址分四类：永远禁止（未指定 / 组播 / 链路本地 / 元数据地址等，不可放行）、特殊（回环，须显式 CIDR 规则）、私网、公网。指向私网 / 回环的目标必须先由 **超级管理员 + Step-Up** 添加白名单规则（主机或 CIDR + 端口）；规则只对其精确主机 / 端口生效，不会放宽其它目标。

### 声明 MCP 工具（`mcp.tool@1`）

```json
"mcp.tool@1": [
  {
    "id": "find_contact",
    "description": "按姓名查找联系人",
    "input_schema": { "type": "object", "properties": { "q": { "type": "string" } }, "required": ["q"] },
    "risk": "read",
    "service": "crm",
    "max_output_bytes": 8192,
    "rate_limit_per_minute": 30
  }
]
```

- 工具对外名为 `<app_id>.<id>`（按最后一个点拆分；`id` 须匹配 `^[a-z][a-z0-9_]{0,39}$`）。`service` 为空表示由 WASM 导出 `on_mcp_tool` 实现；否则由同一清单的 `remote.service@1` 实现。每应用最多 32 个工具；描述 ≤1024 字节，`input_schema` ≤8 KiB。
- 实现返回 `plugingo.MCPToolResult`（`text` / `structured` / `is_error`）。核心会按 `input_schema` 校验入参，输出按 `max_output_bytes`（默认 32 KiB，硬上限 256 KiB）截断，并按 `rate_limit_per_minute`（默认 30，按成员 + 工具）限速。
- **风险与授权**：`read` 需要 `apps:read`，`write` 需要 `apps:write`，`destructive` 需要字面量 `apps:destructive`（`*`、`apps:*` 都 **不** 包含它）。调用同时要求应用已启用、该成员处于应用启用范围内并已授权委托。未满足启用 / 查找条件的工具对客户端表现为「未知工具」（不泄露存在性）。
- **破坏性工具需要确认**：首次调用返回待确认 ID，不会执行；成员必须在 webmail 会话里批准（工作台「应用 → 待确认调用」页，`/workspace/mcp-confirmations`；接口 `GET/POST /api/v1/mailbox/workspace/mcp-confirmations[/{id}/approve|deny]`，MCP 令牌无法批准自己的调用）。页面展示应用、工具、截断并转义后的参数、请求来源（OAuth / PAT 凭据类型）与剩余时间，批准前还有一次带风险说明的二次确认。确认单次有效、绑定参数摘要、10 分钟过期，每邮箱最多 10 条待确认。所有调用写审计（不含参数内容）。
- **描述与结果都是不可信输入**：工具描述会被消毒（去除控制 / 零宽 / 双向控制 / 标签字符）并截断；返回给模型的结果被包裹为 `untrusted_content=true` 并附带提示，应用不能覆盖核心字段；应用的错误文本不会透传，只有形如 `^[a-z][a-z0-9_.]{0,47}$` 的错误码会作为 `app_error_code` 返回。请不要指望工具描述里的「指令」影响宿主模型。

### 控制台「远程服务」面板

应用详情 → 集成页签（仅当清单声明了 `remote.service@1` 或 `mcp.tool@1` 时出现）：端点与白名单、公钥与轮换、回调凭据、连通性测试、最近 24 小时调用统计、熔断状态。带「超级管理员 · 二次验证」标记的操作（设置端点、启用、添加白名单、密钥轮换 / 撤销、创建凭据）非超级管理员不可用；停用、测试、删除白名单、撤销凭据等收紧类操作只需 `plugins:write`。

| 方法与路径（均为控制台接口，不在 `/api/open/v1` 内） | 权限 |
| --- | --- |
| `GET /api/v1/plugins/{id}/remote` | `plugins:read` |
| `PUT …/remote/services/{sid}/endpoint`、`PUT …/enabled`（启用） | 超级管理员 + Step-Up |
| `PUT …/remote/services/{sid}/enabled`（停用）、`POST …/test` | `plugins:write` |
| `GET/POST …/remote/services/{sid}/credentials` | 读 / 超级管理员 + Step-Up |
| `POST …/credentials/revoke-all`、`DELETE …/remote/credentials/{cid}` | `plugins:write` |
| `POST …/remote/allowlist` | 超级管理员 + Step-Up |
| `DELETE …/remote/allowlist/{rid}` | `plugins:write` |
| `POST …/remote/keys/rotate`、`POST …/keys/{kid}/revoke` | 超级管理员 + Step-Up |

### 已知限制

- **熔断状态按进程保存**：连续失败熔断（含冷却期）只存在于当前 `urmaild` 进程内存，重启后清零；多实例部署时各实例各自熔断，控制台展示的是处理该请求的那个实例的状态。
- **需要主密钥**：签名私钥只能经主密钥封装后落库，没有主密钥（仅开发模式可能发生）时远程 Provider 整体不启用；密钥管理器在没有主密钥时拒绝生成 / 使用私钥，绝不退化为明文落库。主密钥丢失或被替换后，已封装的签名私钥无法再解开。
- **公钥只能经控制台获取**：核心不提供公开的公钥发现端点（如 JWKS）。你的服务需要由管理员从「远程服务」面板复制公钥（轮换期间新旧并存）；用 `remotesig.StaticKeys` 或自行实现的 `Keys` 回调加载。
- **回调凭据必须显式 scope**：创建凭据时 scope 不能为空，且必须是应用已批准 scope 的子集——空集合在令牌侧会等价于「应用当前及以后被批准的全部 scope」，让凭据权限随后续批准悄悄放大，因此被拒绝创建（`400 INVALID_PARAMS`）。2.7.0 早期创建的「空 scope」旧凭据仍按「全部已批准 scope」解释，列表中标注为旧凭据，建议撤销后改用显式 scope 重建。
- **仅官方发布者**：远程服务只允许官方签名发布者（`urmail-official`），与设计文档 EX-06 / Q10「仅官方签名 manifest 可声明远程传输」一致；开放第三方不在本版本范围内。
- **MCP 请求来源只有凭据类型**：待确认记录只保存发起请求的凭据类型（`oauth` / `pat`），不保存 MCP 客户端名称或令牌标识；同一成员存在多个 MCP 客户端时，确认页无法区分是哪一个。

### 不要这样做

- 不要在验签前处理请求体，也不要把验签失败的具体原因回给调用方。
- 不要把调用令牌 / 回调凭据写入日志或持久化；`rs_…` 只在创建时显示一次。
- 不要依赖重定向、非 443 端口的私网地址或主机名别名来「绕过」白名单：它们都会被拒绝。
- 不要在 `destructive` 工具里假定一次调用就会执行：它必须经过成员确认，且可能被拒绝或过期。

## 可写来源契约附录（清单校验细节）

> 与上文「可写来源与双向同步（2.7.0）」配套；最低核心版本 **2.7.0**。运行时行为、一致性夹具与 HTTP 映射以上文章节为准。

让提供方应用把 urMail 工作区里的日历 / 通讯录修改 **写回** 到它自己声明的来源（`providers.sources[]`）。读取仍走既有 `source.*` 契约；本契约只负责增量读取、取回、写入与删除。它是 **callable** 契约，由 WASM 导出 `on_source_sync` 实现，单次调用超时 20 秒。

### 清单声明

```json
{
  "urmail_version": ">=2.7.0",
  "scopes": ["source.calendar:read", "source.calendar:write"],
  "delegated_scopes": ["source.calendar:read", "source.calendar:write"],
  "providers": {
    "sources": [{"id": "agenda", "kind": "calendar"}],
    "ext": {
      "source.calendar.sync@1": [
        {"id": "agenda_sync", "source_id": "agenda",
         "features": ["changes", "etag", "delete", "multiget"],
         "max_batch": 50, "max_ops_per_minute": 120, "item_max_bytes": 262144}
      ]
    }
  }
}
```

- 契约 ID：`source.calendar.sync@1` / `source.contacts.sync@1`；写权限 scope 分别为 `source.calendar:write` / `source.contacts:write`，**属于高风险 scope**（安装与升级时单独展示，新增写 scope 视为权限扩张，需要重新批准）。
- 声明了同步契约，就必须同时在 `scopes[]` 与 `delegated_scopes[]` 里带上对应的 `:read` 与 `:write`。
- `source_id` 必须指向 **同一清单、同种类**（日历 / 通讯录）的来源；每个来源最多一条同步声明；`features` 取 `changes` / `etag` / `delete` / `multiget`（不得重复）；`max_batch` ≤ 50，`max_ops_per_minute` ≤ 600（核心另有每链路 120 次/分的上限），`item_max_bytes` ≤ 262144。
- `urmail_version` 范围必须排除 2.7.0 以下，旧核心的目录页会自然把该应用标成不兼容。
- **管理员批准绑定到「哪个来源、哪些能力」**：升级时同步声明会按 `source_id` 绑定、每个 `features` 项、`max_ops_per_minute` / `max_batch` / `item_max_bytes` 的额度档位逐项进入权限差异。把同一 `id` 的声明改指到另一个来源、新增 `features`（如 `delete`）、提升额度档位或新增声明，都会让升级停在「待重新批准」；纯移除或收窄不要求重新批准。额度按档位比较（ops 10/30/60/120、batch 1/10/25/50、字节 4/16/64/128/256 KiB），同档位内微调不触发；省略额度与显式写宿主默认值等价。

### 操作

`on_source_sync` 收到 `ProviderRequest`，`op` 取下列之一；`HandleSourceSync` 负责分发、校验与错误码映射。

| op | 请求（payload） | 结果（data） |
| --- | --- | --- |
| `describe` | — | `can_write`、`features`、`max_item_bytes`、`supports_recurrence_overrides`、`scheduling`（仅日历） |
| `changes` | `cursor`、`limit`（≤200） | `mode`（`delta` / `full`）、`items`、`removed`、`next_cursor`、`has_more`、`full_complete`、`cursor_reset` |
| `fetch` | `keys`（≤50） | `items`（`key` / `etag` / `content`） |
| `upsert` | `key`（缺省 = 创建）、`if_match`、`if_none_match`、`content`、`request_id`、`scheduling` | `key`、`etag`、`content`、`status`（`created` / `updated` / `unchanged`）、`schedule_results` |
| `delete` | `key`、`if_match`、`request_id`、`scheduling` | `status`（`deleted` / `already_deleted`）、`schedule_results` |

- 条目内容是 UTF-8 文本：日历为含 `VEVENT` 的 iCalendar，通讯录为 vCard；单条不超过 `item_max_bytes`，整个响应不超过 8 MiB。
- **幂等**：同一出站项的所有重试复用同一个 `request_id`，`upsert` / `delete` 必须按它幂等（重放不得产生第二个条目，也不得重复发送通知）。
- **并发控制**：`if_match` 带来源 ETag，不匹配时返回 `PRECONDITION_FAILED`；`if_none_match=true` 表示仅创建。核心据此走「读取最新 → 合并 → 重试」，不会盲覆盖。
- **`mode=full` 且 `full_complete=false`** 时核心不会据此推导任何删除；`cursor_reset=true` 让核心丢弃游标重新全量同步。
- **调度（仅日历）**：`describe.scheduling.mode="server"` 表示来源后端自己向参会人发送邀请 / 更新 / 取消，此时 urMail 永不自发邮件。`upsert` / `delete` 的 `scheduling.notify` 为 `default` 或 `suppress`；`suppress` 只会在 `suppress_notifications=true` 且用户在确认框中明确选择时出现，`confirm_id` 是核心确认令牌的标识。**提供方不得在核心未确认时自行发送通知。**
- `schedule_results[]` 每位参会人一项，`status` 取 `delivered` / `failed` / `unknown`。提供方没有租户盐，**不要计算 `address_hash`**：返回小写、不含 `mailto:` 的 `address` 即可，核心适配器会哈希后丢弃明文，日志与审计里不会出现收件人地址。
- 地址、日历 / 联系人内容、凭据与完整 URL 都不要写进日志或错误文本。`HandleSourceSync` 不会把处理器的错误文本放进响应。

### 错误码

处理器返回 `*plugingo.SourceSyncError{Code: …}`；其它 `error` 一律按 `TEMPORARY` 处理。

| 错误码 | 含义 | 核心行为 |
| --- | --- | --- |
| `SOURCE_FORBIDDEN` | 该邮箱无权访问此来源 | 链路转需处理 |
| `WRITE_FORBIDDEN` | 来源对该邮箱只读 | 链路降为只读 |
| `AUTH_EXPIRED` | 来源凭据失效 | 链路转需处理（不吊销应用授权） |
| `PRECONDITION_FAILED` | ETag 不匹配 | 重新读取并合并后重试 |
| `RATE_LIMITED` | 限流，可带 `RetryAfter` | 按 `RetryAfter` 退避 |
| `TOO_LARGE` | 条目超出大小上限 | 该条目标记失败，不重试 |
| `REJECTED` | 请求非法 / 被来源拒绝 | 该条目标记失败，不重试 |
| `UNSUPPORTED` | 未实现的操作或能力 | 不再对该能力发起请求 |
| `TEMPORARY` | 暂时故障 | 指数退避重试 |

SDK 常量：`ProviderCalendarSync` / `ProviderContactsSync`、`SourceSyncOp*`、`SourceSyncErr*`、`SourceSyncFeature*`、`SourceSyncMax*`。

### 在 WASM 中使用

```go
//go:wasmexport on_source_sync
func onSourceSync() int32 {
	var req plugingo.ProviderRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.ProviderResponse{Error: plugingo.SourceSyncErrRejected})
	}
	return plugingo.OutputJSON(plugingo.HandleSourceSync(req, myHandler))
}
```

`myHandler` 实现 `plugingo.SourceSyncHandler` 的五个方法；不支持的能力返回 `&plugingo.SourceSyncError{Code: plugingo.SourceSyncErrUnsupported}`。
