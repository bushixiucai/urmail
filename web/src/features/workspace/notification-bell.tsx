import { Bell } from "lucide-react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { mailboxRequest } from "@/features/webmail/mailbox-api";

// Kept separate from notifications-page so the shell can render the bell
// without pulling the whole notifications page into the first-paint bundle.
const base = "/api/v1/workspace/notifications";

interface UnreadNotice {
  id: number;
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
      mailboxRequest<{ items: UnreadNotice[] }>(base + "?unread=true&limit=1", {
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
