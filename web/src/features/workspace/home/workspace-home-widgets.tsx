import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  DndContext,
  DragOverlay,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  rectSortingStrategy,
  sortableKeyboardCoordinates,
  useSortable,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  AlertCircle,
  ArrowRight,
  Check,
  EyeOff,
  GripVertical,
  Plus,
  RotateCcw,
  RefreshCw,
  Settings2,
  ShieldCheck,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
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

export interface DeclarativeWidgetItem {
  id?: string;
  label?: string;
  label_key?: string;
  label_params?: Record<string, unknown>;
  meta?: string;
  meta_key?: string;
  meta_params?: Record<string, unknown>;
  status?: "ok" | "warn" | "error" | "idle";
  route?: string;
}

export interface DeclarativeWidgetAction {
  id?: string;
  label?: string;
  label_key?: string;
  route?: string;
  variant?: "default" | "outline" | "ghost";
}

export interface DeclarativeWidgetEmpty {
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  action_label?: string;
  action_label_key?: string;
  action_route?: string;
}

export interface DeclarativeWidgetPayload {
  visible?: boolean;
  title?: string;
  title_key?: string;
  title_params?: Record<string, unknown>;
  value?: string | number;
  value_key?: string;
  value_params?: Record<string, unknown>;
  subtitle?: string;
  subtitle_key?: string;
  subtitle_params?: Record<string, unknown>;
  badge?: string;
  badge_key?: string;
  badge_variant?:
    | "default"
    | "secondary"
    | "destructive"
    | "outline"
    | "success";
  action_route?: string;
  action_label?: string;
  action_label_key?: string;
  items?: DeclarativeWidgetItem[];
  actions?: DeclarativeWidgetAction[];
  empty?: DeclarativeWidgetEmpty;
}

function resolveI18nText(
  t: TFunction,
  key?: string,
  params?: Record<string, unknown>,
  fallback?: string,
): string | undefined {
  if (key && key.trim()) {
    return String(
      t(key.trim(), {
        ...(params ?? {}),
        defaultValue: fallback ?? key.trim(),
      }),
    );
  }
  return fallback?.trim() || undefined;
}

function normalizeSafeRoute(route?: string): string | undefined {
  if (typeof route !== "string") return undefined;
  const trimmed = route.trim();
  return trimmed.startsWith("/") ? trimmed : undefined;
}

const ITEM_STATUS_DOT_CLASS: Record<
  NonNullable<DeclarativeWidgetItem["status"]>,
  string
> = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  error: "bg-destructive",
  idle: "bg-muted-foreground/50",
};

export interface CoreHomeWidgetDefinition {
  id: string;
  titleKey: string;
  icon?: ReactNode;
  slot?: "kpi" | "overview";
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
  slot: "kpi" | "overview";
  granted: boolean;
  consent_required: boolean;
  enabled: boolean;
  order: number;
  size: HomeWidgetSize;
  config: Record<string, unknown>;
}

function useMasonryColumns(): number {
  const getCols = () => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return 3;
    }
    if (window.matchMedia("(min-width: 1024px)").matches) return 3;
    if (window.matchMedia("(min-width: 640px)").matches) return 2;
    return 1;
  };

  const [cols, setCols] = useState<number>(getCols);

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const lg = window.matchMedia("(min-width: 1024px)");
    const sm = window.matchMedia("(min-width: 640px)");
    const update = () => setCols(getCols());
    update();
    lg.addEventListener?.("change", update);
    sm.addEventListener?.("change", update);
    return () => {
      lg.removeEventListener?.("change", update);
      sm.removeEventListener?.("change", update);
    };
  }, []);

  return cols;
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

  const displayTitle =
    resolveI18nText(t, data?.title_key, data?.title_params, data?.title) ??
    title;
  const displayBadge = resolveI18nText(
    t,
    data?.badge_key,
    undefined,
    data?.badge,
  );
  const badgeVariant = data?.badge_variant ?? "secondary";
  const displayValue = data?.value_key
    ? resolveI18nText(
        t,
        data.value_key,
        data.value_params,
        data.value !== undefined && data.value !== null
          ? String(data.value)
          : undefined,
      )
    : data?.value !== undefined && data?.value !== null
      ? String(data.value)
      : undefined;
  const displaySubtitle = resolveI18nText(
    t,
    data?.subtitle_key,
    data?.subtitle_params,
    data?.subtitle,
  );
  const actionRoute = normalizeSafeRoute(data?.action_route);
  const actionLabel =
    resolveI18nText(
      t,
      data?.action_label_key,
      undefined,
      data?.action_label,
    ) ?? t("workspace.home.view_all");
  const items = Array.isArray(data?.items) ? data.items : [];
  const actions = Array.isArray(data?.actions) ? data.actions : [];
  const showEmpty =
    Boolean(data?.empty) &&
    items.length === 0 &&
    displayValue === undefined;

  if (widget.slot === "kpi") {
    const kpiBody = (
      <Card
        data-testid={`home-widget-${widget.plugin_id}-${widget.id}`}
        className={cn(
          "h-full overflow-hidden transition-colors",
          actionRoute && "group-hover:border-primary/50",
        )}
      >
        <CardContent className="flex h-full items-center justify-between gap-3 p-4">
          <div className="min-w-0 space-y-1">
            <p className="truncate text-xs font-medium text-muted-foreground">
              {displayTitle}
            </p>
            {effectiveConsent ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid={`widget-authorize-${widget.plugin_id}-${widget.id}`}
                onClick={(e) => {
                  e.preventDefault();
                  onRequireConsent(effectiveConsent);
                }}
                className="h-7 px-2 text-xs"
              >
                <ShieldCheck className="mr-1 h-3.5 w-3.5" />
                {t("workspace.home.widget_authorize")}
              </Button>
            ) : rpcQuery.isLoading ? (
              <Skeleton className="h-7 w-14" />
            ) : rpcQuery.isError ? (
              <span className="text-sm text-destructive">—</span>
            ) : (
              <div className="flex items-center gap-2">
                <p className="truncate text-2xl font-semibold tabular-nums text-foreground">
                  {displayValue ?? "—"}
                </p>
                {displayBadge ? (
                  <Badge variant={badgeVariant} className="shrink-0">
                    {displayBadge}
                  </Badge>
                ) : null}
              </div>
            )}
            {displaySubtitle ? (
              <p className="truncate text-xs text-muted-foreground">
                {displaySubtitle}
              </p>
            ) : null}
          </div>
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <PluginIcon name={widget.icon} className="h-4 w-4" />
          </div>
        </CardContent>
      </Card>
    );

    if (actionRoute && !effectiveConsent) {
      return (
        <Link
          to={actionRoute}
          className="group block h-full focus:outline-none"
        >
          {kpiBody}
        </Link>
      );
    }
    return kpiBody;
  }

  return (
    <Card data-testid={`home-widget-${widget.plugin_id}-${widget.id}`}>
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
        {displayBadge ? (
          <Badge variant={badgeVariant} className="shrink-0">
            {displayBadge}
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
        ) : showEmpty && data?.empty ? (
          <div
            data-testid={`widget-empty-${widget.plugin_id}-${widget.id}`}
            className="space-y-1.5 rounded-md border border-dashed border-border bg-muted/20 px-3 py-3 text-center"
          >
            {(() => {
              const emptyTitle = resolveI18nText(
                t,
                data.empty.title_key,
                undefined,
                data.empty.title,
              );
              const emptyDesc = resolveI18nText(
                t,
                data.empty.description_key,
                undefined,
                data.empty.description,
              );
              const emptyActionLabel =
                resolveI18nText(
                  t,
                  data.empty.action_label_key,
                  undefined,
                  data.empty.action_label,
                ) ?? t("workspace.home.view_all");
              const emptyActionRoute = normalizeSafeRoute(
                data.empty.action_route,
              );
              return (
                <>
                  {emptyTitle ? (
                    <p className="text-xs font-medium text-foreground">
                      {emptyTitle}
                    </p>
                  ) : null}
                  {emptyDesc ? (
                    <p className="text-xs text-muted-foreground">{emptyDesc}</p>
                  ) : null}
                  {emptyActionRoute ? (
                    <div className="pt-1">
                      <Button
                        asChild
                        size="sm"
                        variant="outline"
                        className="h-7 px-2.5 text-xs"
                      >
                        <Link to={emptyActionRoute}>{emptyActionLabel}</Link>
                      </Button>
                    </div>
                  ) : null}
                </>
              );
            })()}
          </div>
        ) : (
          <div className="space-y-2">
            {displayValue !== undefined ? (
              <p className="text-2xl font-semibold tabular-nums text-foreground">
                {displayValue}
              </p>
            ) : null}
            {displaySubtitle ? (
              <p className="line-clamp-2 text-xs text-muted-foreground">
                {displaySubtitle}
              </p>
            ) : null}
            {items.length > 0 ? (
              <ul className="space-y-1">
                {items.map((item, idx) => {
                  const itemLabel =
                    resolveI18nText(
                      t,
                      item.label_key,
                      item.label_params,
                      item.label,
                    ) ??
                    item.id ??
                    "";
                  const itemMeta = resolveI18nText(
                    t,
                    item.meta_key,
                    item.meta_params,
                    item.meta,
                  );
                  const itemRoute = normalizeSafeRoute(item.route);
                  const dotClass = item.status
                    ? ITEM_STATUS_DOT_CLASS[item.status]
                    : undefined;
                  const content = (
                    <>
                      <span className="flex min-w-0 items-center gap-2">
                        {dotClass ? (
                          <span
                            aria-hidden="true"
                            className={cn(
                              "h-2 w-2 shrink-0 rounded-full",
                              dotClass,
                            )}
                          />
                        ) : null}
                        <span className="truncate text-xs font-medium text-foreground">
                          {itemLabel}
                        </span>
                      </span>
                      {itemMeta ? (
                        <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">
                          {itemMeta}
                        </span>
                      ) : null}
                    </>
                  );
                  return (
                    <li key={item.id ?? idx}>
                      {itemRoute ? (
                        <Link
                          to={itemRoute}
                          className="flex items-center justify-between gap-2 rounded-md px-2 py-1.5 transition-colors hover:bg-accent/60"
                        >
                          {content}
                        </Link>
                      ) : (
                        <div className="flex items-center justify-between gap-2 rounded-md px-2 py-1.5">
                          {content}
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            ) : null}
            {(() => {
              const seen = new Set<string>();
              const resolvedActions = actions
                .map((act, idx) => {
                  const actLabel = resolveI18nText(
                    t,
                    act.label_key,
                    undefined,
                    act.label,
                  );
                  if (!actLabel) return null;
                  const actRoute = normalizeSafeRoute(act.route);
                  const dedupeKey = `${actRoute ?? ""}::${actLabel}`;
                  if (seen.has(dedupeKey)) return null;
                  seen.add(dedupeKey);
                  return { act, idx, actLabel, actRoute };
                })
                .filter(
                  (
                    entry,
                  ): entry is {
                    act: NonNullable<(typeof actions)[number]>;
                    idx: number;
                    actLabel: string;
                    actRoute: string | undefined;
                  } => entry !== null,
                );

              if (resolvedActions.length > 0) {
                return (
                  <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                    {resolvedActions.map(({ act, idx, actLabel, actRoute }) =>
                      actRoute ? (
                        <Button
                          key={act.id ?? idx}
                          asChild
                          variant={act.variant ?? "outline"}
                          size="sm"
                          className="h-7 px-2.5 text-xs"
                        >
                          <Link to={actRoute}>{actLabel}</Link>
                        </Button>
                      ) : (
                        <Button
                          key={act.id ?? idx}
                          type="button"
                          variant={act.variant ?? "outline"}
                          size="sm"
                          disabled
                          className="h-7 px-2.5 text-xs"
                        >
                          {actLabel}
                        </Button>
                      ),
                    )}
                  </div>
                );
              }

              if (actionRoute) {
                return (
                  <div className="pt-0.5">
                    <Link
                      to={actionRoute}
                      className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                    >
                      <span>{actionLabel}</span>
                      <ArrowRight className="h-3 w-3" />
                    </Link>
                  </div>
                );
              }

              return null;
            })()}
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
      className="space-y-3 pt-1"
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

interface DeclaredWidgetMeta
  extends Omit<ResolvedHomeWidget, "enabled" | "order" | "size" | "config"> {
  default_size: HomeWidgetSize;
  default_enabled_val: boolean;
  default_config: Record<string, unknown>;
}

function SortableWidgetWrapper({
  widget,
  editing,
  hasConfigSchema,
  onConfigure,
  onHide,
  children,
}: {
  widget: ResolvedHomeWidget;
  editing: boolean;
  hasConfigSchema: boolean;
  onConfigure: (prefId: string) => void;
  onHide: (prefId: string) => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({
    id: widget.pref_id,
    disabled: !editing,
  });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  };

  return (
    <div
      ref={setNodeRef}
      style={style}
      data-testid={`sortable-widget-${widget.pref_id}`}
      className={cn(
        "relative min-w-0",
        widget.slot === "kpi" && "h-[92px]",
        editing && "rounded-xl ring-1 ring-primary/30",
        isDragging && "z-30 opacity-40",
      )}
    >
      {editing && (
        <div
          data-testid={`widget-edit-toolbar-${widget.pref_id}`}
          className="absolute right-2 top-2 z-20 flex items-center gap-0.5 rounded-md border border-border bg-background/95 p-0.5 shadow-sm backdrop-blur-sm"
        >
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6 cursor-grab text-muted-foreground hover:text-foreground active:cursor-grabbing"
            aria-label={t("workspace.home.widget_drag_handle", {
              defaultValue: "Drag to reorder",
            })}
            data-testid={`widget-drag-handle-${widget.pref_id}`}
            {...attributes}
            {...listeners}
          >
            <GripVertical className="h-3.5 w-3.5" />
          </Button>
          {hasConfigSchema && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="h-6 w-6 text-muted-foreground hover:text-foreground"
              aria-label={t("workspace.home.widget_configure")}
              data-testid={`widget-configure-${widget.pref_id}`}
              onClick={() => onConfigure(widget.pref_id)}
            >
              <Settings2 className="h-3.5 w-3.5" />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6 text-muted-foreground hover:text-destructive"
            aria-label={t("workspace.home.widget_hide", {
              defaultValue: "Hide widget",
            })}
            data-testid={`widget-hide-${widget.pref_id}`}
            onClick={() => onHide(widget.pref_id)}
          >
            <EyeOff className="h-3.5 w-3.5" />
          </Button>
        </div>
      )}
      {children}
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
  const masonryCols = useMasonryColumns();
  const [editing, setEditing] = useState(false);
  const [draftWidgets, setDraftWidgets] = useState<ResolvedHomeWidget[]>([]);
  const [draftReset, setDraftReset] = useState(false);
  const [configuringId, setConfiguringId] = useState<string | null>(null);
  const [activeDragId, setActiveDragId] = useState<string | null>(null);
  const [consentReq, setConsentReq] = useState<PluginConsentRequest | null>(
    null,
  );

  const sensors = useSensors(
    useSensor(PointerSensor, {
      activationConstraint: { distance: 6 },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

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

  const declaredWidgets = useMemo(() => {
    const appById = new Map<string, NormalizedWorkspaceAppItem>();
    for (const app of apps) {
      appById.set(app.plugin_id, app);
    }

    const list: DeclaredWidgetMeta[] = [];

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
        slot: core.slot === "kpi" ? "kpi" : "overview",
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
        slot: item.slot === "kpi" ? "kpi" : "overview",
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

  const displayWidgets = editing ? draftWidgets : orderedWidgets;
  const kpiWidgets = displayWidgets.filter((w) => w.slot === "kpi");
  const overviewWidgets = displayWidgets.filter((w) => w.slot !== "kpi");
  const visibleKpiWidgets = kpiWidgets.filter((w) => w.enabled);
  const visibleOverviewWidgets = overviewWidgets.filter((w) => w.enabled);
  const visibleWidgets = displayWidgets.filter((w) => w.enabled);
  const hiddenKpiWidgets = kpiWidgets.filter((w) => !w.enabled);
  const hiddenOverviewWidgets = overviewWidgets.filter((w) => !w.enabled);
  const hiddenWidgets = displayWidgets.filter((w) => !w.enabled);
  const configuringWidget = editing
    ? draftWidgets.find((w) => w.pref_id === configuringId)
    : undefined;
  const activeDragWidget = activeDragId
    ? visibleWidgets.find((w) => w.pref_id === activeDragId)
    : undefined;

  const enterEditMode = () => {
    setDraftWidgets(
      orderedWidgets.map((w) => ({
        ...w,
        config: { ...w.config },
      })),
    );
    setDraftReset(false);
    setConfiguringId(null);
    setActiveDragId(null);
    setEditing(true);
  };

  const handleCancelEdit = () => {
    setEditing(false);
    setConfiguringId(null);
    setDraftReset(false);
    setActiveDragId(null);
  };

  const handleDoneEdit = () => {
    if (draftReset) {
      savePrefsMutation.mutate([]);
    } else {
      const payload: HomeWidgetPrefItem[] = draftWidgets.map((w, idx) => {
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
    }
    setEditing(false);
    setConfiguringId(null);
    setDraftReset(false);
    setActiveDragId(null);
  };

  const handleHideDraftWidget = (prefId: string) => {
    setDraftReset(false);
    setDraftWidgets((prev) =>
      prev.map((w) => (w.pref_id === prefId ? { ...w, enabled: false } : w)),
    );
  };

  const handleRestoreDraftWidget = (prefId: string) => {
    setDraftReset(false);
    setDraftWidgets((prev) =>
      prev.map((w) => (w.pref_id === prefId ? { ...w, enabled: true } : w)),
    );
  };

  const handleSaveDraftConfig = (
    prefId: string,
    nextConfig: Record<string, unknown>,
  ) => {
    setDraftReset(false);
    setDraftWidgets((prev) =>
      prev.map((w) =>
        w.pref_id === prefId ? { ...w, config: nextConfig } : w,
      ),
    );
    setConfiguringId(null);
  };

  const handleResetDraftLayout = () => {
    setConfiguringId(null);
    setDraftReset(true);
    setDraftWidgets(
      declaredWidgets.map((w, idx) => ({
        ...w,
        enabled: w.default_enabled_val,
        order: idx + 1,
        size: w.default_size,
        config: { ...w.default_config },
      })),
    );
  };

  const handleDragStart = (event: DragStartEvent) => {
    setActiveDragId(String(event.active.id));
  };

  const handleZoneDragEnd = (
    zone: "kpi" | "overview",
    event: DragEndEvent,
  ) => {
    setActiveDragId(null);
    const { active, over } = event;
    if (!over || active.id === over.id) return;

    const zoneVisible =
      zone === "kpi" ? visibleKpiWidgets : visibleOverviewWidgets;
    const oldIndex = zoneVisible.findIndex((w) => w.pref_id === active.id);
    const newIndex = zoneVisible.findIndex((w) => w.pref_id === over.id);
    if (oldIndex === -1 || newIndex === -1) return;

    const reorderedZone = arrayMove(zoneVisible, oldIndex, newIndex);
    const otherZoneVisible =
      zone === "kpi" ? visibleOverviewWidgets : visibleKpiWidgets;
    setDraftReset(false);
    setDraftWidgets(
      zone === "kpi"
        ? [...reorderedZone, ...otherZoneVisible, ...hiddenWidgets]
        : [...otherZoneVisible, ...reorderedZone, ...hiddenWidgets],
    );
  };

  const renderWidgetBody = (widget: ResolvedHomeWidget) => {
    if (widget.is_core && widget.core_def) {
      return (
        <div
          data-testid={`home-widget-${widget.pref_id}`}
          className="min-w-0"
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
      const defaultHeight =
        widget.height && widget.height > 0
          ? widget.height
          : widget.slot === "kpi"
            ? 96
            : 180;

      return (
        <Card
          data-testid={`home-widget-${widget.plugin_id}-${widget.id}`}
          className="overflow-hidden"
        >
          {!widget.frameless && (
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
          )}
          <CardContent className="p-0">
            {needsConsent ? (
              <div className="mx-4 my-4 flex items-center justify-between gap-3 rounded-md border border-dashed border-border bg-muted/30 px-3 py-2.5">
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
              <div
                className={cn(
                  "relative",
                  editing && "pointer-events-none select-none",
                )}
              >
                <WorkspaceAppFrame
                  borderless
                  pluginId={widget.plugin_id}
                  entry={entryUrl}
                  title={title}
                  initialHeight={defaultHeight}
                />
                {editing && (
                  <div
                    aria-hidden="true"
                    data-testid={`widget-iframe-overlay-${widget.plugin_id}-${widget.id}`}
                    className="absolute inset-0 z-10 bg-transparent"
                  />
                )}
              </div>
            )}
          </CardContent>
        </Card>
      );
    }

    return (
      <DeclarativeWidgetCard
        widget={widget}
        mailboxScope={mailboxScope}
        onRequireConsent={(req) => setConsentReq(req)}
      />
    );
  };

  const renderAddDropdownItem = (w: ResolvedHomeWidget) => {
    const wTitle = t(w.title_key, { defaultValue: w.id });
    return (
      <DropdownMenuItem
        key={w.pref_id}
        data-testid={`add-widget-item-${w.pref_id}`}
        onSelect={() => handleRestoreDraftWidget(w.pref_id)}
      >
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
        <span className="truncate">{wTitle}</span>
      </DropdownMenuItem>
    );
  };

  const masonryColumns = Array.from(
    { length: masonryCols },
    () => [] as ResolvedHomeWidget[],
  );
  visibleOverviewWidgets.forEach((widget, idx) => {
    masonryColumns[idx % masonryCols].push(widget);
  });

  const hasOverviewWidgets = overviewWidgets.length > 0;
  const sectionTitle = hasOverviewWidgets
    ? t("workspace.home.dashboard_title")
    : t("workspace.home.plugin_widgets_title");

  return (
    <section
      data-testid="workspace-home-widgets-section"
      aria-label={sectionTitle}
      className="space-y-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          {sectionTitle}
        </h2>

        {!editing ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="customize-home-widgets-btn"
            onClick={enterEditMode}
            className="h-8 gap-1.5 text-xs"
          >
            <SlidersHorizontal className="h-3.5 w-3.5" />
            <span>{t("workspace.home.customize_widgets")}</span>
          </Button>
        ) : (
          <div
            data-testid="home-widgets-edit-bar"
            className="flex flex-wrap items-center gap-2 rounded-lg border border-primary/30 bg-primary/5 px-2.5 py-1.5"
          >
            <Badge
              variant="secondary"
              className="gap-1 px-2 py-0.5 text-[11px] font-normal"
            >
              <GripVertical className="h-3 w-3 text-muted-foreground" />
              <span>
                {t("workspace.home.edit_mode_hint", {
                  defaultValue: "Drag cards to reorder",
                })}
              </span>
            </Badge>

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="add-home-widget-btn"
                  className="h-7 gap-1 px-2.5 text-xs"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>
                    {t("workspace.home.add_widget", {
                      defaultValue: "Add Widget",
                    })}
                  </span>
                  {hiddenWidgets.length > 0 && (
                    <Badge
                      variant="secondary"
                      className="ml-0.5 px-1.5 py-0 text-[10px]"
                    >
                      {hiddenWidgets.length}
                    </Badge>
                  )}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-64">
                {hiddenWidgets.length === 0 ? (
                  <DropdownMenuItem disabled>
                    {t("workspace.home.no_hidden_widgets", {
                      defaultValue: "All widgets are visible",
                    })}
                  </DropdownMenuItem>
                ) : (
                  <>
                    {hiddenKpiWidgets.length > 0 && (
                      <>
                        <DropdownMenuLabel className="text-[11px] text-muted-foreground">
                          {t("workspace.home.kpi_group_label", {
                            defaultValue: "KPI Indicators",
                          })}
                        </DropdownMenuLabel>
                        {hiddenKpiWidgets.map(renderAddDropdownItem)}
                      </>
                    )}
                    {hiddenKpiWidgets.length > 0 &&
                      hiddenOverviewWidgets.length > 0 && (
                        <DropdownMenuSeparator />
                      )}
                    {hiddenOverviewWidgets.length > 0 && (
                      <>
                        <DropdownMenuLabel className="text-[11px] text-muted-foreground">
                          {t("workspace.home.overview_group_label", {
                            defaultValue: "Overview Widgets",
                          })}
                        </DropdownMenuLabel>
                        {hiddenOverviewWidgets.map(renderAddDropdownItem)}
                      </>
                    )}
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>

            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="reset-home-widgets-btn"
              disabled={savePrefsMutation.isPending}
              onClick={handleResetDraftLayout}
              className="h-7 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
            >
              <RotateCcw className="h-3 w-3" />
              <span>{t("workspace.home.reset_layout")}</span>
            </Button>

            <Button
              type="button"
              variant="ghost"
              size="sm"
              data-testid="cancel-home-widgets-btn"
              disabled={savePrefsMutation.isPending}
              onClick={handleCancelEdit}
              className="h-7 gap-1 px-2 text-xs"
            >
              <X className="h-3.5 w-3.5" />
              <span>
                {t("workspace.home.edit_cancel", { defaultValue: "Cancel" })}
              </span>
            </Button>

            <Button
              type="button"
              variant="default"
              size="sm"
              data-testid="save-home-widgets-btn"
              disabled={savePrefsMutation.isPending}
              onClick={handleDoneEdit}
              className="h-7 gap-1 px-2.5 text-xs"
            >
              <Check className="h-3.5 w-3.5" />
              <span>
                {t("workspace.home.edit_done", { defaultValue: "Done" })}
              </span>
            </Button>
          </div>
        )}
      </div>

      {/* KPI Slot Zone */}
      {(visibleKpiWidgets.length > 0 || (editing && kpiWidgets.length > 0)) && (
        <div className="space-y-2">
          {visibleKpiWidgets.length === 0 ? (
            <div
              data-testid="home-kpi-empty-canvas"
              className="rounded-lg border border-dashed border-border bg-muted/20 px-4 py-4 text-center text-xs text-muted-foreground"
            >
              {t("workspace.home.edit_empty_kpi_canvas", {
                defaultValue:
                  "All KPI indicators are hidden. Use Add Widget to restore.",
              })}
            </div>
          ) : (
            <DndContext
              sensors={sensors}
              collisionDetection={closestCenter}
              onDragStart={handleDragStart}
              onDragEnd={(ev) => handleZoneDragEnd("kpi", ev)}
              onDragCancel={() => setActiveDragId(null)}
            >
              <SortableContext
                items={visibleKpiWidgets.map((w) => w.pref_id)}
                strategy={rectSortingStrategy}
              >
                <div
                  data-testid="home-kpi-widgets-grid"
                  className="grid auto-rows-[92px] grid-cols-2 gap-3 lg:grid-cols-4"
                >
                  {visibleKpiWidgets.map((widget) => {
                    const hasConfigSchema =
                      getSchemaProperties(widget.config_schema).length > 0;
                    return (
                      <SortableWidgetWrapper
                        key={widget.pref_id}
                        widget={widget}
                        editing={editing}
                        hasConfigSchema={hasConfigSchema}
                        onConfigure={(id) => setConfiguringId(id)}
                        onHide={handleHideDraftWidget}
                      >
                        {renderWidgetBody(widget)}
                      </SortableWidgetWrapper>
                    );
                  })}
                </div>
              </SortableContext>
              <DragOverlay>
                {activeDragWidget && activeDragWidget.slot === "kpi" ? (
                  <Card className="w-60 border-primary/50 bg-card/95 shadow-xl ring-2 ring-primary/20">
                    <CardHeader className="flex flex-row items-center gap-2 space-y-0 py-3">
                      {activeDragWidget.is_core &&
                      activeDragWidget.core_def?.icon ? (
                        <span className="shrink-0 text-primary">
                          {activeDragWidget.core_def.icon}
                        </span>
                      ) : (
                        <PluginIcon
                          name={activeDragWidget.icon}
                          className="h-4 w-4 shrink-0 text-primary"
                        />
                      )}
                      <CardTitle className="truncate text-sm font-medium">
                        {t(activeDragWidget.title_key, {
                          defaultValue: activeDragWidget.id,
                        })}
                      </CardTitle>
                    </CardHeader>
                  </Card>
                ) : null}
              </DragOverlay>
            </DndContext>
          )}
        </div>
      )}

      {/* Overview Waterfall / Masonry Zone */}
      {editing && visibleWidgets.length === 0 ? (
        <div
          data-testid="home-widgets-empty-canvas"
          className="rounded-lg border border-dashed border-border bg-muted/20 px-4 py-8 text-center text-xs text-muted-foreground"
        >
          {t("workspace.home.edit_empty_canvas", {
            defaultValue:
              "All widgets are hidden. Use Add Widget or Reset Layout to restore.",
          })}
        </div>
      ) : visibleOverviewWidgets.length > 0 ? (
        <DndContext
          sensors={sensors}
          collisionDetection={closestCenter}
          onDragStart={handleDragStart}
          onDragEnd={(ev) => handleZoneDragEnd("overview", ev)}
          onDragCancel={() => setActiveDragId(null)}
        >
          <SortableContext
            items={visibleOverviewWidgets.map((w) => w.pref_id)}
            strategy={rectSortingStrategy}
          >
            <div
              data-testid="home-widgets-grid"
              className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2 lg:grid-cols-3"
            >
              {masonryColumns.map((colWidgets, colIdx) => (
                <div
                  key={colIdx}
                  data-testid={`home-widgets-col-${colIdx}`}
                  className="flex min-w-0 flex-col gap-4"
                >
                  {colWidgets.map((widget) => {
                    const hasConfigSchema =
                      getSchemaProperties(widget.config_schema).length > 0;
                    return (
                      <SortableWidgetWrapper
                        key={widget.pref_id}
                        widget={widget}
                        editing={editing}
                        hasConfigSchema={hasConfigSchema}
                        onConfigure={(id) => setConfiguringId(id)}
                        onHide={handleHideDraftWidget}
                      >
                        {renderWidgetBody(widget)}
                      </SortableWidgetWrapper>
                    );
                  })}
                </div>
              ))}
            </div>
          </SortableContext>

          <DragOverlay>
            {activeDragWidget && activeDragWidget.slot !== "kpi" ? (
              <Card className="w-72 border-primary/50 bg-card/95 shadow-xl ring-2 ring-primary/20">
                <CardHeader className="flex flex-row items-center gap-2 space-y-0 py-3">
                  {activeDragWidget.is_core && activeDragWidget.core_def?.icon ? (
                    <span className="shrink-0 text-primary">
                      {activeDragWidget.core_def.icon}
                    </span>
                  ) : (
                    <PluginIcon
                      name={activeDragWidget.icon}
                      className="h-4 w-4 shrink-0 text-primary"
                    />
                  )}
                  <CardTitle className="truncate text-sm font-medium">
                    {t(activeDragWidget.title_key, {
                      defaultValue: activeDragWidget.id,
                    })}
                  </CardTitle>
                </CardHeader>
              </Card>
            ) : null}
          </DragOverlay>
        </DndContext>
      ) : null}

      <Dialog
        open={Boolean(configuringWidget && configuringWidget.config_schema)}
        onOpenChange={(open) => {
          if (!open) setConfiguringId(null);
        }}
      >
        <DialogContent
          data-testid="widget-config-dialog"
          className="sm:max-w-md"
        >
          <DialogHeader>
            <DialogTitle>
              {configuringWidget
                ? t(configuringWidget.title_key, {
                    defaultValue: configuringWidget.id,
                  })
                : ""}
            </DialogTitle>
          </DialogHeader>
          {configuringWidget && configuringWidget.config_schema ? (
            <WidgetConfigForm
              prefId={configuringWidget.pref_id}
              schema={configuringWidget.config_schema}
              initialConfig={configuringWidget.config}
              disabled={savePrefsMutation.isPending}
              onSave={(nextCfg) =>
                handleSaveDraftConfig(configuringWidget.pref_id, nextCfg)
              }
              onCancel={() => setConfiguringId(null)}
            />
          ) : null}
        </DialogContent>
      </Dialog>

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
