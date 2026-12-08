import {
  lazy,
  Suspense,
  useState,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { useMailboxAICapabilities } from "../../hooks/use-mailbox-ai-capabilities";
import {
  X,
  KeyRound,
  HardDrive,
  PenTool,
  Filter,
  Palmtree,
  Forward,
  Shield,
  Sparkles,
  Palette,
  FileText,
  Upload,
  Plug,
  MailPlus,
  Settings as SettingsIcon,
} from "lucide-react";
import type { ReadMarkDelay } from "../../use-webmail-preferences";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import type { ThemeMode } from "@/app/theme-provider";
import type { ThemeUserChoice } from "../../theme-tokens";
import { AppearanceControls } from "@/components/appearance-controls";
import { useActiveWebmailExtensions } from "../../extensions/registry";
import type {
  ExtensionIconName,
  WebmailExtension,
  WebmailSettingsTabContribution,
} from "../../extensions/types";

const AccountSecuritySection = lazy(() =>
  import("./account-security-section").then((module) => ({
    default: module.AccountSecuritySection,
  })),
);
const StorageQuotaSection = lazy(() =>
  import("./storage-quota-section").then((module) => ({
    default: module.StorageQuotaSection,
  })),
);
const IdentitiesSignaturesSection = lazy(() =>
  import("./identities-signatures-section").then((module) => ({
    default: module.IdentitiesSignaturesSection,
  })),
);
const SieveRulesSection = lazy(() =>
  import("./sieve-rules-section").then((module) => ({
    default: module.SieveRulesSection,
  })),
);
const VacationSection = lazy(() =>
  import("./vacation-section").then((module) => ({
    default: module.VacationSection,
  })),
);
const ForwardingSection = lazy(() =>
  import("./forwarding-section").then((module) => ({
    default: module.ForwardingSection,
  })),
);
const RemoteImagesSection = lazy(() =>
  import("./remote-images-section").then((module) => ({
    default: module.RemoteImagesSection,
  })),
);
const AiSettingsSection = lazy(() =>
  import("./ai-settings-section").then((module) => ({
    default: module.AiSettingsSection,
  })),
);
const SnippetsSection = lazy(() =>
  import("./snippets-section").then((module) => ({
    default: module.SnippetsSection,
  })),
);
const ImportMigrationSection = lazy(() =>
  import("./import-migration-section").then((module) => ({
    default: module.ImportMigrationSection,
  })),
);
const MailboxConnectedAppsSection = lazy(() =>
  import("@/features/webmail/mailbox-connected-apps-section").then(
    (module) => ({
      default: module.MailboxConnectedAppsSection,
    }),
  ),
);

export type SettingsTab =
  | "account"
  | "connected_apps"
  | "quota"
  | "signatures"
  | "snippets"
  | "rules"
  | "vacation"
  | "forwarding"
  | "privacy"
  | "import"
  | "ai"
  | "appearance"
  | (string & {});

function resolveExtensionIcon(iconName?: ExtensionIconName) {
  switch (iconName) {
    case "mail-plus":
      return MailPlus;
    case "plug":
      return Plug;
    case "sparkles":
      return Sparkles;
    default:
      return SettingsIcon;
  }
}

interface WebmailSettingsDrawerProps {
  isOpen: boolean;
  onClose: () => void;
  initialTab?: SettingsTab;
  readMarkDelay?: ReadMarkDelay;
  onReadMarkDelayChange?: (delay: ReadMarkDelay) => void;
  initialRuleDraft?: { from?: string; folder?: string };
  onVacationUpdated?: () => void;
  onRemoteImagesPreferenceChanged?: (allowAll: boolean) => void;
  activeExtensions?: WebmailExtension[];
  colorModeLocked?: boolean;
  colorModeDefault?: ThemeMode;
  userChoice?: ThemeUserChoice;
  selectedThemeId?: string | null;
  onSelectTheme?: (themeId: string | null) => void;
  mailPaperLight?: boolean;
  onMailPaperLightChange?: (next: boolean) => void;
}

export function WebmailSettingsDrawer({
  isOpen,
  onClose,
  initialTab = "account",
  initialRuleDraft,
  readMarkDelay,
  onReadMarkDelayChange,
  onVacationUpdated,
  onRemoteImagesPreferenceChanged,
  activeExtensions: propExtensions,
  colorModeLocked = false,
  colorModeDefault,
  userChoice,
  selectedThemeId,
  onSelectTheme,
  mailPaperLight,
  onMailPaperLightChange,
}: WebmailSettingsDrawerProps) {
  const { t } = useTranslation();
  const aiCaps = useMailboxAICapabilities(isOpen);
  const [localPaperLight, setLocalPaperLight] = useState<boolean>(() => {
    if (typeof mailPaperLight === "boolean") return mailPaperLight;
    try {
      const stored = window.localStorage.getItem("urmail.webmail.paper_light");
      return stored === null ? true : stored === "1";
    } catch {
      return true;
    }
  });
  const effectivePaperLight =
    typeof mailPaperLight === "boolean" ? mailPaperLight : localPaperLight;
  const handleTogglePaperLight = (next: boolean) => {
    setLocalPaperLight(next);
    if (onMailPaperLightChange) {
      onMailPaperLightChange(next);
    } else {
      try {
        window.localStorage.setItem(
          "urmail.webmail.paper_light",
          next ? "1" : "0",
        );
      } catch {
        // ignore storage errors
      }
    }
  };
  const { extensions: queriedExtensions } = useActiveWebmailExtensions(
    isOpen && propExtensions === undefined,
  );
  const activeExtensions = propExtensions ?? queriedExtensions;

  const candidateExtensionTabs = useMemo(
    () => activeExtensions.flatMap((ext) => ext.settingsTabs ?? []),
    [activeExtensions],
  );
  const [visibleExtTabIds, setVisibleExtTabIds] = useState<Set<string>>(
    () => new Set(),
  );

  useEffect(() => {
    let cancelled = false;
    if (!isOpen || candidateExtensionTabs.length === 0) {
      setVisibleExtTabIds(new Set());
      return;
    }
    void Promise.all(
      candidateExtensionTabs.map(async (tab) => {
        if (!tab.isVisible) return tab.id;
        try {
          const ok = await tab.isVisible();
          return ok ? tab.id : null;
        } catch {
          return null;
        }
      }),
    ).then((ids) => {
      if (!cancelled) {
        setVisibleExtTabIds(
          new Set(ids.filter((id): id is string => Boolean(id))),
        );
      }
    });
    return () => {
      cancelled = true;
    };
  }, [isOpen, candidateExtensionTabs]);

  const visibleExtensionTabs = useMemo<WebmailSettingsTabContribution[]>(
    () => candidateExtensionTabs.filter((tab) => visibleExtTabIds.has(tab.id)),
    [candidateExtensionTabs, visibleExtTabIds],
  );

  const [activeTab, setActiveTab] = useState<SettingsTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (!aiCaps.loading && !aiCaps.pluginEnabled && activeTab === "ai") {
      setActiveTab("account");
    }
  }, [aiCaps.loading, aiCaps.pluginEnabled, activeTab]);

  const openerRef = useRef<HTMLElement | null>(null);
  const openerRecordedRef = useRef(false);
  useLayoutEffect(() => {
    if (isOpen) {
      if (!openerRecordedRef.current) {
        const opener = document.activeElement;
        openerRef.current =
          opener instanceof HTMLElement && opener !== document.body
            ? opener
            : null;
        openerRecordedRef.current = true;
      }
      return;
    }
    if (!openerRecordedRef.current) return;
    openerRecordedRef.current = false;
    const opener = openerRef.current;
    openerRef.current = null;
    if (opener && document.contains(opener)) {
      opener.focus();
      return;
    }
    document
      .querySelector<HTMLElement>('[data-testid="webmail-settings-btn"]')
      ?.focus();
  }, [isOpen]);

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && isOpen) {
        onClose();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isOpen, onClose]);

  if (!isOpen) return null;

  const navItems: { key: SettingsTab; label: string; icon: typeof KeyRound }[] =
    [
      {
        key: "account",
        label: t("settings.nav.account", "Security"),
        icon: KeyRound,
      },
      {
        key: "connected_apps",
        label: t("settings.nav.connected_apps", "Connected Apps"),
        icon: Plug,
      },
      ...visibleExtensionTabs.map((tab) => ({
        key: tab.id as SettingsTab,
        label: t(tab.labelKey, tab.fallbackLabel ?? tab.id),
        icon: resolveExtensionIcon(tab.iconName),
      })),
      {
        key: "privacy",
        label: t("settings.nav.privacy", "Privacy & Security"),
        icon: Shield,
      },
      {
        key: "quota",
        label: t("settings.nav.quota", "Storage"),
        icon: HardDrive,
      },
      {
        key: "signatures",
        label: t("settings.nav.signatures", "Identities & Signatures"),
        icon: PenTool,
      },
      {
        key: "snippets",
        label: t("settings.nav.snippets", "Snippets"),
        icon: FileText,
      },
      {
        key: "rules",
        label: t("settings.nav.rules", "Sieve Filters"),
        icon: Filter,
      },
      {
        key: "vacation",
        label: t("settings.nav.vacation", "Vacation"),
        icon: Palmtree,
      },
      {
        key: "forwarding",
        label: t("settings.nav.forwarding", "Forwarding"),
        icon: Forward,
      },
      {
        key: "import",
        label: t("settings.nav.import", "Import & Export"),
        icon: Upload,
      },
      ...(aiCaps.pluginEnabled
        ? [
            {
              key: "ai" as const,
              label: t("settings.nav.ai", "AI Control"),
              icon: Sparkles,
            },
          ]
        : []),
      {
        key: "appearance",
        label: t("settings.nav.appearance", "Appearance"),
        icon: Palette,
      },
    ];

  const activeExtensionTab = visibleExtensionTabs.find(
    (tab) => tab.id === activeTab,
  );

  return (
    <div
      data-testid="webmail-settings-drawer"
      className="fixed inset-0 z-[500] flex justify-end bg-black/40 select-none"
    >
      {/* Drawer Panel: Slide in from right (Desktop 760px, Mobile full) */}
      <div className="webmail-settings-panel w-full sm:max-w-3xl h-full bg-[var(--vellum-surface)] flex flex-col border-l border-[var(--vellum-border)] overflow-hidden">
        {/* Header */}
        <div className="h-14 px-6 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between shrink-0">
          <div className="flex items-center gap-2 font-bold text-base text-[var(--vellum-ink)]">
            <SettingsIcon className="w-5 h-5 text-[var(--vellum-ink-secondary)]" />
            <span>{t("settings.drawer_title", "Mailbox Settings")}</span>
          </div>
          <Button
            data-testid="btn-close-settings-drawer"
            type="button"
            size="icon"
            variant="ghost"
            onClick={onClose}
            className="h-8 w-8 p-1.5 text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)]"
            aria-label={t("webmail_next.close")}
            title={t("webmail_next.close")}
          >
            <X className="w-5 h-5" />
          </Button>
        </div>

        {/* Body: Left Subnav + Right Content Container */}
        <div className="flex-1 flex flex-col sm:flex-row overflow-hidden">
          {/* Subnav Rail */}
          <nav
            data-testid="settings-subnav"
            className="w-full sm:w-52 border-b sm:border-b-0 sm:border-r border-[var(--vellum-border)] bg-[var(--vellum-ground)]/70 p-3 flex sm:flex-col gap-1 shrink-0 overflow-x-auto sm:overflow-x-visible"
          >
            {navItems.map((item) => {
              const Icon = item.icon;
              const isActive = activeTab === item.key;
              return (
                <Button
                  key={item.key}
                  data-testid={`settings-nav-${item.key}`}
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => setActiveTab(item.key)}
                  className={`h-auto w-full justify-start gap-2 px-3 py-2 text-xs transition-colors shrink-0 ${
                    isActive
                      ? "bg-[var(--vellum-row-selected)] text-[var(--vellum-ink)] font-semibold shadow-xs hover:bg-[var(--vellum-row-selected)]"
                      : "font-normal text-[var(--vellum-ink-emphasis)] hover:bg-[var(--vellum-border)]/60 hover:text-[var(--vellum-ink)]"
                  }`}
                >
                  <Icon
                    className={`w-4 h-4 shrink-0 ${
                      isActive
                        ? "text-[var(--vellum-ink)]"
                        : "text-[var(--vellum-ink-secondary)]"
                    }`}
                  />
                  <span className="truncate">{item.label}</span>
                </Button>
              );
            })}
          </nav>

          {/* Active Tab Content Area */}
          <div
            data-testid="settings-tab-content"
            className="flex-1 p-6 overflow-y-auto bg-[var(--vellum-surface)]"
          >
            <Suspense
              fallback={
                <div
                  data-testid="settings-tab-skeleton"
                  aria-busy="true"
                  className="vellum-skeleton-fade space-y-3"
                >
                  <div className="h-4 w-1/3 rounded bg-[var(--vellum-border)]" />
                  <div className="h-24 w-full rounded bg-[var(--vellum-border)]" />
                </div>
              }
            >
              {activeTab === "account" && <AccountSecuritySection />}
              {activeTab === "connected_apps" && (
                <section
                  data-testid="settings-connected-apps-section"
                  className="space-y-4"
                >
                  <div>
                    <h2 className="text-sm font-semibold text-[var(--vellum-ink)]">
                      {t("page.webmail.connected_apps.title")}
                    </h2>
                    <p className="text-xs text-[var(--vellum-ink-secondary)] mt-1">
                      {t("page.webmail.connected_apps.desc")}
                    </p>
                  </div>
                  <MailboxConnectedAppsSection />
                </section>
              )}
              {activeExtensionTab && activeExtensionTab.render()}
              {activeTab === "privacy" && (
                <RemoteImagesSection
                  onPreferenceChanged={onRemoteImagesPreferenceChanged}
                />
              )}
              {activeTab === "quota" && <StorageQuotaSection />}
              {activeTab === "signatures" && <IdentitiesSignaturesSection />}
              {activeTab === "snippets" && <SnippetsSection />}
              {activeTab === "rules" && (
                <SieveRulesSection initialRuleDraft={initialRuleDraft} />
              )}
              {activeTab === "vacation" && (
                <VacationSection onVacationUpdated={onVacationUpdated} />
              )}
              {activeTab === "forwarding" && <ForwardingSection />}
              {activeTab === "import" && <ImportMigrationSection />}
              {activeTab === "ai" && aiCaps.pluginEnabled && (
                <AiSettingsSection />
              )}
              {activeTab === "appearance" && (
                <section
                  data-testid="settings-appearance-section"
                  className="p-6 space-y-4"
                >
                  <h2 className="text-sm font-semibold text-[var(--vellum-ink)]">
                    {t("settings.appearance.title", "Appearance")}
                  </h2>
                  <p className="text-xs text-[var(--vellum-ink-secondary)]">
                    {t(
                      "settings.appearance.description",
                      "Language and theme preferences for this browser.",
                    )}
                  </p>
                  <div className="max-w-sm space-y-4">
                    <AppearanceControls
                      className="w-full"
                      colorModeLocked={colorModeLocked}
                      colorModeDefault={colorModeDefault}
                    />
                    <label
                      data-testid="settings-mail-paper-light-toggle"
                      className="flex items-center justify-between gap-3 rounded-md border border-input bg-background px-3 py-2.5 text-xs cursor-pointer"
                    >
                      <div className="space-y-0.5">
                        <div className="font-medium text-foreground">
                          {t("webmail_next.mail_paper_light_guard")}
                        </div>
                        <div className="text-[11px] text-muted-foreground">
                          {effectivePaperLight
                            ? t("webmail_next.mail_paper_light_short")
                            : t("webmail_next.mail_paper_dark_short")}
                        </div>
                      </div>
                      <Checkbox
                        checked={effectivePaperLight}
                        onCheckedChange={(checked) =>
                          handleTogglePaperLight(checked === true)
                        }
                        aria-label={t("webmail_next.mail_paper_light_guard")}
                      />
                    </label>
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
                          selectedThemeId ??
                          userChoice.selected_theme_id ??
                          null;
                        const skinThemes = (
                          userChoice.allowed_themes ?? []
                        ).filter(
                          (item) =>
                            !item.theme_type || item.theme_type === "skin",
                        );
                        if (skinThemes.length === 0) return null;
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
                              <Button
                                type="button"
                                variant="outline"
                                data-testid="theme-option-default"
                                aria-pressed={!effectiveThemeId}
                                onClick={() => onSelectTheme?.(null)}
                                className={`h-auto flex-col items-start justify-start gap-0.5 px-3 py-2 text-left text-xs transition-colors ${
                                  !effectiveThemeId
                                    ? "border-[var(--vellum-ink)] bg-[var(--vellum-row-hover)] font-medium text-[var(--vellum-ink)]"
                                    : "border-input bg-background font-normal text-foreground hover:bg-muted/50"
                                }`}
                              >
                                <span>
                                  {t(
                                    "webmail_next.appearance.organization_default",
                                    {
                                      defaultValue: "Organization Default",
                                    },
                                  )}
                                </span>
                              </Button>
                              {skinThemes.map((themeItem) => {
                                const isActive =
                                  effectiveThemeId === themeItem.id;
                                return (
                                  <Button
                                    key={themeItem.id}
                                    type="button"
                                    variant="outline"
                                    data-testid={`theme-option-${themeItem.id}`}
                                    aria-pressed={isActive}
                                    onClick={() =>
                                      onSelectTheme?.(themeItem.id)
                                    }
                                    className={`h-auto items-center justify-between gap-2 px-3 py-2 text-left text-xs transition-colors ${
                                      isActive
                                        ? "border-[var(--vellum-ink)] bg-[var(--vellum-row-hover)] font-medium text-[var(--vellum-ink)]"
                                        : "border-input bg-background font-normal text-foreground hover:bg-muted/50"
                                    }`}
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
                                  </Button>
                                );
                              })}
                            </div>
                          </div>
                        );
                      })()}
                    {onReadMarkDelayChange && (
                      <label className="grid min-w-0 gap-1 text-xs text-muted-foreground">
                        {t("webmail_next.mark_read")}
                        <select
                          value={readMarkDelay}
                          onChange={(e) =>
                            onReadMarkDelayChange(
                              e.target.value as ReadMarkDelay,
                            )
                          }
                          className="h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          <option value="5s">
                            {t("page.webmail.read_timer_5s")}
                          </option>
                          <option value="instant">
                            {t("page.webmail.read_timer_immediate")}
                          </option>
                          <option value="manual">
                            {t("page.webmail.read_timer_manual")}
                          </option>
                        </select>
                      </label>
                    )}
                  </div>
                </section>
              )}
            </Suspense>
          </div>
        </div>
      </div>
    </div>
  );
}
