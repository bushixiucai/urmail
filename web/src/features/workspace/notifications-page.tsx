import { useState } from "react";
import { Bell, Check, SlidersHorizontal } from "lucide-react";
import { Link, useLocation } from "react-router-dom";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { formatH23DateTime } from "@/lib/format-h23";
import { Button } from "@/components/ui/button";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { WorkspacePageHeader } from "./components/workspace-page-header";

const base = "/api/v1/workspace/notifications";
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
  enabled: boolean;
  mandatory: boolean;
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
  const prefs = location.pathname.endsWith("/preferences");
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
  const update = useMutation({
    mutationFn: (pref: Preference) =>
      mailboxRequest(base + "/preferences", { method: "PUT", body: pref }),
    onSuccess: () =>
      client.invalidateQueries({
        queryKey: ["workspace", "notification-preferences", scope],
      }),
  });
  const title = t(
    prefs
      ? "workspace.notifications.preferences"
      : "workspace.notifications.title",
  );
  const items = inbox.data?.pages.flatMap((page) => page.items) ?? [];
  const error =
    (prefs ? preferences.error : inbox.error) || mark.error || update.error;
  return (
    <section className="flex min-h-0 flex-1 flex-col">
      <WorkspacePageHeader
        title={title}
        actions={
          <Button variant="outline" size="sm" asChild>
            <Link
              to={
                prefs
                  ? "/workspace/notifications"
                  : "/workspace/notifications/preferences"
              }
            >
              {prefs ? (
                <Bell className="h-4 w-4" />
              ) : (
                <SlidersHorizontal className="h-4 w-4" />
              )}
              {t(
                prefs
                  ? "workspace.notifications.title"
                  : "workspace.notifications.preferences",
              )}
            </Link>
          </Button>
        }
      />
      <div className="mx-auto w-full max-w-4xl space-y-4 p-4 md:p-6">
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
          <>
            {preferences.data?.preferences.map((pref) => (
              <label
                key={pref.source_app + ":" + pref.type_id + ":" + pref.channel}
                className="flex items-center justify-between gap-3 border-b py-3"
              >
                <span>
                  <span className="block text-sm font-medium">
                    {t("workspace.notifications." + pref.type_id, {
                      defaultValue: pref.type_id,
                    })}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {pref.channel === "inapp"
                      ? t("workspace.notifications.inapp")
                      : pref.channel}
                    {pref.mandatory
                      ? " · " + t("workspace.notifications.mandatory")
                      : ""}
                  </span>
                </span>
                <input
                  type="checkbox"
                  checked={pref.enabled}
                  disabled={pref.mandatory || update.isPending}
                  onChange={(e) =>
                    update.mutate({ ...pref, enabled: e.target.checked })
                  }
                />
              </label>
            ))}
            <Link
              className="text-sm text-primary underline"
              to="/workspace/apps"
            >
              {t("workspace.notifications.bind")}
            </Link>
          </>
        ) : (
          <>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={unread}
                onChange={(e) => setUnread(e.target.checked)}
              />
              {t("workspace.notifications.only_unread")}
            </label>
            {inbox.isSuccess && items.length === 0 && (
              <p className="py-10 text-center text-sm text-muted-foreground">
                {t("workspace.notifications.empty")}
              </p>
            )}
            <ul>
              {items.map((item) => (
                <li
                  key={item.id}
                  className="flex items-start justify-between gap-3 border-b py-3"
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
                      className="text-xs text-muted-foreground"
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
    </section>
  );
}
