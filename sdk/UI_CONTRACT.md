# urMail UI 契约（UI Contract）

> 当前版本：**`CurrentUIContract = 2`**（常量位于 `web/packages/sdk/ui-contract.ts`，只读）。
> 机器可读的权威清单：[`sdk/ui-contract.json`](ui-contract.json)。本文是它的说明版；两者与代码的一致性由
> `web/packages/sdk/ui-contract.test.ts`（对照核心源码，含 `plugin_sdk_assets.go`、内置主题与 token 白名单）与 `web/scripts/check-ui-contract.mjs`（对照扩展源码）持续校验。

UI 契约是核心向官方应用 iframe 页面与内置主题提供的**稳定 UI 表面**：`data-um-*` 属性、`--um-*` / `--brand-*` CSS 变量与声明式 UI 扩展点。
扩展只依赖本清单里标记为 **stable** 的条目，核心内部实现（DOM 层级、`[data-slot]`、Tailwind/shadcn 类名、`.um-*` 内部类、`mail-row-item` 等）随时可能变化，**不属于契约**。

## 版本规则

- 扩展在 manifest 的 `compatibility.ui_contract`（整数）声明自己所依赖的**最小契约版本**；省略等价于 `1`。
- 核心校验 `compatibility.ui_contract`。超过当前版本的扩展会报告不兼容。
- 同一版本内核心**只增不删**。删除条目、改变语义或把条目降级为 internal 都必须提升 `CurrentUIContract`。
- 新增条目写入 `ui-contract.json` 时记录 `since`（引入版本）。

## `data-um-*` 属性

| 属性                       | 稳定性       | 位置                                | 说明                                                           |
| -------------------------- | ------------ | ----------------------------------- | -------------------------------------------------------------- |
| `data-um-workspace`        | stable       | 邮件工作台与 workspace 外壳的根元素 | 布局级样式锚点                                                 |
| `data-um-topbar`           | stable       | 邮件工作台顶栏                      |                                                                |
| `data-um-sidebar`          | stable       | 邮件导航栏                          | 同一元素带 `data-collapsed="true"\|"false"`                    |
| `data-um-mail-row`         | stable       | 邮件列表的一行                      | 同一元素带 `data-selected`、`data-active`（`"true"\|"false"`） |
| `data-um-reading-pane`     | stable       | 阅读窗格容器                        |                                                                |
| `data-um-login-shell`      | stable       | 登录页外壳                          | 与工作台样式隔离                                               |
| `data-layout-sidebar`      | stable       | `data-um-workspace` 根元素上        | 侧栏布局：`full`（默认）/`rail`/`floating`                     |
| `data-layout-list-row`     | **internal** | `data-um-workspace` 根元素上        | 列表行密度：`compact`/`two_line`/`card`（内置主题内部开关）    |
| `data-layout-reading-pane` | **internal** | `data-um-workspace` 根元素上        | 阅读窗格：`flat`/`card`                                        |
| `data-layout-topbar`       | **internal** | `data-um-workspace` 根元素上        | 顶栏：`standalone`/`merged`                                    |
| `data-layout-compose`      | **internal** | `data-um-workspace` 根元素上        | 写信面：`dock`/`modal`/`fullscreen`                            |
| `data-um-extension-error`  | **internal** | 扩展错误边界的隐藏标记              | 仅用于诊断，不得作为样式钩子                                   |

状态属性只在上表所示元素上保证存在：`data-collapsed`（`data-um-sidebar`）、`data-selected` / `data-active`（`data-um-mail-row`）、`data-layout-sidebar`（`data-um-workspace`，取值见上表）。

## CSS 变量

官方应用 iframe 页面可读取桥接变量，内置主题与控制台外观微调可覆盖以下变量（值由「内置默认 → 管理员品牌与外观微调 → 用户偏好」三层合并，Token 名必须匹配 `^--(um|brand)-[a-z0-9-]+$`）。

| 分组         | 变量                                                                                                                                                                              |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 表面 surface | `--um-ground` `--um-surface` `--um-surface-muted` `--um-surface-subtle` `--um-surface-inset` `--um-sidebar` `--um-shadow-card`                                                    |
| 文字 ink     | `--um-ink` `--um-ink-secondary` `--um-ink-tertiary` `--um-ink-muted` `--um-ink-disabled` `--um-ink-emphasis` `--um-ink-hover` `--um-ink-read`                                     |
| 边框 border  | `--um-border` `--um-border-subtle` `--um-border-strong` `--um-border-inset`                                                                                                       |
| 列表交互     | `--um-row-hover` `--um-row-selected` `--um-row-active` `--um-nav-active`                                                                                                          |
| 主操作 cta   | `--um-cta` `--um-cta-hover` `--um-cta-foreground`                                                                                                                                 |
| 品牌 brand   | `--brand-primary` `--um-brand-strong` `--um-brand-soft` `--um-brand-border`                                                                                                       |
| 状态强调色   | `--um-color-success` `--um-color-warning` `--um-color-danger` `--um-color-starred` `--um-star`                                                                                    |
| success      | `--um-success-fill` `--um-success-border` `--um-success-text` `--um-success-text-strong`                                                                                          |
| warning      | `--um-warning-fill` `--um-warning-fill-soft` `--um-warning-border` `--um-warning-text` `--um-warning-text-strong` `--um-warning-text-deep` `--um-warning-strong`                  |
| danger       | `--um-danger-fill` `--um-danger-fill-soft` `--um-danger-border` `--um-danger-border-strong` `--um-danger-text` `--um-danger-strong` `--um-danger-strong-hover` `--um-danger-ring` |
| 形状与字体   | `--um-radius-sm` `--um-radius-md` `--um-radius-lg` `--um-font-family`                                                                                                             |

#### 定义位置与适用范围（scope）

清单中每个变量都带 `scopes` 与 `definedIn`。变量只在**定义它的文档**里存在，两类文档互不继承：

- `workspace`：主工作台文档（核心 UI 与内置主题样式）。定义于 `web/src/features/webmail-next/theme-default.css`。
- `plugin-page`：以 iframe 加载的插件页面。基础样式由 `internal/api/handlers/plugin_sdk_assets.go`（`/_plugin-sdk` 注入）提供；工作台只会把固定的一组 token 经 `web/src/features/workspace/apps/workspace-app-frame.tsx` 桥接成其中的 `--um-radius-*`、`--um-font-family` 等，**不会**把 `--um-ground`、`--um-ink` 等主文档变量带进去。

服务端 token 白名单 `internal/services/integration/theme/tokens.go` 只约束名字（`^--(um|brand)-[a-z0-9-]+$`）。

**两个文档都有**（`scopes: [workspace, plugin-page]`，`definedIn` 含两个文件）：`--um-surface` `--um-surface-muted` `--um-border` `--um-brand-soft` `--um-brand-border` `--um-radius-sm` `--um-radius-md` `--um-radius-lg` `--um-font-family`。

**仅插件页面**（`scopes: [plugin-page]`，`definedIn: plugin_sdk_assets.go`）：

| 变量                                   | 用途                                          |
| -------------------------------------- | --------------------------------------------- |
| `--um-bg` `--um-fg` `--um-muted-fg`    | 页面背景、正文色、辅助文字色                  |
| `--um-primary` `--um-primary-fg`       | 主色及其上的文字                              |
| `--um-secondary` `--um-secondary-fg`   | 次级按钮 / 标签底色及其上的文字               |
| `--um-danger` `--um-danger-fg`         | 危险色及其上的文字                            |
| `--um-ring`                            | 聚焦环                                        |
| `--um-radius`                          | 基础圆角                                      |
| `--um-shadow-sm` `--um-shadow-md`      | 卡片阴影                                      |
| `--um-glass-surface` `--um-glass-blur` | 卡片毛玻璃钩子（默认 `--um-surface` / `0px`） |
| `--um-font-sans` `--um-font-mono`      | 无衬线 / 等宽字体栈                           |

`--um-accent`、`--um-sidebar-width` 以及任何运行时拼接的 `--um-…` 在核心中**没有定义**，不属于契约；`--um-accent` 仅被桥接脚本作为候选名读取。

校验脚本据此区分：在 `workspace` 文档（工作台与内置主题样式）里使用仅 `plugin-page` 的变量会报 `wrong_scope`，反之亦然。

语义后缀词表：`strong` = 同 role 内更强的一档；`deep` = 更深的文本色；`muted` = 仅用于说明性辅助文字（不得用于主内容）。

### internal（不属于契约）

`--um-ai-accent`、`--um-ai-accent-strong`、`--um-ai-accent-soft`（核心内部的 AI 风格强调色，计划移除）以及 `--um-label-0..7`、`--um-label-bg-0..7`（邮件标签色板，按标签序号分配）存在于默认主题，但**不是**对外 UI 契约；扩展使用它们会被 `check-ui-contract` 判为违规。

### 扩展自有命名空间

`--um-ext-*` 保留给扩展自己定义与使用（例如 `--um-ext-my-accent`）。核心既不定义也不读取这些变量，校验脚本对它们放行。

## 声明式操作

应用在 manifest 的 `providers.ui_actions` 中声明操作 ID、扩展点、翻译键与可选 iframe 页面。`sdk/ui-contract.json` 的 `uiActions` 列出可用扩展点。核心按成员的启用范围和授权列出操作。打开面板时通过隔离 iframe 传递上下文，调用操作时重新验证权限。

`uiActions` 是扩展点名称列表（与核心契约注册表 `internal/platform/contracts` 的 `ui_action` 契约、`sdk/plugin-ui` 的 `UI_EXTENSION_POINTS` 严格一致，由 `ui-contract.test.ts` 校验）。清单另有可选的 `uiSlots` 数组，为每个扩展点补充元数据（只增不删，不升 `CurrentUIContract`）：

| 字段          | 类型     | 含义                                                                                                                                |
| ------------- | -------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `name`        | string   | 必填，必须在 `uiActions` 中                                                                                                         |
| `since`       | number   | 可选，引入该扩展点的 UI 契约版本（当前 19 个均为 `2`：契约 2 内增量新增，不升 `CurrentUIContract`）                                 |
| `surface`     | string   | 宿主呈现形态：`button`（按钮；带 `page` 的操作在对话框里打开）、`panel`（带 `page` 的操作内联渲染为隔离 iframe）、`badge`（行徽标） |
| `context`     | string[] | 可选，该扩展点向应用传递的上下文字段名（iframe 内经 `getContext().action_context` 读取）                                            |
| `description` | string   | 可选，说明                                                                                                                          |

| 扩展点                   | since | surface  | context                                         | 挂载位置                           |
| ------------------------ | ----- | -------- | ----------------------------------------------- | ---------------------------------- |
| `command.actions`        | 2     | `button` | （无）                                          | 命令面板「快捷操作」               |
| `mail.message.toolbar`   | 2     | `button` | `folder` `uid` `uid_validity`                   | 阅读窗格工具栏                     |
| `mail.compose.toolbar`   | 2     | `button` | （无）                                          | 写信窗口工具栏                     |
| `mail.reading.sidebar`   | 2     | `button` | `folder` `uid` `uid_validity`                   | 阅读窗格侧栏                       |
| `notes.editor.toolbar`   | 2     | `button` | `note_id`                                       | 笔记编辑器工具栏                   |
| `tasks.item.actions`     | 2     | `button` | `task_id`                                       | 任务对话框页脚                     |
| `settings.tabs`          | 2     | `button` | （无）                                          | 设置页                             |
| `mail.message.row.badge` | 2     | `badge`  | `folder` `uid` `uid_validity`（批量，见下）     | 邮件列表行（仅徽标）               |
| `mail.message.banner`    | 2     | `panel`  | `folder` `uid` `uid_validity`                   | 阅读窗格正文上方横幅               |
| `mail.folder.actions`    | 2     | `button` | `folder`                                        | 邮件列表标题栏                     |
| `contacts.card`          | 2     | `panel`  | `contact_id`（字符串）`email` `display_name`    | 联系人详情卡片                     |
| `contacts.actions`       | 2     | `button` | `contact_id`（字符串）`email` `display_name`    | 联系人详情操作栏                   |
| `calendar.event.detail`  | 2     | `panel`  | `event_uid` `calendar_id` `starts_at` `ends_at` | 日程详情对话框                     |
| `calendar.event.actions` | 2     | `button` | `event_uid` `calendar_id` `starts_at` `ends_at` | 日程详情对话框页脚                 |
| `tasks.item.detail`      | 2     | `panel`  | `task_id`                                       | 任务对话框正文                     |
| `notes.note.sidebar`     | 2     | `panel`  | `note_id` `space_id`                            | 笔记编辑区下方                     |
| `directory.person.card`  | 2     | `panel`  | `email` `display_name`                          | 组织通讯录中选中的成员（单张卡片） |
| `search.result.actions`  | 2     | `button` | `result_type` `result_id`                       | 命令面板当前高亮的搜索结果         |
| `home.widgets`           | 2     | `panel`  | （无）                                          | 工作台首页小组件区下方             |

`context` 记录的是宿主当前实际传递的字段（对应无 `page` 的直接操作，其请求体由后端 `invokeUIAction` 的白名单类型接收，字符串字段 ≤ 256 字符，未知字段被丢弃；邮箱身份永远来自成员会话，请求体中的邮箱字段不被信任）。新增 `uiSlots` 项或字段必须可选，且不得移除既有字段。`sdk/plugin-ui` 的 `WorkspaceSlotID` 现为 `UIExtensionPoint` 的别名，旧的 `workspace.*@1` / `console.*@1` 槽位名已全部移除。

### 行徽标 `mail.message.row.badge`

行徽标**禁止逐行调用应用**。宿主对当前已加载页（取前 100 封）每个启用的徽标操作只发一次批量请求 `POST /api/v1/workspace/ui-actions/<plugin>/<action>/badges`，请求体 `{folder, uid_validity, uids[≤100]}`，核心用 `operation: "badges"` 调用 Provider 的 `on_ui_action`，应用返回：

```json
{ "badges": { "<uid>": { "label_key": "badge.vip", "tone": "danger" } } }
```

- 只接受本次请求出现过的 UID；`label_key` 取自应用自己的文案域（`plugin:<id>`），`tone` ∈ `neutral|info|success|warning|danger`（其他值按 `neutral`）。应用不能返回 HTML、颜色或图标。
- 结果缓存 60 秒；每个（邮箱、应用、操作）每分钟最多 20 次真实 Provider 调用，超出返回 `429 BADGE_BUDGET_EXCEEDED`；单次调用超时 1.5 秒。宿主忽略错误与 429（不显示徽标，也不影响列表）。
- 徽标操作必须是无 `page` 的直接操作；每行最多显示 2 个徽标。

### 面板形态与 Host Bridge

`panel` 槽位中带 `page` 的操作内联渲染为 `<iframe sandbox="allow-scripts allow-forms">`（不透明源，CSP 与对话框形态相同）。iframe 通过 `postMessage` 与宿主桥通信（频道 `urmail:plugin-ui-bridge`，宿主校验来源窗口与 `origin === "null"`）。除 `getContext` / `getThemeTokens` / `getTranslations` / `resize` / `notify` / `emitAction` / `rpc` 外，契约 2 增量提供：

| 方法           | 说明                                                                                                                                          |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `data.query`   | 以**成员委托身份**读取工作台数据 API（`target:"workspace"`）或应用集合（`target:"collections"`），经服务端 `…/plugins/<id>/bridge/data.query` |
| `data.write`   | 写入；须由用户手势触发、带 `request_id`（幂等），删除 / 批量等高风险写入由宿主弹出确认框，服务端 `…/bridge/data.write`                        |
| `openMessage`  | 打开邮件 `{folder, uid}`                                                                                                                      |
| `openComposer` | 预填写信窗口 `{to, cc, bcc, subject, body}`（不自动发送，字段有长度上限）                                                                     |
| `navigate`     | 站内跳转，仅允许 `/workspace…`                                                                                                                |

`data.*` 的有效范围 = 超管批准 ∩ 清单声明（`delegated_scopes`）∩ 成员授予，并在每次调用时重新校验应用启用状态；不向 iframe 暴露任何令牌；`mailbox` / `tenant_id` / `on_behalf_of` 等主体字段一律拒绝，`mailbox_id` 与会话不符返回 `403 CROSS_MAILBOX_DENIED`。限速：每个（邮箱、应用）每分钟 120 次读、30 次写；请求体 ≤ 256 KiB。

## 校验

```bash
# 扫描官方插件 UI 资源（默认目录，见下）
cd web && npm run check:ui-contract

# 扫描指定目录 / 文件；--allow 放行已评审的例外（支持前缀 *）
node web/scripts/check-ui-contract.mjs path/to/plugin/ui
node web/scripts/check-ui-contract.mjs --allow --um-glass-blur,--um-shadow-* path/to/plugin/ui
node web/scripts/check-ui-contract.mjs --json path/to/plugin/ui
```

默认扫描目录（相对仓库根，即 `web/` 的上一级）：`../plugins/*/ui`。`plugins/<id>/ui/**` 按 `plugin-page` 范围检查，其余按 `workspace`；可用 `--context workspace|plugin-page` 强制指定。

脚本对每个 `data-um-*` / `--um-*` / `--brand-*` 引用做分类：

| 结果           | 含义                                                                                   |
| -------------- | -------------------------------------------------------------------------------------- |
| 通过           | stable 条目、`--um-ext-*`、或被 `--allow` 放行                                         |
| `internal`     | 条目存在但属于核心内部，不受契约保护                                                   |
| `unregistered` | 清单里没有的名字                                                                       |
| `wrong_scope`  | 清单里有，但只在另一类文档中定义（见上文「定义位置与适用范围」）                       |
| `dynamic`      | 运行时拼接的名字（如 `` `--um-${x}` ``），无法验证；改用 `--um-ext-*` 或显式 `--allow` |

存在任何违规时退出码为 `1`（用法或 IO 错误为 `2`）。

## 变更流程

1. 在代码中新增/调整 `data-um-*`、`--um-*` 或声明式 UI 扩展点。
2. 更新 `sdk/ui-contract.json`（并同步本文）。`web/packages/sdk/ui-contract.test.ts` 会在核心源码与清单不一致时失败。
3. 破坏性变更（删除、改语义、降级）：提升 `web/packages/sdk/ui-contract.ts` 的 `CurrentUIContract` 与清单 `version`，并同步 `DEVELOPER_GUIDE.md` 与后端 `contracts.CurrentUIContract`。
