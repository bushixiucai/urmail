/**
 * 视图 DSL v1（`dsl: 1`）的 TypeScript 类型。
 *
 * 这些类型描述「校验通过」的文档形态；权威规范是 dsl.schema.json 加上 fixtures 夹具。
 * 未知可选属性必须被渲染器忽略；遇到未知节点类型必须降级渲染（见 README）。
 */

/** DSL 文档主版本（文档字段 `dsl`）。 */
export const CURRENT_DSL = 1;
/** 核心渲染器的 SemVer，与 Go 的 contracts.CurrentDSL 一致，用于 `compatibility.dsl` 协商。 */
export const DSL_VERSION = "1.0.0";

/** 受限表达式包装：`{"$expr": "concat(row.name, ' - ', row.stage)"}`。 */
export interface Expr {
    $expr: string;
}

/** 字面量或表达式。 */
export type Dyn<T extends string | number | boolean | null = string> = T | Expr;
export type DynScalar = Dyn<string | number | boolean | null>;

export type JsonValue =
    | null
    | boolean
    | number
    | string
    | JsonValue[]
    | { [key: string]: JsonValue };

export type Tone = "neutral" | "info" | "success" | "warning" | "danger";
export type Gap = "none" | "sm" | "md" | "lg";
export type Align = "start" | "center" | "end" | "stretch";
export type ValueFormat =
    "text" | "number" | "date" | "datetime" | "badge" | "boolean";

// ---- 数据源 ----

export type FilterOp = "eq" | "in" | "range" | "prefix" | "contains";

export interface CollectionFilter {
    field: string;
    op: FilterOp;
    value?: DynScalar;
    values?: DynScalar[];
    gt?: DynScalar;
    gte?: DynScalar;
    lt?: DynScalar;
    lte?: DynScalar;
}

export interface CollectionAggregate {
    group_by?: string[];
    aggregates: {
        fn: "count" | "sum" | "min" | "max" | "avg";
        field?: string;
        as?: string;
    }[];
}

/** 集合数据源：过滤、排序与聚合只允许已声明索引的字段。结果：`data.<name>.items`（聚合时为分组行）。 */
export interface CollectionSource {
    kind: "collection";
    collection: string;
    filter?: CollectionFilter[];
    sort?: { field: string; dir?: "asc" | "desc" }[];
    limit?: number;
    aggregate?: CollectionAggregate;
}

/** Provider 数据源：调用应用已声明的可调用契约。结果：`data.<name>.items` / `.value`。 */
export interface ProviderSource {
    kind: "provider";
    contract: string;
    op: string;
    params?: Record<string, DynScalar>;
    limit?: number;
}

export type WorkspaceResource =
    "tasks" | "notes" | "calendar" | "contacts" | "directory";

/** 工作台数据源（任务 / 笔记 / 日历 / 联系人 / 目录），以成员委托身份读取。 */
export interface WorkspaceSource {
    kind: "workspace";
    resource: WorkspaceResource;
    query?: Record<string, DynScalar>;
    limit?: number;
}

export interface StaticSource {
    kind: "static";
    items?: Record<string, JsonValue>[];
    value?: JsonValue;
}

export type DataSource =
    CollectionSource | ProviderSource | WorkspaceSource | StaticSource;

// ---- 动作 ----

export type Action =
    | { type: "navigate"; to: Dyn }
    | {
          type: "open_dialog";
          title?: Dyn;
          size?: "sm" | "md" | "lg";
          content: DslNode;
      }
    | SubmitFormAction
    | InvokeAction
    | { type: "notify"; message: Dyn; tone?: Tone }
    | { type: "set_state"; key: string; value: DynScalar }
    | {
          type: "open_composer";
          to?: Dyn;
          cc?: Dyn;
          bcc?: Dyn;
          subject?: Dyn;
          body?: Dyn;
      };

export interface SubmitFormAction {
    type: "submit_form";
    form?: string;
    values?: Record<string, DynScalar>;
    target:
        | {
              kind: "collection";
              collection: string;
              mode: "create" | "update" | "delete";
              id?: Dyn;
          }
        | { kind: "provider"; contract: string; op: string };
    then?: Action[];
}

export interface InvokeAction {
    type: "invoke";
    target: "export" | "ui_action";
    name: string;
    params?: Record<string, DynScalar>;
    then?: Action[];
}

// ---- 节点 ----

interface NodeBase {
    id?: string;
    visible?: Dyn<boolean>;
}

export interface BadgeSpec {
    text: Dyn;
    tone?: Tone;
}

export interface StackNode extends NodeBase {
    type: "stack";
    direction?: "vertical" | "horizontal";
    gap?: Gap;
    align?: Align;
    children: DslNode[];
}
export interface GridNode extends NodeBase {
    type: "grid";
    columns?: number;
    gap?: Gap;
    children: DslNode[];
}
export interface TabsNode extends NodeBase {
    type: "tabs";
    state_key?: string;
    items: { id: string; label: Dyn; content: DslNode }[];
}
export interface SplitNode extends NodeBase {
    type: "split";
    ratio?: "1:1" | "1:2" | "2:1" | "1:3" | "3:1";
    start: DslNode;
    end: DslNode;
}
export interface CardNode extends NodeBase {
    type: "card";
    title?: Dyn;
    subtitle?: Dyn;
    children: DslNode[];
    actions?: (ButtonNode | MenuNode)[];
}
export interface SectionNode extends NodeBase {
    type: "section";
    title: Dyn;
    collapsible?: boolean;
    children: DslNode[];
}
export interface ListNode extends NodeBase {
    type: "list";
    source: string;
    page_size?: number;
    item: {
        title: Dyn;
        subtitle?: Dyn;
        meta?: DynScalar;
        badge?: BadgeSpec;
        on_click?: Action[];
    };
    empty?: DslNode;
}
export interface TableNode extends NodeBase {
    type: "table";
    source: string;
    page_size?: number;
    columns: {
        label: Dyn;
        value: DynScalar;
        format?: ValueFormat;
        align?: "start" | "center" | "end";
    }[];
    on_row_click?: Action[];
    empty?: DslNode;
}
export interface DetailNode extends NodeBase {
    type: "detail";
    source: string;
    title?: Dyn;
    fields: { label: Dyn; value: DynScalar; format?: ValueFormat }[];
    actions?: (ButtonNode | MenuNode)[];
}
export interface StatNode extends NodeBase {
    type: "stat";
    label: Dyn;
    value: DynScalar;
    format?: ValueFormat;
    delta?: DynScalar;
    tone?: Tone;
}
/** 图表数据形态：每个数据行产出一个类别（`category`）与每个系列的数值（`series[].value`，均为 `row` 作用域表达式）。 */
export interface ChartNode extends NodeBase {
    type: "chart";
    variant: "bar" | "line" | "pie";
    source: string;
    category: DynScalar;
    series: { label: Dyn; value: Dyn<number> }[];
}
export interface BoardNode extends NodeBase {
    type: "board";
    source: string;
    group_by: string;
    columns: { value: string | number | boolean | null; label: Dyn }[];
    card: { title: Dyn; subtitle?: Dyn; badge?: BadgeSpec };
    /** 拖动卡片时触发；`input.id` 与 `input.to`（目标列的 value）可用。 */
    on_move?: Action[];
}
export interface TimelineNode extends NodeBase {
    type: "timeline";
    source: string;
    item: { time: DynScalar; title: Dyn; body?: Dyn; badge?: BadgeSpec };
    empty?: DslNode;
}

export type FormFieldType =
    | "text"
    | "textarea"
    | "number"
    | "select"
    | "multiselect"
    | "date"
    | "datetime"
    | "checkbox"
    | "member"
    | "contact"
    | "mail_ref"
    | "markdown";

export interface FormNode extends NodeBase {
    type: "form";
    id: string;
    fields: {
        name: string;
        type: FormFieldType;
        label: Dyn;
        required?: boolean;
        readonly?: boolean;
        placeholder?: Dyn;
        default?: DynScalar;
        min?: number;
        max?: number;
        options?: { value: string | number | boolean | null; label: Dyn }[];
    }[];
    submit_label?: Dyn;
    on_submit?: Action[];
}

export interface TextNode extends NodeBase {
    type: "text";
    value: Dyn;
    variant?: "body" | "muted" | "title" | "caption";
}
/** markdown 必须声明 `sanitized: true`：核心会净化，且永不自动加载远程图片。 */
export interface MarkdownNode extends NodeBase {
    type: "markdown";
    value: Dyn;
    sanitized: true;
}
export interface BadgeNode extends NodeBase {
    type: "badge";
    text: Dyn;
    tone?: Tone;
}
/** 外链（https / http / mailto）必须声明 `external: true`，渲染器一律走链接确认；表达式地址同样。 */
export interface LinkNode extends NodeBase {
    type: "link";
    label: Dyn;
    url: Dyn;
    external?: boolean;
}
export interface DividerNode extends NodeBase {
    type: "divider";
}
export interface EmptyNode extends NodeBase {
    type: "empty";
    title?: Dyn;
    description?: Dyn;
    action?: ButtonNode | MenuNode;
}
export interface AlertNode extends NodeBase {
    type: "alert";
    tone?: Tone;
    title?: Dyn;
    text: Dyn;
}
/** image 只接受集合附件引用或已批准的内置资源，绝不是 URL。 */
export interface ImageNode extends NodeBase {
    type: "image";
    alt: Dyn;
    fit?: "contain" | "cover";
    src:
        | { kind: "attachment"; collection: string; field: string; record: Dyn }
        | { kind: "resource"; id: string };
}
export interface ButtonNode extends NodeBase {
    type: "button";
    label: Dyn;
    tone?: "default" | "primary" | "danger";
    disabled?: Dyn<boolean>;
    confirm?: { title?: Dyn; text: Dyn };
    on_click: Action[];
}
export interface MenuNode extends NodeBase {
    type: "menu";
    label: Dyn;
    items: {
        label: Dyn;
        danger?: boolean;
        disabled?: Dyn<boolean>;
        on_click: Action[];
    }[];
}

export type DslNode =
    | StackNode
    | GridNode
    | TabsNode
    | SplitNode
    | CardNode
    | SectionNode
    | ListNode
    | TableNode
    | DetailNode
    | StatNode
    | ChartNode
    | BoardNode
    | TimelineNode
    | FormNode
    | TextNode
    | MarkdownNode
    | BadgeNode
    | LinkNode
    | DividerNode
    | EmptyNode
    | AlertNode
    | ImageNode
    | ButtonNode
    | MenuNode;

export type DslNodeType = DslNode["type"];

/** 一份视图文档。 */
export interface DslDocument {
    dsl: 1;
    title?: string;
    /** 挂载位置（插槽名），须在应用被允许的集合内。 */
    slot?: string;
    /** 视图本地状态的初值；`set_state` 只能写这里声明的键。 */
    state?: Record<string, JsonValue>;
    /** 命名数据源；节点用 `source` 引用，表达式用 `data.<name>` 读取。 */
    data?: Record<string, DataSource>;
    root: DslNode;
}

export const NODE_TYPES: readonly DslNodeType[] = [
    "stack",
    "grid",
    "tabs",
    "split",
    "card",
    "section",
    "list",
    "table",
    "detail",
    "stat",
    "chart",
    "board",
    "timeline",
    "form",
    "text",
    "markdown",
    "badge",
    "link",
    "divider",
    "empty",
    "alert",
    "image",
    "button",
    "menu",
];

export const ACTION_TYPES: readonly Action["type"][] = [
    "navigate",
    "open_dialog",
    "submit_form",
    "invoke",
    "notify",
    "set_state",
    "open_composer",
];

export const FORM_FIELD_TYPES: readonly FormFieldType[] = [
    "text",
    "textarea",
    "number",
    "select",
    "multiselect",
    "date",
    "datetime",
    "checkbox",
    "member",
    "contact",
    "mail_ref",
    "markdown",
];
