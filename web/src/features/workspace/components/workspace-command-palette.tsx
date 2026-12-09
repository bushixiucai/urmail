import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { useNavigate } from "react-router-dom";
import { Region } from "@urmail/ui";
import { useTranslation } from "react-i18next";
import {
  ArrowRight,
  Blocks,
  BookUser,
  Building2,
  Calendar,
  CalendarPlus,
  CheckSquare,
  FilePlus2,
  FileText,
  Home,
  Loader2,
  Mail,
  PenSquare,
  Plus,
  Search,
  Settings,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  PluginConsentDialog,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";
import {
  getLocalizedAppName,
  isSettingsOnlyWorkspaceApp,
  type NormalizedWorkspaceAppItem,
  type WorkspaceCommandActionManifest,
} from "@/features/workspace/apps/workspace-apps-page";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { cn } from "@/lib/utils";

export interface WorkspaceCommandActionItem extends WorkspaceCommandActionManifest {
  plugin_id: string;
  granted?: boolean;
  consent_required?: boolean;
}

export interface WorkspaceCommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  apps?: NormalizedWorkspaceAppItem[];
  commandActions?: WorkspaceCommandActionItem[];
  isAdmin?: boolean;
}

type CommandGroupId =
  "modules" | "actions" | "plugin_actions" | "apps" | "admin";

interface CommandItem {
  id: string;
  label: string;
  to?: string;
  group: CommandGroupId;
  groupLabel: string;
  icon?: ComponentType<{ className?: string }>;
  iconName?: string;
  shortcut?: string;
  keywords?: string;
  pluginAction?: {
    pluginId: string;
    pluginName: string;
    actionType: string;
    route?: string;
    rpcMethod?: string;
    rpcPath?: string;
    consentRequired?: boolean;
    granted?: boolean;
  };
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
  commandActions: propCommandActions,
  isAdmin = false,
}: WorkspaceCommandPaletteProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const workspaceTheme = useWorkspaceTheme();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const [busyActionId, setBusyActionId] = useState<string | null>(null);
  const [consentReq, setConsentReq] = useState<PluginConsentRequest | null>(
    null,
  );
  const [consentRetry, setConsentRetry] = useState<
    (() => void | Promise<void>) | undefined
  >(undefined);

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
        if (isEditableElement(event.target)) {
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
    const pluginActionsGroupLabel = t(
      "workspace.command.group_plugin_actions",
      {
        defaultValue: "Plugin actions",
      },
    );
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

    const appById = new Map<string, NormalizedWorkspaceAppItem>();
    for (const app of apps) {
      appById.set(app.plugin_id, app);
    }

    const seenActions = new Set<string>();
    const rawCommandActions: WorkspaceCommandActionItem[] = [];
    for (const ca of propCommandActions ??
      workspaceTheme?.commandActions ??
      []) {
      const key = `${ca.plugin_id}:${ca.id}`;
      if (seenActions.has(key)) continue;
      seenActions.add(key);
      rawCommandActions.push(ca);
    }
    for (const app of apps) {
      for (const ca of app.command_actions ?? []) {
        const key = `${app.plugin_id}:${ca.id}`;
        if (seenActions.has(key)) continue;
        seenActions.add(key);
        rawCommandActions.push({
          ...ca,
          plugin_id: app.plugin_id,
          granted: !app.needs_consent,
          consent_required: Boolean(
            app.needs_consent || (app.delegated_scopes?.length ?? 0) > 0,
          ),
        });
      }
    }
    for (const slotItem of workspaceTheme?.uiSlots ?? []) {
      if (slotItem.slot !== "workspace.command.action@1") continue;
      const actionId = slotItem.id || slotItem.plugin_id;
      const key = `${slotItem.plugin_id}:${actionId}`;
      if (seenActions.has(key)) continue;
      seenActions.add(key);
      rawCommandActions.push({
        id: actionId,
        plugin_id: slotItem.plugin_id,
        label_key:
          slotItem.label_key ?? slotItem.title_key ?? slotItem.plugin_id,
        icon: slotItem.icon,
        action: slotItem.action?.type,
        route: slotItem.action?.route ?? slotItem.path,
        rpc_method: slotItem.action?.method,
        rpc_path: slotItem.action?.path,
        granted: slotItem.granted,
        consent_required: slotItem.consent_required,
      });
    }

    for (const ca of rawCommandActions) {
      const app = appById.get(ca.plugin_id);
      const pluginName = app ? getLocalizedAppName(app, t) : ca.plugin_id;
      const label = String(t(ca.label_key, { defaultValue: ca.id }));
      const actionType =
        ca.action ||
        (ca.rpc_path
          ? "call_plugin_rpc"
          : ca.route
            ? "open_route"
            : "open_route");
      list.push({
        id: `plugin-act-${ca.plugin_id}-${ca.id}`,
        label,
        to: ca.route,
        group: "plugin_actions",
        groupLabel: pluginActionsGroupLabel,
        iconName: ca.icon,
        shortcut: ca.shortcut,
        keywords: [...(ca.keywords ?? []), ca.plugin_id, pluginName, ca.id]
          .filter(Boolean)
          .join(" "),
        pluginAction: {
          pluginId: ca.plugin_id,
          pluginName,
          actionType,
          route: ca.route,
          rpcMethod: ca.rpc_method,
          rpcPath: ca.rpc_path,
          consentRequired: ca.consent_required,
          granted: ca.granted,
        },
      });
    }

    for (const app of apps) {
      if (!app.connected) continue;
      const appName = getLocalizedAppName(app, t);
      const settingsOnly = isSettingsOnlyWorkspaceApp(
        app,
        workspaceTheme?.capabilities,
      );
      list.push({
        id: `app-${app.plugin_id}`,
        label: appName,
        to: settingsOnly
          ? `/workspace/settings?tab=${encodeURIComponent(`plugin:${app.plugin_id}`)}`
          : `/workspace/apps/${encodeURIComponent(app.plugin_id)}`,
        group: "apps",
        groupLabel: appsGroupLabel,
        iconName: app.icon,
        icon: app.icon ? undefined : Blocks,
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

    return list;
  }, [
    apps,
    isAdmin,
    propCommandActions,
    t,
    workspaceTheme?.capabilities,
    workspaceTheme?.commandActions,
    workspaceTheme?.uiSlots,
  ]);

  const filteredItems = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(q) ||
        (item.to && item.to.toLowerCase().includes(q)) ||
        item.groupLabel.toLowerCase().includes(q) ||
        (item.keywords && item.keywords.toLowerCase().includes(q)),
    );
  }, [items, query]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  const safeActiveIndex =
    filteredItems.length === 0
      ? -1
      : Math.min(activeIndex, filteredItems.length - 1);

  const groupedSections = useMemo(() => {
    const order: CommandGroupId[] = [
      "modules",
      "actions",
      "plugin_actions",
      "apps",
      "admin",
    ];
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
    async (item: CommandItem) => {
      if (item.pluginAction) {
        const pa = item.pluginAction;
        if (pa.actionType === "open_route") {
          const target = (pa.route ?? "").trim();
          onOpenChange(false);
          if (target.startsWith("/")) {
            navigate(target);
          } else {
            navigate(`/workspace/apps/${encodeURIComponent(pa.pluginId)}`);
          }
          return;
        }
        if (pa.actionType === "call_plugin_rpc") {
          if (pa.consentRequired && pa.granted === false) {
            setConsentReq({
              pluginId: pa.pluginId,
              pluginName: pa.pluginName,
            });
            setConsentRetry(() => () => {
              workspaceTheme?.reloadThemeBootstrap();
              return executeItem({
                ...item,
                pluginAction: { ...pa, granted: true, consentRequired: false },
              });
            });
            return;
          }
          const method = (pa.rpcMethod ?? "POST").toUpperCase();
          const rawPath = (pa.rpcPath ?? "/").replace(/^\/+/, "");
          const url = rawPath
            ? `/api/v1/mailbox/plugins/${encodeURIComponent(pa.pluginId)}/rpc/${rawPath}`
            : `/api/v1/mailbox/plugins/${encodeURIComponent(pa.pluginId)}/rpc`;
          setBusyActionId(item.id);
          try {
            await mailboxRequest<unknown>(url, {
              method: method as "GET" | "POST" | "PUT" | "PATCH" | "DELETE",
              body: method === "GET" ? undefined : {},
            });
            toast.success(item.label);
            onOpenChange(false);
          } catch (err) {
            const consent = extractPluginConsentRequired(err, {
              pluginId: pa.pluginId,
              pluginName: pa.pluginName,
            });
            if (consent) {
              setConsentReq(consent);
              setConsentRetry(() => () => executeItem(item));
              return;
            }
            toast.error(
              err instanceof Error ? err.message : t("error.INTERNAL_ERROR"),
            );
          } finally {
            setBusyActionId(null);
          }
          return;
        }
      }
      if (item.to) {
        onOpenChange(false);
        navigate(item.to);
      }
    },
    [navigate, onOpenChange, t, workspaceTheme],
  );

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      if (filteredItems.length === 0) return;
      setActiveIndex((prev) => (prev + 1) % filteredItems.length);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      if (filteredItems.length === 0) return;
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
        void executeItem(selected);
      }
    }
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent
          data-testid="workspace-command-palette"
          className="p-0 gap-0 max-w-lg overflow-hidden"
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

          <div className="flex items-center border-b border-border pl-3.5 pr-10 py-2.5 gap-2">
            <Search className="h-4 w-4 text-muted-foreground shrink-0" />
            <Input
              data-testid="workspace-command-input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("workspace.command.placeholder", {
                defaultValue: "Search modules, quick actions, or apps...",
              })}
              className="border-0 shadow-none focus-visible:ring-0 px-0 h-8 text-sm"
              autoFocus
            />
            <kbd className="hidden sm:inline-flex items-center rounded border border-border bg-muted px-1.5 py-0.5 text-[10px] font-mono text-muted-foreground">
              ESC
            </kbd>
          </div>

          <div
            role="listbox"
            aria-label={t("workspace.command.results", {
              defaultValue: "Command results",
            })}
            className="max-h-80 overflow-y-auto p-2 space-y-3"
          >
            {groupedSections.length > 0 ? (
              groupedSections.map((section) => (
                <div key={section.group} className="space-y-1">
                  <div className="px-2 py-1 text-[11px] font-medium text-muted-foreground">
                    {section.groupLabel}
                  </div>
                  {section.items.map(({ item, flatIndex }) => {
                    const Icon = item.icon;
                    const isActive = flatIndex === safeActiveIndex;
                    const isBusy = busyActionId === item.id;
                    return (
                      <Button
                        key={item.id}
                        type="button"
                        variant="ghost"
                        role="option"
                        aria-selected={isActive}
                        disabled={isBusy}
                        data-testid={`workspace-command-item-${item.id}`}
                        data-active={isActive ? "true" : undefined}
                        onMouseEnter={() => setActiveIndex(flatIndex)}
                        onClick={() => void executeItem(item)}
                        className={cn(
                          "w-full justify-between gap-2 h-auto px-2.5 py-2 text-sm font-normal",
                          isActive && "bg-accent text-accent-foreground",
                        )}
                      >
                        <span className="flex items-center gap-2.5 min-w-0">
                          {isBusy ? (
                            <Loader2 className="h-4 w-4 animate-spin text-muted-foreground shrink-0" />
                          ) : Icon ? (
                            <Icon className="h-4 w-4 text-muted-foreground shrink-0" />
                          ) : (
                            <PluginIcon
                              name={item.iconName}
                              className="h-4 w-4 text-muted-foreground shrink-0"
                            />
                          )}
                          <span className="truncate font-medium">
                            {item.label}
                          </span>
                        </span>
                        <span className="flex items-center gap-2 shrink-0">
                          {item.shortcut ? (
                            <kbd className="hidden sm:inline-flex items-center rounded border border-border bg-muted px-1.5 py-0.5 text-[10px] font-mono text-muted-foreground">
                              {item.shortcut}
                            </kbd>
                          ) : null}
                          <ArrowRight className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
                        </span>
                      </Button>
                    );
                  })}
                </div>
              ))
            ) : (
              <div
                data-testid="workspace-command-empty"
                className="py-8 text-center text-sm text-muted-foreground"
              >
                {t("workspace.command.empty", {
                  defaultValue: "No matching commands",
                })}
              </div>
            )}
            <Region
              name="workspace.command.actions"
              layout="vertical"
              context={{
                query,
                close: () => onOpenChange(false),
              }}
            />
          </div>
        </DialogContent>
      </Dialog>

      {consentReq && (
        <PluginConsentDialog
          request={consentReq}
          onClose={() => {
            setConsentReq(null);
            setConsentRetry(undefined);
          }}
          onGranted={async () => {
            const retry = consentRetry;
            setConsentRetry(undefined);
            workspaceTheme?.reloadThemeBootstrap();
            if (retry) {
              await retry();
            }
          }}
        />
      )}
    </>
  );
}
