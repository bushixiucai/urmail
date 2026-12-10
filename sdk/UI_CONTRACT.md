# urMail UI 契约（UI Contract）

> 当前版本：**`CurrentUIContract = 1`**（常量位于 `web/packages/sdk/ui-contract.ts`，只读）。
> 机器可读的权威清单：[`sdk/ui-contract.json`](ui-contract.json)。本文是它的说明版；两者与代码的一致性由
> `web/packages/sdk/ui-contract.test.ts`（对照核心源码，含 `plugin_sdk_assets.go`、内置主题与 token 白名单）与 `web/scripts/check-ui-contract.mjs`（对照扩展源码）持续校验。

UI 契约是核心对扩展（插件前端、主题）承诺的**稳定 UI 表面**：`data-um-*` 属性、`--um-*` / `--brand-*` CSS 变量与 Region 名称。
扩展只依赖本清单里标记为 **stable** 的条目，核心内部实现（DOM 层级、`[data-slot]`、Tailwind/shadcn 类名、`.um-*` 内部类、`mail-row-item` 等）随时可能变化，**不属于契约**。

## 版本规则

- 扩展在 manifest 的 `compatibility.ui_contract`（整数）声明自己所依赖的**最小契约版本**；省略等价于 `1`。
- 声明值 **大于** 核心的 `CurrentUIContract`、或不是正整数的扩展：前端 ESM 加载器**拒绝加载并在控制台记录原因**（`IncompatibleUIContractError`，失败项带 `incompatible: true`，不计入崩溃保护计数）；主题由服务端回退到内置默认主题。
- 同一版本内核心**只增不删**。删除条目、改变语义或把条目降级为 internal 都必须提升 `CurrentUIContract`。
- 新增条目写入 `ui-contract.json` 时记录 `since`（引入版本）。

## 作用域

主题样式表的所有选择器（含逗号分隔的每一段）必须以 `[data-urmail-skin="active"]` 开头（服务端 CSS 净化器强制，见 `DEVELOPER_GUIDE.md` §8.4）。暗色变量写在 `:root[data-urmail-skin="active"].dark` 或 `[data-urmail-skin="active"] .dark` 下。

## `data-um-*` 属性

| 属性                      | 稳定性       | 位置                                | 说明                                                           |
| ------------------------- | ------------ | ----------------------------------- | -------------------------------------------------------------- |
| `data-um-workspace`       | stable       | 邮件工作台与 workspace 外壳的根元素 | 布局级主题化的锚点                                             |
| `data-um-topbar`          | stable       | 邮件工作台顶栏                      |                                                                |
| `data-um-sidebar`         | stable       | 邮件导航栏                          | 同一元素带 `data-collapsed="true"\|"false"`                    |
| `data-um-mail-row`        | stable       | 邮件列表的一行                      | 同一元素带 `data-selected`、`data-active`（`"true"\|"false"`） |
| `data-um-reading-pane`    | stable       | 阅读窗格容器                        |                                                                |
| `data-um-login-shell`     | stable       | 登录页外壳                          | 安全模式下不输出，第三方皮肤无法改写登录页                     |
| `data-layout-sidebar`     | stable       | `data-um-workspace` 根元素上        | 侧栏布局：`full`（默认）/`rail`/`floating`；主题可按取值重写 `[data-um-sidebar]` |
| `data-layout-list-row`    | **internal** | `data-um-workspace` 根元素上        | 列表行密度：`compact`/`two_line`/`card`（默认主题内部开关）    |
| `data-layout-reading-pane`| **internal** | `data-um-workspace` 根元素上        | 阅读窗格：`flat`/`card`                                        |
| `data-layout-topbar`      | **internal** | `data-um-workspace` 根元素上        | 顶栏：`standalone`/`merged`                                    |
| `data-layout-compose`     | **internal** | `data-um-workspace` 根元素上        | 写信面：`dock`/`modal`/`fullscreen`                            |
| `data-um-extension-error` | **internal** | 扩展错误边界的隐藏标记              | 仅用于诊断，不得作为样式钩子                                   |

状态属性只在上表所示元素上保证存在：`data-collapsed`（`data-um-sidebar`）、`data-selected` / `data-active`（`data-um-mail-row`）、`data-layout-sidebar`（`data-um-workspace`，取值见上表）。

## CSS 变量

扩展可读取、主题可覆盖以下变量（值由「核心默认 → 插件 → 主题 → 用户」四层合并，Token 名必须匹配 `^--(um|brand)-[a-z0-9-]+$`）。

| 分组         | 变量                                                                                                                                                                              |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 表面 surface | `--um-ground` `--um-surface` `--um-surface-muted` `--um-surface-subtle` `--um-surface-inset`                                                                                      |
| 文字 ink     | `--um-ink` `--um-ink-secondary` `--um-ink-tertiary` `--um-ink-muted` `--um-ink-disabled` `--um-ink-emphasis` `--um-ink-hover` `--um-ink-read`                                     |
| 边框 border  | `--um-border` `--um-border-subtle` `--um-border-strong` `--um-border-inset`                                                                                                       |
| 列表交互     | `--um-row-hover` `--um-row-selected` `--um-row-active`                                                                                                                            |
| 主操作 cta   | `--um-cta` `--um-cta-hover` `--um-cta-foreground`                                                                                                                                 |
| 品牌 brand   | `--brand-primary` `--um-brand-strong` `--um-brand-soft` `--um-brand-border`                                                                                                       |
| 状态强调色   | `--um-color-success` `--um-color-warning` `--um-color-danger` `--um-color-starred` `--um-star`                                                                                    |
| success      | `--um-success-fill` `--um-success-border` `--um-success-text` `--um-success-text-strong`                                                                                          |
| warning      | `--um-warning-fill` `--um-warning-fill-soft` `--um-warning-border` `--um-warning-text` `--um-warning-text-strong` `--um-warning-text-deep` `--um-warning-strong`                  |
| danger       | `--um-danger-fill` `--um-danger-fill-soft` `--um-danger-border` `--um-danger-border-strong` `--um-danger-text` `--um-danger-strong` `--um-danger-strong-hover` `--um-danger-ring` |
| 形状与字体   | `--um-radius-sm` `--um-radius-md` `--um-radius-lg` `--um-font-family`                                                                                                             |

#### 定义位置与适用范围（scope）

清单中每个变量都带 `scopes` 与 `definedIn`。变量只在**定义它的文档**里存在，两类文档互不继承：

- `workspace`：主工作台文档（核心 UI、ESM 插件、主题）。定义于 `web/src/features/webmail-next/theme-default.css`。
- `plugin-page`：以 iframe 加载的插件页面。基础样式由 `internal/api/handlers/plugin_sdk_assets.go`（`/_plugin-sdk` 注入）提供；工作台只会把固定的一组 token 经 `web/src/features/workspace/apps/workspace-app-frame.tsx` 桥接成其中的 `--um-radius-*`、`--um-font-family` 等，**不会**把 `--um-ground`、`--um-ink` 等主文档变量带进去。

服务端 token 白名单 `internal/services/integration/theme/tokens.go` 只约束名字（`^--(um|brand)-[a-z0-9-]+$`）；`internal/services/integration/theme/builtin/**` 目前只有预览图，不定义变量。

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

校验脚本据此区分：在 `workspace` 文档（插件的 ESM 代码、主题）里使用仅 `plugin-page` 的变量会报 `wrong_scope`，反之亦然。

语义后缀词表：`strong` = 同 role 内更强的一档；`deep` = 更深的文本色；`muted` = 仅用于说明性辅助文字（不得用于主内容）。

### internal（不属于契约）

`--um-ai-accent`、`--um-ai-accent-strong`、`--um-ai-accent-soft`（核心内部的 AI 风格强调色，计划移除）以及 `--um-label-0..7`、`--um-label-bg-0..7`（邮件标签色板，按标签序号分配）存在于默认主题，但**不是**主题化接口；扩展使用它们会被 `check-ui-contract` 判为违规。

### 扩展自有命名空间

`--um-ext-*` 保留给扩展自己定义与使用（例如 `--um-ext-my-accent`）。核心既不定义也不读取这些变量，校验脚本对它们放行。

## Region

核心挂载的稳定 Region（扩展通过 `ctx.regions.register(name, item)` / `registerRegionItem` 注册）：

| 区域                                                                                        | 说明                                               |
| ------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| `workspace.shell.nav` / `workspace.shell.sidebar.footer` / `workspace.shell.header.actions` | workspace 外壳：导航项、侧栏底部、页头操作         |
| `workspace.home.widgets`                                                                    | 工作台首页小部件                                   |
| `workspace.command.actions`                                                                 | 命令面板动作                                       |
| `workspace.settings.tabs`                                                                   | 设置页插件标签（上下文含 `activeTab`、`pluginId`） |
| `workspace.app.<plugin_id>`                                                                 | 插件的整页应用面板，仅渲染该插件命名空间的条目     |
| `workspace.mail.top.nav` / `workspace.mail.accounts.nav`                                    | 邮件导航栏的上部与账号区                           |
| `workspace.mail.list.toolbar`                                                               | 邮件列表工具栏                                     |
| `workspace.mail.reading.sidebar`                                                            | 阅读窗格侧栏                                       |
| `workspace.mail.message.banner` / `workspace.mail.message.toolbar`                          | 邮件正文上方横幅 / 邮件操作工具栏                  |
| `workspace.mail.compose.toolbar`                                                            | 写信工具栏                                         |
| `workspace.contacts.detail.sections`                                                        | 联系人详情附加区块                                 |
| `workspace.calendar.sidebar` / `workspace.calendar.event.actions`                           | 日历侧栏 / 日程预览动作                            |
| `workspace.notes.editor.toolbar` / `workspace.notes.editor.sidebar`                         | 笔记编辑器工具栏 / 侧栏                            |
| `workspace.tasks.item.actions`                                                              | 任务条目动作                                       |

主题自定义 Region 必须形如 `theme.<theme_id>.<area>`，并在主题 manifest 的 `regions[]` 备案。

## 校验

```bash
# 扫描官方插件 UI 与主题资源（默认目录，见下）
cd web && npm run check:ui-contract

# 扫描指定目录 / 文件；--allow 放行已评审的例外（支持前缀 *）
node web/scripts/check-ui-contract.mjs path/to/theme/assets
node web/scripts/check-ui-contract.mjs --allow --um-glass-blur,--um-shadow-* path/to/assets
node web/scripts/check-ui-contract.mjs --json path/to/assets
```

默认扫描目录（相对仓库根，即 `web/` 的上一级）：`../plugins/*/ui`、`../plugins/*/frontend`、`../plugins/*/web/src`、`../themes/*/assets`。`plugins/<id>/ui/**` 按 `plugin-page` 范围检查，其余按 `workspace`；可用 `--context workspace|plugin-page` 强制指定。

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

1. 在代码中新增/调整 `data-um-*`、`--um-*` 或 Region。
2. 更新 `sdk/ui-contract.json`（并同步本文）。`web/packages/sdk/ui-contract.test.ts` 会在核心源码与清单不一致时失败。
3. 破坏性变更（删除、改语义、降级）：提升 `web/packages/sdk/ui-contract.ts` 的 `CurrentUIContract` 与清单 `version`，并同步 `DEVELOPER_GUIDE.md` 与后端 `contracts.CurrentUIContract`。
