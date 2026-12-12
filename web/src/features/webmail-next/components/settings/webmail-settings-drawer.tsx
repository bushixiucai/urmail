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
import { AppearanceControls } from "@/components/appearance-controls";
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
const AppRulesSection = lazy(() =>
  import("./app-rules-section").then((module) => ({
    default: module.AppRulesSection,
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
  highContrast?: boolean;
  onHighContrastChange?: (next: boolean) => void;
  mailPaperLight?: boolean;
  onMailPaperLightChange?: (next: boolean) => void;
}

const EMPTY_EXTENSIONS: WebmailExtension[] = [];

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
  highContrast = false,
  onHighContrastChange,
  mailPaperLight,
  onMailPaperLightChange,
}: WebmailSettingsDrawerProps) {
  const { t } = useTranslation();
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
  const activeExtensions = propExtensions ?? EMPTY_EXTENSIONS;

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
      setVisibleExtTabIds((prev) => (prev.size === 0 ? prev : new Set()));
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
      <div className="webmail-settings-panel w-full sm:max-w-3xl h-full bg-[var(--um-surface)] flex flex-col border-l border-[var(--um-border)] overflow-hidden">
        {/* Header */}
        <div className="h-14 px-6 border-b border-[var(--um-border)] bg-[var(--um-ground)] flex items-center justify-between shrink-0">
          <div className="flex items-center gap-2 font-semibold text-base tracking-[-0.01em] text-[var(--um-ink)]">
            <SettingsIcon className="w-5 h-5 text-[var(--um-ink-secondary)]" />
            <span>{t("settings.drawer_title", "Mailbox Settings")}</span>
          </div>
          <Button
            data-testid="btn-close-settings-drawer"
            type="button"
            size="icon"
            variant="ghost"
            onClick={onClose}
            className="h-8 w-8 p-1.5 text-[var(--um-ink-secondary)] hover:bg-[var(--um-border)] hover:text-[var(--um-ink)]"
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
            className="w-full sm:w-52 border-b sm:border-b-0 sm:border-r border-[var(--um-border)] bg-[var(--um-ground)]/70 p-3 flex sm:flex-col gap-1 shrink-0 overflow-x-auto sm:overflow-x-visible"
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
                  className={`h-auto w-full justify-start gap-2 rounded-lg px-3 py-2 text-xs transition-colors shrink-0 ${
                    isActive
                      ? "bg-[var(--um-nav-active)] text-[var(--um-ink)] font-semibold hover:bg-[var(--um-nav-active)]"
                      : "font-normal text-[var(--um-ink-emphasis)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                  }`}
                >
                  <Icon
                    className={`w-4 h-4 shrink-0 ${
                      isActive
                        ? "text-[var(--um-ink)]"
                        : "text-[var(--um-ink-secondary)]"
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
            className="flex-1 p-6 overflow-y-auto bg-[var(--um-surface)]"
          >
            <Suspense
              fallback={
                <div
                  data-testid="settings-tab-skeleton"
                  aria-busy="true"
                  className="um-skeleton-fade space-y-3"
                >
                  <div className="h-4 w-1/3 rounded bg-[var(--um-border)]" />
                  <div className="h-24 w-full rounded bg-[var(--um-border)]" />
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
                    <h2 className="text-sm font-semibold text-[var(--um-ink)]">
                      {t("page.webmail.connected_apps.title")}
                    </h2>
                    <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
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
                <div className="space-y-8">
                  <SieveRulesSection initialRuleDraft={initialRuleDraft} />
                  <AppRulesSection />
                </div>
              )}
              {activeTab === "vacation" && (
                <VacationSection onVacationUpdated={onVacationUpdated} />
              )}
              {activeTab === "forwarding" && <ForwardingSection />}
              {activeTab === "import" && <ImportMigrationSection />}
              {activeTab === "appearance" && (
                <section
                  data-testid="settings-appearance-section"
                  className="p-6 space-y-4"
                >
                  <h2 className="text-sm font-semibold text-[var(--um-ink)]">
                    {t("settings.appearance.title", "Appearance")}
                  </h2>
                  <p className="text-xs text-[var(--um-ink-secondary)]">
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
                      className="flex items-center justify-between gap-3 rounded-lg border border-[var(--um-border)] bg-[var(--um-ground)] px-3 py-2.5 text-xs cursor-pointer"
                    >
                      <div className="space-y-0.5">
                        <div className="font-medium text-[var(--um-ink)]">
                          {t("webmail_next.mail_paper_light_guard")}
                        </div>
                        <div className="text-[11px] text-[var(--um-ink-muted)]">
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
                        className="text-xs text-[var(--um-ink-muted)]"
                      >
                        {t("webmail_next.appearance.color_mode_locked_hint", {
                          defaultValue:
                            "Color mode is locked by your administrator.",
                        })}
                      </p>
                    )}
                    {onHighContrastChange && (
                      <label
                        data-testid="settings-high-contrast-toggle"
                        className="flex items-center justify-between gap-3 rounded-lg border border-[var(--um-border)] bg-[var(--um-ground)] px-3 py-2.5 text-xs cursor-pointer"
                      >
                        <div className="font-medium text-[var(--um-ink)]">
                          {t("appearance.high_contrast", {
                            defaultValue: "High Contrast",
                          })}
                        </div>
                        <Checkbox
                          checked={highContrast}
                          onCheckedChange={(checked) =>
                            onHighContrastChange(checked === true)
                          }
                          aria-label={t("appearance.high_contrast", {
                            defaultValue: "High Contrast",
                          })}
                        />
                      </label>
                    )}
                    {onReadMarkDelayChange && (
                      <label className="grid min-w-0 gap-1 text-xs text-[var(--um-ink-muted)]">
                        {t("webmail_next.mark_read")}
                        <select
                          value={readMarkDelay}
                          onChange={(e) =>
                            onReadMarkDelayChange(
                              e.target.value as ReadMarkDelay,
                            )
                          }
                          className="h-9 w-full min-w-0 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] px-3 text-sm text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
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
