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
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Switch } from "@/components/ui/switch";
import type { ConsoleTabItem } from "@/components/console";
import { cn } from "@/lib/utils";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { vellumCard, vellumTag } from "./components/vellum";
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
      className="relative inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
    >
      <Bell className="h-4 w-4" aria-hidden="true" />
      {!!unread.data?.items?.length && (
        <span className="absolute right-1.5 top-1.5 h-2 w-2 rounded-full bg-[var(--brand-primary)]" />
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
          className="px-0 pt-6 md:px-0 md:pt-8"
        />
        <div
          role="tablist"
          aria-label={t("console.tabs_aria")}
          className="mt-4 inline-flex max-w-full items-center gap-0.5 overflow-x-auto rounded-full border border-[var(--um-border)] bg-[var(--um-surface-muted)] p-0.5"
        >
          {tabs.map((tab) => {
            const Icon = tab.icon;
            const active = tab.id === activeTab;
            return (
              <button
                key={tab.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() =>
                  navigate(
                    tab.id === "preferences"
                      ? "/workspace/notifications/preferences"
                      : "/workspace/notifications",
                  )
                }
                className={cn(
                  "inline-flex cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full px-3.5 py-1 text-[13px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]",
                  active
                    ? "bg-[var(--um-surface)] font-medium text-[var(--um-ink)] shadow-[0_1px_2px_rgba(28,25,23,0.08)]"
                    : "text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]",
                )}
              >
                {Icon && <Icon className="h-3.5 w-3.5 shrink-0" />}
                <span>{tab.label}</span>
              </button>
            );
          })}
        </div>

        <div className="space-y-4 py-4 md:py-6">
          {error && (
            <p role="alert" className="text-sm text-[var(--um-danger-text)]">
              {t("workspace.notifications.failed")}
            </p>
          )}
          {(prefs ? preferences.isLoading : inbox.isLoading) && (
            <p role="status" className="text-sm text-[var(--um-ink-muted)]">
              {t("common.loading")}
            </p>
          )}

          {prefs ? (
            <div className={cn(vellumCard, "overflow-hidden")}>
              {preferences.isSuccess && matrix.rows.length === 0 ? (
                <div className="p-4">
                  <EmptyState
                    icon={<SlidersHorizontal className="h-5 w-5" />}
                    title={t("workspace.notifications.empty")}
                    className="border-none bg-transparent"
                  />
                </div>
              ) : (
                matrix.rows.length > 0 && (
                  <div className="overflow-x-auto">
                    <table className="w-full text-sm">
                      <thead>
                        <tr className="border-b border-[var(--um-border)] bg-[var(--um-surface-subtle)]">
                          <th
                            scope="col"
                            className="px-4 py-2.5 text-left text-xs font-medium text-[var(--um-ink-muted)]"
                          >
                            {t("workspace.notifications.title")}
                          </th>
                          {matrix.columns.map((col) => (
                            <th
                              key={col.id}
                              scope="col"
                              className="whitespace-nowrap px-4 py-2.5 text-center text-xs font-medium text-[var(--um-ink-muted)]"
                            >
                              {col.label}
                            </th>
                          ))}
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--um-border)]">
                        {matrix.rows.map((row) => {
                          const eventLabel = t(
                            "workspace.notifications." + row.type_id,
                            { defaultValue: row.type_id },
                          );
                          return (
                            <tr
                              key={row.key}
                              className="transition-colors hover:bg-[var(--um-row-hover)]"
                            >
                              <td className="px-4 py-3.5">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="text-[13.5px] font-medium text-[var(--um-ink)]">
                                    {eventLabel}
                                  </span>
                                  {row.mandatoryInapp && (
                                    <span className={vellumTag}>
                                      {t("workspace.notifications.mandatory")}
                                    </span>
                                  )}
                                </div>
                              </td>
                              {matrix.columns.map((col) => {
                                const cell = row.cells[col.id];
                                if (!cell) {
                                  return (
                                    <td
                                      key={col.id}
                                      className="px-4 py-3.5 text-center text-[var(--um-ink-disabled)]"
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
              <div className="flex items-center justify-end border-t border-[var(--um-border)] px-4 py-3">
                <Link
                  className="inline-flex items-center gap-1.5 text-[13px] font-medium text-[var(--um-ink-secondary)] underline-offset-4 transition-colors hover:text-[var(--um-ink)] hover:underline"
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
                    className="cursor-pointer select-none text-[13px] text-[var(--um-ink-secondary)]"
                  >
                    {t("workspace.notifications.only_unread")}
                  </label>
                </div>
                {unreadItems.length > 0 && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-[34px] rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]"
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
                  className="rounded-xl border-solid border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
                />
              )}
              {items.length > 0 && (
                <ul
                  className={cn(
                    vellumCard,
                    "divide-y divide-[var(--um-border)] overflow-hidden",
                  )}
                >
                  {items.map((item) => (
                    <li
                      key={item.id}
                      className="flex items-start justify-between gap-3 px-4 py-3 transition-colors hover:bg-[var(--um-row-hover)]"
                    >
                      <div className="flex min-w-0 items-start gap-3">
                        <span
                          aria-hidden="true"
                          data-testid={
                            item.read_unix
                              ? undefined
                              : `notification-unread-dot-${item.id}`
                          }
                          className={cn(
                            "mt-[7px] h-2 w-2 shrink-0 rounded-full",
                            item.read_unix
                              ? "bg-transparent"
                              : "bg-[var(--brand-primary)]",
                          )}
                        />
                        <div className="min-w-0">
                          <div
                            className={
                              item.read_unix
                                ? "text-[13.5px] text-[var(--um-ink-secondary)]"
                                : "text-[13.5px] font-semibold text-[var(--um-ink)]"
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
                            <p className="mt-0.5 text-[13px] text-[var(--um-ink-secondary)]">
                              {t(item.body_key, { replace: item.params })}
                            </p>
                          )}
                          <time
                            dateTime={new Date(
                              item.created_unix * 1000,
                            ).toISOString()}
                            className="mt-1 block text-xs tabular-nums text-[var(--um-ink-muted)]"
                          >
                            {formatH23DateTime(item.created_unix)}
                          </time>
                        </div>
                      </div>
                      {!item.read_unix && (
                        <Button
                          variant="ghost"
                          size="sm"
                          className="h-8 w-8 shrink-0 rounded-lg p-0 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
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
              )}
              {inbox.hasNextPage && (
                <Button
                  variant="outline"
                  className="h-[34px] rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]"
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
