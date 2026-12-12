/**
 * Test fixture: the CRM reference app (`sdk/examples/declarative-crm`) behind a
 * fake `/api/v1/mailbox/apps/{id}/views|query|actions` backend.
 *
 * The manifest is read from the SDK example (never copied). The fake backend
 * mirrors the wire contract of `internal/api/handlers/declarative_runtime.go`
 * and `internal/services/integration/declarative`:
 *
 * - strict request decoding (an unknown field is a 400 INVALID_PARAMS);
 * - `ctx` limited to the slot-context whitelist, `app_id` written by the server;
 * - rows are `data + id + _version/_visibility/_owner/_created_at/_updated_at`;
 * - aggregates answer `{items: groups, count, value: items[0]}`;
 * - `actions` resolve the JSON Pointer `path` inside the approved view
 *   document, require `request_id`, answer 428 CONFIRMATION_REQUIRED for
 *   `delete` until `confirmed`, and replay an already-seen `request_id`;
 * - a board move must carry exactly `{id, to}` with `to` a declared column.
 */
import { readFileSync } from "node:fs";
import path from "node:path";
import { evalExpr } from "@urmail/dsl";
import type { DeclarativeViewsResponse } from "./types";

type Json = Record<string, unknown>;
export type CrmRow = Record<string, unknown>;

export interface CrmManifest {
  id: string;
  name: string;
  version: string;
  description?: string;
  views: { id: string; title: string; description?: string; dsl: Json }[];
  forms: unknown[];
  nav: DeclarativeViewsResponse["nav"];
  dashboard_widgets: NonNullable<DeclarativeViewsResponse["dashboard_widgets"]>;
  operations: { id: string; kind: string; collection?: string }[];
  reminders: {
    id: string;
    collection: string;
    date_field: string;
    lead: string;
    title_template: string;
    notify: string;
    notification_type?: string;
  }[];
  notification_sources: { type: string; label: string }[];
  scopes?: string[];
  collections: { name: string; schema: unknown }[];
  search?: { collections?: string[] };
}

const REPO = path.resolve(__dirname, "../../../..");

/** Reads a file of the repository by path relative to the repository root. */
export function readRepoFile(relative: string): string {
  return readFileSync(path.join(REPO, relative), "utf8");
}

/** The unmodified reference manifest, parsed fresh for every call. */
export function loadCrmManifest(): CrmManifest {
  return JSON.parse(readRepoFile("sdk/examples/declarative-crm/manifest.json"));
}

export const CRM_APP_ID = "local.crm";
export const CRM_DIGEST = `sha256:${"ab".repeat(32)}`;

/** `GET /views` exactly as `declarative.Runtime.Views` shapes it. */
export function buildViewsResponse(
  m: CrmManifest,
  granted = { read: true, write: true },
): DeclarativeViewsResponse {
  return {
    app: {
      id: m.id,
      name: m.name,
      version: m.version,
      description: m.description,
      publisher: "local",
      unsigned: true,
      digest: CRM_DIGEST,
    },
    views: m.views.map((v) => ({
      id: v.id,
      title: v.title,
      ...(v.description ? { description: v.description } : {}),
      dsl: v.dsl,
    })),
    forms: m.forms,
    nav: m.nav ?? [],
    dashboard_widgets: m.dashboard_widgets ?? [],
    operations: m.operations.map((op) => ({
      id: op.id,
      kind: op.kind,
      ...(op.collection ? { collection: op.collection } : {}),
      ...(op.kind === "collection.delete" ? { confirm: true } : {}),
    })),
    search_collections: m.search?.collections ?? [],
    granted,
  };
}

/** Whitelist of `declarative.slotCtxKeys` (dslx.go). */
export const SLOT_CTX_KEYS = new Set([
  "folder",
  "uid",
  "uid_validity",
  "from_email",
  "from_name",
  "subject",
  "note_id",
  "space_id",
  "task_id",
  "contact_id",
  "email",
  "display_name",
  "event_uid",
  "calendar_id",
  "starts_at",
  "ends_at",
  "result_type",
  "result_id",
]);

const QUERY_KEYS = new Set([
  "view",
  "source",
  "state",
  "ctx",
  "cursor",
  "limit",
]);
const ACTION_KEYS = new Set([
  "operation",
  "params",
  "view",
  "path",
  "state",
  "input",
  "row",
  "ctx",
  "request_id",
  "confirmed",
]);

export interface RecordedCall {
  method: string;
  url: string;
  body?: Json;
  headers: Record<string, string>;
  status: number;
}

export interface CrmBackendOptions {
  customers?: CrmRow[];
  contacts?: CrmRow[];
  deals?: CrmRow[];
  /** Member mailbox address (`user.mailbox` in expressions). */
  mailbox?: string;
}

let seq = 0;
export function crmRow(data: CrmRow, id?: string): CrmRow {
  seq += 1;
  return {
    ...data,
    id: id ?? `rec-${String(seq).padStart(4, "0")}`,
    _version: 1,
    _visibility: "app",
    _owner: 1,
    _created_at: "2026-12-01T08:00:00Z",
    _updated_at: "2026-12-01T08:00:00Z",
  };
}

export const SAMPLE_CUSTOMERS: CrmRow[] = [
  crmRow(
    {
      name: "Acme",
      domain: "acme.com",
      industry: "software",
      status: "active",
      size: 120,
    },
    "cus-1",
  ),
  crmRow({ name: "Globex", domain: "globex.io", status: "prospect" }, "cus-2"),
];
export const SAMPLE_CONTACTS: CrmRow[] = [
  crmRow(
    {
      name: "Bob",
      email: "bob@acme.com",
      title: "CTO",
      customer_name: "Acme",
      customer_id: "cus-1",
    },
    "con-1",
  ),
];
export const SAMPLE_DEALS: CrmRow[] = [
  crmRow(
    {
      title: "Acme renewal",
      customer_name: "Acme",
      contact_email: "bob@acme.com",
      amount: 50000,
      currency: "CNY",
      stage: "lead",
      next_followup: "2026-12-12",
      source_folder: "INBOX",
      source_uid: 42,
      source_uid_validity: 7,
    },
    "deal-1",
  ),
  crmRow(
    {
      title: "Globex pilot",
      customer_name: "Globex",
      amount: 12000,
      stage: "proposal",
      next_followup: "2026-01-05",
    },
    "deal-2",
  ),
  crmRow({ title: "Initech upsell", amount: 3000, stage: "won" }, "deal-3"),
];

function json(status: number, body: unknown, headers: HeadersInit = {}) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

function errorBody(status: number, code: string, params?: Json) {
  return json(status, {
    error: {
      code,
      message: `error.${code}`,
      ...(params ? { params } : {}),
    },
  });
}

/** Resolves an RFC 6901 pointer inside a document. */
function pointer(doc: unknown, ptr: string): unknown {
  if (!ptr.startsWith("/")) return undefined;
  let cur: unknown = doc;
  for (const raw of ptr.slice(1).split("/")) {
    const tok = raw.replaceAll("~1", "/").replaceAll("~0", "~");
    if (Array.isArray(cur)) {
      const i = Number(tok);
      if (!Number.isInteger(i) || String(i) !== tok) return undefined;
      cur = cur[i];
    } else if (cur && typeof cur === "object") {
      cur = (cur as Json)[tok];
    } else {
      return undefined;
    }
  }
  return cur;
}

function isExprObject(v: unknown): v is { $expr: string } {
  return (
    !!v &&
    typeof v === "object" &&
    typeof (v as { $expr?: unknown }).$expr === "string"
  );
}

function dyn(v: unknown, scope: Json): unknown {
  return isExprObject(v) ? evalExpr(v.$expr, scope) : v;
}

export interface WriteRecord {
  mode: string;
  collection: string;
  id?: string;
  data: Json;
  ctx: Json;
  requestId: string;
  path: string;
}

export function createCrmBackend(
  manifest: CrmManifest,
  options: CrmBackendOptions = {},
) {
  const data: Record<string, CrmRow[]> = {
    customers: structuredClone(options.customers ?? SAMPLE_CUSTOMERS),
    contacts: structuredClone(options.contacts ?? SAMPLE_CONTACTS),
    deals: structuredClone(options.deals ?? SAMPLE_DEALS),
  };
  const calls: RecordedCall[] = [];
  const writes: WriteRecord[] = [];
  const replay = new Map<string, Response>();
  /** Errors served (once each, in order) by the next `actions` calls. */
  const failNext: { status: number; code: string }[] = [];
  let viewsResponse = buildViewsResponse(manifest);

  const viewDoc = (id: string) =>
    manifest.views.find((v) => v.id === id)?.dsl as Json | undefined;

  function evalFilters(doc: Json, filters: unknown, scope: Json) {
    const out: ((row: CrmRow) => boolean)[] = [];
    for (const f of (filters as Json[] | undefined) ?? []) {
      const field = f.field as string;
      const op = f.op as string;
      if (op === "eq") {
        const want = dyn(f.value, scope);
        out.push((r) => r[field] === want);
      } else if (op === "in") {
        const values = ((f.values as unknown[]) ?? []).map((v) =>
          dyn(v, scope),
        );
        out.push((r) => values.includes(r[field]));
      } else if (op === "range") {
        const lte = f.lte === undefined ? undefined : dyn(f.lte, scope);
        const gte = f.gte === undefined ? undefined : dyn(f.gte, scope);
        out.push((r) => {
          const v = r[field];
          if (typeof v !== "string" && typeof v !== "number") return false;
          return (
            (lte === undefined || v <= (lte as string | number)) &&
            (gte === undefined || v >= (gte as string | number))
          );
        });
      } else {
        throw new Error(`fake backend: unsupported filter op ${op}`);
      }
    }
    void doc;
    return out;
  }

  function query(body: Json): Response {
    for (const k of Object.keys(body)) {
      if (!QUERY_KEYS.has(k)) return errorBody(400, "INVALID_PARAMS");
    }
    const doc = viewDoc(body.view as string);
    if (!doc) return errorBody(404, "UNKNOWN_VIEW");
    const src = (doc.data as Record<string, Json> | undefined)?.[
      body.source as string
    ];
    if (!src) return errorBody(404, "UNKNOWN_SOURCE");
    if (src.kind !== "collection") return errorBody(400, "UNSUPPORTED_ACTION");
    const ctxIn = (body.ctx as Json | undefined) ?? {};
    for (const [k, v] of Object.entries(ctxIn)) {
      if (!SLOT_CTX_KEYS.has(k) || (v !== null && typeof v === "object")) {
        return errorBody(400, "INVALID_PARAMS");
      }
    }
    const state = {
      ...((doc.state as Json | undefined) ?? {}),
      ...((body.state as Json | undefined) ?? {}),
    };
    const scope: Json = {
      state,
      user: { mailbox: options.mailbox ?? "me@acme.test" },
      ctx: { app_id: manifest.id, ...ctxIn },
    };
    let rows = data[src.collection as string] ?? [];
    for (const keep of evalFilters(doc, src.filter, scope)) {
      rows = rows.filter(keep);
    }
    const agg = src.aggregate as Json | undefined;
    if (agg) {
      const groupBy = (agg.group_by as string[] | undefined) ?? [];
      const groups = new Map<string, CrmRow[]>();
      for (const r of rows) {
        const key = JSON.stringify(groupBy.map((g) => r[g]));
        groups.set(key, [...(groups.get(key) ?? []), r]);
      }
      if (groupBy.length === 0 && groups.size === 0) groups.set("[]", []);
      const items = [...groups.values()].map((members) => {
        const out: CrmRow = {};
        groupBy.forEach((g) => (out[g] = members[0]?.[g]));
        for (const a of (agg.aggregates as Json[]) ?? []) {
          const field = a.field as string | undefined;
          out[a.as as string] =
            a.fn === "count"
              ? members.length
              : members.reduce((s, r) => s + Number(r[field ?? ""] ?? 0), 0);
        }
        return out;
      });
      return json(200, { items, count: items.length, value: items[0] });
    }
    for (const s of [...((src.sort as Json[] | undefined) ?? [])].reverse()) {
      const f = s.field as string;
      const dir = s.dir === "desc" ? -1 : 1;
      rows = [...rows].sort((a, b) => {
        const av = String(a[f] ?? "");
        const bv = String(b[f] ?? "");
        return av < bv ? -dir : av > bv ? dir : 0;
      });
    }
    const limit = Math.min(Number(body.limit ?? src.limit ?? 50), 200);
    const items = rows.slice(0, limit);
    return json(200, { items, count: items.length });
  }

  function action(body: Json): Response {
    const requestId = (body.request_id as string | undefined) ?? "";
    for (const k of Object.keys(body)) {
      if (!ACTION_KEYS.has(k)) return errorBody(400, "INVALID_PARAMS");
    }
    if (body.operation !== undefined) {
      return errorBody(400, "UNSUPPORTED_ACTION"); // the DSL path form is under test
    }
    if (!body.view || !body.path) return errorBody(400, "INVALID_PARAMS");
    const doc = viewDoc(body.view as string);
    if (!doc) return errorBody(404, "UNKNOWN_VIEW");
    const path = body.path as string;
    if (!path.startsWith("/root")) return errorBody(400, "INVALID_PARAMS");
    const act = pointer(doc, path) as Json | undefined;
    if (!act || typeof act.type !== "string") {
      return errorBody(404, "UNSUPPORTED_ACTION");
    }
    if (act.type !== "submit_form") {
      return errorBody(400, "UNSUPPORTED_ACTION");
    }
    const target = act.target as Json;
    const mode = target.mode as string;
    const collection = target.collection as string;
    const ctxIn = (body.ctx as Json | undefined) ?? {};
    for (const [k, v] of Object.entries(ctxIn)) {
      if (!SLOT_CTX_KEYS.has(k) || (v !== null && typeof v === "object")) {
        return errorBody(400, "INVALID_PARAMS");
      }
    }
    const input = (body.input as Json | undefined) ?? {};
    const scope: Json = {
      state: {
        ...((doc.state as Json | undefined) ?? {}),
        ...(body.state as Json),
      },
      input,
      row: (body.row as Json | undefined) ?? {},
      user: { mailbox: options.mailbox ?? "me@acme.test" },
      ctx: { app_id: manifest.id, ...ctxIn },
    };
    // A board move (action under `.../on_move/n`) carries exactly {id, to}.
    const onMove = path.lastIndexOf("/on_move/");
    let id: string | undefined;
    if (mode !== "create") {
      id = dyn(target.id, scope) as string;
      if (!id || typeof id !== "string")
        return errorBody(400, "INVALID_PARAMS");
    }
    if (onMove >= 0) {
      const board = pointer(doc, path.slice(0, onMove)) as Json;
      const keys = Object.keys(input).sort();
      const columns = (board.columns as { value: unknown }[]).map(
        (c) => c.value,
      );
      if (
        board.type !== "board" ||
        keys.join() !== "id,to" ||
        input.id !== id ||
        !columns.includes(input.to)
      ) {
        return errorBody(400, "INVALID_PARAMS");
      }
    }
    if (!requestId) return errorBody(400, "REQUEST_ID_REQUIRED");
    if (mode === "delete" && body.confirmed !== true) {
      return errorBody(428, "CONFIRMATION_REQUIRED", {
        operation: `view:${body.view}${path}`,
      });
    }
    const prior = replay.get(requestId);
    if (prior) {
      return prior.clone();
    }
    const queued = failNext.shift();
    if (queued) return errorBody(queued.status, queued.code);

    // Values: the form input plus the declared `values` expressions.
    const values: Json = { ...(act.form ? input : {}) };
    for (const [k, v] of Object.entries(
      (act.values as Json | undefined) ?? {},
    )) {
      values[k] = dyn(v, scope);
    }
    const rows = data[collection];
    let result: CrmRow;
    if (mode === "create") {
      result = crmRow(values);
      rows.push(result);
    } else {
      const at = rows.findIndex((r) => r.id === id);
      if (at < 0) return errorBody(404, "RECORD_NOT_FOUND");
      if (mode === "update") {
        result = {
          ...rows[at],
          ...values,
          _version: Number(rows[at]._version) + 1,
        };
        rows[at] = result;
      } else {
        result = { ...rows[at], deleted: true };
        rows.splice(at, 1);
      }
    }
    writes.push({
      mode,
      collection,
      id,
      data: values,
      ctx: ctxIn,
      requestId,
      path,
    });
    const res = json(200, { effect: "record", data: result });
    replay.set(requestId, res.clone());
    return res;
  }

  const fetchFn = async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
    const url = typeof input === "string" ? input : String(input);
    const method = init?.method ?? "GET";
    const raw = typeof init?.body === "string" ? init.body : undefined;
    const body = raw ? (JSON.parse(raw) as Json) : undefined;
    const headers = (init?.headers ?? {}) as Record<string, string>;
    const base = `/api/v1/mailbox/apps/${manifest.id}`;
    let res: Response;
    if (method === "GET" && url === `${base}/views`) {
      res = json(200, viewsResponse);
    } else if (method === "POST" && url === `${base}/query`) {
      res = query(body ?? {});
    } else if (method === "POST" && url === `${base}/actions`) {
      res = action(body ?? {});
    } else {
      res = errorBody(404, "NOT_FOUND");
    }
    calls.push({ method, url, body, headers, status: res.status });
    return res;
  };

  return {
    fetch: fetchFn,
    calls,
    writes,
    data,
    failNext,
    setViews(next: DeclarativeViewsResponse) {
      viewsResponse = next;
    },
    queries: () => calls.filter((c) => c.url.endsWith("/query")),
    actions: () => calls.filter((c) => c.url.endsWith("/actions")),
  };
}

export type CrmBackend = ReturnType<typeof createCrmBackend>;
