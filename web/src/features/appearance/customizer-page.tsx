import {
  ChangeEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router-dom";
import {
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Laptop,
  LogIn,
  Moon,
  RotateCcw,
  Save,
  Send,
  Smartphone,
  Sun,
  Trash2,
  Upload,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import {
  useConsoleBreadcrumb,
  useConsoleFullBleed,
  useOptionalConsoleDomain,
} from "@/app/console-context";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { useToast } from "@/components/ui/toast";
import { JsonSchemaForm } from "@/features/openplatform/json-schema-form";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  discardAppearanceDraft,
  getAppearanceSettings,
  listAppearanceThemes,
  publishAppearance,
  resetDomainInheritance,
  saveAppearanceDraft,
  uploadAppearanceAsset,
} from "./api";
import {
  DEFAULT_PRIMARY_COLOR_DARK,
  DEFAULT_PRIMARY_COLOR_LIGHT,
  type AppearanceScope,
  AppearanceSettingsRecord,
  AppearanceSettingsResponse,
  AppearanceThemeSummary,
  ColorModeDefault,
  ComposeLayout,
  DensityDefault,
  FontStackPreset,
  ListRowLayout,
  LoginBackground,
  PreviewFrameSnapshot,
  RadiusPreset,
  ReadingPaneLayout,
  SidebarLayout,
  SiteIdentity,
  ThemeOptionsPayload,
  TopbarLayout,
} from "./types";

interface DomainSummary {
  id: number;
  name: string;
}

type SectionId =
  | "identity"
  | "theme"
  | "typography"
  | "layout"
  | "login"
  | "custom"
  | "user_choice";

function hasAnyDraft(res: AppearanceSettingsResponse | null): boolean {
  if (!res) return false;
  const { settings, theme_options } = res;
  if (
    settings.draft_theme_id &&
    settings.draft_theme_id !== settings.theme_id
  ) {
    return true;
  }
  if (
    settings.identity_draft &&
    Object.keys(settings.identity_draft).length > 0
  ) {
    return true;
  }
  if (
    theme_options.options_draft &&
    Object.keys(theme_options.options_draft).length > 0
  ) {
    return true;
  }
  return false;
}

function mergeIdentity(
  base?: SiteIdentity | null,
  override?: SiteIdentity | null,
): SiteIdentity {
  const result: SiteIdentity = { ...(base ?? {}) };
  if (!override) return result;
  for (const [key, val] of Object.entries(override) as Array<
    [keyof SiteIdentity, string | undefined]
  >) {
    if (val !== undefined && val !== "") {
      result[key] = val;
    }
  }
  return result;
}

function mergeOptions(
  base?: ThemeOptionsPayload | null,
  override?: ThemeOptionsPayload | null,
): ThemeOptionsPayload {
  const b = base ?? {};
  const o = override ?? {};
  return {
    ...b,
    ...o,
    layout: {
      ...(b.layout ?? {}),
      ...(o.layout ?? {}),
    },
    login_background: o.login_background ?? b.login_background,
    login_tagline: {
      ...(b.login_tagline ?? {}),
      ...(o.login_tagline ?? {}),
    },
    custom: {
      ...(b.custom ?? {}),
      ...(o.custom ?? {}),
    },
  };
}

interface AccordionSectionProps {
  id: SectionId;
  title: string;
  isOpen: boolean;
  onToggle: (id: SectionId) => void;
  children: React.ReactNode;
}

function AccordionSection({
  id,
  title,
  isOpen,
  onToggle,
  children,
}: AccordionSectionProps) {
  return (
    <div className="rounded-lg border bg-card">
      <button
        type="button"
        onClick={() => onToggle(id)}
        aria-expanded={isOpen}
        className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-medium hover:bg-muted/40 transition-colors cursor-pointer"
      >
        <span>{title}</span>
        {isOpen ? (
          <ChevronDown className="h-4 w-4 text-muted-foreground" />
        ) : (
          <ChevronRight className="h-4 w-4 text-muted-foreground" />
        )}
      </button>
      {isOpen && (
        <div className="border-t px-4 py-3.5 space-y-3.5">{children}</div>
      )}
    </div>
  );
}

export function CustomizerPage() {
  const { t } = useTranslation();
  const { toast } = useToast();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;
  const { isSuperAdmin, domainScope, allowedDomainIds } = useAuth();
  const consoleDomain = useOptionalConsoleDomain();
  useConsoleFullBleed(true);
  useConsoleBreadcrumb(
    t("nav.appearance_customize", { defaultValue: "自定义外观" }),
  );

  const canManagePlatform = isSuperAdmin || domainScope === "all";
  const userOverrodeScopeRef = useRef(false);
  const [searchParams] = useSearchParams();
  const themeQueryParam = searchParams.get("theme")?.trim() || "";

  const [scope, setScope] = useState<AppearanceScope>(() => {
    if (consoleDomain?.selectedDomainId) return "domain";
    return canManagePlatform ? "platform" : "domain";
  });
  const [domains, setDomains] = useState<DomainSummary[]>([]);
  const [selectedDomainId, setSelectedDomainId] = useState<number | null>(
    () => consoleDomain?.selectedDomainId ?? null,
  );

  useEffect(() => {
    if (userOverrodeScopeRef.current) return;
    if (consoleDomain?.selectedDomainId) {
      setScope("domain");
      setSelectedDomainId(consoleDomain.selectedDomainId);
    }
  }, [consoleDomain?.selectedDomainId]);

  const [themes, setThemes] = useState<AppearanceThemeSummary[]>([]);
  const [settingsRes, setSettingsRes] =
    useState<AppearanceSettingsResponse | null>(null);

  const [draftThemeId, setDraftThemeId] = useState<string>(
    themeQueryParam || "builtin-vellum",
  );
  const [themeTokensById, setThemeTokensById] = useState<
    Record<string, Record<string, unknown>>
  >({});
  const [identityDraft, setIdentityDraft] = useState<SiteIdentity>({});
  const [optionsDraft, setOptionsDraft] = useState<ThemeOptionsPayload>({});
  const [userChoiceEnabled, setUserChoiceEnabled] = useState<boolean>(false);
  const [userChoiceThemeIds, setUserChoiceThemeIds] = useState<string[]>([]);

  const [isDirty, setIsDirty] = useState(false);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [uploadingField, setUploadingField] = useState<string | null>(null);
  const [stepUpOpen, setStepUpOpen] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [openSections, setOpenSections] = useState<Record<SectionId, boolean>>({
    identity: true,
    theme: true,
    typography: false,
    layout: false,
    login: false,
    custom: false,
    user_choice: false,
  });

  // Preview toolbar state
  const [previewViewport, setPreviewViewport] = useState<"desktop" | "mobile">(
    "desktop",
  );
  const [previewView, setPreviewView] = useState<"webmail" | "login">(
    "webmail",
  );
  const [previewColorMode, setPreviewColorMode] = useState<"light" | "dark">(
    "light",
  );

  const iframeRef = useRef<HTMLIFrameElement | null>(null);

  const toggleSection = useCallback((id: SectionId) => {
    setOpenSections((prev) => ({ ...prev, [id]: !prev[id] }));
  }, []);

  // Fetch domains & themes on mount
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const [themesData, domainsData] = await Promise.all([
          listAppearanceThemes(),
          request<{ domains: DomainSummary[] }>(
            "/api/v1/domains?page_size=100",
            {
              cache: "no-store",
            },
          ),
        ]);
        if (cancelled) return;
        setThemes(themesData.themes ?? []);
        const rawDomains = domainsData.domains ?? [];
        const filteredDomains =
          domainScope === "selected"
            ? rawDomains.filter((d) => allowedDomainIds.includes(d.id))
            : rawDomains;
        setDomains(filteredDomains);
        if (!canManagePlatform && filteredDomains.length > 0) {
          setSelectedDomainId((prev) => prev ?? filteredDomains[0].id);
        }
      } catch (err) {
        if (!cancelled) {
          setLoadError(errorMessageRef.current(err));
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [allowedDomainIds, canManagePlatform, domainScope]);

  const loadSettings = useCallback(
    async (targetScope: AppearanceScope, domainId: number | null) => {
      if (targetScope === "domain" && !domainId) {
        setLoading(false);
        return;
      }
      setLoading(true);
      setLoadError(null);
      try {
        const res = await getAppearanceSettings(
          targetScope,
          domainId,
          themeQueryParam || undefined,
        );
        setSettingsRes(res);
        const serverThemeId =
          res.settings.draft_theme_id ||
          res.settings.theme_id ||
          res.effective.theme_id ||
          "builtin-vellum";
        const activeThemeId = themeQueryParam || serverThemeId;
        setDraftThemeId(activeThemeId);
        setIdentityDraft(
          res.settings.identity_draft ?? res.settings.identity ?? {},
        );
        setOptionsDraft(
          res.theme_options.options_draft ?? res.theme_options.options ?? {},
        );
        const loadedTokens = res.tokens ?? res.theme_tokens;
        if (
          loadedTokens &&
          typeof loadedTokens === "object" &&
          !Array.isArray(loadedTokens)
        ) {
          setThemeTokensById((prev) => ({
            ...prev,
            [activeThemeId]: loadedTokens,
          }));
        }
        setUserChoiceEnabled(Boolean(res.settings.user_choice_enabled));
        setUserChoiceThemeIds(res.settings.user_choice_theme_ids ?? []);
        setIsDirty(
          Boolean(themeQueryParam && themeQueryParam !== serverThemeId),
        );
      } catch (err) {
        setLoadError(errorMessageRef.current(err));
      } finally {
        setLoading(false);
      }
    },
    [themeQueryParam],
  );

  useEffect(() => {
    void loadSettings(scope, selectedDomainId);
  }, [loadSettings, scope, selectedDomainId]);

  const selectedTheme = useMemo(
    () => themes.find((item) => item.id === draftThemeId),
    [themes, draftThemeId],
  );

  const inlineThemeTokens = useMemo(() => {
    const raw =
      (selectedTheme as { tokens?: Record<string, unknown> } | undefined)
        ?.tokens ??
      (
        selectedTheme?.manifest as
          { tokens?: Record<string, unknown> } | undefined
      )?.tokens;
    return raw && typeof raw === "object" && !Array.isArray(raw)
      ? raw
      : undefined;
  }, [selectedTheme]);

  const activeThemeTokens = inlineThemeTokens ?? themeTokensById[draftThemeId];

  const handleThemeChange = async (nextThemeId: string) => {
    setDraftThemeId(nextThemeId);
    setIsDirty(true);
    if (scope === "domain" && !selectedDomainId) return;
    try {
      const res = await getAppearanceSettings(
        scope,
        selectedDomainId,
        nextThemeId,
      );
      setOptionsDraft(
        res.theme_options?.options_draft ??
          res.theme_options?.options ??
          res.effective?.options ??
          {},
      );
      setSettingsRes((prev) =>
        prev
          ? {
              ...prev,
              theme_options: res.theme_options,
              platform_options: res.platform_options,
            }
          : res,
      );
      const loadedTokens = res.tokens ?? res.theme_tokens;
      if (
        loadedTokens &&
        typeof loadedTokens === "object" &&
        !Array.isArray(loadedTokens)
      ) {
        setThemeTokensById((prev) => ({
          ...prev,
          [nextThemeId]: loadedTokens,
        }));
      }
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.load_theme_failed", {
          defaultValue: "Failed to load theme options",
        }),
        description: errorMessage(err),
      });
    }
  };

  const skinThemes = useMemo(
    () => themes.filter((item) => item.theme_type === "skin"),
    [themes],
  );

  const effectiveIdentity = useMemo(() => {
    if (scope === "domain") {
      return mergeIdentity(
        settingsRes?.platform_baseline?.identity,
        identityDraft,
      );
    }
    return identityDraft;
  }, [identityDraft, scope, settingsRes]);

  const effectiveOptions = useMemo(() => {
    if (scope === "domain") {
      return mergeOptions(settingsRes?.platform_options?.options, optionsDraft);
    }
    return optionsDraft;
  }, [optionsDraft, scope, settingsRes]);

  const previewSnapshot: PreviewFrameSnapshot = useMemo(
    () => ({
      type: "urmail:appearance-preview",
      view: previewView,
      colorMode: previewColorMode,
      viewport: previewViewport,
      themeId: draftThemeId,
      tokens: activeThemeTokens,
      identity: effectiveIdentity,
      options: effectiveOptions,
    }),
    [
      activeThemeTokens,
      draftThemeId,
      effectiveIdentity,
      effectiveOptions,
      previewColorMode,
      previewView,
      previewViewport,
    ],
  );

  const postPreviewSnapshot = useCallback(() => {
    const win = iframeRef.current?.contentWindow;
    if (!win) return;
    win.postMessage(previewSnapshot, window.location.origin);
  }, [previewSnapshot]);

  useEffect(() => {
    postPreviewSnapshot();
  }, [postPreviewSnapshot]);

  const updateIdentityField = <K extends keyof SiteIdentity>(
    key: K,
    value: SiteIdentity[K],
  ) => {
    setIdentityDraft((prev) => ({ ...prev, [key]: value }));
    setIsDirty(true);
  };

  const updateOptionsField = <K extends keyof ThemeOptionsPayload>(
    key: K,
    value: ThemeOptionsPayload[K],
  ) => {
    setOptionsDraft((prev) => ({ ...prev, [key]: value }));
    setIsDirty(true);
  };

  const updateLayoutField = <
    K extends keyof NonNullable<ThemeOptionsPayload["layout"]>,
  >(
    key: K,
    value: NonNullable<ThemeOptionsPayload["layout"]>[K],
  ) => {
    setOptionsDraft((prev) => ({
      ...prev,
      layout: {
        ...(prev.layout ?? {}),
        [key]: value,
      },
    }));
    setIsDirty(true);
  };

  const handleUploadAsset = async (
    event: ChangeEvent<HTMLInputElement>,
    target: "logo" | "favicon" | "login_bg",
  ) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;

    setUploadingField(target);
    try {
      const uploaded = await uploadAppearanceAsset(file);
      if (target === "logo") {
        setIdentityDraft((prev) => ({
          ...prev,
          logo_asset_sha256: uploaded.sha256,
          logo_url: uploaded.url,
        }));
      } else if (target === "favicon") {
        setIdentityDraft((prev) => ({
          ...prev,
          favicon_asset_sha256: uploaded.sha256,
          favicon_url: uploaded.url,
        }));
      } else {
        setOptionsDraft((prev) => ({
          ...prev,
          login_background: {
            type: "image",
            value: uploaded.url,
            asset_sha256: uploaded.sha256,
          },
        }));
      }
      setIsDirty(true);
      toast({
        variant: "success",
        title: t("appearance.customizer.asset_uploaded", {
          defaultValue: "Asset uploaded",
        }),
      });
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.upload_failed", {
          defaultValue: "Upload failed",
        }),
        description: errorMessage(err),
      });
    } finally {
      setUploadingField(null);
    }
  };

  const handleSaveDraft = async (): Promise<number | undefined> => {
    setSaving(true);
    try {
      const savedRes = await saveAppearanceDraft({
        scope,
        domain_id: scope === "domain" ? selectedDomainId : null,
        theme_id: draftThemeId,
        identity_draft: identityDraft,
        options_draft: optionsDraft,
        user_choice_enabled: userChoiceEnabled,
        user_choice_theme_ids: userChoiceThemeIds,
      });
      const savedSettings =
        savedRes &&
        typeof savedRes === "object" &&
        "settings" in savedRes &&
        savedRes.settings
          ? savedRes.settings
          : (savedRes as unknown as AppearanceSettingsRecord);
      const savedThemeOptions =
        savedRes && typeof savedRes === "object" && "theme_options" in savedRes
          ? savedRes.theme_options
          : undefined;
      setIsDirty(false);
      setSettingsRes((prev) =>
        prev
          ? {
              ...prev,
              settings: savedSettings,
              ...(savedThemeOptions
                ? { theme_options: savedThemeOptions }
                : {}),
            }
          : prev,
      );
      toast({
        variant: "success",
        title: t("appearance.customizer.draft_saved", {
          defaultValue: "Draft saved",
        }),
      });
      return savedSettings.revision;
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.save_failed", {
          defaultValue: "Failed to save draft",
        }),
        description: errorMessage(err),
      });
      return undefined;
    } finally {
      setSaving(false);
    }
  };

  const executePublish = async (
    stepUpToken?: string,
    revisionOverride?: number,
  ) => {
    setPublishing(true);
    try {
      const expectedRevision =
        revisionOverride ?? settingsRes?.settings.revision;
      await publishAppearance({
        scope,
        domain_id: scope === "domain" ? selectedDomainId : null,
        expected_revision: expectedRevision,
        step_up_token: stepUpToken,
      });
      toast({
        variant: "success",
        title: t("appearance.customizer.published", {
          defaultValue: "Appearance published",
        }),
      });
      await loadSettings(scope, selectedDomainId);
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.publish_failed", {
          defaultValue: "Publish failed",
        }),
        description: errorMessage(err),
      });
    } finally {
      setPublishing(false);
    }
  };

  const handlePublishClick = async () => {
    let nextRevision = settingsRes?.settings.revision;
    if (isDirty) {
      const savedRevision = await handleSaveDraft();
      if (savedRevision === undefined) {
        return;
      }
      nextRevision = savedRevision;
    }

    if (selectedTheme?.theme_type === "app") {
      setStepUpOpen(true);
      return;
    }

    await executePublish(undefined, nextRevision);
  };

  const handleDiscardDraft = async () => {
    setSaving(true);
    try {
      await discardAppearanceDraft({
        scope,
        domain_id: scope === "domain" ? selectedDomainId : null,
      });
      toast({
        variant: "success",
        title: t("appearance.customizer.draft_discarded", {
          defaultValue: "Draft discarded",
        }),
      });
      await loadSettings(scope, selectedDomainId);
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.discard_failed", {
          defaultValue: "Failed to discard draft",
        }),
        description: errorMessage(err),
      });
    } finally {
      setSaving(false);
    }
  };

  const handleResetInheritanceField = async (keys: string[]) => {
    if (scope !== "domain" || !selectedDomainId) return;
    setIdentityDraft((prev) => {
      const next = { ...prev };
      for (const k of keys) {
        delete next[k as keyof SiteIdentity];
      }
      return next;
    });
    setIsDirty(true);
  };

  const handleResetAllInheritance = async () => {
    if (scope !== "domain" || !selectedDomainId) return;
    setSaving(true);
    try {
      await resetDomainInheritance({ domain_id: selectedDomainId });
      toast({
        variant: "success",
        title: t("appearance.customizer.inheritance_reset", {
          defaultValue: "Reset to platform defaults",
        }),
      });
      await loadSettings(scope, selectedDomainId);
    } catch (err) {
      toast({
        variant: "destructive",
        title: t("appearance.customizer.reset_failed", {
          defaultValue: "Failed to reset inheritance",
        }),
        description: errorMessage(err),
      });
    } finally {
      setSaving(false);
    }
  };

  const isFieldInherited = (key: keyof SiteIdentity): boolean => {
    if (scope !== "domain") return false;
    const val = identityDraft[key];
    return val === undefined || val === "";
  };

  const serverHasDraft = hasAnyDraft(settingsRes);
  const showUnpublishedBadge = isDirty || serverHasDraft;
  const platformBaselineIdentity = settingsRes?.platform_baseline?.identity;

  const loginBg: LoginBackground = optionsDraft.login_background ?? {
    type: "solid",
    value: "var(--vellum-ground)",
  };

  return (
    <div className="h-full min-h-0 flex flex-col overflow-hidden p-4">
      <div className="flex-1 min-h-0 flex flex-col lg:flex-row gap-4 overflow-y-auto lg:overflow-hidden">
        {/* Left Panel: Controls */}
        <div className="w-full lg:w-[400px] shrink-0 lg:h-full lg:overflow-y-auto space-y-4 pr-1">
          <div className="flex items-center justify-between px-1">
            <Link
              to="/console/appearance/themes"
              className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-foreground transition-colors"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              <span>
                {t("appearance.customizer.back_to_themes", {
                  defaultValue: "返回主题",
                })}
              </span>
            </Link>
          </div>
          {/* Scope Selector */}
          <div className="rounded-lg border bg-card p-4 space-y-3">
            <div className="text-xs font-medium text-muted-foreground">
              {t("appearance.customizer.scope_label", {
                defaultValue: "Configuration Scope",
              })}
            </div>
            <div className="grid grid-cols-2 gap-2">
              <Button
                type="button"
                size="sm"
                variant={scope === "platform" ? "default" : "outline"}
                disabled={!canManagePlatform}
                onClick={() => {
                  userOverrodeScopeRef.current = true;
                  setScope("platform");
                }}
              >
                {t("appearance.customizer.scope_platform", {
                  defaultValue: "Platform Default",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={scope === "domain" ? "default" : "outline"}
                disabled={domains.length === 0}
                onClick={() => {
                  userOverrodeScopeRef.current = true;
                  setScope("domain");
                  if (!selectedDomainId && domains.length > 0) {
                    setSelectedDomainId(domains[0].id);
                  }
                }}
              >
                {t("appearance.customizer.scope_domain", {
                  defaultValue: "Domain Override",
                })}
              </Button>
            </div>
            {scope === "domain" && (
              <Select
                value={selectedDomainId ? String(selectedDomainId) : ""}
                onValueChange={(val) => {
                  userOverrodeScopeRef.current = true;
                  setSelectedDomainId(Number(val));
                }}
              >
                <SelectTrigger
                  aria-label={t("appearance.customizer.select_domain", {
                    defaultValue: "Select domain",
                  })}
                >
                  <SelectValue
                    placeholder={t("appearance.customizer.select_domain", {
                      defaultValue: "Select domain",
                    })}
                  />
                </SelectTrigger>
                <SelectContent>
                  {domains.map((d) => (
                    <SelectItem key={d.id} value={String(d.id)}>
                      {d.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </div>

          {/* Draft Status Bar */}
          <div className="rounded-lg border bg-card p-4 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-medium">
                {t("appearance.customizer.status_title", {
                  defaultValue: "Draft & Publish",
                })}
              </span>
              {showUnpublishedBadge ? (
                <Badge variant="warning">
                  {t("appearance.customizer.unpublished_changes", {
                    defaultValue: "Unpublished changes",
                  })}
                </Badge>
              ) : (
                <Badge variant="secondary">
                  {t("appearance.customizer.up_to_date", {
                    defaultValue: "Published",
                  })}
                </Badge>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={saving || publishing || loading}
                onClick={() => void handleSaveDraft()}
              >
                <Save className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.save_draft", {
                  defaultValue: "Save Draft",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                disabled={saving || publishing || loading}
                onClick={() => void handlePublishClick()}
              >
                <Send className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.publish", {
                  defaultValue: "Publish",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={
                  saving || publishing || loading || !showUnpublishedBadge
                }
                onClick={() => void handleDiscardDraft()}
              >
                <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.discard_draft", {
                  defaultValue: "Discard Draft",
                })}
              </Button>
              {scope === "domain" && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={
                    saving || publishing || loading || !selectedDomainId
                  }
                  onClick={() => void handleResetAllInheritance()}
                >
                  <RotateCcw className="mr-1.5 h-3.5 w-3.5" />
                  {t("appearance.customizer.reset_all_inheritance", {
                    defaultValue: "Reset All Inheritance",
                  })}
                </Button>
              )}
            </div>
          </div>

          {loadError && (
            <div className="rounded-lg border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive">
              {loadError}
            </div>
          )}

          {/* Accordion Sections */}
          <div className="space-y-2.5">
            {/* 1. Site Identity */}
            <AccordionSection
              id="identity"
              title={t("appearance.customizer.section.identity", {
                defaultValue: "Site Identity",
              })}
              isOpen={openSections.identity}
              onToggle={toggleSection}
            >
              {/* site_name */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label
                    htmlFor="appearance-site-name"
                    className="text-xs font-medium"
                  >
                    {t("appearance.customizer.site_name", {
                      defaultValue: "Site Name",
                    })}
                  </label>
                  {scope === "domain" &&
                    (isFieldInherited("site_name") ? (
                      <Badge variant="secondary" className="text-[11px]">
                        {t("appearance.customizer.inherited_from_platform", {
                          defaultValue: "Inherited from platform",
                        })}
                      </Badge>
                    ) : (
                      <button
                        type="button"
                        onClick={() =>
                          void handleResetInheritanceField(["site_name"])
                        }
                        className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
                      >
                        {t("appearance.customizer.reset", {
                          defaultValue: "Reset",
                        })}
                      </button>
                    ))}
                </div>
                <Input
                  id="appearance-site-name"
                  value={identityDraft.site_name ?? ""}
                  placeholder={
                    scope === "domain"
                      ? platformBaselineIdentity?.site_name || "urMail"
                      : "urMail"
                  }
                  onChange={(e) =>
                    updateIdentityField("site_name", e.target.value)
                  }
                />
              </div>

              {/* primary_color_light */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label
                    htmlFor="appearance-primary-light"
                    className="text-xs font-medium"
                  >
                    {t("appearance.customizer.primary_color_light", {
                      defaultValue: "Primary Color (Light)",
                    })}
                  </label>
                  {scope === "domain" &&
                    (isFieldInherited("primary_color_light") ? (
                      <Badge variant="secondary" className="text-[11px]">
                        {t("appearance.customizer.inherited_from_platform", {
                          defaultValue: "Inherited from platform",
                        })}
                      </Badge>
                    ) : (
                      <button
                        type="button"
                        onClick={() =>
                          void handleResetInheritanceField([
                            "primary_color_light",
                          ])
                        }
                        className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
                      >
                        {t("appearance.customizer.reset", {
                          defaultValue: "Reset",
                        })}
                      </button>
                    ))}
                </div>
                <div className="flex items-center gap-2">
                  <input
                    type="color"
                    aria-label={t(
                      "appearance.customizer.primary_color_light_picker",
                      {
                        defaultValue: "Pick light primary color",
                      },
                    )}
                    value={
                      identityDraft.primary_color_light ||
                      platformBaselineIdentity?.primary_color_light ||
                      DEFAULT_PRIMARY_COLOR_LIGHT
                    }
                    onChange={(e) =>
                      updateIdentityField("primary_color_light", e.target.value)
                    }
                    className="h-9 w-11 rounded border bg-background p-1 cursor-pointer"
                  />
                  <Input
                    id="appearance-primary-light"
                    value={identityDraft.primary_color_light ?? ""}
                    placeholder={
                      platformBaselineIdentity?.primary_color_light ||
                      DEFAULT_PRIMARY_COLOR_LIGHT
                    }
                    onChange={(e) =>
                      updateIdentityField("primary_color_light", e.target.value)
                    }
                  />
                  {Boolean(identityDraft.primary_color_light) && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-9 px-2 text-xs text-muted-foreground shrink-0"
                      onClick={() =>
                        updateIdentityField("primary_color_light", "")
                      }
                    >
                      {t("appearance.customizer.reset_to_theme_default", {
                        defaultValue: "Reset to theme default",
                      })}
                    </Button>
                  )}
                </div>
              </div>

              {/* primary_color_dark */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label
                    htmlFor="appearance-primary-dark"
                    className="text-xs font-medium"
                  >
                    {t("appearance.customizer.primary_color_dark", {
                      defaultValue: "Primary Color (Dark)",
                    })}
                  </label>
                  {scope === "domain" &&
                    (isFieldInherited("primary_color_dark") ? (
                      <Badge variant="secondary" className="text-[11px]">
                        {t("appearance.customizer.inherited_from_platform", {
                          defaultValue: "Inherited from platform",
                        })}
                      </Badge>
                    ) : (
                      <button
                        type="button"
                        onClick={() =>
                          void handleResetInheritanceField([
                            "primary_color_dark",
                          ])
                        }
                        className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
                      >
                        {t("appearance.customizer.reset", {
                          defaultValue: "Reset",
                        })}
                      </button>
                    ))}
                </div>
                <div className="flex items-center gap-2">
                  <input
                    type="color"
                    aria-label={t(
                      "appearance.customizer.primary_color_dark_picker",
                      {
                        defaultValue: "Pick dark primary color",
                      },
                    )}
                    value={
                      identityDraft.primary_color_dark ||
                      platformBaselineIdentity?.primary_color_dark ||
                      DEFAULT_PRIMARY_COLOR_DARK
                    }
                    onChange={(e) =>
                      updateIdentityField("primary_color_dark", e.target.value)
                    }
                    className="h-9 w-11 rounded border bg-background p-1 cursor-pointer"
                  />
                  <Input
                    id="appearance-primary-dark"
                    value={identityDraft.primary_color_dark ?? ""}
                    placeholder={
                      platformBaselineIdentity?.primary_color_dark ||
                      DEFAULT_PRIMARY_COLOR_DARK
                    }
                    onChange={(e) =>
                      updateIdentityField("primary_color_dark", e.target.value)
                    }
                  />
                  {Boolean(identityDraft.primary_color_dark) && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-9 px-2 text-xs text-muted-foreground shrink-0"
                      onClick={() =>
                        updateIdentityField("primary_color_dark", "")
                      }
                    >
                      {t("appearance.customizer.reset_to_theme_default", {
                        defaultValue: "Reset to theme default",
                      })}
                    </Button>
                  )}
                </div>
              </div>

              {/* Logo upload */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium">
                    {t("appearance.customizer.logo", { defaultValue: "Logo" })}
                  </span>
                  {scope === "domain" &&
                    (isFieldInherited("logo_url") ? (
                      <Badge variant="secondary" className="text-[11px]">
                        {t("appearance.customizer.inherited_from_platform", {
                          defaultValue: "Inherited from platform",
                        })}
                      </Badge>
                    ) : (
                      <button
                        type="button"
                        onClick={() =>
                          void handleResetInheritanceField([
                            "logo_url",
                            "logo_asset_sha256",
                          ])
                        }
                        className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
                      >
                        {t("appearance.customizer.reset", {
                          defaultValue: "Reset",
                        })}
                      </button>
                    ))}
                </div>
                <div className="flex items-center gap-2">
                  {effectiveIdentity.logo_url && (
                    <img
                      src={effectiveIdentity.logo_url}
                      alt="Logo preview"
                      className="h-8 w-8 rounded border object-contain p-0.5"
                    />
                  )}
                  <label className="inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium hover:bg-muted cursor-pointer">
                    <Upload className="h-3.5 w-3.5" />
                    <span>
                      {uploadingField === "logo"
                        ? t("appearance.customizer.uploading", {
                            defaultValue: "Uploading...",
                          })
                        : t("appearance.customizer.upload_logo", {
                            defaultValue: "Upload Logo",
                          })}
                    </span>
                    <input
                      type="file"
                      accept="image/*"
                      className="sr-only"
                      onChange={(e) => void handleUploadAsset(e, "logo")}
                    />
                  </label>
                </div>
              </div>

              {/* Favicon upload */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium">
                    {t("appearance.customizer.favicon", {
                      defaultValue: "Favicon",
                    })}
                  </span>
                  {scope === "domain" &&
                    (isFieldInherited("favicon_url") ? (
                      <Badge variant="secondary" className="text-[11px]">
                        {t("appearance.customizer.inherited_from_platform", {
                          defaultValue: "Inherited from platform",
                        })}
                      </Badge>
                    ) : (
                      <button
                        type="button"
                        onClick={() =>
                          void handleResetInheritanceField([
                            "favicon_url",
                            "favicon_asset_sha256",
                          ])
                        }
                        className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
                      >
                        {t("appearance.customizer.reset", {
                          defaultValue: "Reset",
                        })}
                      </button>
                    ))}
                </div>
                <div className="flex items-center gap-2">
                  {effectiveIdentity.favicon_url && (
                    <img
                      src={effectiveIdentity.favicon_url}
                      alt="Favicon preview"
                      className="h-6 w-6 rounded border object-contain p-0.5"
                    />
                  )}
                  <label className="inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium hover:bg-muted cursor-pointer">
                    <Upload className="h-3.5 w-3.5" />
                    <span>
                      {uploadingField === "favicon"
                        ? t("appearance.customizer.uploading", {
                            defaultValue: "Uploading...",
                          })
                        : t("appearance.customizer.upload_favicon", {
                            defaultValue: "Upload Favicon",
                          })}
                    </span>
                    <input
                      type="file"
                      accept="image/*"
                      className="sr-only"
                      onChange={(e) => void handleUploadAsset(e, "favicon")}
                    />
                  </label>
                </div>
              </div>
            </AccordionSection>

            {/* 2. Theme & Color Mode */}
            <AccordionSection
              id="theme"
              title={t("appearance.customizer.section.theme", {
                defaultValue: "Theme & Color Mode",
              })}
              isOpen={openSections.theme}
              onToggle={toggleSection}
            >
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.active_theme", {
                    defaultValue: "Active Theme",
                  })}
                </label>
                <Select
                  value={draftThemeId}
                  onValueChange={(val) => {
                    void handleThemeChange(val);
                  }}
                >
                  <SelectTrigger
                    aria-label={t("appearance.customizer.active_theme", {
                      defaultValue: "Active Theme",
                    })}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {themes.map((theme) => (
                      <SelectItem key={theme.id} value={theme.id}>
                        {theme.manifest?.name || theme.id} ({theme.theme_type})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.color_mode_default", {
                    defaultValue: "Default Color Mode",
                  })}
                </label>
                <Select
                  value={optionsDraft.color_mode_default ?? "light"}
                  onValueChange={(val) =>
                    updateOptionsField(
                      "color_mode_default",
                      val as ColorModeDefault,
                    )
                  }
                >
                  <SelectTrigger
                    aria-label={t("appearance.customizer.color_mode_default", {
                      defaultValue: "Default Color Mode",
                    })}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="light">
                      {t("appearance.customizer.color_mode_light", {
                        defaultValue: "Light",
                      })}
                    </SelectItem>
                    <SelectItem value="dark">
                      {t("appearance.customizer.color_mode_dark", {
                        defaultValue: "Dark",
                      })}
                    </SelectItem>
                    <SelectItem value="system">
                      {t("appearance.customizer.color_mode_system", {
                        defaultValue: "System",
                      })}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="flex items-center justify-between rounded-md border p-2.5">
                <span className="text-xs font-medium">
                  {t("appearance.customizer.color_mode_locked", {
                    defaultValue: "Lock Color Mode",
                  })}
                </span>
                <Switch
                  checked={Boolean(optionsDraft.color_mode_locked)}
                  onCheckedChange={(checked) =>
                    updateOptionsField("color_mode_locked", checked)
                  }
                />
              </div>
            </AccordionSection>

            {/* 3. Typography & Radius */}
            <AccordionSection
              id="typography"
              title={t("appearance.customizer.section.typography", {
                defaultValue: "Typography & Radius",
              })}
              isOpen={openSections.typography}
              onToggle={toggleSection}
            >
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.radius", {
                    defaultValue: "Corner Radius",
                  })}
                </label>
                <Select
                  value={optionsDraft.radius ?? "standard"}
                  onValueChange={(val) =>
                    updateOptionsField("radius", val as RadiusPreset)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="sharp">
                      {t("appearance.customizer.opt_radius_sharp")}
                    </SelectItem>
                    <SelectItem value="standard">
                      {t("appearance.customizer.opt_radius_standard")}
                    </SelectItem>
                    <SelectItem value="rounded">
                      {t("appearance.customizer.opt_radius_rounded")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.font_stack", {
                    defaultValue: "Font Stack",
                  })}
                </label>
                <Select
                  value={optionsDraft.font_stack ?? "system"}
                  onValueChange={(val) =>
                    updateOptionsField("font_stack", val as FontStackPreset)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="system">
                      {t("appearance.customizer.opt_font_system")}
                    </SelectItem>
                    <SelectItem value="sans">
                      {t("appearance.customizer.opt_font_sans")}
                    </SelectItem>
                    <SelectItem value="serif">
                      {t("appearance.customizer.opt_font_serif")}
                    </SelectItem>
                    <SelectItem value="cjk">
                      {t("appearance.customizer.opt_font_cjk")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.density_default", {
                    defaultValue: "Default Density",
                  })}
                </label>
                <Select
                  value={optionsDraft.density_default ?? "comfortable"}
                  onValueChange={(val) =>
                    updateOptionsField("density_default", val as DensityDefault)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="compact">
                      {t("appearance.customizer.opt_density_compact")}
                    </SelectItem>
                    <SelectItem value="comfortable">
                      {t("appearance.customizer.opt_density_comfortable")}
                    </SelectItem>
                    <SelectItem value="list_only">
                      {t("appearance.customizer.opt_density_list_only")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </AccordionSection>

            {/* 4. Layout Variants */}
            <AccordionSection
              id="layout"
              title={t("appearance.customizer.section.layout", {
                defaultValue: "Layout Variants",
              })}
              isOpen={openSections.layout}
              onToggle={toggleSection}
            >
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.layout_sidebar", {
                    defaultValue: "Sidebar",
                  })}
                </label>
                <Select
                  value={optionsDraft.layout?.sidebar ?? "full"}
                  onValueChange={(val) =>
                    updateLayoutField("sidebar", val as SidebarLayout)
                  }
                >
                  <SelectTrigger
                    aria-label={t("appearance.customizer.layout_sidebar", {
                      defaultValue: "Sidebar",
                    })}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="full">
                      {t("appearance.customizer.opt_sidebar_full")}
                    </SelectItem>
                    <SelectItem value="rail">
                      {t("appearance.customizer.opt_sidebar_rail")}
                    </SelectItem>
                    <SelectItem value="floating">
                      {t("appearance.customizer.opt_sidebar_floating")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.layout_list_row", {
                    defaultValue: "List Row",
                  })}
                </label>
                <Select
                  value={optionsDraft.layout?.list_row ?? "two_line"}
                  onValueChange={(val) =>
                    updateLayoutField("list_row", val as ListRowLayout)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="compact">
                      {t("appearance.customizer.opt_list_compact")}
                    </SelectItem>
                    <SelectItem value="two_line">
                      {t("appearance.customizer.opt_list_two_line")}
                    </SelectItem>
                    <SelectItem value="card">
                      {t("appearance.customizer.opt_list_card")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.layout_reading_pane", {
                    defaultValue: "Reading Pane",
                  })}
                </label>
                <Select
                  value={optionsDraft.layout?.reading_pane ?? "flat"}
                  onValueChange={(val) =>
                    updateLayoutField("reading_pane", val as ReadingPaneLayout)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="flat">
                      {t("appearance.customizer.opt_pane_flat")}
                    </SelectItem>
                    <SelectItem value="card">
                      {t("appearance.customizer.opt_pane_card")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.layout_compose", {
                    defaultValue: "Compose",
                  })}
                </label>
                <Select
                  value={optionsDraft.layout?.compose ?? "dock"}
                  onValueChange={(val) =>
                    updateLayoutField("compose", val as ComposeLayout)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="dock">
                      {t("appearance.customizer.opt_compose_dock")}
                    </SelectItem>
                    <SelectItem value="modal">
                      {t("appearance.customizer.opt_compose_modal")}
                    </SelectItem>
                    <SelectItem value="fullscreen">
                      {t("appearance.customizer.opt_compose_fullscreen")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.layout_topbar", {
                    defaultValue: "Topbar",
                  })}
                </label>
                <Select
                  value={optionsDraft.layout?.topbar ?? "standalone"}
                  onValueChange={(val) =>
                    updateLayoutField("topbar", val as TopbarLayout)
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="standalone">
                      {t("appearance.customizer.opt_topbar_standalone")}
                    </SelectItem>
                    <SelectItem value="merged">
                      {t("appearance.customizer.opt_topbar_merged")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </AccordionSection>

            {/* 5. Login Page */}
            <AccordionSection
              id="login"
              title={t("appearance.customizer.section.login", {
                defaultValue: "Login Page",
              })}
              isOpen={openSections.login}
              onToggle={toggleSection}
            >
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.login_bg_type", {
                    defaultValue: "Background Type",
                  })}
                </label>
                <Select
                  value={loginBg.type ?? "solid"}
                  onValueChange={(val) =>
                    updateOptionsField("login_background", {
                      ...loginBg,
                      type: val as "solid" | "gradient" | "image",
                    })
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="solid">
                      {t("appearance.customizer.opt_bg_solid")}
                    </SelectItem>
                    <SelectItem value="gradient">
                      {t("appearance.customizer.opt_bg_gradient")}
                    </SelectItem>
                    <SelectItem value="image">
                      {t("appearance.customizer.opt_bg_image")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              {loginBg.type === "image" ? (
                <div className="space-y-1.5">
                  <label className="inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium hover:bg-muted cursor-pointer">
                    <Upload className="h-3.5 w-3.5" />
                    <span>
                      {uploadingField === "login_bg"
                        ? t("appearance.customizer.uploading", {
                            defaultValue: "Uploading...",
                          })
                        : t("appearance.customizer.upload_login_bg", {
                            defaultValue: "Upload Background Image",
                          })}
                    </span>
                    <input
                      type="file"
                      accept="image/*"
                      className="sr-only"
                      onChange={(e) => void handleUploadAsset(e, "login_bg")}
                    />
                  </label>
                  {loginBg.value && (
                    <Input
                      value={loginBg.value}
                      onChange={(e) =>
                        updateOptionsField("login_background", {
                          ...loginBg,
                          value: e.target.value,
                        })
                      }
                    />
                  )}
                </div>
              ) : (
                <div className="space-y-1.5">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.login_bg_value", {
                      defaultValue: "Background Value",
                    })}
                  </label>
                  <Input
                    value={loginBg.value ?? ""}
                    placeholder={
                      loginBg.type === "gradient"
                        ? "linear-gradient(135deg, var(--vellum-ground) 0%, var(--vellum-surface-muted) 100%)"
                        : "var(--vellum-ground)"
                    }
                    onChange={(e) =>
                      updateOptionsField("login_background", {
                        ...loginBg,
                        value: e.target.value,
                      })
                    }
                  />
                </div>
              )}

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.login_tagline_zh", {
                    defaultValue: "Login Tagline (zh-CN)",
                  })}
                </label>
                <Input
                  value={optionsDraft.login_tagline?.["zh-CN"] ?? ""}
                  onChange={(e) =>
                    updateOptionsField("login_tagline", {
                      ...(optionsDraft.login_tagline ?? {}),
                      "zh-CN": e.target.value,
                    })
                  }
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("appearance.customizer.login_tagline_en", {
                    defaultValue: "Login Tagline (en)",
                  })}
                </label>
                <Input
                  value={optionsDraft.login_tagline?.en ?? ""}
                  onChange={(e) =>
                    updateOptionsField("login_tagline", {
                      ...(optionsDraft.login_tagline ?? {}),
                      en: e.target.value,
                    })
                  }
                />
              </div>
            </AccordionSection>

            {/* 6. Theme Custom Options */}
            {selectedTheme?.manifest?.config_schema && (
              <AccordionSection
                id="custom"
                title={t("appearance.customizer.section.custom", {
                  defaultValue: "Theme Custom Options",
                })}
                isOpen={openSections.custom}
                onToggle={toggleSection}
              >
                <JsonSchemaForm
                  schema={selectedTheme.manifest.config_schema}
                  value={optionsDraft.custom ?? {}}
                  onChange={(next) => updateOptionsField("custom", next)}
                />
              </AccordionSection>
            )}

            {/* 7. User Self-Selection */}
            <AccordionSection
              id="user_choice"
              title={t("appearance.customizer.section.user_choice", {
                defaultValue: "User Self-Selection",
              })}
              isOpen={openSections.user_choice}
              onToggle={toggleSection}
            >
              <div className="flex items-center justify-between rounded-md border p-2.5">
                <span className="text-xs font-medium">
                  {t("appearance.customizer.user_choice_enabled", {
                    defaultValue: "Allow users to choose skin",
                  })}
                </span>
                <Switch
                  checked={userChoiceEnabled}
                  onCheckedChange={(checked) => {
                    setUserChoiceEnabled(checked);
                    setIsDirty(true);
                  }}
                />
              </div>

              {userChoiceEnabled && (
                <div className="space-y-2">
                  <div className="text-xs font-medium text-muted-foreground">
                    {t("appearance.customizer.user_choice_allowlist", {
                      defaultValue: "Allowed Skin Themes",
                    })}
                  </div>
                  {skinThemes.map((skin) => {
                    const checked = userChoiceThemeIds.includes(skin.id);
                    return (
                      <label
                        key={skin.id}
                        className="flex items-center gap-2 text-xs cursor-pointer"
                      >
                        <Checkbox
                          checked={checked}
                          onCheckedChange={(next) => {
                            const enabled = Boolean(next);
                            setUserChoiceThemeIds((prev) =>
                              enabled
                                ? Array.from(new Set([...prev, skin.id]))
                                : prev.filter((id) => id !== skin.id),
                            );
                            setIsDirty(true);
                          }}
                        />
                        <span>{skin.manifest?.name || skin.id}</span>
                      </label>
                    );
                  })}
                </div>
              )}
            </AccordionSection>
          </div>
        </div>

        {/* Right Panel: Live Preview */}
        <div className="flex-1 min-h-0 min-w-0 rounded-lg border bg-card overflow-hidden flex flex-col">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/30 px-4 py-2.5">
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant={previewViewport === "desktop" ? "default" : "outline"}
                onClick={() => setPreviewViewport("desktop")}
              >
                <Laptop className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_desktop", {
                  defaultValue: "Desktop",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewViewport === "mobile" ? "default" : "outline"}
                onClick={() => setPreviewViewport("mobile")}
              >
                <Smartphone className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_mobile", {
                  defaultValue: "Mobile",
                })}
              </Button>
            </div>

            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant={previewView === "webmail" ? "default" : "outline"}
                onClick={() => setPreviewView("webmail")}
              >
                {t("appearance.customizer.preview_webmail", {
                  defaultValue: "Webmail",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewView === "login" ? "default" : "outline"}
                onClick={() => setPreviewView("login")}
              >
                <LogIn className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_login", {
                  defaultValue: "Login",
                })}
              </Button>
            </div>

            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant={previewColorMode === "light" ? "default" : "outline"}
                onClick={() => setPreviewColorMode("light")}
              >
                <Sun className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_light", {
                  defaultValue: "Light",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewColorMode === "dark" ? "default" : "outline"}
                onClick={() => setPreviewColorMode("dark")}
              >
                <Moon className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_dark", {
                  defaultValue: "Dark",
                })}
              </Button>
            </div>
          </div>

          <div className="flex-1 min-h-0 bg-muted/20 p-3 flex flex-col">
            <iframe
              ref={iframeRef}
              title={t("appearance.customizer.preview_iframe_title", {
                defaultValue: "Appearance Preview",
              })}
              src="/console/appearance/preview-frame"
              onLoad={postPreviewSnapshot}
              className="w-full flex-1 min-h-[480px] lg:min-h-0 rounded-md border bg-background"
            />
          </div>
        </div>
      </div>

      <StepUpDialog
        open={stepUpOpen}
        onOpenChange={setStepUpOpen}
        title={t("appearance.customizer.step_up_title", {
          defaultValue: "Confirm App Theme Publish",
        })}
        description={t("appearance.customizer.step_up_description", {
          defaultValue:
            "Publishing an app theme requires step-up verification.",
        })}
        onVerified={(token) => {
          setStepUpOpen(false);
          void executePublish(token);
        }}
      />
    </div>
  );
}
