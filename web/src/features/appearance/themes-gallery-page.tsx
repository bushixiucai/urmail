import {
  FormEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  Check,
  Eye,
  Info,
  Laptop,
  Moon,
  Palette,
  Paintbrush,
  RefreshCw,
  Smartphone,
  Sun,
  Trash2,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { ApiRequestError, request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { resolveLocalizedExtensionMeta } from "@/lib/extension-meta";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "@/features/openplatform/step-up-dialog";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { getInstallSourceI18nKey } from "@/features/plugins/types";
import {
  deleteTheme,
  discardAppearanceDraft,
  dismissAppearanceMigrationReport,
  getAppearanceSettings,
  inspectThemePackage,
  listAppearanceMigrationReports,
  listAppearanceThemes,
  publishAppearance,
  saveAppearanceDraft,
} from "./api";
import {
  BUILTIN_DEFAULT_THEME_ID,
  isBuiltinDefaultThemeId,
  normalizeThemeId,
} from "./builtin-theme";
import { ThemeDetailDrawer } from "./theme-detail-drawer";
import type {
  AppearanceMigrationReport,
  AppearanceThemeSummary,
  PreviewFrameSnapshot,
  ThemeInspectResult,
} from "./types";

interface DomainOption {
  id: number;
  name?: string;
  fqdn?: string;
  display_fqdn?: string;
}

interface FailedContract {
  kind: string;
  id: string;
  required: string;
  actual: string;
}

type GalleryStepUpTarget =
  | { kind: "upload"; file: File; packageB64?: string }
  | { kind: "delete"; theme: AppearanceThemeSummary; purgeData: boolean };

function encodeArrayBufferToBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  let binary = "";
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const chunk = bytes.subarray(i, i + chunkSize);
    binary += String.fromCharCode(...chunk);
  }
  return btoa(binary);
}

function isBuiltinTheme(theme: AppearanceThemeSummary): boolean {
  return Boolean(theme.is_builtin) || isBuiltinDefaultThemeId(theme.id);
}

function getThemeMeta(
  theme: AppearanceThemeSummary,
  locale: string,
  t: (key: string, options?: { defaultValue?: string }) => string,
) {
  return resolveLocalizedExtensionMeta(
    {
      id: theme.id,
      kind: "theme",
      name: theme.manifest?.name,
      description: theme.manifest?.description,
      readme: theme.manifest?.readme,
      i18n: theme.manifest?.i18n,
    },
    locale,
    t,
  );
}

function getThemeName(
  theme: AppearanceThemeSummary,
  t: (key: string, options?: { defaultValue?: string }) => string,
  locale = "en",
): string {
  return getThemeMeta(theme, locale, t).name;
}

function getCardSwatch(themeId: string): {
  bg: string;
  sidebar: string;
  accent: string;
} {
  let hash = 0;
  for (let i = 0; i < themeId.length; i++) {
    hash = (hash * 31 + themeId.charCodeAt(i)) >>> 0;
  }
  const palettes = [
    {
      bg: "var(--um-ground)",
      sidebar: "var(--um-surface-muted)",
      accent: "var(--brand-primary)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--secondary)",
      accent: "var(--primary)",
    },
    {
      bg: "var(--background)",
      sidebar: "var(--muted)",
      accent: "var(--foreground)",
    },
  ];
  return palettes[hash % palettes.length];
}

export function ThemesGalleryPage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWriteThemes = auth
    ? auth.hasPermission("appearance:write") ||
      auth.hasPermission("plugins:write")
    : true;

  const [themes, setThemes] = useState<AppearanceThemeSummary[]>([]);
  const [domains, setDomains] = useState<DomainOption[]>([]);
  const [assignments, setAssignments] = useState<
    Array<{ scope: string; domain_id?: number | null; theme_id: string }>
  >([]);
  const [migrationReports, setMigrationReports] = useState<
    AppearanceMigrationReport[]
  >([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [imageErrors, setImageErrors] = useState<Record<string, boolean>>({});
  const [activatingId, setActivatingId] = useState<string | null>(null);

  // Detail drawer
  const [detailTheme, setDetailTheme] = useState<AppearanceThemeSummary | null>(
    null,
  );

  // Live preview dialog
  const [previewTheme, setPreviewTheme] =
    useState<AppearanceThemeSummary | null>(null);
  const [previewSnapshot, setPreviewSnapshot] =
    useState<PreviewFrameSnapshot | null>(null);
  const [previewColorMode, setPreviewColorMode] = useState<"light" | "dark">(
    "light",
  );
  const [previewViewport, setPreviewViewport] = useState<"desktop" | "mobile">(
    "desktop",
  );
  const previewIframeRef = useRef<HTMLIFrameElement | null>(null);

  // Upload .urtheme dialog
  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadPackageB64, setUploadPackageB64] = useState<string | null>(null);
  const [uploadDragging, setUploadDragging] = useState(false);
  const [inspecting, setInspecting] = useState(false);
  const [inspectResult, setInspectResult] = useState<ThemeInspectResult | null>(
    null,
  );
  const [inspectError, setInspectError] = useState<string | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadIncompatible, setUploadIncompatible] = useState<{
    message: string;
    failedContracts: FailedContract[];
  } | null>(null);

  // Delete confirmation dialog
  const [deleteTarget, setDeleteTarget] =
    useState<AppearanceThemeSummary | null>(null);
  const [deletePurgeData, setDeletePurgeData] = useState(false);

  // Step-up dialog
  const [stepUpAction, setStepUpAction] = useState<GalleryStepUpTarget | null>(
    null,
  );
  // Used by "activate": the first publish runs without a token and is retried
  // once with a fresh one when the backend answers STEP_UP_REQUIRED.
  const { withStepUp, stepUpDialog: activateStepUpDialog } = useStepUpRetry();

  const loadGallery = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [themesRes, reportsRes, domainsRes] = await Promise.all([
        listAppearanceThemes(),
        listAppearanceMigrationReports().catch(() => ({ reports: [] })),
        request<{ domains?: DomainOption[] }>("/api/v1/domains?page_size=100", {
          cache: "no-store",
        }).catch(() => ({ domains: [] })),
      ]);
      const list = Array.isArray(themesRes?.themes) ? themesRes.themes : [];
      list.sort((a, b) => {
        if (isBuiltinDefaultThemeId(a.id)) return -1;
        if (isBuiltinDefaultThemeId(b.id)) return 1;
        return a.id.localeCompare(b.id);
      });
      setThemes(list);
      setDomains(Array.isArray(domainsRes?.domains) ? domainsRes.domains : []);
      setAssignments(
        Array.isArray(themesRes?.assignments)
          ? themesRes.assignments.map((a) => ({
              ...a,
              theme_id: normalizeThemeId(a.theme_id),
            }))
          : [],
      );
      setMigrationReports(
        Array.isArray(reportsRes?.reports) ? reportsRes.reports : [],
      );
      setImageErrors({});
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadGallery();
  }, [loadGallery]);

  const activePlatformThemeId = useMemo(() => {
    const found = assignments.find((a) => a.scope === "platform");
    return normalizeThemeId(found?.theme_id) || BUILTIN_DEFAULT_THEME_ID;
  }, [assignments]);

  const domainLabelById = useMemo(() => {
    const map = new Map<number, string>();
    for (const d of domains) {
      const label = d.fqdn || d.display_fqdn || d.name;
      if (d.id && label) {
        map.set(d.id, label);
      }
    }
    return map;
  }, [domains]);

  const domainAssignmentsByThemeId = useMemo(() => {
    const map = new Map<string, string[]>();
    for (const a of assignments) {
      if (a.scope === "domain" && a.domain_id) {
        const list = map.get(a.theme_id) ?? [];
        list.push(domainLabelById.get(a.domain_id) ?? `#${a.domain_id}`);
        map.set(a.theme_id, list);
      }
    }
    return map;
  }, [assignments, domainLabelById]);

  const postLivePreview = useCallback(
    (snap: PreviewFrameSnapshot | null) => {
      const win = previewIframeRef.current?.contentWindow;
      if (!win || !snap) return;
      win.postMessage(
        {
          ...snap,
          colorMode: previewColorMode,
          viewport: previewViewport,
        },
        window.location.origin,
      );
    },
    [previewColorMode, previewViewport],
  );

  useEffect(() => {
    postLivePreview(previewSnapshot);
  }, [postLivePreview, previewSnapshot]);

  const handleOpenLivePreview = async (theme: AppearanceThemeSummary) => {
    setPreviewTheme(theme);
    const fallbackSnap: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "mail",
      colorMode: previewColorMode,
      viewport: previewViewport,
      themeId: theme.id,
      styleVariations: theme.manifest?.style_variations,
      tokenBindings: theme.manifest?.token_bindings,
      identity: { site_name: "urMail" },
      options: {
        ...(theme.manifest?.default_options ?? {}),
      },
    };
    setPreviewSnapshot(fallbackSnap);
    try {
      const res = await getAppearanceSettings("platform", null, theme.id);
      setPreviewSnapshot({
        type: "urmail:appearance-preview",
        view: "mail",
        colorMode: previewColorMode,
        viewport: previewViewport,
        themeId: theme.id,
        tokens: res.tokens ?? res.theme_tokens ?? res.effective?.tokens,
        styleVariations:
          res.style_variations ?? theme.manifest?.style_variations,
        tokenBindings: res.token_bindings ?? theme.manifest?.token_bindings,
        identity: res.effective?.identity ?? { site_name: "urMail" },
        options: res.effective?.options ?? {},
      });
    } catch {
      // Keep fallback snapshot
    }
  };

  const activatePlatformTheme = async (theme: AppearanceThemeSummary) => {
    setActivatingId(theme.id);
    let draftSaved = false;
    try {
      await saveAppearanceDraft({
        scope: "platform",
        theme_id: theme.id,
      });
      draftSaved = true;
      // Themes that carry code are published behind step-up: the first
      // attempt goes without a token; on STEP_UP_REQUIRED the user re-verifies
      // and ONLY the publish is retried (once) with the fresh token.
      await withStepUp(
        (stepUpToken) =>
          publishAppearance({
            scope: "platform",
            ...(stepUpToken ? { step_up_token: stepUpToken } : {}),
          }),
        {
          title: t("appearance.gallery.activate_step_up_title", {
            defaultValue: "Confirm Theme Activation",
          }),
          description: t("appearance.gallery.activate_step_up_desc", {
            defaultValue:
              "This theme can run code in the workspace. Verify your identity to activate it.",
          }),
        },
      );
      draftSaved = false;
      toast.success(
        t("appearance.gallery.activate_succeeded", {
          defaultValue: "Theme {{name}} activated",
          name: getThemeName(theme, t, i18n?.language ?? "en"),
        }),
      );
      await loadGallery();
    } catch (err: unknown) {
      // Never leave a "saved but unpublished" draft behind when publishing
      // failed or the user dismissed the verification dialog.
      if (draftSaved) {
        await discardAppearanceDraft({ scope: "platform" }).catch(() => {});
      }
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    } finally {
      setActivatingId(null);
    }
  };

  const handleActivateClick = (theme: AppearanceThemeSummary) => {
    void activatePlatformTheme(theme);
  };

  const resetUploadDialogState = () => {
    setUploadFile(null);
    setUploadPackageB64(null);
    setUploadDragging(false);
    setInspecting(false);
    setInspectResult(null);
    setInspectError(null);
  };

  const handleSelectUploadFile = async (file: File | null) => {
    setUploadFile(file);
    setUploadPackageB64(null);
    setInspectResult(null);
    setInspectError(null);
    if (!file) return;

    setInspecting(true);
    try {
      const b64 = encodeArrayBufferToBase64(await file.arrayBuffer());
      setUploadPackageB64(b64);
      const result = await inspectThemePackage(b64);
      if (result && result.id) {
        setInspectResult(result);
      }
    } catch (err: unknown) {
      setInspectError(errorMessage(err));
    } finally {
      setInspecting(false);
    }
  };

  const handleUploadSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!uploadFile) return;
    const file = uploadFile;
    const b64 = uploadPackageB64 ?? undefined;
    setUploadOpen(false);
    resetUploadDialogState();
    setStepUpAction({ kind: "upload", file, packageB64: b64 });
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);

    if (action.kind === "upload") {
      setUploading(true);
      setUploadIncompatible(null);
      try {
        const packageB64 =
          action.packageB64 ??
          encodeArrayBufferToBase64(await action.file.arrayBuffer());
        await request("/api/open/v1/themes", {
          method: "POST",
          headers: { "X-UrMail-Step-Up": stepUpToken },
          body: { package_b64: packageB64 },
        });
        toast.success(
          t("appearance.gallery.upload_succeeded", {
            defaultValue: "Theme package uploaded",
          }),
        );
        await loadGallery();
      } catch (err: unknown) {
        if (
          err instanceof ApiRequestError &&
          (err.status === 422 ||
            err.code === "THEME_INCOMPATIBLE" ||
            err.code === "PLUGIN_INCOMPATIBLE")
        ) {
          const paramsObj = err.params as
            | {
                failed_contracts?: FailedContract[];
                report?: { failed_contracts?: FailedContract[] };
              }
            | undefined;
          const failedContracts = Array.isArray(paramsObj?.failed_contracts)
            ? paramsObj.failed_contracts
            : Array.isArray(paramsObj?.report?.failed_contracts)
              ? paramsObj.report.failed_contracts
              : [];
          const msg = errorMessage(err);
          setUploadIncompatible({ message: msg, failedContracts });
          toast.error(msg);
        } else {
          toast.error(errorMessage(err));
        }
      } finally {
        setUploading(false);
      }
      return;
    }

    if (action.kind === "delete") {
      try {
        await deleteTheme(action.theme.id, stepUpToken, action.purgeData);
        toast.success(
          t("appearance.gallery.delete_succeeded", {
            defaultValue: "Theme deleted",
          }),
        );
        if (detailTheme?.id === action.theme.id) {
          setDetailTheme(null);
        }
        await loadGallery();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    }
  };

  return (
    <div className="space-y-6" data-testid="themes-gallery-page">
      {/* Top Action Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold">
            {t("appearance.gallery.heading", {
              defaultValue: "Installed Themes",
            })}
          </h2>
          <p className="text-xs text-muted-foreground">
            {t("appearance.gallery.subheading", {
              defaultValue:
                "Choose a theme for your webmail and login experience, or customize its colors and layout.",
            })}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {canWriteThemes && (
            <Button
              type="button"
              size="sm"
              className="gap-1.5"
              onClick={() => setUploadOpen(true)}
              disabled={uploading}
              data-testid="upload-theme-btn"
            >
              <Upload className="h-3.5 w-3.5" />
              {t("appearance.gallery.upload_button", {
                defaultValue: "Upload .urtheme",
              })}
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="gap-1.5"
            onClick={() => void loadGallery()}
            disabled={loading}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
            />
            {t("action.refresh", { defaultValue: "Refresh" })}
          </Button>
        </div>
      </div>

      {/* Migration Reports Banner */}
      {migrationReports.length > 0 && (
        <div
          className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3.5 text-xs space-y-2"
          data-testid="appearance-migration-banner"
        >
          <div className="flex items-center justify-between gap-2 font-semibold text-amber-800 dark:text-amber-300">
            <div className="flex items-center gap-2">
              <Info className="h-4 w-4 shrink-0" />
              <span>
                {t("appearance.gallery.migration_banner_title", {
                  defaultValue:
                    "Legacy brand settings migration notice ({{count}})",
                  count: migrationReports.length,
                })}
              </span>
            </div>
            {canWriteThemes && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-6 px-2 text-xs text-amber-800 dark:text-amber-300 hover:bg-amber-500/20"
                onClick={async () => {
                  try {
                    await dismissAppearanceMigrationReport();
                    setMigrationReports([]);
                    toast.success(
                      t("appearance.gallery.migration_dismissed", {
                        defaultValue: "Migration notice dismissed",
                      }),
                    );
                  } catch (err) {
                    toast.error(errorMessage(err));
                  }
                }}
              >
                {t("appearance.gallery.migration_dismiss_all", {
                  defaultValue: "Dismiss all",
                })}
              </Button>
            )}
          </div>
          <ul className="space-y-1.5 pl-6 list-disc text-amber-800 dark:text-amber-300">
            {migrationReports.map((r) => {
              const reasonLabel =
                r.reason === "no_matching_domain"
                  ? t(
                      "appearance.gallery.migration_reason_no_matching_domain",
                      {
                        defaultValue:
                          "No matching mail domain found; platform default identity is active.",
                      },
                    )
                  : r.reason === "ambiguous_multiple_domains"
                    ? t("appearance.gallery.migration_reason_ambiguous", {
                        defaultValue:
                          "Matched multiple domains; please review domain overrides in Customize.",
                      })
                    : r.reason;
              return (
                <li
                  key={r.id}
                  className="flex items-center justify-between gap-2"
                >
                  <span>
                    <span className="font-medium">
                      {r.brand_name || r.brand_slug}
                    </span>
                    {reasonLabel ? ` — ${reasonLabel}` : ""}
                  </span>
                  {canWriteThemes && (
                    <button
                      type="button"
                      className="shrink-0 underline hover:opacity-80 cursor-pointer"
                      onClick={async () => {
                        try {
                          await dismissAppearanceMigrationReport(r.id);
                          setMigrationReports((prev) =>
                            prev.filter((item) => item.id !== r.id),
                          );
                        } catch (err) {
                          toast.error(errorMessage(err));
                        }
                      }}
                    >
                      {t("appearance.gallery.migration_dismiss", {
                        defaultValue: "Dismiss",
                      })}
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {/* Upload Incompatibility Report */}
      {uploadIncompatible && (
        <div
          className="rounded-lg border border-destructive/40 bg-destructive/10 p-3.5 text-xs text-destructive space-y-2"
          data-testid="upload-incompatible-banner"
        >
          <div className="flex items-center justify-between gap-2 font-semibold">
            <span className="flex items-center gap-1.5">
              <AlertTriangle className="h-4 w-4" />
              {t("appearance.gallery.upload_incompatible_title", {
                defaultValue: "Theme package is incompatible",
              })}
            </span>
            <button
              type="button"
              className="text-xs underline cursor-pointer"
              onClick={() => setUploadIncompatible(null)}
            >
              {t("action.close", { defaultValue: "Close" })}
            </button>
          </div>
          <p>{uploadIncompatible.message}</p>
          {uploadIncompatible.failedContracts.length > 0 && (
            <div className="space-y-1">
              {uploadIncompatible.failedContracts.map((fc, idx) => (
                <div
                  key={`${fc.kind}-${fc.id}-${idx}`}
                  className="font-mono text-[11px] rounded bg-background/60 px-2 py-1 border border-destructive/20"
                >
                  {fc.kind} · {fc.id}: {fc.required} ({fc.actual})
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Theme Card Grid */}
      {loading ? (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          <Skeleton className="h-72 w-full rounded-xl" />
          <Skeleton className="h-72 w-full rounded-xl" />
          <Skeleton className="h-72 w-full rounded-xl" />
        </div>
      ) : loadError ? (
        <div className="rounded-md border border-destructive/30 bg-destructive/10 p-4 text-sm text-destructive">
          {loadError}
        </div>
      ) : themes.length === 0 ? (
        <EmptyState
          icon={<Palette className="h-6 w-6" />}
          title={t("appearance.gallery.empty_title", {
            defaultValue: "No themes installed",
          })}
          description={t("appearance.gallery.empty_desc", {
            defaultValue: "Upload a .urtheme package to get started.",
          })}
        />
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {themes.map((theme) => {
            const builtin = isBuiltinTheme(theme);
            const isActivePlatform = activePlatformThemeId === theme.id;
            const domainBadges = domainAssignmentsByThemeId.get(theme.id) ?? [];
            const publisher = theme.publisher;
            const swatch = getCardSwatch(theme.id);
            const imgFailed = Boolean(imageErrors[theme.id]);
            const incompatible = theme.status === "disabled_incompatible";
            const sourceKey = getInstallSourceI18nKey(theme.install_source);
            const showSourceBadge =
              Boolean(sourceKey) &&
              !(
                builtin &&
                (theme.install_source === "builtin" ||
                  theme.install_source === "bundled")
              );

            return (
              <Card
                key={theme.id}
                data-testid={`theme-card-${theme.id}`}
                className={`overflow-hidden flex flex-col justify-between ${
                  isActivePlatform ? "ring-2 ring-primary/70" : ""
                }`}
              >
                <div>
                  {/* Preview Thumbnail */}
                  <div className="relative h-40 border-b bg-muted/20 overflow-hidden">
                    {!imgFailed ? (
                      <img
                        src={`/api/v1/console/themes/${encodeURIComponent(theme.id)}/preview.png`}
                        alt={getThemeName(theme, t, i18n?.language ?? "en")}
                        onError={() =>
                          setImageErrors((prev) => ({
                            ...prev,
                            [theme.id]: true,
                          }))
                        }
                        className="w-full h-full object-cover"
                      />
                    ) : (
                      <div
                        data-testid={`theme-card-swatch-${theme.id}`}
                        style={{ backgroundColor: swatch.bg }}
                        className="w-full h-full p-3 flex gap-2"
                      >
                        <div
                          style={{ backgroundColor: swatch.sidebar }}
                          className="w-1/3 rounded p-2 flex flex-col gap-1.5 border border-border/50"
                        >
                          <div
                            style={{ backgroundColor: swatch.accent }}
                            className="h-4 rounded"
                          />
                          <div className="h-2 w-3/4 rounded bg-foreground/10" />
                          <div className="h-2 w-1/2 rounded bg-foreground/10" />
                        </div>
                        <div className="flex-1 rounded bg-card/90 border border-border/50 p-2.5 flex flex-col gap-1.5">
                          <div className="h-2.5 w-1/2 rounded bg-foreground/15" />
                          <div className="h-2 w-full rounded bg-foreground/10" />
                          <div className="h-2 w-4/5 rounded bg-foreground/10" />
                        </div>
                      </div>
                    )}

                    {/* Active Badge Overlay */}
                    {(isActivePlatform || domainBadges.length > 0) && (
                      <div className="absolute top-2.5 left-2.5 flex flex-wrap gap-1">
                        {isActivePlatform && (
                          <Badge
                            variant="default"
                            className="text-[11px] shadow-xs"
                          >
                            <Check className="h-3 w-3" />
                            {t("appearance.badge.active_platform", {
                              defaultValue: "Active",
                            })}
                          </Badge>
                        )}
                        {domainBadges.map((d) => (
                          <Badge
                            key={d}
                            variant="secondary"
                            className="text-[11px] shadow-xs"
                          >
                            {d}
                          </Badge>
                        ))}
                      </div>
                    )}
                  </div>

                  <CardHeader className="pb-2">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <CardTitle className="text-base truncate">
                          {getThemeName(theme, t, i18n?.language ?? "en")}
                        </CardTitle>
                        <CardDescription className="text-xs font-mono truncate mt-0.5">
                          {publisher ? `${publisher} · ` : ""}v
                          {theme.active_version || "1.0.0"}
                        </CardDescription>
                      </div>
                      {builtin && (
                        <Badge
                          variant="outline"
                          className="text-[10px] shrink-0"
                        >
                          {t("appearance.badge.builtin", {
                            defaultValue: "Built-in",
                          })}
                        </Badge>
                      )}
                    </div>
                  </CardHeader>

                  <CardContent className="pb-3 space-y-2">
                    {(() => {
                      const desc = getThemeMeta(
                        theme,
                        i18n?.language ?? "en",
                        t,
                      ).description;
                      return desc ? (
                        <p className="text-xs text-muted-foreground line-clamp-2">
                          {desc}
                        </p>
                      ) : null;
                    })()}
                    <div className="flex flex-wrap items-center gap-1.5">
                      {incompatible && (
                        <Badge variant="destructive" className="text-[11px]">
                          {t("appearance.badge.incompatible", {
                            defaultValue: "Incompatible",
                          })}
                        </Badge>
                      )}
                      {showSourceBadge && sourceKey && (
                        <Badge
                          variant="outline"
                          className="text-[11px] font-normal text-muted-foreground"
                        >
                          {t(sourceKey)}
                        </Badge>
                      )}
                    </div>
                  </CardContent>
                </div>

                <CardFooter className="border-t bg-muted/20 px-4 py-2.5 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {canWriteThemes && (
                      <Button
                        type="button"
                        size="sm"
                        variant={isActivePlatform ? "secondary" : "default"}
                        className="h-7 text-xs"
                        disabled={
                          isActivePlatform ||
                          incompatible ||
                          activatingId === theme.id
                        }
                        onClick={() => handleActivateClick(theme)}
                        data-testid={`theme-activate-btn-${theme.id}`}
                      >
                        {isActivePlatform
                          ? t("appearance.gallery.activated", {
                              defaultValue: "Active",
                            })
                          : t("appearance.gallery.activate", {
                              defaultValue: "Activate",
                            })}
                      </Button>
                    )}
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-7 text-xs gap-1"
                      onClick={() =>
                        navigate(
                          `/console/appearance/customize?theme=${encodeURIComponent(theme.id)}`,
                        )
                      }
                      data-testid={`theme-customize-btn-${theme.id}`}
                    >
                      <Paintbrush className="h-3 w-3" />
                      {t("appearance.gallery.customize", {
                        defaultValue: "Customize",
                      })}
                    </Button>
                  </div>

                  <div className="flex items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 text-xs gap-1"
                      onClick={() => void handleOpenLivePreview(theme)}
                      data-testid={`theme-preview-btn-${theme.id}`}
                    >
                      <Eye className="h-3 w-3" />
                      {t("appearance.gallery.live_preview", {
                        defaultValue: "实时预览",
                      })}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 text-xs"
                      onClick={() => setDetailTheme(theme)}
                      data-testid={`theme-details-btn-${theme.id}`}
                    >
                      {t("appearance.gallery.details", {
                        defaultValue: "Details",
                      })}
                    </Button>
                    {canWriteThemes && !builtin && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 w-7 p-0 text-destructive hover:text-destructive"
                        onClick={() => {
                          setDeletePurgeData(false);
                          setDeleteTarget(theme);
                        }}
                        aria-label={t("appearance.gallery.delete_aria", {
                          defaultValue: "Delete {{id}}",
                          id: theme.id,
                        })}
                        data-testid={`theme-delete-btn-${theme.id}`}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    )}
                  </div>
                </CardFooter>
              </Card>
            );
          })}
        </div>
      )}

      {/* Theme Detail Drawer */}
      <ThemeDetailDrawer
        theme={detailTheme}
        open={Boolean(detailTheme)}
        onOpenChange={(open) => {
          if (!open) setDetailTheme(null);
        }}
        canWriteThemes={canWriteThemes}
        onAutoUpdateChanged={loadGallery}
        isActivePlatform={
          detailTheme ? activePlatformThemeId === detailTheme.id : false
        }
        assignedDomains={
          detailTheme
            ? (domainAssignmentsByThemeId.get(detailTheme.id) ?? [])
            : []
        }
      />

      {/* Upload .urtheme Package Dialog */}
      <Dialog
        open={uploadOpen}
        onOpenChange={(open) => {
          setUploadOpen(open);
          if (!open) resetUploadDialogState();
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("appearance.gallery.upload_dialog_title", {
                defaultValue: "Upload .urtheme Package",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("appearance.gallery.upload_dialog_desc", {
                defaultValue:
                  "Select a signed .urtheme archive to install into the theme gallery.",
              })}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleUploadSubmit} className="space-y-4">
            <div
              data-testid="upload-theme-dropzone"
              onDragOver={(e) => {
                e.preventDefault();
                setUploadDragging(true);
              }}
              onDragLeave={(e) => {
                e.preventDefault();
                setUploadDragging(false);
              }}
              onDrop={(e) => {
                e.preventDefault();
                setUploadDragging(false);
                const dropped = e.dataTransfer?.files?.[0] ?? null;
                if (dropped) {
                  void handleSelectUploadFile(dropped);
                }
              }}
              className={`rounded-lg border-2 border-dashed p-4 transition-colors space-y-2 ${
                uploadDragging
                  ? "border-primary bg-primary/5"
                  : "border-border bg-muted/20"
              }`}
            >
              <label
                htmlFor="appearance-urtheme-file"
                className="text-xs font-medium block"
              >
                {t("appearance.gallery.upload_file_label", {
                  defaultValue: "Theme package (.urtheme)",
                })}
              </label>
              <p className="text-xs text-muted-foreground">
                {t("appearance.gallery.upload_drop_hint", {
                  defaultValue:
                    "拖拽 .urtheme 文件到此处，或点击下方选择文件。",
                })}
              </p>
              <Input
                id="appearance-urtheme-file"
                type="file"
                accept=".urtheme"
                onChange={(e) =>
                  void handleSelectUploadFile(e.target.files?.[0] ?? null)
                }
                required
              />
            </div>

            {inspecting && (
              <div
                className="rounded-lg border bg-muted/20 p-3 text-xs text-muted-foreground"
                data-testid="upload-theme-inspecting"
              >
                {t("appearance.gallery.upload_inspecting", {
                  defaultValue: "正在解析主题包签名与兼容性…",
                })}
              </div>
            )}

            {inspectError && (
              <div
                className="rounded-lg border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive"
                data-testid="upload-theme-inspect-error"
              >
                {inspectError}
              </div>
            )}

            {inspectResult && (
              <div
                className="rounded-lg border bg-muted/20 p-3.5 text-xs space-y-2"
                data-testid="upload-theme-inspect-preview"
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="font-semibold text-sm truncate">
                    {inspectResult.name ||
                      inspectResult.manifest?.name ||
                      inspectResult.id}
                  </div>
                  <span className="font-mono text-muted-foreground shrink-0">
                    v{inspectResult.version}
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-2 text-muted-foreground">
                  <div>
                    <span>
                      {t("appearance.detail.publisher", {
                        defaultValue: "Publisher",
                      })}
                      :{" "}
                    </span>
                    <span className="text-foreground font-medium">
                      {inspectResult.publisher || "—"}
                    </span>
                  </div>
                  <div>
                    <span>ID: </span>
                    <span className="font-mono text-foreground">
                      {inspectResult.id}
                    </span>
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5 pt-1">
                  <Badge
                    variant={
                      inspectResult.trusted || inspectResult.signed
                        ? "success"
                        : "warning"
                    }
                    className="text-[11px]"
                  >
                    {inspectResult.trusted
                      ? t("appearance.gallery.inspect_trusted", {
                          defaultValue: "已签名 · 受信任发布者",
                        })
                      : inspectResult.signed
                        ? t("appearance.gallery.inspect_signed", {
                            defaultValue: "已签名",
                          })
                        : t("appearance.gallery.inspect_unsigned", {
                            defaultValue: "未签名 / 未受信任",
                          })}
                  </Badge>
                  <Badge
                    variant={
                      inspectResult.compatible === false
                        ? "destructive"
                        : "secondary"
                    }
                    className="text-[11px]"
                  >
                    {inspectResult.compatible === false
                      ? t("appearance.badge.incompatible", {
                          defaultValue: "Incompatible",
                        })
                      : t("appearance.catalog.compatible", {
                          defaultValue: "兼容",
                        })}
                  </Badge>
                </div>
                {inspectResult.compatibility_reason && (
                  <div className="text-destructive">
                    {inspectResult.compatibility_reason}
                  </div>
                )}
              </div>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setUploadOpen(false);
                  resetUploadDialogState();
                }}
              >
                {t("action.cancel", { defaultValue: "Cancel" })}
              </Button>
              <Button
                type="submit"
                disabled={
                  !uploadFile ||
                  uploading ||
                  inspecting ||
                  inspectResult?.compatible === false
                }
                data-testid="upload-theme-submit-btn"
              >
                {t("appearance.gallery.upload_submit", {
                  defaultValue: "Upload",
                })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete Confirmation Dialog */}
      <Dialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setDeleteTarget(null);
            setDeletePurgeData(false);
          }
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("appearance.gallery.delete_dialog_title", {
                defaultValue: "删除主题",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("appearance.gallery.delete_dialog_desc", {
                defaultValue: "确定要删除主题 {{name}} 吗？此操作无法撤销。",
                name: deleteTarget
                  ? getThemeName(deleteTarget, t, i18n?.language ?? "en")
                  : "",
              })}
            </DialogDescription>
          </DialogHeader>
          <div className="flex items-start gap-2.5 rounded-lg border bg-muted/20 p-3">
            <Checkbox
              id="delete-theme-purge-data"
              checked={deletePurgeData}
              onCheckedChange={(checked) =>
                setDeletePurgeData(checked === true)
              }
              data-testid="delete-theme-purge-checkbox"
            />
            <label
              htmlFor="delete-theme-purge-data"
              className="text-xs leading-relaxed cursor-pointer select-none"
            >
              {t("appearance.gallery.delete_purge_data_label", {
                defaultValue: "同时彻底清除该主题已保存的自定义选项",
              })}
            </label>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setDeleteTarget(null);
                setDeletePurgeData(false);
              }}
            >
              {t("action.cancel", { defaultValue: "Cancel" })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              data-testid="delete-theme-confirm-btn"
              onClick={() => {
                if (!deleteTarget) return;
                const target = deleteTarget;
                const purge = deletePurgeData;
                setDeleteTarget(null);
                setDeletePurgeData(false);
                setStepUpAction({
                  kind: "delete",
                  theme: target,
                  purgeData: purge,
                });
              }}
            >
              {t("action.delete", { defaultValue: "删除" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Live Preview Dialog */}
      <Dialog
        open={Boolean(previewTheme)}
        onOpenChange={(open) => {
          if (!open) {
            setPreviewTheme(null);
            setPreviewSnapshot(null);
          }
        }}
      >
        <DialogContent className="max-w-5xl w-[95vw] h-[85vh] flex flex-col p-0 gap-0 overflow-hidden">
          <DialogHeader className="px-4 py-3 border-b flex-row items-center justify-between space-y-0">
            <div className="min-w-0">
              <DialogTitle className="text-sm font-semibold truncate">
                {previewTheme
                  ? getThemeName(previewTheme, t, i18n?.language ?? "en")
                  : ""}{" "}
                <span className="text-xs font-normal text-muted-foreground">
                  {t("appearance.gallery.live_preview", {
                    defaultValue: "实时预览",
                  })}
                </span>
              </DialogTitle>
            </div>
            <div className="flex items-center gap-1.5 shrink-0 pr-6">
              <Button
                type="button"
                size="sm"
                variant={previewViewport === "desktop" ? "default" : "outline"}
                className="h-7 text-xs"
                onClick={() => setPreviewViewport("desktop")}
              >
                <Laptop className="h-3.5 w-3.5 mr-1" />
                {t("appearance.customizer.preview_desktop", {
                  defaultValue: "Desktop",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewViewport === "mobile" ? "default" : "outline"}
                className="h-7 text-xs"
                onClick={() => setPreviewViewport("mobile")}
              >
                <Smartphone className="h-3.5 w-3.5 mr-1" />
                {t("appearance.customizer.preview_mobile", {
                  defaultValue: "Mobile",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewColorMode === "light" ? "default" : "outline"}
                className="h-7 text-xs"
                onClick={() => setPreviewColorMode("light")}
              >
                <Sun className="h-3.5 w-3.5 mr-1" />
                {t("appearance.customizer.preview_light", {
                  defaultValue: "Light",
                })}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={previewColorMode === "dark" ? "default" : "outline"}
                className="h-7 text-xs"
                onClick={() => setPreviewColorMode("dark")}
              >
                <Moon className="h-3.5 w-3.5 mr-1" />
                {t("appearance.customizer.preview_dark", {
                  defaultValue: "Dark",
                })}
              </Button>
              {previewTheme && (
                <Button
                  type="button"
                  size="sm"
                  className="h-7 text-xs ml-1"
                  onClick={() => {
                    const id = previewTheme.id;
                    setPreviewTheme(null);
                    navigate(
                      `/console/appearance/customize?theme=${encodeURIComponent(id)}`,
                    );
                  }}
                >
                  <Paintbrush className="h-3.5 w-3.5 mr-1" />
                  {t("appearance.gallery.customize", {
                    defaultValue: "Customize",
                  })}
                </Button>
              )}
            </div>
          </DialogHeader>
          <div className="flex-1 min-h-0 bg-muted/20 p-3">
            <iframe
              ref={previewIframeRef}
              title={t("appearance.customizer.preview_iframe_title", {
                defaultValue: "Appearance Preview",
              })}
              src="/console/appearance/preview-frame"
              onLoad={() => postLivePreview(previewSnapshot)}
              className="w-full h-full rounded-md border bg-background"
            />
          </div>
        </DialogContent>
      </Dialog>

      {/* Step-Up MFA Dialog */}
      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        description={t("appearance.gallery.step_up_desc", {
          defaultValue: "Verify your identity to complete this action.",
        })}
        onVerified={(tok) => void handleStepUpVerified(tok)}
      />
      {activateStepUpDialog}
    </div>
  );
}
