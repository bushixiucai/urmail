# urMail 视图 DSL v1（`sdk/dsl`）

平台中立的 JSON 视图描述：应用用它声明界面，核心渲染器（Web / PWA，后续可接原生壳）负责渲染。
**文档里没有 HTML、JS、样式或任意表达式**；唯一的动态能力是受限表达式 `{"$expr": "…"}`。
设计依据见 `docs/urmailcn-app-extensibility-design.md` §5.6。

| 文件 | 说明 |
| --- | --- |
| `dsl.schema.json` | JSON Schema（2020-12），描述结构；引用检查与内容安全由校验器完成 |
| `types.ts` | 校验通过的文档形态的 TypeScript 类型、`NODE_TYPES` / `ACTION_TYPES` |
| `validate.ts` | `validateDocument(doc, options)`，与 Go 的 `dsl.ValidateDocument` 行为一致 |
| `expr.ts` | `validateExpr` / `evalExpr`，与 Go 的 `dsl.ValidateExpr` / `dsl.EvalExpr` 行为一致 |
| `index.ts` | 统一出口 |
| `fixtures/` | Go 与 TS 共用的一致性夹具（文档、表达式、校验上下文） |
| `conformance.test.ts` | TS 一致性测试（另含 Schema 校验） |

Go 实现位于 `internal/domain/dsl`（`ValidateDocument`、`EvalExpr`、`ValidateExpr`、`SupportsDSL`）。

## 文档形状

```json
{
  "dsl": 1,
  "title": "Deals",
  "slot": "home.widgets",
  "state": { "tab": "open" },
  "data": { "deals": { "kind": "collection", "collection": "deals", "sort": [{ "field": "amount", "dir": "desc" }], "limit": 20 } },
  "root": {
    "type": "list",
    "source": "deals",
    "item": { "title": { "$expr": "row.name" }, "meta": { "$expr": "format_number(row.amount, 0)" } }
  }
}
```

- `dsl`：主版本，当前为 `1`。文档主版本高于核心支持的版本 → `DSL_UNSUPPORTED_VERSION`。
- `slot`：可选的挂载插槽，必须在应用被允许的插槽内。
- `state`：视图本地状态的初值；`set_state` 与表达式 `state.<key>` 只能使用这里声明的键。
- `data`：命名数据源（≤16）。节点用 `source: "<name>"` 引用，表达式用 `data.<name>.items` / `.value` / `.count` 读取。
- `root`：根节点。

任何值位置都可以写 `{"$expr": "…"}`（Dyn）。

## 原语

| 类别 | 节点 `type` |
| --- | --- |
| 布局 | `stack` `grid` `tabs` `split` `card` `section` |
| 数据 | `list` `table` `detail` `stat` `chart`（`variant`: bar / line / pie） `board` `timeline` |
| 输入 | `form`（字段类型 text / textarea / number / select / multiselect / date / datetime / checkbox / member / contact / mail_ref / markdown） |
| 内容 | `text` `markdown` `badge` `link` `divider` `empty` `alert` `image` |
| 动作 | `button` `menu` |

未知的**可选**属性被忽略；未知的**节点类型**报 `DSL_UNKNOWN_NODE`，渲染器应降级（隐藏该节点，必要时显示占位），
而不是整页失败（`isDegradable(issues)` / Go `dsl.IsDegradable` 判断「只有可降级问题」）。

## 数据源

| `kind` | 说明 |
| --- | --- |
| `collection` | 应用集合；`filter`（eq / in / range / prefix / contains）、`sort`（≤2）、`aggregate`（`group_by` ≤2，`count/sum/min/max/avg`）**只允许已声明索引的字段** |
| `provider` | 调用应用已声明的 provider 契约：`contract` + `op` + `params` |
| `workspace` | 成员自己的工作台数据：`tasks` / `notes` / `calendar` / `contacts` / `directory` |
| `static` | 字面量 `items` 或 `value` |

数据源声明里不能引用 `data` 或 `row`（避免循环），只能使用 `state` / `input` / `user` / `ctx`。

## 动作

固定集合，没有「任意代码」动作：`navigate` · `open_dialog` · `submit_form` · `invoke`（目标仅限已声明的 `export` / `ui_action`）· `notify` · `set_state` · `open_composer`。

- `open_composer` 只预填草稿，**永不自动发送**；`send` / `auto_send` 等属性被拒绝。
- `submit_form` 与表单字段、集合字段做交叉校验；`then` 链最多 4 层，单个动作列表 ≤8 个动作。

## 表达式

只有函数调用与路径取值，**没有运算符、循环、赋值、递归或任意标识符调用**。手写递归下降解析，不使用正则，没有回溯风险。

```
expr    := literal | path | call
literal := number | string | true | false | null
path    := root { '.' name | '[' index ']' | '[' string ']' }      root ∈ state row input user data ctx（可写 $.state.x）
call    := fname '(' [ expr { ',' expr } ] ')'
```

- 字符串用 `'…'` 或 `"…"`，转义仅 `\\ \' \" \n \t`；数字无指数。
- 路径缺失得到 `null`（不报错）；`__proto__` / `constructor` / `prototype` / `__*` 键一律拒绝（`EXPR_FORBIDDEN_KEY`）。
- `row` 只能在条目模板内使用；`data.<x>` 与 `state.<x>` 必须指向已声明的数据源 / 状态键。

| 函数 | 说明 |
| --- | --- |
| `eq` `ne` | 标量与 null 的严格相等（类型不同即不等） |
| `lt` `lte` `gt` `gte` | 数字对数字、字符串对字符串（按码点）比较 |
| `and` `or` `not` `if` `coalesce` | 逻辑与取默认；`and`/`or`/`if`/`coalesce` 短路求值 |
| `concat` | 拼接（null 视为空串，数字用规范文本） |
| `upper` `lower` | 仅 ASCII 大小写转换 |
| `trim` `len` | 去首尾 ASCII 空白；字符串码点数 / 数组长度 / 对象键数（null 为 0） |
| `contains` `starts_with` | 子串 / 前缀判断（`contains` 也可判断数组是否含某标量） |
| `is_empty` | null、空串、空数组、空对象 |
| `add` `sub` `mul` `div` | 算术；除以 0 → `EXPR_DIV_ZERO` |
| `format_number(n, decimals?, group?)` | 小数位 0–6，默认千分位 |
| `format_date(v, layout?, tz?)` | `layout`: date / datetime / time / iso；`tz`: `UTC` / `Z` / `±HH:MM` |
| `now()` | 当前 UTC 时间，ISO 文本（如 `2026-12-11T08:00:00.000Z`），可传给 `format_date` |

硬上限：源文本 2048 字节、调用嵌套 8、AST 128 节点、参数 ≤8、路径 ≤8 段、求值 1000 步、字符串结果 4096 字节。
错误码：`EXPR_SYNTAX` `EXPR_TOO_LONG` `EXPR_TOO_DEEP` `EXPR_TOO_COMPLEX` `EXPR_UNKNOWN_FUNCTION` `EXPR_ARITY` `EXPR_UNKNOWN_ROOT` `EXPR_FORBIDDEN_KEY` `EXPR_TYPE` `EXPR_RANGE` `EXPR_DIV_ZERO` `EXPR_INVALID_DATE` `EXPR_RESULT_TOO_LARGE`。

## 内容安全

- `markdown` 必须声明 `"sanitized": true`；核心渲染前净化，且**永不自动加载远程图片**。
- `image.src` 只接受集合附件引用（`{kind:"attachment", collection, field, record}`）或已批准的内置资源（`{kind:"resource", id}`），**不是 URL**（`DSL_REMOTE_IMAGE`）。
- `link.url` / `navigate.to`：站内路由（`/…`）可直接使用；`https` / `http` / `mailto` 外链必须声明 `external: true`，渲染器一律走「离开站点」确认；`javascript:` / `data:` 等一律拒绝（`DSL_UNSAFE_URL`）。表达式生成的地址同样要求 `external: true`。
- 禁止属性：`html` `script` `style` `class` `onclick` `iframe` `srcdoc` 等（`DSL_FORBIDDEN_PROP`）；`__proto__` / `constructor` / `prototype` 键 → `DSL_FORBIDDEN_KEY`。

## 预算

| 项 | 默认 | 硬上限 |
| --- | --- | --- |
| 文档字节 | 256 KiB | 1 MiB |
| 节点数 | 500 | 2000 |
| 节点嵌套深度 | 16 | 32 |
| 表达式数 | 1000 | 4000 |
| 单个字符串 | 20000 | 100000 |

调用方可以调低，不能超过硬上限。解码前先做线性的大小与 JSON 括号深度（≤128）预扫描。

## 版本与降级

- 核心渲染器版本是 SemVer `1.0.0`（Go `contracts.CurrentDSL`）；应用在清单 `compatibility.dsl` 写范围（如 `">=1 <2"`），安装时用 `dsl.SupportsDSL(range)` 判定。
- 文档主版本（`dsl` 字段）与核心主版本不同 → `DSL_UNSUPPORTED_VERSION`，整份文档拒绝。
- 同一主版本内只增不改：新增可选属性被旧渲染器忽略；新增节点类型使旧渲染器降级该节点。

## 校验器用法

Go：

```go
issues := dsl.ValidateDocument(raw, dsl.ValidateOptions{
    KnownCollections: map[string]dsl.CollectionInfo{"deals": dsl.CollectionInfoFrom(collection)},
    Providers:        map[string]dsl.ProviderInfo{"cap:crm.lookup@1": {Ops: []string{"lookup"}}},
    AllowedSlots:     []string{"home.widgets"},
})
if len(issues) > 0 && !dsl.IsDegradable(issues) { /* 拒绝 */ }
```

TypeScript：

```ts
import { validateDocument, isDegradable } from "./index";
const issues = validateDocument(text, { knownCollections, providers, allowedSlots });
```

默认**严格**：引用（集合 / 字段 / provider / 插槽 / 资源 / 导出 / ui_action）都必须在选项里声明；只有显式设置 `SkipRefChecks`（TS `skipRefChecks`）才跳过。

## 一致性夹具

`fixtures/` 是 Go 与 TS 共用的唯一事实来源：

- `context.json`：校验选项（集合、provider、插槽、资源……）。
- `documents/*.json`：`valid-*`（每个原语 / 动作 / 数据源至少一份）与 `invalid-*`（含期望的问题码与路径）；对抗性夹具用 `gen` 生成（深层嵌套、巨量节点、超长字符串）或 `raw` 给原始文本（含 `__proto__`）。
- `expressions.json`：表达式求值用例（`value` / `error`，`phase: "validate"` 表示静态错误）。

新增行为时先加夹具，再让两侧实现通过。

```bash
go test ./internal/domain/dsl
cd web && npx vitest run --root ../sdk/dsl          # TS 一致性测试
cd sdk/dsl && ../../web/node_modules/.bin/tsc -p tsconfig.json   # 类型检查
```
