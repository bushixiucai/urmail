# 可写来源参考提供方（source.calendar.sync@1 / source.contacts.sync@1）

`main.go` 是 urMail 2.7.0 可写来源契约的**最小参考实现**：把 `plugingo.MemorySourceSync`
（SDK 自带的内存参考提供方）挂到 `on_source_sync` 导出上。它的用途有三个：

1. 对照着看提供方要实现哪五个操作（`describe` / `changes` / `fetch` / `upsert` / `delete`）以及协议语义；
2. 用 `urmailctl provider conformance` 校验自己的实现；
3. 作为核心集成测试里的 WASM 夹具。

> 它把数据放在 WASM 实例的内存里：实例被回收（崩溃、超时、更新）数据就会丢失。**只用于演示与测试。**
> 真实提供方应把 `MemorySourceSync` 换成自己的后端，协议语义保持不变。

## 构建与校验

```bash
cd sdk/examples/source-sync-example
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
# 按 manifest.json 与 plugin.wasm 打成 .urplug 后（urmailctl plugin pack），本地校验契约一致性：
urmailctl provider conformance --package example-source-sync.urplug --contract source.calendar.sync@1 --provider-id agenda_sync
urmailctl provider conformance --package example-source-sync.urplug --contract source.contacts.sync@1 --provider-id people_sync --strict
# 不带任何包、只验证 SDK 自带参考实现本身：
urmailctl provider conformance --builtin
```

校验项分两级：`must` 失败 = 核心不会接受该提供方；`should` 失败 = 建议修复（`--strict` 下也算失败）。
报告不含条目内容、键或地址。

## 协议要点（完整规范见 `docs/urmailcn-m5-writable-sources-sync-design.md` §11）

| 主题 | 规则 |
| --- | --- |
| 限制 | 响应 ≤ 8 MiB；单条 ≤ 256 KiB；键 ≤ 2048 字节且不含控制字符；etag ≤ 256；cursor ≤ 2 KiB；每响应 ≤ 200 项；fetch ≤ 50 键。**任一违反，核心整批拒收，不部分应用。** |
| 幂等 | `upsert` / `delete` 对 `request_id` 幂等：同一 `request_id` 重放必须返回第一次的结果，不得再次创建 / 再次通知。 |
| 增量 | 游标无法识别时返回 `cursor_reset=true`（不要猜）。`mode=full` 的**最后一页**才设 `full_complete=true`；核心只在完整列表上推导删除，`false` 时一律不删。 |
| 条件写 | `if_match` 不符 → `PRECONDITION_FAILED`；`if_none_match` 且已存在 → `PRECONDITION_FAILED`。 |
| 错误码 | 只用稳定码：`SOURCE_FORBIDDEN` `WRITE_FORBIDDEN` `AUTH_EXPIRED` `PRECONDITION_FAILED` `RATE_LIMITED` `TOO_LARGE` `REJECTED` `UNSUPPORTED` `TEMPORARY`。`AUTH_EXPIRED` 会让链路进入「需处理」（提示用户重新授权），不会吊销。错误文本不会进入响应。 |
| 通知 | 邮箱来自核心填入的 `mailbox_id`，**不要信任 payload 里的邮箱**。没有 `scheduling` 字段（核心未确认）的写入不得向任何人发邀请 / 更新 / 取消；`schedule_results` 只能回传小写地址，核心哈希后立即丢弃明文。 |
| 权限 | 清单必须同时在 `scopes` 与 `delegated_scopes` 声明 `source.<kind>:read` 与 `source.<kind>:write`，且 `compatibility.urmail_version` 下限不低于 `2.7.0`；写 scope 需管理员批准。 |
