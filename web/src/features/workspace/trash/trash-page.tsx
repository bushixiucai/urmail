import { useMemo, useState } from "react";
import {
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { toast } from "@/components/ui/toast";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import { vellumCard } from "@/features/workspace/components/vellum";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { ApiRequestError, clearApiEtagCache } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { cn } from "@/lib/utils";
import { safeText } from "../sync/sync-labels";
import type { TrashItem, TrashKind } from "../sync/sync-types";
import {
  emptyTrash,
  listTrash,
  purgeTrashItem,
  restoreTrashItem,
  trashKey,
} from "./trash-api";

const PAGE_SIZE = 50;
const TABS: TrashKind[] = ["event", "contact"];
const TAB_KEYS: Record<TrashKind, string> = {
  event: "workspace.trash.tab_event",
  contact: "workspace.trash.tab_contact",
};
const EMPTY_KEYS: Record<TrashKind, string> = {
  event: "workspace.trash.empty_event",
  contact: "workspace.trash.empty_contact",
};
/** 删除者类别（`trashed_by`）。 */
const TRASHED_BY_KEYS: Record<string, string> = {
  member: "workspace.trash.by_member",
  source: "workspace.trash.by_source",
  device: "workspace.trash.by_device",
  plugin: "workspace.trash.by_plugin",
  bulk: "workspace.trash.by_bulk",
  system: "workspace.trash.by_system",
  legacy: "workspace.trash.by_legacy",
};

interface RowState {
  /** 409 TRASH_RESTORE_CONFLICT：同 UID / 同键条目已存在，只能「作为副本恢复」。 */
  conflict?: boolean;
  /** 410 TRASH_EXPIRED：超过保留期，不可恢复。 */
  expired?: boolean;
  error?: string;
}

const rowId = (item: Pick<TrashItem, "kind" | "id">) =>
  `${item.kind}:${item.id}`;

function TrashRow({
  item,
  state,
  busy,
  onRestore,
  onPurge,
}: {
  item: TrashItem;
  state?: RowState;
  busy: boolean;
  onRestore: (item: TrashItem, asCopy: boolean) => void;
  onPurge: (item: TrashItem) => void;
}) {
  const { t, i18n } = useTranslation();
  const [confirmPurge, setConfirmPurge] = useState(false);
  const days = Math.max(0, item.days_left);
  const by = item.trashed_by ? TRASHED_BY_KEYS[item.trashed_by] : undefined;
  const expired = state?.expired === true;
  const fmt = (iso: string) =>
    new Intl.DateTimeFormat(i18n.language, {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(new Date(iso));
  return (
    <li
      className="space-y-2 px-5 py-3.5"
      data-testid={`trash-row-${item.kind}-${item.id}`}
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-0.5">
          <p className="truncate text-[13px] font-semibold text-[var(--um-ink)]">
            {/* 标题来自用户 / 来源内容：始终按文本渲染。 */}
            {safeText(item.title, 160) || t("workspace.trash.untitled")}
          </p>
          <p className="text-xs text-[var(--um-ink-muted)]">
            {[
              item.collection_name ? safeText(item.collection_name, 80) : "",
              item.source_name
                ? t("workspace.trash.from_source", {
                    name: safeText(item.source_name, 80),
                  })
                : "",
              t("workspace.trash.deleted_at", { time: fmt(item.deleted_at) }),
              by ? t(by) : "",
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
          <p
            className={cn(
              "text-xs",
              days <= 3
                ? "text-[var(--um-warning-text)]"
                : "text-[var(--um-ink-secondary)]",
            )}
          >
            {expired
              ? t("workspace.trash.expired")
              : t("workspace.trash.days_left", { count: days })}
          </p>
          {item.source_name && !expired && (
            <p className="text-xs text-[var(--um-ink-muted)]">
              {t("workspace.trash.restore_recreates", {
                name: safeText(item.source_name, 80),
              })}
            </p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy || expired}
            onClick={() => onRestore(item, false)}
            data-testid={`trash-restore-${item.kind}-${item.id}`}
          >
            {t("workspace.trash.restore")}
          </Button>
          {confirmPurge ? (
            <>
              <Button
                type="button"
                size="sm"
                variant="destructive"
                disabled={busy}
                onClick={() => {
                  setConfirmPurge(false);
                  onPurge(item);
                }}
              >
                {t("workspace.trash.purge_confirm")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => setConfirmPurge(false)}
              >
                {t("workspace.trash.cancel")}
              </Button>
            </>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => setConfirmPurge(true)}
            >
              {t("workspace.trash.purge")}
            </Button>
          )}
        </div>
      </div>
      {state?.conflict && (
        <div
          role="alert"
          data-testid={`trash-conflict-${item.kind}-${item.id}`}
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] px-3 py-2 text-xs text-[var(--um-warning-text)]"
        >
          <span>{t("workspace.trash.conflict")}</span>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => onRestore(item, true)}
          >
            {t("workspace.trash.restore_as_copy")}
          </Button>
        </div>
      )}
      {expired && (
        <p
          role="alert"
          className="text-xs text-[var(--um-danger-text)]"
          data-testid={`trash-expired-${item.kind}-${item.id}`}
        >
          {t("workspace.trash.expired_help")}
        </p>
      )}
      {state?.error && (
        <p role="alert" className="text-xs text-[var(--um-danger-text)]">
          {state.error}
        </p>
      )}
    </li>
  );
}

/** 回收站（`/workspace/trash`）：日历 / 通讯录两个标签，保留 30 天（设计 §9.3、§17.1）。 */
export function TrashPage() {
  const { t } = useTranslation();
  const apiError = useApiErrorMessage();
  const queryClient = useQueryClient();
  const scope = (getMailboxAddress() ?? "").toLowerCase();
  const [kind, setKind] = useState<TrashKind>("event");
  const [search, setSearch] = useState("");
  const [rows, setRows] = useState<Record<string, RowState>>({});
  const [emptyOpen, setEmptyOpen] = useState(false);

  const list = useInfiniteQuery({
    queryKey: trashKey(scope, kind),
    queryFn: ({ pageParam, signal }) =>
      listTrash(kind, { cursor: pageParam, limit: PAGE_SIZE, signal }),
    initialPageParam: "" as string,
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled: Boolean(scope),
  });
  const items = useMemo(
    () => (list.data?.pages ?? []).flatMap((page) => page.items ?? []),
    [list.data],
  );
  const needle = search.trim().toLowerCase();
  const visible = needle
    ? items.filter((item) =>
        [item.title, item.collection_name, item.source_name].some((field) =>
          (field ?? "").toLowerCase().includes(needle),
        ),
      )
    : items;

  const refresh = async () => {
    clearApiEtagCache();
    await queryClient.invalidateQueries({ queryKey: ["workspace-trash"] });
    // 恢复后的日历 / 通讯录数据需要重新拉取。
    void queryClient.invalidateQueries({ queryKey: ["people-events"] });
    void queryClient.invalidateQueries({ queryKey: ["people-contacts"] });
    void queryClient.invalidateQueries({ queryKey: ["workspace-dav-sources"] });
  };

  const setRow = (key: string, state: RowState | undefined) =>
    setRows((prev) => {
      const next = { ...prev };
      if (state) next[key] = state;
      else delete next[key];
      return next;
    });

  const restore = useMutation({
    mutationFn: (vars: { item: TrashItem; asCopy: boolean }) =>
      restoreTrashItem(vars.item.kind, vars.item.id, vars.asCopy),
    onSuccess: async (res, vars) => {
      setRow(rowId(vars.item), undefined);
      toast.success(
        res.recreated_upstream
          ? t("workspace.trash.restored_upstream")
          : res.copied_to_default || res.relocated_to_default
            ? t("workspace.trash.restored_default")
            : t("workspace.trash.restored"),
      );
      await refresh();
    },
    onError: async (err, vars) => {
      const key = rowId(vars.item);
      if (
        err instanceof ApiRequestError &&
        err.code === "TRASH_RESTORE_CONFLICT"
      ) {
        setRow(key, { conflict: true });
      } else if (
        err instanceof ApiRequestError &&
        err.code === "TRASH_EXPIRED"
      ) {
        setRow(key, { expired: true });
        await refresh();
      } else {
        setRow(key, { error: apiError(err) });
      }
    },
  });

  const purge = useMutation({
    mutationFn: (item: TrashItem) => purgeTrashItem(item.kind, item.id),
    onSuccess: async (_res, item) => {
      setRow(rowId(item), undefined);
      toast.success(t("workspace.trash.purged"));
      await refresh();
    },
    onError: (err, item) => setRow(rowId(item), { error: apiError(err) }),
  });

  const empty = useMutation({
    mutationFn: () => emptyTrash(kind),
    onSuccess: async () => {
      setEmptyOpen(false);
      toast.success(t("workspace.trash.emptied"));
      await refresh();
    },
    onError: (err) => {
      setEmptyOpen(false);
      toast.error(apiError(err));
    },
  });

  const busy = restore.isPending || purge.isPending || empty.isPending;

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="trash-page">
      <WorkspacePageHeader
        eyebrow={t("workspace.trash.eyebrow")}
        title={t("workspace.trash.title")}
        subtitle={t("workspace.trash.subtitle")}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy || items.length === 0}
            onClick={() => setEmptyOpen(true)}
            data-testid="trash-empty-button"
          >
            <Trash2 className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
            {t("workspace.trash.empty_action")}
          </Button>
        }
      />
      <div className="mx-auto w-full max-w-3xl space-y-4 px-4 py-5 md:px-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div
            role="tablist"
            aria-label={t("workspace.trash.tabs_aria")}
            className="flex gap-1"
          >
            {TABS.map((value) => (
              <button
                key={value}
                type="button"
                role="tab"
                aria-selected={kind === value}
                tabIndex={kind === value ? 0 : -1}
                onClick={() => {
                  setKind(value);
                  setSearch("");
                }}
                className={cn(
                  "rounded-lg px-3 py-1.5 text-[13px] transition-colors",
                  kind === value
                    ? "bg-[var(--um-nav-active)] font-semibold text-[var(--um-ink)]"
                    : "text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]",
                )}
              >
                {t(TAB_KEYS[value])}
              </button>
            ))}
          </div>
          <Input
            type="search"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder={t("workspace.trash.search_placeholder")}
            aria-label={t("workspace.trash.search_placeholder")}
            maxLength={200}
            className="h-9 w-full max-w-xs"
          />
        </div>
        <p className="text-xs text-[var(--um-ink-muted)]">
          {t("workspace.trash.retention_note")}
        </p>

        {list.isPending && (
          <p role="status" className="text-xs text-[var(--um-ink-muted)]">
            {t("workspace.trash.loading")}
          </p>
        )}
        {list.isError && (
          <p role="alert" className="text-xs text-[var(--um-danger-text)]">
            {apiError(list.error)}
          </p>
        )}
        {!list.isPending && !list.isError && visible.length === 0 && (
          <div className={cn(vellumCard, "p-5")} data-testid="trash-empty">
            <EmptyState
              icon={<Trash2 className="h-5 w-5" />}
              title={
                needle ? t("workspace.trash.no_match") : t(EMPTY_KEYS[kind])
              }
              description={t("workspace.trash.empty_description")}
            />
          </div>
        )}
        {visible.length > 0 && (
          <ul
            className={cn(
              vellumCard,
              "divide-y divide-[var(--um-border)] overflow-hidden",
            )}
            aria-label={t(TAB_KEYS[kind])}
          >
            {visible.map((item) => (
              <TrashRow
                key={rowId(item)}
                item={item}
                state={rows[rowId(item)]}
                busy={busy}
                onRestore={(row, asCopy) =>
                  restore.mutate({ item: row, asCopy })
                }
                onPurge={(row) => purge.mutate(row)}
              />
            ))}
          </ul>
        )}
        {list.hasNextPage && (
          <div className="flex justify-center">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              {t("workspace.trash.load_more")}
            </Button>
          </div>
        )}
      </div>
      <ConfirmDialog
        open={emptyOpen}
        onOpenChange={(next) => {
          if (!empty.isPending) setEmptyOpen(next);
        }}
        title={t("workspace.trash.empty_title")}
        description={t("workspace.trash.empty_confirm")}
        confirmLabel={t("workspace.trash.empty_action")}
        destructive
        onConfirm={() => empty.mutateAsync().catch(() => undefined)}
      />
    </div>
  );
}
