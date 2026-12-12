// Package davfixture 是 M5「可写来源与双向同步」的模拟远端服务器夹具（设计文档附录 C.1·TF）。
//
// 它提供三件东西，全部线程安全、可用种子确定性复现：
//
//   - Server：基于 httptest 的内存 CalDAV / CardDAV 服务器（https，自签证书），覆盖
//     OPTIONS / PROPFIND / REPORT（calendar-query、calendar-multiget、addressbook-query、
//     addressbook-multiget、sync-collection）/ GET / PUT（If-Match、If-None-Match）/ DELETE，
//     三档游标（sync-token / ctag / none）、强 / 弱 / 变化 ETag、服务器规范化改写、只读集合 / 条目、
//     RFC 6638 调度四模式（auto / none / liar / silent）以及可注入的各类故障。
//   - IMIPSink：实现 webmail.Submitter 的 iMIP 汇点，记录 urMail 自己发出的邀请，
//     并配合 ConsistencyCheck 断言「同一变更每位收件人 iTIP + iMIP 总数 ∈ {0,1}」。
//   - ProviderFixture：实现 synctypes.SpokeAdapter 的进程内「假 provider」，与 Server 共用
//     同一套存储 / 调度 / 故障引擎。
//
// 确定性：夹具不读取墙钟。时间来自逻辑时钟（每次变更前进 1 秒，可 AdvanceClock），ETag 与
// 自动生成的资源名来自 WithSeed 的伪随机序列，概率型故障同样由该种子驱动。同一种子 + 同一
// 请求序列 ⇒ 同一结果。
//
// 隐私：夹具只用于测试，但记录请求时仍只保存体摘要与长度（WithRecordBodies 才保存正文），
// 且从不记录 Authorization 的口令部分。
package davfixture
