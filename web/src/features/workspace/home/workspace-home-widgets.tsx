import { useDeclarativeWidgets } from "@/features/declarative-apps/use-declarative-widgets";
import { useProviderWidgets } from "./provider-widgets";
import {
  useEffect,
  useImperativeHandle,
  useMemo,
  useState,
  type ReactNode,
  type Ref,
} from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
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
  Check,
  EyeOff,
  GripVertical,
  Plus,
  RotateCcw,
  Settings2,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardHeader, CardTitle } from "@/components/ui/card";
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
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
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

export interface CoreHomeWidgetDefinition {
  id: string;
  titleKey: string;
  titleFallback?: string;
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

export interface ResolvedHomeWidget {
  id: string;
  title_key: string;
  config_schema?: Record<string, unknown>;
  core_def: CoreHomeWidgetDefinition;
  pref_id: string;
  slot: "kpi" | "overview";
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
  return Object.entries(props as Record<string, unknown>).filter(([, val]) =>
    Boolean(val && typeof val === "object"),
  ) as Array<[string, SchemaPropertyDef]>;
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

interface DeclaredWidgetMeta extends Omit<
  ResolvedHomeWidget,
  "enabled" | "order" | "size" | "config"
> {
  default_size: HomeWidgetSize;
  default_enabled_val: boolean;
  default_config: Record<string, unknown>;
}

function SortableWidgetWrapper({
  widget,
  editing,
  hasConfigSchema,
  onConfigure,
  onToggleSize,
  onHide,
  children,
}: {
  widget: ResolvedHomeWidget;
  editing: boolean;
  hasConfigSchema: boolean;
  onConfigure: (prefId: string) => void;
  onToggleSize?: (prefId: string) => void;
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
        widget.slot === "kpi" &&
          "bg-[var(--um-surface)] before:pointer-events-none before:absolute before:inset-y-[18%] before:left-0 before:w-px before:bg-[var(--um-border)] first:before:hidden max-md:[&:nth-child(odd)]:before:hidden max-md:[&:nth-child(n+3)]:border-t max-md:[&:nth-child(n+3)]:border-[var(--um-border)] md:[&:nth-child(4n+1)]:before:hidden md:[&:nth-child(n+5)]:border-t md:[&:nth-child(n+5)]:border-[var(--um-border)]",
        // Editing reserves a dedicated strip above the card body so the
        // toolbar never overlaps the title row / "view all" link.
        editing &&
          (widget.slot === "kpi"
            ? "pt-10 ring-1 ring-inset ring-[var(--um-border-strong)]"
            : "rounded-xl pt-10 ring-1 ring-[var(--um-border-strong)]"),
        isDragging && "z-30 opacity-40",
      )}
    >
      {editing && (
        <div
          data-testid={`widget-edit-toolbar-${widget.pref_id}`}
          className="absolute right-2 top-1.5 z-20 flex items-center gap-0.5 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] p-0.5 shadow-sm"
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
          {widget.slot !== "kpi" && onToggleSize && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-6 px-1.5 text-[10px] font-medium tabular-nums text-muted-foreground hover:text-foreground"
              aria-label={widget.size === "2x1" ? "1x1" : "2x1"}
              data-testid={`widget-size-toggle-${widget.pref_id}`}
              onClick={() => onToggleSize(widget.pref_id)}
            >
              {widget.size}
            </Button>
          )}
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

export interface WorkspaceHomeWidgetsHandle {
  startEditing: () => void;
  finishEditing: () => void;
}

export interface WorkspaceHomeWidgetsProps {
  coreWidgets?: CoreHomeWidgetDefinition[];
  mailboxScope: string;
  /**
   * When true the page header owns the "edit home" toggle (driven through
   * `ref`); the section renders neither its own trigger nor its own Done
   * button. Drag handles and size toggles are only mounted while editing.
   */
  externalEditTrigger?: boolean;
  onEditingChange?: (editing: boolean) => void;
  ref?: Ref<WorkspaceHomeWidgetsHandle>;
}

export function WorkspaceHomeWidgets({
  coreWidgets = [],
  mailboxScope,
  externalEditTrigger = false,
  onEditingChange,
  ref,
}: WorkspaceHomeWidgetsProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [draftWidgets, setDraftWidgets] = useState<ResolvedHomeWidget[]>([]);
  const [draftReset, setDraftReset] = useState(false);
  const [configuringId, setConfiguringId] = useState<string | null>(null);
  const [activeDragId, setActiveDragId] = useState<string | null>(null);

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

  const providerWidgets = useProviderWidgets(mailboxScope);
  const declarativeWidgets = useDeclarativeWidgets(mailboxScope);
  const declaredWidgets = useMemo(() => {
    const list: DeclaredWidgetMeta[] = [];

    for (const core of [
      ...coreWidgets,
      ...providerWidgets,
      ...declarativeWidgets,
    ]) {
      list.push({
        core_def: core,
        id: core.id,
        title_key: core.titleKey,
        config_schema: core.configSchema,
        pref_id: core.id,
        slot: core.slot === "kpi" ? "kpi" : "overview",
        default_size: core.defaultSize,
        default_enabled_val: core.defaultEnabled !== false,
        default_config: core.defaultConfig ?? {},
      });
    }

    return list;
  }, [coreWidgets, providerWidgets, declarativeWidgets]);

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
        const pref = prefById.get(w.pref_id);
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
      const prev =
        queryClient.getQueryData<AppearancePrefsResponse>(prefsQueryKey);
      queryClient.setQueryData<AppearancePrefsResponse>(
        prefsQueryKey,
        (old) => ({
          ...old,
          preferences: {
            ...old?.preferences,
            home_widgets: nextPrefs,
          },
        }),
      );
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

  const updateEditing = (next: boolean) => {
    setEditing(next);
    onEditingChange?.(next);
  };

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
    updateEditing(true);
  };

  const handleCancelEdit = () => {
    updateEditing(false);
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
    updateEditing(false);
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

  const handleToggleDraftSize = (prefId: string) => {
    setDraftReset(false);
    setDraftWidgets((prev) =>
      prev.map((w) =>
        w.pref_id === prefId
          ? { ...w, size: w.size === "2x1" ? "1x1" : "2x1" }
          : w,
      ),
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

  const handleZoneDragEnd = (zone: "kpi" | "overview", event: DragEndEvent) => {
    setActiveDragId(null);
    const { active, over } = event;
    if (!over || active.id === over.id) return;

    const zoneVisible =
      zone === "kpi" ? visibleKpiWidgets : visibleOverviewWidgets;
    const oldIndex = zoneVisible.findIndex((w) => w.pref_id === active.id);
    const newIndex = zoneVisible.findIndex((w) => w.pref_id === over.id);
    if (oldIndex === -1 || newIndex === -1) return;

    const moved = arrayMove(zoneVisible, oldIndex, newIndex);
    const reorderedZone =
      zone === "overview"
        ? moved.map((w) =>
            w.pref_id === active.id
              ? { ...w, size: zoneVisible[newIndex].size }
              : w,
          )
        : moved;
    const otherZoneVisible =
      zone === "kpi" ? visibleOverviewWidgets : visibleKpiWidgets;
    setDraftReset(false);
    setDraftWidgets(
      zone === "kpi"
        ? [...reorderedZone, ...otherZoneVisible, ...hiddenWidgets]
        : [...otherZoneVisible, ...reorderedZone, ...hiddenWidgets],
    );
  };

  const renderWidgetBody = (widget: ResolvedHomeWidget) => (
    <div
      data-testid={`home-widget-${widget.pref_id}`}
      className={cn("min-w-0", widget.slot === "kpi" && "h-full")}
    >
      {widget.core_def.render({
        size: widget.size,
        config: widget.config,
      })}
    </div>
  );

  const renderAddDropdownItem = (w: ResolvedHomeWidget) => {
    const wTitle = t(w.title_key, {
      defaultValue: w.core_def.titleFallback || w.id,
    });
    return (
      <DropdownMenuItem
        key={w.pref_id}
        data-testid={`add-widget-item-${w.pref_id}`}
        onSelect={() => handleRestoreDraftWidget(w.pref_id)}
      >
        {w.core_def.icon ? (
          <span className="shrink-0 text-muted-foreground">
            {w.core_def.icon}
          </span>
        ) : null}
        <span className="truncate">{wTitle}</span>
      </DropdownMenuItem>
    );
  };

  const primaryOverviewWidgets = visibleOverviewWidgets.filter(
    (w) => w.size === "2x1",
  );
  const secondaryOverviewWidgets = visibleOverviewWidgets.filter(
    (w) => w.size !== "2x1",
  );

  const sectionTitle = t("workspace.home.dashboard_title");

  useImperativeHandle(ref, () => ({
    startEditing: enterEditMode,
    finishEditing: handleDoneEdit,
  }));

  if (declaredWidgets.length === 0) {
    return null;
  }

  return (
    <section
      data-testid="workspace-home-widgets-section"
      aria-label={sectionTitle}
      className="flex flex-col gap-[26px]"
    >
      {(!externalEditTrigger || editing) && (
        <div
          className={cn(
            "flex flex-wrap items-center gap-2",
            externalEditTrigger ? "justify-start" : "justify-end",
          )}
        >
          {!editing ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="customize-home-widgets-btn"
              onClick={enterEditMode}
              className="h-8 gap-1.5 border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs"
            >
              <SlidersHorizontal className="h-3.5 w-3.5" />
              <span>{t("workspace.home.edit_layout")}</span>
            </Button>
          ) : (
            <div
              data-testid="home-widgets-edit-bar"
              className="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] px-2.5 py-1.5 shadow-[var(--um-shadow-card)]"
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

              {!externalEditTrigger && (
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
              )}
            </div>
          )}
        </div>
      )}

      {/* KPI Slot Zone */}
      {(visibleKpiWidgets.length > 0 || (editing && kpiWidgets.length > 0)) && (
        <div className="space-y-2">
          {visibleKpiWidgets.length === 0 ? (
            <div
              data-testid="home-kpi-empty-canvas"
              className="rounded-lg border border-dashed border-[var(--um-border-strong)] bg-[var(--um-surface-subtle)] px-4 py-4 text-center text-xs text-[var(--um-ink-muted)]"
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
                  className="grid grid-cols-2 overflow-hidden rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] md:grid-cols-4"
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
                  <Card className="w-60 border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-xl">
                    <CardHeader className="flex flex-row items-center gap-2 space-y-0 py-3">
                      {activeDragWidget.core_def.icon ? (
                        <span className="shrink-0 text-[var(--um-ink-secondary)]">
                          {activeDragWidget.core_def.icon}
                        </span>
                      ) : null}
                      <CardTitle className="truncate text-sm font-medium">
                        {t(activeDragWidget.title_key, {
                          defaultValue:
                            activeDragWidget.core_def.titleFallback ||
                            activeDragWidget.id,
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

      {/* Overview Asymmetric 7:5 2-Column Zone */}
      {editing && visibleWidgets.length === 0 ? (
        <div
          data-testid="home-widgets-empty-canvas"
          className="rounded-lg border border-dashed border-[var(--um-border-strong)] bg-[var(--um-surface-subtle)] px-4 py-8 text-center text-xs text-[var(--um-ink-muted)]"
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
              className="grid grid-cols-1 items-start gap-[22px] md:grid-cols-12"
            >
              {primaryOverviewWidgets.length > 0 && (
                <div
                  data-testid="home-widgets-col-0"
                  className={cn(
                    "min-w-0 space-y-[22px]",
                    secondaryOverviewWidgets.length > 0
                      ? "md:col-span-7"
                      : "md:col-span-12",
                  )}
                >
                  {primaryOverviewWidgets.map((widget) => {
                    const hasConfigSchema =
                      getSchemaProperties(widget.config_schema).length > 0;
                    return (
                      <SortableWidgetWrapper
                        key={widget.pref_id}
                        widget={widget}
                        editing={editing}
                        hasConfigSchema={hasConfigSchema}
                        onConfigure={(id) => setConfiguringId(id)}
                        onToggleSize={handleToggleDraftSize}
                        onHide={handleHideDraftWidget}
                      >
                        {renderWidgetBody(widget)}
                      </SortableWidgetWrapper>
                    );
                  })}
                </div>
              )}
              {secondaryOverviewWidgets.length > 0 && (
                <div
                  data-testid={
                    primaryOverviewWidgets.length > 0
                      ? "home-widgets-col-1"
                      : "home-widgets-col-0"
                  }
                  className={cn(
                    "min-w-0 space-y-[22px]",
                    primaryOverviewWidgets.length > 0
                      ? "md:col-span-5"
                      : "md:col-span-12",
                  )}
                >
                  {secondaryOverviewWidgets.map((widget) => {
                    const hasConfigSchema =
                      getSchemaProperties(widget.config_schema).length > 0;
                    return (
                      <SortableWidgetWrapper
                        key={widget.pref_id}
                        widget={widget}
                        editing={editing}
                        hasConfigSchema={hasConfigSchema}
                        onConfigure={(id) => setConfiguringId(id)}
                        onToggleSize={handleToggleDraftSize}
                        onHide={handleHideDraftWidget}
                      >
                        {renderWidgetBody(widget)}
                      </SortableWidgetWrapper>
                    );
                  })}
                </div>
              )}
            </div>
          </SortableContext>

          <DragOverlay>
            {activeDragWidget && activeDragWidget.slot !== "kpi" ? (
              <Card className="w-72 border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-xl">
                <CardHeader className="flex flex-row items-center gap-2 space-y-0 py-3">
                  {activeDragWidget.core_def.icon ? (
                    <span className="shrink-0 text-[var(--um-ink-secondary)]">
                      {activeDragWidget.core_def.icon}
                    </span>
                  ) : null}
                  <CardTitle className="truncate text-sm font-medium">
                    {t(activeDragWidget.title_key, {
                      defaultValue:
                        activeDragWidget.core_def.titleFallback ||
                        activeDragWidget.id,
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
                    defaultValue:
                      configuringWidget.core_def.titleFallback ||
                      configuringWidget.id,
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
    </section>
  );
}
