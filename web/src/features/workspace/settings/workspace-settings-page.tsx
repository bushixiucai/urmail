import {
  useWorkspaceUIActionList,
  WorkspaceActionPanel,
  WorkspaceUIActions,
} from "../ui-actions";
import { lazy, Suspense, useCallback, useMemo } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  CalendarDays,
  FileText,
  Filter,
  Forward,
  HardDrive,
  KeyRound,
  Palette,
  Palmtree,
  PenTool,
  Plug,
  Settings as SettingsIcon,
  Shield,
  Upload,
} from "lucide-react";
import { AppearanceControls } from "@/components/appearance-controls";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  useWebmailPreferences,
  type ReadMarkDelay,
} from "@/features/webmail-next/use-webmail-preferences";
import { executeWorkspaceFrameAction } from "../apps/workspace-app-frame";
import {
  getLocalizedAppDescription,
  getLocalizedAppName,
  hasUserSettingsSchema,
  normalizeWorkspaceApps,
  type WorkspaceAppsResponse,
} from "../apps/workspace-apps-page";
import { PluginSchemaSettings } from "./plugin-schema-settings";
import { DAVSourcesSection } from "./dav-sources-section";
import { useWorkspaceTheme } from "../workspace-shell";
import { cn } from "@/lib/utils";

const AccountSecuritySection = lazy(() =>
  import("@/features/webmail-next/components/settings/account-security-section").then(
    (m) => ({ default: m.AccountSecuritySection }),
  ),
);
const StorageQuotaSection = lazy(() =>
  import("@/features/webmail-next/components/settings/storage-quota-section").then(
    (m) => ({ default: m.StorageQuotaSection }),
  ),
);
const MailboxConnectedAppsSection = lazy(() =>
  import("@/features/webmail/mailbox-connected-apps-section").then((m) => ({
    default: m.MailboxConnectedAppsSection,
  })),
);
const IdentitiesSignaturesSection = lazy(() =>
  import("@/features/webmail-next/components/settings/identities-signatures-section").then(
    (m) => ({ default: m.IdentitiesSignaturesSection }),
  ),
);
const SnippetsSection = lazy(() =>
  import("@/features/webmail-next/components/settings/snippets-section").then(
    (m) => ({ default: m.SnippetsSection }),
  ),
);
const SieveRulesSection = lazy(() =>
  import("@/features/webmail-next/components/settings/sieve-rules-section").then(
    (m) => ({ default: m.SieveRulesSection }),
  ),
);
const VacationSection = lazy(() =>
  import("@/features/webmail-next/components/settings/vacation-section").then(
    (m) => ({ default: m.VacationSection }),
  ),
);
const ForwardingSection = lazy(() =>
  import("@/features/webmail-next/components/settings/forwarding-section").then(
    (m) => ({ default: m.ForwardingSection }),
  ),
);
const RemoteImagesSection = lazy(() =>
  import("@/features/webmail-next/components/settings/remote-images-section").then(
    (m) => ({ default: m.RemoteImagesSection }),
  ),
);
const ImportMigrationSection = lazy(() =>
  import("@/features/webmail-next/components/settings/import-migration-section").then(
    (m) => ({ default: m.ImportMigrationSection }),
  ),
);

interface NavItemDef {
  id: string;
  label: string;
  icon: typeof KeyRound;
}

export function WorkspaceSettingsPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const workspaceTheme = useWorkspaceTheme();

  const activeTab = searchParams.get("tab") || "account";
  const ruleFrom = searchParams.get("rule_from") || undefined;
  const ruleFolder = searchParams.get("rule_folder") || undefined;
  const initialRuleDraft = useMemo(
    () =>
      ruleFrom || ruleFolder
        ? { from: ruleFrom, folder: ruleFolder }
        : undefined,
    [ruleFrom, ruleFolder],
  );

  const setActiveTab = (tabId: string) => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.set("tab", tabId);
        if (tabId !== "rules") {
          next.delete("rule_from");
          next.delete("rule_folder");
        }
        return next;
      },
      { replace: true },
    );
  };

  const {
    readMarkDelay,
    setReadMarkDelay,
    selectedThemeId,
    setSelectedThemeId,
  } = useWebmailPreferences({
    serverPreferences: workspaceTheme?.userPreferences,
    colorModeLocked: workspaceTheme?.themeOptions?.color_mode_locked,
    colorModeDefault: workspaceTheme?.themeOptions?.color_mode_default,
    fetchOnMount: !workspaceTheme,
  });

  const handleSelectTheme = useCallback(
    (themeId: string | null) => {
      void setSelectedThemeId(themeId).finally(() => {
        workspaceTheme?.reloadThemeBootstrap();
      });
    },
    [setSelectedThemeId, workspaceTheme],
  );
  const saveThemeSupplements = useMutation({
    mutationFn: (ids: string[]) =>
      mailboxRequest("/api/v1/mailbox/preferences/appearance", {
        method: "PATCH",
        body: { supplement_theme_ids: ids },
      }),
    onSuccess: () => workspaceTheme?.reloadThemeBootstrap(),
  });

  const mailboxScope = (getMailboxAddress() || "").toLowerCase();
  const appsQuery = useQuery({
    queryKey: workspaceKeys.apps(mailboxScope),
    queryFn: async () => {
      const res = await mailboxRequest<WorkspaceAppsResponse>(
        "/api/v1/mailbox/workspace/apps",
      );
      return normalizeWorkspaceApps(res);
    },
  });

  const pluginSettingsApps = useMemo(
    () =>
      workspaceTheme?.safeMode?.active
        ? []
        : (appsQuery.data ?? []).filter(hasUserSettingsSchema),
    [appsQuery.data, workspaceTheme?.safeMode?.active],
  );

  const accountGroup: NavItemDef[] = [
    {
      id: "account",
      label: t("settings.nav.account", "Security"),
      icon: KeyRound,
    },
    {
      id: "appearance",
      label: t("settings.nav.appearance", "Appearance"),
      icon: Palette,
    },
    {
      id: "quota",
      label: t("settings.nav.quota", "Storage"),
      icon: HardDrive,
    },
    {
      id: "connected_apps",
      label: t("settings.nav.connected_apps", "Connected Apps"),
      icon: Plug,
    },
    { id: "dav_sources", label: t("workspace.dav.title"), icon: CalendarDays },
  ];

  const mailGroup: NavItemDef[] = [
    {
      id: "signatures",
      label: t("settings.nav.signatures", "Identities & Signatures"),
      icon: PenTool,
    },
    {
      id: "snippets",
      label: t("settings.nav.snippets", "Snippets"),
      icon: FileText,
    },
    {
      id: "rules",
      label: t("settings.nav.rules", "Sieve Filters"),
      icon: Filter,
    },
    {
      id: "vacation",
      label: t("settings.nav.vacation", "Vacation"),
      icon: Palmtree,
    },
    {
      id: "forwarding",
      label: t("settings.nav.forwarding", "Forwarding"),
      icon: Forward,
    },
    {
      id: "privacy",
      label: t("settings.nav.privacy", "Privacy & Security"),
      icon: Shield,
    },
    {
      id: "import",
      label: t("settings.nav.import", "Import & Export"),
      icon: Upload,
    },
  ];

  const settingsActions = useWorkspaceUIActionList("settings.tabs");
  const actionTab = (action: { plugin_id: string; id: string }) => {
    const app = appsQuery.data?.find(
      (item) => item.plugin_id === action.plugin_id,
    );
    return app && app.settings_tab === action.id && !hasUserSettingsSchema(app)
      ? "plugin:" + action.plugin_id
      : "action:" + action.plugin_id + "/" + action.id;
  };
  const activeAction = settingsActions.find(
    (action) => actionTab(action) === activeTab,
  );
  const pluginGroup: NavItemDef[] = pluginSettingsApps.map((app) => ({
    id: `plugin:${app.plugin_id}`,
    label: getLocalizedAppName(app, t),
    icon: Blocks,
  }));

  pluginGroup.push(
    ...settingsActions.map((action) => ({
      id: actionTab(action),
      label: action.label,
      icon: Blocks,
    })),
  );

  const activePluginId = activeTab.startsWith("plugin:")
    ? activeTab.slice("plugin:".length)
    : null;
  const activePluginApp =
    activePluginId && !workspaceTheme?.safeMode?.active
      ? (appsQuery.data ?? []).find((a) => a.plugin_id === activePluginId)
      : undefined;

  const handleFrameAction = useCallback(
    (type: string, payload?: unknown) => {
      executeWorkspaceFrameAction(type, payload, navigate);
    },
    [navigate],
  );

  const activeTabHeader = useMemo<{
    title: string;
    description?: string;
  }>(() => {
    if (activePluginId) {
      const title = activePluginApp
        ? getLocalizedAppName(activePluginApp, t)
        : t(`plugin.${activePluginId}.name`, { defaultValue: activePluginId });
      const description = activePluginApp
        ? getLocalizedAppDescription(activePluginApp, t)
        : undefined;
      return { title, description };
    }
    switch (activeTab) {
      case "account":
        return {
          title: t("settings.nav.account", "Security"),
          description: t(
            "settings.account.description",
            "Manage your password, sessions, and two-factor authentication.",
          ),
        };
      case "appearance":
        return {
          title: t("settings.appearance.title", "Appearance"),
          description: t(
            "settings.appearance.description",
            "Language and theme preferences for this browser.",
          ),
        };
      case "quota":
        return {
          title: t("settings.nav.quota", "Storage"),
          description: t(
            "settings.quota.description",
            "View your mailbox storage usage and limits.",
          ),
        };
      case "connected_apps":
        return {
          title: t("page.webmail.connected_apps.title"),
          description: t("page.webmail.connected_apps.desc"),
        };
      case "dav_sources":
        return {
          title: t("workspace.dav.title"),
          description: t("workspace.dav.description"),
        };
      case "signatures":
        return {
          title: t("settings.nav.signatures", "Identities & Signatures"),
        };
      case "snippets":
        return {
          title: t("settings.nav.snippets", "Snippets"),
        };
      case "rules":
        return {
          title: t("settings.nav.rules", "Sieve Filters"),
        };
      case "vacation":
        return {
          title: t("settings.nav.vacation", "Vacation"),
        };
      case "forwarding":
        return {
          title: t("settings.nav.forwarding", "Forwarding"),
        };
      case "privacy":
        return {
          title: t("settings.nav.privacy", "Privacy & Security"),
        };
      case "import":
        return {
          title: t("settings.nav.import", "Import & Export"),
        };
      default:
        return {
          title: t("workspace.settings.title"),
        };
    }
  }, [activePluginApp, activePluginId, activeTab, t]);

  const userChoice = workspaceTheme?.userChoice;
  const colorModeLocked = Boolean(
    workspaceTheme?.themeOptions?.color_mode_locked,
  );
  const colorModeDefault = workspaceTheme?.themeOptions?.color_mode_default;

  return (
    <div
      data-testid="workspace-settings-page"
      className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-background md:flex-row"
    >
      {/* Left grouped navigation */}
      <aside
        data-testid="workspace-settings-nav"
        className="w-full shrink-0 border-b border-border bg-muted/20 p-3 md:p-4 md:overflow-y-auto md:w-64 md:border-b-0 md:border-r"
      >
        <div className="mb-2 md:mb-4 flex items-center gap-2 px-1 md:px-2">
          <SettingsIcon className="h-4 w-4 text-muted-foreground" />
          <span className="text-sm font-semibold text-foreground">
            {t("workspace.settings.title")}
          </span>
        </div>

        {/* Mobile compact tab selector (< md) */}
        <div className="md:hidden">
          <Select value={activeTab} onValueChange={setActiveTab}>
            <SelectTrigger
              data-testid="workspace-settings-mobile-select"
              aria-label={t("workspace.settings.title")}
              className="h-9 w-full text-xs font-medium"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectLabel>
                  {t("workspace.settings.group_account")}
                </SelectLabel>
                {accountGroup.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectGroup>
              <SelectGroup>
                <SelectLabel>{t("workspace.settings.group_mail")}</SelectLabel>
                {mailGroup.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectGroup>
              {pluginGroup.length > 0 && (
                <SelectGroup>
                  <SelectLabel>
                    {t("workspace.settings.group_plugins")}
                  </SelectLabel>
                  {pluginGroup.map((item) => (
                    <SelectItem key={item.id} value={item.id}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              )}
            </SelectContent>
          </Select>
        </div>

        <nav className="hidden md:block space-y-5">
          <div>
            <div className="mb-1.5 px-2 text-[11px] font-semibold text-muted-foreground">
              {t("workspace.settings.group_account")}
            </div>
            <div className="space-y-0.5">
              {accountGroup.map((item) => {
                const Icon = item.icon;
                const isActive = activeTab === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    data-testid={`workspace-settings-nav-${item.id}`}
                    onClick={() => setActiveTab(item.id)}
                    className={cn(
                      "flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-xs transition-colors",
                      isActive
                        ? "bg-accent font-semibold text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    )}
                  >
                    <Icon className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div>
            <div className="mb-1.5 px-2 text-[11px] font-semibold text-muted-foreground">
              {t("workspace.settings.group_mail")}
            </div>
            <div className="space-y-0.5">
              {mailGroup.map((item) => {
                const Icon = item.icon;
                const isActive = activeTab === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    data-testid={`workspace-settings-nav-${item.id}`}
                    onClick={() => setActiveTab(item.id)}
                    className={cn(
                      "flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-xs transition-colors",
                      isActive
                        ? "bg-accent font-semibold text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    )}
                  >
                    <Icon className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          {pluginGroup.length > 0 && (
            <div>
              <div className="mb-1.5 px-2 text-[11px] font-semibold text-muted-foreground">
                {t("workspace.settings.group_plugins")}
              </div>
              <div className="space-y-0.5">
                {pluginGroup.map((item) => {
                  const Icon = item.icon;
                  const isActive = activeTab === item.id;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      data-testid={`workspace-settings-nav-${item.id}`}
                      onClick={() => setActiveTab(item.id)}
                      className={cn(
                        "flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-xs transition-colors",
                        isActive
                          ? "bg-accent font-semibold text-accent-foreground shadow-sm"
                          : "text-muted-foreground hover:bg-muted hover:text-foreground",
                      )}
                    >
                      <Icon className="h-3.5 w-3.5 shrink-0" />
                      <span className="truncate">{item.label}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </nav>
      </aside>

      {/* Right content panel */}
      <div
        data-testid="workspace-settings-content"
        className="flex-1 overflow-y-auto p-4 md:p-6"
      >
        <div className="mx-auto max-w-3xl space-y-6">
          <WorkspacePageHeader
            title={activeTabHeader.title}
            subtitle={activeTabHeader.description}
            compact
            borderless
            className="px-0 py-0 pb-3 md:px-0"
          />
          <Suspense
            key={activeTab}
            fallback={
              <div className="space-y-3 py-4">
                <Skeleton className="h-5 w-40" />
                <Skeleton className="h-28 w-full" />
              </div>
            }
          >
            {activeTab === "account" && <AccountSecuritySection />}

            {activeTab === "appearance" && (
              <section
                data-testid="settings-appearance-section"
                className="space-y-5"
              >
                <div className="max-w-sm space-y-4">
                  <AppearanceControls
                    className="w-full"
                    colorModeLocked={colorModeLocked}
                    colorModeDefault={colorModeDefault}
                  />
                  {colorModeLocked && (
                    <p
                      data-testid="color-mode-locked-hint"
                      className="text-xs text-muted-foreground"
                    >
                      {t("webmail_next.appearance.color_mode_locked_hint", {
                        defaultValue:
                          "Color mode is locked by your administrator.",
                      })}
                    </p>
                  )}

                  {userChoice?.enabled &&
                    (userChoice.allowed_themes?.length ?? 0) > 0 &&
                    (() => {
                      const effectiveThemeId =
                        selectedThemeId ?? userChoice.selected_theme_id ?? null;
                      const selectableThemes = userChoice.allowed_themes ?? [];
                      if (selectableThemes.length === 0) return null;
                      return (
                        <div
                          data-testid="webmail-theme-selector"
                          className="space-y-2"
                        >
                          <div className="text-xs font-medium text-muted-foreground">
                            {t("webmail_next.appearance.webmail_theme", {
                              defaultValue: "Webmail Theme",
                            })}
                          </div>
                          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                            <button
                              type="button"
                              data-testid="theme-option-default"
                              aria-pressed={!effectiveThemeId}
                              onClick={() => handleSelectTheme(null)}
                              className={cn(
                                "flex flex-col items-start gap-0.5 rounded-md border px-3 py-2 text-left text-xs transition-colors",
                                !effectiveThemeId
                                  ? "border-primary bg-accent font-medium text-accent-foreground"
                                  : "border-input bg-background text-foreground hover:bg-muted/50",
                              )}
                            >
                              <span>
                                {t(
                                  "webmail_next.appearance.organization_default",
                                  { defaultValue: "Organization Default" },
                                )}
                              </span>
                            </button>
                            {selectableThemes.map((themeItem) => {
                              const isActive =
                                effectiveThemeId === themeItem.id;
                              return (
                                <button
                                  key={themeItem.id}
                                  type="button"
                                  data-testid={`theme-option-${themeItem.id}`}
                                  aria-pressed={isActive}
                                  onClick={() =>
                                    handleSelectTheme(themeItem.id)
                                  }
                                  className={cn(
                                    "flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-left text-xs transition-colors",
                                    isActive
                                      ? "border-primary bg-accent font-medium text-accent-foreground"
                                      : "border-input bg-background text-foreground hover:bg-muted/50",
                                  )}
                                >
                                  <span className="truncate">
                                    {themeItem.name || themeItem.id}
                                  </span>
                                  {themeItem.primary_color_light && (
                                    <span
                                      className="h-3.5 w-3.5 shrink-0 rounded-full border border-black/10"
                                      style={{
                                        backgroundColor:
                                          themeItem.primary_color_light,
                                      }}
                                    />
                                  )}
                                </button>
                              );
                            })}
                          </div>
                        </div>
                      );
                    })()}

                  {(userChoice?.allowed_supplements?.length ?? 0) > 0 && (
                    <fieldset className="space-y-2">
                      <legend className="mb-1 text-xs font-medium">
                        {t("appearance.supplemental_themes")}
                      </legend>
                      {userChoice?.allowed_supplements?.map((item) => {
                        const selected =
                          userChoice.selected_supplement_ids ?? [];
                        const active = selected.includes(item.id);
                        return (
                          <Button
                            key={item.id}
                            type="button"
                            size="sm"
                            variant={active ? "secondary" : "outline"}
                            aria-pressed={active}
                            disabled={saveThemeSupplements.isPending}
                            onClick={() =>
                              saveThemeSupplements.mutate(
                                active
                                  ? selected.filter((id) => id !== item.id)
                                  : [...selected, item.id],
                              )
                            }
                          >
                            {item.id === "builtin-high-contrast"
                              ? t("appearance.high_contrast")
                              : item.name || item.id}
                          </Button>
                        );
                      })}
                      {saveThemeSupplements.isError && (
                        <p role="alert" className="text-xs text-destructive">
                          {t("appearance.supplemental_themes_save_failed")}
                        </p>
                      )}
                    </fieldset>
                  )}

                  <div className="grid min-w-0 gap-1.5">
                    <Label className="text-xs text-muted-foreground">
                      {t("webmail_next.mark_read")}
                    </Label>
                    <Select
                      value={readMarkDelay}
                      onValueChange={(value) =>
                        setReadMarkDelay(value as ReadMarkDelay)
                      }
                    >
                      <SelectTrigger className="h-9 w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="5s">
                          {t("page.webmail.read_timer_5s")}
                        </SelectItem>
                        <SelectItem value="instant">
                          {t("page.webmail.read_timer_immediate")}
                        </SelectItem>
                        <SelectItem value="manual">
                          {t("page.webmail.read_timer_manual")}
                        </SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                </div>
              </section>
            )}

            {activeTab === "quota" && <StorageQuotaSection />}

            {activeTab === "connected_apps" && (
              <section
                data-testid="settings-connected-apps-section"
                className="space-y-4"
              >
                <MailboxConnectedAppsSection />
              </section>
            )}
            {activeTab === "dav_sources" && <DAVSourcesSection />}

            {activeTab === "signatures" && <IdentitiesSignaturesSection />}
            {activeTab === "snippets" && <SnippetsSection />}
            {activeTab === "rules" && (
              <SieveRulesSection initialRuleDraft={initialRuleDraft} />
            )}
            {activeTab === "vacation" && <VacationSection />}
            {activeTab === "forwarding" && <ForwardingSection />}
            {activeTab === "privacy" && <RemoteImagesSection />}
            {activeTab === "import" && <ImportMigrationSection />}

            {activeAction &&
              (activeAction.page ? (
                <WorkspaceActionPanel action={activeAction} context={{}} />
              ) : (
                <WorkspaceUIActions
                  point="settings.tabs"
                  only={activeAction.id}
                  plugin={activeAction.plugin_id}
                  context={{}}
                />
              ))}
            {activePluginId && !activeAction
              ? (() => {
                  const hasSchema = hasUserSettingsSchema(
                    activePluginApp ?? {},
                  );

                  if (hasSchema && activePluginApp) {
                    return (
                      <PluginSchemaSettings
                        pluginId={activePluginApp.plugin_id}
                        pluginName={getLocalizedAppName(activePluginApp, t)}
                        schema={activePluginApp.user_settings_schema!}
                        onAction={handleFrameAction}
                      />
                    );
                  }

                  return (
                    <Card className="border-border">
                      <CardHeader>
                        <CardTitle className="text-base">
                          {activePluginApp
                            ? getLocalizedAppName(activePluginApp, t)
                            : t(`plugin.${activePluginId}.name`, {
                                defaultValue: activePluginId,
                              })}
                        </CardTitle>
                        <CardDescription>
                          {t("workspace.settings.plugin_not_connected_desc")}
                        </CardDescription>
                      </CardHeader>
                      <CardFooter>
                        <Button asChild size="sm">
                          <Link to="/workspace/apps">
                            {t("workspace.settings.go_to_apps")}
                          </Link>
                        </Button>
                      </CardFooter>
                    </Card>
                  );
                })()
              : null}
          </Suspense>
        </div>
      </div>
    </div>
  );
}
