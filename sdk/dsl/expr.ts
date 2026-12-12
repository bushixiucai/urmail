/**
 * 受限表达式（设计 §5.6「交互」）的 TypeScript 实现。
 *
 * 与 Go 实现（internal/domain/dsl/expr_*.go）逐字等价，二者共用 fixtures/expressions.json。
 * 语法只有函数调用与路径取值：没有运算符、循环、递归、赋值与任意标识符调用；
 * 解析是手写的递归下降（不使用正则），长度、深度、节点数、参数数与结果体积都有硬上限。
 */

// ---- 上限 ----
export const MAX_EXPR_BYTES = 2048;
export const MAX_EXPR_DEPTH = 8;
export const MAX_EXPR_NODES = 128;
export const MAX_EXPR_ARGS = 8;
export const MAX_EXPR_PATH_SEGMENTS = 8;
export const MAX_EXPR_STEPS = 1000;
export const MAX_EXPR_STRING_BYTES = 4096;
export const MAX_EXPR_INDEX = 9999;
const MAX_NUMBER_LITERAL_LEN = 20;
const MAX_SAFE_NUMBER = 1e15;

/** 表达式错误码（与 Go 一致）。 */
export const ExprErrorCodes = {
    Syntax: "EXPR_SYNTAX",
    TooLong: "EXPR_TOO_LONG",
    TooDeep: "EXPR_TOO_DEEP",
    TooComplex: "EXPR_TOO_COMPLEX",
    UnknownFunction: "EXPR_UNKNOWN_FUNCTION",
    Arity: "EXPR_ARITY",
    UnknownRoot: "EXPR_UNKNOWN_ROOT",
    ForbiddenKey: "EXPR_FORBIDDEN_KEY",
    Type: "EXPR_TYPE",
    Range: "EXPR_RANGE",
    DivZero: "EXPR_DIV_ZERO",
    InvalidDate: "EXPR_INVALID_DATE",
    ResultTooLarge: "EXPR_RESULT_TOO_LARGE",
} as const;

export type ExprErrorCode =
    (typeof ExprErrorCodes)[keyof typeof ExprErrorCodes];

export class ExprError extends Error {
    readonly code: ExprErrorCode;
    readonly pos: number;
    constructor(code: ExprErrorCode, pos: number, message: string) {
        super(`${code}: ${message}`);
        this.name = "ExprError";
        this.code = code;
        this.pos = pos;
    }
    /** 不含错误码前缀的说明文字。 */
    get detail(): string {
        return this.message.slice(this.code.length + 2);
    }
}

/** 表达式可访问的作用域根（白名单）。`$` 是作用域整体的别名。 */
export const EXPR_ROOTS = [
    "state",
    "row",
    "input",
    "user",
    "data",
    "ctx",
] as const;
export type ExprRoot = (typeof EXPR_ROOTS)[number];
const ROOT_SET = new Set<string>(EXPR_ROOTS);

/** 表达式值：JSON 形态。 */
export type ExprValue =
    | null
    | boolean
    | number
    | string
    | ExprValue[]
    | { [key: string]: ExprValue };

// ---- 字符辅助（按 Unicode 码点，与 Go 的 rune 一致） ----

export function utf8Len(s: string): number {
    let n = 0;
    for (let i = 0; i < s.length; i++) {
        const c = s.charCodeAt(i);
        if (c < 0x80) n += 1;
        else if (c < 0x800) n += 2;
        else if (
            c >= 0xd800 &&
            c <= 0xdbff &&
            i + 1 < s.length &&
            s.charCodeAt(i + 1) >= 0xdc00 &&
            s.charCodeAt(i + 1) <= 0xdfff
        ) {
            n += 4;
            i++;
        } else n += 3;
    }
    return n;
}

function isIdentStart(c: string): boolean {
    return c === "_" || (c >= "a" && c <= "z") || (c >= "A" && c <= "Z");
}
function isDigit(c: string): boolean {
    return c >= "0" && c <= "9";
}
function isIdentPart(c: string): boolean {
    return isIdentStart(c) || isDigit(c);
}

/** 判断键名是否会引发原型污染，或带双下划线前缀。 */
export function isForbiddenKey(k: string): boolean {
    return (
        k === "__proto__" ||
        k === "constructor" ||
        k === "prototype" ||
        k.startsWith("__")
    );
}

// ---- 词法 ----

type TokKind = "eof" | "ident" | "number" | "string" | "punct";
interface Token {
    kind: TokKind;
    text: string;
    pos: number;
}

function lex(src: string): Token[] {
    const toks: Token[] = [];
    const rs = Array.from(src);
    let i = 0;
    while (i < rs.length) {
        const r = rs[i];
        if (r === " " || r === "\t" || r === "\n" || r === "\r") {
            i++;
        } else if ("(),.[]".includes(r)) {
            toks.push({ kind: "punct", text: r, pos: i });
            i++;
        } else if (r === "$") {
            toks.push({ kind: "ident", text: "$", pos: i });
            i++;
        } else if (isIdentStart(r)) {
            let j = i;
            while (j < rs.length && isIdentPart(rs[j])) j++;
            toks.push({ kind: "ident", text: rs.slice(i, j).join(""), pos: i });
            i = j;
        } else if (
            isDigit(r) ||
            (r === "-" && i + 1 < rs.length && isDigit(rs[i + 1]))
        ) {
            let j = i;
            if (r === "-") j++;
            while (j < rs.length && isDigit(rs[j])) j++;
            if (
                j < rs.length &&
                rs[j] === "." &&
                j + 1 < rs.length &&
                isDigit(rs[j + 1])
            ) {
                j++;
                while (j < rs.length && isDigit(rs[j])) j++;
            }
            if (j - i > MAX_NUMBER_LITERAL_LEN)
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    i,
                    "number literal is too long",
                );
            toks.push({
                kind: "number",
                text: rs.slice(i, j).join(""),
                pos: i,
            });
            i = j;
        } else if (r === "'" || r === '"') {
            const quote = r;
            let out = "";
            let j = i + 1;
            let closed = false;
            while (j < rs.length) {
                const c = rs[j];
                if (c === quote) {
                    closed = true;
                    j++;
                    break;
                }
                const code = c.codePointAt(0) as number;
                if (code < 0x20 || code === 0x7f)
                    throw new ExprError(
                        ExprErrorCodes.Syntax,
                        j,
                        "control character in string literal",
                    );
                if (c === "\\") {
                    j++;
                    if (j >= rs.length) break;
                    const e = rs[j];
                    if (e === "\\" || e === "'" || e === '"') out += e;
                    else if (e === "n") out += "\n";
                    else if (e === "t") out += "\t";
                    else
                        throw new ExprError(
                            ExprErrorCodes.Syntax,
                            j,
                            "unsupported escape sequence",
                        );
                    j++;
                    continue;
                }
                out += c;
                j++;
            }
            if (!closed)
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    i,
                    "unterminated string literal",
                );
            if (utf8Len(out) > MAX_EXPR_STRING_BYTES) {
                throw new ExprError(
                    ExprErrorCodes.ResultTooLarge,
                    i,
                    `string literal exceeds ${MAX_EXPR_STRING_BYTES} bytes`,
                );
            }
            toks.push({ kind: "string", text: out, pos: i });
            i = j;
        } else {
            throw new ExprError(
                ExprErrorCodes.Syntax,
                i,
                `unexpected character ${JSON.stringify(r)}`,
            );
        }
    }
    toks.push({ kind: "eof", text: "", pos: rs.length });
    return toks;
}

// ---- AST 与语法分析 ----

interface PathSeg {
    key: string;
    idx: number;
    isIdx: boolean;
}

type ExprNode =
    | { kind: "lit"; lit: null | boolean | number | string; pos: number }
    | { kind: "path"; root: string; segs: PathSeg[]; pos: number }
    | { kind: "call"; fn: string; args: ExprNode[]; pos: number };

interface FuncSpec {
    min: number;
    max: number;
    lazy: boolean;
    fn: (
        e: Evaluator,
        n: Extract<ExprNode, { kind: "call" }>,
        args: ExprValue[],
    ) => ExprValue;
}

class Parser {
    private i = 0;
    private nodes = 0;
    constructor(private readonly toks: Token[]) {}

    peek(): Token {
        return this.toks[this.i];
    }
    next(): Token {
        const t = this.toks[this.i];
        if (t.kind !== "eof") this.i++;
        return t;
    }
    expectPunct(s: string): void {
        const t = this.next();
        if (t.kind !== "punct" || t.text !== s)
            throw new ExprError(
                ExprErrorCodes.Syntax,
                t.pos,
                `expected "${s}"`,
            );
    }
    bump(pos: number): void {
        this.nodes++;
        if (this.nodes > MAX_EXPR_NODES)
            throw new ExprError(
                ExprErrorCodes.TooComplex,
                pos,
                `expression exceeds ${MAX_EXPR_NODES} nodes`,
            );
    }

    parseValue(depth: number): ExprNode {
        if (depth > MAX_EXPR_DEPTH)
            throw new ExprError(
                ExprErrorCodes.TooDeep,
                this.peek().pos,
                `expression nesting exceeds ${MAX_EXPR_DEPTH}`,
            );
        const t = this.next();
        this.bump(t.pos);
        switch (t.kind) {
            case "number": {
                const f = Number(t.text);
                if (!Number.isFinite(f))
                    throw new ExprError(
                        ExprErrorCodes.Syntax,
                        t.pos,
                        `invalid number "${t.text}"`,
                    );
                return { kind: "lit", lit: f === 0 ? 0 : f, pos: t.pos };
            }
            case "string":
                return { kind: "lit", lit: t.text, pos: t.pos };
            case "ident":
                return this.parseIdent(t, depth);
            case "eof":
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    t.pos,
                    "unexpected end of expression",
                );
            default:
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    t.pos,
                    `unexpected token "${t.text}"`,
                );
        }
    }

    private parseIdent(t: Token, depth: number): ExprNode {
        const nt = this.peek();
        if (nt.kind === "punct" && nt.text === "(")
            return this.parseCall(t, depth);
        if (t.text === "true") return { kind: "lit", lit: true, pos: t.pos };
        if (t.text === "false") return { kind: "lit", lit: false, pos: t.pos };
        if (t.text === "null") return { kind: "lit", lit: null, pos: t.pos };
        let root = t.text;
        if (root === "$") {
            const d = this.next();
            if (d.kind !== "punct" || d.text !== ".")
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    t.pos,
                    "'$' must be followed by '.<root>'",
                );
            const r = this.next();
            if (r.kind !== "ident")
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    r.pos,
                    "expected a root name after '$.'",
                );
            root = r.text;
        }
        if (!ROOT_SET.has(root)) {
            throw new ExprError(
                ExprErrorCodes.UnknownRoot,
                t.pos,
                `unknown identifier "${root}" (allowed roots: state, row, input, user, data, ctx)`,
            );
        }
        const segs: PathSeg[] = [];
        for (;;) {
            const p = this.peek();
            if (p.kind !== "punct") break;
            if (p.text === ".") {
                this.next();
                const name = this.next();
                if (name.kind !== "ident" || name.text === "$")
                    throw new ExprError(
                        ExprErrorCodes.Syntax,
                        name.pos,
                        "expected a property name after '.'",
                    );
                checkKey(name.text, name.pos);
                segs.push({ key: name.text, idx: 0, isIdx: false });
            } else if (p.text === "[") {
                this.next();
                const it = this.next();
                if (it.kind === "number") {
                    if (
                        !/^[0-9]{1,5}$/.test(it.text) ||
                        Number(it.text) > MAX_EXPR_INDEX
                    ) {
                        throw new ExprError(
                            ExprErrorCodes.Syntax,
                            it.pos,
                            `index must be an integer in 0..${MAX_EXPR_INDEX}`,
                        );
                    }
                    segs.push({ key: "", idx: Number(it.text), isIdx: true });
                } else if (it.kind === "string") {
                    checkKey(it.text, it.pos);
                    segs.push({ key: it.text, idx: 0, isIdx: false });
                } else {
                    throw new ExprError(
                        ExprErrorCodes.Syntax,
                        it.pos,
                        "expected an index or a quoted key inside []",
                    );
                }
                this.expectPunct("]");
            } else {
                break;
            }
            if (segs.length > MAX_EXPR_PATH_SEGMENTS) {
                throw new ExprError(
                    ExprErrorCodes.TooComplex,
                    t.pos,
                    `path exceeds ${MAX_EXPR_PATH_SEGMENTS} segments`,
                );
            }
            this.bump(t.pos);
        }
        return { kind: "path", root, segs, pos: t.pos };
    }

    private parseCall(name: Token, depth: number): ExprNode {
        if (!Object.prototype.hasOwnProperty.call(FUNCS, name.text)) {
            throw new ExprError(
                ExprErrorCodes.UnknownFunction,
                name.pos,
                `unknown function "${name.text}"`,
            );
        }
        const spec = FUNCS[name.text];
        this.next(); // (
        const args: ExprNode[] = [];
        const nt = this.peek();
        if (nt.kind === "punct" && nt.text === ")") {
            this.next();
        } else {
            for (;;) {
                args.push(this.parseValue(depth + 1));
                if (args.length > MAX_EXPR_ARGS) {
                    throw new ExprError(
                        ExprErrorCodes.Arity,
                        name.pos,
                        `${name.text} accepts at most ${MAX_EXPR_ARGS} arguments`,
                    );
                }
                const t = this.next();
                if (t.kind === "punct" && t.text === ",") continue;
                if (t.kind === "punct" && t.text === ")") break;
                throw new ExprError(
                    ExprErrorCodes.Syntax,
                    t.pos,
                    "expected ',' or ')'",
                );
            }
        }
        if (args.length < spec.min || args.length > spec.max) {
            const want =
                spec.min === spec.max
                    ? String(spec.min)
                    : `${spec.min}-${spec.max}`;
            throw new ExprError(
                ExprErrorCodes.Arity,
                name.pos,
                `${name.text} expects ${want} argument(s), got ${args.length}`,
            );
        }
        return { kind: "call", fn: name.text, args, pos: name.pos };
    }
}

function checkKey(k: string, pos: number): void {
    if (k === "" || isForbiddenKey(k))
        throw new ExprError(
            ExprErrorCodes.ForbiddenKey,
            pos,
            `key "${k}" is not allowed`,
        );
}

function parseExpr(src: string): ExprNode {
    if (typeof src !== "string")
        throw new ExprError(
            ExprErrorCodes.Syntax,
            0,
            "expression must be a string",
        );
    if (utf8Len(src) > MAX_EXPR_BYTES)
        throw new ExprError(
            ExprErrorCodes.TooLong,
            0,
            `expression exceeds ${MAX_EXPR_BYTES} bytes`,
        );
    if (src.trim() === "")
        throw new ExprError(ExprErrorCodes.Syntax, 0, "expression is empty");
    const p = new Parser(lex(src));
    const n = p.parseValue(1);
    const t = p.peek();
    if (t.kind !== "eof")
        throw new ExprError(
            ExprErrorCodes.Syntax,
            t.pos,
            `unexpected token "${t.text}"`,
        );
    return n;
}

/** 表达式引用的一个路径：作用域根与首个键段（下标或无则为空串）。 */
export interface ExprRef {
    root: string;
    first: string;
}

/** 解析并收集表达式引用的路径；表达式不合法时抛 ExprError。校验器用它检查 state.<k> / data.<source>。 */
export function exprRefs(src: string): ExprRef[] {
    const out: ExprRef[] = [];
    const walk = (n: ExprNode): void => {
        if (n.kind === "path")
            out.push({
                root: n.root,
                first:
                    n.segs.length > 0 && !n.segs[0].isIdx ? n.segs[0].key : "",
            });
        else if (n.kind === "call") n.args.forEach(walk);
    };
    walk(parseExpr(src));
    return out;
}

/** 静态校验表达式（语法、已知函数与参数个数、作用域根、规模上限）；合法返回 null。运行期错误（类型、除零等）不在此报告。 */
export function validateExpr(src: string): ExprError | null {
    try {
        parseExpr(src);
        return null;
    } catch (e) {
        if (e instanceof ExprError) return e;
        throw e;
    }
}

// ---- 求值 ----

export interface EvalOptions {
    /** now() 使用的时间（Date 或 epoch 毫秒）；缺省取系统时钟。 */
    now?: Date | number;
}

/**
 * 在作用域内求值表达式；失败抛 ExprError。
 * scope 的根键必须是白名单之一（state、row、input、user、data、ctx），其它键被忽略；路径缺失一律得到 null。
 */
export function evalExpr(
    src: string,
    scope: Record<string, unknown>,
    opts: EvalOptions = {},
): ExprValue {
    const n = parseExpr(src);
    const nowMs =
        opts.now === undefined
            ? Date.now()
            : typeof opts.now === "number"
              ? opts.now
              : opts.now.getTime();
    return new Evaluator(scope, nowMs).eval(n);
}

/** 返回 err 的表达式错误码；不是 ExprError 时返回空串。 */
export function exprErrorCode(err: unknown): string {
    return err instanceof ExprError ? err.code : "";
}

const hasOwn = (o: object, k: string): boolean =>
    Object.prototype.hasOwnProperty.call(o, k);

function normalize(v: unknown, pos: number): ExprValue {
    if (v === null || v === undefined) return null;
    switch (typeof v) {
        case "boolean":
        case "string":
            return v;
        case "number":
            if (!Number.isFinite(v))
                throw new ExprError(
                    ExprErrorCodes.Range,
                    pos,
                    "non-finite number",
                );
            return v === 0 ? 0 : v;
        case "object": {
            if (Array.isArray(v)) return v as ExprValue[];
            const proto = Object.getPrototypeOf(v);
            if (proto === Object.prototype || proto === null)
                return v as { [key: string]: ExprValue };
            throw new ExprError(
                ExprErrorCodes.Type,
                pos,
                "unsupported value type in scope",
            );
        }
        default:
            throw new ExprError(
                ExprErrorCodes.Type,
                pos,
                `unsupported value type ${typeof v} in scope`,
            );
    }
}

type CallNode = Extract<ExprNode, { kind: "call" }>;

class Evaluator {
    private steps = 0;
    constructor(
        private readonly scope: Record<string, unknown>,
        readonly nowMs: number,
    ) {}

    eval(n: ExprNode): ExprValue {
        this.steps++;
        if (this.steps > MAX_EXPR_STEPS)
            throw new ExprError(
                ExprErrorCodes.TooComplex,
                n.pos,
                `evaluation exceeds ${MAX_EXPR_STEPS} steps`,
            );
        if (n.kind === "lit") return n.lit;
        if (n.kind === "path") return this.path(n);
        return this.call(n);
    }

    private path(n: Extract<ExprNode, { kind: "path" }>): ExprValue {
        if (!ROOT_SET.has(n.root))
            throw new ExprError(
                ExprErrorCodes.UnknownRoot,
                n.pos,
                `unknown root "${n.root}"`,
            );
        if (!hasOwn(this.scope, n.root)) return null;
        let cur = normalize(this.scope[n.root], n.pos);
        for (const s of n.segs) {
            if (Array.isArray(cur)) {
                if (!s.isIdx || s.idx >= cur.length) return null;
                cur = normalize(cur[s.idx], n.pos);
            } else if (cur !== null && typeof cur === "object") {
                if (s.isIdx || !hasOwn(cur, s.key)) return null;
                cur = normalize((cur as Record<string, unknown>)[s.key], n.pos);
            } else {
                return null;
            }
        }
        return cur;
    }

    private call(n: CallNode): ExprValue {
        const spec = FUNCS[n.fn];
        if (spec.lazy) return spec.fn(this, n, []);
        return spec.fn(
            this,
            n,
            n.args.map((a) => this.eval(a)),
        );
    }
}

// ---- 类型辅助 ----

function typeName(v: ExprValue): string {
    if (v === null) return "null";
    if (Array.isArray(v)) return "array";
    return typeof v === "object" ? "object" : typeof v;
}

function isScalar(v: ExprValue): boolean {
    return (
        v === null ||
        typeof v === "boolean" ||
        typeof v === "number" ||
        typeof v === "string"
    );
}

function truthy(v: ExprValue): boolean {
    if (v === null) return false;
    switch (typeof v) {
        case "boolean":
            return v;
        case "number":
            return v !== 0;
        case "string":
            return v !== "";
        default:
            return Array.isArray(v) ? v.length > 0 : Object.keys(v).length > 0;
    }
}

const typeErr = (n: CallNode, msg: string): ExprError =>
    new ExprError(ExprErrorCodes.Type, n.pos, msg);

function stringArg(n: CallNode, name: string, v: ExprValue): string {
    if (v === null) return "";
    if (typeof v === "string") return v;
    throw typeErr(n, `${name} expects a string, got ${typeName(v)}`);
}

function numberArg(n: CallNode, name: string, v: ExprValue): number {
    if (typeof v === "number") return v;
    throw typeErr(n, `${name} expects a number, got ${typeName(v)}`);
}

function compareCodePoints(a: string, b: string): number {
    let i = 0;
    let j = 0;
    while (i < a.length && j < b.length) {
        const ca = a.codePointAt(i) as number;
        const cb = b.codePointAt(j) as number;
        if (ca !== cb) return ca < cb ? -1 : 1;
        i += ca > 0xffff ? 2 : 1;
        j += cb > 0xffff ? 2 : 1;
    }
    if (i < a.length) return 1;
    if (j < b.length) return -1;
    return 0;
}

function scalarEq(a: ExprValue, b: ExprValue): boolean {
    return a === b && (a === null || typeof a !== "object");
}

// ---- 函数表 ----

const fnCmp =
    (op: "lt" | "lte" | "gt" | "gte") =>
    (_e: Evaluator, n: CallNode, a: ExprValue[]): ExprValue => {
        if (a[0] === null || a[1] === null) return false;
        let c: number;
        if (typeof a[0] === "number") {
            if (typeof a[1] !== "number")
                throw typeErr(
                    n,
                    `${op} cannot compare number with ${typeName(a[1])}`,
                );
            c = a[0] < a[1] ? -1 : a[0] > a[1] ? 1 : 0;
        } else if (typeof a[0] === "string") {
            if (typeof a[1] !== "string")
                throw typeErr(
                    n,
                    `${op} cannot compare string with ${typeName(a[1])}`,
                );
            c = compareCodePoints(a[0], a[1]);
        } else {
            throw typeErr(n, `${op} compares numbers or strings only`);
        }
        return op === "lt"
            ? c < 0
            : op === "lte"
              ? c <= 0
              : op === "gt"
                ? c > 0
                : c >= 0;
    };

function numToString(n: CallNode, f: number): string {
    if (f === 0) return "0";
    const a = Math.abs(f);
    if (a >= MAX_SAFE_NUMBER || a < 1e-6) {
        throw new ExprError(
            ExprErrorCodes.Range,
            n.pos,
            "number cannot be converted to text (|n| must be below 1e15 and, if non-zero, at least 1e-6)",
        );
    }
    return String(f);
}

function toText(n: CallNode, v: ExprValue): string {
    if (v === null) return "";
    if (typeof v === "string") return v;
    if (typeof v === "boolean") return v ? "true" : "false";
    if (typeof v === "number") return numToString(n, v);
    throw typeErr(n, `concat accepts scalars only, got ${typeName(v)}`);
}

export function asciiMap(s: string, upper: boolean): string {
    let out = "";
    for (let i = 0; i < s.length; i++) {
        const c = s.charCodeAt(i);
        if (upper && c >= 97 && c <= 122) out += String.fromCharCode(c - 32);
        else if (!upper && c >= 65 && c <= 90)
            out += String.fromCharCode(c + 32);
        else out += s[i];
    }
    return out;
}

function isAsciiSpace(c: string): boolean {
    return c === " " || c === "\t" || c === "\n" || c === "\r";
}

function codePointLen(s: string): number {
    let n = 0;
    for (let i = 0; i < s.length; i++) {
        const c = s.charCodeAt(i);
        if (
            c >= 0xd800 &&
            c <= 0xdbff &&
            i + 1 < s.length &&
            s.charCodeAt(i + 1) >= 0xdc00 &&
            s.charCodeAt(i + 1) <= 0xdfff
        )
            i++;
        n++;
    }
    return n;
}

const fnArith =
    (op: "add" | "sub" | "mul" | "div") =>
    (_e: Evaluator, n: CallNode, a: ExprValue[]): ExprValue => {
        const x = numberArg(n, op, a[0]);
        const y = numberArg(n, op, a[1]);
        let r: number;
        if (op === "add") r = x + y;
        else if (op === "sub") r = x - y;
        else if (op === "mul") r = x * y;
        else {
            if (y === 0)
                throw new ExprError(
                    ExprErrorCodes.DivZero,
                    n.pos,
                    "division by zero",
                );
            r = x / y;
        }
        if (!Number.isFinite(r) || Math.abs(r) >= MAX_SAFE_NUMBER)
            throw new ExprError(
                ExprErrorCodes.Range,
                n.pos,
                "numeric result is out of range",
            );
        return r === 0 ? 0 : r;
    };

const FUNCS: Record<string, FuncSpec> = {
    eq: {
        min: 2,
        max: 2,
        lazy: false,
        fn: (_e, n, a) => {
            if (!isScalar(a[0]) || !isScalar(a[1]))
                throw typeErr(n, "eq compares scalars and null only");
            return scalarEq(a[0], a[1]);
        },
    },
    ne: {
        min: 2,
        max: 2,
        lazy: false,
        fn: (_e, n, a) => {
            if (!isScalar(a[0]) || !isScalar(a[1]))
                throw typeErr(n, "ne compares scalars and null only");
            return !scalarEq(a[0], a[1]);
        },
    },
    lt: { min: 2, max: 2, lazy: false, fn: fnCmp("lt") },
    lte: { min: 2, max: 2, lazy: false, fn: fnCmp("lte") },
    gt: { min: 2, max: 2, lazy: false, fn: fnCmp("gt") },
    gte: { min: 2, max: 2, lazy: false, fn: fnCmp("gte") },
    and: {
        min: 2,
        max: MAX_EXPR_ARGS,
        lazy: true,
        fn: (e, n) => {
            for (const a of n.args) if (!truthy(e.eval(a))) return false;
            return true;
        },
    },
    or: {
        min: 2,
        max: MAX_EXPR_ARGS,
        lazy: true,
        fn: (e, n) => {
            for (const a of n.args) if (truthy(e.eval(a))) return true;
            return false;
        },
    },
    not: { min: 1, max: 1, lazy: false, fn: (_e, _n, a) => !truthy(a[0]) },
    if: {
        min: 3,
        max: 3,
        lazy: true,
        fn: (e, n) =>
            truthy(e.eval(n.args[0])) ? e.eval(n.args[1]) : e.eval(n.args[2]),
    },
    coalesce: {
        min: 2,
        max: MAX_EXPR_ARGS,
        lazy: true,
        fn: (e, n) => {
            let last: ExprValue = null;
            for (const a of n.args) {
                const v = e.eval(a);
                if (v !== null) return v;
                last = v;
            }
            return last;
        },
    },
    concat: {
        min: 1,
        max: MAX_EXPR_ARGS,
        lazy: false,
        fn: (_e, n, a) => {
            let out = "";
            for (const v of a) {
                out += toText(n, v);
                if (utf8Len(out) > MAX_EXPR_STRING_BYTES) {
                    throw new ExprError(
                        ExprErrorCodes.ResultTooLarge,
                        n.pos,
                        `string result exceeds ${MAX_EXPR_STRING_BYTES} bytes`,
                    );
                }
            }
            return out;
        },
    },
    upper: {
        min: 1,
        max: 1,
        lazy: false,
        fn: (_e, n, a) => asciiMap(stringArg(n, "upper", a[0]), true),
    },
    lower: {
        min: 1,
        max: 1,
        lazy: false,
        fn: (_e, n, a) => asciiMap(stringArg(n, "lower", a[0]), false),
    },
    trim: {
        min: 1,
        max: 1,
        lazy: false,
        fn: (_e, n, a) => {
            const s = stringArg(n, "trim", a[0]);
            let i = 0;
            let j = s.length;
            while (i < j && isAsciiSpace(s[i])) i++;
            while (j > i && isAsciiSpace(s[j - 1])) j--;
            return s.slice(i, j);
        },
    },
    len: {
        min: 1,
        max: 1,
        lazy: false,
        fn: (_e, n, a) => {
            const v = a[0];
            if (v === null) return 0;
            if (typeof v === "string") return codePointLen(v);
            if (Array.isArray(v)) return v.length;
            if (typeof v === "object") return Object.keys(v).length;
            throw typeErr(
                n,
                `len expects a string, array, object or null, got ${typeName(v)}`,
            );
        },
    },
    contains: {
        min: 2,
        max: 2,
        lazy: false,
        fn: (_e, n, a) => {
            const h = a[0];
            if (h === null) return false;
            if (typeof h === "string") {
                if (typeof a[1] === "string") return h.includes(a[1]);
                if (a[1] === null) return false;
                throw typeErr(
                    n,
                    `contains on a string expects a string needle, got ${typeName(a[1])}`,
                );
            }
            if (Array.isArray(h)) {
                if (!isScalar(a[1]))
                    throw typeErr(
                        n,
                        "contains on an array expects a scalar needle",
                    );
                return h.some((it) => scalarEq(normalizeScalar(it), a[1]));
            }
            throw typeErr(
                n,
                `contains expects a string, array or null, got ${typeName(h)}`,
            );
        },
    },
    starts_with: {
        min: 2,
        max: 2,
        lazy: false,
        fn: (_e, n, a) =>
            stringArg(n, "starts_with", a[0]).startsWith(
                stringArg(n, "starts_with", a[1]),
            ),
    },
    is_empty: {
        min: 1,
        max: 1,
        lazy: false,
        fn: (_e, _n, a) => {
            const v = a[0];
            if (v === null) return true;
            if (typeof v === "string") return v === "";
            if (Array.isArray(v)) return v.length === 0;
            if (typeof v === "object") return Object.keys(v).length === 0;
            return false;
        },
    },
    add: { min: 2, max: 2, lazy: false, fn: fnArith("add") },
    sub: { min: 2, max: 2, lazy: false, fn: fnArith("sub") },
    mul: { min: 2, max: 2, lazy: false, fn: fnArith("mul") },
    div: { min: 2, max: 2, lazy: false, fn: fnArith("div") },
    format_number: { min: 1, max: 3, lazy: false, fn: fnFormatNumber },
    format_date: { min: 1, max: 3, lazy: false, fn: fnFormatDate },
    now: {
        min: 0,
        max: 0,
        lazy: false,
        fn: (e) => formatIso(e.nowMs),
    },
};

function normalizeScalar(v: unknown): ExprValue {
    if (v === undefined) return null;
    return v as ExprValue;
}

// ---- format_number ----

const MAX_FORMAT_DECIMALS = 6;

function fnFormatNumber(_e: Evaluator, n: CallNode, a: ExprValue[]): ExprValue {
    if (a[0] === null) return "";
    const x = numberArg(n, "format_number", a[0]);
    let decimals = 0;
    if (a.length > 1 && a[1] !== null) {
        const d = numberArg(n, "format_number decimals", a[1]);
        if (!Number.isInteger(d) || d < 0 || d > MAX_FORMAT_DECIMALS) {
            throw new ExprError(
                ExprErrorCodes.Range,
                n.pos,
                `decimals must be an integer in 0..${MAX_FORMAT_DECIMALS}`,
            );
        }
        decimals = d;
    }
    let group = true;
    if (a.length > 2 && a[2] !== null) {
        if (typeof a[2] !== "boolean")
            throw typeErr(
                n,
                `format_number group expects a boolean, got ${typeName(a[2])}`,
            );
        group = a[2];
    }
    if (Math.abs(x) >= MAX_SAFE_NUMBER)
        throw new ExprError(
            ExprErrorCodes.Range,
            n.pos,
            "format_number input is out of range",
        );
    return formatNumber(x, decimals, group);
}

/** 对最短十进制表示做「远离零的四舍五入」；绝对值小于 1e-6 的数按 0 处理。 */
export function formatNumber(
    x: number,
    decimals: number,
    group: boolean,
): string {
    const neg = x < 0;
    const ax = Math.abs(x);
    const digits = ax < 1e-6 ? "0" : String(ax);
    let intPart = digits;
    let frac = "";
    const dot = digits.indexOf(".");
    if (dot >= 0) {
        intPart = digits.slice(0, dot);
        frac = digits.slice(dot + 1);
    }
    let roundUp = false;
    if (frac.length > decimals) {
        roundUp = frac.charAt(decimals) >= "5";
        frac = frac.slice(0, decimals);
    }
    while (frac.length < decimals) frac += "0";
    let whole = intPart + frac;
    if (roundUp) whole = incDecimal(whole);
    const intLen = whole.length - decimals;
    intPart = whole.slice(0, intLen);
    frac = whole.slice(intLen);
    intPart = intPart.replace(/^0+/, "");
    if (intPart === "") intPart = "0";
    if (group) intPart = groupThousands(intPart);
    let out = intPart;
    if (decimals > 0) out += "." + frac;
    if (neg && /[1-9]/.test(out)) out = "-" + out;
    return out;
}

function incDecimal(s: string): string {
    const b = s.split("");
    for (let i = b.length - 1; i >= 0; i--) {
        if (b[i] === "9") {
            b[i] = "0";
            continue;
        }
        b[i] = String.fromCharCode(b[i].charCodeAt(0) + 1);
        return b.join("");
    }
    return "1" + b.join("");
}

function groupThousands(s: string): string {
    if (s.length <= 3) return s;
    const pre = s.length % 3;
    const parts: string[] = [];
    if (pre > 0) parts.push(s.slice(0, pre));
    for (let i = pre; i < s.length; i += 3) parts.push(s.slice(i, i + 3));
    return parts.join(",");
}

// ---- format_date ----

const MS_PER_DAY = 86_400_000;
const MIN_EPOCH_MS = -62_135_596_800_000; // 0001-01-01T00:00:00Z
const MAX_EPOCH_MS = 253_402_300_799_999; // 9999-12-31T23:59:59.999Z
const MAX_TZ_MINUTES = 14 * 60;

const pad = (n: number, w: number): string => String(n).padStart(w, "0");

function formatIso(ms: number): string {
    const days = Math.floor(ms / MS_PER_DAY);
    const rem = ms - days * MS_PER_DAY;
    const [y, mo, d] = civilFromDays(days);
    return `${pad(y, 4)}-${pad(mo, 2)}-${pad(d, 2)}T${pad(Math.floor(rem / 3_600_000), 2)}:${pad(Math.floor((rem % 3_600_000) / 60_000), 2)}:${pad(Math.floor((rem % 60_000) / 1000), 2)}.${pad(rem % 1000, 3)}Z`;
}

function fnFormatDate(_e: Evaluator, n: CallNode, a: ExprValue[]): ExprValue {
    if (a[0] === null) return "";
    const ms = toEpochMs(n, a[0]);
    let layout = "date";
    if (a.length > 1 && a[1] !== null) {
        if (typeof a[1] !== "string")
            throw typeErr(
                n,
                `format_date layout expects a string, got ${typeName(a[1])}`,
            );
        layout = a[1];
    }
    let tz = 0;
    if (a.length > 2 && a[2] !== null) {
        if (typeof a[2] !== "string")
            throw typeErr(
                n,
                `format_date tz expects a string, got ${typeName(a[2])}`,
            );
        const off = parseTZ(a[2]);
        if (off === null)
            throw new ExprError(
                ExprErrorCodes.InvalidDate,
                n.pos,
                "tz must be UTC, Z or ±HH:MM within ±14:00",
            );
        tz = off;
    }
    if (layout === "iso") tz = 0;
    const local = ms + tz * 60_000;
    if (local < MIN_EPOCH_MS || local > MAX_EPOCH_MS)
        throw new ExprError(
            ExprErrorCodes.InvalidDate,
            n.pos,
            "date is out of range",
        );
    const days = Math.floor(local / MS_PER_DAY);
    const rem = local - days * MS_PER_DAY;
    const [y, mo, d] = civilFromDays(days);
    const hh = Math.floor(rem / 3_600_000);
    const mm = Math.floor((rem % 3_600_000) / 60_000);
    switch (layout) {
        case "date":
            return `${pad(y, 4)}-${pad(mo, 2)}-${pad(d, 2)}`;
        case "datetime":
            return `${pad(y, 4)}-${pad(mo, 2)}-${pad(d, 2)} ${pad(hh, 2)}:${pad(mm, 2)}`;
        case "time":
            return `${pad(hh, 2)}:${pad(mm, 2)}`;
        case "iso":
            return formatIso(local);
        default:
            throw new ExprError(
                ExprErrorCodes.InvalidDate,
                n.pos,
                "layout must be one of date, datetime, time, iso",
            );
    }
}

// Howard Hinnant 的公历日算法（与 Go 侧同式）。
function daysFromCivil(y0: number, m: number, d: number): number {
    const y = m <= 2 ? y0 - 1 : y0;
    const era = Math.floor(y / 400);
    const yoe = y - era * 400;
    const mp = (m + 9) % 12;
    const doy = Math.floor((153 * mp + 2) / 5) + d - 1;
    const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
    return era * 146097 + doe - 719468;
}

function civilFromDays(z0: number): [number, number, number] {
    const z = z0 + 719468;
    const era = Math.floor(z / 146097);
    const doe = z - era * 146097;
    const yoe = Math.floor(
        (doe -
            Math.floor(doe / 1460) +
            Math.floor(doe / 36524) -
            Math.floor(doe / 146096)) /
            365,
    );
    let y = yoe + era * 400;
    const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100));
    const mp = Math.floor((5 * doy + 2) / 153);
    const d = doy - Math.floor((153 * mp + 2) / 5) + 1;
    const m = mp < 10 ? mp + 3 : mp - 9;
    if (m <= 2) y++;
    return [y, m, d];
}

function daysInMonth(y: number, m: number): number {
    if (
        m === 1 ||
        m === 3 ||
        m === 5 ||
        m === 7 ||
        m === 8 ||
        m === 10 ||
        m === 12
    )
        return 31;
    if (m === 4 || m === 6 || m === 9 || m === 11) return 30;
    return (y % 4 === 0 && y % 100 !== 0) || y % 400 === 0 ? 29 : 28;
}

function digitsOnly(s: string): boolean {
    if (s === "") return false;
    for (let i = 0; i < s.length; i++)
        if (s[i] < "0" || s[i] > "9") return false;
    return true;
}

/** 解析 "UTC" / "Z" / "+08:00" / "-05:30"；非法返回 null。 */
function parseTZ(s: string): number | null {
    if (s === "UTC" || s === "Z") return 0;
    if (s.length !== 6 || (s[0] !== "+" && s[0] !== "-") || s[3] !== ":")
        return null;
    const hs = s.slice(1, 3);
    const ms = s.slice(4, 6);
    if (!digitsOnly(hs) || !digitsOnly(ms)) return null;
    const m = Number(ms);
    if (m > 59) return null;
    const off = Number(hs) * 60 + m;
    if (off > MAX_TZ_MINUTES) return null;
    return s[0] === "-" ? -off : off;
}

function toEpochMs(n: CallNode, v: ExprValue): number {
    if (typeof v === "number") {
        if (!Number.isInteger(v) || v < MIN_EPOCH_MS || v > MAX_EPOCH_MS) {
            throw new ExprError(
                ExprErrorCodes.InvalidDate,
                n.pos,
                "epoch milliseconds out of range",
            );
        }
        return v;
    }
    if (typeof v === "string") {
        const ms = parseDateString(v);
        if (ms === null) {
            throw new ExprError(
                ExprErrorCodes.InvalidDate,
                n.pos,
                `unrecognised date "${v.length > 40 ? v.slice(0, 40) + "…" : v}" (use YYYY-MM-DD or RFC 3339)`,
            );
        }
        return ms;
    }
    throw typeErr(
        n,
        `format_date expects a date string or epoch milliseconds, got ${typeName(v)}`,
    );
}

/** 接受 YYYY-MM-DD 与 YYYY-MM-DDTHH:MM[:SS[.fff…]][Z|±HH:MM]（无时区按 UTC）。 */
function parseDateString(s: string): number | null {
    if (s.length < 10 || s.length > 40) return null;
    if (s[4] !== "-" || s[7] !== "-") return null;
    const ys = s.slice(0, 4);
    const mos = s.slice(5, 7);
    const ds = s.slice(8, 10);
    if (!digitsOnly(ys) || !digitsOnly(mos) || !digitsOnly(ds)) return null;
    const y = Number(ys);
    const mo = Number(mos);
    const d = Number(ds);
    if (y < 1 || mo < 1 || mo > 12 || d < 1 || d > daysInMonth(y, mo))
        return null;
    let ms = daysFromCivil(y, mo, d) * MS_PER_DAY;
    let rest = s.slice(10);
    if (rest === "") return ms;
    if (rest[0] !== "T" || rest.length < 6 || rest[3] !== ":") return null;
    const hhs = rest.slice(1, 3);
    const mms = rest.slice(4, 6);
    if (!digitsOnly(hhs) || !digitsOnly(mms)) return null;
    const hh = Number(hhs);
    const mm = Number(mms);
    if (hh > 23 || mm > 59) return null;
    rest = rest.slice(6);
    let ss = 0;
    let frac = 0;
    if (rest.length > 0 && rest[0] === ":") {
        if (rest.length < 3) return null;
        const sss = rest.slice(1, 3);
        if (!digitsOnly(sss)) return null;
        ss = Number(sss);
        if (ss > 59) return null;
        rest = rest.slice(3);
        if (rest.length > 0 && rest[0] === ".") {
            let j = 1;
            while (j < rest.length && rest[j] >= "0" && rest[j] <= "9") j++;
            if (j === 1 || j > 10) return null;
            let f = rest.slice(1, j);
            while (f.length < 3) f += "0";
            frac = Number(f.slice(0, 3));
            rest = rest.slice(j);
        }
    }
    let off = 0;
    if (rest !== "") {
        const o = parseTZ(rest);
        if (o === null) return null;
        off = o;
    }
    ms += hh * 3_600_000 + mm * 60_000 + ss * 1000 + frac - off * 60_000;
    if (ms < MIN_EPOCH_MS || ms > MAX_EPOCH_MS) return null;
    return ms;
}
