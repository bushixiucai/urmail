/**
 * 一致性测试：消费与 Go 实现共用的夹具（fixtures/）。
 *
 * 运行（仓库根目录）：cd web && npx vitest run --root ../sdk/dsl
 */
import { createRequire } from "node:module";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import {
    ACTION_TYPES,
    FORM_FIELD_TYPES,
    NODE_TYPES,
    evalExpr,
    exprErrorCode,
    isDegradable,
    validateDocument,
    validateExpr,
    type ValidateOptions,
} from "./index";

const here = dirname(fileURLToPath(import.meta.url));
const fixturesDir = join(here, "fixtures");

interface ContextFile {
    collections: Record<
        string,
        { fields: Record<string, { type: string; indexed: boolean }> }
    >;
    providers: Record<string, { ops: string[] }>;
    slots: string[];
    exports: string[];
    ui_actions: string[];
    resources: string[];
}

const ctx = JSON.parse(
    readFileSync(join(fixturesDir, "context.json"), "utf8"),
) as ContextFile;
const baseOptions: ValidateOptions = {
    knownCollections: ctx.collections,
    providers: ctx.providers,
    allowedSlots: ctx.slots,
    knownExports: ctx.exports,
    knownUiActions: ctx.ui_actions,
    approvedResources: ctx.resources,
};

interface DocFixture {
    description: string;
    doc?: unknown;
    raw?: string;
    gen?: Record<string, unknown>;
    options?: Record<string, number | boolean>;
    expect: { code: string; path?: string }[];
}

function genDoc(g: Record<string, unknown>): string {
    const num = (k: string): number => Number(g[k]);
    switch (g.kind) {
        case "deep_stack": {
            let node: unknown = { type: "text", value: "leaf" };
            for (let i = 1; i < num("depth"); i++)
                node = { type: "stack", children: [node] };
            return JSON.stringify({ dsl: 1, root: node });
        }
        case "nest_json": {
            const d = num("depth");
            return `{"dsl":1,"root":{"type":"stack","children":[]},"x":${"[".repeat(d)}${"]".repeat(d)}}`;
        }
        case "many_nodes": {
            const withExpr = g.expr === true;
            const groups: unknown[] = [];
            let cur: unknown[] = [];
            for (let i = 0; i < num("count"); i++) {
                cur.push({
                    type: "text",
                    value: withExpr ? { $expr: "state.a" } : "t",
                });
                if (cur.length === 40) {
                    groups.push({ type: "stack", children: cur });
                    cur = [];
                }
            }
            if (cur.length > 0) groups.push({ type: "stack", children: cur });
            const d: Record<string, unknown> = {
                dsl: 1,
                root: { type: "stack", children: groups },
            };
            if (withExpr) d.state = { a: 1 };
            return JSON.stringify(d);
        }
        case "big_text":
            return JSON.stringify({
                dsl: 1,
                root: { type: "text", value: "a".repeat(num("length")) },
            });
    }
    throw new Error(`unknown generator ${String(g.kind)}`);
}

function applyOptions(
    base: ValidateOptions,
    o: Record<string, number | boolean> | undefined,
): ValidateOptions {
    const out: ValidateOptions = { ...base };
    for (const [k, v] of Object.entries(o ?? {})) {
        if (k === "skip_ref_checks") out.skipRefChecks = v === true;
        else if (k === "max_nodes") out.maxNodes = Number(v);
        else if (k === "max_depth") out.maxDepth = Number(v);
        else if (k === "max_bytes") out.maxBytes = Number(v);
        else if (k === "max_exprs") out.maxExprs = Number(v);
    }
    return out;
}

const docFiles = readdirSync(join(fixturesDir, "documents"))
    .filter((f) => f.endsWith(".json"))
    .sort();

function loadDoc(file: string): DocFixture {
    return JSON.parse(
        readFileSync(join(fixturesDir, "documents", file), "utf8"),
    ) as DocFixture;
}

function docText(fx: DocFixture): string {
    if (fx.raw !== undefined) return fx.raw;
    if (fx.gen) return genDoc(fx.gen);
    return JSON.stringify(fx.doc);
}

describe("document fixtures", () => {
    it("has fixtures", () => {
        expect(docFiles.length).toBeGreaterThan(100);
    });
    for (const file of docFiles) {
        it(file.replace(/\.json$/, ""), () => {
            const fx = loadDoc(file);
            const text = docText(fx);
            const opts = applyOptions(baseOptions, fx.options);
            const issues = validateDocument(text, opts);
            const got = issues.map((i) => i.code).sort();
            const want = fx.expect.map((e) => e.code).sort();
            expect(
                got,
                `${fx.description}\n${JSON.stringify(issues, null, 1)}`,
            ).toEqual(want);
            for (const e of fx.expect) {
                if (e.path === undefined) continue;
                expect(
                    issues.some((i) => i.code === e.code && i.path === e.path),
                    `${fx.description}: expected ${e.code} at "${e.path}", got ${JSON.stringify(issues)}`,
                ).toBe(true);
            }
            // 已解析对象的入口必须与文本入口给出同样的结果（原始 JSON 文本类夹具除外）。
            if (fx.raw === undefined && fx.gen === undefined) {
                const parsed = validateDocument(JSON.parse(text), opts);
                expect(parsed.map((i) => i.code).sort()).toEqual(want);
            }
        });
    }
});

interface ExprCase {
    name: string;
    expr: string;
    value?: unknown;
    error?: string;
    phase?: string;
    expr_gen?: {
        prefix?: string;
        fill?: string;
        count?: number;
        suffix?: string;
        tree?: { fn: string; fanout: number; depth: number; leaf: string };
    };
    scope_gen?: Record<string, Record<string, { fill: string; count: number }>>;
}
const exprFixture = JSON.parse(
    readFileSync(join(fixturesDir, "expressions.json"), "utf8"),
) as {
    now: string;
    scope: Record<string, unknown>;
    cases: ExprCase[];
};

function genExpr(g: NonNullable<ExprCase["expr_gen"]>): string {
    if (g.tree) {
        const t = g.tree;
        const build = (d: number): string =>
            d === 0
                ? t.leaf
                : `${t.fn}(${Array.from({ length: t.fanout }, () => build(d - 1)).join(",")})`;
        return build(t.depth);
    }
    return (
        (g.prefix ?? "") +
        (g.fill ?? "").repeat(g.count ?? 0) +
        (g.suffix ?? "")
    );
}

describe("expression fixtures", () => {
    const now = Date.parse(exprFixture.now);
    for (const c of exprFixture.cases) {
        it(c.name, () => {
            const expr = c.expr_gen ? genExpr(c.expr_gen) : c.expr;
            const scope: Record<string, unknown> = { ...exprFixture.scope };
            for (const [root, m] of Object.entries(c.scope_gen ?? {})) {
                const copy: Record<string, unknown> = {
                    ...((scope[root] as Record<string, unknown>) ?? {}),
                };
                for (const [k, spec] of Object.entries(m))
                    copy[k] = spec.fill.repeat(spec.count);
                scope[root] = copy;
            }
            const vErr = validateExpr(expr);
            let evalErr: unknown = null;
            let got: unknown;
            try {
                got = evalExpr(expr, scope, { now });
            } catch (e) {
                evalErr = e;
            }
            if (c.error !== undefined) {
                expect(
                    exprErrorCode(evalErr),
                    `eval ${expr.slice(0, 80)}: ${String(evalErr)}`,
                ).toBe(c.error);
                if (c.phase === "validate") expect(vErr?.code).toBe(c.error);
                else expect(vErr).toBeNull();
                return;
            }
            expect(vErr).toBeNull();
            expect(evalErr, String(evalErr)).toBeNull();
            expect(got).toEqual(c.value === undefined ? null : c.value);
        });
    }
});

describe("coverage and safety", () => {
    it("every node, action and form field type has a valid fixture", () => {
        const nodes = new Set<string>();
        const actions = new Set<string>();
        const fields = new Set<string>();
        const walk = (v: unknown): void => {
            if (Array.isArray(v)) v.forEach(walk);
            else if (v && typeof v === "object") {
                const o = v as Record<string, unknown>;
                if (typeof o.type === "string") {
                    nodes.add(o.type);
                    actions.add(o.type);
                    if ("name" in o) fields.add(o.type);
                }
                Object.values(o).forEach(walk);
            }
        };
        for (const f of docFiles.filter((n) => n.startsWith("valid-"))) {
            const fx = loadDoc(f);
            if (fx.doc) walk(fx.doc);
        }
        for (const n of NODE_TYPES)
            expect(nodes.has(n), `node ${n}`).toBe(true);
        for (const a of ACTION_TYPES)
            expect(actions.has(a), `action ${a}`).toBe(true);
        for (const f of FORM_FIELD_TYPES)
            expect(fields.has(f), `field ${f}`).toBe(true);
    });

    it("zero-value options are strict about references", () => {
        const issues = validateDocument(
            '{"dsl":1,"slot":"home.widgets","data":{"d":{"kind":"collection","collection":"deals"}},"root":{"type":"text","value":"x"}}',
        );
        expect(issues.map((i) => i.code).sort()).toEqual([
            "DSL_UNKNOWN_COLLECTION",
            "DSL_UNKNOWN_SLOT",
        ]);
        expect(
            validateDocument(
                '{"dsl":1,"slot":"home.widgets","data":{"d":{"kind":"collection","collection":"deals"}},"root":{"type":"text","value":"x"}}',
                { skipRefChecks: true },
            ),
        ).toEqual([]);
    });

    it("limits cannot be raised above the hard ceilings", () => {
        const big = `{"dsl":1,"root":{"type":"text","value":"${"a".repeat((1 << 20) + 10)}"}}`;
        const issues = validateDocument(big, {
            maxBytes: 1 << 30,
            skipRefChecks: true,
        });
        expect(issues.map((i) => i.code)).toEqual(["DSL_TOO_LARGE"]);
    });

    it("prototype pollution keys never reach Object.prototype", () => {
        validateDocument(
            '{"dsl":1,"root":{"type":"text","value":"x","__proto__":{"polluted":true}}}',
            { skipRefChecks: true },
        );
        expect(({} as Record<string, unknown>).polluted).toBeUndefined();
        expect(() => evalExpr("state.__proto__", { state: {} })).toThrow();
        expect(
            evalExpr(
                "coalesce(state.x, 'ok')",
                JSON.parse('{"state":{"__proto__":{"x":1}}}'),
            ),
        ).toBe("ok");
    });

    it("an object with a custom prototype is rejected", () => {
        const evil = Object.create({ type: "text" }) as Record<string, unknown>;
        evil.value = "x";
        const issues = validateDocument(
            { dsl: 1, root: evil },
            { skipRefChecks: true },
        );
        expect(issues.some((i) => i.code === "DSL_FORBIDDEN_KEY")).toBe(true);
    });

    it("degradable issue sets", () => {
        expect(isDegradable([])).toBe(false);
        expect(
            isDegradable([
                { path: "/root/type", code: "DSL_UNKNOWN_NODE", message: "" },
            ]),
        ).toBe(true);
        expect(
            isDegradable([
                { path: "/root/type", code: "DSL_MISSING_PROP", message: "" },
            ]),
        ).toBe(false);
    });

    it("mutated documents never throw", () => {
        let seed = 7;
        const rnd = (n: number): number => {
            seed = (seed * 1103515245 + 12345) & 0x7fffffff;
            return seed % n;
        };
        const seeds = docFiles
            .filter((f) => f.startsWith("valid-"))
            .map(loadDoc)
            .filter((f) => f.doc !== undefined)
            .map((f) => JSON.stringify(f.doc));
        for (let i = 0; i < 2000; i++) {
            let s = seeds[rnd(seeds.length)];
            for (let j = 0; j < 1 + rnd(4); j++) {
                const p = rnd(s.length);
                switch (rnd(3)) {
                    case 0:
                        s =
                            s.slice(0, p) +
                            String.fromCharCode(32 + rnd(95)) +
                            s.slice(p + 1);
                        break;
                    case 1:
                        s = s.slice(0, p) + s.slice(p + 1);
                        break;
                    default:
                        s = s.slice(0, p) + '{"__proto__":[' + s.slice(p);
                }
            }
            expect(() => validateDocument(s, baseOptions)).not.toThrow();
        }
    });

    it("random expressions never throw anything but ExprError", () => {
        const alphabet = [
            "state",
            "row",
            ".",
            "[",
            "]",
            "(",
            ")",
            ",",
            "'",
            '"',
            "\\",
            "eq",
            "concat",
            "1",
            "-",
            "$",
            "__proto__",
            " ",
            "x",
            "null",
            "true",
            "format_date",
            "format_number",
            "😀",
        ];
        let seed = 11;
        const rnd = (n: number): number => {
            seed = (seed * 1103515245 + 12345) & 0x7fffffff;
            return seed % n;
        };
        for (let i = 0; i < 5000; i++) {
            let s = "";
            for (let j = 0; j < 1 + rnd(24); j++)
                s += alphabet[rnd(alphabet.length)];
            try {
                evalExpr(s, {
                    state: { x: [1, "a", { k: null }] },
                    row: { x: "y" },
                });
            } catch (e) {
                expect(exprErrorCode(e)).not.toBe("");
            }
        }
    });
});

// ---- JSON Schema ----

interface AjvLike {
    compile(
        schema: unknown,
    ): ((data: unknown) => boolean) & { errors?: unknown };
}

function loadAjv(): AjvLike | null {
    try {
        const req = createRequire(resolve(here, "../../web/package.json"));
        const Ajv = req("ajv") as new (
            opts: Record<string, unknown>,
        ) => AjvLike;
        return new Ajv({
            allErrors: false,
            schemaId: "auto",
            unknownFormats: "ignore",
        });
    } catch {
        return null;
    }
}

describe("dsl.schema.json", () => {
    const schema = JSON.parse(
        readFileSync(join(here, "dsl.schema.json"), "utf8"),
    ) as Record<string, unknown>;
    const defs = schema.$defs as Record<string, unknown>;

    it("is a 2020-12 schema that defines every node and action type", () => {
        expect(schema.$schema).toBe(
            "https://json-schema.org/draft/2020-12/schema",
        );
        for (const n of NODE_TYPES)
            expect(defs[`node_${n}`], `node_${n}`).toBeDefined();
        for (const a of ACTION_TYPES)
            expect(defs[`action_${a}`], `action_${a}`).toBeDefined();
        const text = JSON.stringify(schema);
        for (const m of text.matchAll(/"\$ref":"#\/\$defs\/([A-Za-z0-9_]+)"/g))
            expect(defs[m[1]], `$ref ${m[1]}`).toBeDefined();
    });

    const ajv = loadAjv();
    const maybe = ajv ? it : it.skip;
    // 以下夹具的期望问题码都能由结构本身表达：Schema 必须拒绝它们。
    const structural = new Set([
        "DSL_UNKNOWN_NODE",
        "DSL_UNKNOWN_ACTION",
        "DSL_INVALID_VERSION",
        "DSL_UNSUPPORTED_VERSION",
        "DSL_MISSING_PROP",
        "DSL_MARKDOWN_UNSANITIZED",
        "DSL_FORBIDDEN_PROP",
    ]);

    // Schema 只在节点 / 动作层面做精确小写的禁止属性匹配（见 forbiddenProps 的 description）：
    // 嵌套对象（列、字段、选项、标签页、菜单项、系列）与大小写变体由校验器负责，Schema 不承诺拒绝它们。
    const schemaExempt = (file: string): boolean =>
        file.startsWith("invalid-pentest-forbidden-in-") ||
        (file.includes("-pentest-forbidden-prop-") && file.includes("-cased-"));

    maybe(
        "accepts every valid fixture and rejects structural invalid fixtures",
        () => {
            const { $schema: _ignored, ...rest } = schema;
            void _ignored;
            const validate = (ajv as AjvLike).compile(rest);
            const failures: string[] = [];
            for (const f of docFiles) {
                const fx = loadDoc(f);
                if (fx.doc === undefined) continue;
                const ok = validate(fx.doc);
                if (f.startsWith("valid-") && !ok)
                    failures.push(
                        `${f} should be accepted: ${JSON.stringify(validate.errors).slice(0, 300)}`,
                    );
                if (
                    f.startsWith("invalid-") &&
                    fx.expect.length > 0 &&
                    fx.expect.every((e) => structural.has(e.code)) &&
                    !schemaExempt(f) &&
                    ok
                ) {
                    failures.push(`${f} should be rejected by the schema`);
                }
            }
            expect(failures).toEqual([]);
        },
    );
});
