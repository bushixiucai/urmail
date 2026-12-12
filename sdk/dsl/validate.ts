/**
 * 视图 DSL v1 文档校验器（TypeScript）。
 *
 * 与 Go 实现（internal/domain/dsl/validate*.go）逐项等价：同一批夹具（fixtures/documents）上
 * 必须给出相同的 Issue.code 集合。校验永不抛异常，也不会被对抗性输入（巨大体积、深层嵌套、海量节点、
 * 原型污染键）拖垮：先做体积与括号深度的线性预检，再遍历，并受节点 / 表达式 / 字符串上限约束。
 */

import { asciiMap, ExprError, exprRefs, isForbiddenKey, utf8Len } from "./expr";
import { CURRENT_DSL } from "./types";

export interface Issue {
    /** JSON Pointer，如 /root/children/0/label。 */
    path: string;
    code: string;
    message: string;
}

export const IssueCodes = {
    InvalidJSON: "DSL_INVALID_JSON",
    TooLarge: "DSL_TOO_LARGE",
    TooDeep: "DSL_TOO_DEEP",
    TooManyNodes: "DSL_TOO_MANY_NODES",
    TooManyExprs: "DSL_TOO_MANY_EXPRS",
    StringTooLong: "DSL_STRING_TOO_LONG",
    InvalidVersion: "DSL_INVALID_VERSION",
    UnsupportedVersion: "DSL_UNSUPPORTED_VERSION",
    UnknownNode: "DSL_UNKNOWN_NODE",
    UnknownAction: "DSL_UNKNOWN_ACTION",
    MissingProp: "DSL_MISSING_PROP",
    InvalidProp: "DSL_INVALID_PROP",
    TooMany: "DSL_TOO_MANY",
    DuplicateID: "DSL_DUPLICATE_ID",
    ForbiddenKey: "DSL_FORBIDDEN_KEY",
    ForbiddenProp: "DSL_FORBIDDEN_PROP",
    InvalidExpr: "DSL_INVALID_EXPR",
    ExprScope: "DSL_EXPR_SCOPE",
    UnknownSource: "DSL_UNKNOWN_SOURCE",
    UnknownState: "DSL_UNKNOWN_STATE",
    UnknownForm: "DSL_UNKNOWN_FORM",
    UnknownCollection: "DSL_UNKNOWN_COLLECTION",
    UnknownField: "DSL_UNKNOWN_FIELD",
    FieldNotIndexed: "DSL_FIELD_NOT_INDEXED",
    UnknownProvider: "DSL_UNKNOWN_PROVIDER",
    UnknownProviderOp: "DSL_UNKNOWN_PROVIDER_OP",
    UnknownInvoke: "DSL_UNKNOWN_INVOKE",
    UnknownSlot: "DSL_UNKNOWN_SLOT",
    UnknownResource: "DSL_UNKNOWN_RESOURCE",
    UnsafeURL: "DSL_UNSAFE_URL",
    LinkUnmarked: "DSL_LINK_EXTERNAL_UNMARKED",
    RemoteImage: "DSL_REMOTE_IMAGE",
    MarkdownUnsafe: "DSL_MARKDOWN_UNSANITIZED",
} as const;

/** 文档默认上限与硬上限（调用方可调低，不能超过硬上限）。 */
export const Limits = {
    DefaultMaxBytes: 256 * 1024,
    DefaultMaxNodes: 500,
    DefaultMaxDepth: 16,
    DefaultMaxExprs: 1000,
    DefaultMaxStringLen: 20_000,
    CeilingMaxBytes: 1 << 20,
    CeilingMaxNodes: 2000,
    CeilingMaxDepth: 32,
    CeilingMaxExprs: 4000,
    CeilingMaxStringLen: 100_000,
    MaxJSONDepth: 128,
} as const;

export interface FieldInfo {
    /** schema 类型：string / number / integer / boolean / array。 */
    type: string;
    /** 在 indexes[] 中声明，可用于过滤、排序、分组与聚合。 */
    indexed: boolean;
}

export interface CollectionInfo {
    fields: Record<string, FieldInfo>;
}

export interface ProviderInfo {
    /** 允许的操作名；空表示不限制。 */
    ops?: string[];
}

/**
 * 校验上下文。引用类校验默认严格：缺省的集合 / Provider / 插槽 / 导出 / 资源等价于「一个也没有」，
 * 引用未声明对象会被拒绝；仅做结构校验（如草稿预览）时设置 skipRefChecks。
 */
export interface ValidateOptions {
    knownCollections?: Record<string, CollectionInfo>;
    providers?: Record<string, ProviderInfo>;
    allowedSlots?: string[];
    knownExports?: string[];
    knownUiActions?: string[];
    approvedResources?: string[];
    skipRefChecks?: boolean;
    maxBytes?: number;
    maxNodes?: number;
    maxDepth?: number;
    maxExprs?: number;
    maxStringLen?: number;
}

const MAX_ISSUES = 200;
const MAX_CHILDREN = 50;
const MAX_TABS = 12;
const MAX_COLUMNS = 20;
const MAX_FORM_FIELDS = 50;
const MAX_OPTIONS = 100;
const MAX_MENU_ITEMS = 20;
const MAX_ACTIONS_PER_LIST = 8;
const MAX_ACTION_DEPTH = 4;
const MAX_STATE_KEYS = 32;
const MAX_SOURCES = 16;
const MAX_STATIC_ITEMS = 200;
const MAX_PARAMS = 16;
const MAX_FILTERS = 16;
const MAX_IN_VALUES = 100;
const MAX_SORT_KEYS = 2;
const MAX_GROUP_BY = 2;
const MAX_AGGREGATES = 8;
const MAX_SERIES = 4;
const MAX_BOARD_COLUMNS = 12;
const MAX_DETAIL_FIELDS = 30;
const MAX_CARD_ACTIONS = 4;
const MAX_LIMIT = 200;
const MAX_IDENT_LEN = 64;
const MAX_TITLE_LEN = 200;
const MAX_CONTRACT_LEN = 128;
const MAX_FIELD_PATH_LEN = 64;
const MAX_STATE_VALUE_DEPTH = 8;

const NODE_TYPE_SET = new Set([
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
]);

const FORBIDDEN_PROPS = new Set([
    "html",
    "innerhtml",
    "outerhtml",
    "dangerouslysetinnerhtml",
    "script",
    "js",
    "javascript",
    "eval",
    "function",
    "code",
    "onclick",
    "onload",
    "onerror",
    "onchange",
    "onsubmit",
    "style",
    "css",
    "class",
    "classname",
    "srcdoc",
    "iframe",
]);
const FORBIDDEN_COMPOSER_PROPS = new Set([
    "send",
    "auto_send",
    "send_now",
    "autosend",
]);

const ENUM_GAP = ["none", "sm", "md", "lg"];
const ENUM_ALIGN = ["start", "center", "end", "stretch"];
const ENUM_TONE = ["neutral", "info", "success", "warning", "danger"];
const ENUM_FORMAT = ["text", "number", "date", "datetime", "badge", "boolean"];
const ENUM_COL_ALIGN = ["start", "center", "end"];
const ENUM_FIELD_TYPE = [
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
const ENUM_RESOURCE = ["tasks", "notes", "calendar", "contacts", "directory"];
const ENUM_FILTER_OP = ["eq", "in", "range", "prefix", "contains"];
const ENUM_AGG_FN = ["count", "sum", "min", "max", "avg"];

type Obj = Record<string, unknown>;
type Lit = "string" | "bool" | "number" | "scalar";

interface Scope {
    row: boolean;
    data: boolean;
}
const ROW_SCOPE: Scope = { row: true, data: true };
const NODE_SCOPE: Scope = { row: false, data: true };

interface SourceInfo {
    kind: string;
    collection: string;
}

const hasOwn = (o: object, k: string): boolean =>
    Object.prototype.hasOwnProperty.call(o, k);
const isObj = (v: unknown): v is Obj =>
    typeof v === "object" && v !== null && !Array.isArray(v);
const sortedKeys = (o: object): string[] => Object.keys(o).sort();
const esc = (seg: string): string =>
    /[~/]/.test(seg) ? seg.replace(/~/g, "~0").replace(/\//g, "~1") : seg;
const idxPath = (path: string, i: number): string => `${path}/${i}`;

function clampLimit(
    v: number | undefined,
    def: number,
    ceiling: number,
): number {
    if (v === undefined || v <= 0) return def;
    return v > ceiling ? ceiling : v;
}

function validIdent(s: unknown): s is string {
    if (typeof s !== "string" || s === "" || s.length > MAX_IDENT_LEN)
        return false;
    for (let i = 0; i < s.length; i++) {
        const c = s[i];
        const ok =
            (c >= "a" && c <= "z") ||
            (c >= "A" && c <= "Z") ||
            c === "_" ||
            (i > 0 && ((c >= "0" && c <= "9") || c === "-"));
        if (!ok) return false;
    }
    return !isForbiddenKey(s);
}

function validDotted(s: unknown, max: number): s is string {
    if (typeof s !== "string" || s === "" || s.length > max) return false;
    for (let i = 0; i < s.length; i++) {
        const c = s[i];
        if (!(
            (c >= "a" && c <= "z") ||
            (c >= "0" && c <= "9") ||
            c === "." ||
            c === "_" ||
            c === ":" ||
            c === "@" ||
            c === "-"
        ))
            return false;
    }
    return s[0] !== "." && s[s.length - 1] !== "." && !s.includes("..");
}

function validFieldName(s: unknown): s is string {
    if (
        typeof s !== "string" ||
        s === "" ||
        s.length > MAX_FIELD_PATH_LEN ||
        isForbiddenKey(s)
    )
        return false;
    for (let i = 0; i < s.length; i++) {
        const c = s[i];
        if (!(
            (c >= "a" && c <= "z") ||
            (c >= "A" && c <= "Z") ||
            c === "_" ||
            (i > 0 && c >= "0" && c <= "9")
        ))
            return false;
    }
    return true;
}

/** URL 分类：route = 站内路径；external = 需要链接确认的外链；bad = 不安全。 */
function classifyURL(u: string): "route" | "external" | "bad" {
    if (u === "" || utf8Len(u) > 2048) return "bad";
    for (let i = 0; i < u.length; i++) {
        const c = u.charCodeAt(i);
        if (c <= 0x20 || c === 0x7f || c === 0x5c) return "bad";
    }
    const lower = asciiMap(u, false);
    if (u.startsWith("/") && !u.startsWith("//")) return "route";
    if (
        (lower.startsWith("https://") && u.length > "https://".length) ||
        (lower.startsWith("http://") && u.length > "http://".length) ||
        (lower.startsWith("mailto:") && u.length > "mailto:".length)
    ) {
        return "external";
    }
    return "bad";
}

/** 以线性扫描估计 JSON 文本的括号嵌套深度（正确跳过字符串与转义）。 */
function jsonTextDepth(s: string): number {
    let depth = 0;
    let max = 0;
    let inStr = false;
    let escaped = false;
    for (let i = 0; i < s.length; i++) {
        const c = s[i];
        if (inStr) {
            if (escaped) escaped = false;
            else if (c === "\\") escaped = true;
            else if (c === '"') inStr = false;
            continue;
        }
        if (c === '"') inStr = true;
        else if (c === "{" || c === "[") {
            depth++;
            if (depth > max) max = depth;
        } else if (c === "}" || c === "]") depth--;
    }
    return max;
}

/** 已解析值的嵌套深度；超过 limit 即提前返回 limit+1。 */
function valueDepth(v: unknown, limit: number): number {
    const stack: [unknown, number][] = [[v, 1]];
    let max = 0;
    while (stack.length > 0) {
        const [cur, d] = stack.pop() as [unknown, number];
        if (typeof cur !== "object" || cur === null) continue;
        if (d > max) max = d;
        if (max > limit) return max;
        for (const child of Array.isArray(cur) ? cur : Object.values(cur))
            stack.push([child, d + 1]);
    }
    return max;
}

/**
 * 校验一份视图文档，返回全部问题（空数组表示合法）。doc 可以是 JSON 文本或已解析的值。
 */
export function validateDocument(
    doc: string | unknown,
    opts: ValidateOptions = {},
): Issue[] {
    const maxBytes = clampLimit(
        opts.maxBytes,
        Limits.DefaultMaxBytes,
        Limits.CeilingMaxBytes,
    );
    let root: unknown;
    if (typeof doc === "string") {
        const size = utf8Len(doc);
        if (size > maxBytes)
            return [
                {
                    path: "",
                    code: IssueCodes.TooLarge,
                    message: `document is ${size} bytes, limit is ${maxBytes}`,
                },
            ];
        if (jsonTextDepth(doc) > Limits.MaxJSONDepth) {
            return [
                {
                    path: "",
                    code: IssueCodes.TooDeep,
                    message: `JSON nesting exceeds ${Limits.MaxJSONDepth} levels`,
                },
            ];
        }
        try {
            root = JSON.parse(doc);
        } catch {
            return [
                {
                    path: "",
                    code: IssueCodes.InvalidJSON,
                    message: "document is not valid JSON",
                },
            ];
        }
    } else {
        if (valueDepth(doc, Limits.MaxJSONDepth) > Limits.MaxJSONDepth) {
            return [
                {
                    path: "",
                    code: IssueCodes.TooDeep,
                    message: `JSON nesting exceeds ${Limits.MaxJSONDepth} levels`,
                },
            ];
        }
        let size: number;
        try {
            const text = JSON.stringify(doc);
            size = text === undefined ? 0 : utf8Len(text);
        } catch {
            return [
                {
                    path: "",
                    code: IssueCodes.InvalidJSON,
                    message: "document is not valid JSON",
                },
            ];
        }
        if (size > maxBytes)
            return [
                {
                    path: "",
                    code: IssueCodes.TooLarge,
                    message: `document is ${size} bytes, limit is ${maxBytes}`,
                },
            ];
        root = doc;
    }
    const v = new Validator(opts);
    v.document(root);
    return v.issues;
}

/** 只含 DSL_UNKNOWN_NODE 的问题集：文档仅因含有渲染器未知的节点类型而不合规，渲染器可降级渲染。 */
export function isDegradable(issues: readonly Issue[]): boolean {
    return (
        issues.length > 0 &&
        issues.every((i) => i.code === IssueCodes.UnknownNode)
    );
}

class Validator {
    readonly issues: Issue[] = [];
    private readonly maxNodes: number;
    private readonly maxDepth: number;
    private readonly maxExprs: number;
    private readonly maxStringLen: number;
    private nodes = 0;
    private exprs = 0;
    private over = false;
    private readonly ids = new Set<string>();
    private state = new Set<string>();
    private sources = new Map<string, SourceInfo>();
    private forms = new Map<string, Set<string>>();
    private readonly slots: Set<string>;
    private readonly exportsSet: Set<string>;
    private readonly uiActions: Set<string>;
    private readonly resources: Set<string>;

    constructor(private readonly opts: ValidateOptions) {
        this.maxNodes = clampLimit(
            opts.maxNodes,
            Limits.DefaultMaxNodes,
            Limits.CeilingMaxNodes,
        );
        this.maxDepth = clampLimit(
            opts.maxDepth,
            Limits.DefaultMaxDepth,
            Limits.CeilingMaxDepth,
        );
        this.maxExprs = clampLimit(
            opts.maxExprs,
            Limits.DefaultMaxExprs,
            Limits.CeilingMaxExprs,
        );
        this.maxStringLen = clampLimit(
            opts.maxStringLen,
            Limits.DefaultMaxStringLen,
            Limits.CeilingMaxStringLen,
        );
        this.slots = new Set(opts.allowedSlots ?? []);
        this.exportsSet = new Set(opts.knownExports ?? []);
        this.uiActions = new Set(opts.knownUiActions ?? []);
        this.resources = new Set(opts.approvedResources ?? []);
    }

    private add(path: string, code: string, message: string): void {
        if (this.issues.length >= MAX_ISSUES) return;
        this.issues.push({ path, code, message });
    }

    private refChecks(): boolean {
        return !this.opts.skipRefChecks;
    }

    // ---- 文档 ----

    document(rootVal: unknown): void {
        if (!isObj(rootVal)) {
            this.add(
                "",
                IssueCodes.InvalidProp,
                "document must be a JSON object",
            );
            return;
        }
        this.scanKeys(rootVal, "");

        if (!hasOwn(rootVal, "dsl")) {
            this.add("/dsl", IssueCodes.InvalidVersion, "dsl is required");
            return;
        }
        const ver = rootVal.dsl;
        if (typeof ver !== "number" || !Number.isInteger(ver) || ver < 1) {
            this.add(
                "/dsl",
                IssueCodes.InvalidVersion,
                "dsl must be a positive integer",
            );
            return;
        }
        if (ver > CURRENT_DSL) {
            this.add(
                "/dsl",
                IssueCodes.UnsupportedVersion,
                `dsl ${ver} is newer than the supported version ${CURRENT_DSL}`,
            );
            return;
        }

        if (hasOwn(rootVal, "title"))
            this.literalString("/title", rootVal.title, MAX_TITLE_LEN);
        if (hasOwn(rootVal, "slot")) {
            const s = rootVal.slot;
            if (!validDotted(s, 96)) {
                this.add(
                    "/slot",
                    IssueCodes.InvalidProp,
                    "slot must be a slot name such as mail.reading.sidebar",
                );
            } else if (this.refChecks() && !this.slots.has(s)) {
                this.add(
                    "/slot",
                    IssueCodes.UnknownSlot,
                    `slot "${s}" is not available to this application`,
                );
            }
        }

        this.declareState(rootVal.state);
        this.declareSources(rootVal.data);

        if (!hasOwn(rootVal, "root")) {
            this.add("/root", IssueCodes.MissingProp, "root is required");
            return;
        }
        this.collectForms(rootVal.root, 0);
        this.node("/root", rootVal.root, 1, NODE_SCOPE);
    }

    /** 在整份文档（含静态数据与状态初值）中查找原型污染键。 */
    private scanKeys(val: unknown, path: string): void {
        if (Array.isArray(val)) {
            val.forEach((e, i) => this.scanKeys(e, idxPath(path, i)));
        } else if (isObj(val)) {
            const proto = Object.getPrototypeOf(val);
            if (proto !== Object.prototype && proto !== null) {
                this.add(
                    path,
                    IssueCodes.ForbiddenKey,
                    "objects with a custom prototype are not allowed",
                );
            }
            for (const k of sortedKeys(val)) {
                if (isForbiddenKey(k))
                    this.add(
                        `${path}/${esc(k)}`,
                        IssueCodes.ForbiddenKey,
                        `key "${k}" is not allowed`,
                    );
                this.scanKeys(val[k], `${path}/${esc(k)}`);
            }
        }
    }

    private declareState(val: unknown): void {
        this.state = new Set();
        if (val === undefined || val === null) return;
        if (!isObj(val)) {
            this.add(
                "/state",
                IssueCodes.InvalidProp,
                "state must be an object",
            );
            return;
        }
        const keys = sortedKeys(val);
        if (keys.length > MAX_STATE_KEYS) {
            this.add(
                "/state",
                IssueCodes.TooMany,
                `state declares ${keys.length} keys, limit is ${MAX_STATE_KEYS}`,
            );
        }
        for (const k of keys) {
            if (!validIdent(k)) {
                this.add(
                    `/state/${esc(k)}`,
                    IssueCodes.InvalidProp,
                    `state key "${k}" is not a valid identifier`,
                );
                continue;
            }
            this.state.add(k);
            this.checkPlainValue(`/state/${esc(k)}`, val[k], 0);
        }
    }

    private checkPlainValue(path: string, val: unknown, depth: number): void {
        if (typeof val === "string") {
            if (utf8Len(val) > this.maxStringLen)
                this.add(
                    path,
                    IssueCodes.StringTooLong,
                    `string exceeds ${this.maxStringLen} bytes`,
                );
        } else if (Array.isArray(val)) {
            if (depth >= MAX_STATE_VALUE_DEPTH) {
                this.add(
                    path,
                    IssueCodes.TooDeep,
                    `value nesting exceeds ${MAX_STATE_VALUE_DEPTH}`,
                );
                return;
            }
            val.forEach((e, i) =>
                this.checkPlainValue(idxPath(path, i), e, depth + 1),
            );
        } else if (isObj(val)) {
            if (depth >= MAX_STATE_VALUE_DEPTH) {
                this.add(
                    path,
                    IssueCodes.TooDeep,
                    `value nesting exceeds ${MAX_STATE_VALUE_DEPTH}`,
                );
                return;
            }
            for (const k of sortedKeys(val))
                this.checkPlainValue(`${path}/${esc(k)}`, val[k], depth + 1);
        }
    }

    /** 预扫 root 子树，登记所有 form 节点的 id 与字段名，供 submit_form 引用检查。 */
    private collectForms(val: unknown, depth: number): void {
        if (depth > Limits.CeilingMaxDepth * 3) return;
        if (Array.isArray(val)) {
            for (const e of val) this.collectForms(e, depth + 1);
        } else if (isObj(val)) {
            if (val.type === "form" && validIdent(val.id)) {
                const fields = new Set<string>();
                if (Array.isArray(val.fields)) {
                    for (const f of val.fields)
                        if (isObj(f) && typeof f.name === "string")
                            fields.add(f.name);
                }
                this.forms.set(val.id, fields);
            }
            for (const k of sortedKeys(val))
                this.collectForms(val[k], depth + 1);
        }
    }

    // ---- 基础辅助 ----

    private literalString(path: string, val: unknown, max: number): boolean {
        if (typeof val !== "string") {
            this.add(path, IssueCodes.InvalidProp, "expected a string");
            return false;
        }
        const limit =
            max <= 0 || max > this.maxStringLen ? this.maxStringLen : max;
        if (utf8Len(val) > limit) {
            this.add(
                path,
                IssueCodes.StringTooLong,
                `string exceeds ${limit} bytes`,
            );
            return false;
        }
        return true;
    }

    private enumValue(path: string, val: unknown, set: string[]): string {
        if (typeof val !== "string" || !set.includes(val)) {
            this.add(
                path,
                IssueCodes.InvalidProp,
                `must be one of: ${set.join(", ")}`,
            );
            return "";
        }
        return val;
    }

    private optEnum(path: string, m: Obj, key: string, set: string[]): string {
        return hasOwn(m, key)
            ? this.enumValue(`${path}/${key}`, m[key], set)
            : "";
    }

    private reqEnum(path: string, m: Obj, key: string, set: string[]): string {
        if (!hasOwn(m, key)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.MissingProp,
                `${key} is required`,
            );
            return "";
        }
        return this.enumValue(`${path}/${key}`, m[key], set);
    }

    private optBool(path: string, m: Obj, key: string): void {
        if (hasOwn(m, key) && typeof m[key] !== "boolean")
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be a boolean`,
            );
    }

    private optInt(
        path: string,
        m: Obj,
        key: string,
        min: number,
        max: number,
    ): void {
        if (!hasOwn(m, key)) return;
        const f = m[key];
        if (
            typeof f !== "number" ||
            !Number.isInteger(f) ||
            f < min ||
            f > max
        ) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be an integer in ${min}..${max}`,
            );
        }
    }

    private object(
        path: string,
        m: Obj,
        key: string,
        required: boolean,
    ): Obj | null {
        if (!hasOwn(m, key)) {
            if (required)
                this.add(
                    `${path}/${key}`,
                    IssueCodes.MissingProp,
                    `${key} is required`,
                );
            return null;
        }
        const o = m[key];
        if (!isObj(o)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be an object`,
            );
            return null;
        }
        this.checkForbiddenProps(`${path}/${key}`, o);
        return o;
    }

    private array(
        path: string,
        m: Obj,
        key: string,
        required: boolean,
        min: number,
        max: number,
    ): unknown[] {
        if (!hasOwn(m, key)) {
            if (required)
                this.add(
                    `${path}/${key}`,
                    IssueCodes.MissingProp,
                    `${key} is required`,
                );
            return [];
        }
        const a = m[key];
        if (!Array.isArray(a)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be an array`,
            );
            return [];
        }
        if (a.length < min)
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} needs at least ${min} item(s)`,
            );
        if (a.length > max) {
            this.add(
                `${path}/${key}`,
                IssueCodes.TooMany,
                `${key} has ${a.length} items, limit is ${max}`,
            );
            return a.slice(0, max);
        }
        return a;
    }

    private checkForbiddenProps(path: string, m: Obj): void {
        for (const k of sortedKeys(m)) {
            if (FORBIDDEN_PROPS.has(asciiMap(k, false))) {
                this.add(
                    `${path}/${esc(k)}`,
                    IssueCodes.ForbiddenProp,
                    `property "${k}" is not allowed: the DSL carries no HTML, script or styling`,
                );
            }
        }
    }

    // ---- 表达式与 Dyn ----

    private dyn(path: string, val: unknown, kind: Lit, sc: Scope): void {
        if (isObj(val)) {
            const keys = Object.keys(val);
            const e = hasOwn(val, "$expr") ? val.$expr : undefined;
            if (keys.length !== 1 || typeof e !== "string") {
                this.add(
                    path,
                    IssueCodes.InvalidProp,
                    'expected a literal or {"$expr": "<expression>"}',
                );
                return;
            }
            this.expr(`${path}/$expr`, e, sc);
            return;
        }
        switch (kind) {
            case "string":
                this.literalString(path, val, 0);
                break;
            case "bool":
                if (typeof val !== "boolean")
                    this.add(
                        path,
                        IssueCodes.InvalidProp,
                        "expected a boolean or an expression",
                    );
                break;
            case "number":
                if (typeof val !== "number")
                    this.add(
                        path,
                        IssueCodes.InvalidProp,
                        "expected a number or an expression",
                    );
                break;
            default:
                if (
                    val === null ||
                    typeof val === "boolean" ||
                    typeof val === "number"
                )
                    break;
                if (typeof val === "string") this.literalString(path, val, 0);
                else
                    this.add(
                        path,
                        IssueCodes.InvalidProp,
                        "expected a scalar literal or an expression",
                    );
        }
    }

    private reqDyn(
        path: string,
        m: Obj,
        key: string,
        kind: Lit,
        sc: Scope,
    ): void {
        if (!hasOwn(m, key)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.MissingProp,
                `${key} is required`,
            );
            return;
        }
        this.dyn(`${path}/${key}`, m[key], kind, sc);
    }

    private optDyn(
        path: string,
        m: Obj,
        key: string,
        kind: Lit,
        sc: Scope,
    ): void {
        if (hasOwn(m, key)) this.dyn(`${path}/${key}`, m[key], kind, sc);
    }

    private expr(path: string, src: string, sc: Scope): void {
        this.exprs++;
        if (this.exprs > this.maxExprs) {
            if (this.exprs === this.maxExprs + 1)
                this.add(
                    path,
                    IssueCodes.TooManyExprs,
                    `document exceeds ${this.maxExprs} expressions`,
                );
            return;
        }
        let refs;
        try {
            refs = exprRefs(src);
        } catch (e) {
            if (e instanceof ExprError) {
                this.add(
                    path,
                    IssueCodes.InvalidExpr,
                    `${e.code}: ${e.detail}`,
                );
                return;
            }
            throw e;
        }
        for (const r of refs) {
            if (r.root === "row") {
                if (!sc.row)
                    this.add(
                        path,
                        IssueCodes.ExprScope,
                        "`row` is only available inside list, table, board, timeline, detail and chart templates",
                    );
            } else if (r.root === "data") {
                if (!sc.data)
                    this.add(
                        path,
                        IssueCodes.ExprScope,
                        "`data` is not available in data source declarations",
                    );
                else if (r.first !== "" && !this.sources.has(r.first))
                    this.add(
                        path,
                        IssueCodes.UnknownSource,
                        `data source "${r.first}" is not declared`,
                    );
            } else if (r.root === "state") {
                if (r.first !== "" && !this.state.has(r.first))
                    this.add(
                        path,
                        IssueCodes.UnknownState,
                        `state key "${r.first}" is not declared`,
                    );
            }
        }
    }

    // ---- 数据源 ----

    private declareSources(val: unknown): void {
        this.sources = new Map();
        if (val === undefined || val === null) return;
        if (!isObj(val)) {
            this.add("/data", IssueCodes.InvalidProp, "data must be an object");
            return;
        }
        const names = sortedKeys(val);
        if (names.length > MAX_SOURCES)
            this.add(
                "/data",
                IssueCodes.TooMany,
                `data declares ${names.length} sources, limit is ${MAX_SOURCES}`,
            );
        for (const name of names) {
            if (!validIdent(name)) {
                this.add(
                    `/data/${esc(name)}`,
                    IssueCodes.InvalidProp,
                    `data source name "${name}" is not a valid identifier`,
                );
                continue;
            }
            const src = val[name];
            if (!isObj(src)) {
                this.add(
                    `/data/${name}`,
                    IssueCodes.InvalidProp,
                    "data source must be an object",
                );
                continue;
            }
            this.sources.set(name, this.source(`/data/${name}`, src));
        }
    }

    private source(path: string, m: Obj): SourceInfo {
        this.checkForbiddenProps(path, m);
        const sc: Scope = { row: false, data: false };
        const kind = this.reqEnum(path, m, "kind", [
            "collection",
            "provider",
            "workspace",
            "static",
        ]);
        const info: SourceInfo = { kind, collection: "" };
        switch (kind) {
            case "collection":
                info.collection = this.collectionSource(path, m, sc);
                break;
            case "provider":
                this.providerTarget(path, m, "contract", "op");
                this.paramMap(path, m, "params", sc);
                this.optInt(path, m, "limit", 1, MAX_LIMIT);
                break;
            case "workspace":
                this.reqEnum(path, m, "resource", ENUM_RESOURCE);
                this.paramMap(path, m, "query", sc);
                this.optInt(path, m, "limit", 1, MAX_LIMIT);
                break;
            case "static": {
                const hasItems = hasOwn(m, "items");
                const hasValue = hasOwn(m, "value");
                if (!hasItems && !hasValue)
                    this.add(
                        path,
                        IssueCodes.MissingProp,
                        "static source needs items or value",
                    );
                if (hasItems) {
                    const items = this.array(
                        path,
                        m,
                        "items",
                        false,
                        0,
                        MAX_STATIC_ITEMS,
                    );
                    items.forEach((it, i) => {
                        if (!isObj(it))
                            this.add(
                                idxPath(`${path}/items`, i),
                                IssueCodes.InvalidProp,
                                "static items must be objects",
                            );
                        else
                            this.checkPlainValue(
                                idxPath(`${path}/items`, i),
                                it,
                                0,
                            );
                    });
                }
                if (hasValue) this.checkPlainValue(`${path}/value`, m.value, 0);
                break;
            }
        }
        return info;
    }

    private collectionInfo(path: string, name: string): CollectionInfo | null {
        if (!this.refChecks()) return null;
        const cols = this.opts.knownCollections;
        if (!cols || !hasOwn(cols, name)) {
            this.add(
                path,
                IssueCodes.UnknownCollection,
                `collection "${name}" is not declared by this application`,
            );
            return null;
        }
        return cols[name];
    }

    private queryField(
        path: string,
        ci: CollectionInfo | null,
        field: string,
    ): FieldInfo | null {
        if (!validFieldName(field)) {
            this.add(
                path,
                IssueCodes.InvalidProp,
                `field name "${field}" is not valid`,
            );
            return null;
        }
        if (
            field === "_created_at" ||
            field === "_updated_at" ||
            field === "_visibility"
        )
            return { type: "string", indexed: true };
        if (field === "_owner") return { type: "integer", indexed: true };
        if (!ci) return null;
        if (!hasOwn(ci.fields, field)) {
            this.add(
                path,
                IssueCodes.UnknownField,
                `field "${field}" does not exist in the collection`,
            );
            return null;
        }
        const fi = ci.fields[field];
        if (!fi.indexed) {
            this.add(
                path,
                IssueCodes.FieldNotIndexed,
                `field "${field}" is not declared in indexes[]; only indexed fields can be queried`,
            );
            return null;
        }
        return fi;
    }

    private collectionName(path: string, m: Obj, key: string): string | null {
        if (!hasOwn(m, key)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.MissingProp,
                `${key} is required`,
            );
            return null;
        }
        const s = m[key];
        if (!validIdent(s) || s.length > 64) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be a collection name`,
            );
            return null;
        }
        return s;
    }

    private fieldProp(path: string, m: Obj, key: string): string | null {
        if (!hasOwn(m, key)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.MissingProp,
                `${key} is required`,
            );
            return null;
        }
        const s = m[key];
        if (!validFieldName(s)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be a field name`,
            );
            return null;
        }
        return s;
    }

    private collectionSource(path: string, m: Obj, sc: Scope): string {
        const name = this.collectionName(path, m, "collection");
        const ci =
            name !== null
                ? this.collectionInfo(`${path}/collection`, name)
                : null;
        this.array(path, m, "filter", false, 0, MAX_FILTERS).forEach((f, i) => {
            const fp = idxPath(`${path}/filter`, i);
            if (!isObj(f)) {
                this.add(
                    fp,
                    IssueCodes.InvalidProp,
                    "filter must be an object",
                );
                return;
            }
            this.checkForbiddenProps(fp, f);
            const field = this.fieldProp(fp, f, "field");
            if (field !== null) this.queryField(`${fp}/field`, ci, field);
            const op = this.reqEnum(fp, f, "op", ENUM_FILTER_OP);
            if (op === "eq" || op === "prefix" || op === "contains") {
                this.reqDyn(fp, f, "value", "scalar", sc);
            } else if (op === "in") {
                this.array(fp, f, "values", true, 1, MAX_IN_VALUES).forEach(
                    (e, j) =>
                        this.dyn(idxPath(`${fp}/values`, j), e, "scalar", sc),
                );
            } else if (op === "range") {
                let bounds = 0;
                for (const b of ["gt", "gte", "lt", "lte"]) {
                    if (hasOwn(f, b)) {
                        bounds++;
                        this.dyn(`${fp}/${b}`, f[b], "scalar", sc);
                    }
                }
                if (bounds === 0)
                    this.add(
                        fp,
                        IssueCodes.MissingProp,
                        "range needs at least one of gt, gte, lt, lte",
                    );
            }
        });
        this.array(path, m, "sort", false, 0, MAX_SORT_KEYS).forEach((s, i) => {
            const sp = idxPath(`${path}/sort`, i);
            if (!isObj(s)) {
                this.add(
                    sp,
                    IssueCodes.InvalidProp,
                    "sort key must be an object",
                );
                return;
            }
            const field = this.fieldProp(sp, s, "field");
            if (field !== null) this.queryField(`${sp}/field`, ci, field);
            this.optEnum(sp, s, "dir", ["asc", "desc"]);
        });
        this.optInt(path, m, "limit", 1, MAX_LIMIT);
        const agg = this.object(path, m, "aggregate", false);
        if (agg) this.aggregate(`${path}/aggregate`, agg, ci);
        return name ?? "";
    }

    private aggregate(path: string, m: Obj, ci: CollectionInfo | null): void {
        const aliases = new Set<string>();
        this.array(path, m, "group_by", false, 0, MAX_GROUP_BY).forEach(
            (g, i) => {
                const gp = idxPath(`${path}/group_by`, i);
                if (!validFieldName(g)) {
                    this.add(
                        gp,
                        IssueCodes.InvalidProp,
                        "group_by entries must be field names",
                    );
                    return;
                }
                this.queryField(gp, ci, g);
                aliases.add(g);
            },
        );
        this.array(path, m, "aggregates", true, 1, MAX_AGGREGATES).forEach(
            (a, i) => {
                const ap = idxPath(`${path}/aggregates`, i);
                if (!isObj(a)) {
                    this.add(
                        ap,
                        IssueCodes.InvalidProp,
                        "aggregate must be an object",
                    );
                    return;
                }
                const fn = this.reqEnum(ap, a, "fn", ENUM_AGG_FN);
                const hasField = hasOwn(a, "field");
                if (fn !== "" && fn !== "count" && !hasField)
                    this.add(
                        `${ap}/field`,
                        IssueCodes.MissingProp,
                        `${fn} requires a field`,
                    );
                if (hasField) {
                    const s = a.field;
                    if (!validFieldName(s)) {
                        this.add(
                            `${ap}/field`,
                            IssueCodes.InvalidProp,
                            "field must be a field name",
                        );
                    } else {
                        const fi = this.queryField(`${ap}/field`, ci, s);
                        if (fi && ci) {
                            if (
                                (fn === "sum" || fn === "avg") &&
                                fi.type !== "number" &&
                                fi.type !== "integer"
                            ) {
                                this.add(
                                    `${ap}/field`,
                                    IssueCodes.InvalidProp,
                                    `${fn} requires a numeric field`,
                                );
                            } else if (
                                (fn === "min" || fn === "max") &&
                                (fi.type === "boolean" || fi.type === "array")
                            ) {
                                this.add(
                                    `${ap}/field`,
                                    IssueCodes.InvalidProp,
                                    `${fn} does not support ${fi.type} fields`,
                                );
                            }
                        }
                    }
                }
                if (hasOwn(a, "as")) {
                    const s = a.as;
                    if (!validIdent(s) || s.length > 40)
                        this.add(
                            `${ap}/as`,
                            IssueCodes.InvalidProp,
                            "as must be an identifier of at most 40 characters",
                        );
                    else if (aliases.has(s))
                        this.add(
                            `${ap}/as`,
                            IssueCodes.DuplicateID,
                            `alias "${s}" is duplicated`,
                        );
                    else aliases.add(s);
                }
            },
        );
    }

    /** 校验 contract + op 引用。 */
    private providerTarget(
        path: string,
        m: Obj,
        contractKey: string,
        opKey: string,
    ): void {
        let contract = "";
        let op = "";
        let okC = false;
        let okO = false;
        if (!hasOwn(m, contractKey))
            this.add(
                `${path}/${contractKey}`,
                IssueCodes.MissingProp,
                `${contractKey} is required`,
            );
        else if (!validDotted(m[contractKey], MAX_CONTRACT_LEN)) {
            this.add(
                `${path}/${contractKey}`,
                IssueCodes.InvalidProp,
                `${contractKey} must be a provider contract id such as cap:crm.lookup@1`,
            );
        } else {
            contract = m[contractKey] as string;
            okC = true;
        }
        if (!hasOwn(m, opKey))
            this.add(
                `${path}/${opKey}`,
                IssueCodes.MissingProp,
                `${opKey} is required`,
            );
        else if (!validDotted(m[opKey], MAX_IDENT_LEN))
            this.add(
                `${path}/${opKey}`,
                IssueCodes.InvalidProp,
                `${opKey} must be an operation name`,
            );
        else {
            op = m[opKey] as string;
            okO = true;
        }
        if (!okC || !this.refChecks()) return;
        const providers = this.opts.providers;
        if (!providers || !hasOwn(providers, contract)) {
            this.add(
                `${path}/${contractKey}`,
                IssueCodes.UnknownProvider,
                `provider contract "${contract}" is not declared by this application`,
            );
            return;
        }
        const ops = providers[contract].ops ?? [];
        if (okO && ops.length > 0 && !ops.includes(op)) {
            this.add(
                `${path}/${opKey}`,
                IssueCodes.UnknownProviderOp,
                `operation "${op}" is not declared for ${contract}`,
            );
        }
    }

    private paramMap(path: string, m: Obj, key: string, sc: Scope): void {
        const p = this.object(path, m, key, false);
        if (!p) return;
        const keys = sortedKeys(p);
        if (keys.length > MAX_PARAMS) {
            this.add(
                `${path}/${key}`,
                IssueCodes.TooMany,
                `${key} has ${keys.length} entries, limit is ${MAX_PARAMS}`,
            );
            return;
        }
        for (const k of keys) {
            if (!validIdent(k)) {
                this.add(
                    `${path}/${key}/${esc(k)}`,
                    IssueCodes.InvalidProp,
                    `parameter name "${k}" is not a valid identifier`,
                );
                continue;
            }
            this.dyn(`${path}/${key}/${k}`, p[k], "scalar", sc);
        }
    }

    // ---- 节点 ----

    private node(path: string, val: unknown, depth: number, sc: Scope): void {
        if (this.over) return;
        if (depth > this.maxDepth) {
            this.add(
                path,
                IssueCodes.TooDeep,
                `node nesting exceeds ${this.maxDepth} levels`,
            );
            return;
        }
        this.nodes++;
        if (this.nodes > this.maxNodes) {
            this.add(
                path,
                IssueCodes.TooManyNodes,
                `document exceeds ${this.maxNodes} nodes and actions`,
            );
            this.over = true;
            return;
        }
        if (!isObj(val)) {
            this.add(path, IssueCodes.InvalidProp, "node must be an object");
            return;
        }
        const m = val;
        this.checkForbiddenProps(path, m);
        if (!hasOwn(m, "type")) {
            this.add(
                `${path}/type`,
                IssueCodes.MissingProp,
                "type is required",
            );
            return;
        }
        const t = m.type;
        if (typeof t !== "string") {
            this.add(
                `${path}/type`,
                IssueCodes.InvalidProp,
                "type must be a string",
            );
            return;
        }
        if (!NODE_TYPE_SET.has(t)) {
            // 未知节点类型：渲染器应降级为「当前版本不支持此视图」卡片；子树不再检查。
            this.add(
                `${path}/type`,
                IssueCodes.UnknownNode,
                `node type "${t}" is not supported by DSL v${CURRENT_DSL}`,
            );
            return;
        }
        this.claimID(path, m);
        this.optDyn(path, m, "visible", "bool", sc);

        switch (t) {
            case "stack":
                this.optEnum(path, m, "direction", ["vertical", "horizontal"]);
                this.optEnum(path, m, "gap", ENUM_GAP);
                this.optEnum(path, m, "align", ENUM_ALIGN);
                this.children(path, m, "children", depth, sc);
                break;
            case "grid":
                this.optInt(path, m, "columns", 1, 6);
                this.optEnum(path, m, "gap", ENUM_GAP);
                this.children(path, m, "children", depth, sc);
                break;
            case "tabs":
                this.tabs(path, m, depth, sc);
                break;
            case "split":
                this.optEnum(path, m, "ratio", [
                    "1:1",
                    "1:2",
                    "2:1",
                    "1:3",
                    "3:1",
                ]);
                this.reqNode(path, m, "start", depth, sc);
                this.reqNode(path, m, "end", depth, sc);
                break;
            case "card":
                this.optDyn(path, m, "title", "string", sc);
                this.optDyn(path, m, "subtitle", "string", sc);
                this.children(path, m, "children", depth, sc);
                this.array(
                    path,
                    m,
                    "actions",
                    false,
                    0,
                    MAX_CARD_ACTIONS,
                ).forEach((a, i) =>
                    this.buttonNode(
                        idxPath(`${path}/actions`, i),
                        a,
                        depth,
                        sc,
                    ),
                );
                break;
            case "section":
                this.reqDyn(path, m, "title", "string", sc);
                this.optBool(path, m, "collapsible");
                this.children(path, m, "children", depth, sc);
                break;
            case "list":
                this.list(path, m, depth, sc);
                break;
            case "table":
                this.table(path, m, depth, sc);
                break;
            case "detail":
                this.detail(path, m, depth);
                break;
            case "stat":
                this.reqDyn(path, m, "label", "string", sc);
                this.reqDyn(path, m, "value", "scalar", sc);
                this.optEnum(path, m, "format", ENUM_FORMAT);
                this.optDyn(path, m, "delta", "scalar", sc);
                this.optEnum(path, m, "tone", ENUM_TONE);
                break;
            case "chart":
                this.chart(path, m);
                break;
            case "board":
                this.board(path, m, depth);
                break;
            case "timeline":
                this.timeline(path, m, depth, sc);
                break;
            case "form":
                this.form(path, m, depth, sc);
                break;
            case "text":
                this.reqDyn(path, m, "value", "string", sc);
                this.optEnum(path, m, "variant", [
                    "body",
                    "muted",
                    "title",
                    "caption",
                ]);
                break;
            case "markdown":
                this.reqDyn(path, m, "value", "string", sc);
                if (m.sanitized !== true) {
                    this.add(
                        `${path}/sanitized`,
                        IssueCodes.MarkdownUnsafe,
                        'markdown must declare "sanitized": true (the core sanitizes it; remote images are never loaded automatically)',
                    );
                }
                break;
            case "badge":
                this.reqDyn(path, m, "text", "string", sc);
                this.optEnum(path, m, "tone", ENUM_TONE);
                break;
            case "link":
                this.link(path, m, sc);
                break;
            case "divider":
                break;
            case "empty":
                this.optDyn(path, m, "title", "string", sc);
                this.optDyn(path, m, "description", "string", sc);
                if (hasOwn(m, "action"))
                    this.buttonNode(`${path}/action`, m.action, depth, sc);
                break;
            case "alert":
                this.optEnum(path, m, "tone", ENUM_TONE);
                this.optDyn(path, m, "title", "string", sc);
                this.reqDyn(path, m, "text", "string", sc);
                break;
            case "image":
                this.image(path, m, sc);
                break;
            case "button":
                this.button(path, m, depth, sc);
                break;
            case "menu":
                this.menu(path, m, depth, sc);
                break;
        }
    }

    private claimID(path: string, m: Obj): void {
        if (!hasOwn(m, "id")) return;
        const s = m.id;
        if (!validIdent(s)) {
            this.add(
                `${path}/id`,
                IssueCodes.InvalidProp,
                "id must be an identifier (letters, digits, _ and -)",
            );
            return;
        }
        if (this.ids.has(s)) {
            this.add(
                `${path}/id`,
                IssueCodes.DuplicateID,
                `id "${s}" is used more than once`,
            );
            return;
        }
        this.ids.add(s);
    }

    private children(
        path: string,
        m: Obj,
        key: string,
        depth: number,
        sc: Scope,
    ): void {
        this.array(path, m, key, true, 0, MAX_CHILDREN).forEach((c, i) =>
            this.node(idxPath(`${path}/${key}`, i), c, depth + 1, sc),
        );
    }

    private reqNode(
        path: string,
        m: Obj,
        key: string,
        depth: number,
        sc: Scope,
    ): void {
        if (!hasOwn(m, key)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.MissingProp,
                `${key} is required`,
            );
            return;
        }
        this.node(`${path}/${key}`, m[key], depth + 1, sc);
    }

    /** 只允许 button / menu（card.actions、empty.action、detail.actions）。 */
    private buttonNode(
        path: string,
        val: unknown,
        depth: number,
        sc: Scope,
    ): void {
        if (
            isObj(val) &&
            typeof val.type === "string" &&
            val.type !== "button" &&
            val.type !== "menu" &&
            NODE_TYPE_SET.has(val.type)
        ) {
            this.add(
                `${path}/type`,
                IssueCodes.InvalidProp,
                "only button or menu is allowed here",
            );
            return;
        }
        this.node(path, val, depth + 1, sc);
    }

    private sourceRef(path: string, m: Obj): SourceInfo | null {
        if (!hasOwn(m, "source")) {
            this.add(
                `${path}/source`,
                IssueCodes.MissingProp,
                "source is required",
            );
            return null;
        }
        const s = m.source;
        if (!validIdent(s)) {
            this.add(
                `${path}/source`,
                IssueCodes.InvalidProp,
                "source must be a data source name",
            );
            return null;
        }
        const info = this.sources.get(s);
        if (!info) {
            this.add(
                `${path}/source`,
                IssueCodes.UnknownSource,
                `data source "${s}" is not declared in data`,
            );
            return null;
        }
        return info;
    }

    private stateKeyProp(path: string, m: Obj, key: string): void {
        if (!hasOwn(m, key)) return;
        const s = m[key];
        if (!validIdent(s)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be a state key`,
            );
            return;
        }
        if (!this.state.has(s))
            this.add(
                `${path}/${key}`,
                IssueCodes.UnknownState,
                `state key "${s}" is not declared`,
            );
    }

    private tabs(path: string, m: Obj, depth: number, sc: Scope): void {
        this.stateKeyProp(path, m, "state_key");
        const seen = new Set<string>();
        this.array(path, m, "items", true, 1, MAX_TABS).forEach((t, i) => {
            const tp = idxPath(`${path}/items`, i);
            if (!isObj(t)) {
                this.add(tp, IssueCodes.InvalidProp, "tab must be an object");
                return;
            }
            this.checkForbiddenProps(tp, t);
            if (!validIdent(t.id))
                this.add(
                    `${tp}/id`,
                    IssueCodes.InvalidProp,
                    "tab id must be an identifier",
                );
            else if (seen.has(t.id))
                this.add(
                    `${tp}/id`,
                    IssueCodes.DuplicateID,
                    `tab id "${t.id}" is used more than once`,
                );
            else seen.add(t.id);
            this.reqDyn(tp, t, "label", "string", sc);
            this.reqNode(tp, t, "content", depth, sc);
        });
    }

    private emptyNode(path: string, m: Obj, depth: number, sc: Scope): void {
        if (hasOwn(m, "empty"))
            this.node(`${path}/empty`, m.empty, depth + 1, sc);
    }

    private badgeSpec(path: string, m: Obj, key: string, sc: Scope): void {
        const b = this.object(path, m, key, false);
        if (b) {
            this.reqDyn(`${path}/${key}`, b, "text", "string", sc);
            this.optEnum(`${path}/${key}`, b, "tone", ENUM_TONE);
        }
    }

    private list(path: string, m: Obj, depth: number, sc: Scope): void {
        this.sourceRef(path, m);
        this.optInt(path, m, "page_size", 1, 100);
        const it = this.object(path, m, "item", true);
        if (it) {
            const ip = `${path}/item`;
            this.reqDyn(ip, it, "title", "string", ROW_SCOPE);
            this.optDyn(ip, it, "subtitle", "string", ROW_SCOPE);
            this.optDyn(ip, it, "meta", "scalar", ROW_SCOPE);
            this.badgeSpec(ip, it, "badge", ROW_SCOPE);
            this.actions(ip, it, "on_click", false, ROW_SCOPE, depth, 0);
        }
        this.emptyNode(path, m, depth, sc);
    }

    private table(path: string, m: Obj, depth: number, sc: Scope): void {
        this.sourceRef(path, m);
        this.optInt(path, m, "page_size", 1, 100);
        this.array(path, m, "columns", true, 1, MAX_COLUMNS).forEach((c, i) => {
            const cp = idxPath(`${path}/columns`, i);
            if (!isObj(c)) {
                this.add(
                    cp,
                    IssueCodes.InvalidProp,
                    "column must be an object",
                );
                return;
            }
            this.checkForbiddenProps(cp, c);
            this.reqDyn(cp, c, "label", "string", NODE_SCOPE);
            this.reqDyn(cp, c, "value", "scalar", ROW_SCOPE);
            this.optEnum(cp, c, "format", ENUM_FORMAT);
            this.optEnum(cp, c, "align", ENUM_COL_ALIGN);
        });
        this.actions(path, m, "on_row_click", false, ROW_SCOPE, depth, 0);
        this.emptyNode(path, m, depth, sc);
    }

    private detail(path: string, m: Obj, depth: number): void {
        this.sourceRef(path, m);
        this.optDyn(path, m, "title", "string", ROW_SCOPE);
        this.array(path, m, "fields", true, 1, MAX_DETAIL_FIELDS).forEach(
            (f, i) => {
                const fp = idxPath(`${path}/fields`, i);
                if (!isObj(f)) {
                    this.add(
                        fp,
                        IssueCodes.InvalidProp,
                        "field must be an object",
                    );
                    return;
                }
                this.checkForbiddenProps(fp, f);
                this.reqDyn(fp, f, "label", "string", NODE_SCOPE);
                this.reqDyn(fp, f, "value", "scalar", ROW_SCOPE);
                this.optEnum(fp, f, "format", ENUM_FORMAT);
            },
        );
        this.array(path, m, "actions", false, 0, MAX_CARD_ACTIONS).forEach(
            (a, i) =>
                this.buttonNode(
                    idxPath(`${path}/actions`, i),
                    a,
                    depth,
                    ROW_SCOPE,
                ),
        );
    }

    private chart(path: string, m: Obj): void {
        const variant = this.reqEnum(path, m, "variant", [
            "bar",
            "line",
            "pie",
        ]);
        this.sourceRef(path, m);
        this.reqDyn(path, m, "category", "scalar", ROW_SCOPE);
        const series = this.array(path, m, "series", true, 1, MAX_SERIES);
        if (variant === "pie" && series.length > 1)
            this.add(
                `${path}/series`,
                IssueCodes.TooMany,
                "a pie chart takes exactly one series",
            );
        series.forEach((s, i) => {
            const sp = idxPath(`${path}/series`, i);
            if (!isObj(s)) {
                this.add(
                    sp,
                    IssueCodes.InvalidProp,
                    "series must be an object",
                );
                return;
            }
            this.checkForbiddenProps(sp, s);
            this.reqDyn(sp, s, "label", "string", NODE_SCOPE);
            this.reqDyn(sp, s, "value", "number", ROW_SCOPE);
        });
    }

    private board(path: string, m: Obj, depth: number): void {
        const info = this.sourceRef(path, m);
        const field = this.fieldProp(path, m, "group_by");
        if (
            field !== null &&
            info &&
            this.refChecks() &&
            info.kind === "collection"
        ) {
            const cols = this.opts.knownCollections;
            if (
                cols &&
                hasOwn(cols, info.collection) &&
                !hasOwn(cols[info.collection].fields, field) &&
                !field.startsWith("_")
            ) {
                this.add(
                    `${path}/group_by`,
                    IssueCodes.UnknownField,
                    `field "${field}" does not exist in the collection`,
                );
            }
        }
        this.array(path, m, "columns", true, 1, MAX_BOARD_COLUMNS).forEach(
            (c, i) => {
                const cp = idxPath(`${path}/columns`, i);
                if (!isObj(c)) {
                    this.add(
                        cp,
                        IssueCodes.InvalidProp,
                        "column must be an object",
                    );
                    return;
                }
                this.checkForbiddenProps(cp, c);
                if (!hasOwn(c, "value"))
                    this.add(
                        `${cp}/value`,
                        IssueCodes.MissingProp,
                        "value is required",
                    );
                else if (isObj(c.value))
                    this.add(
                        `${cp}/value`,
                        IssueCodes.InvalidProp,
                        "board column value must be a literal",
                    );
                else this.dyn(`${cp}/value`, c.value, "scalar", NODE_SCOPE);
                this.reqDyn(cp, c, "label", "string", NODE_SCOPE);
            },
        );
        const card = this.object(path, m, "card", true);
        if (card) {
            const cp = `${path}/card`;
            this.reqDyn(cp, card, "title", "string", ROW_SCOPE);
            this.optDyn(cp, card, "subtitle", "string", ROW_SCOPE);
            this.badgeSpec(cp, card, "badge", ROW_SCOPE);
        }
        this.actions(path, m, "on_move", false, ROW_SCOPE, depth, 0);
    }

    private timeline(path: string, m: Obj, depth: number, sc: Scope): void {
        this.sourceRef(path, m);
        const it = this.object(path, m, "item", true);
        if (it) {
            const ip = `${path}/item`;
            this.reqDyn(ip, it, "time", "scalar", ROW_SCOPE);
            this.reqDyn(ip, it, "title", "string", ROW_SCOPE);
            this.optDyn(ip, it, "body", "string", ROW_SCOPE);
            this.badgeSpec(ip, it, "badge", ROW_SCOPE);
        }
        this.emptyNode(path, m, depth, sc);
    }

    private form(path: string, m: Obj, depth: number, sc: Scope): void {
        if (!validIdent(m.id))
            this.add(
                `${path}/id`,
                IssueCodes.MissingProp,
                "a form needs an id so that submit_form can reference it",
            );
        const names = new Set<string>();
        this.array(path, m, "fields", true, 1, MAX_FORM_FIELDS).forEach(
            (f, i) => {
                const fp = idxPath(`${path}/fields`, i);
                if (!isObj(f)) {
                    this.add(
                        fp,
                        IssueCodes.InvalidProp,
                        "field must be an object",
                    );
                    return;
                }
                this.checkForbiddenProps(fp, f);
                const name = f.name;
                if (!validIdent(name) || name.includes("-"))
                    this.add(
                        `${fp}/name`,
                        IssueCodes.InvalidProp,
                        "name must be an identifier (letters, digits and _)",
                    );
                else if (names.has(name))
                    this.add(
                        `${fp}/name`,
                        IssueCodes.DuplicateID,
                        `field name "${name}" is used more than once`,
                    );
                else names.add(name);
                const ft = this.reqEnum(fp, f, "type", ENUM_FIELD_TYPE);
                this.reqDyn(fp, f, "label", "string", sc);
                this.optBool(fp, f, "required");
                this.optBool(fp, f, "readonly");
                this.optDyn(fp, f, "placeholder", "string", sc);
                this.optDyn(fp, f, "default", "scalar", sc);
                for (const k of ["min", "max"]) {
                    if (hasOwn(f, k) && typeof f[k] !== "number")
                        this.add(
                            `${fp}/${k}`,
                            IssueCodes.InvalidProp,
                            `${k} must be a number`,
                        );
                }
                if (ft === "select" || ft === "multiselect") {
                    this.array(fp, f, "options", true, 1, MAX_OPTIONS).forEach(
                        (o, j) => {
                            const op = idxPath(`${fp}/options`, j);
                            if (!isObj(o)) {
                                this.add(
                                    op,
                                    IssueCodes.InvalidProp,
                                    "option must be an object",
                                );
                                return;
                            }
                            this.checkForbiddenProps(op, o);
                            if (!hasOwn(o, "value"))
                                this.add(
                                    `${op}/value`,
                                    IssueCodes.MissingProp,
                                    "value is required",
                                );
                            else if (isObj(o.value))
                                this.add(
                                    `${op}/value`,
                                    IssueCodes.InvalidProp,
                                    "option value must be a literal",
                                );
                            else this.dyn(`${op}/value`, o.value, "scalar", sc);
                            this.reqDyn(op, o, "label", "string", sc);
                        },
                    );
                }
            },
        );
        this.optDyn(path, m, "submit_label", "string", sc);
        this.actions(path, m, "on_submit", false, sc, depth, 0);
    }

    private link(path: string, m: Obj, sc: Scope): void {
        this.reqDyn(path, m, "label", "string", sc);
        this.optBool(path, m, "external");
        const marked = m.external === true;
        if (!hasOwn(m, "url")) {
            this.add(`${path}/url`, IssueCodes.MissingProp, "url is required");
            return;
        }
        const val = m.url;
        this.dyn(`${path}/url`, val, "string", sc);
        if (typeof val === "string") {
            const c = classifyURL(val);
            if (c === "bad")
                this.add(
                    `${path}/url`,
                    IssueCodes.UnsafeURL,
                    "url must be an in-app route (/…), https://, http:// or mailto:",
                );
            else if (c === "external" && !marked) {
                this.add(
                    `${path}/external`,
                    IssueCodes.LinkUnmarked,
                    'external links must declare "external": true so that the core shows the link confirmation',
                );
            }
        } else if (isObj(val) && !marked) {
            this.add(
                `${path}/external`,
                IssueCodes.LinkUnmarked,
                'a link whose url is an expression must declare "external": true (it is always confirmed before opening)',
            );
        }
    }

    private image(path: string, m: Obj, sc: Scope): void {
        this.reqDyn(path, m, "alt", "string", sc);
        this.optEnum(path, m, "fit", ["contain", "cover"]);
        if (!hasOwn(m, "src")) {
            this.add(`${path}/src`, IssueCodes.MissingProp, "src is required");
            return;
        }
        const src = m.src;
        if (!isObj(src)) {
            this.add(
                `${path}/src`,
                IssueCodes.RemoteImage,
                "image src must be a collection attachment or an approved resource reference, never a URL",
            );
            return;
        }
        const sp = `${path}/src`;
        this.checkForbiddenProps(sp, src);
        for (const k of ["url", "href", "uri", "link"]) {
            if (hasOwn(src, k))
                this.add(
                    `${sp}/${k}`,
                    IssueCodes.RemoteImage,
                    "remote image URLs are not allowed",
                );
        }
        const kind = this.reqEnum(sp, src, "kind", ["attachment", "resource"]);
        if (kind === "attachment") {
            const name = this.collectionName(sp, src, "collection");
            const ci =
                name !== null
                    ? this.collectionInfo(`${sp}/collection`, name)
                    : null;
            const field = this.fieldProp(sp, src, "field");
            if (field !== null && ci) {
                if (!hasOwn(ci.fields, field))
                    this.add(
                        `${sp}/field`,
                        IssueCodes.UnknownField,
                        `field "${field}" does not exist in the collection`,
                    );
                else if (ci.fields[field].type !== "string")
                    this.add(
                        `${sp}/field`,
                        IssueCodes.InvalidProp,
                        "an attachment reference must be a string field",
                    );
            }
            this.reqDyn(sp, src, "record", "string", sc);
        } else if (kind === "resource") {
            const id = src.id;
            if (!validDotted(id, MAX_IDENT_LEN))
                this.add(
                    `${sp}/id`,
                    IssueCodes.InvalidProp,
                    "id must be an approved resource id",
                );
            else if (this.refChecks() && !this.resources.has(id))
                this.add(
                    `${sp}/id`,
                    IssueCodes.UnknownResource,
                    `resource "${id}" is not approved for this application`,
                );
        }
    }

    private button(path: string, m: Obj, depth: number, sc: Scope): void {
        this.reqDyn(path, m, "label", "string", sc);
        this.optEnum(path, m, "tone", ["default", "primary", "danger"]);
        this.optDyn(path, m, "disabled", "bool", sc);
        const c = this.object(path, m, "confirm", false);
        if (c) {
            this.optDyn(`${path}/confirm`, c, "title", "string", sc);
            this.reqDyn(`${path}/confirm`, c, "text", "string", sc);
        }
        this.actions(path, m, "on_click", true, sc, depth, 0);
    }

    private menu(path: string, m: Obj, depth: number, sc: Scope): void {
        this.reqDyn(path, m, "label", "string", sc);
        this.array(path, m, "items", true, 1, MAX_MENU_ITEMS).forEach(
            (it, i) => {
                const ip = idxPath(`${path}/items`, i);
                if (!isObj(it)) {
                    this.add(
                        ip,
                        IssueCodes.InvalidProp,
                        "menu item must be an object",
                    );
                    return;
                }
                this.checkForbiddenProps(ip, it);
                this.reqDyn(ip, it, "label", "string", sc);
                this.optBool(ip, it, "danger");
                this.optDyn(ip, it, "disabled", "bool", sc);
                this.actions(ip, it, "on_click", true, sc, depth, 0);
            },
        );
    }

    // ---- 动作 ----

    private actions(
        path: string,
        m: Obj,
        key: string,
        required: boolean,
        sc: Scope,
        depth: number,
        adepth: number,
    ): void {
        if (!hasOwn(m, key)) {
            if (required)
                this.add(
                    `${path}/${key}`,
                    IssueCodes.MissingProp,
                    `${key} is required`,
                );
            return;
        }
        let list = m[key];
        if (!Array.isArray(list)) {
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} must be an array of actions`,
            );
            return;
        }
        if (list.length === 0)
            this.add(
                `${path}/${key}`,
                IssueCodes.InvalidProp,
                `${key} needs at least one action`,
            );
        if (list.length > MAX_ACTIONS_PER_LIST) {
            this.add(
                `${path}/${key}`,
                IssueCodes.TooMany,
                `${key} has ${list.length} actions, limit is ${MAX_ACTIONS_PER_LIST}`,
            );
            list = list.slice(0, MAX_ACTIONS_PER_LIST);
        }
        (list as unknown[]).forEach((a, i) =>
            this.action(idxPath(`${path}/${key}`, i), a, sc, depth, adepth),
        );
    }

    private action(
        path: string,
        val: unknown,
        sc: Scope,
        depth: number,
        adepth: number,
    ): void {
        if (this.over) return;
        if (adepth > MAX_ACTION_DEPTH) {
            this.add(
                path,
                IssueCodes.TooDeep,
                `action chaining exceeds ${MAX_ACTION_DEPTH} levels`,
            );
            return;
        }
        this.nodes++;
        if (this.nodes > this.maxNodes) {
            this.add(
                path,
                IssueCodes.TooManyNodes,
                `document exceeds ${this.maxNodes} nodes and actions`,
            );
            this.over = true;
            return;
        }
        if (!isObj(val)) {
            this.add(path, IssueCodes.InvalidProp, "action must be an object");
            return;
        }
        const m = val;
        this.checkForbiddenProps(path, m);
        if (!hasOwn(m, "type")) {
            this.add(
                `${path}/type`,
                IssueCodes.MissingProp,
                "type is required",
            );
            return;
        }
        const t = typeof m.type === "string" ? m.type : "";
        switch (t) {
            case "navigate": {
                if (!hasOwn(m, "to")) {
                    this.add(
                        `${path}/to`,
                        IssueCodes.MissingProp,
                        "to is required",
                    );
                    return;
                }
                this.dyn(`${path}/to`, m.to, "string", sc);
                if (typeof m.to === "string" && classifyURL(m.to) !== "route") {
                    this.add(
                        `${path}/to`,
                        IssueCodes.UnsafeURL,
                        "navigate only targets in-app routes starting with a single '/'; use a link node for external addresses",
                    );
                }
                break;
            }
            case "open_dialog":
                this.optDyn(path, m, "title", "string", sc);
                this.optEnum(path, m, "size", ["sm", "md", "lg"]);
                this.reqNode(path, m, "content", depth, sc);
                break;
            case "submit_form":
                this.submitForm(path, m, sc, depth, adepth);
                break;
            case "invoke":
                this.invoke(path, m, sc, depth, adepth);
                break;
            case "notify":
                this.reqDyn(path, m, "message", "string", sc);
                this.optEnum(path, m, "tone", ENUM_TONE);
                break;
            case "set_state":
                this.stateKeyProp(path, m, "key");
                if (!hasOwn(m, "key"))
                    this.add(
                        `${path}/key`,
                        IssueCodes.MissingProp,
                        "key is required",
                    );
                this.reqDyn(path, m, "value", "scalar", sc);
                break;
            case "open_composer":
                for (const k of sortedKeys(m)) {
                    if (FORBIDDEN_COMPOSER_PROPS.has(k)) {
                        this.add(
                            `${path}/${esc(k)}`,
                            IssueCodes.ForbiddenProp,
                            `open_composer only pre-fills a draft; it never sends mail ("${k}" is not allowed)`,
                        );
                    }
                }
                for (const k of ["to", "cc", "bcc", "subject", "body"])
                    this.optDyn(path, m, k, "string", sc);
                break;
            default:
                this.add(
                    `${path}/type`,
                    IssueCodes.UnknownAction,
                    `action type "${t}" is not supported by DSL v${CURRENT_DSL}`,
                );
        }
    }

    private submitForm(
        path: string,
        m: Obj,
        sc: Scope,
        depth: number,
        adepth: number,
    ): void {
        let formFields: Set<string> | null = null;
        if (hasOwn(m, "form")) {
            const s = m.form;
            if (!validIdent(s)) {
                this.add(
                    `${path}/form`,
                    IssueCodes.InvalidProp,
                    "form must reference a form node id",
                );
            } else {
                const fi = this.forms.get(s);
                if (!fi)
                    this.add(
                        `${path}/form`,
                        IssueCodes.UnknownForm,
                        `form "${s}" is not defined in this document`,
                    );
                else formFields = fi;
            }
        }
        let values = this.object(path, m, "values", false);
        if (values && Object.keys(values).length > MAX_PARAMS * 4) {
            this.add(
                `${path}/values`,
                IssueCodes.TooMany,
                `values has ${Object.keys(values).length} entries, limit is ${MAX_PARAMS * 4}`,
            );
            values = null;
        }
        const valueKeys = values ? sortedKeys(values) : [];
        // 删除集合记录不携带数据（只靠 target.id 定位），是唯一不需要 form / values 的写法。
        const tgt = m.target;
        const deletesRecord =
            isObj(tgt) && tgt.kind === "collection" && tgt.mode === "delete";
        if (!hasOwn(m, "form") && valueKeys.length === 0 && !deletesRecord)
            this.add(
                path,
                IssueCodes.MissingProp,
                "submit_form needs a form reference or values",
            );

        const target = this.object(path, m, "target", true);
        if (target) {
            const tp = `${path}/target`;
            const kind = this.reqEnum(tp, target, "kind", [
                "collection",
                "provider",
            ]);
            if (kind === "collection") {
                const mode = this.reqEnum(tp, target, "mode", [
                    "create",
                    "update",
                    "delete",
                ]);
                if (mode === "update" || mode === "delete")
                    this.reqDyn(tp, target, "id", "string", sc);
                const name = this.collectionName(tp, target, "collection");
                if (name !== null) {
                    const ci = this.collectionInfo(`${tp}/collection`, name);
                    if (ci) {
                        if (formFields) {
                            for (const f of [...formFields].sort()) {
                                if (!hasOwn(ci.fields, f))
                                    this.add(
                                        `${path}/form`,
                                        IssueCodes.UnknownField,
                                        `form field "${f}" does not exist in collection "${name}"`,
                                    );
                            }
                        }
                        for (const k of valueKeys) {
                            if (!hasOwn(ci.fields, k))
                                this.add(
                                    `${path}/values/${esc(k)}`,
                                    IssueCodes.UnknownField,
                                    `field "${k}" does not exist in collection "${name}"`,
                                );
                        }
                    }
                }
            } else if (kind === "provider") {
                this.providerTarget(tp, target, "contract", "op");
            }
        }
        if (values) {
            for (const k of valueKeys) {
                if (!validFieldName(k)) {
                    this.add(
                        `${path}/values/${esc(k)}`,
                        IssueCodes.InvalidProp,
                        `value name "${k}" is not valid`,
                    );
                    continue;
                }
                this.dyn(`${path}/values/${k}`, values[k], "scalar", sc);
            }
        }
        this.actions(path, m, "then", false, sc, depth, adepth + 1);
    }

    private invoke(
        path: string,
        m: Obj,
        sc: Scope,
        depth: number,
        adepth: number,
    ): void {
        const kind = this.reqEnum(path, m, "target", ["export", "ui_action"]);
        if (!hasOwn(m, "name")) {
            this.add(
                `${path}/name`,
                IssueCodes.MissingProp,
                "name is required",
            );
        } else if (!validDotted(m.name, MAX_IDENT_LEN)) {
            this.add(
                `${path}/name`,
                IssueCodes.InvalidProp,
                "name must be an export or ui action name",
            );
        } else if (this.refChecks()) {
            const name = m.name;
            if (kind === "export" && !this.exportsSet.has(name))
                this.add(
                    `${path}/name`,
                    IssueCodes.UnknownInvoke,
                    `export "${name}" is not declared by this application`,
                );
            else if (kind === "ui_action" && !this.uiActions.has(name)) {
                this.add(
                    `${path}/name`,
                    IssueCodes.UnknownInvoke,
                    `ui action "${name}" is not declared by this application`,
                );
            }
        }
        this.paramMap(path, m, "params", sc);
        this.actions(path, m, "then", false, sc, depth, adepth + 1);
    }
}
