import { canOpenBuiltin, useBuiltinAccess } from "../builtin-access";
import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useNavigate, useParams } from "react-router-dom";
import {
  ArrowLeft,
  ArrowRight,
  Blocks,
  BookUser,
  Calendar,
  CheckCircle2,
  CheckSquare,
  FileText,
  Mail,
  Pin,
  PinOff,
  RefreshCw,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Unlink,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { clearApiEtagCache } from "@/lib/api/client";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  executeWorkspaceFrameAction,
  WorkspaceAppFrame,
} from "./workspace-app-frame";
import { useWorkspaceTheme } from "../workspace-shell";

export interface WorkspaceAppItem {
  plugin_id?: string;
  id?: string;
  name?: string;
  publisher?: string;
  description?: string;
  version?: string;
  icon?: string;
  icon_url?: string;
  provides?: string[];
  delegated_scopes?: string[];
  granted_scopes?: string[];
  connected?: boolean;
  added_to_workspace?: boolean;
  needs_consent?: boolean;
  /** Iframe entry (relative to the plugin UI root); absent for ESM plugins. */
  entry?: string;
  render_mode?: string;
  settings_tab?: string;
  user_settings_schema?: Record<string, unknown>;
}

export interface NormalizedWorkspaceAppItem extends WorkspaceAppItem {
  plugin_id: string;
  connected: boolean;
}

export type WorkspaceAppsResponse =
  | WorkspaceAppItem[]
  | {
      apps?: WorkspaceAppItem[];
      plugins?: WorkspaceAppItem[];
      items?: WorkspaceAppItem[];
    };

const SCOPE_I18N_KEYS: Record<string, string> = {
  "source.mail:read": "workspace.apps.scopes.source_mail_read",
  "source.mail:write": "workspace.apps.scopes.source_mail_write",
  "source.mail:send": "workspace.apps.scopes.source_mail_send",
  "mail:read": "workspace.apps.scopes.mail_read",
  "mail:write": "workspace.apps.scopes.mail_write",
  "mail:send": "workspace.apps.scopes.mail_send",
  "ai:summarize": "workspace.apps.scopes.ai_summarize",
  "auth:challenge:respond": "workspace.apps.scopes.auth_challenge_respond",
  "contacts:read": "workspace.apps.scopes.contacts_read",
  "contacts:write": "workspace.apps.scopes.contacts_write",
  "calendar:read": "workspace.apps.scopes.calendar_read",
  "calendar:write": "workspace.apps.scopes.calendar_write",
  "tasks:read": "workspace.apps.scopes.tasks_read",
  "tasks:write": "workspace.apps.scopes.tasks_write",
  "notes:read": "workspace.apps.scopes.notes_read",
  "notes:write": "workspace.apps.scopes.notes_write",
};

function formatScopeLabel(
  scope: string,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const key = SCOPE_I18N_KEYS[scope];
  if (!key) return scope;
  return t(key, { defaultValue: scope });
}

/** True when the plugin declares a schema-driven user settings form. */
export function hasUserSettingsSchema(
  app: Pick<WorkspaceAppItem, "user_settings_schema">,
): boolean {
  return Boolean(
    app.user_settings_schema &&
    typeof app.user_settings_schema === "object" &&
    Object.keys(app.user_settings_schema).length > 0,
  );
}

export function hasPluginSettingsTab(app: NormalizedWorkspaceAppItem): boolean {
  return hasUserSettingsSchema(app) || Boolean(app.settings_tab);
}

export function normalizeWorkspaceApps(
  res: WorkspaceAppsResponse | undefined,
): NormalizedWorkspaceAppItem[] {
  if (!res) return [];
  const rawList = Array.isArray(res)
    ? res
    : (res.apps ?? res.plugins ?? res.items ?? []);
  return rawList
    .map<NormalizedWorkspaceAppItem | null>((item) => {
      const pluginId = (item.plugin_id || item.id || "").trim();
      if (!pluginId) return null;
      return {
        ...item,
        plugin_id: pluginId,
        connected: Boolean(item.connected || item.added_to_workspace),
        publisher: item.publisher?.trim() || undefined,
        description: item.description?.trim() || undefined,
        version: item.version?.trim() || undefined,
        icon: item.icon?.trim() || undefined,
        icon_url: item.icon_url?.trim() || undefined,
      };
    })
    .filter((item): item is NormalizedWorkspaceAppItem => item !== null);
}

export function getLocalizedAppName(
  app: { plugin_id: string; name?: string },
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const fallback = app.name?.trim() || app.plugin_id;
  return t(`plugin.${app.plugin_id}.name`, { defaultValue: fallback });
}

export function getLocalizedAppDescription(
  app: { plugin_id: string; description?: string },
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const fallback =
    app.description?.trim() || t("workspace.apps.no_description");
  return t(`plugin.${app.plugin_id}.description`, { defaultValue: fallback });
}

function isConsentRequired(app: NormalizedWorkspaceAppItem): boolean {
  if (typeof app.needs_consent === "boolean") {
    return app.needs_consent;
  }
  return !app.connected;
}

export function isSettingsOnlyWorkspaceApp(
  app:
    | Pick<
        WorkspaceAppItem,
        "plugin_id" | "entry" | "user_settings_schema" | "settings_tab"
      >
    | undefined,
): boolean {
  return Boolean(
    app?.plugin_id &&
    !app.entry?.trim() &&
    (hasUserSettingsSchema(app) || app.settings_tab),
  );
}

const BUILTIN_APPS = [
  {
    id: "mail",
    to: "/workspace/mail",
    icon: Mail,
    labelKey: "workspace.nav.mail",
    defaultLabel: "Mail",
    descKey: "workspace.apps.builtin.mail_desc",
    defaultDesc: "Read, compose, organize threads, and manage folders.",
  },
  {
    id: "calendar",
    to: "/workspace/calendar",
    icon: Calendar,
    labelKey: "workspace.nav.calendar",
    defaultLabel: "Calendar",
    descKey: "workspace.apps.builtin.calendar_desc",
    defaultDesc: "Schedule events, view upcoming agendas, and manage invites.",
  },
  {
    id: "contacts",
    to: "/workspace/contacts",
    icon: BookUser,
    labelKey: "workspace.nav.contacts",
    defaultLabel: "Contacts",
    descKey: "workspace.apps.builtin.contacts_desc",
    defaultDesc: "Browse organization directory and personal contacts.",
  },
  {
    id: "tasks",
    to: "/workspace/tasks",
    icon: CheckSquare,
    labelKey: "workspace.nav.tasks",
    defaultLabel: "Tasks",
    descKey: "workspace.apps.builtin.tasks_desc",
    defaultDesc: "Track personal and shared team to-dos with due dates.",
  },
  {
    id: "notes",
    to: "/workspace/notes",
    icon: FileText,
    labelKey: "workspace.nav.notes",
    defaultLabel: "Notes",
    descKey: "workspace.apps.builtin.notes_desc",
    defaultDesc: "Create and collaborate on team spaces and markdown notes.",
  },
] as const;

export function WorkspaceAppsPage() {
  const builtinAccess = useBuiltinAccess();
  const { t } = useTranslation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const workspaceTheme = useWorkspaceTheme();
  const { pluginId: activePluginId } = useParams<{ pluginId?: string }>();
  const hiddenCoreApps = workspaceTheme?.hiddenCoreApps ?? [];

  const [consentTarget, setConsentTarget] =
    useState<NormalizedWorkspaceAppItem | null>(null);
  const [revokeTarget, setRevokeTarget] =
    useState<NormalizedWorkspaceAppItem | null>(null);

  const mailboxScope = (getMailboxAddress() || "").toLowerCase();
  const appsQueryKey = workspaceKeys.apps(mailboxScope);
  const appsQuery = useQuery({
    queryKey: appsQueryKey,
    queryFn: async () => {
      const res = await mailboxRequest<WorkspaceAppsResponse>(
        "/api/v1/mailbox/workspace/apps",
      );
      return normalizeWorkspaceApps(res);
    },
    enabled: !workspaceTheme?.safeMode?.active,
  });

  const apps = useMemo(
    () => (workspaceTheme?.safeMode?.active ? [] : (appsQuery.data ?? [])),
    [appsQuery.data, workspaceTheme?.safeMode?.active],
  );

  const activeApp = useMemo(() => {
    if (!activePluginId) return undefined;
    return apps.find((item) => item.plugin_id === activePluginId);
  }, [apps, activePluginId]);

  async function refreshGrantedApps() {
    clearApiEtagCache();
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: appsQueryKey }),
      queryClient.resetQueries({
        queryKey: workspaceKeys.appContributions(mailboxScope),
      }),
    ]);
  }

  const grantMutation = useMutation({
    mutationFn: async (app: NormalizedWorkspaceAppItem) => {
      return mailboxRequest<{ granted?: boolean; connected?: boolean }>(
        `/api/v1/mailbox/workspace/apps/${encodeURIComponent(app.plugin_id)}/grant`,
        {
          method: "POST",
          body: {
            scopes: app.delegated_scopes ?? [],
          },
        },
      );
    },
    onSuccess: async (_res, app) => {
      await refreshGrantedApps();
      toast.success(
        t("workspace.apps.grant_success", {
          name: getLocalizedAppName(app, t),
        }),
      );
      setConsentTarget(null);
      const target = isSettingsOnlyWorkspaceApp(app)
        ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`
        : `/workspace/apps/${encodeURIComponent(app.plugin_id)}`;
      navigate(target);
    },
    onError: () => {
      toast.error(t("workspace.apps.grant_error"));
    },
  });

  const revokeMutation = useMutation({
    mutationFn: async (app: NormalizedWorkspaceAppItem) => {
      return mailboxRequest<{ revoked?: boolean }>(
        `/api/v1/mailbox/workspace/apps/${encodeURIComponent(app.plugin_id)}/grant`,
        {
          method: "DELETE",
        },
      );
    },
    onSuccess: async (_res, app) => {
      await refreshGrantedApps();
      toast.success(
        t("workspace.apps.revoke_success", {
          name: getLocalizedAppName(app, t),
        }),
      );
      if (activePluginId === app.plugin_id) {
        navigate("/workspace/apps");
      }
    },
    onError: () => {
      toast.error(t("workspace.apps.revoke_error"));
    },
  });

  const handleOpenOrAdd = (app: NormalizedWorkspaceAppItem) => {
    if (isConsentRequired(app)) {
      setConsentTarget(app);
      return;
    }
    navigate(`/workspace/apps/${encodeURIComponent(app.plugin_id)}`);
  };

  const handleFrameAction = (type: string, payload?: unknown) => {
    executeWorkspaceFrameAction(type, payload, navigate);
  };

  const revokeConfirmDialog = (
    <ConfirmDialog
      open={Boolean(revokeTarget)}
      onOpenChange={(open) => {
        if (!open && !revokeMutation.isPending) {
          setRevokeTarget(null);
        }
      }}
      title={t("workspace.apps.revoke_access")}
      description={
        revokeTarget ? getLocalizedAppName(revokeTarget, t) : undefined
      }
      confirmLabel={t("workspace.apps.revoke_access")}
      destructive
      onConfirm={async () => {
        if (!revokeTarget) return;
        const target = revokeTarget;
        setRevokeTarget(null);
        await revokeMutation.mutateAsync(target).catch(() => {});
      }}
    />
  );

  if (activePluginId) {
    const needsConsent = activeApp ? isConsentRequired(activeApp) : false;
    if (
      activeApp &&
      activeApp.connected &&
      !needsConsent &&
      isSettingsOnlyWorkspaceApp(activeApp)
    ) {
      return (
        <Navigate
          to={`/workspace/settings?tab=${encodeURIComponent(`plugin:${activePluginId}`)}`}
          replace
        />
      );
    }
    const displayName = activeApp
      ? getLocalizedAppName(activeApp, t)
      : t(`plugin.${activePluginId}.name`, { defaultValue: activePluginId });
    const showSettingsShortcut = Boolean(
      activeApp && !needsConsent && hasPluginSettingsTab(activeApp),
    );

    return (
      <div
        data-testid="workspace-app-detail-view"
        className="flex flex-1 flex-col overflow-auto"
      >
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-6 py-4">
          <div className="flex items-center gap-3">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => navigate("/workspace/apps")}
              data-testid="workspace-app-back-btn"
            >
              <ArrowLeft className="mr-1.5 h-4 w-4" />
              {t("workspace.apps.back_to_apps")}
            </Button>
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <PluginIcon
                name={activeApp?.icon}
                iconUrl={activeApp?.icon_url}
                className="h-5 w-5"
              />
            </div>
            <div>
              <h1 className="text-lg font-semibold text-foreground">
                {displayName}
              </h1>
              <p className="text-xs font-mono text-muted-foreground">
                {activePluginId}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            {showSettingsShortcut && (
              <Button
                asChild
                variant="outline"
                size="sm"
                data-testid={`workspace-app-detail-settings-${activePluginId}`}
              >
                <Link
                  to={`/workspace/settings?tab=${encodeURIComponent(`plugin:${activePluginId}`)}`}
                >
                  <Settings className="mr-1.5 h-4 w-4" />
                  {t("workspace.apps.settings_shortcut", {
                    defaultValue: t("workspace.apps.settings"),
                  })}
                </Link>
              </Button>
            )}
            {activeApp && !needsConsent && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={revokeMutation.isPending}
                onClick={() => setRevokeTarget(activeApp)}
                data-testid={`workspace-app-revoke-${activeApp.plugin_id}`}
              >
                <Unlink className="mr-1.5 h-4 w-4" />
                {t("workspace.apps.revoke_access")}
              </Button>
            )}
          </div>
        </div>

        {appsQuery.isLoading ? (
          <div
            data-testid="workspace-app-detail-loading"
            className="flex flex-1 flex-col gap-4 px-6 py-4"
          >
            <Skeleton className="h-8 w-64" />
            <Skeleton className="min-h-[400px] flex-1" />
          </div>
        ) : needsConsent && activeApp ? (
          <Card className="mx-auto mt-8 w-full max-w-lg border-border">
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <ShieldAlert className="h-5 w-5 text-primary" />
                {t("workspace.apps.consent.title")}
              </CardTitle>
              <CardDescription>
                {t("workspace.apps.consent.description", {
                  name: displayName,
                })}
              </CardDescription>
            </CardHeader>
            <CardFooter className="justify-end gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => navigate("/workspace/apps")}
              >
                {t("workspace.apps.back_to_apps")}
              </Button>
              <Button
                type="button"
                onClick={() => setConsentTarget(activeApp)}
                data-testid={`workspace-app-authorize-${activeApp.plugin_id}`}
              >
                {t("workspace.apps.add_open")}
              </Button>
            </CardFooter>
          </Card>
        ) : (
          <WorkspaceAppFrame
            borderless
            fillHeight
            pluginId={activePluginId}
            entry={activeApp?.entry}
            renderMode={activeApp?.render_mode}
            title={displayName}
            grantedScopes={
              activeApp?.granted_scopes ?? activeApp?.delegated_scopes ?? []
            }
            onAction={handleFrameAction}
            className="min-h-[600px] flex-1"
          />
        )}

        <ConsentScopeDialog
          app={consentTarget}
          open={Boolean(consentTarget)}
          isSubmitting={grantMutation.isPending}
          onClose={() => setConsentTarget(null)}
          onConfirm={(app) => grantMutation.mutate(app)}
        />
        {revokeConfirmDialog}
      </div>
    );
  }

  return (
    <div
      data-testid="workspace-apps-view"
      className="flex flex-1 flex-col gap-6 overflow-auto p-4 md:p-6"
    >
      <WorkspacePageHeader
        title={t("workspace.apps.title")}
        subtitle={t("workspace.apps.desc")}
        borderless
        className="px-0 py-0 md:px-0"
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={appsQuery.isFetching}
            onClick={() => appsQuery.refetch()}
            data-testid="workspace-apps-refresh-btn"
          >
            <RefreshCw
              className={`mr-1.5 h-4 w-4 ${appsQuery.isFetching ? "animate-spin" : ""}`}
            />
            {t("workspace.apps.refresh")}
          </Button>
        }
      />

      {/* Section 1: Built-in Apps */}
      <section
        data-testid="workspace-builtin-apps-section"
        className="space-y-3"
      >
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-foreground">
            {t("workspace.apps.builtin_section_title", {
              defaultValue: "Built-in Apps",
            })}
          </h2>
        </div>
        <div
          data-testid="workspace-builtin-apps-grid"
          className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3"
        >
          {BUILTIN_APPS.filter((app) =>
            canOpenBuiltin(builtinAccess, app.to),
          ).map((app) => {
            const Icon = app.icon;
            const isPinned = !hiddenCoreApps.includes(app.id);
            return (
              <Card
                key={app.id}
                data-testid={`workspace-builtin-app-card-${app.id}`}
                className="flex flex-col justify-between border-border"
              >
                <CardHeader className="space-y-2">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                        <Icon className="h-4 w-4" />
                      </div>
                      <CardTitle className="truncate text-base">
                        {t(app.labelKey, { defaultValue: app.defaultLabel })}
                      </CardTitle>
                    </div>
                    <Badge variant="secondary" className="shrink-0">
                      {t("workspace.apps.builtin_badge", {
                        defaultValue: "Built-in",
                      })}
                    </Badge>
                  </div>
                  <CardDescription className="line-clamp-2 text-sm">
                    {t(app.descKey, { defaultValue: app.defaultDesc })}
                  </CardDescription>
                </CardHeader>

                <CardFooter className="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-4">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid={`workspace-builtin-pin-${app.id}`}
                    onClick={() => workspaceTheme?.toggleCoreAppPin?.(app.id)}
                  >
                    {isPinned ? (
                      <>
                        <PinOff className="mr-1.5 h-3.5 w-3.5" />
                        {t("workspace.apps.unpin_sidebar", {
                          defaultValue: "Unpin from Sidebar",
                        })}
                      </>
                    ) : (
                      <>
                        <Pin className="mr-1.5 h-3.5 w-3.5" />
                        {t("workspace.apps.pin_sidebar", {
                          defaultValue: "Pin to Sidebar",
                        })}
                      </>
                    )}
                  </Button>
                  <Button
                    asChild
                    size="sm"
                    data-testid={`workspace-builtin-open-${app.id}`}
                  >
                    <Link to={app.to}>
                      <ArrowRight className="mr-1.5 h-4 w-4" />
                      {t("workspace.apps.open")}
                    </Link>
                  </Button>
                </CardFooter>
              </Card>
            );
          })}
        </div>
      </section>

      {/* Section 2: Extension Plugins */}
      <section
        data-testid="workspace-plugin-apps-section"
        className="space-y-3"
      >
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-foreground">
            {t("workspace.apps.plugins_section_title", {
              defaultValue: "Extension Plugins",
            })}
          </h2>
        </div>

        {workspaceTheme?.safeMode?.active ? (
          <EmptyState
            icon={<ShieldAlert className="h-6 w-6" />}
            title={t("workspace.apps.plugins_section_title", {
              defaultValue: "Extension Plugins",
            })}
            description={
              workspaceTheme.safeMode.reason === "server"
                ? t("workspace.safe_mode.banner_server")
                : t("workspace.safe_mode.banner_query")
            }
          />
        ) : appsQuery.isLoading ? (
          <div
            data-testid="workspace-apps-loading"
            className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3"
          >
            {[0, 1, 2].map((idx) => (
              <Card key={idx} className="border-border">
                <CardHeader className="space-y-2">
                  <Skeleton className="h-5 w-40" />
                  <Skeleton className="h-4 w-full" />
                </CardHeader>
                <CardContent className="space-y-2">
                  <Skeleton className="h-5 w-24" />
                  <Skeleton className="h-8 w-full" />
                </CardContent>
              </Card>
            ))}
          </div>
        ) : appsQuery.isError ? (
          <Card className="border-border">
            <CardHeader>
              <CardTitle className="text-base text-destructive">
                {t("workspace.apps.load_error")}
              </CardTitle>
              <CardDescription>
                {t("workspace.apps.load_error_desc")}
              </CardDescription>
            </CardHeader>
            <CardFooter>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => appsQuery.refetch()}
              >
                {t("workspace.apps.retry")}
              </Button>
            </CardFooter>
          </Card>
        ) : apps.length === 0 ? (
          <EmptyState
            icon={<Blocks className="h-6 w-6" />}
            title={t("workspace.apps.empty_title")}
            description={t("workspace.apps.empty_desc")}
          />
        ) : (
          <div
            data-testid="workspace-apps-grid"
            className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3"
          >
            {apps.map((app) => {
              const needsConsent = isConsentRequired(app);
              const scopes = app.delegated_scopes ?? [];
              const displayName = getLocalizedAppName(app, t);
              const displayDescription = getLocalizedAppDescription(app, t);

              return (
                <Card
                  key={app.plugin_id}
                  data-testid={`workspace-app-card-${app.plugin_id}`}
                  className="flex flex-col justify-between border-border"
                >
                  <CardHeader className="space-y-2">
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex min-w-0 items-start gap-2.5">
                        <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
                          <PluginIcon
                            name={app.icon}
                            iconUrl={app.icon_url}
                            className="h-4 w-4"
                          />
                        </div>
                        <div className="min-w-0 space-y-1">
                          <CardTitle className="truncate text-base">
                            {displayName}
                          </CardTitle>
                          {(app.publisher || app.version) && (
                            <p className="truncate text-xs tabular-nums text-muted-foreground">
                              {app.publisher
                                ? `${app.publisher}${app.version ? " · " : ""}`
                                : ""}
                              {app.version ? `v${app.version}` : ""}
                            </p>
                          )}
                        </div>
                      </div>
                      <Badge
                        variant={needsConsent ? "secondary" : "default"}
                        className="shrink-0"
                      >
                        {needsConsent ? (
                          t("workspace.apps.status_not_connected")
                        ) : (
                          <span className="inline-flex items-center gap-1">
                            <CheckCircle2 className="h-3 w-3" />
                            {t("workspace.apps.status_connected")}
                          </span>
                        )}
                      </Badge>
                    </div>
                    <CardDescription className="line-clamp-2 text-sm">
                      {displayDescription}
                    </CardDescription>
                  </CardHeader>

                  <CardContent className="space-y-2">
                    <div className="text-xs font-medium text-muted-foreground">
                      {t("workspace.apps.delegated_scopes")}
                    </div>
                    {scopes.length > 0 ? (
                      <div className="flex flex-wrap gap-1.5">
                        {scopes.map((scope) => (
                          <Badge
                            key={scope}
                            variant="outline"
                            title={scope}
                            className="text-[11px]"
                          >
                            {formatScopeLabel(scope, t)}
                          </Badge>
                        ))}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">
                        {t("workspace.apps.no_scopes")}
                      </p>
                    )}
                  </CardContent>

                  <CardFooter className="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-4">
                    {needsConsent ? (
                      <Button
                        type="button"
                        size="sm"
                        onClick={() => handleOpenOrAdd(app)}
                        data-testid={`workspace-app-add-${app.plugin_id}`}
                      >
                        <ShieldCheck className="mr-1.5 h-4 w-4" />
                        {t("workspace.apps.add_open")}
                      </Button>
                    ) : isSettingsOnlyWorkspaceApp(app) ? (
                      <>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={revokeMutation.isPending}
                          onClick={() => setRevokeTarget(app)}
                          data-testid={`workspace-app-revoke-${app.plugin_id}`}
                        >
                          <Unlink className="mr-1.5 h-4 w-4" />
                          {t("workspace.apps.revoke_access")}
                        </Button>
                        <Button
                          asChild
                          size="sm"
                          data-testid={`workspace-app-settings-${app.plugin_id}`}
                        >
                          <Link
                            to={`/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`}
                          >
                            <Settings className="mr-1.5 h-4 w-4" />
                            {t("workspace.apps.manage_settings", {
                              defaultValue: "管理设置",
                            })}
                          </Link>
                        </Button>
                      </>
                    ) : (
                      <>
                        {hasPluginSettingsTab(app) && (
                          <Button
                            asChild
                            variant="outline"
                            size="sm"
                            data-testid={`workspace-app-settings-${app.plugin_id}`}
                          >
                            <Link
                              to={`/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`}
                            >
                              <Settings className="mr-1.5 h-4 w-4" />
                              {t("workspace.apps.settings")}
                            </Link>
                          </Button>
                        )}
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={revokeMutation.isPending}
                          onClick={() => setRevokeTarget(app)}
                          data-testid={`workspace-app-revoke-${app.plugin_id}`}
                        >
                          <Unlink className="mr-1.5 h-4 w-4" />
                          {t("workspace.apps.revoke_access")}
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          onClick={() => handleOpenOrAdd(app)}
                          data-testid={`workspace-app-open-${app.plugin_id}`}
                        >
                          <ArrowRight className="mr-1.5 h-4 w-4" />
                          {t("workspace.apps.open")}
                        </Button>
                      </>
                    )}
                  </CardFooter>
                </Card>
              );
            })}
          </div>
        )}
      </section>

      <ConsentScopeDialog
        app={consentTarget}
        open={Boolean(consentTarget)}
        isSubmitting={grantMutation.isPending}
        onClose={() => setConsentTarget(null)}
        onConfirm={(app) => grantMutation.mutate(app)}
      />
      {revokeConfirmDialog}
    </div>
  );
}

interface ConsentScopeDialogProps {
  app: NormalizedWorkspaceAppItem | null;
  open: boolean;
  isSubmitting: boolean;
  onClose: () => void;
  onConfirm: (app: NormalizedWorkspaceAppItem) => void;
}

function ConsentScopeDialog({
  app,
  open,
  isSubmitting,
  onClose,
  onConfirm,
}: ConsentScopeDialogProps) {
  const { t } = useTranslation();
  const scopes = app?.delegated_scopes ?? [];
  const appName = app ? getLocalizedAppName(app, t) : "";

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !isSubmitting) {
          onClose();
        }
      }}
    >
      <DialogContent data-testid="workspace-app-consent-dialog">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="h-5 w-5 text-primary" />
            {t("workspace.apps.consent.title")}
          </DialogTitle>
          <DialogDescription>
            {t("workspace.apps.consent.description", { name: appName })}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-3 py-2">
          <div className="text-xs font-medium text-muted-foreground">
            {t("workspace.apps.consent.requested_scopes")}
          </div>
          {scopes.length > 0 ? (
            <ul
              data-testid="workspace-app-consent-scopes"
              className="space-y-2 rounded-md border border-border bg-muted/30 p-3"
            >
              {scopes.map((scope) => (
                <li
                  key={scope}
                  className="flex items-center justify-between gap-2 text-sm"
                >
                  <div className="min-w-0">
                    <div className="text-xs font-medium text-foreground">
                      {formatScopeLabel(scope, t)}
                    </div>
                    <div className="font-mono text-[11px] text-muted-foreground">
                      {scope}
                    </div>
                  </div>
                  <Badge variant="outline" className="text-[11px] shrink-0">
                    {t("workspace.apps.consent.delegated_badge")}
                  </Badge>
                </li>
              ))}
            </ul>
          ) : (
            <p className="rounded-md border border-border bg-muted/30 p-3 text-xs text-muted-foreground">
              {t("workspace.apps.no_scopes")}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={isSubmitting}
            onClick={onClose}
            data-testid="workspace-app-consent-cancel"
          >
            {t("workspace.apps.consent.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!app || isSubmitting}
            onClick={() => app && onConfirm(app)}
            data-testid="workspace-app-consent-confirm"
          >
            {isSubmitting
              ? t("workspace.apps.consent.authorizing")
              : t("workspace.apps.consent.confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
