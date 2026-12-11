import { workspaceKeys } from "@/lib/query/workspace-keys";
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { PluginIcon } from "../components/plugin-icon";
import { useWorkspaceTheme } from "../workspace-theme-context";
import type {
  CoreHomeWidgetDefinition,
  HomeWidgetSize,
} from "./workspace-home-widgets";

interface ProviderWidget {
  plugin_id: string;
  id: string;
  name: string;
  size: HomeWidgetSize;
  refresh_seconds?: number;
}
interface WidgetData {
  title: string;
  count?: number;
  icon?: string;
  items?: { title: string; count?: number; icon?: string; link?: string }[];
}

function ProviderWidgetCard({
  widget,
  mailbox,
}: {
  widget: ProviderWidget;
  mailbox: string;
}) {
  const { t } = useTranslation();
  const query = useQuery({
    queryKey: [
      ...workspaceKeys.appContributions(mailbox),
      "widget",
      widget.plugin_id,
      widget.id,
    ],
    queryFn: ({ signal }) =>
      mailboxRequest<WidgetData>(
        `/api/v1/workspace/widgets/${encodeURIComponent(widget.plugin_id)}/${encodeURIComponent(widget.id)}`,
        { signal },
      ),
    refetchInterval: widget.refresh_seconds
      ? widget.refresh_seconds * 1000
      : false,
    retry: false,
  });
  const data = query.isError ? undefined : query.data;
  return (
    <section className="h-full px-5 py-4 text-[var(--um-ink)]">
      <header className="flex items-center gap-2">
        {data?.icon && <PluginIcon name={data.icon} />}
        <h3 className="flex-1 truncate text-xs font-medium text-[var(--um-ink-muted)]">
          {data?.title || widget.name || widget.id}
        </h3>
        <Button
          variant="ghost"
          size="icon"
          aria-label={t("action.refresh")}
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw className="h-4 w-4" />
        </Button>
      </header>
      {query.isPending && <p role="status">{t("common.loading")}</p>}
      {query.isError && <p role="alert">{t("error.PLUGIN_REQUEST_FAILED")}</p>}
      {data?.count !== undefined && (
        <p className="mt-1.5 text-2xl font-semibold leading-tight tracking-[-0.02em] tabular-nums">
          {data.count}
        </p>
      )}
      {!!data?.items?.length && (
        <ul className="mt-2 divide-y divide-[var(--um-border)]">
          {data.items.map((item, i) => (
            <li key={i} className="flex items-center gap-2 py-1.5 text-[13px]">
              {item.icon && <PluginIcon name={item.icon} />}
              {item.link ? (
                <Link
                  className="flex-1 underline underline-offset-4"
                  to={item.link}
                >
                  {item.title}
                </Link>
              ) : (
                <span className="flex-1">{item.title}</span>
              )}
              {item.count !== undefined && <span>{item.count}</span>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

export function useProviderWidgets(mailbox: string) {
  const disabled = useWorkspaceTheme()?.safeMode?.active === true;
  const { data, isError } = useQuery({
    queryKey: [...workspaceKeys.appContributions(mailbox), "widgets"],
    queryFn: ({ signal }) =>
      mailboxRequest<{ widgets: ProviderWidget[] }>(
        "/api/v1/workspace/widgets",
        { signal },
      ),
    enabled: Boolean(mailbox) && !disabled,
    retry: false,
    staleTime: 10_000,
  });
  return useMemo<CoreHomeWidgetDefinition[]>(
    () =>
      disabled || isError
        ? []
        : (data?.widgets ?? []).map((widget) => ({
            id: `plugin:${widget.plugin_id}/${widget.id}`,
            titleKey: `plugin.${widget.plugin_id}.widget.${widget.id}`,
            titleFallback: widget.name
              ? widget.name + " · " + widget.id
              : widget.id,
            slot: "kpi",
            defaultSize: widget.size,
            render: () => (
              <ProviderWidgetCard widget={widget} mailbox={mailbox} />
            ),
          })),
    [data, disabled, isError, mailbox],
  );
}
