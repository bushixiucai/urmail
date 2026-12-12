import { useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import type { Tone } from "@urmail/dsl";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { DslView, type DslComposerDraft } from "@/features/dsl-renderer";
import { executeWorkspaceFrameAction } from "@/features/workspace/apps/workspace-app-frame";
import { useWorkspaceTheme } from "@/features/workspace/workspace-theme-context";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { getDeclarativeViews } from "./api";
import { createMemberHost, sanitizeSlotContext } from "./member-host";
import type { DeclarativeViewsResponse } from "./types";

/**
 * Maps a DSL in-app route onto the workspace router. `/apps/…` is the DSL's
 * app-relative form of `/workspace/apps/…`; anything else outside the
 * workspace is refused (the host never navigates to arbitrary paths).
 */
export function toWorkspaceRoute(to: string): string | null {
  if (to === "/workspace" || to.startsWith("/workspace/")) return to;
  if (to === "/apps" || to.startsWith("/apps/")) return `/workspace${to}`;
  return null;
}

export function declarativeViewsKey(mailbox: string, appId: string) {
  return [
    ...workspaceKeys.appContributions(mailbox),
    "declarative",
    appId,
    "views",
  ] as const;
}

/**
 * The approved views of one declarative app. Disabled under safe mode, where
 * no app contribution may load.
 */
export function useDeclarativeViews(appId: string | undefined) {
  const safeMode = useWorkspaceTheme()?.safeMode?.active === true;
  const mailbox = getMailboxAddress() || "";
  return useQuery({
    queryKey: declarativeViewsKey(mailbox, appId ?? ""),
    queryFn: ({ signal }) => getDeclarativeViews(appId ?? "", signal),
    enabled: Boolean(appId) && !safeMode,
    staleTime: 10_000,
    retry: false,
  });
}

/**
 * Ties the renderer to the workspace: routing, composer prefill, toasts.
 * `slotContext` is the context of the mount point (message, contact, ...).
 */
export function useWorkspaceDslHost(
  appId: string,
  viewId: string,
  response: DeclarativeViewsResponse | undefined,
  slotContext?: Record<string, unknown>,
  onSubmitted?: () => void,
) {
  const navigate = useNavigate();
  const { i18n } = useTranslation();
  const locale = i18n.resolvedLanguage || i18n.language || "en";
  const address = getMailboxAddress() || "";
  const digest = response?.app.digest;
  // Value-keyed: a parent that rebuilds the same context object each render
  // must not reset the view's data sources.
  const slotKey = JSON.stringify(sanitizeSlotContext(slotContext));
  const submitted = useRef(onSubmitted);
  submitted.current = onSubmitted;
  return useMemo(
    () =>
      createMemberHost({
        appId,
        viewId,
        locale,
        user: { email: address },
        ctx: { app_version: response?.app.version ?? "" },
        slotContext: JSON.parse(slotKey) as Record<string, unknown>,
        onSubmitted: () => submitted.current?.(),
        navigate: (to) => {
          const route = toWorkspaceRoute(to);
          if (route) navigate(route);
        },
        openComposer: (draft: DslComposerDraft) =>
          executeWorkspaceFrameAction("openComposer", draft, navigate),
        notify: (message: string, tone: Tone) => {
          if (tone === "danger") toast.error(message);
          else if (tone === "warning") toast.warning(message);
          else toast.success(message);
        },
      }),
    // `digest` re-creates the host (and so resets sources) when the app updates.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [appId, viewId, locale, address, digest, navigate, slotKey],
  );
}

export function DeclarativeViewSkeleton() {
  return (
    <div className="space-y-3" data-testid="declarative-view-loading">
      <Skeleton className="h-6 w-48" />
      <Skeleton className="h-32 w-full" />
    </div>
  );
}

export function DeclarativeViewError({
  error,
  onRetry,
}: {
  error: unknown;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  const message = useApiErrorMessage();
  return (
    <div
      role="alert"
      data-testid="declarative-view-error"
      className="flex items-center justify-between gap-3 rounded-md border border-[var(--um-danger-border)] bg-[var(--um-danger-fill)] px-3 py-2 text-sm text-[var(--um-danger-text)]"
    >
      <span>{message(error)}</span>
      <Button type="button" variant="outline" size="sm" onClick={onRetry}>
        <RefreshCw className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
        {t("action.retry")}
      </Button>
    </div>
  );
}

/** Renders one named view of an already loaded app response. */
export function DeclarativeViewBody({
  appId,
  viewId,
  response,
  className,
  context,
  onSubmitted,
}: {
  appId: string;
  viewId: string;
  response: DeclarativeViewsResponse;
  className?: string;
  /** Slot context when the view is mounted in a core surface. */
  context?: Record<string, unknown>;
  /** Called after a form of the view was saved (lets a host dialog close). */
  onSubmitted?: () => void;
}) {
  const { t } = useTranslation();
  const host = useWorkspaceDslHost(
    appId,
    viewId,
    response,
    context,
    onSubmitted,
  );
  const view = response.views.find((v) => v.id === viewId);
  if (!view) {
    return (
      <p
        role="status"
        data-testid="declarative-view-missing"
        className="text-sm text-muted-foreground"
      >
        {t("declarative_app.view_missing")}
      </p>
    );
  }
  // A new slot context (another message / contact) or a new approved version
  // is a different view instance: remounting resets state and reloads sources.
  return (
    <DslView
      key={`${response.app.digest ?? ""}|${JSON.stringify(sanitizeSlotContext(context))}`}
      document={view.dsl}
      host={host}
      className={className}
    />
  );
}

/**
 * Loads an app and renders one of its views. This is the component behind
 * `ui.action` panels and home widgets; the full page adds navigation on top.
 */
export function DeclarativeViewPanel({
  appId,
  viewId,
  className,
  context,
  onSubmitted,
}: {
  appId: string;
  viewId: string;
  className?: string;
  /** Slot context (`ctx.*` in the view): folder / uid, sender, contact email, ... */
  context?: Record<string, unknown>;
  /** Called after a form of the view was saved (lets a host dialog close). */
  onSubmitted?: () => void;
}) {
  const query = useDeclarativeViews(appId);
  if (query.isPending) {
    return query.fetchStatus === "idle" ? null : <DeclarativeViewSkeleton />;
  }
  if (query.isError) {
    return (
      <DeclarativeViewError
        error={query.error}
        onRetry={() => void query.refetch()}
      />
    );
  }
  return (
    <DeclarativeViewBody
      appId={appId}
      viewId={viewId}
      response={query.data}
      className={className}
      context={context}
      onSubmitted={onSubmitted}
    />
  );
}
