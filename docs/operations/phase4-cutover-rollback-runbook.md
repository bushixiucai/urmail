# SQLite → PostgreSQL 生产迁移 Runbook

> **状态：DRAFT，尚不可执行生产切换。** 当前 `urmailctl cutover reverse-migrate` 是数据合并原语，不是生产切换协调器。只有前向协调器、隔离全栈演练和独立复核完成后，才可开始生产迁移。
>
> **当前应用版本范围：** 本次生产版本可以继续使用现有 SQLite runtime；本草案不授权、也不要求本次生产切换数据库。PostgreSQL-only 是后续迁移门禁。启动迁移后，SQLite 将作为冻结源和受保护证据保留。

## 1. 发布门禁

以下门禁全部必需。缺少、过期或含义不明的证明都会阻断切换，不得为赶维护窗口绕过。

1. **源、目标身份**
   - 固定经复核的完整源码 SHA 和目标机。源码与磁盘预检通过后只在获准目标机上构建；记录源码 SHA、镜像 digest、runtime Compose project 和配置身份。
   - 新建独立空 PostgreSQL 数据卷，使用精确复核过的 schema 和 roles。不得复用或清理现有 staging 卷 `urmail-m8-cutover-pg` 及其 bind mount 数据。
   - 保留生产 SQLite 数据库及其 WAL/SHM 文件作为冻结源。不得用较早快照覆盖线上数据库。

2. **新鲜完整备份**
   - 要求一份同代、通过本地校验和异地校验的完整备份，覆盖冻结 SQLite snapshot、Maildir、Dovecot IMAP UID metadata、Postfix queue、配置、master key，以及必需的 TLS/DKIM material。
   - Postfix queue 工件及其他必需工件必须列在同一完整 manifest generation 中。较早的 app-only 备份、只有成功状态而没有匹配工件的记录，或定时任务“未到期、正常跳过”都不满足此门禁。
   - 切换前必须从这代备份完成解密和完整隔离恢复。不得查看普通用户邮件内容；验收只使用合成邮件和隔离测试邮箱。

3. **容量和隔离**
   - 在目标机实测 SQLite、Maildir、queue、目标 PG、恢复、备份和构建工作区占用。对同一文件系统的路径计算峰值，峰值时至少保留 3 GiB 空闲；同时满足实测预算和项目现行最低要求中更严格者。
   - 在独立、无 egress 的 Compose project 中演练，使用独立 network、volumes 和 ports。不得将生产数据路径以可写方式挂入演练环境；保留现有 staging PostgreSQL 卷。

4. **自动预检**
   - 生产协调器必须校验备份 generation 及全部工件哈希、目标 PG 空库/schema/roles、SQLite schema 和 WAL 冻结状态、Compose writer 身份、入站 listener 状态以及磁盘预算。
   - 仅由操作员传入布尔值不能证明服务已停止。探针缺失或不可读时必须 fail closed。
   - 禁止使用 `--skip-preflight` 或等价绕过参数。

## 2. SQLite → PostgreSQL 前向迁移顺序

以下描述目标行为，当前还不是可执行命令流程。生产协调器和隔离演练完成、复核前，不得按此直接切换。

1. 建立带 generation 的维护围栏。停止入站与 HTTP writer、Postfix、Dovecot、urmaild、signer、scheduler 以及其他可能写 SQLite、Maildir 或 queue 的进程。核验所有固定服务已停止，且 SQLite 和 PG 都没有业务 writer。
2. checkpoint SQLite WAL，冻结源数据库及关联文件，并记录其身份与校验值。迁移和验收期间保持源不变。
3. 将新 PostgreSQL target 初始化到复核过的 migration head。导入业务数据前校验 roles、最小权限、RLS policies、triggers、sequences、extensions 和 schema version。
4. 以事务方式迁移 SQLite rows，包括 composite-key tables 和 v8 auxiliary state。要求表覆盖、foreign-key 完整性、sequence 水位及零差异 readback。任何有数据但未映射的表或含糊值都必须中止并保留围栏。
5. 对账 Maildir 和 Dovecot UID metadata，保持 UIDVALIDITY；按已捕获的 Postfix queue 做去重和 handoff，不能丢信或重复投递；校验 TLS/DKIM material 和 managed DNS zone 状态。每项检查都必须关联到同一获准 generation。
6. 渲染 PostgreSQL-only runtime 配置，以只读 canary 模式启动复核过的 Compose stack。canary 期间保持入站 SMTP 暂缓，并实测 4xx 响应。验证 PostgreSQL/application readiness、IMAPS 认证、Webmail 只读访问、Grafana 管理员会话行为以及 Prometheus targets。
7. 全部 canary 检查通过后才放行生产 writers。记录 generation 和放行时间，然后开始稳定观察计时。

## 3. 故障处理

- 任一切换或验证步骤失败，保持维护围栏和所有生产 writers 停止；保全冻结 SQLite 源、新 PostgreSQL target、备份工件和去敏诊断证据。
- 在围栏内对复核过的目标和源向前修复。不得启动旧镜像、路由回旧栈，也不得把旧快照恢复覆盖到更新后的生产数据库。
- 若不能安全向前修复，保持停写并制定新的复核恢复方案。不得临场尝试可能覆盖较新生产状态的回滚。
- 不得在清理时删除 staging PG 卷或源数据。只有部署证据完成后，才可考虑清理逐项确认过的未使用构建工件。

## 4. 验收与移交

只有在已部署 SHA 和镜像 digest 上取得以下证据，生产部署才算完成：

- 使用隔离测试邮箱的合成 SMTP 投递和 IMAPS 读回成功；不查看普通邮件。
- Webmail 和 Dashboard 登录/MFA 回跳通过；非管理员明确收到无监控权限提示；只有有效管理员浏览器会话就绪后才能进入 Grafana。
- 未授权 Grafana API 和静态资源访问仍被拒绝；Grafana 与 Prometheus targets/alerts 健康。
- 定时器生成新的同代完整备份，异地上传和远端校验成功，恢复校验仍有效。
- 最后一次部署或修复重启后连续稳定运行**至少一小时**。期间每次重启或修复变更都重新开始计时。

记录精确测试命令、完整源码 SHA、镜像 digest、退出码和原始输出。移交时分开陈述本地候选冻结、独立复核、生产部署和生产验收。不得用本地测试或隔离演练代替生产验证。

## 5. 当前实现边界

`internal/reversemigrate.Run` 当前提供 fail-closed 数据合并原语。它不会创建目标数据库、冻结 live Compose services、切换 routes、放行 writers，也不校验同代完整备份/queue manifest。除非所有生产证据均被显式接收并校验，其 reconciliation 报告必须保持 `passed=false`。在真实前向协调器和隔离全栈演练完成前，本文件保持草案状态。

独立源码复核还列出两项 PostgreSQL 切换实现门禁，必须在实现前向协调器前关闭：

- SQLite v8 辅助表 schema 检查必须拒绝未建模的 hidden/generated columns；增加 `TestSQLiteV8AuxiliaryUnknownGeneratedColumnRejected`。
- PostgreSQL guard-trigger 探针不能因目标表为空或读取异常而跳过；读取异常必须中止，空表需使用独立 savepoint 中可回滚的最小记录验证拒绝路径；增加 `TestPG16ReverseMigrationEmptyTableStillProbesGuardTriggers`。

这些用例和目标 PostgreSQL 运行时验证通过前，reverse-migration primitive 不能作为生产 cutover 依据。
