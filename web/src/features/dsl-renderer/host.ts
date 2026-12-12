import { createContext, useContext } from "react";
import type { DataSource, SubmitFormAction, Tone } from "@urmail/dsl";

/** One row returned by a data source. Values are untrusted JSON. */
export type DslRow = Record<string, unknown>;

export interface DslQueryRequest {
  /** Data source name in the document's `data` map. */
  source: string;
  /** The declared source (expressions are still unevaluated). */
  def: DataSource;
  /** Current view state; the server evaluates the declared expressions itself. */
  state: Record<string, unknown>;
  cursor?: string;
  limit?: number;
  signal?: AbortSignal;
}

export interface DslQueryResult {
  items?: DslRow[];
  value?: unknown;
  count?: number;
  /** Opaque cursor for the next page; absent or null when exhausted. */
  next_cursor?: string | null;
}

export interface DslSubmitRequest {
  /**
   * JSON Pointer of the `submit_form` action inside the view document. The
   * server resolves the target collection and write mode from the approved
   * document at this pointer; nothing about the target is taken from the client.
   */
  path: string;
  /** Form id of the action; `input` then holds that form's values. */
  form?: string;
  input: Record<string, unknown>;
  /** The row the action ran in (plain values only). */
  row?: Record<string, unknown>;
  state: Record<string, unknown>;
  /** Idempotency key; the same key is reused when the user confirms a destructive action. */
  requestId: string;
  confirmed?: boolean;
  /** The declared action, for hosts that do not talk to the server (preview). */
  action: SubmitFormAction;
}

export interface DslInvokeRequest {
  target: "export" | "ui_action";
  name: string;
  params: Record<string, unknown>;
  path: string;
}

export interface DslComposerDraft {
  to?: string;
  cc?: string;
  bcc?: string;
  subject?: string;
  body?: string;
}

export type DslImageSource =
  | { kind: "attachment"; collection: string; field: string; record: unknown }
  | { kind: "resource"; id: string };

/**
 * Everything the renderer needs from its surroundings. The renderer itself
 * performs no network I/O: the workspace wires it to the member API, the
 * console preview wires it to sample data.
 */
export interface DslHost {
  appId: string;
  /** View identifier, sent with every query / action so the server can look up the approved declaration. */
  viewId?: string;
  locale?: string;
  /** Member identity exposed to expressions as `user`. */
  user?: Record<string, unknown>;
  /** Extra expression context (`ctx`). */
  ctx?: Record<string, unknown>;
  query(req: DslQueryRequest): Promise<DslQueryResult>;
  submitForm(req: DslSubmitRequest): Promise<void>;
  invoke(req: DslInvokeRequest): Promise<void>;
  /** In-app navigation; the host decides which routes are allowed. */
  navigate(to: string): void;
  /** Opens a pre-filled draft. Must never send. */
  openComposer(draft: DslComposerDraft): void;
  notify(message: string, tone: Tone): void;
  /**
   * Resolves an `image` source to a locally usable URL (a `blob:` URL). The
   * renderer never puts a remote URL into an `<img>`.
   */
  resolveImage(src: DslImageSource, signal?: AbortSignal): Promise<string>;
  /**
   * Called after a `submit_form` succeeded outside any DSL dialog (a form that
   * is the view itself, e.g. in a host-owned dialog), so the host can close
   * its container. Forms inside a DSL `open_dialog` close that dialog instead.
   */
  afterSubmit?(): void;
  /** Called when an expression fails at run time (never throws into the UI). */
  onExprError?(code: string, expression: string): void;
}

export const DslHostContext = createContext<DslHost | null>(null);

export function useDslHost(): DslHost {
  const host = useContext(DslHostContext);
  if (!host) throw new Error("DslHostContext is missing");
  return host;
}
