import {
  type WorkspaceUIAction,
  useWorkspaceUIActionList,
  invokeWorkspaceUIAction,
  WorkspaceActionPanel,
  WorkspaceUIActions,
} from "../ui-actions";
import { toast } from "@/components/ui/toast";
import { canOpenBuiltin, useBuiltinAccess } from "../builtin-access";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { useNavigate } from "react-router-dom";
import {
  searchWorkspace,
  type WorkspaceSearchGroup,
} from "../workspace-search";
import { useWorkspaceTheme } from "../workspace-theme-context";
import { useTranslation } from "react-i18next";
import {
  ArrowRight,
  Bell,
  Blocks,
  BookUser,
  Building2,
  Calendar,
  CalendarPlus,
  CheckSquare,
  FilePlus2,
  FileText,
  Home,
  Mail,
  PenSquare,
  Plus,
  Search,
  Settings,
  ShieldAlert,
} from "lucide-react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogOverlay,
  DialogPortal,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  getLocalizedAppName,
  isSettingsOnlyWorkspaceApp,
  type NormalizedWorkspaceAppItem,
} from "@/features/workspace/apps/workspace-apps-model";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { cn } from "@/lib/utils";

export interface WorkspaceCommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  apps?: NormalizedWorkspaceAppItem[];
  isAdmin?: boolean;
}

type CommandGroupId =
  "modules" | "actions" | "apps" | "admin" | `search:${string}`;

interface CommandItem {
  id: string;
  label: string;
  to?: string;
  group: CommandGroupId;
  groupLabel: string;
  icon?: ComponentType<{ className?: string }>;
  iconName?: string;
  iconUrl?: string;
  keywords?: string;
  action?: WorkspaceUIAction;
  /** Workspace search hit; feeds the `search.result.actions` slot context. */
  result?: { type: string; id: string };
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!target || typeof target !== "object") return false;
  const el = target as HTMLElement;
  const tag = el.tagName?.toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
    return true;
  }
  if (el.isContentEditable) return true;
  const attr = el.getAttribute?.("contenteditable");
  return attr === "" || attr === "true" || attr === "plaintext-only";
}

export function WorkspaceCommandPalette({
  open,
  onOpenChange,
  apps = [],
  isAdmin = false,
}: WorkspaceCommandPaletteProps) {
  const { t } = useTranslation();
  const builtinAccess = useBuiltinAccess();
  const navigate = useNavigate();
  const safeMode = Boolean(useWorkspaceTheme()?.safeMode?.active);
  const actions = useWorkspaceUIActionList("command.actions");
  const [panelKey, setPanelKey] = useState<string>();
  const panel = actions.find((a) => a.plugin_id + "/" + a.id === panelKey);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const listboxRef = useRef<HTMLDivElement | null>(null);
  const shouldScrollActiveRef = useRef(false);

  const [search, setSearch] = useState<{
    term: string;
    groups: WorkspaceSearchGroup[];
    pending: boolean;
    failed: boolean;
  }>({ term: "", groups: [], pending: false, failed: false });
  useEffect(() => {
    const term = query.trim();
    if (!open || !term) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setSearch({ term, groups: [], pending: true, failed: false });
      void searchWorkspace(
        term,
        controller.signal,
        (group) => {
          if (!controller.signal.aborted)
            setSearch((current) => ({
              ...current,
              groups: [...current.groups, group],
            }));
        },
        safeMode,
      )
        .then(() => {
          if (!controller.signal.aborted)
            setSearch((current) => ({ ...current, pending: false }));
        })
        .catch(() => {
          if (!controller.signal.aborted)
            setSearch((current) => ({
              ...current,
              pending: false,
              failed: true,
            }));
        });
    }, 180);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [query, open, safeMode]);
  const currentSearch =
    search.term === query.trim() && open ? search : undefined;

  useEffect(() => {
    if (!open) {
      setQuery("");
      setActiveIndex(0);
    }
  }, [open]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        if (open) {
          onOpenChange(false);
        }
        return;
      }
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        const isPaletteInput =
          open &&
          searchInputRef.current !== null &&
          event.target === searchInputRef.current;
        if (!isPaletteInput && isEditableElement(event.target)) {
          return;
        }
        event.preventDefault();
        onOpenChange(!open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onOpenChange]);

  const items = useMemo<CommandItem[]>(() => {
    const modulesGroupLabel = t("workspace.command.group_modules", {
      defaultValue: "Modules",
    });
    const actionsGroupLabel = t("workspace.command.group_actions", {
      defaultValue: "Quick actions",
    });
    const appsGroupLabel = t("workspace.home.plugin_apps_label", {
      defaultValue: "Connected plugins",
    });
    const adminGroupLabel = t("workspace.nav.console", {
      defaultValue: "Admin Console",
    });

    const list: CommandItem[] = [
      {
        id: "mod-home",
        label: t("workspace.nav.home", { defaultValue: "Home" }),
        to: "/workspace",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Home,
        keywords: "home workspace dashboard overview",
      },
      {
        id: "mod-mail",
        label: t("workspace.nav.mail", { defaultValue: "Mail" }),
        to: "/workspace/mail",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Mail,
        keywords: "mail inbox email webmail",
      },
      {
        id: "mod-calendar",
        label: t("workspace.nav.calendar", { defaultValue: "Calendar" }),
        to: "/workspace/calendar",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Calendar,
        keywords: "calendar events schedule",
      },
      {
        id: "mod-contacts",
        label: t("workspace.nav.contacts", { defaultValue: "Contacts" }),
        to: "/workspace/contacts",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: BookUser,
        keywords: "contacts directory people colleagues",
      },
      {
        id: "mod-tasks",
        label: t("workspace.nav.tasks", { defaultValue: "Tasks" }),
        to: "/workspace/tasks",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: CheckSquare,
        keywords: "tasks todo",
      },
      {
        id: "mod-notes",
        label: t("workspace.nav.notes", { defaultValue: "Notes" }),
        to: "/workspace/notes",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: FileText,
        keywords: "notes docs",
      },
      {
        id: "mod-apps",
        label: t("workspace.nav.apps", { defaultValue: "Apps" }),
        to: "/workspace/apps",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Blocks,
        keywords: "apps plugins integrations",
      },
      {
        id: "mod-mcp-confirmations",
        label: t("workspace.mcp_confirmations.title", {
          defaultValue: "Pending MCP tool calls",
        }),
        to: "/workspace/mcp-confirmations",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: ShieldAlert,
        keywords: "mcp confirmations approve destructive ai tool",
      },
      {
        id: "mod-notifications",
        label: t("workspace.notifications.title", {
          defaultValue: "Notifications",
        }),
        to: "/workspace/notifications",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Bell,
        keywords: "notifications alerts inbox updates",
      },
      {
        id: "mod-settings",
        label: t("workspace.nav.settings", { defaultValue: "Settings" }),
        to: "/workspace/settings",
        group: "modules",
        groupLabel: modulesGroupLabel,
        icon: Settings,
        keywords: "settings preferences account",
      },
      {
        id: "act-compose",
        label: t("workspace.home.quick_compose", { defaultValue: "Compose" }),
        to: "/workspace/mail/compose",
        group: "actions",
        groupLabel: actionsGroupLabel,
        icon: PenSquare,
        keywords: "compose write send email",
      },
      {
        id: "act-new-task",
        label: t("workspace.home.quick_new_task", { defaultValue: "New task" }),
        to: "/workspace/tasks?new=1",
        group: "actions",
        groupLabel: actionsGroupLabel,
        icon: Plus,
        keywords: "create add task",
      },
      {
        id: "act-new-note",
        label: t("workspace.home.quick_new_note", { defaultValue: "New note" }),
        to: "/workspace/notes?new=1",
        group: "actions",
        groupLabel: actionsGroupLabel,
        icon: FilePlus2,
        keywords: "create add note",
      },
      {
        id: "act-new-event",
        label: t("workspace.home.quick_new_event", {
          defaultValue: "New event",
        }),
        to: "/workspace/calendar?new=1",
        group: "actions",
        groupLabel: actionsGroupLabel,
        icon: CalendarPlus,
        keywords: "create add calendar event meeting",
      },
    ];

    for (const app of apps) {
      if (!app.connected) continue;
      const appName = getLocalizedAppName(app, t);
      const settingsOnly = isSettingsOnlyWorkspaceApp(app);
      list.push({
        id: `app-${app.plugin_id}`,
        label: appName,
        to: settingsOnly
          ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`
          : `/workspace/apps/${encodeURIComponent(app.plugin_id)}`,
        group: "apps",
        groupLabel: appsGroupLabel,
        iconName: app.icon,
        iconUrl: app.icon_url,
        icon: app.icon || app.icon_url ? undefined : Blocks,
        keywords: [app.plugin_id, app.name, app.publisher, app.description]
          .filter(Boolean)
          .join(" "),
      });
    }

    if (isAdmin) {
      list.push({
        id: "admin-console",
        label: t("workspace.nav.console", { defaultValue: "Admin Console" }),
        to: "/console",
        group: "admin",
        groupLabel: adminGroupLabel,
        icon: Building2,
        keywords: "admin console management",
      });
    }

    list.push(
      ...actions.map((action) => ({
        id: "action:" + action.plugin_id + "/" + action.id,
        group: "actions" as const,
        groupLabel: actionsGroupLabel,
        label: action.label,
        action,
      })),
    );
    return list.filter((item) => canOpenBuiltin(builtinAccess, item.to));
  }, [apps, isAdmin, t, builtinAccess, actions]);

  const filteredItems = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    const matches = items.filter(
      (item) =>
        item.label.toLowerCase().includes(q) ||
        (item.to && item.to.toLowerCase().includes(q)) ||
        item.groupLabel.toLowerCase().includes(q) ||
        (item.keywords && item.keywords.toLowerCase().includes(q)),
    );
    for (const group of currentSearch?.groups ?? []) {
      const pluginID = group.source.startsWith("plugin:")
        ? group.source.slice(7).split("/")[0]
        : null;
      const app = pluginID
        ? apps.find((candidate) => candidate.plugin_id === pluginID)
        : undefined;
      const groupLabel = pluginID
        ? getLocalizedAppName(app ?? { plugin_id: pluginID }, t)
        : t(`workspace.nav.${group.source}`, { defaultValue: group.source });
      for (const item of group.items) {
        if (
          !item.link.startsWith("/workspace/") ||
          !canOpenBuiltin(builtinAccess, item.link)
        )
          continue;
        matches.push({
          id: `result-${group.source}-${item.type}-${item.id}`,
          group: `search:${group.source}`,
          groupLabel,
          label: item.title,
          to: item.link,
          icon: Search,
          result: { type: item.type, id: String(item.id) },
        });
      }
    }
    return matches;
  }, [items, query, currentSearch, apps, builtinAccess, t]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  const safeActiveIndex =
    filteredItems.length === 0
      ? -1
      : Math.min(activeIndex, filteredItems.length - 1);

  useEffect(() => {
    if (!open || safeActiveIndex < 0 || !shouldScrollActiveRef.current) {
      return;
    }
    shouldScrollActiveRef.current = false;
    listboxRef.current
      ?.querySelector<HTMLElement>('[data-active="true"]')
      ?.scrollIntoView?.({ block: "nearest" });
  }, [open, safeActiveIndex]);

  const activeResult =
    safeActiveIndex >= 0 ? filteredItems[safeActiveIndex]?.result : undefined;

  const groupedSections = useMemo(() => {
    const order: CommandGroupId[] = Array.from(
      new Set(filteredItems.map((item) => item.group)),
    );
    const sections: Array<{
      group: CommandGroupId;
      groupLabel: string;
      items: Array<{ item: CommandItem; flatIndex: number }>;
    }> = [];
    const indexById = new Map<string, number>();
    filteredItems.forEach((item, idx) => indexById.set(item.id, idx));

    for (const group of order) {
      const groupItems = filteredItems.filter((item) => item.group === group);
      if (groupItems.length === 0) continue;
      sections.push({
        group,
        groupLabel: groupItems[0].groupLabel,
        items: groupItems.map((item) => ({
          item,
          flatIndex: indexById.get(item.id) ?? 0,
        })),
      });
    }
    return sections;
  }, [filteredItems]);

  const executeItem = useCallback(
    (item: CommandItem) => {
      if (item.action) {
        onOpenChange(false);
        if (item.action.page)
          setPanelKey(item.action.plugin_id + "/" + item.action.id);
        else
          void invokeWorkspaceUIAction(item.action, {}).catch(() =>
            toast.error(t("error.PLUGIN_REQUEST_FAILED")),
          );
        return;
      }
      if (item.to) {
        onOpenChange(false);
        navigate(item.to);
      }
    },
    [navigate, onOpenChange, t],
  );

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      if (filteredItems.length === 0) return;
      shouldScrollActiveRef.current = true;
      setActiveIndex((prev) => (prev + 1) % filteredItems.length);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      if (filteredItems.length === 0) return;
      shouldScrollActiveRef.current = true;
      setActiveIndex(
        (prev) => (prev - 1 + filteredItems.length) % filteredItems.length,
      );
      return;
    }
    if (event.key === "Enter") {
      const selected =
        safeActiveIndex >= 0 ? filteredItems[safeActiveIndex] : undefined;
      if (selected) {
        event.preventDefault();
        executeItem(selected);
      }
    }
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogPortal>
          <DialogOverlay className="bg-black/40" />
          <DialogPrimitive.Content
            data-testid="workspace-command-palette"
            className="fixed left-1/2 top-[14vh] z-50 w-[calc(100vw-1.5rem)] max-w-xl -translate-x-1/2 overflow-hidden rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] shadow-[var(--elev-dock)] duration-150 data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 focus:outline-none"
            onKeyDown={handleKeyDown}
          >
            <DialogHeader className="sr-only">
              <DialogTitle>
                {t("workspace.command.title", {
                  defaultValue: "Workspace Command Palette",
                })}
              </DialogTitle>
              <DialogDescription>
                {t("workspace.command.desc", {
                  defaultValue:
                    "Jump to workspace modules, quick actions, or connected apps.",
                })}
              </DialogDescription>
            </DialogHeader>

            <div className="flex items-center gap-3 border-b border-[var(--um-border)] px-4 py-3">
              <Search className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]" />
              <Input
                ref={searchInputRef}
                data-testid="workspace-command-input"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t("workspace.command.placeholder", {
                  defaultValue: "Search workspace",
                })}
                className="h-8 flex-1 border-0 bg-transparent px-0 text-base text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-0"
                autoFocus
              />
              <DialogClose
                className="hidden shrink-0 rounded-md border border-[var(--um-border)] px-1.5 py-0.5 text-[11px] text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] sm:inline-flex"
                aria-label={t("action.close")}
              >
                ESC
              </DialogClose>
            </div>

            <div
              ref={listboxRef}
              role="listbox"
              aria-label={t("workspace.command.results", {
                defaultValue: "Command results",
              })}
              className="max-h-[min(24rem,60vh)] space-y-2 overflow-y-auto p-2"
            >
              {groupedSections.length > 0 ? (
                groupedSections.map((section) => (
                  <div key={section.group} className="space-y-0.5">
                    <div className="px-2.5 pb-1 pt-1.5 text-[11px] font-medium tracking-[0.02em] text-[var(--um-ink-muted)]">
                      {section.groupLabel}
                    </div>
                    {section.items.map(({ item, flatIndex }) => {
                      const Icon = item.icon;
                      const isActive = flatIndex === safeActiveIndex;
                      return (
                        <button
                          key={item.id}
                          type="button"
                          role="option"
                          aria-selected={isActive}
                          data-testid={`workspace-command-item-${item.id}`}
                          data-active={isActive ? "true" : undefined}
                          onMouseEnter={() => {
                            shouldScrollActiveRef.current = false;
                            setActiveIndex(flatIndex);
                          }}
                          onClick={() => executeItem(item)}
                          className={cn(
                            "flex min-h-9 w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[13px] text-[var(--um-ink-secondary)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]",
                            isActive &&
                              "bg-[var(--um-nav-active)] font-medium text-[var(--um-ink)] hover:bg-[var(--um-nav-active)]",
                          )}
                        >
                          <span className="flex min-w-0 items-center gap-2.5">
                            {Icon ? (
                              <Icon className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]" />
                            ) : (
                              <PluginIcon
                                name={item.iconName}
                                iconUrl={item.iconUrl}
                                className="h-4 w-4 shrink-0 text-[var(--um-ink-muted)]"
                              />
                            )}
                            <span className="truncate">{item.label}</span>
                          </span>
                          <span className="flex shrink-0 items-center gap-2">
                            {isActive ? (
                              <span className="text-[11px] text-[var(--um-ink-muted)]">
                                ↵
                              </span>
                            ) : (
                              <ArrowRight className="h-3.5 w-3.5 shrink-0 text-[var(--um-ink-muted)] opacity-60" />
                            )}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ))
              ) : (
                <div
                  data-testid="workspace-command-empty"
                  className="py-8 text-center text-sm text-[var(--um-ink-muted)]"
                >
                  {t("workspace.command.empty", {
                    defaultValue: "No matching commands",
                  })}
                </div>
              )}
              {currentSearch?.pending && (
                <div
                  role="status"
                  className="px-2.5 text-xs text-[var(--um-ink-muted)]"
                >
                  {t("workspace.search.pending")}
                </div>
              )}
              {(currentSearch?.failed ||
                currentSearch?.groups.some(
                  (group) => group.status !== "ok",
                )) && (
                <div
                  role="status"
                  className="px-2.5 text-xs text-[var(--um-ink-muted)]"
                >
                  {t("workspace.search.partial")}
                </div>
              )}
            </div>

            {activeResult && (
              <div
                data-testid="workspace-command-result-actions"
                className="flex flex-wrap items-center gap-1.5 border-t border-[var(--um-border)] px-3 py-2 empty:hidden"
                onKeyDown={(event) => {
                  // Keep Enter/arrows on a plugin button from driving the list.
                  if (
                    event.key === "Enter" ||
                    event.key === "ArrowUp" ||
                    event.key === "ArrowDown"
                  )
                    event.stopPropagation();
                }}
              >
                <WorkspaceUIActions
                  point="search.result.actions"
                  context={{
                    result_type: activeResult.type,
                    result_id: activeResult.id,
                  }}
                  buttonClassName="h-7 rounded-lg px-2.5 text-xs"
                />
              </div>
            )}

            <div
              aria-hidden="true"
              className="hidden items-center gap-4 border-t border-[var(--um-border)] px-4 py-2 text-[11px] text-[var(--um-ink-muted)] sm:flex"
            >
              <span>↑↓</span>
              <span>↵</span>
              <span>esc</span>
            </div>
          </DialogPrimitive.Content>
        </DialogPortal>
      </Dialog>
      {panel && (
        <Dialog
          open
          onOpenChange={(v) => {
            if (!v) setPanelKey(undefined);
          }}
        >
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{panel.label}</DialogTitle>
            </DialogHeader>
            <WorkspaceActionPanel action={panel} context={{}} />
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
