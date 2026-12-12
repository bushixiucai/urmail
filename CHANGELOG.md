# 更新日志

本项目遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号语义化。完整对比见 [Releases](https://github.com/urApps-app/urmail/releases)。

## [2.7.2] - 2026-12-12

### 优化与修复
- **控制台 UI/UX 与 Vellum 令牌精修**：统一控制台表格与页面骨架原语（`DashboardPage`、`SystemPage`、`SiteDetailPage`、`AdminsPage`、`Domains`、`Mailboxes`、`Organization`、`Plugins`、`DeclarativeApps`、`AppearanceCustomizer`），优化命令面板与四域信息架构细节。
- **修复进入邮件页暗色主题回退**：保持 `WorkspaceThemeContext.userPreferences` 与 `theme_mode`/外观偏好同步，在 `WorkspaceRuntimeProvider` 中从 bootstrap 回填 `theme_mode` 时不再覆盖用户修改，并在 `useWebmailPreferences` 中改用 `PATCH` 保留工作台偏好设置。

## [2.7.0] - 2026-12-12

> 本版本一次性交付应用扩展性 M0–M5（开放注册表 → 工作台集合 → 声明式 DSL/CRM → 远程 Provider/MCP → 邮件管线 → 可写来源双向同步）。契约下限与发版号统一为 **2.7.0**（`NewFieldsMinCoreVersion` / `DeclarativeMinCoreVersion` / `RemoteMinCoreVersion` / `PipelineMinCoreVersion` / `SyncMinCoreVersion` 均为 `2.7.0`）。纯增量；既有应用与只读来源零改动。可写同步相关实例开关默认关。


### 应用扩展性基座（M0，纯增量，既有应用零改动）
- **开放契约注册表**：新增契约描述符（内建 13 个契约自动生成等价描述符）、清单可选字段 `providers.ext`、`events_published`、`compatibility.dsl`；事件 `plugin.<app_id>.<name>.v<N>` 与能力 `cap:<app_id>.<name>@N` 由发布应用在命名空间内自行声明，伪造他人命名空间与占用内建名被拒。含新字段的清单必须声明 `urmail_version` 下限 ≥ 2.7.0。
- **注册表快照**：`CurrentCoreContracts` 仍为纯内建函数；服务端评估使用 `CurrentContracts(version, snapshot)`；离线 `urmailctl plugin` / `upgrade-check` 标注「下限评估」（JSON 新增 `evaluation_basis`）。
- **`host_call`（Host ABI 3.1.0）**：通用宿主入口 `host_call(capability@N, op, payload)`，占位能力 `core:workspace@1` / `core:collections@1` / `core:jobs@1` / `core:broker@1`（处理器随后续版本实现，当前返回 `CAPABILITY_UNAVAILABLE`）；同步钩子内仅允许只读调用，`mail_smtp_send` 在同步钩子内一律拒绝；每应用并发在途上限；可选导出缺失返回 `EXPORT_MISSING`。`sdk/plugin-go` 新增 `HostCall`。
- **清理**：移除无调用方的 `internal/platform/providers`；统一 `sdk/plugin-ui` 与 `ui-contract.json` 的槽位名，`ui-contract.json` 新增 `uiSlots`（`since` / `context`）；开发指南新增 10 类 / 13 契约对照。
- **测试基线**：Catalog 未知字段容错、三个官方应用黄金文件回归、迁移升级演练。


### 应用数据与扩展能力（M1，纯增量，既有应用零改动）
- **工作台数据 API（`core:workspace@1`）**：应用经 `host_call` 与 REST 读写成员的任务 / 笔记 / 日程 / 联系人；成员委托调用只能操作自己邮箱的数据，写操作要求 `request_id` 幂等；应用级（无邮箱）服务主体只读，且必须由管理员显式授予范围（见下「服务主体授权」）。
- **应用集合（`core:collections@1`）**：应用在清单里声明结构化集合（JSON Schema 子集 + 索引声明），核心以固定类型槽位列与固定部分索引存放，运行时不做 DDL；支持 `insert` / `get` / `update`（含 merge）/ `delete`（软删除）/ `query` / `count` / `aggregate` / `describe`，键集分页游标带查询指纹，唯一键、`request_id` 幂等账本（同键不同内容返回 `COLLECTION_REQUEST_ID_REUSED`）。可见性 `owner` / `app` / `scoped`（域名 / 部门 / 群组）由 PostgreSQL 行级安全 + 受限角色强制，应用被停用、邮箱被移出启用范围、成员离开部门后立即不可见。每集合记录数 / 字节配额由数据库触发器强制，超限返回 `COLLECTION_QUOTA_RECORDS` / `COLLECTION_QUOTA_BYTES`。
- **后台任务（`core:jobs@1`）**：`enqueue` / `cancel` / `list` / `status`，支持 `at` / `delay` / `cron`（含时区）；PostgreSQL 为唯一队列，`FOR UPDATE SKIP LOCKED` 认领，指数退避，每应用 / 每邮箱总量与并发上限；执行前以原邮箱主体复核应用启用范围与委托 scope，撤权后已入队任务被拒绝而不执行；任务与事件、调用链共享深度上限 3。
- **事件与能力代理（`core:broker@1`）**：应用声明并发布自定义事件 `plugin.<app_id>.<name>.v<N>`、声明 `cap:<app_id>.<name>@N` 能力；消费方按绑定调用，未绑定调用、超深度循环调用与撤权成员的投递均被拒绝；响应大小、头部白名单与熔断器保护提供方应用。
- **服务主体授权**：管理员可为应用授予组织级（无邮箱）数据范围，需超级管理员 + Step-Up；`GET / PUT / DELETE /api/v1/plugins/{id}/service-grant`。
- **集合管理 API（控制台）**：`GET /api/v1/plugins/{id}/collections`（集合、用量、配额、保留期、状态）；`PUT /api/v1/plugins/{id}/collections/{name}/quota`（配额覆盖，超级管理员 + Step-Up，0 表示恢复声明值）；`DELETE /api/v1/plugins/{id}/collections/{name}/data` 与 `DELETE /api/v1/plugins/{id}/data`（清除集合数据 / 整个应用的集合数据，超级管理员 + Step-Up + 必须以 `confirm=<应用 ID>` 二次确认，应用仍启用时拒绝，审计只记录计数不含内容）。
- **保留期清除**：新增每日调度，对超过 `soft_delete_days` 的软删除记录执行 `PurgeExpired`；失败只记日志，不影响其它后台任务。
- **迁移**：`0223`–`0226`（集合定义 / 记录 / 可见性行级安全 / 守卫触发器）、`0227`（应用服务主体授权）、`0228`（工作台 API 幂等）、`0229`（审计记录代行应用）、`0230`–`0232`（任务 / 能力绑定 / 代理活动）、`0233`（任务幂等键按邮箱隔离，见下）、`0238`（工作台 API 幂等键按邮箱隔离，见「收尾」）。

### 安全（M1 渗透测试一轮，均已修复并有回归用例）
- **[高] `host_api_call` 可经百分号编码绕过 `/api/plugin/v1/call` 限制**：`/api/plugin/v1/%63all` 字面上不等于 `/call`，却会被网关解码后路由到调用分发器，应用借此绕过 `host_call` 附加的签名调用上下文——同步钩子内的只读限制、调用深度累加与每应用并发在途上限（EX-31 / EX-32）。现对解码后的路径重复 `/call` 与 `_host` 的限制，并拒绝非法编码、NUL、反斜杠与解码后的路径穿越。
- **[中] 任务幂等键跨邮箱泄露**：`plugin_jobs` 唯一索引为 `(plugin_id, idempotency_key)`，同一应用内邮箱 B 以邮箱 A 用过的键（网关把 `request_id` 用作键）入队时，会被静默折叠为 A 的任务，读到 A 任务的状态 / 错误信息，且 B 自己的任务丢失。迁移 0233 改为 `(plugin_id, 邮箱, key)`，应用级任务单独成组。
- **[低] 集合接收含 NUL / 孤立代理项 / 非法 UTF-8 的输入时返回 503**：`\u0000` 与孤立 UTF-16 代理项无法存入 `jsonb`，原先以「存储不可用」暴露并可能触发告警；非法 UTF-8 还会被解码器静默替换，造成「校验所见」与「存储所得」不一致。现在在校验层拒绝（`COLLECTION_SCHEMA_VIOLATION`），请求 ID、集合名、过滤字符串中的 NUL / 控制字符同样返回 4xx，数据库「数据异常」类错误统一映射为 400。
- 未发现问题的项（均有对抗性测试固化）：跨邮箱 / 跨应用 / 跨租户读写、撤权与停用后的残留访问、过滤 / 排序 / 聚合字段名注入、游标篡改、超大与深层嵌套载荷、配额并发绕过、`request_id` 重放与换内容、事件命名空间伪造、伪造 / 过期 / 挪用的调用上下文、邮箱主体伪造、日志与审计内容泄露。

### 收尾（M1-G）
- **控制台集合管理**：应用详情「集成」页的集合面板接入集合管理 API——每个集合显示记录数 / 字节数占用进度条（≥75% 警示、≥90% 危险）、生效配额与「已覆盖」标记、状态（正常 / 只读 / 已退役）；超级管理员可「覆盖配额」（记录数与 MiB 都必填，0 恢复声明值）与「清除数据」（单个集合或整个应用）。所有写操作走 Step-Up；清除必须手输应用 ID 二次确认并明确提示不可恢复；应用仍启用时后端返回 409 `COLLECTION_APP_ENABLED`、确认不一致返回 400 `COLLECTION_CONFIRM_MISMATCH`，前端沿用 `error.*` 文案。非超级管理员只读，不显示任何写操作入口。
- **运行状态「事件投递」不再恒为 0**：自定义事件（`plugin.<app_id>.*`）每次投递尝试（成功、HTTP 失败、传输错误、授权复核拒绝、订阅被撤销）都会写一条 `event_deliver` 运行记录，发布方记为「向外」、订阅方记为「收到」，结果码形如 `ok` / `http_500` / `authorization_denied`；只含元数据与载荷字节数，绝不含载荷内容；内置事件不记录。
- **工作台数据 API 幂等键按邮箱隔离（迁移 `0238`）**：`workspace.plugin_api_idempotency` 主键由 `(tenant_id, plugin_id, request_id)` 改为 `(tenant_id, plugin_id, principal_mailbox_id, request_id)`（应用级 / 服务主体以哨兵值 `0` 单独成组）。此前使用确定性 ID 的应用，邮箱 B 复用邮箱 A 的 `request_id` 会得到「请求 ID 被复用」而无法写入；现在各邮箱互相独立，同一邮箱内同键不同载荷仍返回 422，行级安全仍拒绝跨租户访问。下行迁移会对跨邮箱重复的键只保留最早一条（该表只是 24 小时的临时账本）。


> 本段汇总里程碑 M2（声明式应用），纯增量，既有应用零改动。

### 声明式应用与视图 DSL（M2，纯增量）
- **视图 DSL v1**：平台中立的 JSON 视图描述（无 HTML / JS / 任意表达式），Go（`internal/domain/dsl`）与 TypeScript（`sdk/dsl`）两套校验器 + JSON Schema，共用 fixtures（有效 / 无效文档、表达式、对抗用例），两边错误码与路径逐条一致。受限表达式语言：无运算符、只有函数，源码 ≤ 2048 字节、深度 ≤ 8、节点 ≤ 128、结果 ≤ 4096 字节；`link` / `navigate` 的 URL 规则、`markdown` 必须净化、图片只接受附件 / 资源引用、`open_composer` 永不自动发送、`then` 链最深 4 层。
- **插槽**：UI 契约新增 12 个扩展点（`mail.message.row.badge`、`mail.message.banner`、`mail.folder.actions`、`contacts.card`、`contacts.actions`、`calendar.event.detail`、`calendar.event.actions`、`tasks.item.detail`、`notes.note.sidebar`、`directory.person.card`、`search.result.actions`、`home.widgets`），其中 10 个（`mail.reading.sidebar`、`mail.message.toolbar`、`mail.message.banner`、`contacts.card`、`contacts.actions`、`directory.person.card`、`calendar.event.detail`、`tasks.item.detail`、`notes.note.sidebar`、`home.widgets`）可直接挂载声明式视图，上下文按白名单取标量；首页组件尺寸 `1x1` / `2x1`。
- **Host Bridge 与 UI Kit**：`data.query` / `data.write`（成员会话委托，写入必须带用户激活、高风险写入必须经宿主确认框、限速与载荷上限）、`openMessage` / `openComposer` / `navigate`；`sdk/plugin-ui` 新增 UI Kit（`ur-button` / `ur-card` / `ur-list` / `ur-input` / `ur-badge` / `ur-empty` 等 Shadow DOM 自定义元素，随宿主主题 token 同步）。
- **声明式应用（`runtime: "declarative"`，ID `local.<slug>`，发布者恒为 `local`，未签名）**：无任何可执行内容的 JSON 清单，独立于 `.urplug` 的安装轨道（预览 dry-run → 导入 → 摘要核对 + Step-Up 批准 → 启用），含权限推导与 `PermissionDiff`、暂存版本、回滚、停用、卸载（保留数据）、物理清除（仅 `PurgeApp`）；成员数据面 `views` / `query` / `actions`（严格请求体、`request_id` 幂等、删除需确认、按邮箱 + 应用限速）。`urmailctl` 的应用 ID 校验支持 `local.<slug>`（声明式应用只能经管理端轨道安装）。
- **看板拖动**（`on_move`，只允许 `{id, to}`）、`delete` 动作无需表单、集合事件属于应用命名空间且载荷不含记录内容。
- **提醒（到期提醒）**：清单声明 `reminders[]`，核心每 5 分钟扫描并以任务幂等排队，到点以成员身份重新校验后发站内通知。
- **CRM 参考应用**：`sdk/examples/declarative-crm/`（客户 / 联系人 / 商机、看板、图表、邮件侧栏卡按发件人匹配、从邮件创建客户 / 商机、商机跟进提醒、中英文文案）与 README；开发指南新增「声明式应用与 CRM 参考」。

### 安全（M2 渗透测试，均有回归用例）
| 严重度 | 问题 | 修复 |
| --- | --- | --- |
| 高 | 批准存在 TOCTOU：校验摘要与激活之间待批准版本可被替换（以 `approveExpanded` 激活到未经核对的版本）；存储的包字节未与记录摘要复核 | 批准时重新对存储字节取摘要，并把被核对的版本钉进激活事务；不一致返回 `DIGEST_MISMATCH` |
| 中 | 提醒扫描只取窗口内最早的 500 条：同一窗口内超过 500 条的记录（含恶意灌入）会让后面的提醒被永久饿死 | 新增 `ScanDuePage`，按游标翻页直到窗口排完（每提醒单次最多 20 页），幂等键不变 |
| 低 | 通用 `DELETE /plugins/{id}?purge_data=true` 对 `local.*` 会带上 purge 选项 | `local.*` 卸载恒保留集合数据，物理清除只走 `PurgeApp` |
| 低 | 通用 `auto-update` / `config` 入口对 `local.*` 可写（无意义的状态与配置行） | 返回 `409 DECLARATIVE_MANAGED` |
| 低 | 宿主 `navigate` 只做前缀判断：`/workspace/../console`、`%2e%2e` 经浏览器归一化后可离开 `/workspace` | 先 URL 归一化再判定，拒绝反斜杠 / 控制字符 / 超长 |
| 低 | 行徽标响应接受非规范 UID 键（`"01"`），出现别名条目 | 键必须是规范十进制 |
| 信息 | 通用 Host Bridge 对声明式应用（按 `runtime`）无显式拒绝（`local.*` ID 已因格式被拒） | 授权复核增加显式拒绝（`DECLARATIVE_USE_RUNTIME`），作为纵深防御 |
| 信息 | `dsl.schema.json` 的禁止属性只覆盖节点 / 动作层且大小写精确匹配（校验器是权威，覆盖嵌套对象与 ASCII 大小写变体） | 在 Schema 描述与一致性测试中明确该边界 |

- 已验证无问题并固化为对抗性测试：应用 / 邮箱 / 租户边界（同名集合隔离、他人 owner 记录不可读不可改不可删、错配的租户 / 邮箱组合、撤权 / 收窄可见性立即生效）、过滤 / 搜索 / 排序 / 游标 / 页大小 / state / ctx 注入（`%` `_` `\` 引号按字面量、超长 / NUL / 嵌套被拒）、JSON 指针路径变体、表单输入与操作参数、`request_id` 幂等与删除确认、表达式沙箱逃逸与复杂度炸弹（158 个对抗表达式 Go / TS 结论一致）、162 个对抗文档、提醒收件人与标题清洗与滥用限速、徽标批量协议滥用（畸形请求、恶意 Provider 响应、预算绕过、缓存键隔离）、UI Kit 属性注入与 Shadow DOM（含源码级 HTML sink 禁用检查）。

### 其它
- 迁移：无新增迁移。
- 校验：`i18ncheck`（中 / 英 4638 个 key 一致且均在使用）与 locale JSON 重复 key 检查通过。


### 远程 Provider 与 MCP 插件工具（M3，纯增量，既有应用零改动）
- **两个新契约（走开放契约注册表，声明在 `providers.ext`；清单必须要求 `urmail_version >=2.7.0`，否则安装被拒，旧核心目录会过滤）**：`remote.service@1`（把契约调用交给应用自己的 HTTPS 服务，仅官方签名发布者可用）、`mcp.tool@1`（向 MCP 暴露工具，实现为 WASM 导出 `on_mcp_tool` 或远程服务）；新增 scope `remote.service:use`、`mcp.tool:expose`。协议版本不受支持的远程服务安装后为 `unsupported`。
- **出站签名 `urmail-remote-v1`**：每应用 Ed25519 密钥对，私钥经主密钥封装存库；请求头携带 key id / 应用 / 时间戳 / nonce / body SHA-256 / 签名，重放窗口 ≤60 秒；密钥可轮换（新旧并存）与撤销。`sdk/plugin-go/remotesig` 提供 `Sign` / `Verifier`（含 nonce 缓存）与测试向量 `testdata/remote_signature_vectors.json`。
- **SSRF 防护（`internal/platform/remotehttp`）**：仅 HTTPS；严格端点解析（拒绝 userinfo、数字 / 八进制 / 十六进制 IP、IPv4 映射 IPv6 等写法）；解析后逐地址校验、拨号到字面 IP 并在拨号时二次校验（防 DNS 重绑定）；禁止重定向 / 代理 / 压缩；响应与请求大小上限、超时、并发上限、熔断。内网 / 回环目标须超级管理员 + Step-Up 添加白名单（主机或 CIDR + 端口），永远禁止的地址不可放行。
- **回调凭据**：调用令牌（≤120 秒、绑定成员与请求）与由管理员创建的回调凭据 `rc_…` / `rs_…`（`POST /api/plugin/v1/remote/token` 换 ≤15 分钟令牌，按 IP 与凭据限速）。令牌只能访问 `POST /api/plugin/v1/call`，权限只会比应用已批准 scope 更窄；撤销、停用服务或改端点立即使已发令牌失效。
- **MCP 插件工具**：工具名 `app_id.tool`，按风险分级授权——`read`→`apps:read`、`write`→`apps:write`、`destructive`→字面量 `apps:destructive`（`*` / `apps:*` 不包含）；破坏性工具需成员在 webmail 会话批准的单次、绑定参数摘要的确认（10 分钟，每邮箱最多 10 条待确认）；入参按 JSON Schema 校验，按工具限速与输出上限；描述消毒并限长，结果包裹为 `untrusted_content`；全部调用写审计。
- **控制台「远程服务」面板**（应用详情 → 集成）：端点、白名单、公钥与轮换、回调凭据、连通性测试、24 小时调用统计、熔断状态；放宽类操作带「超级管理员 · 二次验证」标记并强制 Step-Up，收紧类操作只需 `plugins:write`。
- **接口**：`/api/v1/plugins/{id}/remote[…]`（控制台）、`/api/v1/mailbox/workspace/mcp-confirmations[…]`（成员）、`/api/plugin/v1/remote/token`（插件宿主）；均不属于 `/api/open/v1`，OpenAPI 无变更。
- **迁移**：`0240`–`0245`（远程服务 / 密钥 / 白名单 / 凭据 / 调用统计 / MCP 工具确认，含行级安全）。
- **i18n**：新增 `page.plugins.remote.*` 与若干 `error.*` 键（zh-CN / en 一致）。
- **成员端「待确认调用」页**（M3 收尾）：工作台「应用 → 待确认调用」（`/workspace/mcp-confirmations`，命令面板可直达，应用页带待确认数量徽标）列出等待批准的破坏性 MCP 调用——应用、工具、截断且转义的参数、请求来源（凭据类型）、10 分钟倒计时；批准前有带风险说明的二次确认，拒绝即时生效；已过期 / 已处理（404 / 409）自动刷新，10 秒轮询，另有手动刷新与空态。确认接口改为返回结构化错误体（`error.code` + 目录键）。
- **OAuth 授权页**：scope `apps:destructive` 标为高风险——默认不勾选、醒目警告 + 必须额外勾选「已了解风险」才能批准；`apps:read` / `apps:write` / `apps:destructive` 增加说明文案。
- **回调凭据必须显式 scope**：创建时 scope 为空会被拒绝（空集合等价于「应用当前及以后被批准的全部 scope」）；既有空 scope 凭据不受影响，列表标注为旧凭据。密钥管理器在没有主密钥时拒绝生成 / 使用私钥（不再有明文落库路径）。
- **迁移**：`0246`（待确认记录增加请求来源 `auth_type`）。

### 安全（M3 渗透测试一轮，均有回归用例）
- 修复：应用错误文本曾被原样作为 `app_error_code` 回传给 MCP 客户端（可被用于提示注入 / 泄露）——现在只转发符合错误码格式的值。
- 修复：`remotesig.Verifier` 曾接受小写方法与重复的签名头（头部走私歧义）——现在一律拒绝。
- 已验证无问题并固化为对抗性测试：SSRF（十进制 / 八进制 / 十六进制 / IPv6 映射 / 区域标识 / userinfo / 端口 / 大小写、解析到内网的主机名、DNS 重绑定、混合记录、重定向、超大 / 乱码响应）、白名单不放宽其它目标、签名重放 / 篡改 / 换钥、回调凭据越权 / 过期 / 猜测 ID / 撤销后使用、令牌类型混淆、MCP 工具名伪造与越权（通配符不含 destructive、跨应用 / 未启用 / 未授权）、确认单次性与并发竞争、提示注入（描述与结果）。


### 邮件管线（M4，纯增量，既有应用零改动）
- **六个新契约（均走开放契约注册表，声明在 `providers.ext`；使用它们的清单必须要求 `urmail_version >=2.7.0`）**：`message.after_store@1`、`mail.rule.condition@1`、`mail.rule.action@1`、`mail.compose.template@1`（声明式）、`attachment.scan@1`、`archive.export@1`；新增 scope `mail:read`（成员委托）、`mail.snippet:read`、`mail.rules:extend`、`compose:template`、`attachment:scan`、`attachment:scan_content`、`archive:export`。
- **`message.after_store`**：邮件入库提交后异步通知应用（仅 INBOX，不阻塞投递）；载荷只有元数据，摘要需声明 + 成员委托 `mail.snippet:read`；任务幂等（租户 + 邮箱 + 应用 + 消息），重试复用同一 `request_id`，指数退避（15 秒起、封顶 30 分钟），用尽进入死信，管理员可重放；每次调用前复核授权，撤权后任务取消而不是死信。
- **规则扩展**：应用条件 / 动作以 `plugin.<app_id>.<name>` 出现在成员规则编辑器，参数表单来自应用的 JSON Schema 并在保存与执行时校验；条件是受限同步调用，失败 / 超时 = 不匹配，一封邮件最多 16 次应用条件调用；动作异步，应用返回的效果只能是 `mark_read` / `star` / `label` / `move` 白名单，只作用于触发规则的那一封邮件，任何非法效果使整个响应作废。
- **写信模板**：静态模板（单遍 `{{变量}}` 替换、HTML 全转义、主题单行、不能覆盖内建变量）与动态模板（应用输出一律当纯文本）；写信窗口新增模板选择器。
- **附件扫描**：milter 内联同步（`hooks[]` 新阶段 `attachment.scan@1`）与入库后异步两种模式；判决 `clean` / `suspicious` / `infected` / `error`，`infected` / `suspicious` 复用现有垃圾邮件隔离流程并记录发现；管理员按应用选择失败时放行或隔离；按 SHA-256 缓存 `clean` 判决（按租户隔离）；默认只发元数据，附件字节需要「清单声明 + scope 批准 + 管理员内容授权」三者同时满足。
- **归档导出**：具备内容权限的管理员（控制台权限 `archive:content` + Step-Up，且不受「仅限部分域名」限制）发起，核心后台分批调用应用，产物保留 24 小时；受限下载（POST，经审计与 CSRF），跨租户 / 取消 / 过期一律 404；撤权后作业中止（作业已入队或发生在两批之间同样生效）；每租户最多 3 个进行中的导出。
- **控制台**：应用详情新增「邮件管线」面板（阶段启停、超时、失败策略、内容授权、预算、24 小时统计、最近发现、死信重放）；规则编辑器接入应用条件 / 动作；写信窗口模板选择器；归档导出管理接口。
- **接口**：`/api/v1/plugins/{id}/pipeline[…]`、`/api/v1/archive-exports[…]`、`/api/v1/mailbox/pipeline/{rules,rule-extensions,compose-templates}`（控制台 / 成员接口，不在 `/api/open/v1` 内）。
- **迁移**：`0250`（管线设置 / 任务队列 / 规则 / 扫描缓存与发现，含行级安全）、`0251`（归档导出）。
- **SDK**：`sdk/plugin-go` 新增管线契约常量与请求 / 响应类型（`pipeline.go`）。

### 安全（M4 渗透测试，均有回归用例）
- 已验证无问题并固化为对抗性测试：应用读取其它邮箱的邮件（委托缺失 / 撤销）、规则动作越权（非白名单效果、跨邮箱 / 跨租户、控制字符注入）、钩子拖慢 / 阻塞投递与规则放大 DoS（异步 + 预算 + 条件调用上限）、附件内容泄露（三重授权，缺一不发送也不下载）、模板注入与 XSS（单遍替换、转义、不可覆盖内建变量、主题头注入）、重复投递幂等、导出跨租户下载 / 取消、撤权后残留访问。
- 修复：管线设置存储在 `stages` 为 nil 时写入 NULL 违反非空约束（现统一规范为空数组）。


> **M5 / 可写来源与双向同步**（日历与通讯录同版；`SyncMinCoreVersion = 2.7.0`）。升级后全部现存来源保持 `direction='pull'`（只读镜像）；实例开关 `URMAIL_SYNC_WRITABLE_ENABLED` 与通讯录写回 `URMAIL_SYNC_CONTACTS_WRITABLE` **均默认关**，不开启则无任何外部写回。

### 可写来源与双向同步（M5，纯增量；升级后全部现存来源保持只读）
- **可写来源**：外部日历 / 通讯录来源（直连 CalDAV / CardDAV 与应用提供的来源）可由成员显式开启「允许回写」，把本地新增 / 修改 / 删除同步回来源。四层授权全部满足才可写：实例开关（L0）→ 租户策略（L1，直连 DAV 另需主机白名单）→ 应用写 scope 经管理员批准（L2，仅应用来源）→ 成员逐来源同意（L3，管理员不能代开）；数据库触发器是最终执法点。**升级后所有现存来源保持 `direction='pull'`（只读镜像），行为与旧版逐用例一致。**
- **双向同步引擎**：PG 租约 + `generation` 栅栏的多实例调度、脏集合出站队列（按链路 + 条目合并）、基线三方比较、属性级补丁写回（保留未建模属性）、冲突策略（LWW 钳制远端时钟、败方版本保留 30 天）、删除撤销窗口（默认 10 分钟）、批量删除熔断（出站 / 入站 / 24 小时上限）、指数退避与每主机令牌桶、回环抑制与乒乓检测、备份恢复后的对账隔离；链路状态与条目状态机、审计事件与 Prometheus 指标（无内容、低基数）。
- **回收站**：日历事件与联系人的软删除统一进入 30 天回收站（Web / CalDAV / CardDAV / EAS / 插件 API / 引擎应用远端删除一视同仁），支持恢复（含在可写来源上重建、作为副本恢复）、永久删除与清空；清理任务提升每邮箱 sync floor，使过旧的设备游标失效并触发客户端全量重同步。**存量墓碑由 `TrashBackfill` 分批处理**：升级前 30 天内删除的进入回收站可见，更早的按邮箱摊到升级后第 2–7 天清理，且有 24 小时「上膛」缓冲，期间可 `urmailctl trash backfill pause|abort`。
- **通讯录（T7）**：CardDAV 适配器（`davadapter/carddav*.go`，复用 CalDAV 同一安全层：拒绝全部 3xx、凭据钉死 host:port、条件请求、写后读回基线、412 恢复）；vCard 属性级补丁器（`syncpatch/vcard*.go`，3.0/4.0 往返、分组不导入、注入防护）；组合 `syncpatch.New` 按 Kind 分派；批量闸（`batchgate`，CSV / 合并 / 批量删除；合并删除 → `USER_REVIEW`；放行 / 保留上游：`POST /workspace/sync/outbox/{id}/release|keep-upstream`）；`URMAIL_SYNC_CONTACTS_WRITABLE` 默认关。
- **日历参会人编辑 + 二次确认（单一发送方）**：含参会人的事件可编辑；每次会通知他人的操作都必须先经服务端 `sync-preview` 生成名单 / 发送方 / 变更摘要，再凭单次确认令牌落地（令牌绑定会话 / 事件 / 版本 / 载荷与名单摘要，由数据库守卫触发器强制，Web 之外的 CalDAV / EAS / 插件路径无令牌一律被拒）。通知只有一个发送方：上游调度 → 来源服务器发；否则 urMail 经既有 iMIP 管线发；两者都不可行 → 明示「不会通知任何人」。含外发限额（单邮箱 / 单租户每日收件人、冷收件人、突发、熔断）、撤销窗口（默认 120 秒）、参会人本地备注与「重新发送」。既有 iMIP 入口在可写链路事件上收敛为 `SYNC_SCHEDULING_MANAGED`。
- **新契约（走开放契约注册表，声明在 `providers.ext`；使用它们的清单必须要求 `urmail_version >=2.7.0`，旧核心目录自动过滤）**：`source.calendar.sync@1`、`source.contacts.sync@1`（WASM 导出 `on_source_sync`）；新增高风险 scope `source.calendar:write`、`source.contacts:write`。既有 `source.*@1` 契约与三个官方应用清单零变化。
- **开关与默认值**：`URMAIL_SYNC_WRITABLE_ENABLED`（实例总开关，**默认关**）；`URMAIL_SYNC_CONTACTS_WRITABLE`（通讯录写回，**默认关**）；`URMAIL_TRASH_BACKFILL_ROWS_PER_SEC`（存量墓碑打标速率上限，默认 `4000`）；租户策略 `sync_policy`（`writable_enabled` 默认关、`direct_dav_writable` 默认 `off`、`scheduling_edit_enabled` 默认开但仅在可写开启后有意义，阈值与外发限额均带数据库硬上限）。
- **控制台与成员界面**：设置 → 外部来源增加「允许回写」同意流程与同步状态；「同步问题」页（失败 / 冲突版本 / 待确认删除）；回收站页；日程通知确认对话框与撤销条；控制台「同步策略」、应用详情「可写来源与同步」页签、运维「回收站存量清理」面板。
- **运维命令**：`urmailctl sync status|pause|resume|disable-writable`（`pause|resume` 支持 `--all|--plugin <id>|--mailbox <addr>|--scheduling`）；`urmailctl trash backfill status|pause|resume|abort`；`urmailctl status` 展示两个开关。运维手册与事故手册新增对应章节（部署手册「2.7.0 可写来源与同步」、事故手册「可写来源与同步故障」）。
- **接口**（控制台 / 成员接口，均不属于 `/api/open/v1`）：`/api/v1/workspace/dav-sources/{id}/sync[…]`、`/api/v1/workspace/sync/{issues,outbox,notifications}[…]`、`/api/v1/workspace/trash[…]`、`/api/v1/mailbox/calendars/events/{sync-preview,batch-sync-preview}` 与 `X-Urmail-Sync-Confirm` 请求头、`/api/v1/console/workspace-sync/{policy,links,trash-backfill}[…]`；`GET /workspace/dav-sources` 响应只增 `sync` 块，不改既有字段。
- **迁移**：`0260`–`0270`（链路与映射列、出站队列与捕获触发器、触发器 v2、冲突版本与运行记录、回收站列与 sync floor、租户策略、通讯录专用、多辐射预留、调度确认 / 外发账本 / 本地备注 / 守卫触发器；`0269` 放行参会人单实例 RSVP 的 `partstat` 覆盖与 `notify_plan`；`0270` 补上物理 DELETE 的调度守卫）。**`0262` 的 down 逐字节还原 0216 的只读触发器**；存在可写链路或非空出站队列时，迁移 down 会被拒绝（回滚前须先 `urmailctl sync disable-writable`）。0260–0270 号段至此用完。
- **前后端对齐（M5 收尾）**：同意文本 `m5-v1` 由服务端权威校验（摘要钉死，不符 403 `SYNC_NOT_CONSENTED`）；事件追加 `sync{class, lock_reason, link_id, writable}`；同步问题追加败方快照 / `loser` / 外发通知失败项（`ledger_id`、`notify_mode`）；批量删除确认 >200 项须重新输入口令；事件与联系人删除响应带 `outbox_id` / `undo_until`（撤销条）；重复事件「此次及之后」单次提交（`scope=thisandfuture`）；确认对话框 / 撤销条改为 App 级全局宿主（含邮件内邀请应答）；`sync-preview` 限流返回 429 + `Retry-After`。
- **管理员诊断**：`GET /api/v1/console/workspace-sync/diagnostics`（熔断器 / 保护中的链路 / 死信，只读脱敏）与 `POST /api/v1/console/workspace-sync/dead-letters/{id}/replay`（超管 + Step-Up + 审计；调度类死信拒绝），应用详情「集成」页的同步面板新增「熔断与死信」区；链路表按 `sched_lock` 显示「解除调度锁」。
- **保留期与隐私**：新增每小时的调度保留任务（`notify_plan` 里暂存的明文收件人 / 已加密凭据兜底擦除，令牌 30 天、外发账本 90 天、冲突区到期清理）；撤销删除时在同一事务内取消尚未发出的外发通知。`daily_digest`（每日外发摘要）推迟到后续版本。
- **SDK**：`sdk/plugin-go` 新增 `source_sync.go`（提供方侧请求 / 响应类型与 `on_source_sync` 辅助）；开发指南新增「可写来源与双向同步（2.7.0）」章节（操作、错误码、幂等要求、一致性夹具）。
- **应用提供方适配器与一致性校验（T3b）**：核心侧 Provider 适配器 `provider://<应用ID>/<来源ID>`（WASM 插件宿主与 M3 远程服务共用 `plugin.ProviderClient`，传输对适配器透明）；每次调用前后复核授权（运营批准 / 启用范围 / 声明未改指 / 读写 scope 已批准 / 成员委托 / 安全模式），撤权下一次调用即被拒；响应按硬限制整批拒收（≤200 项、单条 ≤256 KiB、响应 ≤8 MiB、键 ≤2048 字节、cursor ≤2 KiB）；`AUTH_EXPIRED` → `SYNC_AUTH_FAILED`（需处理，不吊销）；通知单一发送方在适配器层强制（无确认令牌不触达提供方；投递结果由核心哈希后丢弃明文）。新增 `urmailctl provider conformance`（`--builtin` / `--package` / `--host-url`）、SDK 参考实现 `plugingo.MemorySourceSync` 与示例应用 `sdk/examples/source-sync-example`。
- **升级与回滚要点**：升级前 `pg_dump`；升级后先看 `urmailctl trash backfill status`；`URMAIL_SYNC_WRITABLE_ENABLED` 保持关，先灰度一台，先开日历后开通讯录（≥2 周）。回滚首选关实例开关；回退二进制前执行 `urmailctl sync disable-writable`。详见部署手册。

### 安全（M5 渗透测试，T6）
- 已验证无高危并固化为对抗性测试（详见 `docs/security/m5-sync-pentest-report.md`）：越权回写、跨邮箱 / 缺 GUC、恶意空快照、放大 DoS、解除链接永不上游删除、凭据 / 3xx 脱敏、回环乒乓、时钟操纵、ICS/vCard 注入、撤权 TOCTOU、管理员不能代开写、通知不外泄、备份恢复隔离、回收站越权、确认疲劳、双发保护、外发放大、令牌重放、ORGANIZER 伪造、存量清理 abort；混沌（断连 / 乱序 / 重复）与模糊冒烟通过。
- 修复：CalDAV 不可解析条目改为交引擎隔离（成员「同步问题」可见 `UNPARSEABLE`），删除「仅 ETag、无正文」临时缓解。

### 发布前审查修复（2.7.0，均有回归用例）
- **远程 Provider 外发授权**：核心在向远程服务发送成员数据前统一校验应用当前是否持有已批准的 `remote.service:use`（此前出站路径不校验该 scope，撤销后仍可调用），并接通清单新增的可选字段 `locality`（`local` / `cloud`）与 `data_classes[]`：`cloud` 必须有成员为该应用授予的云端同意；`local` 或省略时若实际目的地是公网地址同样要求同意。契约改道（含 `ai.task@1`）不再能绕过 AI 的 locality + Consent。拒绝码 `REMOTE_UNAUTHORIZED` / `REMOTE_CONSENT_REQUIRED`，拒绝写外发审计（只含服务 ID 与数据类别）。既有清单无需改动即可继续运行。
- **邮件正文导出权限**：归档导出的列出、发起、取消、下载统一改为控制台权限 **`archive:content`**（新增；`super_admin` 默认持有，`ops_admin` 预设不含），不再随 `system:manage` 下放；仍需 Step-Up 且不受域名范围限制。后台执行作业时逐批复核发起管理员是否仍持有该权限。
- **导出运行中撤权**：作业认领后、打开每个邮箱前、读取每一批邮件前和每次调用应用前都重新核对应用的阶段启用、批准 scope、`content_granted`、当前清单声明（目标 / 格式 / 附件）与邮箱启用范围；作业已入队或发生在两批之间的撤权都会让作业以 `not_authorized` 中止，不再读出或交出附件。
- **默认部署开关**：`compose.yaml` 接入 `URMAIL_SYNC_WRITABLE_ENABLED`（默认 `false`）、`URMAIL_SYNC_CONTACTS_WRITABLE`（默认 `false`）与 `URMAIL_TRASH_BACKFILL_ROWS_PER_SEC`（默认 `4000`），`.env.example` 同步说明；不设置即为关闭，不会有任何外部写回。
- **首次同步基线**：可写链路在完整基线持久化之前一律不推送。首次拉取失败、超时或列表不完整时链路保持 `initial_sync`（不再被置为 `degraded` 而开始推送），同一轮与后续重试都受此约束，直到一次完整列表落库并推进 `last_full_scan_at`；手动把长期不可达的链路拉回时，没有基线的链路也回到 `initial_sync` 而不是 `degraded`。
- **通讯录批量闸**：批量删除按**所有**受影响地址簿逐个判定（此前只探测第一个联系人的地址簿，跨地址簿混选可绕过确认）；超过 500 项直接拒绝。待审状态与本地变更在同一事务内提交，覆盖批量删除、CSV 导入与合并删除，引擎不会在两者之间把删除推送到上游。成员端补齐交互：批量删除遇 `SYNC_CONFIRM_REQUIRED` 弹出带来源名称的确认框，「同步问题 → 待确认」里的批量项提供「同步到外部来源」与「保留外部来源条目」，批量删除 / 导入 / 合并产生待审项时给出提示。
- **无库 Go CI**：`TestSingleSenderProperty` 在未设置 `URMAIL_TEST_DATABASE_URL` 时正确跳过（此前父测试因步数不足失败）；真库下仍执行单一发送方属性测试并保留不少于 1,000 步的要求。
- **历史版本兼容性**：按 `2.0.0`–`2.6.x` 目标做升级预检或包恢复时，按这些版本实际的 Host ABI / Core SDK `3.0.0` 评估（此前误用当前的 `3.1.0`），要求 `host_abi >=3.1.0` 的应用现在会被正确判为不兼容。
- **SemVer 下限**：清单下限校验从有限抽样改为按解析后的比较器区间精确判定，覆盖低版本窄区间与 OR 范围（例如 `>=2.6.1 <2.6.3 || >=2.7.0` 无法再通过 `2.7.0` 下限）。
- **集合与安装一致性**：原地升级、回滚与暂存版本激活改为「只读校验 → 落库 → 提交对账」。同版本摘要冲突、激活竞争或其他安装失败时，旧应用的集合定义与可写状态保持不变；同一应用的安装 / 启用 / 回滚在进程内串行（每个数据根只有一个 `urmaild` 写入者）。
- **邮件管线幂等**：投递实例以（邮箱、文件夹、UIDVALIDITY、UID）标识，同一次投递重试去重；不同投递即使共用同一个 RFC `Message-ID` 也各自执行回调、规则与扫描。交给应用的 `message_id` 仍是原始 `Message-ID`。
- **预留方向**：按 SY-05，`PATCH /workspace/dav-sources/{id}/sync` 与开启回写在 2.7.0 拒绝 `push`（`INVALID_PARAMS`），只接受 `pull` 与 `both`；既有配置不受影响。
- **错误文案**：补齐 `SYNC_UNAVAILABLE` 与 `INVALID_STATE` 的中英文文案。

升级须知：
- **`archive:content`**：无需迁移。超级管理员不受影响；依赖归档导出的 `ops_admin` 或自定义管理员需由超级管理员在「管理员与权限」里勾选「归档内容导出」。该权限不随 `system:manage` 自动获得，属于有意的收紧。
- **默认开关**：升级后外部日历与通讯录写回保持关闭；开启顺序与环境要求见部署手册 §8。
- **兼容范围**：Manifest v5、Theme Manifest v3、Host ABI 3.1.0、Core SDK 3.1.0、UI Contract 2；只做增量，要求 Host ABI `^3.0.0` 的既有应用不受影响（三款官方应用已对照黄金夹具回归），只有要求 `>=3.1.0` 的应用需要不早于 2.7.0 的核心。升级前可在每台主机用 `urmailctl upgrade-check --target 2.7.0` 对已安装版本做下限评估。
- **回退**：与上文「升级与回滚要点」一致——先 `urmailctl sync disable-writable` 再回退镜像；默认开关关闭时没有可写链路，迁移 down 不会被拒绝。

### 已知推迟（不阻塞本仓库编码门禁）
- **真实上游 / 设备手工**：Radicale、Nextcloud 夜间契约；iCloud / Google / Outlook 桥冒烟；iOS / Android(DAVx5) / EAS 手工矩阵——标推迟，见 `docs/acceptance/m5-sync-acceptance.md`。
- **O-1~O-5**：上游静默调度等残余存疑点保持保守默认；真实服务器档案未建。
- **`daily_digest`**（每日外发摘要）：通知类别 / 时区日界未定，本版未实现。
- **多辐射拓扑**：迁移 `0267` 仅预留，GA 仍为 1:1（`push` 方向同样按预留处理，见下「发布前审查修复」）。
- **CI 长 fuzz**：建议接入 `Pentest|Chaos` 与 `-fuzztime=300s`（本版文档已注明；CI 配置未强制改动）。

### 其它
- 校验：`i18ncheck` 新增 `error.SYNC_*` / `error.TRASH_*` 与 `workspace.sync.*` / `workspace.trash.*` / `console.sync.*` / `workspace.notification.sync.*` 键（zh-CN / en 一致）。
- 验收矩阵：`docs/acceptance/m5-sync-acceptance.md`（对照设计 §21.5）。

## [2.6.0] - 2026-12-11

### 账号体系：以邮箱为主
控制台管理员与其邮箱现在是**同一个账号**，邮箱密码就是账号密码。此前管理员（`users`，argon2）与邮箱（`mailboxes`，SHA512-CRYPT）各存一份互相独立的密码，先初始化后建域名邮箱的部署会出现两个密码并存、各入口校验结果不一致。

- **唯一被校验的凭据是邮箱密码**：`/auth/unified-login`、旧 `/auth/login`、修改密码、敏感操作二次验证（密码兜底）全部校验绑定邮箱的密码；`users.password_hash` 退化为派生副本，在登录发现过期时用已验证的明文刷新，改密时同步写入。
- **无邮箱账号不能登录**：旧 `/auth/login` 与统一登录回退路径不再允许仅有 `users` 记录的管理员登录；不能关联到任何活跃邮箱的管理员行一律拒绝（并在迁移中清理）。
- **邮箱地址形式的管理员自动关联同名邮箱**：登录时找到同地址的活跃邮箱即绑定（`admin_profiles.mailbox_id` 与 `mailboxes.user_id`），以邮箱密码为准。
- **邮箱侧改密同步到管理员**：邮箱自助改密、Roundcube 桥接改密、管理端重置邮箱密码都会刷新对应管理员的派生密码，并因凭据版本变化撤销旧控制台会话。
- **控制台「修改密码」同时修改邮箱密码**，并撤销该邮箱的旧会话。
- **创建管理员必须有托管邮箱**：邮箱所在域名不是活跃托管域名时返回 `ADMIN_MAILBOX_REQUIRED`，不再创建只能「假登录」的管理员；已有同名邮箱时直接绑定，所给密码成为邮箱密码。
- **MFA 以邮箱为准**：绑定时邮箱已启用 MFA 则管理员行跟随邮箱，不再被管理员行覆盖；绑定不再用随机密码凭空创建邮箱（返回 `MAILBOX_REQUIRED`）。
- **`urmailctl setup` 必须有邮箱**：先用 `urmailctl init` 创建主域名与邮箱；`setup` 把管理员绑定到该邮箱，并让两处凭据使用同一个密码。
- **新增 `urmailctl admin reset-password --email <邮箱>`**：一次设置邮箱凭据与对应管理员的控制台凭据（同一个密码），并撤销两边的会话；密码读自 `--password` 或 `URMAIL_ADMIN_PASSWORD`，永不回显。用于恢复两套密码已经不一致的部署。
- **迁移 0222**：按地址绑定未绑定的管理员、回填 `mailboxes.user_id`、绑定对的 MFA 以邮箱为准（只有一侧有 MFA 时补齐，不丢保护）、删除没有活跃邮箱的管理员行（有历史引用的改为禁用）。

### 修复
- **`urmailctl init` 与 `/setup/bootstrap` 在当前表结构上必然失败**：租户 upsert 使用了不存在的唯一约束 `(slug)`（应为 `(brand_id, slug)`），主域名以 `active` 写入却缺 `verified_at`，被 `domains_active_requires_verified_at` 拒绝。首个管理员的邮箱必须位于主域名下，并写回 `mailboxes.user_id`。

### 安装
- 安装脚本：管理员邮箱必须在主域名下；提供 Cloudflare Token 时除 A 记录外，缺失的 MX / SPF / DMARC 也会补建（已存在的绝不覆盖，失败只告警），DKIM 由初始化后的 DNS 计划服务发布。

## [2.5.2] - 2026-12-11

### 修复
- **Telegram 等外部通知渠道收不到新邮件推送**：通知偏好迁移（0214）只保留了插件里「显式保存过」的推送设置，且界面没有任何入口能创建「新邮件 → 外部渠道」偏好，已绑定的用户因此静默失去新邮件推送。
- **投递表行级安全策略缺失**：`workspace.notification_deliveries` 强制行级安全却没有策略，触发器一旦要写入投递记录就会因 SQLSTATE 42501 中止整条通知写入。迁移 0221 增加仅允许触发器上下文插入的策略。

### 变更
- **外部通知渠道改由渠道插件自己控制**：核心不再按成员偏好表决定是否投递，而是把每条工作台通知交给该邮箱所有已启用、已批准、声明了通知渠道且有有效绑定与授权的插件渠道（邮件通知另要求 `mail:read` 授权），由插件按成员在插件里的设置决定转发什么。已绑定、从未保存过设置的用户按插件默认值恢复新邮件推送。
- **通知偏好页只保留站内选项**：移除各外部渠道列（如 Telegram Bot），`PUT /workspace/notifications/preferences` 对非站内渠道返回 400；页脚入口改为「在应用中管理外部通知渠道」。没有安装对应插件时不会出现任何外部渠道选项。
- 清理两个已废弃的 i18n 键。

## [2.5.1] - 2026-12-11

### 性能与导航
- **工作台页面切换提速**：进入邮件等页面前预取路由代码，悬停导航项时预热收件箱列表请求；空闲时顺序预取其余页面（Save-Data / 2g 网络自动降级）；冷启动不再等待登录校验后才下载外壳与当前页。4x CPU 节流下，首页到邮件由约 1.6 秒降到约 0.3 秒，长任务由 4 个降到 1 个。
- **体积与请求数**：lucide 图标合并为单个 vendor 包，邮件入口顺带下载的日历、来源视图、高级筛选、命令面板、快捷键帮助、重新登录弹窗改为按需加载；品牌信息请求加 30 秒共享缓存；外壳不再把应用页、通知页整体拉进首屏。
- **任务页**：每行状态下拉改为交互后再挂载真实 Select，监听器由约 9.4 万降到约 2900；行与看板卡片 memo 化。
- **联系人页**：排序复用 Collator 与拼音缓存，列表窗口化渲染（1000 人挂载脚本时间约 750ms 降到约 100ms）。
- **笔记页**：列表项与 Markdown 预览 memo 化，长列表屏外项启用 content-visibility。
- **样式重算**：工作台表单控件规则由 `body:has(...)` 改为 `html[data-ws-surface]` 属性选择器，避免 DOM 变更引起整页样式失效。
- **列表日期格式化**：zh-CN / en 手写，不再首次构造 Intl 格式器；其他语言回退 Intl。

### 界面
- 侧边栏「设置」入口移到「应用」正下方，常驻（展开与收起均显示）。
- 表单控件统一为 Vellum 扁平发丝线风格；禁用态主按钮对比度提高；暗色写信浮窗层次增强；写信浮窗与行内回复的 To / Cc / Bcc 走 i18n。
- 移动端：首页邮箱容量完整显示；邮件阅读头发件人邮箱不再断行；未读点与复选框分列；联系人分组头不透明；首页编辑工具条不再压标题行。

## [2.5.0] - 2026-12-11

### 视觉重做（工作台全量对齐 Vellum Editorial 暖纸墨韵）
- **工作台全部子页按 mockup 01 重做视觉与结构**：外壳（侧栏 `--um-sidebar` 信笺底、导航当前项墨纸胶囊、底栏三态主题 + 语言胶囊 + 用户行）、首页（单容器四段 KPI、7:5 纸卡双栏）、邮件三栏（白纸卡选中行 + 3px 阅读条、印刷信笺阅读窗格）、日历、联系人、任务、笔记（markdown 预览新增管道表格）、应用、通知中心、组织目录、设置 12 子页、命令面板、写信浮窗与编辑器、各类弹窗。功能、路由、API、i18n 键与 `data-testid` 均未改变。
- **主操作墨色化**：主按钮统一为墨色实心；品牌蓝仅保留于未读点、3px 阅读指示条与焦点环。内置主题皮肤激活时 `--primary` 同步指向 `--um-cta`，不再回落品牌蓝。
- **内置默认主题**：默认风格变体 `warm-paper` 升级为「暖纸墨韵 Vellum Editorial」（id 不变，无需迁移）；暗色采用暖炭墨 `#161513 / #1D1B18`，侧栏更深一档 `#12110F`。
- **新增令牌**（已登记 `sdk/ui-contract.json`）：`--um-sidebar`、`--um-nav-active`、`--um-shadow-card`；列表选中令牌 `--um-row-selected` / `--um-row-active` 由蓝底改为中性纸色。
- **首页编辑模式**：拖拽排序与 1x1 / 2x1 尺寸切换默认隐藏，点击「编辑首页」后显示；已保存的布局偏好继续生效。首次访问且宽度不小于 1280 时侧栏默认展开。

## [2.4.0] - 2026-12-11

### 新增与视觉升级（Vellum Editorial 暖纸墨韵 + 应用自定义 Icon）
- **应用自定义 SVG/图片 Icon 全链路**：`manifest.json` 支持声明 `icon`（安全相对图片路径 `.svg`/`.png`/`.webp`/`.jpg`/`.jpeg` 或 Lucide 图标名），`/api/v1/mailbox/workspace/apps` 自动解析并返回带包 digest 的 `/_ext/plugins/...` 安全 `icon_url`；前端 `PluginIcon` 支持自定义图片及失败回退，覆盖侧栏固定应用、`/workspace/apps`、命令面板与设置侧栏；官方三款应用（`external-mail`、`telegram-bot`、`urmail-ai`）同步配齐专属 SVG 图标。
- **工作台 Vellum Editorial 暖纸墨韵视觉体系**：固化亮色暖宣纸（`#F9F7F3` / `#FFFFFF` / `rgba(28,25,23,0.08)`）与暗色暖炭墨（`#151413` / `#1E1D1B`）表面令牌及三处纸墨微动效（遵守 `prefers-reduced-motion`）。
- **邮件印刷信笺与全站精修**：收口邮件阅读窗格单行不换行工具栏（高频 6 项 + `··· 更多` 下拉菜单）与 `15px/1.7` 印刷信笺排版；工作台首页对齐 `max-w-[1160px]` 与纸墨轻出场；联系人/日历/签名/DAV 设置替换原生 `<select>`/`checkbox` 为 shadcn 控件，补充 DAV 空态、签名卡片与笔记评论删除确认。

## [2.3.1] - 2026-12-11

### 优化与修复（工作台 UX 第二批）
- **侧栏底栏方向 02 与移动端重构**：桌面端底栏落地三态直选图标组（浅色/深色/自动）+ 右侧语言胶囊 + 向上贴合去重账号菜单；移动端「更多」菜单重构为带遮罩、抓手与安全区适配的底部抽屉（Bottom Sheet），消除角落漂浮弹窗。
- **通讯录 / 通知中心 / 应用页 / 命令面板收口**：消除 `/workspace/contacts` 双层顶栏与重复组织目录入口；通知中心统一 `max-w-4xl` 对齐、补充滚动容器与「全部标为已读」；应用页为插件卡片补齐图标与撤销二次确认；命令面板修复 `⌘K` 二次按键关闭与键盘上下滚动跟随。
- **日历 / 任务 / 笔记 / 邮件细节修复**：修复日历快捷 RSVP 错文案并开放桌面端侧栏折叠；任务看板去虚线框嵌套、支持 0 结果空态/清空筛选与标题点击编辑；笔记补桌面可见标题栏、未保存指示点、`⌘S` 保存与关联邮件取消；修复邮件 `#`/`?` 快捷键不可达、写信浮窗移动端溢出与 `Escape` 竞态、定时发送/稍后提醒 UTC 时间偏移、无 AI 任务时隐藏空 `<details>` 框。

## [2.3.0] - 2026-12-11

### 优化与重构（工作台 UX 第一批）
- **外部邮箱彻底融合进三栏邮件工作台**：`mail-sources.ts` 完整保留 `special_use`/`snippet`/`has_attachments`/`flags` 元数据；账号切换栏统一显示完整邮箱；外部文件夹按「系统核心（收件箱置顶）/ 自定义文件夹 / 默认折叠 Gmail 分类」三层排序并中英本地化；外部邮箱视图升级为三栏分栏工作台（带时间、发件人清洗、摘要、附件图标、星标、已读/未读与右侧 HTML 优先阅读窗格），移除重复的蓝色「写信/刷新」按钮；顶栏刷新、搜索、密度与分栏切换全面联动当前外部账号；接入统一富文本写信器 `WebmailComposeDock`（发件人可自由切换主邮箱与外部账号）。
- **工作台侧栏底部与客户端指南重构**：侧栏底部收敛为「管理控制台 → 设置 → 独立一行明暗/语言快捷按钮 → 最底用户账号栏」；「客户端配置指南」直接打开 `/guides/clients` 并消除循环跳转；修复主题图标反转、移动端重复切换器、折叠侧栏固定应用居中与 Tooltip。
- **工作台设置 12 子页体验统一**：消除 10 个子页的双重标题叠罗汉；统一修改密码/休假/转发表单为白底卡片，在应用专用密码旁增加 `/guides/clients` 入口；修复自动转发确认弹窗内误复制摘要卡 Bug；修复插件 `settings.tabs` 侧栏标签显示应用名与页头对齐；清理 Sieve/配额/插件设置中的裸露英文与硬编码文案。

## [2.2.2] - 2026-12-11

### 优化与重构
- **工作台侧栏底部收口**：将「设置」、明暗模式与语言切换统一收进底部账号菜单（新增邮箱副标题与菜单展开指示），底部仅保留精简的「管理控制台」（管理员可见）与账号栏。
- **通知中心重构与去噪**：将通知列表与通知偏好合并为 `/workspace/notifications` 顶部双 Tab；偏好页升级为「5 类协作与系统必要通知（日历邀请、任务指派、任务到期、笔记新评论、安全告警）× 通知通道」`Switch` 矩阵表并显示本地化通道名称（消除 `plugin:*` 原始 ID）；将普通新邮件移出站内通知中心与偏好列表（外部通道推送如 Telegram Bot 仍独立正常工作）。
- **邮件多账号按账号切换**：绑定外部邮箱后，邮件栏顶部常驻紧凑账号切换列表（含 3px 账号色条、未读角标与超过 4 个自动折叠），移除底部「统一收件箱」与外部账号树；切换账号即联动切换完整文件夹树、邮件列表与写信默认发件账号（零外部账号时自动隐藏）。

## [2.2.1] - 2026-12-11

### 优化
- **工作台首页与外壳全面打磨**：移除桌面端空白顶栏并将通知铃铛并入侧栏；顶部 4 张 KPI 卡片收敛为单容器 4 段紧凑统计条；3 列瀑布流升级为平衡的 7:5 主次双栏（保留拖拽排序与 `1x1`/`2x1` 切换）；修复收件箱摘要已读/未读层级、左对齐与发件人显示名解析；移除空态虚线框嵌套并补充就地「新建日程 / 新建笔记」入口；修复待办禁用按钮对比度、中文日期分隔与固定应用通用语义图标。

## [2.2.0] - 2026-12-11

### 变更与优化
- **控制台 v2.2 信息架构与侧边栏重构**：将控制台侧边栏收敛为四域扁平导航（总览 / 邮件与组织 / 工作台与应用 / 基础设施与安全），全面落地 AP-20「应用中心」术语，并补齐命令面板快捷路由。
- **统一页内导航组件 `ConsoleTabs`**：为应用中心、站点与证书、通知与审计等复合页面引入统一的页内 `ConsoleTabs` 导航原语，取代零散的二级侧边栏折叠项。
- **控制台表面 Token 与基础原语升级**：引入参考 Linear / Vercel / Resend 的控制台表面色、边框与排版 Token 及页面骨架原语，同步优化控制台总览指挥中心与外观定制器体验。

## [2.1.0] - 2026-12-11

### 变更
- **移除外部主题扩展，收敛为内置主题与品牌外观定制**：移除 `.urtheme` 外部主题扩展、主题市场/画廊与 `urmailctl theme`，收敛为单一内置亮/暗主题 + 内置高对比补充项 + 控制台品牌与外观微调（保留平台级与按域名覆盖，迁移 `0220`）。

### 修复
- **修复 Step-Up 校验 `401` 误触发登出**：修复控制台敏感操作（如升级插件）在 Step-Up 输入错误密码/验证码返回 `401` 时误触发登出并跳转登录页的问题。

## [2.0.2] - 2026-12-11

### 修复
- **修复入站邮件监听轮询停用域名导致 Dovecot 认证拥堵与 Bot 邮件列表超时**：`internal/services/integration/watcher` 轮询邮箱时补齐 `tenants.status = 'active'`、`domains.status = 'active'` 与 `urmail_domain_mail_ready(...)` 过滤（与 Dovecot `db.conf` 对齐），避免对已停用/未就绪域名的邮箱反复发起必败 Master-User IMAP 登录。
- **修复 `urmailctl theme install` 默认核心版本判断**：缺省 `URMAIL_CORE_VERSION` 时回退为编译期写入的核心版本号。

## [2.0.1] - 2026-12-11

### 安全与修复
- **安全模式（Safe Mode）端到端收口**：安全模式下停止拉取工作台 AI 任务与扩展应用列表、隐藏新建 AI 任务操作（保留已保存摘要的查看与删除），并在工作台全局搜索请求中透传 `?safe_mode=1`。
- **操作面板与登录页隔离修复**：为 `WorkspaceActionPanel` 接线 `WorkspaceAppFrame` 的 `onAction` 动作处理（`navigate` / `openCompose` / `open_url` / `toast`）；登录页挂载时无条件清理残留的工作台主题 DOM（`#urmail-theme-tokens`、`data-urmail-skin`、`link[data-urmail-theme-css="1"]`）。
- **文档与版本契约同步**：对齐 UI 契约变量覆盖层级（核心默认 → 主题 → 管理员 → 用户），清理应急手册中已退役的 `esm-revoke` 命令与 `esm_authorized*` 字段引用，更新发版手册 `URMAILCTL_REF` 至 `v2.0.1`。

## [2.0.0] - 2026-12-10

### 应用平台 2.0

- 官方应用升级到 Plugin Manifest v5、WASM Host ABI 3、Core SDK 3 和 UI 契约 2。工作台由核心渲染声明式界面，交互页面在隔离 iframe 内运行。
- 增加按域、部门和组管理的应用范围、独立的成员授权，以及通知、搜索、小组件和外部数据的 Provider 能力。
- 核心保存并去重默认邮件摘要。定向摘要可另存、设为默认或删除。应用独立保存云端同意和个人 BYOK 授权。
- 外部 CalDAV 和 CardDAV 来源以只读集合出现在工作台及支持的同步客户端，撤权时同步移除。
- 主题升级到 Theme Manifest v3，支持独立的基础主题和补充主题。官方应用和 Frost 升级到 4.0 系列，签名 Catalog 保留旧核心可用的发布记录。

## [1.3.2] - 2026-12-10

### 修复
- **控制台找不到“批准扩大权限”的入口**：权限扩大的实时升级只会被暂存（旧版本继续运行，状态 `pending_reapproval`），但后端从未计算 `permission_diff`、列表接口也不返回 `staged_version`，“已安装插件/插件详情”页的再批准入口因此从不出现，升级看起来“自动回退”。现在后端为暂存升级计算并返回权限差异与 `staged_version`；已安装页新增“批准并恢复”入口，详情页按状态显示；升级成功后若仅暂存会明确提示“需要超级管理员批准”。
- **暂存升级的批准会丢失新增权限**：`POST /plugins/:id/restore` 在未显式传入权限列表时按旧清单补全默认值，会把新版本新增的 scope/host/capability 裁掉；现在暂存升级按暂存版本的清单补全。

## [1.3.1] - 2026-12-10

### 修复
- **`urmailctl safe-mode enable/disable` 在线上报错**：写审计日志时直接使用 `store.New(tx)`，绕过了 `timestamptz`↔`int64` 的 PostgreSQL 兼容层，导致 `audit_log.created_at` 扫描失败（该问题自 1.2.x 起存在）。改用 `db.Queries(tx)`；`urmailctl sieve migrate-legacy` 同样修正。

## [1.3.0] - 2026-12-10

### 破坏性变更（插件 / 主题契约收口）
- **核心与扩展完全解耦**：核心边界收敛为后端 + `/login` + `/console`；`/workspace` 可降级但可自愈。一次性删除全部历史兼容契约（manifest schema 0/2/3、`ui_slots`、`nav_placement`、`command_actions`、`home_widgets`、`ThemeType`、主题 schema 1 等）。
- **插件 HTTP 路由命名空间**：插件公开路由统一位于 `/_plugin/<id>/…`，manifest `routes[].path` 改为插件内相对路径（宿主传入相对 `path` 与 `base_path`）。Telegram Bot 的 `/tg-app` 迁移到 `/_plugin/telegram-bot/app`，webhook 迁移到 `/_plugin/telegram-bot/webhook/<secret>`；升级 telegram-bot 3.1.0 后需在 BotFather 更新 Mini App URL 并在插件设置中点击「测试连接」重新注册 webhook。
- **UI 契约 v1**：新增 `sdk/UI_CONTRACT.md` 与 `sdk/ui-contract.json`（`data-um-*` 属性、`--um-*` 变量、`--um-ext-*` 扩展命名空间）；manifest `compatibility.ui_contract` 声明所依赖版本。

### 安全与稳定性
- **扩展运行时隔离**：同源 ESM 仅限官方包与超管授权的第三方包；启动看门狗（连续失败自动进入安全模式）、服务端安全模式（全局恢复模式与 `?safe_mode=1`）、离开工作台时整页导航卸载扩展、授权即时撤销；`@urmail/hooks` 公开门面只读，`ctx.api` 拒绝名单与跨插件 RPC 限制。
- **钩子管线**：终止类动作（reject/defer/deny/require_challenge/quarantine）仅对「超管批准的 security_critical」钩子生效，其余降级为放行 + 审计；拒绝率熔断；SMTP 阶段在宿主不可达时 fail-closed（451），认证阶段 fail-open；审批匹配同时校验阶段、优先级、超时、`security_critical`、`fail_policy`。
- **内部密钥拆分**：新增 `URMAIL_PLUGIN_HOST_CONTROL_SECRET` 与 `URMAIL_PLUGIN_HOOK_SECRET`，与 `URMAIL_PLUGIN_INTERNAL_SECRET` 严格分离（缺省回退并一次性告警）；`upgrade.sh` 自动补齐缺失密钥。
- **`/_ext` 资源服务**：URL 含包摘要，摘要不符先查元数据即 404；进程级 LRU 缓存与按 IP 限流；同版本不同摘要拒绝；主题 CSS 词法校验（作用域选择器、禁外链、keyframes/font-family 须带主题 id 前缀）与包体限制。
- **供应链**：catalog 索引签名新增 `sequence` / `expires_at`（客户端棘轮 + 迁移 `0212`），摘要必填，禁止同版本覆盖，发布工作流 SHA 固定与 `npm ci`。
- **插件生命周期权限**：启用/批准/回滚/卸载/目录源/自动更新/域范围需超级管理员 + Step-Up；发布者所有权校验；隔离的插件修复后可恢复启用。
- **Caddy 日志脱敏**：`/_plugin/*` 的 webhook 路径密钥与 `access_token`/`token`/`code`/`state` 查询值在访问日志中替换为 `***`。

### 迁移
- `0209`（发布者所有权与 OAuth 客户端索引、`hook_approval_recorded`）、`0210`（`builtin-vellum` 归一为 `builtin-default`）、`0211`（旧契约清理，两阶段：本版不删除 `theme_type` 列）、`0212`（catalog 索引棘轮）。

### 升级注意
- 官方插件需同步升级到 3.1.0（telegram-bot 需在控制台重新批准）；核心升级与 telegram-bot 升级之间，旧的 `/tg-app` 与 webhook 会短暂 404。
- 第三方主题若 `@keyframes` / `font-family` 名称缺少主题 id 前缀，将无法安装。

## [1.2.0] - 2026-12-09

### 新增与优化
- **工作台首页瀑布流与顶部 KPI 插槽**：移除首页底部冗余的「工作台应用 / 管理控制台」卡片；将工作台概览升级为 3/2/1 列等宽瀑布流（支持组件自适应高度与插件 iframe 无边框/高度声明）；将顶部指标条纳入统一可编辑的 `home.kpi` 插槽，支持核心指标与插件共同扩展。
- **工作台应用页内置应用分区**：`/workspace/apps` 新增内置应用（邮件、日历、通讯录、任务、笔记）展示区，并支持一键固定/取消固定到侧边栏。
- **插件设置页单一渲染收敛**：插件个人设置页统一实行声明式 Schema 与自定义 iframe 互斥渲染，消除重复表单并对齐样式；补齐 AI 助手云端授权开关与服务商本地化文案。
- **Sieve 多条件与多动作规则构建器**：过滤规则编辑器升级支持多条件（含「所有邮件」`always` 条件）与多动作组合（移动文件夹、标为已读、标星、打标签、多目标自动转发 `forward_targets`、保留副本、静默丢弃），并在 Sieve 规则与「邮件自动转发」设置之间新增双向联动提示横幅。
- **历史 Sieve 规则批量迁移工具**：新增 `urmailctl sieve migrate-legacy` 命令行工具与数据库迁移 `0204`，支持在保留既有转发/分拣脚本的前提下将历史 `legacy_v80` 邮箱安全接管为 `managed` 模式。

### 修复
- **历史自动转发规则不可见修复**：修复前后端 `legacy_managesieve` 字段对齐问题，并在缺少本地 `.sieve` 文件时优雅兜底返回空规则，避免读取旧邮箱规则时报错；修复 Telegram Bot 设置页绑定账号名称渲染与重复解绑按钮问题。

## [1.1.1] - 2026-12-09

### 修复
- **Dovecot Master-User 全局 ACL 授权修复**：修复启用 `acl` 插件时 Master-User 会话因缺少全局 ACL 授权导致 `SELECT INBOX` 被拒并引发邮件列表 `502 IMAP_UNAVAILABLE` 的问题；启用 Master-User 时自动在 `conf.d/urmail-global-acls` 写入 `* user=<masterName> lrwstipekxa`。

### 文档
- **双语 README 重构**：重新设计现代极简风格英文主 [README.md](README.md) 并新增简体中文 [README.zh-CN.md](README.zh-CN.md)（含核心能力矩阵、Mermaid 架构图、官方扩展索引与折叠部署配置）。

## [1.1.0] - 2026-12-09

### 新增与架构升级
- **完整主题单一模型与工作台多视图外观预览**：移除 `skin`/`app` 双模式，统一为完整主题（支持 `assets/*.css` 与包内自管 `i18n/*.json`）；自定义外观右侧预览区升级为完整 Workspace 导航壳，支持首页 / 邮件 / 写信 / 日历 / 任务 / 笔记 / 通讯录 / 登录页 8 视图实时预览；外观路由统一接入 `appearance:*` RBAC。
- **核心与插件彻底解耦**：移除全部核心硬编码 AI 与外部邮箱 UI/RPC 及 `excludeCapabilities` 抑制；拆分 `/api/v1/mailbox/theme/bootstrap` 与 `/api/v1/mailbox/plugins/runtime`，托管 `/_plugin-sdk/plugin-ui-sdk.js` 并支持自动主题变量注入；新增 WASM 可选生命周期钩子（`on_activate`、`on_deactivate`、`on_uninstall`）；新增统一通用 OAuth 回调接收器。
- **工作台首页画布拖拽编辑与富结构化插件小组件**：引入 `@dnd-kit` 支持卡片画布直接拖拽排序、右上角快捷尺寸/配置弹窗/隐藏按钮、隐藏组件一键恢复与草稿态统一保存；扩展插件无关的富结构化声明式小组件协议（状态列表、快捷操作、空态引导与全量 `*_key` 多语言）。
- **插件与主题多语言元数据自管理**：`manifest.json` 与目录索引支持 `i18n`（`name` / `description` / `readme`），市场未安装条目、已安装列表、详情页与搜索均按当前语言自动本地化，彻底清除核心词典中残留的插件文案。
- **统一身份、单一 MFA 源与 Dovecot Master-User**：统一管理员与邮箱账号登录会话及单源 MFA，引入确定性 Dovecot Master-User 派生，消除管理员切入工作台缺少邮箱会话或 502 异常。
- **零卡顿语言/亮暗色切换与快捷入口**：i18n 词典内存缓存消除重复拉取与全量正则开销，亮暗色同步切换抑止过渡风暴；Console 顶栏与 Workspace 侧栏新增一键快捷切换组件。
- **控制台 UI/UX 优化**：批量选择改为显式切换模式、移除插件列表重复入口、同步侧栏插件更新角标。

### 安全与修复
- **全栈安全与可靠性加固**：修复认证/RBAC、Open API、MCP、插件宿主、agentd 及 PostgreSQL 16 备份/恢复验证脚本中的多项安全与稳定性问题。
- **插件运行时与目录同步修复**：修复插件 UI CSP 放行 `/_plugin-sdk/` 脚本与 `srcdoc` 读信框架、透传小组件 `ConfigSchema`/`DefaultEnabled`、放行 `allow-downloads`、补齐读信插槽完整上下文与写信 `insert_text` 动作；修复「目录源与治理」及主题市场同步未刷新全局缓存的问题。
- **仓库脱敏清理**：清理全部 Git 托管代码与文档中的非通用域名与示例主机名。

## [1.0.2] - 2026-12-08

### 新增与优化
- **安装初始化与默认引导一体化**：`install.sh` 接入 `urmailctl init`，支持绑定默认域名与管理员邮箱、自动生成 DKIM 密钥并支持预配置 Cloudflare 凭据；首次登录未完成 DNS 解析时自动引导，工作台顶部展示 DNS 待配置横幅。
- **域名与 DNS 管理 UI/UX 重构**：精简为 2 标签视图，新增友好中文报错映射、DKIM 折叠/展开、总览检查清单、DNS 凭据库快捷入口及向导自动匹配托管区。
- **内置官方目录源**：默认预置官方插件与主题目录源（`urMail Official Catalog`）。
- **Web 站点 DNS 自动探测**：Caddy 站点 DNS 标签页支持打开时自动探测平台凭据并核对解析状态。

### 修复
- **Postfix 容器化出站与队列修复**：将 `master.cf` 中 Postfix 内部服务 `chroot` 统一设为 `n` 并在容器入口同步 `/var/spool/postfix/etc/` 兜底，修复 Docker 拓扑下出站无法解析外部 MX 记录的问题；`urmail-agent` 执行 `postqueue`/`postsuper` 自动附带 `-c /srv/urmail/config/postfix`。
- **投递队列与日志解析修复**：修复 `telemetry` 正则漏匹配 `postfix/submission/smtpd` 等二级 syslog 标签的问题，并允许超级管理员查看完整投递队列，消除总览数量与队列列表不一致。
- **ACME DNS-01 与长事务修复**：修复 `cert.manage` 与 `caddy-sites` 文件管理接口在 `RequireTenantTx` 长事务中调用 `urmail-agent` 的事务竞态与锁占用；将 DNS-01 TXT 固定等待改为 60s 公网 DNS 轮询校验。
- **工作台登录与写信导航修复**：修复独立写信页发送成功后连续触发两次 `navigate(-1)` 误跳回 `/login` 的问题，MFA 引导页「进入工作台」改为 `replace` 跳转；清理旧 `/webmail/login`、`/webmail/contacts` 残留路径，并为无邮箱会话访问 `/workspace` 增加明确提示。
- **运维与权限修复**：收紧 `install.sh` 中 `backup`/`maintenance` 目录权限为 `0700`（`0:0`），修复 `STORAGE_USAGE_UNKNOWN`；修复添加域名向导 `204` 响应解析、管理员 RBAC 初始化及品牌默认文案。

## [1.0.1] - 2026-12-08

### 修复
- **官方目录包下载重定向修复**：修复从官方目录（GitHub Releases 等）下载插件/主题发布包时未跟随重定向的问题，在每次跳转前继续执行 SSRF 安全校验后再跟随重定向。

## [1.0.0] - 2026-12-08

urMail **v1.0.0** 正式版（GA），正式定型**以邮箱为身份的开源自托管团队工作台**，采用 **PostgreSQL 16 + Docker Compose** 统一交付与运行。

### 支持范围说明
- **正式支持**：Docker Compose 单栈部署 + PostgreSQL 16（`install.sh` 全新安装 / `upgrade.sh` 升级）。
- **已移除**：彻底移除 SQLite 代码及旧版 `.deb` 打包。

### 核心特性与架构演进
- **以邮箱为身份的团队工作台（`/workspace`）**：统一单 SPA，涵盖 Vellum Webmail v2（PostgreSQL 会话投影索引、38,000+ 封大型收件箱高速分页与排序、跨箱会话与双层消毒隔离 iframe 渲染）、四视图日历（月/周/日/日程，CalDAV / ICS / 邮件邀请 RSVP）、组织通讯录与个人联系人（CardDAV）、团队任务与笔记、全局命令面板与工作台首页。
- **单平台统一管理控制台与细粒度 RBAC（`/console`）**：合并 `/platform` 与 `/console`，移除多租户壳层；新增 `identity.admin_profiles` 与按域名范围隔离（`all` / `selected`）、5 套预设角色模板、最后一名活跃超管防自锁保护、强制 MFA 与敏感操作 Step-Up 认证。
- **开放平台与多端接入**：`urmail-gateway` 三层认证（Session / `urk_` API Key / `urp_` PAT / OAuth 2.1）、`/api/open/v1` 开放接口、Webhook 与 Outbox、MCP 与 `urmailctl` CLI。
- **WASM 插件生态（`.urplug`）与可编程主题体系**：单一 `urmail-plugin-host`（wazero）宿主与 Host API、同步协议/认证钩子（`urmail-milter`）、工作台混合 UI 插槽与沙箱桥接、声明式配置、官方目录定时同步/安全自动更新/降级保护/安装向导与批量操作；独立主题 SDK、全屏定制器、登录页皮肤与回滚。
- **域名、DNS、Caddy 站点与备份可观测性**：统一 DNS 生命周期与服务商凭据库、Caddy 自定义站点托管与统一 ACME 证书管理、age 加密本地/异地 S3 备份与升级前新鲜备份门禁、告警规则与可观测性栈。

## [1.0.0-rc.1] - 2026-12-04

v1.0.0 发布候选版本（Release Candidate 1），正式定型 **PostgreSQL 16 + Docker Compose** 单栈交付形态与 Vellum Webmail v2 全套邮件协作体验。

### 支持范围说明
- **正式支持**：Docker Compose 单栈部署 + PostgreSQL 16（`install.sh` 全新安装 / `upgrade.sh` 升级）。
- **实验/内部工具**：SQLite 单引擎模式与 `urmailctl cutover reverse-migrate` 仅作为内部/实验工具保留，不列入 v1.0.0 生产支持范围。

### 核心特性与重构
- **Docker Compose 一键安装与升级（`install.sh` / `upgrade.sh`）**：统一交付 `urmaild`、`urmail-agent`、`urmail-signer`、`postfix`、`dovecot`、`caddy`、`postgres` 全栈服务及可选 `observability` 监控栈（Prometheus、Alertmanager、Grafana、node-exporter），支持 Cloudflare 自动写解析与 ACME 证书签发。
- **多租户隔离与品牌白标**：PostgreSQL 行级安全（RLS）双保险隔离、`SET LOCAL` 事务上下文、自定义品牌域名与独立外观配置。
- **Vellum Webmail v2 与大邮箱性能优化**：
  - 全新三栏阅读工作台，支持会话线程栈、跨文件夹成员关联（`INBOX`/`Sent`）、草稿持久化保留 `In-Reply-To`、HTML 双层消毒与无脚本隔离 iframe 渲染。
  - PostgreSQL 会话投影索引（支持 38,000+ 封大型收件箱高速分页与排序），`POST /messages/flags` 与 `POST /selections/:token/apply` 内联同步 PG `FlagDelta`，配合前端默认即时标记已读、非阻塞 HTML DOM 就绪检测与列表/角标乐观更新，消除切信与标已读 `409` 延迟。
  - 记住邮箱密码锁定时限内跨重启自动恢复会话凭据（sealed `imap_secret`），减少重复解锁打断。
- **Vellum 联系人与日历工作区**：重构三栏联系人（个人/租户通讯录、部门分组、最近联系人自动补全、去重/合并）与四视图日历（月/周/日/日程，RFC3339 序列化与邮件邀请 RSVP 联动）。
- **备份、安全与运维门禁**：age 加密本地/异地 S3 备份（含精确 `Content-Length` 与 4 工件完整清单校验）、升级前新鲜完整备份 `preflight` 检查、Postfix 出站退避上限控制与发布 CI 门禁。

### 历史切片（Phase 1 SQLite 原型）

Phase 1 SQLite 单引擎运行时基础能力、隔离契约与 CI 全链路收口（S0–S5 / S7；S6 auth 快照、S7.5 SQLite restore 接线与 S8 生产切换为后续切片）。

### 数据层与隔离
- 新增 SQLite 单引擎连接工厂（`internal/sqlitedb/open.go`）：强制每连接 `PRAGMA foreign_keys=ON`、`busy_timeout=5000`、`journal_mode=WAL`、`synchronous=NORMAL`，启动 `OpenExisting` 校验 `PRAGMA user_version = 7` 与 `schema_migrations` 无 dirty 行。
- 落地 `migrations_sqlite/`（`0001_init.sql`–`0007_backup_offsite_state.sql`），含 5 张 append-only 表（`audit_logs`、`announcements`、`channels`、`ai_usage_requests`、`delivery_events`）的 `RAISE(ABORT)` 引擎级触发器。
- 落地 `internal/db/isolation` 方法级作用域装饰器（覆盖 `store.Querier` 703 个方法），对缺少租户上下文或跨租户参数直接拒绝并纳入 PR CI 快集回归。

### 备份与首启准备
- 新增 `urmailctl` SQLite `VACUUM INTO` 快照能力（`cmd/urmailctl/backup_sqlite.go`），在 `wal_checkpoint(TRUNCATE)` 后生成独立快照并校验 `integrity_check=ok` 与 `user_version=7`；`backupauto` 保留 `metadata-only` 与 `local-mail-and-metadata` 完整集合校验语义，`preflightFreshBackup` 在 SQLite 单引擎下保持 fail-closed。
- 新增 `urmailctl config prepare --first-boot` 离线首启配置准备入口（`cmd/urmailctl/config_prepare.go`），在已有升级围栏或已渲染 manifest 时硬拒绝，不放宽常规升级门禁。
- SQLite `urmailctl restore` 当前保持 fail-closed 拒绝（`cmd/urmailctl/restore_database.go`），待后续 S6/S7.5 交付。

### CI 与构建
- 运行时镜像（`Dockerfile`）补齐 `dovecot-sieve` 以支持 `compile:sieve`；全量 CI（run `45572290894`）17 个 job 全绿。

## [0.6.27] - 日期待定

会话视图体验收口：方向①②访谈四项决策落地。无数据库迁移。

### 会话（Thread）

- 系统发件人真链会话保留归组，子行默认收起（内联子行仅在显式点击会话徽标后展开）；内联展开的子行中，发件地址或显示名命中自动发件人标记（mailer-daemon/noreply/no-reply/donotreply/auto-responder/postmaster 等，与后端 `internal/webmail/threading.go` 同一清单）的退信行「回复」前缀以更小字号（11px）与弱化灰字渲染，普通子行样式不变。
- 巨线程弱聚合措辞：服务端盖章 `weak_aggregation`（>20 封）的会话，列表会话徽标与会话栈主题条计数徽标由纯数字切换为「相关 N 封」弱化措辞（i18n `webmail_next.thread_related_count`，zh「相关 {{count}} 封」/ en "{{count}} related messages"）；弱聚合会话点击会话徽标不再内联展开子行，直接打开会话栈，子行保持默认收起，徽标/栈入口保留。
- 列表内联展开维持已追认的条件版终态（成员全载内联展开、缺载进栈），正文渲染隐私纵深维持双层消毒 + same-origin 无脚本 iframe；两项均仅在代码内标注决策，无行为变更。

## [0.6.26] - 日期待定

热修补丁：升级前新鲜备份 pre-flight 与手动备份落库。无数据库迁移。

### 备份

- `urmailctl upgrade fence` 新增升级前新鲜备份 pre-flight：在停写之前检查最新一条 backup_runs 必须是 **complete**（`local-mail-and-metadata`）且 success，并按 manifest 名称中的 stamp 计算代际新鲜度（默认窗口 24h，`--fresh-backup-window` 可配）——无 run、failed、运行中、metadata-only、超窗、重传旧 manifest 均拒绝 fence 并给出指引。升级前恰好一次异地失败不再只能 break-glass 出炉。
- 平台库不可达（配置加载失败、DSN 缺失、连接失败、最新 run 读失败）时 pre-flight 不阻断：降级为警告并把 `[preflight degraded: platform DB unreachable: <原因>]` 写入 fence reason 留痕——修库往往正是升级的目的。`--skip-preflight` 显式跳过同样写入 fence reason 供审计；install.sh 识别 `URMAIL_SKIP_FRESH_BACKUP_PREFLIGHT=1` 转发该开关，runbook 见 `docs/operations/upgrade-fence-preflight.md`。
- release/upgrade 侧严格门禁（probeBackupOffsite）同步要求最新 run 为 complete success：metadata-only success 不再能过门；例行 apply 对 failed / metadata-only run 保持降级告警不阻断。
- 手动 `urmailctl backup upload` 现在也写 backup_runs：上传全部 artifact+manifest 并通过远端 cipher 复检（新增 `backupauto.VerifyUploadedGeneration`，与定时 worker 共用）后才标 success，失败落 failed 并记原因——preflight 与门禁看到与定时 worker 同一真相。
- `LastRunHealth` 增补 Scope 与 ManifestName 字段供门禁判定；无数据库迁移。

## [0.6.25] - 日期待定

热修补丁：备份可靠性（offsite 上传、run 状态、退避与门禁）。无数据库迁移。

### 备份

- offsite S3 上传改带精确 `Content-Length`：age 密文先落私有 0600 spool 临时文件（明文同目录，不可写回退系统 temp），stat 出确切长度后再 PUT，上传后即删；修复 MinIO 等 S3 兼容端对 chunked PUT 回 `HTTP 411 MissingContentLength` 导致异地备份全部失败的问题（生产 run 613c652e）。`s3Store.Upload` 对未知长度（size<0）直接拒绝，负长度不再可能到达 wire。
- 配置了异地目标（URMAIL_BACKUP_OFFSITE_URI）时，offsite 上传/验证失败将 run 标记为 failed 并在 error 中写明原因与保留代际的磁盘用量；不再出现「本地成功+异地失败=success」让发布前新鲜完整备份门禁假通过。retention 保持 fail-closed，`backup_offsite_failed` 告警保留。
- 失败退避：连续失败的 run 按 1h→2h→4h→8h→16h→24h（封顶）指数退避重试，退避状态由 backup_runs 失败连续数推导（重启不丢，成功即重置）；S3 故障期间 24h 内最多约 5 次全量本地备份，不再每小时一次。
- fresh-backup 门禁仅限 release/upgrade 路径（VerifyReleaseRuntime strict）；例行 apply 对 failed 备份 run 降级为 Degraded 告警，不再回滚阻断证书续期与配置收敛。
- spool 空间预检：加密前检查明文所在目录可用空间（Linux statfs；未知空间跳过不阻断），避免明文+密文同目录瞬时约 2x 占用把盘写满。
- offsite 告警去重：offsite 失败只发 `backup_offsite_failed`，同一次失败不再双发通用 `backup_failed`；verify 阶段校验和不匹配同样落为 failed run。

## [0.6.24] - 日期待定

热修补丁：外发 SMTP 失败重试上限。无数据库迁移。

### 邮件

- 生成的 main.cf 新增外发重试上限：`inet_protocols = ipv4`（原 `all`）、`minimal_backoff_time = 900s`、`maximal_backoff_time = 7200s`、`queue_run_delay = 900s`、`smtp_connect_timeout = 15s`、`smtp_mx_address_limit = 2`；不可达远端 MX 不再对每个解析地址每分钟重试，避免单封 deferred 邮件刷爆 25 端口出站。
- 不写 `maximal_queue_lifetime`，保持 Postfix 默认 5 天，瞬时故障仍可恢复。
- 无数据库迁移。

## [0.6.23] - 日期待定

热修补丁：修复 webmail-next 回复草稿续写后丢失线程的问题。无数据库迁移。

### 会话与线程

- 回复与回复全部保存为草稿时，草稿载荷未保留原信 `Message-ID`；关闭撰写窗或刷新页面后从草稿续写发出，发送请求体缺少 `in_reply_to`，回复落到新线程。现 `in_reply_to` 随草稿一起持久化（本地活动草稿与服务端草稿），续写发出时携带原信 `Message-ID`，回复仍进原会话栈。
- 转发与新建草稿不携带 `in_reply_to`，其草稿续写发出同样不带，转发仍保持开新线程，与 0.6.22 语义一致。
- 新增 compose dock 回归测试：草稿续写回复断言请求体含 `in_reply_to`，草稿续写转发与新建草稿续写断言不含该字段。

## [0.6.22] - 日期待定

热修补丁：修复 webmail-next 回复/转发未携带 `in_reply_to` 导致回复不进线程的问题。无数据库迁移。

### 会话与线程

- webmail-next 的回复与回复全部在打开撰写时未保留原信 `Message-ID`，发送请求体缺少 `in_reply_to`；SMTP 层因此不写 `In-Reply-To`/`References`，用户回复无法按会话聚合进原线程，会话栈缺少回复成员与「我」「已发送」标识。现回复/回复全部会把原信 `Message-ID` 作为 `in_reply_to` 随发送请求提交（后端既有契约校验并写 `In-Reply-To`/`References`），回复恢复进线程；转发保持开新线程，不携带 `in_reply_to`，不并入原会话栈。新撰写不受影响。
- 新增 compose dock 回归测试：回复场景请求体携带 `in_reply_to`，转发与新撰写场景不含该字段。

## [0.6.21] - 日期待定

热修补丁：修复跨箱成员接口对文件夹名未解码导致的 502，恢复会话栈与已发送成员标识。无数据库迁移。

### 会话与线程

- `GET /api/v1/mailbox/folders/:name/messages/:uid/thread` 在处理前解码 `b64.` 文件夹参数；此前直接把编码名当作 IMAP 文件夹名查询，IMAP SELECT 失败后返回 502 `IMAP_UNAVAILABLE`，前端因此无法获取跨箱成员，导致会话栈缺少已发送成员及「我」「已发送」标识（#122 相关）。
- 无法解码的文件夹参数返回 400 `INVALID_PARAMS`，不再以 502 呈现。
- 新增 handler 回归测试：编码 Sent/INBOX 文件夹、原始名兼容、`before` 游标透传、畸形编码 400。

## [0.6.20] - 日期待定

草稿：会话体验、正文渲染参数、界面令牌与备份更新；最终发布内容以 QA 验收结果为准。

### 会话与线程

- 收紧主题兜底归组，新增跨箱成员接口：扫描发起箱、INBOX 和已发送箱，支持窗口、锚定与向更早邮件分页（#104、#112）。
- 阅读区支持会话栈和已发送邮件；选中行有 thread_id 时查询跨箱成员，返回单成员时展示单封（#111、#118）。
- 会话栈加入主题、计数，以及发起箱成员的单封星标和删除操作（#117）。跨箱同 UID 成员的展开、操作目标和接力修复，以及已发送成员的「我」和「已发送」标识已随 #122 合并，最终版本验收待完成。
- #119 包含跨箱 UID 冲突和系统发件人归组调整；F-1、F-2 尚待真实场景回归验证。
- 本期临时限制：选中文件夹超过 300 封时，不向 IMAP 服务器发送 THREAD，列表逐封展示并标记会话未核验，不提供会话标识或计数；筛选结果较少时也适用。无法确认文件夹数量但页面可安全读取时也逐封降级。300 是保守门槛，不是资源安全容量保证（#119、#120；最终验收待完成）。
- 跨箱成员查询另有每个文件夹最多扫描最新 1000 封的上界，扫描不完整时标记 `bounded`，结果不代表完整邮箱；较旧的锚点可能不在扫描范围内（#112、#119）。

### 渲染与界面

- 服务端支持颜色模式和字号参数，并按模式处理邮件自带的样式规则；渲染缓存的宽松查找补充颜色模式与字号匹配（#115、#119）。
- 前端传递渲染参数并复用 304 响应（#110）；设置界面使用语义颜色令牌（#114、#116）；会话未核验时展示提示并保留单封操作（#120，最终集成待验收）。
- 单数字日期与带尾部时区注释的日期解析得到改进（#105）；#119 的 displayName 解码调整仍待 DEF-7 真实样本验证。
- 菜单键盘交互、768–1023px 列头防折行、刷新与全选按钮热区及首屏分包优化（#106–#108；最终浏览器验收待完成）。

### 备份

- 备份跨秒时文件名与异地清单时间不一致、导致异地备份被跳过的问题已有合并补丁和受控回归证据（#119），最终集成待验。此前 CI 中同样出现空清单名，但该次运行未记录可用的异地错误日志，具体原因尚未证实。

### 运维与升级

- 新增 `urmailctl recover-pending`：升级停写（fence）保持期间，存在未完成 apply journal（pending）时的唯一受支持离线恢复入口。以 root 在 hold 激活状态下运行；operation.lock 由恢复核心单次获取；恢复前对 journal 及两个 manifest 做有界原子快照（原始内容累计 32 MiB 上限、序列化与回滚读取 64 MiB 上限，创建阶段先验尺寸）；恢复 journal 引用文件并将 previous manifest 提交回 manifest.json/applied_manifest（原子顺序：文件→manifest→删 pending），DNS 与 spam journal 事前拒绝；不执行 systemctl start/stop/restart/reload，仅只读查询（show/cat/list-jobs），注意查询可使单元进入 loaded 状态（非启动）；私有证据自动归档于 `pending-recovery-backups/`。失败语义三态明确：pending 删除失败且 journal 保留时报告 manifest 已提交、pending 保留；一般失败回滚快照恢复原文件；成功后核验 pending 确已删除。agentd 不再要求重启 agent 才能清理 pending journal（仅适用于当前版本、非 DNS、非 spam-source 的 journal；该两类与 legacy v1 DNS journal 仍拒绝并要求人工处置）（#124）。
- failed 静止态前置白名单：仅 cert-renew 与 usage-sync 两单元（service 与 timer）可以 failed 态通过停写前置——须无 PID/cgroup/job、guard 生效、hold 的 inode/mtime/内容不变、前后两次观测稳定、timer inactive；failed≠inactive 的通用停写规则不变，此白名单并非邮件写权限放宽。Postfix 模板 guard 仅经 `systemctl cat` 校验（含逐个 loaded 实例的继承与生效性核验，不对模板名执行 show）（#124）。
- 构建工具链 Go 1.27.3 升至 1.27.4（GO-2026-6859 / CVE-2026-97054：net/http MaxBytesReader 触发的响应头并发竞态可致 HTTP/1 服务崩溃；1.27.0–1.27.3 受影响）。仅更新 go.mod 与 CI/打包 workflow 的版本入口，无依赖变更；govulncheck（v1.9.0，Go 1.27.4 工具链记录版本）全仓 0 个影响代码的漏洞（#124）。
- 适用限制：以上为代码与测试层证据（单元/集成测试、仓库 lint、govulncheck）。recover-pending 尚未在任何真实 pending 环境执行；G5 备份/恢复演练未完成，本条目不构成任何真实恢复通过证据。发布产物须以 Go 1.27.4 重新构建。

### 验收状态

- 本版本计划提供未签名的双架构 deb、manifest 和 SHA256 校验材料；SHA256 用于核对文件完整性，不提供发布者身份认证。现有远程安装路径要求签名清单，不能直接安装本次未签名产物；本地包路径的具体升级步骤及最终产物待验。

- QA 在产品基线 73701038 的真实 API/IMAP 中验证了 MOVE 返回目标 UID 与 UIDVALIDITY、反向 MOVE 和邮件位置，取得 ETag 200/304、认证 401/401/200 及无 `uid_validity` 的旧格式 GET 200 证据；未捕获原始 COPYUID 协议帧。隔离 qa2 邮箱的小规模合成样本验证了 members 的部分跨箱来源与无关邮件排除；members 分页、大规模和历史原场景仍待验证。旧格式 GET 不代表真实旧客户端兼容性通过，反向 API MOVE 不代表 UI 撤销通过。
- 最终 SHA 的浏览器主题、正文与复制、键盘焦点、768px 列头、滚动锚定，以及跨箱同 UID 星标、删除和 UI toast 撤销尚未验收。应用撤销依赖可靠的目标 UID 和目标 UIDVALIDITY；COPYUID 映射缺失、畸形或冲突时不提供撤销映射。该功能的 #123 后端修复和 #122 客户端接线已合并；最终验收尚未完成。
- 浏览器凭据工具曾实际拒绝保存密码；当前 HTTP 评审入口没有匹配的已保存登录，正式交付尚未恢复。浏览器验收仍是发版必需门禁。
- F-4 的间歇性 502 根因尚未定位；旧版评审实例的有界并发测试未复现，原触发路径仍须在最终版本的多个视口复测。F-1、F-2、F-3、F-4 均须通过 QA 复测后才能发版。与 v0.6.19 标签相比，产品基线 737010384d86d92ae794c8ae0778e0df933db348 的 migrations 目录无变更；升级路径仍待验证。发布日期待定。

## [0.6.19] - 2026-11-09

移动端顶栏溢出缺陷 D2 修复（QA v0.6.18 轻复验发现，存量问题被 #98 放大）。无数据库迁移。

- **<md 顶栏「更多」折叠**：个人通讯录/偏好设置收进 MoreHorizontal 更多菜单（44×44 触发、菜单项 h-11、外点关闭、手写菜单）；修复 375 视口 header 溢出（scrollWidth 462>375，偏好设置完全在屏外触摸不可达、通讯录右侧 35px 被裁；320/414 同样溢出）（#100）
- **320 根修**：搜索容器/输入补 min-w-0（flex 默认 min-width:auto 是残余溢出根因）；品牌文字 <md 隐藏（圆点保留）
- ≥768 完全回归：4 按钮常显 44×44、更多隐藏、密度带文字；320/375/414 三档 header/doc scrollWidth 均等于视口宽（含菜单展开态）

## [0.6.18] - 2026-11-09

批次 2 终验收口（QA 有条件放量两项处置）。无数据库迁移。

- **顶栏 icon 按钮触控热区**：高级筛选/刷新/通讯录/偏好设置 4 按钮实测 24–28px <44px——热区扩至 44×44（视觉图标保持 16px），375px/1600px 布局无溢出（#98）
- 钓鱼安全检查入口注释与实现对齐：入口对所有邮件常显（按需分析由用户主动触发，含已验签/已分析；结果区仅在检查运行后渲染）——产品口径 PM 拍板保留常显设计，QA v0.6.15「普通信无按钮」基线经 git 双证证伪（部署滞后）（#98）

## [0.6.17] - 2026-11-09

UIUX 评审批次 2 全量交付（语义令牌体系 / 骨架空态 / 移动端适配）。无数据库迁移。

### 语义令牌体系（#92 #93 #96，UIUX-BATCH2-SPEC 实施）

- **新增 22 个语义令牌**（theme-vellum.css）：品牌系（brand-strong/brand-soft/brand-border）、墨色系（ink-disabled/ink-hover）、表面系（surface-muted）、警告系（warning-fill/border/text/text-strong/strong）、危险系（danger-fill/fill-soft/border/text/strong/strong-hover）、成功系（success-fill/border/text）、AI 琥珀系（ai-accent/ai-accent-strong，与警告同值分令牌，独立演进）；全部对比度实测达标
- **硬编码色 951→1**：机械迁移 419 处 + 语义三组 131 处 + 判读定夺落实，全仓仅剩白名单 #78350F（度假横幅链接 hover）；`dark:` 前缀类保持 0；settings 目录豁免至下批次
- **CI 守门**：check-color-tokens.mjs 接入 lint（hex 阈值 <140 逐次不得回升、dark:=0 断言、测试 fixture 与白名单排除）；靛青→品牌蓝为规格预期视觉变化
- 判读治理三修正：琥珀家族按用途映射禁止按值匹配（#D97706/#B45309 双案）、信息蓝链接统一 brand-primary（Gmail/Outlook 标准）、danger/ink 按钮 hover 补档位

### 骨架屏与空态（#94）

- 列表骨架 8 行双条（行高随三档密度 52/40/32 联动、请求 >300ms 才渲染防闪、整块 200ms fade 无 pulse 闪光）+ 阅读区骨架
- 空态组件 WebmailEmptyState 三场景：空文件夹/搜索无结果/全部已处理（图标+标题+说明+动作，i18n zh-CN/en 双语齐备）

### 移动端适配（#95，375px Playwright 验收 11/11）

- 写信 FAB 56×56（safe-area 内边距、写信 dock 打开时隐藏、批量条激活自动让位）；顶栏密度按钮 <md icon-only 44×44（三档密度统一）；<md 默认锁定 comfortable 密度（触控目标 ≥44px，html 密度 class 同步修正全局覆盖）；批量条 <md fixed 钉底；顶栏 logo 375px 单行（#96）

## [0.6.16] - 2026-11-09

UIUX 批次 1 验证回票修复（暗色决策①b 收尾）。无数据库迁移。

- **theme-provider 缺省模式锁 light**：缺省 `mode` 落 `"system"` 跟随 OS 深色切换 `html.dark`，而应用无主题设置入口，系统深色用户被动进入红条 dark 变体+浅色外壳的半暗割裂态，与决策①b（应用级暗色 v1 不支持）冲突——未持久化/非法值/`"system"` 一律 clamp 为 light，仅显式 `"dark"` 激活（OS 监听保留休眠，供 v2 主题功能复用）（#90）
- 钓鱼红条 3 处 `dark:` 死变体清理（暗色下不可达）
- 测试同步：深色 OS 下缺省 light、非法值回 light

## [0.6.15] - 2026-11-09

UIUX 评审批次 1 + 钓鱼红条接线。含数据库迁移（0159，新表 mailbox_ai_phishing_findings）。

### UIUX 批次 1（运行时评审 2 P0+全 S 项，#84）

- **品牌主色令牌补全**：`--brand-primary` 全局未定义致未读点/正在读 3px 指示条六态不可见（computed-style 实测 rgba(0,0,0,0)）——theme-vellum.css 补 `#2563eb`，焦点环一并恢复
- **正文可复制**：移除工作台根 select-none，阅读区正文容器补 select-text（导航/列表行/控件各自 select-none 保留）
- i18n 泄漏修复：排序按钮 label+tooltip 与附件标题入消息目录（zh/en 各 8 键）
- 纯文本正文 text-xs→text-sm（leading 22px）；AI 四组件（cue strip/compose companion/selection polish/structured summary）10/11px→12px
- **暗色决策①b 落地**：AI 区局部 dark 类全部移除（应用级暗色 v1 明确不支持；vellum dark 令牌补全随批次 2 语义令牌迁移进 backlog，届时按主题令牌自然恢复双态）

### 钓鱼红条接线（#85 #86 #87，QA 实测检测 score=0.99/critical 后的唯一缺口）

- **分析结果持久化与暴露**（#87，migration 0159）：phishing_v2 分析成功后 upsert mailbox_ai_phishing_findings（UNIQUE(mailbox_id,folder,uid_validity,uid)，重复分析覆盖，mailbox 删除级联）；GET message 对分析过的邮件返回可选 phishing 对象 {score, risk_level, reasons, indicators, analyzed_at}（risk_level 恒为服务端按 score 映射，≥0.6=high/≥0.85=critical）；未分析/失败均无键=前端静默；assist 成功后按消息 evict 渲染缓存（新增 Cache.InvalidateMessage），重开即见结果；写入 best-effort+失败计数 urmail_ai_phishing_persist_failures_total
- **读信区触发入口与红条**（#85）：发件人行安全徽标旁新增「钓鱼与安全检查」，两步 consent 契约调用（无 selection、409 静默重试）；score≥0.6 渲染 #FEE2E2 红条（标题正下方、indicators 枚举、评分行），<0.6 静默轻提示，消息无 risk 键完全无感；6 例测试钉住状态机
- **polish 选区约束**（#86）：polish_v2 模板 v3 加「revised_text 仅含被润色 draft 改写」约束（修 QA 发现的模型整篇重写致上下文重复），评估 harness 新增 len_le/not_contains 断言

### 验收

- v0.6.14 定向复测可放量（QA：两项阻断修复确认、translate 200/20.7s、渲染/线程回归全绿）
- 红条最终验收：探针二号（超管信箱保留样本，score=0.99）随本版部署后由 QA 执行；UIUX 批次 1 视觉回归同步

## [0.6.14] - 2026-11-09

v0.6.13 定向复测两项前端缺陷快速修复 + 安全徽章判读定案。无数据库迁移（schema 158 不变）。

- **摘要类操作不再误传 selection**（#82）：HTML-only 邮件 AI 读信全链 409 AI_SOURCE_CHANGED——前端把整份渲染文本（Infura 信 15023 字）当作 selection 传入，服务端 strings.Contains(原文, selection) 必败、provider 未被调用。修复：selection 语义收窄为「用户真实选区」，摘要类操作（摘要/待办/关键日期/翻译/更简短 chips）一律不传，仅选区润色携带
- **选区润色请求补契约字段**（#82）：润色 400 INVALID_PARAMS——请求缺 body/draft（服务端空 Body 拒绝），popover 只弹「生成失败」。修复：润色请求带当前草稿纯文本（editor-tiptap 新增 draftBody 透传，空草稿回退选中文本）+ draft=选中文本；popover 按服务端错误码展示具体原因并可重试（409 静默重试仍失败才出 consent 卡）
- **安全徽章判读定案**（无代码变更）：红色高危条来自 Webmail 按需「钓鱼/安全检查」操作（投递链路不跑 AI）；琥珀条=认证证明缺失的设计行为（本地直注无 milter 证明、Sieve 转发副本按策略剥证明，均非回归）；钓鱼判定只采信管线 score（≥0.6=high、≥0.85=critical），模型枚举不采信
- **translate 502 复核定案**：v0.6.13 的 90s 翻译预算已生效（时序证据：结算时刻早于 30s 预算应到期点，ctx 未触发 deadline），502 为 provider 侧 ~29.5s 网关超时+fallback 快败的外部抖动，双失败硬终态契约按设计走完；硬失败台账可见（callErr 先结算再返回）

## [0.6.13] - 2026-11-09

v0.6.12 生产验收（QA 定向复验）缺陷修复批次 + CI 加固。无数据库迁移（schema 158 不变）。

### AI 缺陷修复（QA v0.6.12 验收产出，六项全修）

- **结果缓存键补 per-op 选项**（#76）：「更简短」chip 带 `length_limit=100` 仍命中默认摘要缓存返回旧 5 条要点——归一化操作参数纳入缓存键，同操作不同参数必为不同键
- **provider 错误走降级契约**（#78）：translate 两次 502 AI_UNAVAILABLE 双层根因——provider 结构化调用打满 30s 客户端超时（生产 ai_usage_requests id16/17 status=uncertain 实证，provider 从未返回）+ `CompleteValidated` 违反「provider 错误不重试直接降级」契约硬返 502。修复：provider 错误改走纯文本 fallback resend（成功→200 `degraded=true, degrade_reason=provider_unavailable`），fallback 也失败才是 502 硬终态；translate 调用预算 30s→90s（`ai.OperationCallTimeout` per-op）；评估集 27→28（translate 长文稳定用例）；HTTP e2e 钉住「structured 失败→200 degraded」「降级结果不缓存」
- **写信两步 consent 契约**（#77 #79）：`draft_new` 409 AI_CONTENT_CONSENT_STALE 根因=前端一步直发不带 `content_digest`（契约要求 preview_only=true 拿 digest → confirmed=true+digest，digest 绑定全部输入字段+folder/uid 字节级比对）。实现两步流（preview→run）、输入冻结+静默重走 preview、同 request_key、409 静默恢复（不再弹「生成失败」）——起草/diff/回退/采纳全链恢复可用
- **连通测试填充模型下拉**（#77）：按 UX SPEC [Settings-3]，`/ai/models` 成功后由文本框升级为模型列表
- **todos 卡标题随操作走**（#77）+ **线程文案「已加载 N / 共 M 封」**（#77，v0.6.11 遗留口径项）
- **配额可观测与零扣减实证**：`ai.CacheHitsTotal` 计数器；缓存命中零扣减经三重验证（代码路径命中即 return 先于扣减 / 口径 calls_used=台账行数 / 生产对照 QA≥6 请求 vs 台账 5 行精确吻合）

### CI 加固（#80）

- **offsite flake 根修**：testdb 集群 bootstrap 锁改 `pg_try_advisory_lock` 重试循环（100ms→2s 退避），锁等待专享 3 分钟预算（总 5 分钟）；MigrateTo 无界锁收紧；unlock 独立 15s context 防泄漏。实测复现旧缺陷（持锁 120s→旧代码 90.01s FAIL「lock cluster bootstrap: deadline exceeded」，正是单跑绿/并行挂的形状）→新代码 2m1.8s 正常取得 fixture
- **DSN 防呆**：`testdb.RequireDatabaseURL`——测试域近似名（URMAIL_TEST_DSN 等 6 个）直接 FAIL 并点名改名，根除「本地变量名写错静默 skip、本地绿 CI 红」；泛用名仅 CI 显式 REQUIRE=1 时 FAIL，不误杀合法无 PG 单测
- offsite 旅程 deadline 移到 fixture 之后起算（锁排队不再静默吃预算）；agentd manifest.json 工作区污染兜底入库

## [0.6.12] - 2026-11-09

双主线：**AI 邮件处理（重点功能，全链路工程化）** + **服务端渲染管线系统性收口**。无数据库迁移（schema 158 不变）。

### AI 邮件处理（重点功能）

产品原则：内置 Prompt + 结构化数据处理 workflow，不依赖模型自由发挥。深度设计经用户终审批准后实施（决策主文档 + UX 规格 + 管线技术设计，17 个 PR 分三线交付）。

后端管线（#61 #62 #63 #65 #68 #71 #73）：
- **内置 Prompt 模板注册表**（#61）：每操作 system+user 模板常量化，版本号随变更递增进 metrics 与响应体，回滚=revert；每请求随机 nonce 包裹邮件内容 + 数据声明——模型无法用正文伪造闭合标签逃逸；few-shot 全不用（省一半 token、消除模仿注入面）
- **结构化输出 schema 全覆盖**（#62）：摘要=要点/待办/关键日期/语言；起草=主题/正文/语气说明/模型假设清单；润色=改写文本+修改理由；翻译=译文+源语言检测；分类/钓鱼升级（risk_level 由分数映射兜底，防枚举字段被注入操纵）；DisallowUnknownFields 严格校验
- **契约 v2**（#63）：assist 响应带 degraded/degrade_reason/template_version/cache_hit；legacy 字段别名保一个版本兼容；OpenAPI 全量更新
- **校验→重试→降级**（#65）：schema 失败低温重试 1 次 → 仍失败换纯文本模板重发 + degraded 标注（用户永远拿到带标注的可用结果，ollama 小模型同样可用）；provider 错误不重试直接降级；配额一次操作幂等扣一次（预扣防刷量，重试/降级不重复扣）
- **输出侧注入加固**（#68）：SanitizePayload 递归剥离指令回显（只剥不拒，记 injection_attempts_total）；五用例钉住
- **操作结果缓存**（#71）：键=操作+模板版本+内容摘要（含租户维度），命中不调 provider 不扣配额回 cache_hit=true；降级结果永不定格缓存
- **双层评估集**（#73）：27 fixtures（9 操作×3 例），mock 评估即 go test 零 CI 改动；URMAIL_AI_EVAL=1 走真实 provider（阈值云端遵从率 ≥95% / ollama ≥80%）；钉住 fence 抽取、risk_level 映射防谎报、注入输入输出干净

前端（#66 #69 #72）：
- **设置抽屉第 8 分区「AI 智控」**（#66）：BYOK write-only key、key_configured 徽标、清除、模型连通测试、额度看板
- **读信摘要卡**（#69）：要点/待办/关键日期/语言结构块 + 追问 chips（更简短/只看待办/翻译本文）+ 长信/外文信轻引导条（场景化引导，不自动生成不浪费配额）+ 钓鱼安全徽章（低风险静默、高风险醒目）+ degraded 降级标注
- **写信 AI 伴侣**（#72）：880px 双栏对话面板（chips 调优+自由输入+版本历史回退+模型假设审阅折叠卡）+ 选区就地润色胶囊（diff+修改理由）+ 移动时 AI 建议一键转 Sieve 规则（AI 仅建议不执行）
- UX 范式（用户访谈拍板）：混合双形态（读信=嵌入卡片、写信=对话面板）、入口少而准；Ask 全邮箱问答移至下期（结合搜索体验专门设计）

### 服务端渲染管线（系统性收口）

「修一处破一处」长尾的工程化根治，纯 Go 无新组件，每步带语料回归：
- **语料回归框架**（#58）：.eml 输入 + golden + 不变量断言（无 script/CSP 恰一份/无多格塌陷行）；QA 导出的 3 封真实破版邮件脱敏入语料（发件人域名哈希零泄露）——每个后续渲染改动都有真实邮件防护网
- **窄桶 inset clamp**（#59）：margin/padding-left/right ≥32px clamp 到 16px，修 Slack 营销信 375 宽下 97px 横向富余（真实样本 golden 实证生效）
- **钝器收敛**（#60）：ensureFluidStyle 只作用顶层容器与表格（嵌套 flex/inline-block 不再被强加满宽压成竖排）、min/max-width 识别、calc() 100% 分支保护、包裹层通配收敛为四元素精准作用面
- **暗色最小版**（#64）：color-scheme 声明让原生控件跟随系统深浅，零配色赋值不反色（Gmail 克制路线，测试钉住 dark 块不含配色）
- **背景图声明级代理**（#67）：background-image 与 img 同政策（默认阻止、允许时走服务端代理），style 属性从一票否决改为按声明粒度处理；顺带修复老式邮件 font color/face/size 丢失
- **style 选择器内联**（#70）：go-premailer 在净化前跑（内联→净化→适配），class 布局邮件（Slack/Notion 类）从「净化即失明」恢复完整骨架；@font-face 剥除、@media 按请求视口 bucket 服务端判定应用/丢弃
- **条件请求与可观测**（#74）：详情 200 带强 ETag（payload sha256）+ X-Render-Cache: hit|miss 观测头；If-None-Match 按 RFC 9110 弱比较→纯头 304，缓存命中路径连 IMAP FETCH 都不做——v0.6.11 复验 DEF-3「公网二次打开无体感」的正解

### 其他
- CI 加固（urmailctl offsite flake 诊断、本地 DSN 变量名防呆）随下版
- 无数据库迁移（schema 158 不变）

## [0.6.11] - 2026-11-08

v0.6.10 生产缺陷修复批次（QA 验收 6 缺陷 + 用户实拍 2 缺陷全修）+ CI 基建改造。无数据库迁移（schema 158 不变）。

### 修复（Webmail 渲染管线——「很多邮件排版有问题」的系统性根修）
- **净化器子树删除失效（P0）**（#55）：消毒遍历丢弃递归返回值，只有正文顶层的危险元素被过滤——任意嵌套深度的 script/style/iframe/被阻止图片全部残留为破图残壳（用户截图中的孤立图标+大空洞即此类）。修复为递归删子树保留文本；10 封生产样本图片残壳 **93 → 0**
- **多列表格视口适配塌陷**（#55）：行内 ≥2 格定宽时旧适配把每格都强制 `width:100%`，表格布局算法把窄列挤成竖排文字（Slack 营销邮件实拍：右栏文字逐字竖排）。修复为行级按比例百分比化（420/180→70%/30%）、单格行 100%、本就放得下的小行与 colspan 行不动只加 max-width 上限、`colgroup` 同法处理；普查真塌陷行 **55 → 0**
- **CSS 类定宽列**（#55）：列宽写在 `<style>` 块（如 Slack 的 icon_width）时服务端无法测算，保持标记不强制改写，配合上一条删除失效样式后由 auto 文本列让位；脱敏 Slack 结构 fixture 移动/桌面双断言
- v0.6.7–0.6.9 的深色邮件/MSO 条件注释修复在新管线复验 0 回归

### 修复（Webmail 界面——QA 生产验收缺陷）
- **列表预览摘要为空**（#55）：生产邮件头叠加 DKIM 后达 3.5–11KB，超出 `BODY.PEEK[]<0.2048>` 预算导致正文片段零字节（此前仅本地短头测试邮件可复现填充）。改为单命令拆分取 `HEADER.FIELDS` + `TEXT<0.N>`：一轮往返、预算不变、不置 `\Seen`，真实生产邮件预览恢复填充
- **渲染缓存永不命中**（#55）：命中硬性要求请求携带 `uid_validity`，而列表→详情流不带，同一邮件连开两次 833ms→1320ms。新增除 uid_validity 外六维松匹配命中，payload 回传渲染时 uid_validity 供校验；精确键语义不变，TTL 5min 兜底
- **文件夹名显示为编码值**（#52，用户实拍）：列表标题显示「b64.SU5CT1g」而非「收件箱」——服务端 `b64.` 编码名被直接当显示名渲染。新增 `decodeFolderName`，列表标题/跨夹搜索徽章/移动菜单统一显示明文，API 传参契约不变
- **线程徽章与接口计数不一致**（#52）：徽章显示当前页成员数而非服务端全量 `thread_count`（6 vs 164），修正后徽章=全量 N 封
- **窄视口隐私横幅逐字竖排**（#52）：375px 下「远程图片已阻止」横幅被挤竖排不可读，阅读区容器宽度计算一并修复
- **线程内回复无引用**（#52）：堆叠卡片点回复正文为空，现按当前展开那封生成引用块
- **悬停不显示完整时间**（#52）：时间被快捷操作图标替换，现完整时间与操作并存且不撑行
- 顺带修复 ResizeObserver loop 控制台告警

### 变更（CI 基建）
- **CI 耗时优化**（#50）：paths 过滤（纯文档 PR 不再白跑 35 分钟）、Integration 按 `-p1` 串行包分片并行（实测全量 **30–37 分钟 → 9.5 分钟**）、显式 GOCACHE/node_modules 缓存
- **工具链下载源改造**（#56）：Go/Node 工具链改从 go.dev / nodejs.org 安装（带缓存与重试）——GitHub 资产 CDN 故障期间 setup-go/setup-node 全量 403/504 的根修

## [0.6.10] - 2026-11-08

会话视图重构 + 邮件隐私层 + 列表行重排（用户深度访谈拍板的三议题合成一个版本交付）。无数据库迁移（schema 158 不变）。

### 新增（隐私层：服务端渲染增强）
- **图片代理**（#40）：用户允许远程图片后，浏览器不再直连第三方——`img src` 重写为服务端代理 `/api/v1/mailbox/images/proxy`（HMAC 签名 + TTL + 绑定邮箱会话），剥离 Referer 与第三方 cookie 关联；SSRF 防护（私网/环回/链路本地/TEST-NET 拒绝、DNS 解析后钉死已校验地址、30x 逐跳复检）、类型白名单（拒 SVG）与大小上限；远程图片默认仍阻止（v0.6.4 安全基线不变）
- **外链确认页**（#42）：全部 `http(s)` 外链改走 `/api/v1/mailbox/links/confirm` 确认页——真实域名**逐字符等宽渲染**（防同形字钓鱼）、展示完整目标 URL 与来源邮件/发件人，点击才 302；`mailto:`/`tel:` 不经确认
- **UA/视口适配**（#43）：客户端请求带 `X-UA-Class`/`X-Viewport-Width`（前端统一附加，resize 防抖快照），服务端按宽度分桶（≤640 / 641–1024 / >1024）重写邮件内固定宽度（`width=600` → `max-width:100%`），营销邮件在窄栏不再横向裁切
- **CSP 注入上移服务端**（#44）：消毒后 HTML 统一包裹 CSP meta（`default-src 'none'; script-src 'none'` 等），前端检测到服务端 meta 即不自注入（自注入兜底保留作纵深，#48）；渲染管线串成 sanitize → viewport 适配 → CSP 包裹
- **渲染缓存**（#45）：GetMessage 结果进程内缓存，键含 7 维（mailbox/folder/uid/uid_validity/load_images/ua_class/viewport_bucket），`uid_validity` 变更即失效，TTL 5min、上限 256 条、不跨邮箱；缓存的是 CSP 包裹后的最终 HTML，命中不绕过注入；HTTP 响应保持 no-store
- **隐私前端配合**（#48）：净化器 img 策略收紧——仅放行代理前缀，根相对非代理（tracker 探针）、相对路径、协议相对全部删除（CI E2E 抓到的 tracker 回归已根修）；前端回退 CSP 仅在存在放行代理图时授予 `'self'`，否则维持 `'none'` 并显式 `script-src 'none'`

### 新增（会话/线程视图）
- **列表内联展开层级**（#41）：展开线程后子邮件行缩进 + 竖线连接线 + 层级背景档 + 「回复」语义标签，与普通邮件行清晰区分
- **阅读区堆叠卡片**（#47）：打开线程堆叠全部成员卡片（卡头=发件人/时间/摘要，卡体=正文），默认**仅最新一封展开**，点卡头切换；线程条整组操作（已读/归档/删除/成员计数）+ 上一封/下一封导航；回复/转发作用于当前展开那封
- **线程合并收紧 + 全量计数**（#38）：主题兜底合并增加约束（参与者重叠**或** ≤7 天时间窗口），同主题不同参与者不再误合；线程计数覆盖全量（不再只算已加载页），并以 `thread_scope` 标注计数口径（server/folder/bounded）

### 变更（列表行重排）
- **三档密度统一重排**（#39）：Gmail 式两行结构（第一行发件人+主题同行，第二行预览摘要），comfortable 52px 撕裂根修（去掉用 justify-center 塞两行 32px 文本的布局），三档 52/40/32px 同构 DOM，仅行高字号差异，不再有结构跳变
- **时间梯度**（#39）：今天 `HH:mm` / 昨天「昨天」/ 更早「M月D日」/ 跨年带年（对标 Spark），悬停显示完整时间且不撑行；徽章 title 英文硬编码补 i18n
- **预览摘要服务端提供**（#46）：`MessageSummary` 新增 `preview` 字段（正文纯文本前 1–2 行，去引用头、限长、空白折叠），列表显示真实正文摘要；前端修正 snippet 误填 subject。**实测延迟影响**（假 IMAP、20 封/页、30 轮、每命令 5ms RTT）：列表 17.4ms → 23.3ms（+5.9ms，批量预取摊薄；`TestPreviewListLatencyMeasurement` 留档）

### 文档更正
- v0.6.4 条目「远程图片偏好 AES-256-GCM 加密存储」描述不准确（实际为服务端明文存储偏好键，无加密实现），已更正为实际行为

## [0.6.9] - 2026-11-08

阅读区 iframe 高度自适应（QA 生产目检发现的长邮件裁断缺陷）。无数据库迁移（schema 158 不变）。

### 修复（Webmail）
- **正文 iframe 高度自适应**：`SanitizedHtmlFrame` 高度由固定 420px 改为测量 srcdoc 内容实际高度（clamp 420–10000px），load 后与图片 load/error 后重测 + ResizeObserver 防抖，切换邮件重置高度防残留——长邮件（如深色 MJML 营销邮件）正文不再被 420px 裁断（QA 生产目检：Infura 邮件「Hello Developer」段以下不可见）
- sandbox 改 `allow-same-origin` **单独使用**（绝不与 allow-scripts 同开）：父页面读 contentDocument 测高，净化器注入的 CSP 保持文档脚本惰性，XSS 防线不变；测量不可达时回退 420px
- E2E 主路径：24 段深色 MJML 长内容断言 iframe 高度 ≥ 内容 scrollHeight、尾部块完整可见（`contentHeight > 420` 防恒真）；高度单测 5 条（起点/增长/上限/切信重置/不可达回退）

## [0.6.8] - 2026-11-08

深色邮件简写颜色恢复（真实邮件验证的 #31 漏修点）+ 构建链防旧产物嵌入。无数据库迁移（schema 158 不变）。

### 修复（Webmail）
- **`background:` 简写颜色恢复**：MJML 模板常用 `background:#121212` 简写画深底（枚举名不在白名单仍被剥）——净化器删除前从 CSSOM 读出颜色成分恢复为 `background-color` 长写（`url()/var()` 值过滤照旧），真实 Infura 邮件颜色声明存活 16/18 → 18/18（经生产原始 .eml 验证）
- MSO 条件注释（含 `<style>` 残留）有意保留：删除会误吞注释围栏内可见内容（实测），sandbox+CSP 下惰性
- 深色邮件回归 fixture 3 条（简写恢复/MJML 共存+hostile 邻居/条件注释）

### 加固（构建链）
- **防旧前端静默嵌入**：v0.6.7 部署事故根修——直接 `go build` 会把残留旧 `internal/web/dist` 嵌入二进制（首个 v0.6.7 deb 的前端修复因此未生效）。新校验器三重防线（bundle 存在性/源码新鲜度/git stamp 祖先判定），`make build-go` 与 deb 打包双重接线，旧 dist + 新源码确定性构建失败并指引 `make frontend`；fixture 测试 6 项含事故形态复现

## [0.6.7] - 2026-11-08

生产实拍反馈修复（深色邮件不可读 + 阅读区布局）+ postinst 快照恢复链二次根修。无数据库迁移（schema 158 不变）。

### 修复（Webmail）
- **深色主题邮件白底白字**：HTML 邮件净化白名单补 `background-color`（含 table `bgcolor` 属性）——深色营销邮件（白字深底）净化后不再塌成不可见；值过滤继续拦截 `url()/expression()` 等资源载荷，XSS 防护不放松（净化器与 Web Worker 单点同步）
- **阅读区满宽布局**：正文容器去掉居中 `max-w-4xl` 纸面卡片，对齐 Gmail/Outlook 常规逻辑贴满窗格；纯文本保留 65ch 可读行宽；顶部动作条不变

### 修复（部署链路，v0.6.6 根修的遗漏点）
- **preinst/postinst 快照恢复链**：v0.6.6 的 `ensure_dir` 幂等化生效，但 preinst 给 migration 快照目录硬编码 `chmod 0700`，postinst `cp -a` 恢复时把该属性拷回 `/etc/urmail/observability`，权限仍被重置致 alertmanager 起不来（v0.6.6 生产实测复现）。现改为：快照用 `cp -a` 镜像线上目录自身权限、postinst 恢复后按记录的 `mode/user/group` 显式还原；新增端到端 round-trip 测试（0750 → 模拟解包破坏 → 恢复后保持 0750）

## [0.6.6] - 2026-11-07

Webmail P1 波1（右键/拖拽/文件夹管理）+ 部署链路根修。无数据库迁移（schema 158 不变）。

### 新增（Webmail P1 波1）
- **右键菜单**：列表行右键（或 Shift+F10/菜单键）打开：打开、回复、转发、归档、删除、已读/未读、移动到（子菜单）。动作全部复用既有处理函数；Esc/点击外部关闭并归还焦点
- **拖拽移动**：拖单行或一组已选行到左栏文件夹移动；落点夹高亮；与批量「移动到」同一 MOVE + COPYUID 撤销链路，失败保持原状
- **文件夹管理**：侧栏底部新建文件夹；自定义夹右键改名/删除；special-use 系统夹不提供删除/改名；删除前确认（当前后端契约仅允许删除空文件夹）

### 加固（安全审计 run-1 遗留项）
- 新邮箱密码拒绝控制字符（`passwordwork.ValidateNew`，与自助改密策略统一）
- MoveMessages 目标夹补 `ValidManagedFolder` 校验 + 同夹拒绝（对齐 transferMessages）
- `MemoryVault.Put` 标记 Deprecated；协议认证对未实现 SessionVault 的 vault fail-closed

### 修复（部署链路）
- **deb postinst 幂等化**：全部 `install -d` 收敛为「已存在目录不动权限」——根修 v0.6.4/v0.6.5 连续两版 observability 目录权限被重置致 alertmanager 起不来的扰动（同类 10+ 处一并收敛）
- E2E 修复：webmail-navigation 等 legacy 契约 spec 显式固定 `?v=legacy`（PR #16 默认翻转后的基线遗漏）

## [0.6.5] - 2026-11-07

生产会话体验修复（401 实拍反馈批次）。无数据库迁移（schema 158 不变）。

### 修复
- **「记住我」真正生效**：登录勾选后邮箱会话 TTL 从 30 分钟延长至 30 天（服务端 `mailbox_sessions` 按 remember 参数化；仍绑定 password_version，改密码即失效）；未勾选保持 30 分钟
- **会话过期统一拦截**：mailbox API 层收到 401/REAUTH → 清理本地会话 + 单飞跳转登录页（并发请求只跳一次，附件请求同样接入），不再出现满屏 401 与「没有邮件」假空态
- **死 token 预检**：`hasMailboxSession` 检查 expires_at，过期会话进入页面即被识别并清理，不再发出必败请求
- **列表失败态**：邮件列表加载失败显示「加载失败 + 重试」，与空邮箱「没有邮件」区分（中英双语）

## [0.6.4] - 2026-11-07

真实数据穿帮修复 + webmail-next 默认化 + 全量安全深审。无数据库迁移（schema 158 不变）。

### 修复（生产实拍穿帮三连）
- **MIME 字符集解码**：非 UTF-8 编码主题/发件人（如 gb2312）不再乱码——`mime.WordDecoder` 接入 `charset.NewReaderLabel`（golang.org/x/net/html/charset），覆盖 legacy 编码标签
- **日期零值**：无 Date 头/解析失败的邮件不再显示「1/1/1」——`MessageSummary.Date` 改 `*time.Time`（omitempty），nil 时客户端渲染 em dash；排序对 nil 取信封/内投递时间兜底
- **列表行 INBOX 标签**：单文件夹列表不再给每行盖 Folder 章（跨夹搜索结果仍保留来源夹标签）；`uid_validity` 盖章保留（move 守卫依赖）

### 变更
- **webmail-next 成为默认界面**：`/webmail` 直接进入新 Webmail；旧版保留三层逃生门：URL `?v=legacy`、偏好设置 `preferences.webmail_version=legacy`、本地存储 `storage=legacy`；`isWebmailNextEnabled` 服务端渲染恒为 next
- 设置抽屉新增「隐私与安全→远程图片」：默认阻止，可按账户允许全部远程加载（fail-closed，偏好键以明文存于服务端 settings）——旧版与新版均可配置
- 旧版专属 E2E（浏览器身份/跨标签草稿冲突等 4 处）显式固定 `?v=legacy`

### 安全（v0.6.4 发版门：cloudflare security-audit-skill 六阶段深审）
- 45 覆盖单元、3 波独立猎捕、9 候选全部经独立证伪代理验证：**0 confirmed 漏洞**（8 rejected 附反证、1 needs_validation 为生命周期设计问题非漏洞）
- 侦察两大头部假设被证伪：/admin 双挂载 21 个 handler 全部先鉴权；文件夹名 IMAP 注入被 mUTF-7 折叠消除
- hardening 备注（不阻塞发版，排 v0.6.5）：legacy Basic-auth CSRF 守卫改白名单式、密码策略统一拒绝控制字符、MoveMessages 目标夹校验统一、MemoryVault.Put 标记 Deprecated

### 其他
- CI 修复：go.mod tidy、3 处 golangci-lint 遗留（gofmt/unreachable/exported 注释）、public 仓库后 GitHub Actions 全量恢复

## [0.6.3] - 2026-11-07

Webmail 商业化打磨（阶段 1-3）。无数据库迁移（schema 158 不变）。

### 交互
- 快捷键全套（对标 Gmail 单键）：`j/k` 移动、`o`/Enter 打开、`x` 勾选、`e` 归档、`#` 废纸篓、`r/a/f` 回复转发、`c` 写信、`s` 星标、`Shift+i/u` 已读未读、`/` 搜索、`?` 帮助、`g` 然后 `i` 回收件箱；`⌘/Ctrl+Enter` 发送；输入框/写信/设置内不劫持字符键
- 归档/废纸篓语义：归档进 Archive（缺夹自动创建）、删除进 Trash；仅废纸篓内提供永久删除+二次确认；move 全程走 IMAP MOVE，不标记 `\Deleted`
- 精确撤销：COPYUID `destination_uids` 与请求 1:1 对齐才显示撤销按钮
- 批量操作栏：归档/废纸篓/已读/未读/星标/移动；复选框与打开信分离；计数如实显示「已选已加载的 N 封」
- 打开即已读（600ms 防抖，j/k 划过不打标）；回复/全部回复/转发带引用，Reply All 去重排除自己
- 无障碍：图标按钮可访问名（i18n）、写信停靠与设置抽屉 Esc 关闭并归还焦点、focus-visible 焦点环、正文可选中

### 视觉
- Vellum & Ink 视觉体系落地：密度三档行高精确 52/40/32px，次要文字对比度 ≥ 4.5:1，图标 stroke-width 1.75，行五态，阴影收敛至三处，阅读区纸面化，`prefers-reduced-motion` 生效
- 38 项视觉验收检查全过

### 性能（生产构建实测）
- 虚拟列表（@tanstack/react-virtual）：1000 封全部加载后 DOM 恒 29 行，行数与邮箱总量解耦
- 滚动 10 屏 59.8 FPS、单帧最大 16.8ms、0 掉帧
- 2MB HTML 邮件打开 687ms → 53ms（净化移入 Web Worker，Worker 不可用回退同步）
- 设置抽屉 1131ms → 90ms（7 个子页 React.lazy 按需挂载）
- 搜索回车后 100ms 内进入搜索态，结果绘制 277ms（防抖 + AbortController 竞态保护）

### 其他
- 文件夹语义：special-use（`\Inbox/\Drafts/\Sent/\Junk/\Trash/\Archive`）映射，移除假星标夹/假配额/假未读
- 中英双语全覆盖，i18n 键覆盖测试纳入门禁

## [0.6.2] - 2026-11-07

商业化完全移除。迁移 0156-0158，schema 升至 158。

### 移除
- 计费/支付/订阅/发票/优惠券/自助开通售卖链（0047）前后端代码删除，34 张商业化相关表 DROP
- 自助注册接口下线

### 变更
- AI 功能解耦保留：配额改管理员本地 settings 键（`mailbox_domain_limit`/`mailbox_limit`/`mailbox_quota_bytes`/`ai_default_call_limit`/`mailbox_daily_send_limit`），租户可覆盖平台默认，缺省 -1 不限、0 拒绝；未配置 AI 时失败关闭
- 发信限额、开通、租户激活等查询改读本地 settings

## [0.6.1] - 2026-11-06

- 异地备份（BE-04）：WebDAV / S3 / SFTP 三协议，表单校验、连通性探测、加密凭证掩码
- 平台管理台改进

## [0.6.0] - 2026-10

两阶段升级发布；此前历史见 git log 与 Releases。
