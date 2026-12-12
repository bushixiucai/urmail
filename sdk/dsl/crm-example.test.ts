/**
 * CRM 参考应用（sdk/examples/declarative-crm）的 TS 校验：清单里每个视图的 DSL 文档都必须通过
 * TS 校验器（与 Go 侧 internal/services/integration/plugin/crm_example_test.go 对应）。
 *
 * 运行（仓库根目录）：cd web && npx vitest run --root ../sdk/dsl
 */
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { evalExpr, validateDocument, type ValidateOptions } from "./index";

const here = dirname(fileURLToPath(import.meta.url));
const manifestPath = join(here, "..", "examples", "declarative-crm", "manifest.json");

interface Manifest {
    id: string;
    collections: {
        name: string;
        schema: { properties: Record<string, { type: string }> };
        indexes: { name: string; fields: string[] }[];
    }[];
    views: { id: string; dsl: Record<string, unknown> }[];
}

const manifest = JSON.parse(readFileSync(manifestPath, "utf8")) as Manifest;

// 与 Go 侧 declarativeSlotPoints 一致：声明式应用可挂载的插槽。
const SLOT_POINTS = [
    "mail.reading.sidebar",
    "mail.message.toolbar",
    "mail.message.banner",
    "contacts.card",
    "contacts.actions",
    "directory.person.card",
    "calendar.event.detail",
    "tasks.item.detail",
    "notes.note.sidebar",
    "home.widgets",
];

function collectionInfo(): NonNullable<ValidateOptions["knownCollections"]> {
    const out: NonNullable<ValidateOptions["knownCollections"]> = {};
    for (const c of manifest.collections) {
        const indexed = new Set(c.indexes.flatMap((i) => i.fields));
        const fields: Record<string, { type: string; indexed: boolean }> = {};
        for (const [name, prop] of Object.entries(c.schema.properties)) {
            fields[name] = { type: prop.type, indexed: indexed.has(name) };
        }
        out[c.name] = { fields };
    }
    return out;
}

describe("declarative CRM reference app", () => {
    const options: ValidateOptions = {
        knownCollections: collectionInfo(),
        allowedSlots: SLOT_POINTS,
    };

    it("declares the expected collections and views", () => {
        expect(manifest.id).toBe("local.crm");
        expect(manifest.collections.map((c) => c.name)).toEqual(["customers", "contacts", "deals"]);
        expect(manifest.views.map((v) => v.id)).toEqual([
            "pipeline",
            "deals",
            "customers",
            "overview",
            "widget",
            "contact_card",
            "mail_card",
            "deal_from_mail",
            "customer_from_mail",
        ]);
    });

    for (const view of manifest.views) {
        it(`view ${view.id} passes the TS validator`, () => {
            const issues = validateDocument(JSON.stringify(view.dsl), options);
            expect(issues).toEqual([]);
        });
    }

    it("is strict: an unindexed filter field would be rejected", () => {
        const doc = structuredClone(manifest.views[0]!.dsl) as {
            data: Record<string, { filter?: unknown[] }>;
        };
        doc.data.deals!.filter = [{ field: "note", op: "eq", value: "x" }];
        expect(validateDocument(JSON.stringify(doc), options).length).toBeGreaterThan(0);
    });

    it("localizes labels and stage names by ctx.locale", () => {
        const deals = manifest.views.find((v) => v.id === "deals")!.dsl as {
            root: { columns: { label: { $expr: string }; value: { $expr: string } }[] };
        };
        const [dealCol, , , stageCol] = deals.root.columns;
        const at = (expr: string, locale: string, stage = "negotiation") =>
            evalExpr(expr, { ctx: { locale }, row: { stage } });
        expect(at(dealCol!.label.$expr, "zh-CN")).toBe("商机");
        expect(at(dealCol!.label.$expr, "en")).toBe("Deal");
        expect(at(stageCol!.value.$expr, "zh-CN")).toBe("谈判中");
        expect(at(stageCol!.value.$expr, "zh-CN", "lost")).toBe("已丢失");
        expect(at(stageCol!.value.$expr, "en")).toBe("negotiation");
        expect(at(stageCol!.value.$expr, "")).toBe("negotiation");
    });
});
