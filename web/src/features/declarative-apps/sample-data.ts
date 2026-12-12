import type { DslRow } from "@/features/dsl-renderer";
import type { DeclarativeManifestLite } from "./types";

type JsonSchema = {
  properties?: Record<
    string,
    { type?: string; enum?: unknown[]; format?: string }
  >;
};

function sampleValue(
  name: string,
  prop: { type?: string; enum?: unknown[]; format?: string },
  n: number,
): unknown {
  if (Array.isArray(prop.enum) && prop.enum.length > 0) {
    return prop.enum[(n - 1) % prop.enum.length];
  }
  switch (prop.type) {
    case "integer":
    case "number":
      return n * 10;
    case "boolean":
      return n % 2 === 1;
    case "array":
      return [];
    case "string":
      if (prop.format === "date-time" || prop.format === "date") {
        return new Date(Date.UTC(2026, 0, n)).toISOString();
      }
      return `${name} ${n}`;
    default:
      return `${name} ${n}`;
  }
}

/**
 * Sample rows per collection, derived from the collection schemas, for the
 * console preview. Purely local: nothing is read from or written to the app.
 */
export function buildSampleRows(
  manifest: Pick<DeclarativeManifestLite, "collections">,
  count = 3,
): Record<string, DslRow[]> {
  const out: Record<string, DslRow[]> = {};
  for (const c of manifest.collections ?? []) {
    if (!c.name) continue;
    const schema = (c as { schema?: JsonSchema }).schema;
    const props = schema?.properties ?? {};
    out[c.name] = Array.from({ length: count }, (_, i) => {
      const n = i + 1;
      const row: DslRow = { id: `sample-${n}` };
      for (const [name, prop] of Object.entries(props)) {
        row[name] = sampleValue(name, prop ?? {}, n);
      }
      return row;
    });
  }
  return out;
}
