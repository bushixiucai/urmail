# PostgreSQL 单引擎发布与现役 SQLite 迁移计划

## 新版本的用户验收

- 使用隔离测试邮箱和合成邮件。Spark iOS 和 Spark Android 分别走 IMAP/SMTP，iPhone 系统“邮件”以 Exchange 账户走 EAS。三组真机分别验证首次和增量同步、已读状态回传、发送、回复及断线重连。分别记录客户端版本、协议、冻结 SHA 和结果。联系人与日历留待后续版本。
- Webmail 首次交付验收中文正文可读、历史邮件安全详情、明确的真实风险提示，以及大邮箱回退时只在列表说明一次。后续跨页归组使用约四万封合成邮件验证准确性和耗时。
- 本版用 Grafana 面板和 Prometheus 采集验证服务状态。面板权限、数据源和关键指标分别留证。值班通知外发留待后续版本。
- 开发提交、独立复核、合入 main、目标机 checkout 与构建、上线及生产验收分别报告。正式变更须提供当轮完整备份、预检及正式批准。同版生产稳定满一小时并通过关键实测后移交。

适用基线为 `9f275d53835dafa04f880997efa046cd18e3510c`。本版新装只支持 PostgreSQL。现役 schema 8 SQLite 保留到迁移、对账和恢复验收完成。验收对象包括邮件存储、传输队列、鉴权、服务配置和备份。本文是待执行的正式计划。已确认的 CLI 入口可用于隔离开发；生产切换、带生产规模数据的全量迁移与 RPO/RTO 尚待实测。

## 1. 交付顺序与放行依据

| 阶段 | 操作与产物 | 完成判据 |
|---|---|---|
| A 新装 | 从空目录、空 PostgreSQL 16 实例安装冻结发行版，生成生产配置和持久卷，建立迁移、普通应用、平台和邮件查询角色。 | 重启后保留数据。Linux 正常入口完成 schema 初始化、租户隔离、独立邮箱收发及备份恢复。新装界面、示例和升级检查都明确选择 PG。 |
| B 迁移器 | 建立源表、目标表、编码与约束的逐对象清单，补齐下表中的转换及状态恢复。 | 在真实全量 PG schema 上完成 schema 8 合成库回灌。所有有数据的源对象均有映射或经过批准的重建规则，未知对象终止。两次执行对同一目标产生相同业务结果。 |
| C 一致备份 | 为新 PG 落实第 4 节的纯软件在线同代备份、异地校验和恢复；迁移窗口另做源 SQLite 完整代。 | 可从同一代独立恢复 PG、Maildir 和 Postfix 队列，并验证凭据和协议；保存实测 RPO/RTO。 |
| D 同机隔离演练 | 在生产宿主的独立项目与命名空间从已签备份恢复副本，使用冻结镜像完成真实迁移、服务切换、重试与故障注入。 | 记录每阶段耗时、峰值磁盘/WAL/队列空间、实际 4xx、端到端读回、故障后的幂等结果。演练副本与生产无共享可写对象。 |
| E 生产窗口 | 使用 D 验收过的同一发行版、工具及已验证配置。按第 6 节建立正式围栏、迁移并分阶段放行。 | 最终签收绑定工具、镜像、源切点、PG 实例、结果摘要及独立验收。没有通过的阶段保留未完成状态。 |

## 2. 当前入口和能力边界

- 新 PG 目标的 schema 由 `urmailctl migrate up` 初始化，用 `urmailctl migrate version` 读取结果。见 `cmd/urmailctl/main.go` 的 `runMigrate`。发行配置显式指定 `URMAIL_DB_ENGINE=postgres`，清除 `URMAIL_SQLITE_PATH`，通过受保护的配置注入 `URMAIL_DATABASE_URL`、`URMAIL_DATABASE_URL_PLATFORM`、`URMAIL_DATABASE_URL_MIGRATE` 和 `URMAIL_DATABASE_URL_DOVECOT`。基础 `compose.yaml` 为四条 URL 分别绑定 `urmail_app`、`urmail_platform`、`urmail_migrate`、`urmail_dovecot`。新装应使用独立凭据并验证普通应用账户的 RLS，凭据不写入命令行或证据。PostgreSQL cluster superuser 只供首次初始化；原生安装器的本机 `postgres` 管理操作与这四条运行时连接保持相同角色约定。
- `urmailctl cutover reverse-migrate` 是现有的 SQLite → PG 写入命令，读取 `--sqlite` 指定的源文件及 `--target-pg-env` 指定的环境变量名。它可选处理 Maildir、队列清单、TLS 和 DNS。数据库单独提交，后续文件步骤失败时 PG 已可能写入。需要能断点续查的发布记录。数据库事务要求以 `urmail_migrate` 登录，并在本事务内 `SET LOCAL ROLE urmail_platform`，以完整读取和回放 FORCE RLS 表；提交/回滚后角色作用域自动消失。若连接用户不匹配或不能切换角色，立即拒绝。数据库提交前会逐行读回映射列并核对总数；有数据的缺表、缺列或无映射情况阻止签收。数据库的 `ZeroDiff` 不覆盖邮件、队列、历史账本转换或整个生产部署，仍须做独立全量复核。实现见 `cmd/urmailctl/reverse_migrate.go` 和 `internal/reversemigrate/`。
- `urmailctl cutover break-glass` 生成 SQLite 行数据的 JSON 导出。`urmailctl sqlite import` 服务于相反的 PG → SQLite 方向。`urmailctl cutover canary` 和 `release` 记录切换状态；真实 SMTP 暂缓、实际业务写入和围栏释放须由服务及独立探针证明。
- 已验收的 `upgrade.sh dashboard` 固定上一轮应用与镜像，只完成 Dashboard 切换。全栈版本入口的签名门禁仍须通过，开发演练标记不进入生产。目标机 Git 源码目录与容器的 Compose 工作目录分别盘点，按每个容器的项目、镜像 ID、启动时间、实际覆盖文件、挂载设备号/inode 核实。

### Existing Compose PostgreSQL installations

New installations use four independent LOGIN roles. Existing Compose PostgreSQL volumes were initialized with a shared superuser login and do not rerun the image's init scripts. Such a volume requires the one-time role transition in `compose/README.md` before starting the new application configuration. This transition updates role credentials only; it is not a schema/data migration and does not prove that an existing volume is backed up or restorable. Keep the old superuser available for PG health checks until the new roles and application readiness are verified.
- 本版开发改动已要求 apply 同时提供源和目标，并禁止凭缺失基线删除目标独有行。仅作文件预览的 dry-run 可继续不接数据库。有数据的复合主键表会阻止 apply，dry-run 列出待处理项并将数据库对账标为未通过。空方案同样不能签收。正式全库迁移仍须完成第 3 节后再发布。

以下是隔离副本的 CLI 预检模板。变量指向演练的冻结副本和经过独立验证的围栏证据；四个布尔标记只表述已成立的事实。目标 PG 连接串仅存在于指定环境变量。预检输出若含待处理项即停止，当前版本不可凭返回码直接转 apply。

```sh
urmailctl cutover reverse-migrate --dry-run \
  --sqlite "$FROZEN_SQLITE" --target-pg-env URMAIL_REVERSE_TARGET_PG_URL \
  --hold-file "$HOLD_FILE" --expected-generation "$HOLD_GENERATION" \
  --listeners-stopped --writers-stopped --sqlite-wal-clean --pg-writers-zero
```

已有可信的切换前 PK 基线时可附 `--baseline-pks-json "$BASELINE_PKS"`。禁止从现存旧 PG 反向生成“可信基线”再允许删除。正式迁移优先在新建、来源可证明的 PG 集群或专用空数据库执行；记录初始化产生的固定种子行及处理规则。历史 PG 单独保留，只读盘点其时间线、来源和差异。业务数据的合并决策须逐项记录。

## 3. 对象级移植与对账

| 对象 | 已知缺口与实现要求 | 验收数据 |
|---|---|---|
| 表、主键、约束 | 现有代码围绕单列 PK。补齐复合键的有序列、类型和 NULL 规则，按完整行身份读、比对、写和删除。盘点无 PK 表、外键环、延迟约束、索引、生成列、触发器、序列、RLS、角色和 grants。明确每个不迁移对象的生成源。 | 空库、含数据及共享部分键值的样本，例如 `mailbox_contact_group_members` 的四列 PK。验证目标重跑不覆盖其他成员、不重复，序列下一值正确，触发器及租户隔离生效。 |
| 类型与全部业务表 | 以冻结 SQLite catalog、目标 PG catalog 和 `migrations_sqlite/type-map.tsv` 做三方清单，识别新字段、派生索引和缺失目标。规范 UTC 微秒、无穷时间、布尔、JSON/数组顺序、二进制、空字符串与 NULL。 | 每表与每租户的总行数、完整主键差集、全部映射列的排序分段摘要、悬挂外键、唯一约束和一致性检查。对外只记数量和不可逆摘要。 |
| 发信账本、草稿与下游任务 | `migrations_sqlite/0008_webmail_send_ledger.sql` 中的 `mailbox_send_ledger`、`mailbox_draft_journal` 没有直接映射；PG 有 `mailbox_send_receipts`。定义显式转换，保留 request key、tenant/mailbox、Message-ID、draft UIDVALIDITY/UID、封装密钥版本、提交状态、租约、发件副本修复及查询能力。定时发信、邮件归档、投递回执、备份账本和异地状态分别核对。 | 对相同请求在提交前、SMTP 已接受、结果不确定、待补存四处中断并重试。已投递请求不再提交，未确认的保持待核对；无重复投递、虚假成功、既有回执消失或跨租户混淆。 |
| 邮件、IMAP 与队列 | 枚举真实生效 mail_location、namespace、Postfix queue_directory 和所有队列状态，保全 Maildir 正文、flags、UIDVALIDITY/UID、keywords、subscriptions、Sieve、所有者和硬链接。`MergeQueue` 输出交接清单，另需持久队列恢复/重投和重复抑制。 | 比对队列信封及收件人状态，受保护地计算整包与离线分组摘要。用隔离测试信逐个比对收发、草稿、Sent、IMAPS UID 和重复重试。普通租户邮件内容不进入探针或日志。 |
| 登录、密钥与生效配置 | 盘点应用会话、租户/RLS、TOTP、加密字段密钥、DKIM、TLS、主密钥、各角色凭据、Postfix 用户/别名/发件授权和 Dovecot passdb/userdb。SQLite auth 副本和静态地图须明确退役，或证明为带代次的可重建 PG 派生物。 | 隔离账号轮换密码/撤权后 IMAPS、SMTP、Webmail 均按预期；管理及租户越界拒绝；核对生效映射、归档、证书、代理、签名服务、监控及恢复后任务调度。 |

目标行只在来源清楚且经本代完整主键和内容对账时允许删除。既有同键不同值、仅目标存在的业务行、未知表、未决发送或无从还原的密钥都需给出处理记录。验收保留数据规范化规则、源目标摘要、差异数量与处置，不能以“事务已提交”签数据一致。

## 4. PG、Maildir、队列的同代在线备份与恢复

本版采用纯软件方案。日常备份期间，SMTP 继续接收，IMAP、Webmail、提交端及队列投递继续工作，禁止为生成备份进入维护、暂停写者或返回 4xx。第 6 节的 4xx 只用于一次性 SQLite → PG 生产维护。2026-12-02 盘点时，宿主 `/srv/urmail` 与 Docker 位于裸 ext4 分区，约 22 GiB 可用。存储快照或更换卷格式均非前置。获准清理磁盘时先按实际挂载列出可回收对象及大小，复核引用后优先清理可重建缓存、已确认废弃的构建物和已过保留期的临时文件。活队列、数据库、未归档 WAL、待上传日志与最近可恢复代保留。容量预算覆盖 PG 基备、WAL 滞留、邮件变化量、上传积压和独立恢复副本，清理后实测仍不足就扩容或移出恢复副本。

### 4.1 建立可重放的数据源

1. **PG。** 建立带清单校验的在线物理基备，并从基备前开始持续归档 WAL、timeline history 和 tablespace 布局。保存集群 system identifier；记录基备起止 LSN、WAL 连续覆盖、异地对象版本和验证状态。提前完成基备供多个日代重用，恢复时只选择结束于目标切点之前、并有完整 WAL 链的基备。单独 `pg_dump` 可用于逻辑核对。
2. **Maildir 与 IMAP。** 在所有实际写者上实现持久操作日志，先登记操作及内容引用，再允许返回成功。覆盖 LMTP 投递、IMAP APPEND/COPY/MOVE/EXPUNGE、flags/keywords、UIDVALIDITY/UID、文件夹变更、subscriptions、Sieve 和归档。新内容先落耐久 spool，内容对象按摘要不可变保存，记录邮箱作用域、稳定对象标识、完整前后版本及删除标记。修改和删除在日志持久化前须保留可回放的旧版本。客户端可见 UID 等业务状态须能恢复，缓存/索引仅在实测可重建时排除。应从实际 Dovecot/LMTP/归档写入点接入；只监视文件名、周期扫描或依赖可能溢出的 inotify 无法覆盖已经消失的版本。
3. **Postfix 队列。** 在入队、队列状态转换和投递端建立同样可追溯的记录。以生成的操作 ID 绑定信封、内容摘要、全部收件人、每个收件人的投递尝试及结果、DSN 和 transport；Queue ID、Message-ID 或 MIME 哈希单独使用均不足以区分合法重复邮件。向上游返回最终 250 前，信封、消息内容引用和接收决定均须可从本地耐久记录恢复。向下游发送前持久记录尝试，响应后记录每个收件人的接受、延期、永久失败或未决。milter、日志抓取或事后扫描单一来源均不能证明投递结果，须验证所有实际入口及重启后的同一语义。
4. **日常运行与首次建档。** 文件和邮件守护进程不能与 PG 跨资源原子提交。用持久操作 ID 串联意图、文件变更/队列结果和 PG 提交，未完成的操作有明确的幂等恢复规则。每个生产者记录单调序号、epoch 与前序摘要，PG 登记业务决定及所依赖的文件/队列操作号。各出口有界、可重试并可核查缺号。首次建档先启用日志并保留变更版本，再后台复制现存对象、追平扫描期变化并比对完整主键/对象集合。可在首次迁移的既有冻结窗口建立初始锚点；以后每日无需重新冻结。计入同步持久化的额外延迟，实测分位数、吞吐和峰值滞留空间。

### 4.2 每日生成同代恢复水位

在 PG 建立命名恢复点，记录其 timeline/LSN，保留截至该点的事务决定及其中引用的各生产者 epoch/连续序号。按该提交前缀生成文件与队列逻辑视图，切点之后的新操作继续处理。跨切点的在途操作保留已持久的意图及最后可证明的状态；文件已改但 PG 决定尚未提交的操作按对应版本重建或列为未决。先形成候选代，等待必需业务记录、内容对象及 WAL 连续到齐。本地完成和异地可恢复分别计时。

异步压缩加密并上传正式 S3 目的地，绑定基备、WAL、文件基线、各日志区段、所有内容引用、队列清单、配置/密钥恢复材料与前代依赖。独立核对连续序号、timeline、摘要、数量与 S3 对象版本后最后签发本代 manifest。缺日志、引用未上传、WAL 缺段、密钥错误、生产者绕开记录时不生成成功代，保留上一有效水位并告警。复制滞后与业务健康分开显示。清理以所有保留代及未决投递的最早依赖为下界，先完成离机验证再回收。为磁盘逼近耗尽设告警、限速后台任务及扩容路径；完全耗尽属于运行故障，不能以丢弃已确认操作维持成功指标。

### 4.3 恢复、故障注入与签收

| 中断点 | 隔离恢复应得到的结果 |
|---|---|
| 意图落盘后、文件写入或 PG 决定前 | 按操作 ID 和前后版本区分未提交、已应用和未决，重复回放不会额外投递、重建已删除对象或生成新 UID。 |
| 已向发送方确认、内容尚未上传；复制进程中断或主机损失 | 服务存续时可从本地 spool 续传；主机损失时只承认最后一个异地完整水位，量出水位后的 RPO。日代单独完成无法证明零损失。 |
| 下游在 DATA 后断线，或接收方已返回 250 而本地结果未持久化 | 标记该尝试/收件人为不确定并隔离，其他已确认的收件人不重发。优先按同一幂等键对治理域内接收方作查询或重放；外部 SMTP 无可靠查询时用队列、回执及接收方证据人工裁定，记录接受漏投或重复投递风险的决定。禁止把含有未决收件人的整封信自动重投或标为全部成功。 |
| 文件重命名/删除、PG 故障转移、宿主或采集进程重启、WAL/S3 段损坏、签收前进程退出 | 从上次持久 epoch 和序号续传，检出重复与缺口；跨 PG timeline 校验祖先链；半代始终不能成为恢复目标。相同代重复恢复得到相同对账结果。 |

恢复在独立实例和网络中进行。按签收 manifest 恢复 PG 基备并回放 WAL 到目标 LSN，再按各生产者水位重建 Maildir、队列及每收件人状态，校验对象数量、权限、摘要、PG 分组摘要与密钥可用性。实际投递一律指向隔离 SMTP 接收器。持续读写样本应覆盖备份前、中、后及并发跨界事务，核对每个获确认操作，再完成 IMAPS、Webmail 与 SMTP 协议验收。记录最近可恢复水位、最后已确认业务点、故障至完成验收及积压清空的时间，分别报告 RPO/RTO。

**实现边界。** 当前 `urmailctl backup --include-mail --maintenance` 的原生备份和异地链可为迁移窗口提供证据，原生命令会拒绝已有 restore/upgrade hold。上述在线日志写入点、PG 恢复水位关联、队列不确定态恢复、日代发布与全路径恢复演练尚待开发及独立验收。未接入的实际 writer 或不可重放的存储对象须列为阻断项。

## 5. 同机隔离演练与新装验收

- 创建独立 Compose 项目、PG 集群、卷、凭据、Unix socket、回环端口、内部 DNS 和测试邮件接收器。核对底层挂载身份，排除生产读写挂载、宿主 Docker socket、运行定时器、真实外部投递和现役 DNS。使用授权备份的只读副本作为输入。正式环境中的旁系 PG 与演练目标相互独立。
- 首先在空安装中验证 PG16 和迁移链版本、普通角色 `NOBYPASSRLS`、租户切换事务结束不串租户、Dovecot 查询权限和使用只读凭据。以最小权限角色跑日常流量，另用迁移角色创建 schema，重启后重复登录、IMAPS、SMTP、Webmail、EAS、Dashboard 及备份恢复验收。用例明确 EAS 的客户端认证、命令范围及设备覆盖。
- 用同一发行版完成从冻结生产备份的整轮模拟；记录开始停写、最后获确认的数据、冻结、迁移、对账、服务可读、写入重开、第一封外部模拟重试投递成功、积压清空各时间点。数据库提交后文件阶段失败、服务重启、队列重投与旧写者试图重启均须演练。以同一个切换号定位上次阶段和摘要，相同工件复跑；已提交的业务只做核对和明确的修复。
- 用定时合成事务及同一封已获最终 SMTP 250 的隔离信测 RPO。分别记录故障前最后确认的提交及最后可恢复提交的 UTC、序号/LSN 和两者差，验证切换承诺覆盖的已确认数据无丢失。用首次模拟故障至独立用户完成登录、发信和读回的实测间隔作为 RTO，另报队列清空时间、备份年龄、恢复字节数和网络带宽。恢复验收与切换停机耗时分开记录。将测量值与已批准目标比较；目前没有可发布的 RPO/RTO 数值。

## 6. 生产维护窗口与移交

1. 只在 A–D 的发行版、备份和演练均已签收后安排窗口。冻结应用/工具 SHA 与镜像、Compose 生效清单、域名与路由、数据盘实际布局及容量。取得新鲜源 SQLite 完整代和已验证异地恢复材料；标注来源及代次。应用/邮件停写协调期间保留 SMTP 暂缓入口，使真实隔离外部发送者在 RCPT/DATA 最迟接受前获得可重试 4xx。必须拒绝早发 250、后台继续投递、人工重复提交。
2. 阻止 Webmail/管理/API/IMAP/提交端的写操作，暂停实际队列交付、自动任务、host systemd 与容器写者。先记录每项原状态和重启策略，再用监督器及服务端观测核对无人持有源可写文件、没有 PG 业务写者、WAL 已稳定，无第二实例自动重启。获准的 canary 测试只写隔离副本。以独立探针确认状态后才向工具传入围栏标记。
3. 取最终同代源快照、保留不可变副本，按演练锁定的表级映射将数据写入隔离的新 PG 目标；核对完整业务数据、Maildir/队列、租户、密钥、协议配置及签名清单，异常保留围栏和日志。切换目标统一选 PG 并启动正确的应用及邮件组件。验证真实生效配置、数据目录和实例身份；确认 SQLite 已无生产写入口，Postfix/Dovecot 只查询本代授权数据。
4. 在写入口尚受控时完成只读新栈验证。先放行唯一 PG 写者，明确记录首次生产写入标记；随后分批恢复必要的提交/队列/自动任务，再解除外部 4xx，观察远端自动重投。对同一事务键与队列收件人查重；进入不确定状态的消息由账本和队列共同裁定，禁止盲发。若任一阶段失败，保持单写并按本代状态向前修复。旧 PG 或历史 SQLite 不直接恢复写服务。
5. 发布后完成独立账号收发、浏览器 Webmail、IMAP 状态、EAS、Grafana、计量/归档及跨租户隔离检查；完成新 PG 第一轮跨存储同代备份与隔离恢复，公布观察期、积压及 RPO/RTO。报告附实际执行命令与退出码、去敏原始观测、签名及摘要、未通过项，责任人签收后才结束本版迁移。
