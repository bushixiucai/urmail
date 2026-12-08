import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  RotateCcw,
  RefreshCw,
  Settings2,
  ShieldCheck,
  SlidersHorizontal,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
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

export type HomeWidgetSize = "1x1" | "2x1";

export interface HomeWidgetPrefItem {
  id: string;
  enabled: boolean;
  order: number;
  size?: HomeWidgetSize;
  config?: Record<string, unknown>;
}

interface AppearancePrefsResponse {
  preferences?: {
    home_widgets?: HomeWidgetPrefItem[];
  };
}

interface DeclarativeWidgetPayload {
  visible?: boolean;
  title?: string;
  value?: string | number;
  subtitle?: string;
  badge?: string;
  action_route?: string;
  action_label?: string;
}

export interface CoreHomeWidgetDefinition {
  id: string;
  titleKey: string;
  icon?: ReactNode;
  defaultSize: HomeWidgetSize;
  defaultEnabled?: boolean;
  defaultConfig?: Record<string, unknown>;
  configSchema?: Record<string, unknown>;
  render: (ctx: {
    size: HomeWidgetSize;
    config: Record<string, unknown>;
  }) => ReactNode;
}

export interface ResolvedHomeWidget extends WorkspaceHomeWidgetManifest {
  is_core?: boolean;
  core_def?: CoreHomeWidgetDefinition;
  plugin_id: string;
  plugin_name: string;
  pref_id: string;
  granted: boolean;
  consent_required: boolean;
  enabled: boolean;
  order: number;
  size: HomeWidgetSize;
  config: Record<string, unknown>;
}

interface SchemaPropertyDef {
  type?: string;
  title?: string;
  title_key?: string;
  enum?: unknown[];
  default?: unknown;
  minimum?: number;
  maximum?: number;
}

function getSchemaProperties(
  schema: Record<string, unknown> | undefined,
): Array<[string, SchemaPropertyDef]> {
  if (!schema || typeof schema !== "object") return [];
  const props = schema.properties;
  if (!props || typeof props !== "object") return [];
  return Object.entries(props as Record<string, unknown>).filter(
    ([, val]) => Boolean(val && typeof val === "object"),
  ) as Array<[string, SchemaPropertyDef]>;
}

function normalizeRpcPath(rawPath: string | undefined): string {
  const trimmed = (rawPath ?? "").trim().replace(/^\/+/, "");
  return trimmed ? `/${trimmed}` : "";
}

function appendConfigQuery(
  rawPath: string,
  config: Record<string, unknown> | undefined,
): string {
  if (!rawPath || !config || Object.keys(config).length === 0) {
    return rawPath;
  }
  const sep = rawPath.includes("?") ? "&" : "?";
  return `${rawPath}${sep}config=${encodeURIComponent(JSON.stringify(config))}`;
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
  const rpcPathWithConfig = appendConfigQuery(rpcSuffix, widget.config);
  const configKey = JSON.stringify(widget.config ?? {});
  const needsInitialConsent = widget.consent_required && !widget.granted;

  const rpcQuery = useQuery({
    queryKey: [
      "workspace",
      "home-widget-rpc",
      mailboxScope,
      widget.plugin_id,
      widget.id,
      rpcSuffix,
      configKey,
    ],
    queryFn: () =>
      mailboxRequest<DeclarativeWidgetPayload>(
        `/api/v1/mailbox/plugins/${encodeURIComponent(widget.plugin_id)}/rpc${rpcPathWithConfig}`,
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
  if (data && data.visible === false) {
    return null;
  }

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

function WidgetConfigForm({
  prefId,
  schema,
  initialConfig,
  disabled,
  onSave,
  onCancel,
}: {
  prefId: string;
  schema: Record<string, unknown>;
  initialConfig: Record<string, unknown>;
  disabled: boolean;
  onSave: (nextConfig: Record<string, unknown>) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const entries = useMemo(() => getSchemaProperties(schema), [schema]);
  const [draft, setDraft] = useState<Record<string, unknown>>(() => ({
    ...initialConfig,
  }));

  useEffect(() => {
    setDraft({ ...initialConfig });
  }, [initialConfig]);

  if (entries.length === 0) return null;

  return (
    <div
      data-testid={`widget-config-form-${prefId}`}
      className="mt-2 space-y-2.5 rounded-md border border-border/70 bg-muted/30 p-2.5"
    >
      {entries.map(([key, prop]) => {
        const label = prop.title_key
          ? t(prop.title_key, { defaultValue: prop.title ?? key })
          : (prop.title ?? key);
        const val = draft[key] ?? prop.default;

        if (prop.type === "boolean") {
          return (
            <div
              key={key}
              className="flex items-center justify-between gap-2 text-xs"
            >
              <Label
                htmlFor={`widget-cfg-${prefId}-${key}`}
                className="text-xs font-normal text-foreground"
              >
                {label}
              </Label>
              <Switch
                id={`widget-cfg-${prefId}-${key}`}
                checked={Boolean(val)}
                onCheckedChange={(checked) =>
                  setDraft((prev) => ({ ...prev, [key]: checked }))
                }
              />
            </div>
          );
        }

        if (Array.isArray(prop.enum) && prop.enum.length > 0) {
          const strVal = val != null ? String(val) : String(prop.enum[0]);
          return (
            <div key={key} className="space-y-1">
              <Label className="text-xs font-normal text-foreground">
                {label}
              </Label>
              <Select
                value={strVal}
                onValueChange={(nextVal) =>
                  setDraft((prev) => ({ ...prev, [key]: nextVal }))
                }
              >
                <SelectTrigger className="h-7 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {prop.enum.map((opt) => (
                    <SelectItem key={String(opt)} value={String(opt)}>
                      {String(opt)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          );
        }

        if (prop.type === "number" || prop.type === "integer") {
          const numVal =
            typeof val === "number" && Number.isFinite(val) ? String(val) : "";
          return (
            <div key={key} className="space-y-1">
              <Label
                htmlFor={`widget-cfg-${prefId}-${key}`}
                className="text-xs font-normal text-foreground"
              >
                {label}
              </Label>
              <Input
                id={`widget-cfg-${prefId}-${key}`}
                type="number"
                min={prop.minimum}
                max={prop.maximum}
                value={numVal}
                onChange={(e) => {
                  const parsed = Number(e.target.value);
                  setDraft((prev) => ({
                    ...prev,
                    [key]: Number.isFinite(parsed) ? parsed : e.target.value,
                  }));
                }}
                className="h-7 text-xs"
              />
            </div>
          );
        }

        return (
          <div key={key} className="space-y-1">
            <Label
              htmlFor={`widget-cfg-${prefId}-${key}`}
              className="text-xs font-normal text-foreground"
            >
              {label}
            </Label>
            <Input
              id={`widget-cfg-${prefId}-${key}`}
              type="text"
              value={val != null ? String(val) : ""}
              onChange={(e) =>
                setDraft((prev) => ({ ...prev, [key]: e.target.value }))
              }
              className="h-7 text-xs"
            />
          </div>
        );
      })}

      <div className="flex items-center justify-end gap-1.5 pt-1">
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={onCancel}
          className="h-7 px-2 text-xs"
        >
          {t("workspace.home.widget_config_cancel")}
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={disabled}
          data-testid={`widget-config-save-${prefId}`}
          onClick={() => onSave(draft)}
          className="h-7 px-2.5 text-xs"
        >
          {t("workspace.home.widget_config_save")}
        </Button>
      </div>
    </div>
  );
}

export interface WorkspaceHomeWidgetsProps {
  coreWidgets?: CoreHomeWidgetDefinition[];
  apps?: NormalizedWorkspaceAppItem[];
  mailboxScope: string;
}

export function WorkspaceHomeWidgets({
  coreWidgets = [],
  apps = [],
  mailboxScope,
}: WorkspaceHomeWidgetsProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const workspaceTheme = useWorkspaceTheme();
  const [customizeOpen, setCustomizeOpen] = useState(false);
  const [configuringId, setConfiguringId] = useState<string | null>(null);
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
        setConfiguringId(null);
      }
    };
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as HTMLElement | null;
      if (target?.closest?.('[role="listbox"]')) {
        return;
      }
      if (popoverRef.current && !popoverRef.current.contains(target)) {
        setCustomizeOpen(false);
        setConfiguringId(null);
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

    const list: Array<
      Omit<ResolvedHomeWidget, "enabled" | "order" | "size" | "config"> & {
        default_size: HomeWidgetSize;
        default_enabled_val: boolean;
        default_config: Record<string, unknown>;
      }
    > = [];

    for (const core of coreWidgets) {
      list.push({
        is_core: true,
        core_def: core,
        id: core.id,
        title_key: core.titleKey,
        config_schema: core.configSchema,
        plugin_id: "core",
        plugin_name: t("workspace.home.widget_core_badge"),
        pref_id: core.id,
        granted: true,
        consent_required: false,
        default_size: core.defaultSize,
        default_enabled_val: core.defaultEnabled !== false,
        default_config: core.defaultConfig ?? {},
      });
    }

    const rawPlugins: Array<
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
      rawPlugins.push(hw);
    }

    for (const app of apps) {
      for (const hw of app.home_widgets ?? []) {
        const key = `${app.plugin_id}:${hw.id}`;
        if (seen.has(key)) continue;
        seen.add(key);
        rawPlugins.push({
          ...hw,
          plugin_id: app.plugin_id,
          granted: !app.needs_consent,
          consent_required: Boolean(
            app.needs_consent || (app.delegated_scopes?.length ?? 0) > 0,
          ),
        });
      }
    }

    for (const item of rawPlugins) {
      const app = appById.get(item.plugin_id);
      const pluginName = app
        ? getLocalizedAppName(app, t)
        : item.plugin_id;
      const consentRequired = Boolean(item.consent_required);
      const granted =
        typeof item.granted === "boolean" ? item.granted : !consentRequired;
      const defaultSize: HomeWidgetSize = item.size === "2x1" ? "2x1" : "1x1";

      list.push({
        ...item,
        is_core: false,
        plugin_name: pluginName,
        pref_id: `plugin:${item.plugin_id}:${item.id}`,
        granted,
        consent_required: consentRequired,
        default_size: defaultSize,
        default_enabled_val: item.default_enabled !== false,
        default_config: {},
      });
    }

    return list;
  }, [coreWidgets, apps, workspaceTheme?.homeWidgets, t]);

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
          prefById.get(w.pref_id) ??
          (!w.is_core
            ? (prefById.get(`${w.plugin_id}:${w.id}`) ?? prefById.get(w.id))
            : undefined);
        const size: HomeWidgetSize =
          pref?.size === "1x1" || pref?.size === "2x1"
            ? pref.size
            : w.default_size;
        const config =
          pref?.config && typeof pref.config === "object"
            ? { ...w.default_config, ...pref.config }
            : { ...w.default_config };
        return {
          ...w,
          enabled: pref ? pref.enabled : w.default_enabled_val,
          order: pref ? pref.order : 10_000 + idx,
          size,
          config,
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
    const payload: HomeWidgetPrefItem[] = nextList.map((w, idx) => {
      const item: HomeWidgetPrefItem = {
        id: w.pref_id,
        enabled: w.enabled,
        order: idx + 1,
        size: w.size,
      };
      if (w.config && Object.keys(w.config).length > 0) {
        item.config = w.config;
      }
      return item;
    });
    savePrefsMutation.mutate(payload);
  };

  const handleToggle = (prefId: string, enabled: boolean) => {
    const next = orderedWidgets.map((w) =>
      w.pref_id === prefId ? { ...w, enabled } : w,
    );
    commitPrefs(next);
  };

  const handleToggleSize = (prefId: string) => {
    const next = orderedWidgets.map((w) =>
      w.pref_id === prefId
        ? { ...w, size: (w.size === "2x1" ? "1x1" : "2x1") as HomeWidgetSize }
        : w,
    );
    commitPrefs(next);
  };

  const handleSaveConfig = (
    prefId: string,
    nextConfig: Record<string, unknown>,
  ) => {
    const next = orderedWidgets.map((w) =>
      w.pref_id === prefId ? { ...w, config: nextConfig } : w,
    );
    commitPrefs(next);
    setConfiguringId(null);
  };

  const handleMove = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= orderedWidgets.length) return;
    const next = [...orderedWidgets];
    const [moved] = next.splice(index, 1);
    next.splice(target, 0, moved);
    commitPrefs(next);
  };

  const handleResetLayout = () => {
    setConfiguringId(null);
    savePrefsMutation.mutate([]);
  };

  const sectionTitle =
    coreWidgets.length > 0
      ? t("workspace.home.dashboard_title")
      : t("workspace.home.plugin_widgets_title");

  return (
    <section
      data-testid="workspace-home-widgets-section"
      aria-label={sectionTitle}
      className="space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          {sectionTitle}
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
              className="absolute right-0 top-full z-40 mt-2 max-h-[75vh] w-96 max-w-[calc(100vw-2rem)] overflow-y-auto rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg"
            >
              <div className="mb-2.5 flex items-center justify-between gap-2">
                <p className="text-xs font-semibold text-foreground">
                  {t("workspace.home.customize_widgets")}
                </p>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  data-testid="reset-home-widgets-btn"
                  disabled={savePrefsMutation.isPending}
                  onClick={handleResetLayout}
                  className="h-6 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
                >
                  <RotateCcw className="h-3 w-3" />
                  <span>{t("workspace.home.reset_layout")}</span>
                </Button>
              </div>
              <ul className="space-y-1.5">
                {orderedWidgets.map((w, idx) => {
                  const title = t(w.title_key, { defaultValue: w.id });
                  const hasConfigSchema =
                    getSchemaProperties(w.config_schema).length > 0;
                  const isConfiguring = configuringId === w.pref_id;

                  return (
                    <li
                      key={w.pref_id}
                      data-testid={`customize-widget-row-${w.pref_id}`}
                      className="rounded-md border border-border/60 bg-background/60 px-2.5 py-1.5"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          {w.is_core && w.core_def?.icon ? (
                            <span className="shrink-0 text-muted-foreground">
                              {w.core_def.icon}
                            </span>
                          ) : (
                            <PluginIcon
                              name={w.icon}
                              className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                            />
                          )}
                          <span className="truncate text-xs font-medium text-foreground">
                            {title}
                          </span>
                          <Badge
                            variant="outline"
                            className="shrink-0 px-1 py-0 text-[10px] font-normal text-muted-foreground"
                          >
                            {w.is_core
                              ? t("workspace.home.widget_core_badge")
                              : w.plugin_name}
                          </Badge>
                        </div>

                        <div className="flex shrink-0 items-center gap-1">
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            className="h-6 px-1.5 text-[10px] font-mono text-muted-foreground"
                            disabled={savePrefsMutation.isPending}
                            aria-label={t("workspace.home.widget_toggle_size")}
                            data-testid={`widget-size-toggle-${w.pref_id}`}
                            onClick={() => handleToggleSize(w.pref_id)}
                          >
                            {w.size}
                          </Button>
                          {hasConfigSchema && (
                            <Button
                              type="button"
                              variant={isConfiguring ? "secondary" : "ghost"}
                              size="icon"
                              className="h-6 w-6"
                              aria-label={t("workspace.home.widget_configure")}
                              data-testid={`widget-configure-${w.pref_id}`}
                              onClick={() =>
                                setConfiguringId((prev) =>
                                  prev === w.pref_id ? null : w.pref_id,
                                )
                              }
                            >
                              <Settings2 className="h-3 w-3" />
                            </Button>
                          )}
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
                      </div>

                      {isConfiguring && w.config_schema && (
                        <WidgetConfigForm
                          prefId={w.pref_id}
                          schema={w.config_schema}
                          initialConfig={w.config}
                          disabled={savePrefsMutation.isPending}
                          onSave={(nextCfg) =>
                            handleSaveConfig(w.pref_id, nextCfg)
                          }
                          onCancel={() => setConfiguringId(null)}
                        />
                      )}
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
            if (widget.is_core && widget.core_def) {
              return (
                <div
                  key={widget.pref_id}
                  data-testid={`home-widget-${widget.pref_id}`}
                  className={cn(
                    "min-w-0",
                    widget.size === "2x1" ? "sm:col-span-2" : "col-span-1",
                  )}
                >
                  {widget.core_def.render({
                    size: widget.size,
                    config: widget.config,
                  })}
                </div>
              );
            }

            if (widget.kind === "iframe") {
              const title = t(widget.title_key, { defaultValue: widget.id });
              const needsConsent = widget.consent_required && !widget.granted;
              const entryUrl = appendConfigQuery(
                widget.iframe_url || widget.path || "",
                widget.config,
              );
              return (
                <Card
                  key={widget.pref_id}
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
                        entry={entryUrl}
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
                key={widget.pref_id}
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
