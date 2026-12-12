import { useMemo } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  isDeclarativeWorkspaceApp,
  normalizeWorkspaceApps,
  type WorkspaceAppsResponse,
} from "@/features/workspace/apps/workspace-apps-model";
import type {
  CoreHomeWidgetDefinition,
  HomeWidgetSize,
} from "@/features/workspace/home/workspace-home-widgets";
import { useWorkspaceTheme } from "@/features/workspace/workspace-theme-context";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { getDeclarativeViews } from "./api";
import { DeclarativeViewBody, declarativeViewsKey } from "./declarative-view";

function widgetSize(size: string | undefined): HomeWidgetSize {
  return size === "1x1" ? "1x1" : "2x1";
}

/**
 * Home widgets (`dashboard.widget` mount) of the member's enabled declarative
 * apps. Nothing is requested under safe mode.
 */
export function useDeclarativeWidgets(
  mailbox: string,
): CoreHomeWidgetDefinition[] {
  const safeMode = useWorkspaceTheme()?.safeMode?.active === true;
  const enabled = Boolean(mailbox) && !safeMode;
  const apps = useQuery({
    queryKey: workspaceKeys.apps(mailbox),
    queryFn: async () =>
      normalizeWorkspaceApps(
        await mailboxRequest<WorkspaceAppsResponse>(
          "/api/v1/mailbox/workspace/apps",
        ),
      ),
    enabled,
    retry: false,
    staleTime: 10_000,
  });
  const declarativeIds = useMemo(
    () =>
      (apps.data ?? [])
        .filter((a) => isDeclarativeWorkspaceApp(a) && a.connected)
        .map((a) => a.plugin_id),
    [apps.data],
  );
  const viewData = useQueries({
    combine: (results) => results.map((r) => r.data),
    queries: declarativeIds.map((id) => ({
      queryKey: declarativeViewsKey(mailbox, id),
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        getDeclarativeViews(id, signal),
      enabled,
      retry: false,
      staleTime: 10_000,
    })),
  });

  return useMemo(() => {
    if (!enabled) return [];
    const out: CoreHomeWidgetDefinition[] = [];
    viewData.forEach((data, i) => {
      if (!data) return;
      const appId = declarativeIds[i];
      for (const widget of data.dashboard_widgets ?? []) {
        out.push({
          id: `declarative:${appId}/${widget.id}`,
          // Not a catalogue key on purpose: the widget title comes from the app.
          titleKey: `declarative.${appId}.widget.${widget.id}`,
          titleFallback: widget.title || widget.id,
          slot: "overview",
          defaultSize: widgetSize(widget.size),
          render: () => (
            <section
              className="h-full px-5 py-4 text-[var(--um-ink)]"
              data-testid={`declarative-widget-${appId}-${widget.id}`}
            >
              <h3 className="mb-2 truncate text-xs font-medium text-[var(--um-ink-muted)]">
                {widget.title || widget.id}
              </h3>
              <DeclarativeViewBody
                appId={appId}
                viewId={widget.view}
                response={data}
              />
            </section>
          ),
        });
      }
    });
    return out;
  }, [enabled, viewData, declarativeIds]);
}
