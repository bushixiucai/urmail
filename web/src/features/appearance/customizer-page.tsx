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
  Calendar,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  FileText,
  Home,
  Laptop,
  LogIn,
  Mail,
  Moon,
  PenSquare,
  RotateCcw,
  Save,
  Send,
  Smartphone,
  Sun,
  Trash2,
  Upload,
  Users,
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
  LOGIN_BG_GRADIENT_PRESETS,
  LOGIN_BG_SOLID_PRESETS,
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
  PreviewView,
  RadiusPreset,
  ReadingPaneLayout,
  SidebarLayout,
  SiteIdentity,
  ThemeOptionsPayload,
  ThemeStyleVariation,
  TopbarLayout,
  ExtMailAccountsStyle,
  ExtAIPanelPosition,
  ExtBannerStyle,
} from "./types";

interface DomainSummary {
  id: number;
  name?: string;
  fqdn?: string;
  display_fqdn?: string;
}

function getDomainLabel(d: DomainSummary): string {
  return d.fqdn || d.display_fqdn || d.name || `#${d.id}`;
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

function InheritanceBadge({
  show,
  inherited,
  onReset,
  inheritedLabel,
  resetLabel,
}: {
  show: boolean;
  inherited: boolean;
  onReset: () => void;
  inheritedLabel: string;
  resetLabel: string;
}) {
  if (!show) return null;
  return inherited ? (
    <Badge variant="secondary" className="text-[11px]">
      {inheritedLabel}
    </Badge>
  ) : (
    <button
      type="button"
      onClick={onReset}
      className="text-[11px] underline text-muted-foreground hover:text-foreground cursor-pointer"
    >
      {resetLabel}
    </button>
  );
}

interface VisualOptionItem<T extends string> {
  value: T;
  label: string;
  preview?: React.ReactNode;
}

function VisualOptionGroup<T extends string>({
  ariaLabel,
  value,
  options,
  onChange,
  columns = 3,
}: {
  ariaLabel: string;
  value: T;
  options: Array<VisualOptionItem<T>>;
  onChange: (next: T) => void;
  columns?: 2 | 3 | 4;
}) {
  const gridCols =
    columns === 2
      ? "grid-cols-2"
      : columns === 4
        ? "grid-cols-4"
        : "grid-cols-3";
  return (
    <div
      role="radiogroup"
      aria-label={ariaLabel}
      className={`grid ${gridCols} gap-1.5`}
    >
      {options.map((opt) => {
        const active = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            role="radio"
            aria-checked={active}
            onClick={() => onChange(opt.value)}
            className={`flex flex-col items-center justify-center gap-1 rounded-md border px-2 py-2 text-[11px] font-medium transition-colors cursor-pointer ${
              active
                ? "border-primary bg-primary/10 text-primary"
                : "border-border bg-background text-muted-foreground hover:bg-muted/50 hover:text-foreground"
            }`}
          >
            {opt.preview}
            <span className="truncate max-w-full">{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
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
  const [previewView, setPreviewView] = useState<PreviewView>("webmail");
  const [previewColorMode, setPreviewColorMode] = useState<"light" | "dark">(
    "light",
  );

  const iframeRef = useRef<HTMLIFrameElement | null>(null);

  const toggleSection = useCallback((id: SectionId) => {
    setOpenSections((prev) => {
      const nextOpen = !prev[id];
      if (id === "login" && nextOpen) {
        setPreviewView("login");
      }
      return { ...prev, [id]: nextOpen };
    });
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

  const styleVariations = useMemo(
    () =>
      selectedTheme?.manifest?.style_variations ??
      settingsRes?.style_variations ??
      [],
    [selectedTheme, settingsRes?.style_variations],
  );

  const tokenBindings = useMemo(
    () =>
      selectedTheme?.manifest?.token_bindings ??
      settingsRes?.token_bindings ??
      undefined,
    [selectedTheme, settingsRes?.token_bindings],
  );

  const previewSnapshot: PreviewFrameSnapshot = useMemo(
    () => ({
      type: "urmail:appearance-preview",
      view: previewView,
      colorMode: previewColorMode,
      viewport: previewViewport,
      themeId: draftThemeId,
      tokens: activeThemeTokens,
      styleVariations,
      tokenBindings,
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
      styleVariations,
      tokenBindings,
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

  useEffect(() => {
    const handleMessage = (event: MessageEvent) => {
      if (
        event.origin === window.location.origin &&
        event.data &&
        typeof event.data === "object" &&
        (event.data as { type?: unknown }).type ===
          "urmail:appearance-preview-ready"
      ) {
        postPreviewSnapshot();
      }
    };
    window.addEventListener("message", handleMessage);
    return () => {
      window.removeEventListener("message", handleMessage);
    };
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

  const updateExtensionLayoutField = <
    K extends keyof NonNullable<ThemeOptionsPayload["extension_layout"]>,
  >(
    key: K,
    value: NonNullable<ThemeOptionsPayload["extension_layout"]>[K],
  ) => {
    setOptionsDraft((prev) => ({
      ...prev,
      extension_layout: {
        ...(prev.extension_layout ?? {}),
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

  const handleResetOptionField = (key: keyof ThemeOptionsPayload) => {
    if (scope !== "domain" || !selectedDomainId) return;
    setOptionsDraft((prev) => {
      const next = { ...prev };
      delete next[key];
      return next;
    });
    setIsDirty(true);
  };

  const handleResetLayoutField = (
    key: keyof NonNullable<ThemeOptionsPayload["layout"]>,
  ) => {
    if (scope !== "domain" || !selectedDomainId) return;
    setOptionsDraft((prev) => {
      const nextLayout = { ...(prev.layout ?? {}) };
      delete nextLayout[key];
      return {
        ...prev,
        layout: nextLayout,
      };
    });
    setIsDirty(true);
  };

  const handleResetExtensionLayoutField = (
    key: keyof NonNullable<ThemeOptionsPayload["extension_layout"]>,
  ) => {
    if (scope !== "domain" || !selectedDomainId) return;
    setOptionsDraft((prev) => {
      const nextExt = { ...(prev.extension_layout ?? {}) };
      delete nextExt[key];
      return {
        ...prev,
        extension_layout: nextExt,
      };
    });
    setIsDirty(true);
  };

  const handleSelectStyleVariation = (variation: ThemeStyleVariation) => {
    setOptionsDraft((prev) => ({
      ...prev,
      ...(variation.default_options
        ? (variation.default_options as Partial<ThemeOptionsPayload>)
        : {}),
      style_variation: variation.id,
    }));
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

  const isOptionInherited = (key: keyof ThemeOptionsPayload): boolean => {
    if (scope !== "domain") return false;
    const val = optionsDraft[key];
    if (val === undefined) return true;
    if (typeof val === "object" && val !== null) {
      return Object.keys(val).length === 0;
    }
    return false;
  };

  const isLayoutInherited = (
    key: keyof NonNullable<ThemeOptionsPayload["layout"]>,
  ): boolean => {
    if (scope !== "domain") return false;
    return optionsDraft.layout?.[key] === undefined;
  };

  const isExtensionLayoutInherited = (
    key: keyof NonNullable<ThemeOptionsPayload["extension_layout"]>,
  ): boolean => {
    if (scope !== "domain") return false;
    return optionsDraft.extension_layout?.[key] === undefined;
  };

  const inheritedLabel = t("appearance.customizer.inherited_from_platform", {
    defaultValue: "Inherited from platform",
  });
  const resetLabel = t("appearance.customizer.reset", {
    defaultValue: "Reset",
  });

  const serverHasDraft = hasAnyDraft(settingsRes);
  const showUnpublishedBadge = isDirty || serverHasDraft;
  const platformBaselineIdentity = settingsRes?.platform_baseline?.identity;

  const loginBg: LoginBackground = effectiveOptions.login_background ?? {
    type: "solid",
    value: "var(--vellum-ground)",
  };

  return (
    <div className="h-screen min-h-0 flex flex-col lg:flex-row overflow-hidden bg-background">
      {/* Left Panel: 380px Control Rail */}
      <div className="w-full lg:w-[380px] shrink-0 lg:h-full flex flex-col border-b lg:border-b-0 lg:border-r bg-background min-h-0">
        {/* Sticky Top Bar */}
        <div
          data-testid="customizer-sticky-topbar"
          className="shrink-0 sticky top-0 z-10 border-b bg-card px-3.5 py-2.5 space-y-2.5"
        >
          <div className="flex items-center justify-between gap-2">
            <Link
              to="/console/appearance/themes"
              className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground transition-colors shrink-0"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              <span>
                {t("appearance.customizer.back_to_themes", {
                  defaultValue: "返回",
                })}
              </span>
            </Link>

            <div className="flex items-center gap-1.5 min-w-0">
              {showUnpublishedBadge ? (
                <Badge variant="warning" className="text-[11px] shrink-0">
                  {t("appearance.customizer.unpublished_changes", {
                    defaultValue: "Unpublished changes",
                  })}
                </Badge>
              ) : (
                <Badge variant="secondary" className="text-[11px] shrink-0">
                  {t("appearance.customizer.up_to_date", {
                    defaultValue: "Published",
                  })}
                </Badge>
              )}
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 px-2.5 text-xs"
                disabled={saving || publishing || loading}
                onClick={() => void handleSaveDraft()}
              >
                <Save className="mr-1 h-3 w-3" />
                {t("appearance.customizer.save_draft", {
                  defaultValue: "Save Draft",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 px-2.5 text-xs"
                disabled={saving || publishing || loading}
                onClick={() => void handlePublishClick()}
              >
                <Send className="mr-1 h-3 w-3" />
                {t("appearance.customizer.publish", {
                  defaultValue: "Publish",
                })}
              </Button>
            </div>
          </div>

          {/* Scope Switcher */}
          <div className="space-y-2">
            <div className="grid grid-cols-2 gap-1.5">
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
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
                className="h-7 text-xs"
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
                  className="h-8 text-xs"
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
                      {getDomainLabel(d)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </div>

          {(showUnpublishedBadge || scope === "domain") && (
            <div className="flex items-center justify-end gap-2">
              {showUnpublishedBadge && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-[11px] text-muted-foreground"
                  disabled={saving || publishing || loading}
                  onClick={() => void handleDiscardDraft()}
                >
                  <Trash2 className="mr-1 h-3 w-3" />
                  {t("appearance.customizer.discard_draft", {
                    defaultValue: "Discard Draft",
                  })}
                </Button>
              )}
              {scope === "domain" && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-[11px] text-muted-foreground"
                  disabled={
                    saving || publishing || loading || !selectedDomainId
                  }
                  onClick={() => void handleResetAllInheritance()}
                >
                  <RotateCcw className="mr-1 h-3 w-3" />
                  {t("appearance.customizer.reset_all_inheritance", {
                    defaultValue: "Reset All Inheritance",
                  })}
                </Button>
              )}
            </div>
          )}
        </div>

        {/* Scrollable Accordion Controls */}
        <div className="flex-1 min-h-0 overflow-y-auto p-3.5 space-y-2.5">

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
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.active_theme", {
                      defaultValue: "Active Theme",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={
                      draftThemeId ===
                      (settingsRes?.platform_baseline?.theme_id ??
                        "builtin-vellum")
                    }
                    onReset={() =>
                      void handleThemeChange(
                        settingsRes?.platform_baseline?.theme_id ??
                          "builtin-vellum",
                      )
                    }
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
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
                        {t(`theme.${theme.id}.name`, {
                          defaultValue: theme.manifest?.name || theme.id,
                        })}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              {styleVariations.length > 0 && (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium">
                      {t("appearance.customizer.style_variation", {
                        defaultValue: "Style Variation",
                      })}
                    </span>
                    <InheritanceBadge
                      show={scope === "domain"}
                      inherited={isOptionInherited("style_variation")}
                      onReset={() => handleResetOptionField("style_variation")}
                      inheritedLabel={inheritedLabel}
                      resetLabel={resetLabel}
                    />
                  </div>
                  <div
                    className="grid grid-cols-2 gap-2"
                    data-testid="style-variations-picker"
                  >
                    {styleVariations.map((variation) => {
                      const activeVarId =
                        effectiveOptions.style_variation ||
                        styleVariations[0]?.id;
                      const isActive = activeVarId === variation.id;
                      const swatches =
                        variation.swatches && variation.swatches.length > 0
                          ? variation.swatches.slice(0, 3)
                          : [
                              variation.tokens?.light?.["--vellum-ground"] ??
                                "var(--background)",
                              variation.tokens?.light?.["--vellum-surface"] ??
                                "var(--card)",
                              variation.tokens?.light?.["--brand-primary"] ??
                                "var(--primary)",
                            ];
                      return (
                        <button
                          key={variation.id}
                          type="button"
                          data-testid={`style-variation-${variation.id}`}
                          onClick={() => handleSelectStyleVariation(variation)}
                          className={`flex flex-col items-start gap-1.5 rounded-md border p-2 text-left transition-colors cursor-pointer ${
                            isActive
                              ? "border-primary bg-primary/10"
                              : "border-border bg-background hover:bg-muted/40"
                          }`}
                        >
                          <div className="flex items-center gap-1">
                            {swatches.map((color, idx) => (
                              <span
                                key={`${variation.id}-sw-${idx}`}
                                className="h-4 w-4 rounded-full border border-border/60"
                                style={{ backgroundColor: color }}
                              />
                            ))}
                          </div>
                          <span className="text-xs font-medium truncate w-full">
                            {selectedTheme
                              ? t(
                                  `theme.${selectedTheme.id}.style.${variation.id}`,
                                  {
                                    defaultValue: variation.name,
                                  },
                                )
                              : variation.name}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.color_mode_default", {
                      defaultValue: "Default Color Mode",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("color_mode_default")}
                    onReset={() => handleResetOptionField("color_mode_default")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.color_mode_default", {
                    defaultValue: "Default Color Mode",
                  })}
                  value={effectiveOptions.color_mode_default ?? "light"}
                  onChange={(val) =>
                    updateOptionsField(
                      "color_mode_default",
                      val as ColorModeDefault,
                    )
                  }
                  options={[
                    {
                      value: "light",
                      label: t("appearance.customizer.color_mode_light", {
                        defaultValue: "Light",
                      }),
                      preview: <Sun className="h-3.5 w-3.5" />,
                    },
                    {
                      value: "dark",
                      label: t("appearance.customizer.color_mode_dark", {
                        defaultValue: "Dark",
                      }),
                      preview: <Moon className="h-3.5 w-3.5" />,
                    },
                    {
                      value: "system",
                      label: t("appearance.customizer.color_mode_system", {
                        defaultValue: "System",
                      }),
                      preview: <Laptop className="h-3.5 w-3.5" />,
                    },
                  ]}
                />
              </div>

              <div className="flex items-center justify-between rounded-md border p-2.5">
                <div className="flex items-center gap-2 min-w-0">
                  <span className="text-xs font-medium">
                    {t("appearance.customizer.color_mode_locked", {
                      defaultValue: "Lock Color Mode",
                    })}
                  </span>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("color_mode_locked")}
                    onReset={() => handleResetOptionField("color_mode_locked")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <Switch
                  checked={Boolean(effectiveOptions.color_mode_locked)}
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
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.radius", {
                      defaultValue: "Corner Radius",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("radius")}
                    onReset={() => handleResetOptionField("radius")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.radius", {
                    defaultValue: "Corner Radius",
                  })}
                  value={effectiveOptions.radius ?? "standard"}
                  onChange={(val) =>
                    updateOptionsField("radius", val as RadiusPreset)
                  }
                  options={[
                    {
                      value: "sharp",
                      label: t("appearance.customizer.opt_radius_sharp", {
                        defaultValue: "Sharp",
                      }),
                      preview: (
                        <span className="h-3.5 w-5 border border-current rounded-none" />
                      ),
                    },
                    {
                      value: "standard",
                      label: t("appearance.customizer.opt_radius_standard", {
                        defaultValue: "Standard",
                      }),
                      preview: (
                        <span className="h-3.5 w-5 border border-current rounded" />
                      ),
                    },
                    {
                      value: "rounded",
                      label: t("appearance.customizer.opt_radius_rounded", {
                        defaultValue: "Rounded",
                      }),
                      preview: (
                        <span className="h-3.5 w-5 border border-current rounded-full" />
                      ),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.font_stack", {
                      defaultValue: "Font Stack",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("font_stack")}
                    onReset={() => handleResetOptionField("font_stack")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.font_stack", {
                    defaultValue: "Font Stack",
                  })}
                  value={effectiveOptions.font_stack ?? "system"}
                  onChange={(val) =>
                    updateOptionsField("font_stack", val as FontStackPreset)
                  }
                  options={[
                    {
                      value: "system",
                      label: t("appearance.customizer.opt_font_system", {
                        defaultValue: "System",
                      }),
                      preview: <span className="text-xs font-sans">Aa</span>,
                    },
                    {
                      value: "sans",
                      label: t("appearance.customizer.opt_font_sans", {
                        defaultValue: "Sans",
                      }),
                      preview: <span className="text-xs font-sans">Ag</span>,
                    },
                    {
                      value: "serif",
                      label: t("appearance.customizer.opt_font_serif", {
                        defaultValue: "Serif",
                      }),
                      preview: <span className="text-xs font-serif">Aa</span>,
                    },
                    {
                      value: "cjk",
                      label: t("appearance.customizer.opt_font_cjk", {
                        defaultValue: "CJK",
                      }),
                      preview: <span className="text-xs">汉</span>,
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.density_default", {
                      defaultValue: "Default Density",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("density_default")}
                    onReset={() => handleResetOptionField("density_default")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.density_default", {
                    defaultValue: "Default Density",
                  })}
                  value={effectiveOptions.density_default ?? "comfortable"}
                  onChange={(val) =>
                    updateOptionsField("density_default", val as DensityDefault)
                  }
                  options={[
                    {
                      value: "compact",
                      label: t("appearance.customizer.opt_density_compact", {
                        defaultValue: "Compact",
                      }),
                    },
                    {
                      value: "comfortable",
                      label: t(
                        "appearance.customizer.opt_density_comfortable",
                        {
                          defaultValue: "Comfortable",
                        },
                      ),
                    },
                    {
                      value: "list_only",
                      label: t("appearance.customizer.opt_density_list_only", {
                        defaultValue: "List Only",
                      }),
                    },
                  ]}
                />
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
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.layout_sidebar", {
                      defaultValue: "Sidebar",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isLayoutInherited("sidebar")}
                    onReset={() => handleResetLayoutField("sidebar")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.layout_sidebar", {
                    defaultValue: "Sidebar",
                  })}
                  value={effectiveOptions.layout?.sidebar ?? "full"}
                  onChange={(val) =>
                    updateLayoutField("sidebar", val as SidebarLayout)
                  }
                  options={[
                    {
                      value: "full",
                      label: t("appearance.customizer.opt_sidebar_full", {
                        defaultValue: "Full",
                      }),
                    },
                    {
                      value: "rail",
                      label: t("appearance.customizer.opt_sidebar_rail", {
                        defaultValue: "Rail",
                      }),
                    },
                    {
                      value: "floating",
                      label: t("appearance.customizer.opt_sidebar_floating", {
                        defaultValue: "Floating",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.layout_list_row", {
                      defaultValue: "List Row",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isLayoutInherited("list_row")}
                    onReset={() => handleResetLayoutField("list_row")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.layout_list_row", {
                    defaultValue: "List Row",
                  })}
                  value={effectiveOptions.layout?.list_row ?? "two_line"}
                  onChange={(val) =>
                    updateLayoutField("list_row", val as ListRowLayout)
                  }
                  options={[
                    {
                      value: "compact",
                      label: t("appearance.customizer.opt_list_compact", {
                        defaultValue: "Compact",
                      }),
                    },
                    {
                      value: "two_line",
                      label: t("appearance.customizer.opt_list_two_line", {
                        defaultValue: "Two Line",
                      }),
                    },
                    {
                      value: "card",
                      label: t("appearance.customizer.opt_list_card", {
                        defaultValue: "Card",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.layout_reading_pane", {
                      defaultValue: "Reading Pane",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isLayoutInherited("reading_pane")}
                    onReset={() => handleResetLayoutField("reading_pane")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.layout_reading_pane", {
                    defaultValue: "Reading Pane",
                  })}
                  value={effectiveOptions.layout?.reading_pane ?? "flat"}
                  onChange={(val) =>
                    updateLayoutField("reading_pane", val as ReadingPaneLayout)
                  }
                  options={[
                    {
                      value: "flat",
                      label: t("appearance.customizer.opt_pane_flat", {
                        defaultValue: "Flat",
                      }),
                    },
                    {
                      value: "card",
                      label: t("appearance.customizer.opt_pane_card", {
                        defaultValue: "Card",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.layout_compose", {
                      defaultValue: "Compose",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isLayoutInherited("compose")}
                    onReset={() => handleResetLayoutField("compose")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.layout_compose", {
                    defaultValue: "Compose",
                  })}
                  value={effectiveOptions.layout?.compose ?? "dock"}
                  onChange={(val) =>
                    updateLayoutField("compose", val as ComposeLayout)
                  }
                  options={[
                    {
                      value: "dock",
                      label: t("appearance.customizer.opt_compose_dock", {
                        defaultValue: "Dock",
                      }),
                    },
                    {
                      value: "modal",
                      label: t("appearance.customizer.opt_compose_modal", {
                        defaultValue: "Modal",
                      }),
                    },
                    {
                      value: "fullscreen",
                      label: t("appearance.customizer.opt_compose_fullscreen", {
                        defaultValue: "Fullscreen",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.layout_topbar", {
                      defaultValue: "Topbar",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isLayoutInherited("topbar")}
                    onReset={() => handleResetLayoutField("topbar")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.layout_topbar", {
                    defaultValue: "Topbar",
                  })}
                  value={effectiveOptions.layout?.topbar ?? "standalone"}
                  onChange={(val) =>
                    updateLayoutField("topbar", val as TopbarLayout)
                  }
                  options={[
                    {
                      value: "standalone",
                      label: t("appearance.customizer.opt_topbar_standalone", {
                        defaultValue: "Standalone",
                      }),
                    },
                    {
                      value: "merged",
                      label: t("appearance.customizer.opt_topbar_merged", {
                        defaultValue: "Merged",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5 pt-2 border-t">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.ext_mail_accounts_style", {
                      defaultValue: "External Mail Accounts",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isExtensionLayoutInherited("mail_accounts_style")}
                    onReset={() =>
                      handleResetExtensionLayoutField("mail_accounts_style")
                    }
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.ext_mail_accounts_style", {
                    defaultValue: "External Mail Accounts",
                  })}
                  value={
                    effectiveOptions.extension_layout?.mail_accounts_style ??
                    "tree"
                  }
                  onChange={(val) =>
                    updateExtensionLayoutField(
                      "mail_accounts_style",
                      val as ExtMailAccountsStyle,
                    )
                  }
                  options={[
                    {
                      value: "tree",
                      label: t("appearance.customizer.opt_ext_accounts_tree", {
                        defaultValue: "Folder Tree",
                      }),
                    },
                    {
                      value: "switcher",
                      label: t(
                        "appearance.customizer.opt_ext_accounts_switcher",
                        {
                          defaultValue: "Switcher",
                        },
                      ),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.ext_ai_panel_position", {
                      defaultValue: "AI Assistant Panel",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isExtensionLayoutInherited("ai_panel_position")}
                    onReset={() =>
                      handleResetExtensionLayoutField("ai_panel_position")
                    }
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.ext_ai_panel_position", {
                    defaultValue: "AI Assistant Panel",
                  })}
                  value={
                    effectiveOptions.extension_layout?.ai_panel_position ??
                    "sidebar"
                  }
                  onChange={(val) =>
                    updateExtensionLayoutField(
                      "ai_panel_position",
                      val as ExtAIPanelPosition,
                    )
                  }
                  options={[
                    {
                      value: "sidebar",
                      label: t("appearance.customizer.opt_ext_ai_sidebar", {
                        defaultValue: "Sidebar",
                      }),
                    },
                    {
                      value: "drawer",
                      label: t("appearance.customizer.opt_ext_ai_drawer", {
                        defaultValue: "Drawer",
                      }),
                    },
                  ]}
                />
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.ext_banner_style", {
                      defaultValue: "Plugin Banner Style",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isExtensionLayoutInherited("banner_style")}
                    onReset={() =>
                      handleResetExtensionLayoutField("banner_style")
                    }
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  columns={2}
                  ariaLabel={t("appearance.customizer.ext_banner_style", {
                    defaultValue: "Plugin Banner Style",
                  })}
                  value={
                    effectiveOptions.extension_layout?.banner_style ?? "inline"
                  }
                  onChange={(val) =>
                    updateExtensionLayoutField(
                      "banner_style",
                      val as ExtBannerStyle,
                    )
                  }
                  options={[
                    {
                      value: "inline",
                      label: t("appearance.customizer.opt_ext_banner_inline", {
                        defaultValue: "Inline",
                      }),
                    },
                    {
                      value: "card",
                      label: t("appearance.customizer.opt_ext_banner_card", {
                        defaultValue: "Card",
                      }),
                    },
                  ]}
                />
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
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.login_bg_type", {
                      defaultValue: "Background Type",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("login_background")}
                    onReset={() => handleResetOptionField("login_background")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <VisualOptionGroup
                  ariaLabel={t("appearance.customizer.login_bg_type", {
                    defaultValue: "Background Type",
                  })}
                  value={loginBg.type ?? "solid"}
                  onChange={(val) =>
                    updateOptionsField("login_background", {
                      ...loginBg,
                      type: val as "solid" | "gradient" | "image",
                    })
                  }
                  options={[
                    {
                      value: "solid",
                      label: t("appearance.customizer.opt_bg_solid", {
                        defaultValue: "Solid",
                      }),
                    },
                    {
                      value: "gradient",
                      label: t("appearance.customizer.opt_bg_gradient", {
                        defaultValue: "Gradient",
                      }),
                    },
                    {
                      value: "image",
                      label: t("appearance.customizer.opt_bg_image", {
                        defaultValue: "Image",
                      }),
                    },
                  ]}
                />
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
                <div className="space-y-2">
                  <div className="space-y-1">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {t("appearance.customizer.login_bg_presets", {
                        defaultValue: "预设配色",
                      })}
                    </span>
                    <div className="grid grid-cols-4 gap-1.5">
                      {(loginBg.type === "gradient"
                        ? LOGIN_BG_GRADIENT_PRESETS
                        : LOGIN_BG_SOLID_PRESETS
                      ).map((preset) => {
                        const selected = loginBg.value === preset.value;
                        return (
                          <button
                            key={preset.id}
                            type="button"
                            onClick={() =>
                              updateOptionsField("login_background", {
                                type: preset.type,
                                value: preset.value,
                              })
                            }
                            className={`flex flex-col items-center gap-1 rounded-md border p-1.5 text-[10px] transition-colors cursor-pointer ${
                              selected
                                ? "border-primary ring-1 ring-primary"
                                : "border-border hover:border-foreground/40"
                            }`}
                          >
                            <span
                              className="h-5 w-full rounded border border-border/40"
                              style={
                                preset.type === "gradient"
                                  ? { backgroundImage: preset.value }
                                  : { backgroundColor: preset.value }
                              }
                            />
                            <span className="truncate w-full text-center">
                              {t(preset.labelKey, {
                                defaultValue: preset.defaultLabel,
                              })}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  </div>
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
                </div>
              )}

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label className="text-xs font-medium">
                    {t("appearance.customizer.login_tagline_zh", {
                      defaultValue: "Login Tagline (zh-CN)",
                    })}
                  </label>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={isOptionInherited("login_tagline")}
                    onReset={() => handleResetOptionField("login_tagline")}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
                <Input
                  value={optionsDraft.login_tagline?.["zh-CN"] ?? ""}
                  placeholder={
                    scope === "domain"
                      ? effectiveOptions.login_tagline?.["zh-CN"] || ""
                      : ""
                  }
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
                  placeholder={
                    scope === "domain"
                      ? effectiveOptions.login_tagline?.en || ""
                      : ""
                  }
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
                {scope === "domain" && (
                  <div className="flex justify-end">
                    <InheritanceBadge
                      show
                      inherited={isOptionInherited("custom")}
                      onReset={() => handleResetOptionField("custom")}
                      inheritedLabel={inheritedLabel}
                      resetLabel={resetLabel}
                    />
                  </div>
                )}
                <JsonSchemaForm
                  schema={selectedTheme.manifest.config_schema}
                  value={effectiveOptions.custom ?? {}}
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
                <div className="flex items-center gap-2 min-w-0">
                  <span className="text-xs font-medium">
                    {t("appearance.customizer.user_choice_enabled", {
                      defaultValue: "Allow users to choose skin",
                    })}
                  </span>
                  <InheritanceBadge
                    show={scope === "domain"}
                    inherited={
                      userChoiceEnabled ===
                        Boolean(
                          settingsRes?.platform_baseline?.user_choice_enabled,
                        ) &&
                      JSON.stringify(userChoiceThemeIds) ===
                        JSON.stringify(
                          settingsRes?.platform_baseline
                            ?.user_choice_theme_ids ?? [],
                        )
                    }
                    onReset={() => {
                      setUserChoiceEnabled(
                        Boolean(
                          settingsRes?.platform_baseline?.user_choice_enabled,
                        ),
                      );
                      setUserChoiceThemeIds(
                        settingsRes?.platform_baseline
                          ?.user_choice_theme_ids ?? [],
                      );
                      setIsDirty(true);
                    }}
                    inheritedLabel={inheritedLabel}
                    resetLabel={resetLabel}
                  />
                </div>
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
                      defaultValue: "Allowed Themes",
                    })}
                  </div>
                  {themes.map((themeItem) => {
                    const checked = userChoiceThemeIds.includes(themeItem.id);
                    return (
                      <label
                        key={themeItem.id}
                        className="flex items-center gap-2 text-xs cursor-pointer"
                      >
                        <Checkbox
                          checked={checked}
                          onCheckedChange={(next) => {
                            const enabled = Boolean(next);
                            setUserChoiceThemeIds((prev) =>
                              enabled
                                ? Array.from(new Set([...prev, themeItem.id]))
                                : prev.filter((id) => id !== themeItem.id),
                            );
                            setIsDirty(true);
                          }}
                        />
                        <span>
                          {t(`theme.${themeItem.id}.name`, {
                            defaultValue:
                              themeItem.manifest?.name || themeItem.id,
                          })}
                        </span>
                      </label>
                    );
                  })}
                </div>
              )}
            </AccordionSection>
          </div>
        </div>
      </div>

      {/* Right Panel: Live Preview */}
      <div className="flex-1 min-h-0 min-w-0 flex flex-col overflow-hidden">
          <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b bg-card px-4 py-2">
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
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
                className="h-7 text-xs"
                variant={previewViewport === "mobile" ? "default" : "outline"}
                onClick={() => setPreviewViewport("mobile")}
              >
                <Smartphone className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_mobile", {
                  defaultValue: "Mobile",
                })}
              </Button>
            </div>

            <div className="flex flex-wrap items-center gap-1">
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "home" ? "default" : "outline"}
                onClick={() => setPreviewView("home")}
              >
                <Home className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_home", {
                  defaultValue: "首页",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={
                  previewView === "webmail" || previewView === "mail"
                    ? "default"
                    : "outline"
                }
                onClick={() => setPreviewView("mail")}
              >
                <Mail className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_mail", {
                  defaultValue: "邮件",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "compose" ? "default" : "outline"}
                onClick={() => setPreviewView("compose")}
              >
                <PenSquare className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_compose", {
                  defaultValue: "写信",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "calendar" ? "default" : "outline"}
                onClick={() => setPreviewView("calendar")}
              >
                <Calendar className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_calendar", {
                  defaultValue: "日历",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "tasks" ? "default" : "outline"}
                onClick={() => setPreviewView("tasks")}
              >
                <CheckSquare className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_tasks", {
                  defaultValue: "任务",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "notes" ? "default" : "outline"}
                onClick={() => setPreviewView("notes")}
              >
                <FileText className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_notes", {
                  defaultValue: "笔记",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "contacts" ? "default" : "outline"}
                onClick={() => setPreviewView("contacts")}
              >
                <Users className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_contacts", {
                  defaultValue: "通讯录",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
                variant={previewView === "login" ? "default" : "outline"}
                onClick={() => setPreviewView("login")}
              >
                <LogIn className="mr-1.5 h-3.5 w-3.5" />
                {t("appearance.customizer.preview_login", {
                  defaultValue: "登录",
                })}
              </Button>
            </div>

            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                className="h-7 text-xs"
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
                className="h-7 text-xs"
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
  );
}
