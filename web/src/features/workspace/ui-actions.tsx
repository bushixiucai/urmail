import { workspaceKeys } from "@/lib/query/workspace-keys";
import { useContext, useMemo, useState } from "react";
import {
  QueryClient,
  QueryClientContext,
  useQueries,
  useQuery,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useInRouterContext, useNavigate } from "react-router-dom";
import { loadTextdomain } from "@urmail/i18n";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import {
  executeWorkspaceFrameAction,
  WorkspaceAppFrame,
} from "./apps/workspace-app-frame";
import { DeclarativeViewPanel } from "@/features/declarative-apps/declarative-view";
import { useWorkspaceTheme } from "./workspace-theme-context";

export interface WorkspaceUIAction {
  plugin_id: string;
  id: string;
  point: string;
  label_key: string;
  label: string;
  page?: string;
  /** Declarative apps: the DSL view rendered in place of an iframe page. */
  view?: string;
  /** Declarative apps: the view's literal title (the button label). */
  title?: string;
  granted_scopes?: string[];
}

const fallbackClient = new QueryClient();
const noActions: WorkspaceUIAction[] = [];

export function useWorkspaceUIActionList(point: string) {
  const theme = useWorkspaceTheme();
  const client = useContext(QueryClientContext);
  const { i18n } = useTranslation();
  const locale = i18n?.resolvedLanguage || i18n?.language || "en";
  const address = getMailboxAddress();
  const query = useQuery(
    {
      queryKey: [
        ...workspaceKeys.appContributions(address || ""),
        "ui-actions",
        locale,
      ],
      queryFn: async ({ signal }) => {
        const { actions } = await mailboxRequest<{
          actions: WorkspaceUIAction[];
        }>("/api/v1/workspace/ui-actions", { signal });
        const bundles = new Map(
          await Promise.all(
            [...new Set(actions.map((a) => a.plugin_id))].map(
              async (id) =>
                [
                  id,
                  await loadTextdomain(`plugin:${id}`, locale).catch(
                    () => ({}) as Record<string, string>,
                  ),
                ] as const,
            ),
          ),
        );
        return actions.map((a) => ({
          ...a,
          // Declarative slot views have no textdomain: their title is the label.
          label: bundles.get(a.plugin_id)?.[a.label_key] || a.title || a.id,
        }));
      },
      enabled: Boolean(client && address && !theme?.safeMode?.active),
      staleTime: 10_000,
      retry: false,
    },
    client || fallbackClient,
  );
  return !address || theme?.safeMode?.active || query.isError
    ? noActions
    : (query.data ?? noActions).filter((a) => a.point === point);
}

export function invokeWorkspaceUIAction(
  action: WorkspaceUIAction,
  context: object,
) {
  return mailboxRequest<void>(
    `/api/v1/workspace/ui-actions/${encodeURIComponent(action.plugin_id)}/${encodeURIComponent(action.id)}`,
    { method: "POST", body: context },
  );
}

function WorkspaceActionPanelWithRouter({
  action,
  context,
  initialHeight,
  onDone,
}: {
  action: WorkspaceUIAction;
  context: object;
  initialHeight?: number;
  onDone?: () => void;
}) {
  const navigate = useNavigate();
  if (action.view) {
    return (
      <DeclarativeViewPanel
        appId={action.plugin_id}
        viewId={action.view}
        context={context as Record<string, unknown>}
        onSubmitted={onDone}
      />
    );
  }
  return (
    <WorkspaceAppFrame
      pluginId={action.plugin_id}
      entry={action.page}
      initialHeight={initialHeight}
      actionContext={context}
      grantedScopes={action.granted_scopes}
      title={action.label}
      onAction={(type, payload) =>
        executeWorkspaceFrameAction(type, payload, navigate)
      }
    />
  );
}

export function WorkspaceActionPanel({
  action,
  context,
  initialHeight,
  onDone,
}: {
  action: WorkspaceUIAction;
  context: object;
  /** Starting iframe height; the page can still `resize()` within host limits. */
  initialHeight?: number;
  /** A declarative view saved its form; a dialog host closes itself here. */
  onDone?: () => void;
}) {
  const inRouter = useInRouterContext();
  // DSL views need the router (navigation); outside one they are not rendered.
  if (action.view && !inRouter) return null;
  if (inRouter) {
    return (
      <WorkspaceActionPanelWithRouter
        action={action}
        context={context}
        initialHeight={initialHeight}
        onDone={onDone}
      />
    );
  }
  return (
    <WorkspaceAppFrame
      pluginId={action.plugin_id}
      entry={action.page}
      initialHeight={initialHeight}
      actionContext={context}
      grantedScopes={action.granted_scopes}
      title={action.label}
      onAction={(type, payload) =>
        executeWorkspaceFrameAction(type, payload, (to) => {
          window.location.assign(to);
        })
      }
    />
  );
}

/** Default iframe height (px) of an inline `panel` action before it resizes. */
const PANEL_INITIAL_HEIGHT = 160;

/**
 * Slots whose declarative views are cards, not buttons: the reading sidebar
 * shows the view in place (an iframe action of the same slot stays a button).
 */
const INLINE_VIEW_POINTS = new Set(["mail.reading.sidebar"]);

export function WorkspaceUIActions({
  point,
  context,
  only,
  plugin,
  display = "button",
  buttonClassName,
  viewContext,
}: {
  point: string;
  context: object;
  /**
   * Extra context for declarative (DSL) views only, e.g. the sender of the
   * open message. Iframe apps keep receiving just the contract's `context`.
   */
  viewContext?: Record<string, unknown>;
  only?: string;
  plugin?: string;
  /**
   * `button` (default): each action is a button; page actions open in a dialog.
   * `panel`: page actions render inline as a sandboxed iframe; page-less
   * actions stay buttons (they run the Provider `on_ui_action`).
   */
  display?: "button" | "panel";
  /** Extra classes for the action buttons (e.g. a denser header size). */
  buttonClassName?: string;
}) {
  const all = useWorkspaceUIActionList(point).filter(
    (a) => (!only || a.id === only) && (!plugin || a.plugin_id === plugin),
  );
  const inlineViews = INLINE_VIEW_POINTS.has(point);
  const isPanel = (a: WorkspaceUIAction) =>
    display === "panel" ? Boolean(a.page || a.view) : inlineViews && !!a.view;
  const panels = all.filter(isPanel);
  const actions = all.filter((a) => !isPanel(a));
  const contextOf = (a: WorkspaceUIAction): object =>
    a.view ? { ...context, ...viewContext } : context;
  const [open, setOpen] = useState<string>();
  const [pending, setPending] = useState<string>();
  const { t } = useTranslation();
  const key = (a: WorkspaceUIAction) => a.plugin_id + "/" + a.id;
  const selected = actions.find((a) => key(a) === open);
  if (!actions.length && !panels.length) return null;
  return (
    <>
      {panels.map((a) => (
        <div
          key={key(a)}
          className="mb-3 w-full last:mb-0"
          data-testid={`workspace-ui-panel-${key(a)}`}
        >
          <WorkspaceActionPanel
            action={a}
            context={contextOf(a)}
            initialHeight={PANEL_INITIAL_HEIGHT}
          />
        </div>
      ))}
      {actions.map((a) => (
        <Button
          key={key(a)}
          type="button"
          size="sm"
          variant="outline"
          className={buttonClassName}
          disabled={pending === key(a)}
          onClick={async () => {
            if (a.page || a.view) {
              setOpen(key(a));
              return;
            }
            setPending(key(a));
            try {
              await invokeWorkspaceUIAction(a, context);
            } catch {
              toast.error(t("error.PLUGIN_REQUEST_FAILED"));
            } finally {
              setPending(undefined);
            }
          }}
        >
          {a.label}
        </Button>
      ))}
      {selected && (
        <Dialog
          open
          onOpenChange={(v) => {
            if (!v) setOpen(undefined);
          }}
        >
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{selected.label}</DialogTitle>
            </DialogHeader>
            <WorkspaceActionPanel
              action={selected}
              context={contextOf(selected)}
              onDone={() => setOpen(undefined)}
            />
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}

/** Row badge (slot `mail.message.row.badge`): label already localized. */
export interface WorkspaceRowBadge {
  plugin_id: string;
  action_id: string;
  label: string;
  tone: "neutral" | "info" | "success" | "warning" | "danger";
}

const ROW_BADGE_MAX_UIDS = 100;
const ROW_BADGE_STALE_MS = 60_000;
const ROW_BADGE_TONES = new Set([
  "neutral",
  "info",
  "success",
  "warning",
  "danger",
]);
const noBadges = new Map<number, WorkspaceRowBadge[]>();

/**
 * Badges for the rows of the current page. Never per row: each enabled
 * `mail.message.row.badge` action gets ONE batch request for the page's UIDs
 * (at most 100), cached for 60s. Errors, including the server's 429 budget,
 * are swallowed so a slow or broken app can never degrade the list.
 */
export function useWorkspaceRowBadges({
  folder,
  uidValidity,
  uids,
}: {
  folder?: string;
  uidValidity?: number;
  uids: readonly number[];
}): Map<number, WorkspaceRowBadge[]> {
  const client = useContext(QueryClientContext);
  const { i18n } = useTranslation();
  const locale = i18n?.resolvedLanguage || i18n?.language || "en";
  const address = getMailboxAddress();
  const actions = useWorkspaceUIActionList("mail.message.row.badge").filter(
    (a) => !a.page,
  );
  const page = useMemo(
    () =>
      // First 100 rows in list order, then sorted so the cache key is stable.
      [...new Set(uids.filter((u) => Number.isInteger(u) && u > 0))]
        .slice(0, ROW_BADGE_MAX_UIDS)
        .sort((a, b) => a - b),
    [uids],
  );
  const pageKey = page.join(",");
  const results = useQueries(
    {
      queries: actions.map((a) => ({
        queryKey: [
          ...workspaceKeys.appContributions(address || ""),
          "row-badges",
          a.plugin_id,
          a.id,
          folder ?? "",
          uidValidity ?? 0,
          pageKey,
          locale,
        ],
        queryFn: async ({ signal }: { signal: AbortSignal }) => {
          try {
            const res = await mailboxRequest<{
              badges?: Record<string, { label_key: string; tone: string }>;
            }>(
              `/api/v1/workspace/ui-actions/${encodeURIComponent(a.plugin_id)}/${encodeURIComponent(a.id)}/badges`,
              {
                method: "POST",
                body: { folder, uid_validity: uidValidity, uids: page },
                signal,
              },
            );
            const bundle = await loadTextdomain(
              `plugin:${a.plugin_id}`,
              locale,
            ).catch(() => ({}) as Record<string, string>);
            const out: Record<string, WorkspaceRowBadge> = {};
            for (const [uid, badge] of Object.entries(res?.badges ?? {})) {
              const label = bundle[badge.label_key];
              if (!label) continue;
              out[uid] = {
                plugin_id: a.plugin_id,
                action_id: a.id,
                label,
                tone: ROW_BADGE_TONES.has(badge.tone)
                  ? (badge.tone as WorkspaceRowBadge["tone"])
                  : "neutral",
              };
            }
            return out;
          } catch {
            return {} as Record<string, WorkspaceRowBadge>;
          }
        },
        enabled: Boolean(client && address && folder && page.length),
        staleTime: ROW_BADGE_STALE_MS,
        gcTime: ROW_BADGE_STALE_MS * 2,
        retry: false,
        refetchOnWindowFocus: false,
      })),
      combine: (rs) => rs.map((r) => r.data),
    },
    client || fallbackClient,
  );
  return useMemo(() => {
    const merged = new Map<number, WorkspaceRowBadge[]>();
    for (const data of results) {
      for (const [uid, badge] of Object.entries(data ?? {})) {
        const list = merged.get(Number(uid)) ?? [];
        list.push(badge);
        merged.set(Number(uid), list);
      }
    }
    return merged.size ? merged : noBadges;
  }, [results]);
}
