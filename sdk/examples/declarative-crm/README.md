# 轻量 CRM —— 声明式应用参考实现

`manifest.json` 是一份**不含任何可执行内容**的完整应用清单（`runtime: "declarative"`，ID `local.crm`，版本 `1.0.0`），
演示 urMail 2.7.0 声明式应用（DSL v1）的全部能力：三个集合、九个视图、十个白名单操作、两个表单、仪表盘组件、
全局搜索、通知来源与到期提醒，并把客户信息挂进邮件阅读界面。

它同时是回归基准：下面三套校验器都会在 CI 里读取这份文件，任何一方判定它无效，构建即失败。

| 校验器 | 位置 |
| --- | --- |
| Go 清单 + DSL 校验 | `internal/services/integration/plugin/crm_example_test.go` |
| TypeScript DSL 校验（含中英文求值） | `sdk/dsl/crm-example.test.ts` |
| 真实 PostgreSQL 端到端（预览 → 导入 → 批准 → 启用 → 数据面 → 提醒 → 升级 / 回滚 / 停用 / 卸载 / 清除） | `internal/services/integration/declarative/crm_e2e_pg_test.go` |

## 数据模型

| 集合 | 用途 | 索引（可用于过滤 / 排序） | 保留期 | 配额 |
| --- | --- | --- | --- | --- |
| `customers` | 客户（名称、域名、行业、状态、规模、备注） | `name` · `status` · `domain` | 软删除 90 天 | 20 000 条 |
| `contacts` | 联系人（姓名、邮箱、电话、职位、所属客户） | `email` · `customer_name` | 软删除 90 天 | 50 000 条 |
| `deals` | 商机（金额 / 币种、阶段、下次跟进日期、来源邮件） | `stage` · `amount` · `next_followup` · `customer_name` · `contact_email` | 软删除 180 天 | 50 000 条 |

要点：

- 三个集合的可见性都是 `["app"]`：记录对**所有已启用该应用的成员**可见（团队共享的 CRM）。
  想做「每人只看自己的」，把 `visibility` 改成 `["owner"]` 即可，数据面和提醒都会自动跟着收紧。
- 枚举（商机阶段 `lead / qualified / proposal / negotiation / won / lost`、客户状态 `prospect / active / churned`、币种、行业）写在集合 schema 的 `enum` 里，
  由核心在写入时强制；视图里的中文标签通过 `ctx.locale` 在 `zh` / `en` 间切换。
- 只有 `indexes[]` 里声明的字段能出现在视图的过滤、排序与聚合里（固定类型槽位 + 部分索引，运行时不做 DDL）。
- 邮件来源（`source_folder` / `source_uid` / `source_uid_validity`）随商机一起保存，用于「回到那封邮件」。

## 视图

| 视图 | 形态 | 说明 |
| --- | --- | --- |
| `pipeline` | 看板 | 商机按阶段分列 + 汇总统计；拖动卡片触发 `on_move`（更新阶段，只允许 `{id, to}`，`to` 必须是已声明泳道）；「新建商机」对话框内含表单 |
| `deals` | 表格 | 商机列表；选中后可编辑（`edit_deal` 表单）、写跟进邮件（`open_composer` 只预填草稿）、删除（需用户确认）、跳到看板 |
| `customers` | 主从 | 客户列表 + 选中客户的详情、联系人与商机；含「新建客户」对话框、添加联系人、修改客户状态表单 |
| `overview` | 图表 / 统计 | 各阶段商机数与金额（分组聚合）、客户状态分布、客户总数、逾期跟进数 |
| `widget` | 网格 | 工作台首页组件（`2x1`），由 `dashboard_widgets[]` 引用 |
| `contact_card` | 插槽 `contacts.card` | 通讯录联系人卡片：按 `ctx.email` 匹配联系人与其商机 |
| `mail_card` | 插槽 `mail.reading.sidebar` | **阅读邮件时的侧栏卡**：按发件人 `ctx.from_email` 匹配联系人 / 客户，列出其商机；匹配不到时显示空状态（创建走工具栏按钮） |
| `customer_from_mail` | 插槽 `mail.message.toolbar` | 工具栏按钮「从邮件创建客户」：弹出表单，发件人信息已预填 |
| `deal_from_mail` | 插槽 `mail.message.toolbar` | 工具栏按钮「从邮件创建商机」：写入 `source_folder / uid / uid_validity`（`openMessage` 关联） |

插槽视图的上下文（`ctx`）只包含插槽白名单里的标量键（发件人邮箱、文件夹、UID 等）；它与 `state` 一样不可信，
只能作为过滤值使用，不能指定集合、字段或邮箱。

## 操作与表单

`operations[]` 是应用能执行的**全部**写动作，客户端只能按 `id` 调用：

`add_customer` · `add_contact` · `add_deal` · `add_deal_from_mail`（带邮件来源）· `move_deal_stage` · `reschedule_followup` ·
`delete_deal`（必须用户确认）· `create_followup_task`（以成员委托身份写工作台任务）· `compose_followup`（只预填写信草稿，永不发送）·
`open_pipeline`（导航）。

`fixed` 值由服务端写入（新建客户的 `status` 恒为 `prospect`，新建商机的 `stage` 恒为 `lead`），
客户端提供同名键会被拒绝；阶段变更只能经 `move_deal_stage`（看板拖动）。

## 提醒

商机的 `next_followup` 到期前 1 天，核心给**商机所有者**发一条站内通知「商机跟进到期：{title}」
（`notification_sources[]` 里声明了 `deal.followup_due`，成员可在通知设置里单独开关）。

提醒没有条件、没有动作链，只会生成站内通知；到点执行时会再次校验应用仍启用、成员仍有权限、记录仍可见且日期未变。

## 权限（scope）声明

清单里**不能**手写权限；核心从内容推导并展示在批准页：

- `collections:read` / `collections:write`（三个集合的读写）
- `workspace.tasks:write`（`create_followup_task`）
- 通知（`deal.followup_due`）
- 不含任何网络访问、外部主机、邮件发送或读取邮件正文的权限。

## 导入步骤

1. 控制台 → **应用 → 自建应用 → 导入**，选择 `manifest.json`（或把内容粘进来）。
   - 也可以直接调用 API：`POST /api/open/v1/declarative-apps/preview` 做 dry-run，再 `POST /api/open/v1/declarative-apps` 导入。
2. 预览页会显示：**「自建（未签名）」**标记、推导出的权限清单、是否与已装应用冲突、清单摘要（`sha256:…`）。
3. 点击**批准并启用**。批准需要超级管理员 + 二次验证（Step-Up），并必须回传预览时看到的摘要——
   预览与批准的不是同一份内容时会被拒绝（`DIGEST_MISMATCH`）。
4. 在应用的**可见范围**里选择谁可以使用（全员 / 域名 / 部门 / 群组）。
5. 成员在**工作台 → 应用中心**里启用并授予 `collections:read/write` 与 `workspace.tasks:write`，
   然后在左侧导航看到「销售看板 / 商机列表 / 客户 / 数据概览」，阅读邮件时右侧出现 CRM 卡片。

升级：修改 `version` 后重新导入。权限没有扩大时直接生效；权限扩大时新版本**暂存**，旧版本继续运行，批准后切换。
`回滚`随时可用；`停用`立即让数据面与提醒失效；`卸载`**保留**集合数据与版本历史，物理清除只能走
`DELETE /api/v1/plugins/local.crm/data?confirm=local.crm`（超级管理员 + Step-Up，且应用须已停用）。

## 能力演示速查

| 想看什么 | 在哪里 |
| --- | --- |
| 声明式集合：槽位、索引、枚举、保留期、配额 | `collections[]` |
| 看板 + 拖动落库（`on_move`） | `views[id=pipeline]` |
| 图表 / 聚合（分组计数、求和） | `views[id=overview]` |
| 邮件侧栏卡：按发件人匹配 | `views[id=mail_card]`（插槽 `mail.reading.sidebar`） |
| 邮件工具栏动作 + 表单创建 | `views[id=deal_from_mail]`、`customer_from_mail` |
| 首页组件 | `dashboard_widgets[]` + `views[id=widget]` |
| 到期提醒 | `reminders[]` + `notification_sources[]` |
| 工作台任务委托写入 | `operations[id=create_followup_task]` |
| 中英文文案 | 视图里 `ctx.locale` 分支；`title` 为「中文 / English」双语 |

## 已知限制

- **声明式 = 无代码**：没有自定义计算、没有外部 HTTP、没有 webhook、没有定时导出；需要这些请写 wasm / 远程应用。
- 表达式语言刻意受限（无运算符，只有函数；源码 ≤ 2048 字节、深度 ≤ 8、节点 ≤ 128），复杂的派生值请先落到集合字段里。
- 过滤、排序、聚合只能用 `indexes[]` 里声明的字段；全文搜索只覆盖 `search.collections` 里 `searchable` 的字符串字段。
- 看板泳道的 `value` 必须是字面量，不能由数据决定。
- 提醒只发站内通知给记录所有者（`notify: "owner"`）；一个提醒每次扫描最多翻 20 页（每页 500 条），
  单个应用待执行任务受 `core:jobs@1` 配额约束，超限时下一轮继续。
- 邮件侧栏按**发件人邮箱**精确匹配联系人；匹配不到时只显示空状态，不会猜测或模糊匹配；新建入口在邮件工具栏按钮里。
- 本示例不含附件、不读取邮件正文（只用发件人与来源邮件的文件夹 / UID 标识）。
- 自建应用没有签名与发布者背书：每次导入、升级都需要超级管理员核对摘要并批准；无法经 Catalog 分发。
