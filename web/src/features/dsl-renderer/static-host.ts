import type { Tone } from "@urmail/dsl";
import type { DslHost, DslQueryResult, DslRow } from "./host";

export interface StaticHostOptions {
  appId?: string;
  /** Sample rows by data source name, falling back to the collection / resource name. */
  samples?: Record<string, DslRow[]>;
  /** Called for every write, navigation or composer request (preview shows them as toasts). */
  onEffect?: (effect: StaticHostEffect) => void;
  notify?: (message: string, tone: Tone) => void;
  user?: Record<string, unknown>;
  ctx?: Record<string, unknown>;
  locale?: string;
}

export type StaticHostEffect =
  | { type: "submit_form"; values: Record<string, unknown> }
  | { type: "invoke"; name: string }
  | { type: "navigate"; to: string }
  | { type: "open_composer" };

/**
 * A host backed by in-memory sample rows: no network, no writes. Used by the
 * console preview and as the default fixture host in tests.
 */
export function createStaticHost(opts: StaticHostOptions = {}): DslHost {
  const effect = (e: StaticHostEffect) => opts.onEffect?.(e);
  return {
    appId: opts.appId ?? "local.preview",
    viewId: "preview",
    locale: opts.locale,
    user: opts.user ?? { email: "preview@example.com" },
    ctx: opts.ctx,
    async query({ source, def, cursor }): Promise<DslQueryResult> {
      if (cursor) return { items: [], next_cursor: null };
      const key =
        opts.samples?.[source] !== undefined
          ? source
          : def.kind === "collection"
            ? def.collection
            : def.kind === "workspace"
              ? def.resource
              : def.kind === "provider"
                ? def.contract
                : source;
      const items = opts.samples?.[key] ?? [];
      return { items, count: items.length, next_cursor: null };
    },
    async submitForm(req) {
      effect({ type: "submit_form", values: req.input });
    },
    async invoke(req) {
      effect({ type: "invoke", name: req.name });
    },
    navigate(to) {
      effect({ type: "navigate", to });
    },
    openComposer() {
      effect({ type: "open_composer" });
    },
    notify(message, tone) {
      opts.notify?.(message, tone);
    },
    async resolveImage() {
      throw new Error("preview images are not loaded");
    },
  };
}
