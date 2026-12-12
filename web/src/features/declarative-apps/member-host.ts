import type { Tone } from "@urmail/dsl";
import type { DslComposerDraft, DslHost } from "@/features/dsl-renderer";
import { queryDeclarative, runDeclarativeAction } from "./api";

/**
 * Slot-context keys the runtime accepts in a request's `ctx`
 * (`slotCtxKeys` in `internal/services/integration/declarative/dslx.go`).
 * Anything else makes the server answer 400 INVALID_PARAMS for the whole
 * request, so the host only ever forwards these. A test keeps both lists equal.
 */
export const SLOT_CTX_KEYS: ReadonlySet<string> = new Set([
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

/** The server accepts scalar strings up to 2048 bytes; 500 chars stay under it in UTF-8. */
const MAX_CTX_STRING = 500;

/**
 * Reduces a slot context to what the runtime accepts: whitelisted keys with
 * scalar values. Anything else (unknown keys, objects, empty values) is dropped
 * rather than risking a rejected request.
 */
export function sanitizeSlotContext(
  context: Record<string, unknown> | undefined,
): Record<string, string | number | boolean> {
  const out: Record<string, string | number | boolean> = {};
  if (!context) return out;
  for (const [key, value] of Object.entries(context)) {
    if (!SLOT_CTX_KEYS.has(key)) continue;
    if (typeof value === "string") {
      if (value !== "") out[key] = value.slice(0, MAX_CTX_STRING);
    } else if (typeof value === "number") {
      if (Number.isFinite(value)) out[key] = value;
    } else if (typeof value === "boolean") {
      out[key] = value;
    }
  }
  return out;
}

export interface MemberHostOptions {
  appId: string;
  viewId: string;
  locale?: string;
  user?: Record<string, unknown>;
  ctx?: Record<string, unknown>;
  /**
   * Context of the slot the view is mounted in (message folder / uid, sender,
   * contact email, ...). It is exposed to expressions as `ctx.<key>` and sent
   * to the server as `ctx` so server-evaluated filters see the same values.
   */
  slotContext?: Record<string, unknown>;
  /** The view is the whole content of a host container (dialog): it may close it after a save. */
  onSubmitted?(): void;
  /** Routes the (already allow-listed) in-app path. */
  navigate(to: string): void;
  openComposer(draft: DslComposerDraft): void;
  notify(message: string, tone: Tone): void;
}

/**
 * The runtime has no image endpoint: collections store JSON only (no
 * attachments) and declarative apps have no approved built-in resources, so
 * an `image` node can never be resolved to bytes. Reject without a request
 * and let the node degrade to its alternative text.
 */
function resolveImageUnsupported(): Promise<string> {
  return Promise.reject(
    Object.assign(new Error("images are not available"), {
      code: "UNSUPPORTED_ACTION",
    }),
  );
}

/**
 * Maps the renderer's host interface onto the declarative runtime API. The
 * server holds the approved document and evaluates every expression itself,
 * so only the view id, the JSON Pointer of the action, and plain values leave
 * the browser.
 */
export function createMemberHost(opts: MemberHostOptions): DslHost {
  const { appId, viewId } = opts;
  const slotCtx = sanitizeSlotContext(opts.slotContext);
  const sendCtx = Object.keys(slotCtx).length > 0 ? { ctx: slotCtx } : {};
  return {
    appId,
    viewId,
    locale: opts.locale,
    user: opts.user,
    ctx: { ...opts.ctx, ...slotCtx },
    async query({ source, state, cursor, limit, signal }) {
      const res = await queryDeclarative(
        appId,
        {
          view: viewId,
          source,
          state,
          ...sendCtx,
          ...(cursor ? { cursor } : {}),
          ...(limit ? { limit } : {}),
        },
        signal,
      );
      return {
        items: res.items ?? [],
        value: res.value,
        count: res.count,
        next_cursor: res.next_cursor ?? null,
      };
    },
    async submitForm(req) {
      await runDeclarativeAction(appId, {
        view: viewId,
        path: req.path,
        state: req.state,
        ...sendCtx,
        input: req.input,
        ...(req.row ? { row: req.row } : {}),
        request_id: req.requestId,
        ...(req.confirmed ? { confirmed: true } : {}),
      });
    },
    async invoke() {
      // Declarative apps have no code to invoke; the server refuses it too.
      throw Object.assign(new Error("unsupported action"), {
        code: "UNSUPPORTED_ACTION",
      });
    },
    afterSubmit: opts.onSubmitted,
    navigate: opts.navigate,
    openComposer: opts.openComposer,
    notify: opts.notify,
    resolveImage: resolveImageUnsupported,
  };
}
