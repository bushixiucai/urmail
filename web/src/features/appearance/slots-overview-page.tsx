import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  CheckCircle2,
  CheckSquare,
  Contact,
  ExternalLink,
  FileText,
  Home,
  LayoutGrid,
  Mail,
  Puzzle,
  RefreshCw,
  Settings,
  Shield,
} from "lucide-react";
import { useConsoleBreadcrumb } from "@/app/console-context";
import { PageHeader } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { getAppearanceSlots } from "./api";
import type {
  AppearanceSlotPluginEntry,
  AppearanceSlotsResponse,
} from "./types";

type SlotAreaId =
  | "workspace"
  | "home"
  | "mail"
  | "calendar"
  | "tasks"
  | "notes"
  | "contacts"
  | "settings"
  | "console";

interface SlotAreaMeta {
  id: SlotAreaId;
  labelKey: string;
  defaultLabel: string;
  icon: React.ComponentType<{ className?: string }>;
}

const SLOT_AREAS: SlotAreaMeta[] = [
  {
    id: "workspace",
    labelKey: "appearance.slots.area_workspace",
    defaultLabel: "Workspace Shell",
    icon: LayoutGrid,
  },
  {
    id: "home",
    labelKey: "appearance.slots.area_home",
    defaultLabel: "Home",
    icon: Home,
  },
  {
    id: "mail",
    labelKey: "appearance.slots.area_mail",
    defaultLabel: "Mail",
    icon: Mail,
  },
  {
    id: "calendar",
    labelKey: "appearance.slots.area_calendar",
    defaultLabel: "Calendar",
    icon: Calendar,
  },
  {
    id: "tasks",
    labelKey: "appearance.slots.area_tasks",
    defaultLabel: "Tasks",
    icon: CheckSquare,
  },
  {
    id: "notes",
    labelKey: "appearance.slots.area_notes",
    defaultLabel: "Notes",
    icon: FileText,
  },
  {
    id: "contacts",
    labelKey: "appearance.slots.area_contacts",
    defaultLabel: "Contacts",
    icon: Contact,
  },
  {
    id: "settings",
    labelKey: "appearance.slots.area_settings",
    defaultLabel: "Settings",
    icon: Settings,
  },
  {
    id: "console",
    labelKey: "appearance.slots.area_console",
    defaultLabel: "Console",
    icon: Shield,
  },
];

function resolveSlotArea(slotName: string): SlotAreaId {
  const lower = slotName.toLowerCase();
  const normalized = lower.startsWith("workspace.")
    ? lower.slice("workspace.".length)
    : lower;
  if (normalized.startsWith("home.")) return "home";
  if (normalized.startsWith("mail.") || normalized.startsWith("webmail.")) {
    return "mail";
  }
  if (normalized.startsWith("calendar.")) return "calendar";
  if (normalized.startsWith("tasks.")) return "tasks";
  if (normalized.startsWith("notes.")) return "notes";
  if (normalized.startsWith("contacts.")) return "contacts";
  if (normalized.startsWith("settings.")) return "settings";
  if (normalized.startsWith("console.")) return "console";
  return "workspace";
}

export function SlotsOverviewPage() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  useConsoleBreadcrumb(
    t("nav.appearance_slots", { defaultValue: "插槽与组件" }),
  );

  const [data, setData] = useState<AppearanceSlotsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const loadSlots = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const res = await getAppearanceSlots();
      setData(res);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadSlots();
  }, [loadSlots]);

  const groupedAreas = useMemo(() => {
    if (!data) return [];
    const allSlots = Array.from(
      new Set([
        ...(data.supported_ui_slots ?? []),
        ...Object.keys(data.slots ?? {}),
      ]),
    );
    const byArea = new Map<
      SlotAreaId,
      Array<{ slot: string; plugins: AppearanceSlotPluginEntry[] }>
    >();
    for (const area of SLOT_AREAS) {
      byArea.set(area.id, []);
    }
    for (const slot of allSlots) {
      const areaId = resolveSlotArea(slot);
      const list = byArea.get(areaId) ?? [];
      list.push({
        slot,
        plugins: data.slots?.[slot] ?? [],
      });
      byArea.set(areaId, list);
    }
    return SLOT_AREAS.map((area) => ({
      ...area,
      items: byArea.get(area.id) ?? [],
    })).filter((area) => area.items.length > 0);
  }, [data]);

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("appearance.slots.title", {
          defaultValue: "插槽与组件总览",
        })}
        description={t("appearance.slots.subtitle", {
          defaultValue:
            "查看当前主题支持的 UI 插槽区域，以及各已启用插件的挂载占用情况。",
        })}
        badge={
          data?.theme_id ? (
            <Badge variant="outline" className="font-mono text-xs">
              {data.theme_id}
            </Badge>
          ) : undefined
        }
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadSlots()}
            disabled={loading}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 mr-1.5 ${loading ? "animate-spin" : ""}`}
            />
            {t("action.refresh", { defaultValue: "刷新" })}
          </Button>
        }
      />

      {loading ? (
        <div className="grid gap-4 md:grid-cols-2">
          <Skeleton className="h-44 w-full rounded-lg" />
          <Skeleton className="h-44 w-full rounded-lg" />
          <Skeleton className="h-44 w-full rounded-lg" />
          <Skeleton className="h-44 w-full rounded-lg" />
        </div>
      ) : loadError ? (
        <div className="rounded-md border border-destructive/30 bg-destructive/10 p-4 text-sm text-destructive flex items-center justify-between gap-2">
          <span>{loadError}</span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadSlots()}
          >
            {t("action.retry", { defaultValue: "重试" })}
          </Button>
        </div>
      ) : groupedAreas.length === 0 ? (
        <EmptyState
          icon={<LayoutGrid className="h-6 w-6" />}
          title={t("appearance.slots.empty_title", {
            defaultValue: "暂无可用 UI 插槽",
          })}
          description={t("appearance.slots.empty_desc", {
            defaultValue: "当前激活的主题未声明任何可挂载的 UI 插槽。",
          })}
        />
      ) : (
        <div className="space-y-6" data-testid="slots-overview-grid">
          {groupedAreas.map((area) => {
            const AreaIcon = area.icon;
            const occupiedCount = area.items.filter(
              (item) => item.plugins.length > 0,
            ).length;
            return (
              <section
                key={area.id}
                data-testid={`slot-area-${area.id}`}
                className="rounded-lg border bg-card overflow-hidden"
              >
                <div className="flex items-center justify-between gap-2 border-b bg-muted/30 px-4 py-3">
                  <div className="flex items-center gap-2">
                    <AreaIcon className="h-4 w-4 text-primary" />
                    <h2 className="text-sm font-semibold">
                      {t(area.labelKey, { defaultValue: area.defaultLabel })}
                    </h2>
                  </div>
                  <Badge variant="secondary" className="text-[11px]">
                    {t("appearance.slots.area_count", {
                      defaultValue: "{{occupied}} / {{total}} 已挂载",
                      occupied: occupiedCount,
                      total: area.items.length,
                    })}
                  </Badge>
                </div>

                <div className="divide-y">
                  {area.items.map(({ slot, plugins }) => (
                    <div
                      key={slot}
                      data-testid={`slot-row-${slot}`}
                      className="p-4 flex flex-col gap-2.5 sm:flex-row sm:items-start sm:justify-between"
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="font-mono text-xs font-medium text-foreground">
                          {slot}
                        </div>
                        <div className="text-[11px] text-muted-foreground">
                          {plugins.length > 0
                            ? t("appearance.slots.plugins_count", {
                                defaultValue: "{{count}} 个插件挂载",
                                count: plugins.length,
                              })
                            : t("appearance.slots.unoccupied", {
                                defaultValue: "暂无插件挂载此插槽",
                              })}
                        </div>
                      </div>

                      {plugins.length > 0 && (
                        <div className="flex flex-wrap gap-2 sm:justify-end">
                          {plugins.map((entry, idx) => (
                            <Link
                              key={`${entry.plugin_id}-${entry.slot_id || idx}`}
                              to={`/console/plugins/${encodeURIComponent(entry.plugin_id)}`}
                              className="inline-flex items-center gap-2 rounded-md border bg-background px-2.5 py-1.5 text-xs hover:border-primary/60 hover:bg-muted/40 transition-colors"
                            >
                              <Puzzle className="h-3.5 w-3.5 text-primary shrink-0" />
                              <span className="font-medium">
                                {entry.plugin_name || entry.plugin_id}
                              </span>
                              {entry.version && (
                                <span className="font-mono text-[11px] text-muted-foreground">
                                  v{entry.version}
                                </span>
                              )}
                              <Badge
                                variant="success"
                                className="text-[10px] px-1.5 py-0 gap-1"
                              >
                                <CheckCircle2 className="h-2.5 w-2.5" />
                                {t("appearance.slots.status_enabled", {
                                  defaultValue: "已启用",
                                })}
                              </Badge>
                              <ExternalLink className="h-3 w-3 text-muted-foreground" />
                            </Link>
                          ))}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </section>
            );
          })}
        </div>
      )}
    </div>
  );
}
