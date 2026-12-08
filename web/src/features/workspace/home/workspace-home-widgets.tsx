import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  RefreshCw,
  ShieldCheck,
  SlidersHorizontal,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  PluginConsentDialog,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";
import { WorkspaceAppFrame } from "@/features/workspace/apps/workspace-app-frame";
import {
  getLocalizedAppName,
  type NormalizedWorkspaceAppItem,
  type WorkspaceHomeWidgetManifest,
} from "@/features/workspace/apps/workspace-apps-page";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { cn } from "@/lib/utils";

export interface HomeWidgetPrefItem {
  id: string;
  enabled: boolean;
  order: number;
}

interface AppearancePrefsResponse {
  preferences?: {
    home_widgets?: HomeWidgetPrefItem[];
  };
}

interface DeclarativeWidgetPayload {
  title?: string;
  value?: string | number;
  subtitle?: string;
  badge?: string;
  action_route?: string;
  action_label?: string;
}

export interface ResolvedHomeWidget extends WorkspaceHomeWidgetManifest {
  plugin_id: string;
  plugin_name: string;
  pref_id: string;
  granted: boolean;
  consent_required: boolean;
  enabled: boolean;
  order: number;
}

function normalizeRpcPath(rawPath: string | undefined): string {
  const trimmed = (rawPath ?? "").trim().replace(/^\/+/, "");
  return trimmed ? `/${trimmed}` : "";
}

function DeclarativeWidgetCard({
  widget,
  mailboxScope,
  onRequireConsent,
}: {
  widget: ResolvedHomeWidget;
  mailboxScope: string;
  onRequireConsent: (req: PluginConsentRequest) => void;
}) {
  const { t } = useTranslation();
  const title = t(widget.title_key, { defaultValue: widget.id });
  const rpcSuffix = normalizeRpcPath(widget.rpc_path);
  const needsInitialConsent = widget.consent_required && !widget.granted;

  const rpcQuery = useQuery({
    queryKey: [
      "workspace",
      "home-widget-rpc",
      mailboxScope,
      widget.plugin_id,
      widget.id,
      rpcSuffix,
    ],
    queryFn: () =>
      mailboxRequest<DeclarativeWidgetPayload>(
        `/api/v1/mailbox/plugins/${encodeURIComponent(widget.plugin_id)}/rpc${rpcSuffix}`,
      ),
    enabled: Boolean(rpcSuffix) && !needsInitialConsent,
    staleTime: 30_000,
    retry: (failureCount, err) =>
      !extractPluginConsentRequired(err) && failureCount < 1,
  });

  const consentFromError = extractPluginConsentRequired(rpcQuery.error, {
    pluginId: widget.plugin_id,
    pluginName: widget.plugin_name,
  });

  const effectiveConsent: PluginConsentRequest | null = needsInitialConsent
    ? { pluginId: widget.plugin_id, pluginName: widget.plugin_name }
    : consentFromError;

  const data = rpcQuery.data;
  const displayTitle = data?.title?.trim() || title;
  const actionRoute =
    typeof data?.action_route === "string" &&
    data.action_route.trim().startsWith("/")
      ? data.action_route.trim()
      : undefined;

  return (
    <Card
      data-testid={`home-widget-${widget.plugin_id}-${widget.id}`}
      className={cn(
        "h-full flex flex-col justify-between",
        widget.size === "2x1" ? "sm:col-span-2" : "col-span-1",
      )}
    >
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
        <div className="flex min-w-0 items-center gap-2">
          <PluginIcon
            name={widget.icon}
            className="h-4 w-4 shrink-0 text-primary"
          />
          <CardTitle className="truncate text-sm font-medium">
            {displayTitle}
          </CardTitle>
        </div>
        {data?.badge ? (
          <Badge variant="secondary" className="shrink-0">
            {data.badge}
          </Badge>
        ) : null}
      </CardHeader>

      <CardContent className="pt-0">
        {effectiveConsent ? (
          <div className="flex items-center justify-between gap-3 rounded-md border border-dashed border-border bg-muted/30 px-3 py-2.5">
            <span className="truncate text-xs text-muted-foreground">
              {t("workspace.home.widget_consent_needed")}
            </span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              data-testid={`widget-authorize-${widget.plugin_id}-${widget.id}`}
              onClick={() => onRequireConsent(effectiveConsent)}
              className="h-7 shrink-0 px-2.5 text-xs"
            >
              <ShieldCheck className="mr-1 h-3.5 w-3.5" />
              {t("workspace.home.widget_authorize")}
            </Button>
          </div>
        ) : rpcQuery.isLoading ? (
          <div className="space-y-2">
            <Skeleton className="h-7 w-20" />
            <Skeleton className="h-3.5 w-3/4" />
          </div>
        ) : rpcQuery.isError ? (
          <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
            <span className="flex items-center gap-1.5 truncate">
              <AlertCircle className="h-3.5 w-3.5 shrink-0 text-destructive" />
              <span className="truncate">{t("workspace.home.load_error")}</span>
            </span>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => void rpcQuery.refetch()}
              className="h-7 shrink-0 px-2 text-xs"
            >
              <RefreshCw className="mr-1 h-3 w-3" />
              {t("workspace.home.retry")}
            </Button>
          </div>
        ) : (
          <div className="space-y-1.5">
            {data?.value !== undefined && data?.value !== null ? (
              <p className="text-2xl font-semibold tabular-nums text-foreground">
                {String(data.value)}
              </p>
            ) : null}
            {data?.subtitle ? (
              <p className="line-clamp-2 text-xs text-muted-foreground">
                {data.subtitle}
              </p>
            ) : null}
            {actionRoute ? (
              <div className="pt-1">
                <Link
                  to={actionRoute}
                  className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                >
                  <span>
                    {data?.action_label?.trim() || t("workspace.home.view_all")}
                  </span>
                  <ArrowRight className="h-3 w-3" />
                </Link>
              </div>
            ) : null}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export interface WorkspaceHomeWidgetsProps {
  apps?: NormalizedWorkspaceAppItem[];
  mailboxScope: string;
}

export function WorkspaceHomeWidgets({
  apps = [],
  mailboxScope,
}: WorkspaceHomeWidgetsProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const workspaceTheme = useWorkspaceTheme();
  const [customizeOpen, setCustomizeOpen] = useState(false);
  const [consentReq, setConsentReq] = useState<PluginConsentRequest | null>(
    null,
  );
  const popoverRef = useRef<HTMLDivElement | null>(null);

  const prefsQueryKey = useMemo(
    () => ["workspace", "appearance-prefs", mailboxScope] as const,
    [mailboxScope],
  );

  const appearanceQuery = useQuery({
    queryKey: prefsQueryKey,
    queryFn: () =>
      mailboxRequest<AppearancePrefsResponse>(
        "/api/v1/mailbox/preferences/appearance",
      ),
    staleTime: 30_000,
    retry: 1,
  });

  useEffect(() => {
    if (!customizeOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setCustomizeOpen(false);
      }
    };
    const onPointerDown = (e: MouseEvent) => {
      if (
        popoverRef.current &&
        !popoverRef.current.contains(e.target as Node)
      ) {
        setCustomizeOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    document.addEventListener("mousedown", onPointerDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("mousedown", onPointerDown);
    };
  }, [customizeOpen]);

  const declaredWidgets = useMemo(() => {
    const appById = new Map<string, NormalizedWorkspaceAppItem>();
    for (const app of apps) {
      appById.set(app.plugin_id, app);
    }

    const rawList: Array<
      WorkspaceHomeWidgetManifest & {
        plugin_id: string;
        granted?: boolean;
        consent_required?: boolean;
      }
    > = [];
    const seen = new Set<string>();

    for (const hw of workspaceTheme?.homeWidgets ?? []) {
      const key = `${hw.plugin_id}:${hw.id}`;
      if (seen.has(key)) continue;
      seen.add(key);
      rawList.push(hw);
    }

    for (const app of apps) {
      for (const hw of app.home_widgets ?? []) {
        const key = `${app.plugin_id}:${hw.id}`;
        if (seen.has(key)) continue;
        seen.add(key);
        rawList.push({
          ...hw,
          plugin_id: app.plugin_id,
          granted: !app.needs_consent,
          consent_required: Boolean(
            app.needs_consent || (app.delegated_scopes?.length ?? 0) > 0,
          ),
        });
      }
    }

    const idCounts = new Map<string, number>();
    for (const item of rawList) {
      idCounts.set(item.id, (idCounts.get(item.id) ?? 0) + 1);
    }

    return rawList.map((item) => {
      const app = appById.get(item.plugin_id);
      const pluginName = app
        ? getLocalizedAppName(app, t)
        : item.plugin_id;
      const prefId =
        (idCounts.get(item.id) ?? 0) > 1
          ? `${item.plugin_id}:${item.id}`
          : item.id;
      const consentRequired = Boolean(item.consent_required);
      const granted =
        typeof item.granted === "boolean" ? item.granted : !consentRequired;
      return {
        ...item,
        plugin_name: pluginName,
        pref_id: prefId,
        granted,
        consent_required: consentRequired,
      };
    });
  }, [apps, workspaceTheme?.homeWidgets, t]);

  const savedPrefs = useMemo(
    () => appearanceQuery.data?.preferences?.home_widgets ?? [],
    [appearanceQuery.data],
  );

  const orderedWidgets = useMemo<ResolvedHomeWidget[]>(() => {
    const prefById = new Map<string, HomeWidgetPrefItem>();
    for (const pref of savedPrefs) {
      prefById.set(pref.id, pref);
    }

    return declaredWidgets
      .map((w, idx) => {
        const pref =
          prefById.get(w.pref_id) ?? prefById.get(`${w.plugin_id}:${w.id}`);
        return {
          ...w,
          enabled: pref ? pref.enabled : true,
          order: pref ? pref.order : 10_000 + idx,
        };
      })
      .sort((a, b) => a.order - b.order);
  }, [declaredWidgets, savedPrefs]);

  const savePrefsMutation = useMutation({
    mutationFn: (nextPrefs: HomeWidgetPrefItem[]) =>
      mailboxRequest<AppearancePrefsResponse>(
        "/api/v1/mailbox/preferences/appearance",
        {
          method: "PATCH",
          body: { home_widgets: nextPrefs },
        },
      ),
    onMutate: async (nextPrefs) => {
      await queryClient.cancelQueries({ queryKey: prefsQueryKey });
      const prev = queryClient.getQueryData<AppearancePrefsResponse>(
        prefsQueryKey,
      );
      queryClient.setQueryData<AppearancePrefsResponse>(prefsQueryKey, (old) => ({
        ...old,
        preferences: {
          ...old?.preferences,
          home_widgets: nextPrefs,
        },
      }));
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev) {
        queryClient.setQueryData(prefsQueryKey, ctx.prev);
      }
      toast.error(t("workspace.home.load_error"));
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: prefsQueryKey });
    },
  });

  if (declaredWidgets.length === 0) {
    return null;
  }

  const visibleWidgets = orderedWidgets.filter((w) => w.enabled);

  const commitPrefs = (nextList: ResolvedHomeWidget[]) => {
    const payload: HomeWidgetPrefItem[] = nextList.map((w, idx) => ({
      id: w.pref_id,
      enabled: w.enabled,
      order: idx + 1,
    }));
    savePrefsMutation.mutate(payload);
  };

  const handleToggle = (prefId: string, enabled: boolean) => {
    const next = orderedWidgets.map((w) =>
      w.pref_id === prefId ? { ...w, enabled } : w,
    );
    commitPrefs(next);
  };

  const handleMove = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= orderedWidgets.length) return;
    const next = [...orderedWidgets];
    const [moved] = next.splice(index, 1);
    next.splice(target, 0, moved);
    commitPrefs(next);
  };

  return (
    <section
      data-testid="workspace-home-widgets-section"
      aria-label={t("workspace.home.plugin_widgets_title")}
      className="space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          {t("workspace.home.plugin_widgets_title")}
        </h2>

        <div className="relative" ref={popoverRef}>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="customize-home-widgets-btn"
            aria-expanded={customizeOpen}
            onClick={() => setCustomizeOpen((prev) => !prev)}
            className="h-8 gap-1.5 text-xs"
          >
            <SlidersHorizontal className="h-3.5 w-3.5" />
            <span>{t("workspace.home.customize_widgets")}</span>
          </Button>

          {customizeOpen && (
            <div
              role="dialog"
              aria-label={t("workspace.home.customize_widgets")}
              data-testid="customize-home-widgets-popover"
              className="absolute right-0 top-full z-40 mt-2 w-80 rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg"
            >
              <p className="mb-2 text-xs font-semibold text-foreground">
                {t("workspace.home.customize_widgets")}
              </p>
              <ul className="space-y-1.5">
                {orderedWidgets.map((w, idx) => {
                  const title = t(w.title_key, { defaultValue: w.id });
                  return (
                    <li
                      key={`${w.plugin_id}:${w.id}`}
                      data-testid={`customize-widget-row-${w.pref_id}`}
                      className="flex items-center justify-between gap-2 rounded-md border border-border/60 bg-background/60 px-2.5 py-1.5"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <PluginIcon
                          name={w.icon}
                          className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="truncate text-xs font-medium text-foreground">
                          {title}
                        </span>
                      </div>

                      <div className="flex shrink-0 items-center gap-1">
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          className="h-6 w-6"
                          disabled={idx === 0 || savePrefsMutation.isPending}
                          aria-label={t("workspace.home.widget_move_up")}
                          data-testid={`widget-move-up-${w.pref_id}`}
                          onClick={() => handleMove(idx, -1)}
                        >
                          <ArrowUp className="h-3 w-3" />
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          className="h-6 w-6"
                          disabled={
                            idx === orderedWidgets.length - 1 ||
                            savePrefsMutation.isPending
                          }
                          aria-label={t("workspace.home.widget_move_down")}
                          data-testid={`widget-move-down-${w.pref_id}`}
                          onClick={() => handleMove(idx, 1)}
                        >
                          <ArrowDown className="h-3 w-3" />
                        </Button>
                        <Switch
                          checked={w.enabled}
                          disabled={savePrefsMutation.isPending}
                          aria-label={title}
                          data-testid={`widget-toggle-${w.pref_id}`}
                          onCheckedChange={(checked) =>
                            handleToggle(w.pref_id, checked)
                          }
                        />
                      </div>
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
        </div>
      </div>

      {visibleWidgets.length > 0 && (
        <div
          data-testid="home-widgets-grid"
          className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4"
        >
          {visibleWidgets.map((widget) => {
            if (widget.kind === "iframe") {
              const title = t(widget.title_key, { defaultValue: widget.id });
              const needsConsent = widget.consent_required && !widget.granted;
              return (
                <Card
                  key={`${widget.plugin_id}:${widget.id}`}
                  data-testid={`home-widget-${widget.plugin_id}-${widget.id}`}
                  className={cn(
                    "overflow-hidden",
                    widget.size === "2x1" ? "sm:col-span-2" : "col-span-1",
                  )}
                >
                  <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                    <div className="flex min-w-0 items-center gap-2">
                      <PluginIcon
                        name={widget.icon}
                        className="h-4 w-4 shrink-0 text-primary"
                      />
                      <CardTitle className="truncate text-sm font-medium">
                        {title}
                      </CardTitle>
                    </div>
                  </CardHeader>
                  <CardContent className="p-0">
                    {needsConsent ? (
                      <div className="mx-4 mb-4 flex items-center justify-between gap-3 rounded-md border border-dashed border-border bg-muted/30 px-3 py-2.5">
                        <span className="truncate text-xs text-muted-foreground">
                          {t("workspace.home.widget_consent_needed")}
                        </span>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          data-testid={`widget-authorize-${widget.plugin_id}-${widget.id}`}
                          onClick={() =>
                            setConsentReq({
                              pluginId: widget.plugin_id,
                              pluginName: widget.plugin_name,
                            })
                          }
                          className="h-7 shrink-0 px-2.5 text-xs"
                        >
                          <ShieldCheck className="mr-1 h-3.5 w-3.5" />
                          {t("workspace.home.widget_authorize")}
                        </Button>
                      </div>
                    ) : (
                      <WorkspaceAppFrame
                        borderless
                        pluginId={widget.plugin_id}
                        entry={widget.iframe_url || widget.path}
                        title={title}
                        initialHeight={180}
                      />
                    )}
                  </CardContent>
                </Card>
              );
            }

            return (
              <DeclarativeWidgetCard
                key={`${widget.plugin_id}:${widget.id}`}
                widget={widget}
                mailboxScope={mailboxScope}
                onRequireConsent={(req) => setConsentReq(req)}
              />
            );
          })}
        </div>
      )}

      <PluginConsentDialog
        request={consentReq}
        onClose={() => setConsentReq(null)}
        onGranted={() => {
          void queryClient.invalidateQueries({
            queryKey: ["workspace", "home-widget-rpc", mailboxScope],
          });
          void queryClient.invalidateQueries({
            queryKey: workspaceKeys.apps(mailboxScope),
          });
          workspaceTheme?.reloadThemeBootstrap();
        }}
      />
    </section>
  );
}
