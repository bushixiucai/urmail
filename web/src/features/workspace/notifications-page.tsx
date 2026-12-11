import { useMemo, useState } from "react";
import { Bell, Check, CheckCheck, SlidersHorizontal } from "lucide-react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Switch } from "@/components/ui/switch";
import { ConsoleTabs, type ConsoleTabItem } from "@/components/console";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { WorkspacePageHeader } from "./components/workspace-page-header";

const base = "/api/v1/workspace/notifications";

const CORE_EVENT_ORDER: Record<string, number> = {
  "calendar.invitation": 0,
  "task.assigned": 1,
  "task.due": 2,
  "note.comment": 3,
  "security.alert": 4,
};

type NotificationTab = "feed" | "preferences";

interface Notice {
  id: number;
  source_app: string;
  type_id: string;
  title_key: string;
  body_key?: string;
  params: Record<string, unknown>;
  link?: string;
  created_unix: number;
  read_unix?: number;
}

interface Preference {
  source_app: string;
  type_id: string;
  channel: string;
  channel_label?: string;
  enabled: boolean;
  mandatory: boolean;
}

interface PreferenceUpdatePayload {
  source_app: string;
  type_id: string;
  channel: string;
  enabled: boolean;
}

interface ChannelColumn {
  id: string;
  label: string;
}

interface EventMatrixRow {
  key: string;
  source_app: string;
  type_id: string;
  mandatoryInapp: boolean;
  cells: Record<string, Preference>;
}

function humanizeChannelToken(raw: string): string {
  return raw
    .trim()
    .split(/[-_/:.\s]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

function resolveExternalChannelLabel(channel: string, label?: string): string {
  const trimmed = label?.trim();
  if (trimmed) return trimmed;
  const withoutPrefix = channel.startsWith("plugin:")
    ? channel.slice("plugin:".length)
    : channel;
  const slashIndex = withoutPrefix.indexOf("/");
  if (slashIndex >= 0) {
    const channelPart = withoutPrefix.slice(slashIndex + 1);
    const pluginPart = withoutPrefix.slice(0, slashIndex);
    return (
      humanizeChannelToken(channelPart) || humanizeChannelToken(pluginPart)
    );
  }
  return humanizeChannelToken(withoutPrefix);
}

function buildPreferenceMatrix(
  prefs: Preference[],
  inappLabel: string,
): { columns: ChannelColumn[]; rows: EventMatrixRow[] } {
  const filtered = prefs.filter(
    (pref) =>
      pref.source_app !== "core:mail" && pref.type_id !== "mail.received",
  );
  if (filtered.length === 0) {
    return { columns: [], rows: [] };
  }

  const columns: ChannelColumn[] = [];
  const seenChannels = new Set<string>();
  const hasInapp = filtered.some((pref) => pref.channel === "inapp");
  if (hasInapp) {
    columns.push({ id: "inapp", label: inappLabel });
    seenChannels.add("inapp");
  }
  for (const pref of filtered) {
    if (seenChannels.has(pref.channel)) continue;
    seenChannels.add(pref.channel);
    columns.push({
      id: pref.channel,
      label: resolveExternalChannelLabel(pref.channel, pref.channel_label),
    });
  }

  const rowMap = new Map<string, EventMatrixRow>();
  for (const pref of filtered) {
    const key = `${pref.source_app}:${pref.type_id}`;
    let row = rowMap.get(key);
    if (!row) {
      row = {
        key,
        source_app: pref.source_app,
        type_id: pref.type_id,
        mandatoryInapp: false,
        cells: {},
      };
      rowMap.set(key, row);
    }
    row.cells[pref.channel] = pref;
    if (pref.channel === "inapp" && pref.mandatory) {
      row.mandatoryInapp = true;
    }
  }

  const rows = Array.from(rowMap.values()).sort((a, b) => {
    const orderA = CORE_EVENT_ORDER[a.type_id] ?? 100;
    const orderB = CORE_EVENT_ORDER[b.type_id] ?? 100;
    return orderA - orderB;
  });

  return { columns, rows };
}

export function NotificationBell({
  scope,
  enabled,
}: {
  scope: string;
  enabled: boolean;
}) {
  const { t } = useTranslation();
  const unread = useQuery({
    queryKey: ["workspace", "notification-unread", scope],
    queryFn: ({ signal }) =>
      mailboxRequest<{ items: Notice[] }>(base + "?unread=true&limit=1", {
        signal,
      }),
    enabled,
    refetchInterval: 60000,
  });
  const label = t("workspace.notifications.title");
  return (
    <Link
      aria-label={
        unread.data?.items?.length
          ? t("workspace.notifications.unread_title")
          : label
      }
      title={label}
      to="/workspace/notifications"
      className="relative inline-flex h-8 w-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
    >
      <Bell className="h-4 w-4" aria-hidden="true" />
      {!!unread.data?.items?.length && (
        <span className="absolute right-1.5 top-1.5 h-2 w-2 rounded-full bg-primary" />
      )}
    </Link>
  );
}

export function NotificationsPage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const prefs = location.pathname.endsWith("/preferences");
  const activeTab: NotificationTab = prefs ? "preferences" : "feed";
  const [unread, setUnread] = useState(false);
  const scope = (getMailboxAddress() || "").toLowerCase();
  const client = useQueryClient();

  const inbox = useInfiniteQuery({
    queryKey: ["workspace", "notification-feed", scope, unread],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) =>
      mailboxRequest<{ items: Notice[] }>(
        base + `?before_id=${pageParam}&limit=30&unread=${unread}`,
        { signal },
      ),
    getNextPageParam: (page) =>
      page.items.length === 30 ? page.items[29].id : undefined,
    enabled: !prefs,
  });

  const preferences = useQuery({
    queryKey: ["workspace", "notification-preferences", scope],
    queryFn: ({ signal }) =>
      mailboxRequest<{ preferences: Preference[] }>(base + "/preferences", {
        signal,
      }),
    enabled: prefs,
  });

  const mark = useMutation({
    mutationFn: (id: number) =>
      mailboxRequest(base + `/${id}/read`, { method: "PATCH" }),
    onSuccess: () =>
      Promise.all([
        client.invalidateQueries({
          queryKey: ["workspace", "notification-feed", scope],
        }),
        client.invalidateQueries({
          queryKey: ["workspace", "notification-unread", scope],
        }),
      ]),
  });

  const markAll = useMutation({
    mutationFn: async (ids: number[]) => {
      await Promise.all(
        ids.map((id) =>
          mailboxRequest(base + `/${id}/read`, { method: "PATCH" }),
        ),
      );
    },
    onSuccess: () =>
      Promise.all([
        client.invalidateQueries({
          queryKey: ["workspace", "notification-feed", scope],
        }),
        client.invalidateQueries({
          queryKey: ["workspace", "notification-unread", scope],
        }),
      ]),
  });

  const update = useMutation({
    mutationFn: (pref: PreferenceUpdatePayload) =>
      mailboxRequest(base + "/preferences", { method: "PUT", body: pref }),
    onSuccess: () =>
      client.invalidateQueries({
        queryKey: ["workspace", "notification-preferences", scope],
      }),
  });

  const tabs: ConsoleTabItem<NotificationTab>[] = [
    {
      id: "feed",
      label: t("workspace.notifications.title"),
      icon: Bell,
    },
    {
      id: "preferences",
      label: t("workspace.notifications.preferences"),
      icon: SlidersHorizontal,
    },
  ];

  const inappLabel = t("workspace.notifications.inapp");
  const matrix = useMemo(
    () =>
      buildPreferenceMatrix(preferences.data?.preferences ?? [], inappLabel),
    [preferences.data?.preferences, inappLabel],
  );

  const items = useMemo(
    () => inbox.data?.pages.flatMap((page) => page.items) ?? [],
    [inbox.data?.pages],
  );
  const unreadItems = useMemo(
    () => items.filter((item) => !item.read_unix),
    [items],
  );
  const error =
    (prefs ? preferences.error : inbox.error) ||
    mark.error ||
    markAll.error ||
    update.error;

  return (
    <section className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <div className="mx-auto w-full max-w-4xl px-4 md:px-6">
        <WorkspacePageHeader
          title={t("workspace.notifications.title")}
          borderless
          className="px-0 md:px-0"
        />
        <ConsoleTabs
          tabs={tabs}
          value={activeTab}
          onChange={(next) =>
            navigate(
              next === "preferences"
                ? "/workspace/notifications/preferences"
                : "/workspace/notifications",
            )
          }
        />

        <div className="space-y-4 py-4 md:py-6">
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {t("workspace.notifications.failed")}
            </p>
          )}
          {(prefs ? preferences.isLoading : inbox.isLoading) && (
            <p role="status" className="text-sm text-muted-foreground">
              {t("common.loading")}
            </p>
          )}

          {prefs ? (
            <div className="overflow-hidden rounded-lg border border-border/70 bg-card">
              {preferences.isSuccess && matrix.rows.length === 0 ? (
                <div className="p-4">
                  <EmptyState
                    icon={<SlidersHorizontal className="h-5 w-5" />}
                    title={t("workspace.notifications.empty")}
                  />
                </div>
              ) : (
                matrix.rows.length > 0 && (
                  <div className="overflow-x-auto">
                    <table className="w-full text-sm">
                      <thead>
                        <tr className="border-b border-border/60 bg-muted/30">
                          <th
                            scope="col"
                            className="px-4 py-3 text-left font-medium text-muted-foreground"
                          >
                            {t("workspace.notifications.title")}
                          </th>
                          {matrix.columns.map((col) => (
                            <th
                              key={col.id}
                              scope="col"
                              className="whitespace-nowrap px-4 py-3 text-center font-medium text-muted-foreground"
                            >
                              {col.label}
                            </th>
                          ))}
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-border/60">
                        {matrix.rows.map((row) => {
                          const eventLabel = t(
                            "workspace.notifications." + row.type_id,
                            { defaultValue: row.type_id },
                          );
                          return (
                            <tr key={row.key}>
                              <td className="px-4 py-3.5">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="font-medium text-foreground">
                                    {eventLabel}
                                  </span>
                                  {row.mandatoryInapp && (
                                    <Badge
                                      variant="secondary"
                                      className="text-[11px] font-normal text-muted-foreground"
                                    >
                                      {t("workspace.notifications.mandatory")}
                                    </Badge>
                                  )}
                                </div>
                              </td>
                              {matrix.columns.map((col) => {
                                const cell = row.cells[col.id];
                                if (!cell) {
                                  return (
                                    <td
                                      key={col.id}
                                      className="px-4 py-3.5 text-center text-muted-foreground/50"
                                    >
                                      —
                                    </td>
                                  );
                                }
                                const locked =
                                  cell.channel === "inapp" && cell.mandatory;
                                return (
                                  <td
                                    key={col.id}
                                    className="px-4 py-3.5 text-center"
                                  >
                                    <div className="inline-flex items-center justify-center">
                                      <Switch
                                        checked={locked ? true : cell.enabled}
                                        disabled={locked || update.isPending}
                                        aria-label={`${eventLabel} · ${col.label}`}
                                        onCheckedChange={(checked) =>
                                          update.mutate({
                                            source_app: cell.source_app,
                                            type_id: cell.type_id,
                                            channel: cell.channel,
                                            enabled: checked,
                                          })
                                        }
                                      />
                                    </div>
                                  </td>
                                );
                              })}
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )
              )}
              <div className="flex items-center justify-end border-t border-border/60 bg-muted/20 px-4 py-3">
                <Link
                  className="inline-flex items-center gap-1.5 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground"
                  to="/workspace/apps"
                >
                  <SlidersHorizontal
                    className="h-3.5 w-3.5"
                    aria-hidden="true"
                  />
                  {t("workspace.notifications.bind")}
                </Link>
              </div>
            </div>
          ) : (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2.5">
                <div className="flex items-center gap-2.5">
                  <Switch
                    id="notifications-only-unread"
                    checked={unread}
                    onCheckedChange={setUnread}
                  />
                  <label
                    htmlFor="notifications-only-unread"
                    className="cursor-pointer select-none text-sm text-muted-foreground"
                  >
                    {t("workspace.notifications.only_unread")}
                  </label>
                </div>
                {unreadItems.length > 0 && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={markAll.isPending || mark.isPending}
                    onClick={() =>
                      markAll.mutate(unreadItems.map((item) => item.id))
                    }
                    data-testid="notifications-mark-all-read"
                  >
                    <CheckCheck className="mr-1.5 h-4 w-4" />
                    {t("webmail_next.folder_mark_all_read")}
                  </Button>
                )}
              </div>
              {inbox.isSuccess && items.length === 0 && (
                <EmptyState
                  icon={<Bell className="h-5 w-5" />}
                  title={t("workspace.notifications.empty")}
                />
              )}
              <ul className="divide-y divide-border/60">
                {items.map((item) => (
                  <li
                    key={item.id}
                    className="flex items-start justify-between gap-3 py-3"
                  >
                    <div className="min-w-0">
                      <div
                        className={
                          item.read_unix ? "text-sm" : "text-sm font-semibold"
                        }
                      >
                        {item.link ? (
                          <Link
                            to={item.link}
                            className="hover:underline"
                            onClick={() => {
                              if (!item.read_unix) mark.mutate(item.id);
                            }}
                          >
                            {t(item.title_key, {
                              replace: item.params,
                              defaultValue: item.type_id,
                            })}
                          </Link>
                        ) : (
                          t(item.title_key, {
                            replace: item.params,
                            defaultValue: item.type_id,
                          })
                        )}
                      </div>
                      {item.body_key && (
                        <p className="text-sm text-muted-foreground">
                          {t(item.body_key, { replace: item.params })}
                        </p>
                      )}
                      <time
                        dateTime={new Date(
                          item.created_unix * 1000,
                        ).toISOString()}
                        className="text-xs tabular-nums text-muted-foreground"
                      >
                        {formatH23DateTime(item.created_unix)}
                      </time>
                    </div>
                    {!item.read_unix && (
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={t("workspace.notifications.mark")}
                        title={t("workspace.notifications.mark")}
                        onClick={() => mark.mutate(item.id)}
                      >
                        <Check className="h-4 w-4" />
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
              {inbox.hasNextPage && (
                <Button
                  variant="outline"
                  disabled={inbox.isFetchingNextPage}
                  onClick={() => void inbox.fetchNextPage()}
                >
                  {t("workspace.notifications.more")}
                </Button>
              )}
            </>
          )}
        </div>
      </div>
    </section>
  );
}
