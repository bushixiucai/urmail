import { useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ColumnDef } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import {
  Download,
  Eye,
  History,
  MoreHorizontal,
  Power,
  PowerOff,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { DataTable, InlineAlert, PageHeader } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { PluginsGovernanceTabs } from "@/features/plugins/plugins-governance-tabs";
import {
  SuperAdminHint,
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "@/features/plugins/plugin-lifecycle";
import { invalidateConsolePluginQueries } from "@/features/plugins/api";
import {
  approveDeclarativeApp,
  disableDeclarativeApp,
  enableDeclarativeApp,
  exportDeclarativeApp,
  listDeclarativeApps,
  rollbackDeclarativeApp,
  uninstallDeclarativeApp,
} from "./api";
import { ApproveDialog } from "./approve-dialog";
import { ImportPanel } from "./import-panel";
import { declarativeVersionsKey, VersionsDialog } from "./versions-dialog";
import { ViewPreviewDialog, type PreviewTarget } from "./view-preview-dialog";
import type { DeclarativeAppRecord } from "./types";

export const DECLARATIVE_APPS_QUERY_KEY = [
  "console",
  "declarative-apps",
] as const;

type Busy = { id: string; action: string } | null;

function statusOf(app: DeclarativeAppRecord): {
  key:
    | "declarative_app.status.error"
    | "declarative_app.status.pending"
    | "declarative_app.status.enabled"
    | "declarative_app.status.disabled";
  variant: "success" | "warning" | "secondary" | "destructive";
} {
  if (app.last_error || app.status === "degraded") {
    return { key: "declarative_app.status.error", variant: "destructive" };
  }
  if (!app.approved_by_operator || app.staged_version) {
    return { key: "declarative_app.status.pending", variant: "warning" };
  }
  return app.enabled
    ? { key: "declarative_app.status.enabled", variant: "success" }
    : { key: "declarative_app.status.disabled", variant: "secondary" };
}

function downloadText(filename: string, text: string) {
  const url = URL.createObjectURL(
    new Blob([text], { type: "application/json" }),
  );
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

/**
 * Console page for self-built (unsigned) declarative apps. Everything that
 * changes state is super-admin only and runs behind Step-Up; others get a
 * read-only list.
 */
export function DeclarativeAppsPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const auth = useOptionalAuth();
  const canWritePlugins = auth ? auth.hasPermission("plugins:write") : true;
  const isSuperAdmin = usePluginSuperAdmin();
  const canManage = canWritePlugins && isSuperAdmin;
  const errorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const apps = useQuery({
    queryKey: DECLARATIVE_APPS_QUERY_KEY,
    queryFn: listDeclarativeApps,
    retry: false,
  });

  const [busy, setBusy] = useState<Busy>(null);
  const [approveTarget, setApproveTarget] =
    useState<DeclarativeAppRecord | null>(null);
  const [versionsTarget, setVersionsTarget] =
    useState<DeclarativeAppRecord | null>(null);
  const [uninstallTarget, setUninstallTarget] =
    useState<DeclarativeAppRecord | null>(null);
  const [previewTarget, setPreviewTarget] = useState<PreviewTarget | null>(
    null,
  );

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: DECLARATIVE_APPS_QUERY_KEY }),
      invalidateConsolePluginQueries(queryClient),
    ]);
  };

  /** Runs one lifecycle call, reporting failures; resolves `true` on success. */
  const act = async (
    app: DeclarativeAppRecord,
    action: string,
    run: () => Promise<void>,
    successKey: string,
  ): Promise<boolean> => {
    setBusy({ id: app.id, action });
    try {
      await run();
      toast.success(t(successKey));
      await refresh();
      return true;
    } catch (err) {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
      return false;
    } finally {
      setBusy(null);
    }
  };

  const approve = async (app: DeclarativeAppRecord, digest: string) => {
    const ok = await act(
      app,
      "approve",
      () =>
        withStepUp((token) => approveDeclarativeApp(app.id, digest, token), {
          proactive: true,
        }),
      "declarative_app.approve.done",
    );
    if (ok) setApproveTarget(null);
  };

  const toggle = (app: DeclarativeAppRecord) =>
    act(
      app,
      app.enabled ? "disable" : "enable",
      () =>
        app.enabled
          ? disableDeclarativeApp(app.id)
          : withStepUp((token) => enableDeclarativeApp(app.id, token)),
      app.enabled
        ? "declarative_app.disable_done"
        : "declarative_app.enable_done",
    );

  const rollback = async (app: DeclarativeAppRecord, version: string) => {
    const ok = await act(
      app,
      "rollback",
      () =>
        withStepUp((token) => rollbackDeclarativeApp(app.id, version, token)),
      "declarative_app.versions.rollback_done",
    );
    if (ok) {
      await queryClient.invalidateQueries({
        queryKey: declarativeVersionsKey(app.id),
      });
      setVersionsTarget(null);
    }
  };

  const uninstall = async (app: DeclarativeAppRecord) => {
    setUninstallTarget(null);
    await act(
      app,
      "uninstall",
      () => withStepUp((token) => uninstallDeclarativeApp(app.id, token)),
      "declarative_app.uninstall_done",
    );
  };

  const exportApp = async (app: DeclarativeAppRecord) => {
    setBusy({ id: app.id, action: "export" });
    try {
      const res = await exportDeclarativeApp(app.id);
      downloadText(
        `${app.id}-${res.version || app.version}.json`,
        JSON.stringify(res.manifest, null, 2),
      );
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const list = apps.data ?? [];

  const columns: ColumnDef<DeclarativeAppRecord, unknown>[] = [
    {
      id: "app",
      header: () => t("declarative_app.list.app"),
      cell: ({ row }) => {
        const app = row.original;
        const name = app.manifest.name || app.id;
        return (
          <div className="max-w-64">
            <div className="flex flex-wrap items-center gap-1.5">
              <Link
                to={`/console/plugins/${encodeURIComponent(app.id)}`}
                className="truncate text-sm font-medium underline-offset-4 hover:underline"
              >
                {name}
              </Link>
              <Badge
                variant="warning"
                data-testid={`declarative-unsigned-${app.id}`}
              >
                {t("declarative_app.unsigned_badge")}
              </Badge>
            </div>
            <div className="truncate font-mono text-xs text-muted-foreground">
              {app.id}
            </div>
          </div>
        );
      },
    },
    {
      id: "version",
      header: () => t("declarative_app.list.version"),
      cell: ({ row }) => {
        const app = row.original;
        return (
          <div className="text-xs">
            <div className="font-mono">
              v{app.active_version || app.version}
            </div>
            {app.staged_version && (
              <div className="text-[var(--um-warning-text)]">
                {t("declarative_app.list.staged", {
                  version: app.staged_version,
                })}
              </div>
            )}
            {app.image_digest && (
              <div
                className="font-mono text-[10px] text-muted-foreground"
                title={app.image_digest}
              >
                {app.image_digest.slice(0, 19)}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "status",
      header: () => t("declarative_app.list.status"),
      cell: ({ row }) => {
        const app = row.original;
        const status = statusOf(app);
        return (
          <div>
            <Badge variant={status.variant}>{t(status.key)}</Badge>
            {app.last_error && (
              <div className="mt-1 max-w-48 truncate text-xs text-muted-foreground">
                {app.last_error}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: "scope",
      header: () => t("declarative_app.list.scope"),
      cell: ({ row }) => {
        const app = row.original;
        const scope =
          app.domain_scope === "selected"
            ? t("declarative_app.list.scope_selected", {
                count: app.domain_ids?.length ?? 0,
              })
            : t("declarative_app.list.scope_all");
        return <span className="text-xs">{scope}</span>;
      },
    },
    {
      id: "actions",
      header: () => <div className="text-right">{t("common.actions")}</div>,
      cell: ({ row }) => {
        const app = row.original;
        const rowBusy = busy?.id === app.id ? busy.action : null;
        const needsApproval =
          !app.approved_by_operator || Boolean(app.staged_version);
        const name = app.manifest.name || app.id;
        const label = (key: string) => t(key, { name });

        return (
          <div className="flex items-center justify-end gap-1.5">
            {needsApproval ? (
              <SuperAdminHint allowed={canManage}>
                <Button
                  type="button"
                  size="sm"
                  disabled={!canManage || rowBusy !== null}
                  onClick={() => setApproveTarget(app)}
                  data-testid={`declarative-approve-${app.id}`}
                >
                  <ShieldCheck
                    className="mr-1 h-3.5 w-3.5"
                    aria-hidden="true"
                  />
                  {t("declarative_app.approve.action")}
                </Button>
              </SuperAdminHint>
            ) : (
              <SuperAdminHint allowed={canManage}>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!canManage || rowBusy !== null}
                  onClick={() => void toggle(app)}
                  data-testid={`declarative-toggle-${app.id}`}
                >
                  {app.enabled ? (
                    <PowerOff className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                  ) : (
                    <Power className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  {app.enabled
                    ? t("declarative_app.disable")
                    : t("declarative_app.enable")}
                </Button>
              </SuperAdminHint>
            )}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  className="h-8 w-8"
                  aria-label={t("common.actions")}
                  data-testid={`declarative-actions-${app.id}`}
                >
                  <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  onSelect={() =>
                    setPreviewTarget({
                      appId: app.id,
                      name,
                      manifest: app.manifest,
                    })
                  }
                  data-testid={`declarative-preview-${app.id}`}
                >
                  <Eye className="h-3.5 w-3.5" aria-hidden="true" />
                  {label("declarative_app.preview.action")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() => setVersionsTarget(app)}
                  data-testid={`declarative-versions-${app.id}`}
                >
                  <History className="h-3.5 w-3.5" aria-hidden="true" />
                  {label("declarative_app.versions.action")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={rowBusy !== null}
                  onSelect={() => void exportApp(app)}
                  data-testid={`declarative-export-${app.id}`}
                >
                  <Download className="h-3.5 w-3.5" aria-hidden="true" />
                  {label("declarative_app.export.action")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <SuperAdminHint allowed={canManage}>
                  <DropdownMenuItem
                    className="w-full text-destructive focus:text-destructive"
                    disabled={!canManage || rowBusy !== null}
                    onSelect={() => setUninstallTarget(app)}
                    data-testid={`declarative-uninstall-${app.id}`}
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {label("declarative_app.uninstall.action")}
                  </DropdownMenuItem>
                </SuperAdminHint>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        );
      },
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("declarative_app.title")}
        description={t("declarative_app.description")}
      />

      <PluginsGovernanceTabs active="declarative" />

      <ImportPanel
        canImport={canManage}
        withStepUp={withStepUp}
        errorMessage={errorMessage}
        onImported={() => void refresh()}
      />

      <section className="space-y-4" aria-labelledby="declarative-list-title">
        <div className="flex items-center justify-between">
          <h2 id="declarative-list-title" className="text-[15px] font-semibold">
            {t("declarative_app.list.title", { count: list.length })}
          </h2>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={apps.isFetching}
            onClick={() => void apps.refetch()}
          >
            <RefreshCw className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
            {t("action.refresh")}
          </Button>
        </div>
        {!canManage && (
          <InlineAlert
            variant="info"
            message={t("declarative_app.read_only")}
          />
        )}
        {apps.isError && (
          <InlineAlert
            title={t("common.load_failed")}
            message={errorMessage(apps.error)}
          />
        )}
        <DataTable
          columns={columns}
          data={list}
          getRowId={(app) => app.id}
          loading={apps.isPending}
          skeletonRows={3}
          emptyTitle={t("declarative_app.list.empty")}
        />
      </section>

      <ApproveDialog
        app={approveTarget}
        busy={busy?.action === "approve"}
        onCancel={() => setApproveTarget(null)}
        onConfirm={(app, digest) => void approve(app, digest)}
      />
      <VersionsDialog
        app={versionsTarget}
        canWrite={canManage}
        busy={busy?.action === "rollback"}
        onClose={() => setVersionsTarget(null)}
        onRollback={(app, version) => void rollback(app, version)}
      />
      <ViewPreviewDialog
        target={previewTarget}
        onClose={() => setPreviewTarget(null)}
      />
      <ConfirmDialog
        open={uninstallTarget !== null}
        onOpenChange={(open) => {
          if (!open) setUninstallTarget(null);
        }}
        title={t("declarative_app.uninstall.title", {
          name: uninstallTarget?.manifest.name || uninstallTarget?.id || "",
        })}
        description={t("declarative_app.uninstall.description")}
        confirmLabel={t("declarative_app.uninstall.confirm")}
        destructive
        onConfirm={async () => {
          if (uninstallTarget) await uninstall(uninstallTarget);
        }}
      />
      {stepUpDialog}
    </div>
  );
}
