import {
  CSSProperties,
  FormEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ExternalLink,
  Eye,
  Globe,
  ImageOff,
  Palette,
  Play,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  Upload,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { ApiRequestError, request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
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
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { StepUpDialog } from "./step-up-dialog";
import type {
  FailedContract,
  ThemeAssignmentRecord,
  ThemeRecord,
} from "./types";

const BUILTIN_VELLUM_ID = "builtin-vellum";
const SAFE_CSS_TOKEN_NAME_RE = /^--[a-zA-Z0-9-]+$/;

const BUILTIN_VELLUM_FALLBACK: ThemeRecord = {
  id: BUILTIN_VELLUM_ID,
  theme_type: "skin",
  active_version: "1.0.0",
  publisher: "urmail-official",
  is_builtin: true,
  auto_update: false,
  status: "running",
  manifest: {
    schema_version: 1,
    kind: "theme",
    theme_type: "skin",
    id: BUILTIN_VELLUM_ID,
    name: "Vellum",
    version: "1.0.0",
    publisher: "urmail-official",
    description: "Built-in urMail Vellum webmail theme",
  },
};

interface DomainOption {
  id: number;
  name: string;
}

type ThemeStepUpTarget =
  | { kind: "upload"; file: File }
  | {
      kind: "assign";
      theme: ThemeRecord;
      scope: "platform" | "domain";
      domainId?: number;
    }
  | { kind: "delete"; theme: ThemeRecord };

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

function isBuiltinTheme(theme: ThemeRecord): boolean {
  return Boolean(theme.is_builtin) || theme.id === BUILTIN_VELLUM_ID;
}

function getThemeName(theme: ThemeRecord): string {
  return theme.manifest?.name?.trim() || theme.id;
}

function getThemeVersion(theme: ThemeRecord): string {
  return theme.active_version || theme.manifest?.version || "1.0.0";
}

function sanitizeSkinTokens(
  raw?: Record<string, unknown> | null,
): Record<string, string> {
  const out: Record<string, string> = {};
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return out;
  }
  for (const [key, value] of Object.entries(raw)) {
    if (!SAFE_CSS_TOKEN_NAME_RE.test(key)) continue;
    if (
      typeof value !== "string" ||
      value.trim().length === 0 ||
      value.length > 512 ||
      /[{}]/.test(value)
    ) {
      continue;
    }
    out[key] = value.trim();
  }
  return out;
}

function ensureBuiltinVellum(list: ThemeRecord[]): ThemeRecord[] {
  const hasBuiltin = list.some((item) => item.id === BUILTIN_VELLUM_ID);
  const merged = hasBuiltin ? [...list] : [BUILTIN_VELLUM_FALLBACK, ...list];
  merged.sort((a, b) => {
    if (a.id === BUILTIN_VELLUM_ID) return -1;
    if (b.id === BUILTIN_VELLUM_ID) return 1;
    return a.id.localeCompare(b.id);
  });
  return merged;
}

export function ThemesSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const errorMessageRef = useRef(errorMessage);
  errorMessageRef.current = errorMessage;

  const auth = useOptionalAuth();
  const canWriteThemes = auth ? auth.hasPermission("plugins:write") : true;

  const [themes, setThemes] = useState<ThemeRecord[]>([]);
  const [assignments, setAssignments] = useState<ThemeAssignmentRecord[]>([]);
  const [domains, setDomains] = useState<DomainOption[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Upload .urtheme dialog
  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadIncompatible, setUploadIncompatible] = useState<{
    message: string;
    failedContracts: FailedContract[];
  } | null>(null);

  // Assign Platform / Domain dialog
  const [assignTheme, setAssignTheme] = useState<ThemeRecord | null>(null);
  const [assignScope, setAssignScope] = useState<"platform" | "domain">(
    "platform",
  );
  const [assignDomainId, setAssignDomainId] = useState("");

  // Auto-update toggling state
  const [togglingAutoUpdateId, setTogglingAutoUpdateId] = useState<
    string | null
  >(null);

  // Live Skin / App Preview modal
  const [previewTheme, setPreviewTheme] = useState<ThemeRecord | null>(null);
  const [previewTokens, setPreviewTokens] = useState<Record<string, string>>(
    {},
  );
  const [loadingPreview, setLoadingPreview] = useState(false);
  const [previewImageError, setPreviewImageError] = useState(false);
  const [startingPreviewSession, setStartingPreviewSession] = useState(false);

  // Step-up dialog state
  const [stepUpAction, setStepUpAction] = useState<ThemeStepUpTarget | null>(
    null,
  );

  const loadThemes = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [themesRes, assignmentsRes, domainsRes] = await Promise.all([
        request<{ themes?: ThemeRecord[] } | ThemeRecord[]>(
          "/api/open/v1/themes",
          { cache: "no-store" },
        ),
        request<
          { assignments?: ThemeAssignmentRecord[] } | ThemeAssignmentRecord[]
        >("/api/open/v1/themes/assignments", { cache: "no-store" }).catch(
          () => [],
        ),
        request<{ domains?: DomainOption[] } | DomainOption[]>(
          "/api/v1/domains?page_size=100",
          { cache: "no-store" },
        ).catch(() => []),
      ]);

      const rawThemes = Array.isArray(themesRes)
        ? themesRes
        : (themesRes.themes ?? []);
      setThemes(
        ensureBuiltinVellum(Array.isArray(rawThemes) ? rawThemes : []),
      );

      const rawAssignments = Array.isArray(assignmentsRes)
        ? assignmentsRes
        : (assignmentsRes.assignments ?? []);
      setAssignments(Array.isArray(rawAssignments) ? rawAssignments : []);

      const rawDomains = Array.isArray(domainsRes)
        ? domainsRes
        : (domainsRes.domains ?? []);
      setDomains(Array.isArray(rawDomains) ? rawDomains : []);
    } catch (err: unknown) {
      setLoadError(errorMessageRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadThemes();
  }, [loadThemes]);

  const domainNameById = useMemo(() => {
    const map = new Map<number, string>();
    for (const d of domains) {
      if (Number.isFinite(d.id) && d.name) {
        map.set(d.id, d.name);
      }
    }
    return map;
  }, [domains]);

  const assignmentsByThemeId = useMemo(() => {
    const map = new Map<string, ThemeAssignmentRecord[]>();
    for (const a of assignments) {
      if (!a.theme_id) continue;
      const list = map.get(a.theme_id) ?? [];
      list.push(a);
      map.set(a.theme_id, list);
    }
    return map;
  }, [assignments]);

  const platformAssignment = useMemo(
    () => assignments.find((a) => a.scope === "platform") ?? null,
    [assignments],
  );

  const openAssignDialog = (theme: ThemeRecord) => {
    setAssignTheme(theme);
    setAssignScope("platform");
    setAssignDomainId(domains[0] ? String(domains[0].id) : "");
  };

  const handleAssignSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!assignTheme) return;
    if (assignScope === "domain") {
      const parsedId = Number.parseInt(assignDomainId.trim(), 10);
      if (!Number.isFinite(parsedId) || parsedId <= 0) {
        toast.error(t("page.open_platform.themes.invalid_domain_id"));
        return;
      }
      const target = assignTheme;
      setAssignTheme(null);
      setStepUpAction({
        kind: "assign",
        theme: target,
        scope: "domain",
        domainId: parsedId,
      });
      return;
    }

    const target = assignTheme;
    setAssignTheme(null);
    setStepUpAction({
      kind: "assign",
      theme: target,
      scope: "platform",
    });
  };

  const handleUploadSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!uploadFile) return;
    const file = uploadFile;
    setUploadOpen(false);
    setUploadFile(null);
    setStepUpAction({ kind: "upload", file });
  };

  const handleToggleAutoUpdate = async (theme: ThemeRecord, next: boolean) => {
    setTogglingAutoUpdateId(theme.id);
    try {
      await request(
        `/api/open/v1/themes/${encodeURIComponent(theme.id)}/auto-update`,
        {
          method: "POST",
          body: { auto_update: next },
        },
      );
      toast.success(t("page.open_platform.themes.auto_update_saved"));
      await loadThemes();
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setTogglingAutoUpdateId(null);
    }
  };

  const openPreviewDialog = async (theme: ThemeRecord) => {
    setPreviewTheme(theme);
    setPreviewImageError(false);
    setStartingPreviewSession(false);
    const initialTokens = sanitizeSkinTokens(theme.tokens);
    setPreviewTokens(initialTokens);
    if (
      theme.theme_type === "app" ||
      Object.keys(initialTokens).length > 0 ||
      isBuiltinTheme(theme)
    ) {
      setLoadingPreview(false);
      return;
    }
    setLoadingPreview(true);
    try {
      const detail = await request<{ tokens?: Record<string, unknown> }>(
        `/api/open/v1/themes/${encodeURIComponent(theme.id)}`,
        { cache: "no-store" },
      );
      setPreviewTokens(sanitizeSkinTokens(detail?.tokens));
    } catch {
      // Keep fallback tokens cleanly if detail endpoint does not expose tokens.
    } finally {
      setLoadingPreview(false);
    }
  };

  const handleTryPreviewSession = async (theme: ThemeRecord) => {
    setStartingPreviewSession(true);
    try {
      await request(
        `/api/v1/console/themes/${encodeURIComponent(theme.id)}/preview-session`,
        { method: "POST" },
      );
      window.open("/webmail/", "_blank", "noopener");
    } catch (err: unknown) {
      toast.error(errorMessage(err));
    } finally {
      setStartingPreviewSession(false);
    }
  };

  const handleStepUpVerified = async (stepUpToken: string) => {
    if (!stepUpAction) return;
    const action = stepUpAction;
    setStepUpAction(null);

    if (action.kind === "upload") {
      setUploading(true);
      setUploadIncompatible(null);
      try {
        const packageB64 = encodeArrayBufferToBase64(
          await action.file.arrayBuffer(),
        );
        await request("/api/open/v1/themes", {
          method: "POST",
          headers: { "X-UrMail-Step-Up": stepUpToken },
          body: { package_b64: packageB64 },
        });
        toast.success(t("page.open_platform.themes.upload_succeeded"));
        await loadThemes();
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

    if (action.kind === "assign") {
      try {
        await request(
          `/api/open/v1/themes/${encodeURIComponent(action.theme.id)}/assign`,
          {
            method: "POST",
            headers: { "X-UrMail-Step-Up": stepUpToken },
            body:
              action.scope === "domain"
                ? { scope: "domain", domain_id: action.domainId }
                : { scope: "platform" },
          },
        );
        toast.success(t("page.open_platform.themes.assign_succeeded"));
        await loadThemes();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
      return;
    }

    if (action.kind === "delete") {
      try {
        await request(
          `/api/open/v1/themes/${encodeURIComponent(action.theme.id)}`,
          {
            method: "DELETE",
            headers: { "X-UrMail-Step-Up": stepUpToken },
          },
        );
        toast.success(t("page.open_platform.themes.delete_succeeded"));
        await loadThemes();
      } catch (err: unknown) {
        toast.error(errorMessage(err));
      }
    }
  };

  const previewCardStyle = useMemo(
    () => previewTokens as CSSProperties,
    [previewTokens],
  );

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Palette className="h-4 w-4 text-primary" />
              {t("page.open_platform.themes.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.themes.desc")}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {canWriteThemes && (
              <Button
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => setUploadOpen(true)}
                disabled={uploading}
              >
                <Upload className="h-3.5 w-3.5" />
                {t("page.open_platform.themes.upload_package")}
              </Button>
            )}
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void loadThemes()}
              disabled={loading}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          {uploadIncompatible && (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive space-y-2">
              <div className="flex items-center justify-between gap-2 font-semibold">
                <span className="flex items-center gap-1.5">
                  <AlertTriangle className="h-4 w-4" />
                  {t("page.open_platform.themes.upload_incompatible_title")}
                </span>
                <button
                  type="button"
                  className="text-xs underline cursor-pointer"
                  onClick={() => setUploadIncompatible(null)}
                >
                  {t("action.close")}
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

          {/* Active Platform / Domain Assignments Summary */}
          {!loading && !loadError && (
            <div
              className="rounded-md border bg-muted/20 px-3 py-2 text-xs flex flex-wrap items-center gap-2"
              data-testid="theme-assignments-summary"
            >
              <span className="font-medium text-muted-foreground">
                {t("page.open_platform.themes.active_platform_label")}:
              </span>
              <Badge variant="outline" className="font-mono text-[11px]">
                {platformAssignment?.theme_id ?? BUILTIN_VELLUM_ID}
              </Badge>
              {assignments
                .filter((a) => a.scope === "domain" && a.domain_id)
                .map((a) => {
                  const dName =
                    a.domain_name ??
                    domainNameById.get(Number(a.domain_id)) ??
                    `#${a.domain_id}`;
                  return (
                    <Badge
                      key={`assign-domain-${a.domain_id}`}
                      variant="secondary"
                      className="font-mono text-[11px]"
                    >
                      {dName} → {a.theme_id}
                    </Badge>
                  );
                })}
            </div>
          )}

          {loading ? (
            <Skeleton className="h-24 w-full" />
          ) : loadError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {loadError}
            </div>
          ) : themes.length === 0 ? (
            <EmptyState
              icon={<Palette className="h-6 w-6" />}
              title={t("page.open_platform.themes.empty_title")}
              description={t("page.open_platform.themes.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.themes.col_type_risk")}
                  </TableHead>
                  <TableHead>
                    {t("page.open_platform.plugins.version")}
                  </TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {themes.map((theme) => {
                  const builtin = isBuiltinTheme(theme);
                  const isAppSpa = theme.theme_type === "app";
                  const publisher =
                    theme.publisher ?? theme.manifest?.publisher;
                  const themeAssignments =
                    assignmentsByThemeId.get(theme.id) ?? [];

                  return (
                    <TableRow
                      key={theme.id}
                      data-testid={`theme-row-${theme.id}`}
                    >
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5 font-medium">
                          <span>{getThemeName(theme)}</span>
                          {builtin && (
                            <Badge variant="outline" className="text-[10px]">
                              {t("page.open_platform.themes.builtin_badge")}
                            </Badge>
                          )}
                        </div>
                        <div className="text-xs font-mono text-muted-foreground">
                          {theme.id}
                          {publisher ? ` · ${publisher}` : ""}
                        </div>
                        {themeAssignments.length > 0 && (
                          <div className="flex flex-wrap gap-1 pt-1">
                            {themeAssignments.map((a, idx) => (
                              <Badge
                                key={`${theme.id}-assign-${a.scope}-${a.domain_id ?? idx}`}
                                variant="secondary"
                                className="text-[10px]"
                              >
                                {a.scope === "platform"
                                  ? t(
                                      "page.open_platform.themes.assigned_platform",
                                    )
                                  : t(
                                      "page.open_platform.themes.assigned_domain",
                                      {
                                        domain:
                                          a.domain_name ??
                                          domainNameById.get(
                                            Number(a.domain_id),
                                          ) ??
                                          `#${a.domain_id}`,
                                      },
                                    )}
                              </Badge>
                            ))}
                          </div>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge
                            variant={isAppSpa ? "outline" : "secondary"}
                            className="text-[11px]"
                          >
                            {isAppSpa
                              ? t("page.open_platform.themes.type_app")
                              : t("page.open_platform.themes.type_skin")}
                          </Badge>
                          <Badge
                            variant={isAppSpa ? "destructive" : "success"}
                            className="text-[11px]"
                          >
                            {isAppSpa ? (
                              <ShieldAlert className="h-3 w-3" />
                            ) : (
                              <ShieldCheck className="h-3 w-3" />
                            )}
                            {isAppSpa
                              ? t("page.open_platform.themes.risk_high")
                              : t("page.open_platform.themes.risk_low")}
                          </Badge>
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {getThemeVersion(theme)}
                      </TableCell>
                      <TableCell>
                        <div className="space-y-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            {theme.status === "disabled_incompatible" ? (
                              <Badge variant="destructive">
                                {t(
                                  "page.open_platform.themes.status_disabled_incompatible",
                                )}
                              </Badge>
                            ) : theme.status === "running" ? (
                              <Badge variant="success">
                                {t("page.open_platform.themes.status_running")}
                              </Badge>
                            ) : (
                              <Badge variant="secondary">
                                {t("page.open_platform.themes.status_stopped")}
                              </Badge>
                            )}
                            {theme.warning_untested && (
                              <Badge variant="warning">
                                {t(
                                  "page.open_platform.themes.warning_untested",
                                )}
                              </Badge>
                            )}
                          </div>
                          {theme.incompatible_reason?.failed_contracts &&
                            theme.incompatible_reason.failed_contracts.length >
                              0 && (
                              <div className="rounded border border-destructive/30 bg-destructive/5 p-1.5 space-y-1 text-[11px] text-destructive">
                                <div className="font-medium">
                                  {t(
                                    "page.open_platform.plugins.incompatible_diagnostics_title",
                                  )}
                                </div>
                                {theme.incompatible_reason.failed_contracts.map(
                                  (fc, idx) => (
                                    <div
                                      key={`${fc.kind}-${fc.id}-${idx}`}
                                      className="font-mono"
                                    >
                                      {fc.kind} · {fc.id}: {fc.required} (
                                      {fc.actual})
                                    </div>
                                  ),
                                )}
                              </div>
                            )}
                        </div>
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex flex-wrap items-center justify-end gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            className="h-7 text-xs gap-1"
                            onClick={() => void openPreviewDialog(theme)}
                            data-testid={`theme-preview-btn-${theme.id}`}
                          >
                            <Eye className="h-3.5 w-3.5" />
                            {t("page.open_platform.themes.preview")}
                          </Button>
                          {canWriteThemes && (
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              className="h-7 text-xs gap-1"
                              disabled={
                                theme.status === "disabled_incompatible"
                              }
                              onClick={() => openAssignDialog(theme)}
                              data-testid={`theme-assign-btn-${theme.id}`}
                            >
                              <Globe className="h-3.5 w-3.5" />
                              {t("page.open_platform.themes.assign")}
                            </Button>
                          )}
                          <label className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                            <span>
                              {t("page.open_platform.themes.auto_update")}
                            </span>
                            <Switch
                              checked={Boolean(theme.auto_update)}
                              disabled={
                                !canWriteThemes ||
                                builtin ||
                                togglingAutoUpdateId === theme.id
                              }
                              onCheckedChange={(next) =>
                                void handleToggleAutoUpdate(theme, next)
                              }
                              aria-label={`${t("page.open_platform.themes.auto_update")} ${theme.id}`}
                            />
                          </label>
                          {canWriteThemes && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              className="h-7 text-xs text-destructive"
                              disabled={builtin}
                              onClick={() =>
                                setStepUpAction({ kind: "delete", theme })
                              }
                              aria-label={`${t("page.open_platform.themes.delete")} ${theme.id}`}
                              data-testid={`theme-delete-btn-${theme.id}`}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* Upload .urtheme Package Dialog */}
      <Dialog
        open={uploadOpen}
        onOpenChange={(open) => {
          setUploadOpen(open);
          if (!open) setUploadFile(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.themes.upload_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.themes.upload_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleUploadSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label
                htmlFor="urtheme-package-file"
                className="text-xs font-medium"
              >
                {t("page.open_platform.themes.upload_file_label")}
              </label>
              <Input
                id="urtheme-package-file"
                type="file"
                accept=".urtheme"
                onChange={(e) => setUploadFile(e.target.files?.[0] ?? null)}
                required
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setUploadOpen(false);
                  setUploadFile(null);
                }}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={!uploadFile || uploading}>
                {t("page.open_platform.themes.upload_submit")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Assign Theme to Platform / Domain Dialog */}
      <Dialog
        open={Boolean(assignTheme)}
        onOpenChange={(open) => {
          if (!open) setAssignTheme(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.themes.assign_title", {
                name: assignTheme ? getThemeName(assignTheme) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.themes.assign_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleAssignSubmit} className="space-y-4">
            {assignTheme?.theme_type === "app" && (
              <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive flex items-start gap-2">
                <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5" />
                <span>{t("page.open_platform.themes.app_spa_warning")}</span>
              </div>
            )}

            <div className="flex flex-col gap-2">
              <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                <input
                  type="radio"
                  name="theme_assign_scope"
                  value="platform"
                  checked={assignScope === "platform"}
                  onChange={() => setAssignScope("platform")}
                />
                <span>{t("page.open_platform.themes.scope_platform")}</span>
              </label>
              <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                <input
                  type="radio"
                  name="theme_assign_scope"
                  value="domain"
                  checked={assignScope === "domain"}
                  onChange={() => setAssignScope("domain")}
                />
                <span>{t("page.open_platform.themes.scope_domain")}</span>
              </label>
            </div>

            {assignScope === "domain" && (
              <div className="space-y-1.5">
                <label
                  htmlFor="theme-assign-domain-input"
                  className="text-xs font-medium text-muted-foreground"
                >
                  {t("page.open_platform.themes.domain_select_label")}
                </label>
                {domains.length > 0 ? (
                  <select
                    id="theme-assign-domain-input"
                    value={assignDomainId}
                    onChange={(e) => setAssignDomainId(e.target.value)}
                    className="flex h-9 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs"
                    required
                  >
                    <option value="">
                      {t("page.open_platform.themes.domain_select_placeholder")}
                    </option>
                    {domains.map((d) => (
                      <option key={d.id} value={String(d.id)}>
                        {d.name} (#{d.id})
                      </option>
                    ))}
                  </select>
                ) : (
                  <Input
                    id="theme-assign-domain-input"
                    type="number"
                    min={1}
                    value={assignDomainId}
                    onChange={(e) => setAssignDomainId(e.target.value)}
                    placeholder={t(
                      "page.open_platform.themes.domain_id_placeholder",
                    )}
                    required
                  />
                )}
              </div>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setAssignTheme(null)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit">
                {t("page.open_platform.themes.assign_proceed")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Live Skin / App Preview Modal */}
      <Dialog
        open={Boolean(previewTheme)}
        onOpenChange={(open) => {
          if (!open) {
            setPreviewTheme(null);
            setPreviewTokens({});
            setPreviewImageError(false);
          }
        }}
      >
        <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Eye className="h-4 w-4 text-primary" />
              {t("page.open_platform.themes.preview_title", {
                name: previewTheme ? getThemeName(previewTheme) : "",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("page.open_platform.themes.preview_desc")}
            </DialogDescription>
          </DialogHeader>

          {previewTheme && (
            <div className="space-y-4">
              {loadingPreview ? (
                <Skeleton className="h-48 w-full" />
              ) : previewTheme.theme_type === "app" ? (
                <>
                  <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive flex items-start gap-2">
                    <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5" />
                    <span>
                      {t("page.open_platform.themes.preview_app_notice")}
                    </span>
                  </div>

                  <div className="space-y-2">
                    <div className="text-xs font-medium text-muted-foreground">
                      {t("page.open_platform.themes.preview_screenshot_title")}
                    </div>
                    {!previewImageError ? (
                      <img
                        src={`/api/v1/console/themes/${encodeURIComponent(previewTheme.id)}/preview.png`}
                        alt={t(
                          "page.open_platform.themes.preview_screenshot_alt",
                          {
                            name: getThemeName(previewTheme),
                          },
                        )}
                        onError={() => setPreviewImageError(true)}
                        data-testid={`theme-preview-screenshot-${previewTheme.id}`}
                        className="w-full max-h-80 object-contain rounded-md border bg-muted/20"
                      />
                    ) : (
                      <div
                        data-testid={`theme-preview-screenshot-fallback-${previewTheme.id}`}
                        className="flex flex-col items-center justify-center gap-2 rounded-md border border-dashed bg-muted/20 py-10 px-4 text-xs text-muted-foreground text-center"
                      >
                        <ImageOff className="h-6 w-6 opacity-60" />
                        <span>
                          {t(
                            "page.open_platform.themes.preview_screenshot_unavailable",
                          )}
                        </span>
                      </div>
                    )}
                  </div>

                  <div className="rounded-md border bg-muted/20 p-3 space-y-2.5">
                    <p className="text-xs text-muted-foreground">
                      {t("page.open_platform.themes.preview_sandbox_notice")}
                    </p>
                    <Button
                      type="button"
                      size="sm"
                      className="gap-1.5 text-xs"
                      disabled={startingPreviewSession}
                      onClick={() => void handleTryPreviewSession(previewTheme)}
                      data-testid={`theme-preview-session-btn-${previewTheme.id}`}
                    >
                      <Play className="h-3.5 w-3.5" />
                      {startingPreviewSession
                        ? t(
                            "page.open_platform.themes.preview_try_session_loading",
                          )
                        : t("page.open_platform.themes.preview_try_session")}
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  {/* Live Vellum Preview Card applying CSS tokens */}
                  <div
                    data-testid={`theme-preview-card-${previewTheme.id}`}
                    style={{
                      ...previewCardStyle,
                      backgroundColor: "var(--vellum-ground, #faf9f5)",
                      color: "var(--vellum-ink, #18181b)",
                      borderColor: "var(--vellum-border, #e2e0d8)",
                      borderRadius: "var(--vellum-radius-lg, 0.75rem)",
                    }}
                    className="border p-4 shadow-xs transition-colors"
                  >
                    <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                      <div
                        style={{
                          backgroundColor:
                            "var(--vellum-surface-muted, #f4f3ef)",
                          borderColor: "var(--vellum-border-subtle, #e8e6df)",
                          borderRadius: "var(--vellum-radius-md, 0.5rem)",
                        }}
                        className="border p-3 space-y-2"
                      >
                        <div className="text-xs font-semibold">Vellum Mail</div>
                        <button
                          type="button"
                          style={{
                            backgroundColor: "var(--vellum-cta, #2563eb)",
                            color: "var(--vellum-cta-ink, #ffffff)",
                            borderRadius: "var(--vellum-radius-sm, 0.375rem)",
                          }}
                          className="w-full px-2.5 py-1.5 text-xs font-medium text-left"
                        >
                          {t("page.open_platform.themes.preview_compose")}
                        </button>
                        <div
                          style={{
                            color: "var(--vellum-ink-muted, #71717a)",
                          }}
                          className="text-[11px] space-y-1 pt-1"
                        >
                          <div>INBOX · 12</div>
                          <div>Sent</div>
                          <div>Archive</div>
                        </div>
                      </div>

                      <div
                        style={{
                          backgroundColor: "var(--vellum-surface, #ffffff)",
                          borderColor: "var(--vellum-border, #e2e0d8)",
                          borderRadius: "var(--vellum-radius-md, 0.5rem)",
                        }}
                        className="sm:col-span-2 border p-3 space-y-2.5"
                      >
                        <div
                          style={{
                            borderColor:
                              "var(--vellum-border-subtle, #e8e6df)",
                          }}
                          className="border-b pb-2 flex items-center justify-between gap-2"
                        >
                          <div className="text-xs font-semibold">
                            {t("page.open_platform.themes.preview_sample_subj")}
                          </div>
                          <span
                            style={{
                              backgroundColor:
                                "var(--vellum-surface-subtle, #f0efe9)",
                              color: "var(--vellum-ink-secondary, #3f3f46)",
                            }}
                            className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                          >
                            v{getThemeVersion(previewTheme)}
                          </span>
                        </div>
                        <p
                          style={{
                            color: "var(--vellum-ink-secondary, #3f3f46)",
                          }}
                          className="text-xs leading-relaxed"
                        >
                          {t("page.open_platform.themes.preview_sample_body")}
                        </p>
                      </div>
                    </div>
                  </div>

                  {Object.keys(previewTokens).length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-xs font-medium text-muted-foreground">
                        {t("page.open_platform.themes.preview_tokens_title")}
                      </div>
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5 text-[11px] font-mono">
                        {Object.entries(previewTokens).map(([k, v]) => (
                          <div
                            key={k}
                            className="flex items-center justify-between gap-2 rounded border px-2 py-1 bg-muted/20"
                          >
                            <span className="truncate">{k}</span>
                            <span className="text-muted-foreground truncate">
                              {v}
                            </span>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          <DialogFooter className="flex flex-wrap items-center justify-between gap-2 sm:justify-between">
            {previewTheme && previewTheme.theme_type !== "app" ? (
              <a
                href={`/webmail/?preview_theme=${encodeURIComponent(previewTheme.id)}`}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1.5 text-xs font-medium text-primary underline underline-offset-4"
                data-testid={`theme-preview-webmail-link-${previewTheme.id}`}
              >
                <ExternalLink className="h-3.5 w-3.5" />
                {t("page.open_platform.themes.preview_open_webmail")}
              </a>
            ) : (
              <span />
            )}
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setPreviewTheme(null);
                setPreviewTokens({});
                setPreviewImageError(false);
              }}
            >
              {t("action.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <StepUpDialog
        open={Boolean(stepUpAction)}
        onOpenChange={(open) => {
          if (!open) setStepUpAction(null);
        }}
        title={
          stepUpAction?.kind === "assign" &&
          stepUpAction.theme.theme_type === "app"
            ? t("page.open_platform.themes.step_up_app_assign_title")
            : undefined
        }
        description={
          stepUpAction?.kind === "assign" &&
          stepUpAction.theme.theme_type === "app"
            ? t("page.open_platform.themes.step_up_app_assign_desc", {
                name: getThemeName(stepUpAction.theme),
              })
            : t("page.open_platform.themes.step_up_desc")
        }
        onVerified={(tok) => void handleStepUpVerified(tok)}
      />
    </div>
  );
}
