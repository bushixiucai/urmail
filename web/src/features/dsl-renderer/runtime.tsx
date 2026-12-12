import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import type { Action, DslDocument, DslNode } from "@urmail/dsl";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { ExternalLinkDialog } from "./external-link-dialog";
import {
  isInternalRoute,
  resolveParams,
  parseExternalUrl,
  resolveDyn,
  toText,
  type DslScope,
} from "./eval";
import { DslHostContext, type DslHost, type DslRow } from "./host";
import { useSources, type SourceState } from "./use-sources";

/** A form registers itself so a `submit_form` elsewhere can validate and read it. */
export interface FormHandle {
  validate(): boolean;
  values(): Record<string, unknown>;
}

export interface RunExtra {
  row?: unknown;
  input?: unknown;
}

export interface DslRuntime {
  doc: DslDocument;
  host: DslHost;
  state: Record<string, unknown>;
  sources: Record<string, SourceState>;
  loadMore(name: string): void;
  reload(): void;
  scope(extra?: RunExtra): DslScope;
  resolve(value: unknown, extra?: RunExtra): unknown;
  text(value: unknown, extra?: RunExtra): string;
  /**
   * Runs an action list. `path` is the JSON Pointer of the list inside the
   * document (needed by `submit_form`); synthetic lists pass `""`.
   * Resolves to `false` when the chain was aborted.
   */
  run(
    actions: Action[] | undefined,
    path: string,
    extra?: RunExtra,
  ): Promise<boolean>;
  openExternal(url: string): void;
  registerForm(id: string, handle: FormHandle): () => void;
  /** Renders a node; `path` is its JSON Pointer in the document. */
  renderNode: (node: DslNode, path: string) => ReactNode;
}

const RuntimeContext = createContext<DslRuntime | null>(null);

export function useRuntime(): DslRuntime {
  const rt = useContext(RuntimeContext);
  if (!rt) throw new Error("DSL runtime is missing");
  return rt;
}

/** The row of the enclosing list / table / board / timeline item. */
export const RowContext = createContext<DslRow | undefined>(undefined);

/** Resolves a Dyn value in the scope of the current row. */
export function useResolve() {
  const rt = useRuntime();
  const row = useContext(RowContext);
  return useCallback(
    (value: unknown, extra?: RunExtra) => rt.resolve(value, { row, ...extra }),
    [rt, row],
  );
}

export function useText() {
  const resolve = useResolve();
  return useCallback(
    (value: unknown, extra?: RunExtra) => toText(resolve(value, extra)),
    [resolve],
  );
}

/** Runs an action list in the scope of the current row. */
export function useRunActions() {
  const rt = useRuntime();
  const row = useContext(RowContext);
  return useCallback(
    (actions: Action[] | undefined, path: string, extra?: RunExtra) =>
      rt.run(actions, path, { row, ...extra }),
    [rt, row],
  );
}

interface DialogState {
  title: string;
  size: "sm" | "md" | "lg";
  content: DslNode;
  path: string;
  row?: DslRow;
}

const DIALOG_SIZE: Record<DialogState["size"], string> = {
  sm: "max-w-sm",
  md: "max-w-lg",
  lg: "max-w-3xl",
};

function errorCode(err: unknown): string | undefined {
  return err && typeof err === "object" && "code" in err
    ? String((err as { code: unknown }).code)
    : undefined;
}

function isPlain(v: unknown): boolean {
  if (v === null) return true;
  switch (typeof v) {
    case "string":
    case "number":
    case "boolean":
      return true;
    default:
      return false;
  }
}

/** Keeps only scalar fields (and scalar arrays) of a row; the server only accepts those. */
export function plainRow(row: unknown): Record<string, unknown> | undefined {
  if (!row || typeof row !== "object" || Array.isArray(row)) return undefined;
  const out: Record<string, unknown> = {};
  let n = 0;
  for (const [k, v] of Object.entries(row)) {
    if (k.startsWith("__") || k.length > 64) continue;
    if (isPlain(v) || (Array.isArray(v) && v.every(isPlain))) {
      out[k] = v;
      if (++n >= 64) break;
    }
  }
  return out;
}

function newRequestId(): string {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) {
    return crypto.randomUUID();
  }
  return `req-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export interface DslRuntimeProviderProps {
  doc: DslDocument;
  host: DslHost;
  renderNode: DslRuntime["renderNode"];
  children: ReactNode;
}

export function DslRuntimeProvider({
  doc,
  host,
  renderNode,
  children,
}: DslRuntimeProviderProps) {
  const { t } = useTranslation();
  const [state, setState] = useState<Record<string, unknown>>(() => ({
    ...(doc.state ?? {}),
  }));
  const { sources, loadMore, reload } = useSources(doc, host, state);
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [externalUrl, setExternalUrl] = useState<URL | null>(null);
  const [confirm, setConfirm] = useState<{
    resolve: (ok: boolean) => void;
  } | null>(null);
  const forms = useRef(new Map<string, FormHandle>());
  // JSON Pointer of the open dialog's content; actions below it close it on success.
  const dialogPath = useRef<string | null>(null);
  dialogPath.current = dialog?.path ?? null;

  // The newest values, read by actions that outlive a render.
  const live = useRef({ state, sources, doc, host });
  live.current = { state, sources, doc, host };

  const scope = useCallback((extra?: RunExtra): DslScope => {
    const { state: s, sources: src, host: h } = live.current;
    const data: Record<string, unknown> = {};
    for (const [name, st] of Object.entries(src)) {
      data[name] = { items: st.items, value: st.value, count: st.count };
    }
    return {
      state: s,
      row: extra?.row,
      input: extra?.input,
      user: h.user ?? {},
      data,
      ctx: { app_id: h.appId, locale: h.locale ?? "", ...(h.ctx ?? {}) },
    };
  }, []);

  const resolve = useCallback(
    (value: unknown, extra?: RunExtra) =>
      resolveDyn(value, scope(extra), live.current.host.onExprError),
    [scope],
  );

  const text = useCallback(
    (value: unknown, extra?: RunExtra) => toText(resolve(value, extra)),
    [resolve],
  );

  const openExternal = useCallback((url: string) => {
    const parsed = parseExternalUrl(url);
    if (parsed) setExternalUrl(parsed.url);
  }, []);

  const registerForm = useCallback((id: string, handle: FormHandle) => {
    forms.current.set(id, handle);
    return () => {
      if (forms.current.get(id) === handle) forms.current.delete(id);
    };
  }, []);

  const askConfirm = useCallback(
    () =>
      new Promise<boolean>((resolveConfirm) => {
        setConfirm({ resolve: resolveConfirm });
      }),
    [],
  );

  const run = useCallback(
    async (
      actions: Action[] | undefined,
      path: string,
      extra?: RunExtra,
      depth = 0,
    ): Promise<boolean> => {
      if (!actions || depth > 4) return true;
      const h = () => live.current.host;
      for (let i = 0; i < actions.length; i++) {
        const action = actions[i];
        const at = `${path}/${i}`;
        try {
          switch (action.type) {
            case "navigate": {
              const to = toText(resolve(action.to, extra));
              if (isInternalRoute(to)) h().navigate(to);
              else openExternal(to);
              break;
            }
            case "open_dialog": {
              const row = extra?.row;
              setDialog({
                title: toText(resolve(action.title, extra)),
                size: action.size ?? "md",
                content: action.content,
                path: `${at}/content`,
                row:
                  row && typeof row === "object" && !Array.isArray(row)
                    ? (row as DslRow)
                    : undefined,
              });
              break;
            }
            case "notify": {
              h().notify(
                toText(resolve(action.message, extra)),
                action.tone ?? "info",
              );
              break;
            }
            case "set_state": {
              const value = resolve(action.value, extra);
              setState((prev) => ({ ...prev, [action.key]: value }));
              // Later actions of the same list see the new value.
              live.current = {
                ...live.current,
                state: { ...live.current.state, [action.key]: value },
              };
              break;
            }
            case "open_composer": {
              h().openComposer({
                to: toText(resolve(action.to, extra)) || undefined,
                cc: toText(resolve(action.cc, extra)) || undefined,
                bcc: toText(resolve(action.bcc, extra)) || undefined,
                subject: toText(resolve(action.subject, extra)) || undefined,
                body: toText(resolve(action.body, extra)) || undefined,
              });
              break;
            }
            case "submit_form": {
              let input: Record<string, unknown> = {};
              if (action.form) {
                const handle = forms.current.get(action.form);
                if (!handle) throw new Error("form not found");
                if (!handle.validate()) return false;
                input = handle.values();
              } else if (extra?.input && typeof extra.input === "object") {
                // e.g. board `on_move` supplies `input.id` / `input.to`.
                input = { ...(extra.input as Record<string, unknown>) };
              }
              const req = {
                path: at,
                form: action.form,
                input,
                row: plainRow(extra?.row),
                state: { ...live.current.state },
                requestId: newRequestId(),
                action,
              };
              try {
                await h().submitForm(req);
              } catch (err) {
                if (errorCode(err) !== "CONFIRMATION_REQUIRED") throw err;
                if (!(await askConfirm())) return false;
                await h().submitForm({ ...req, confirmed: true });
              }
              reload();
              // A saved form is done: close its dialog (or the host's container)
              // so it cannot be submitted a second time by accident.
              const openAt = dialogPath.current;
              if (openAt !== null && at.startsWith(`${openAt}/`)) {
                setDialog(null);
              } else if (openAt === null) {
                h().afterSubmit?.();
              }
              if (action.then?.length) {
                const ok = await run(
                  action.then,
                  `${at}/then`,
                  { ...extra, input },
                  depth + 1,
                );
                if (!ok) return false;
              }
              break;
            }
            case "invoke": {
              const params = resolveParams(
                action.params,
                scope(extra),
                h().onExprError,
              );
              await h().invoke({
                target: action.target,
                name: action.name,
                params,
                path: at,
              });
              reload();
              if (action.then?.length) {
                const ok = await run(
                  action.then,
                  `${at}/then`,
                  extra,
                  depth + 1,
                );
                if (!ok) return false;
              }
              break;
            }
            default:
              // Unknown action types never come out of validation; ignore.
              break;
          }
        } catch (err) {
          const code = errorCode(err);
          h().notify(
            code
              ? t(`error.${code}`, { defaultValue: t("dsl.action_failed") })
              : t("dsl.action_failed"),
            "danger",
          );
          return false;
        }
      }
      return true;
    },
    [askConfirm, openExternal, reload, resolve, scope, t],
  );

  const runtime = useMemo<DslRuntime>(
    () => ({
      doc,
      host,
      state,
      sources,
      loadMore,
      reload,
      scope,
      resolve,
      text,
      run: (actions, path, extra) => run(actions, path, extra),
      openExternal,
      registerForm,
      renderNode,
    }),
    [
      doc,
      host,
      state,
      sources,
      loadMore,
      reload,
      scope,
      resolve,
      text,
      run,
      openExternal,
      registerForm,
      renderNode,
    ],
  );

  return (
    <DslHostContext.Provider value={host}>
      <RuntimeContext.Provider value={runtime}>
        {children}
        <Dialog
          open={dialog !== null}
          onOpenChange={(open) => {
            if (!open) setDialog(null);
          }}
        >
          <DialogContent
            className={dialog ? DIALOG_SIZE[dialog.size] : undefined}
            data-testid="dsl-dialog"
          >
            <DialogHeader>
              <DialogTitle>
                {dialog?.title || t("dsl.dialog.title")}
              </DialogTitle>
              <DialogDescription className="sr-only">
                {dialog?.title || t("dsl.dialog.title")}
              </DialogDescription>
            </DialogHeader>
            {dialog && (
              <RowContext.Provider value={dialog.row}>
                {renderNode(dialog.content, dialog.path)}
              </RowContext.Provider>
            )}
          </DialogContent>
        </Dialog>
        <ExternalLinkDialog
          url={externalUrl}
          onClose={() => setExternalUrl(null)}
        />
        <ConfirmDialog
          open={confirm !== null}
          onOpenChange={(open) => {
            if (!open && confirm) {
              confirm.resolve(false);
              setConfirm(null);
            }
          }}
          title={t("dsl.confirm.title")}
          description={t("dsl.confirm.description")}
          confirmLabel={t("dsl.confirm.ok")}
          cancelLabel={t("dsl.confirm.cancel")}
          destructive
          onConfirm={() => {
            confirm?.resolve(true);
            setConfirm(null);
          }}
        />
      </RuntimeContext.Provider>
    </DslHostContext.Provider>
  );
}
