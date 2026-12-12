import { evalExpr, exprRefs, formatNumber, type Expr } from "@urmail/dsl";
import { formatH23Date, formatH23DateTime } from "@/lib/format-h23";

/** Expression scope; the roots mirror `EXPR_ROOTS` of the DSL. */
export interface DslScope {
  state: Record<string, unknown>;
  row?: unknown;
  input?: unknown;
  user: unknown;
  data: Record<string, unknown>;
  ctx: unknown;
}

export function isExpr(v: unknown): v is Expr {
  return (
    typeof v === "object" &&
    v !== null &&
    !Array.isArray(v) &&
    typeof (v as { $expr?: unknown }).$expr === "string"
  );
}

export type ExprErrorSink = (code: string, expression: string) => void;

/**
 * Evaluates a literal-or-expression value. A failing expression yields `null`
 * (and is reported to `onError`); it can never throw into React.
 */
export function resolveDyn(
  value: unknown,
  scope: DslScope,
  onError?: ExprErrorSink,
): unknown {
  if (!isExpr(value)) return value;
  try {
    return evalExpr(value.$expr, scope as unknown as Record<string, unknown>);
  } catch (err) {
    const code =
      err && typeof err === "object" && "code" in err
        ? String((err as { code: unknown }).code)
        : "EXPR_UNKNOWN";
    onError?.(code, value.$expr);
    return null;
  }
}

/** Evaluates every value of a params map. */
export function resolveParams(
  params: Record<string, unknown> | undefined,
  scope: DslScope,
  onError?: ExprErrorSink,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  if (!params) return out;
  for (const [k, v] of Object.entries(params)) {
    if (k === "__proto__" || k === "constructor" || k === "prototype") continue;
    out[k] = resolveDyn(v, scope, onError);
  }
  return out;
}

/** Plain text for any value; objects never render as `[object Object]`. */
export function toText(value: unknown): string {
  if (value === null || value === undefined) return "";
  switch (typeof value) {
    case "string":
      return value;
    case "number":
      return Number.isFinite(value) ? String(value) : "";
    case "boolean":
      return value ? "true" : "false";
    default:
      break;
  }
  if (Array.isArray(value)) {
    return value
      .filter((v) => v === null || typeof v !== "object")
      .map(toText)
      .join(", ");
  }
  return "";
}

export function toNumber(value: unknown): number {
  if (typeof value === "number") return Number.isFinite(value) ? value : 0;
  if (typeof value === "string" && value.trim() !== "") {
    const n = Number(value);
    return Number.isFinite(n) ? n : 0;
  }
  return 0;
}

export type DslFormat =
  "text" | "number" | "date" | "datetime" | "badge" | "boolean";

/** Formats a cell / field value. `yes` / `no` are the localized boolean words. */
export function formatValue(
  value: unknown,
  format: DslFormat | undefined,
  words: { yes: string; no: string },
): string {
  switch (format) {
    case "number": {
      const n = typeof value === "number" ? value : Number(value);
      if (value === null || value === "" || !Number.isFinite(n)) return "";
      return formatNumber(n, Number.isInteger(n) ? 0 : 2, true);
    }
    case "date":
    case "datetime": {
      if (typeof value !== "string" && typeof value !== "number") return "";
      const ms = new Date(value).getTime();
      if (Number.isNaN(ms)) return toText(value);
      return format === "date" ? formatH23Date(ms) : formatH23DateTime(ms);
    }
    case "boolean":
      if (value === true) return words.yes;
      if (value === false) return words.no;
      return "";
    default:
      return toText(value);
  }
}

/** State keys referenced by `state.<key>` inside a JSON value; `"*"` for an unindexed `state` path. */
export function collectStateRefs(value: unknown, into = new Set<string>()) {
  const walk = (v: unknown, depth: number): void => {
    if (depth > 16) return;
    if (isExpr(v)) {
      try {
        for (const ref of exprRefs(v.$expr)) {
          if (ref.root === "state") into.add(ref.first || "*");
        }
      } catch {
        // An invalid expression is reported at evaluation time.
      }
      return;
    }
    if (Array.isArray(v)) {
      for (const item of v) walk(item, depth + 1);
    } else if (v && typeof v === "object") {
      for (const item of Object.values(v)) walk(item, depth + 1);
    }
  };
  walk(value, 0);
  return into;
}

const SAFE_ROUTE = /^\/(?!\/)[^\s\\]*$/;

/** In-app route: starts with one `/`, no backslash, no whitespace or control characters. */
export function isInternalRoute(url: string): boolean {
  // eslint-disable-next-line no-control-regex
  return SAFE_ROUTE.test(url) && !/[\u0000-\u001f]/.test(url);
}

export type ExternalKind = "http" | "mailto";

/** Parses an external link target. Only `https:`, `http:` and `mailto:` qualify. */
export function parseExternalUrl(
  raw: string,
): { url: URL; kind: ExternalKind } | null {
  const text = raw.trim();
  // eslint-disable-next-line no-control-regex
  if (!text || text !== raw || /[\u0000-\u001f\s\\]/.test(text)) return null;
  let url: URL;
  try {
    url = new URL(text);
  } catch {
    return null;
  }
  if (url.protocol === "https:" || url.protocol === "http:") {
    return url.hostname ? { url, kind: "http" } : null;
  }
  if (url.protocol === "mailto:") return { url, kind: "mailto" };
  return null;
}
