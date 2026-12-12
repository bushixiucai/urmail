import { useMemo } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import {
  DeclarativeViewBody,
  DeclarativeViewError,
  DeclarativeViewSkeleton,
  useDeclarativeViews,
} from "./declarative-view";
import type { DeclarativeNavItem, DeclarativeViewsResponse } from "./types";

/** Nav entries of an app: its `nav` declaration, or one entry per view. */
export function appNavItems(
  response: DeclarativeViewsResponse,
): DeclarativeNavItem[] {
  const known = new Set(response.views.map((v) => v.id));
  const declared = (response.nav ?? [])
    .filter((n) => known.has(n.view))
    .sort((a, b) => (a.order ?? 0) - (b.order ?? 0));
  if (declared.length > 0) return declared;
  return response.views.map((v) => ({ id: v.id, label: v.title, view: v.id }));
}

export function appViewHref(appId: string, viewId: string): string {
  return `/workspace/apps/${encodeURIComponent(appId)}/${encodeURIComponent(viewId)}`;
}

/**
 * Full-page body of a declarative app (`app.nav` mount): a view switcher built
 * from the app's nav declaration and the active DSL view. Access is enforced
 * by the server; a revoked or disabled app simply answers with an error.
 */
export function DeclarativeAppContent({
  appId,
  viewId,
}: {
  appId: string;
  viewId?: string;
}) {
  const { t } = useTranslation();
  const query = useDeclarativeViews(appId);
  const nav = useMemo(
    () => (query.data ? appNavItems(query.data) : []),
    [query.data],
  );
  const activeView = viewId ?? nav[0]?.view;

  if (query.isPending) {
    return (
      <div className="px-4 py-4 md:px-6">
        {query.fetchStatus === "idle" ? null : <DeclarativeViewSkeleton />}
      </div>
    );
  }
  if (query.isError) {
    return (
      <div className="px-4 py-4 md:px-6">
        <DeclarativeViewError
          error={query.error}
          onRetry={() => void query.refetch()}
        />
      </div>
    );
  }
  const response = query.data;
  return (
    <div
      className="flex flex-1 flex-col gap-4 px-4 py-4 md:px-6"
      data-testid="declarative-app-content"
    >
      <div className="flex flex-wrap items-center gap-2">
        {response.app.unsigned && (
          <Badge variant="outline" data-testid="declarative-unsigned-badge">
            {t("declarative_app.unsigned_badge")}
          </Badge>
        )}
        {nav.length > 1 && (
          <nav
            aria-label={t("declarative_app.nav_label")}
            className="flex flex-wrap gap-1"
          >
            {nav.map((item) => {
              const active = item.view === activeView;
              return (
                <Link
                  key={item.id}
                  to={appViewHref(appId, item.view)}
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "rounded-md px-3 py-1.5 text-sm transition-colors",
                    active
                      ? "bg-[var(--um-surface-muted)] font-medium text-[var(--um-ink)]"
                      : "text-[var(--um-ink-secondary)] hover:bg-[var(--um-surface-muted)]",
                  )}
                >
                  {item.label}
                </Link>
              );
            })}
          </nav>
        )}
      </div>
      {activeView ? (
        <DeclarativeViewBody
          key={`${appId}/${activeView}`}
          appId={appId}
          viewId={activeView}
          response={response}
        />
      ) : (
        <p role="status" className="text-sm text-muted-foreground">
          {t("declarative_app.no_views")}
        </p>
      )}
    </div>
  );
}
