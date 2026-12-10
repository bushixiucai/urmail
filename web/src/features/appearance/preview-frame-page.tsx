import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  Check,
  CheckSquare,
  Clock,
  FileText,
  Home,
  Inbox,
  LogIn,
  Mail,
  PenSquare,
  Plus,
  Search,
  Send,
  Star,
  StickyNote,
  Trash2,
  Users,
} from "lucide-react";
import "@/features/webmail-next/theme-default.css";
import {
  applySkinTokensToDocument,
  resolveMergedSkinTokens,
} from "@/features/webmail-next/theme-tokens";
import {
  getPreviewSampleData,
  type PreviewFolderId,
} from "./preview-sample-data";
import { BUILTIN_DEFAULT_THEME_ID } from "./builtin-theme";
import type {
  FontStackPreset,
  PreviewFrameSnapshot,
  PreviewView,
  RadiusPreset,
} from "./types";

const DEFAULT_SNAPSHOT: PreviewFrameSnapshot = {
  type: "urmail:appearance-preview",
  view: "webmail",
  colorMode: "light",
  viewport: "desktop",
  themeId: BUILTIN_DEFAULT_THEME_ID,
  identity: {
    site_name: "urMail",
    primary_color_light: "",
    primary_color_dark: "",
  },
  options: {
    radius: "standard",
    font_stack: "system",
    color_mode_default: "system",
    density_default: "comfortable",
    layout: {
      sidebar: "full",
      list_row: "two_line",
      reading_pane: "flat",
      compose: "dock",
      topbar: "standalone",
    },
  },
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function getContrastForeground(hex: unknown): string | null {
  if (typeof hex !== "string") return null;
  const trimmed = hex.trim();
  const match6 = /^#([0-9a-fA-F]{6})$/.exec(trimmed);
  const match3 = /^#([0-9a-fA-F]{3})$/.exec(trimmed);
  let r = 0;
  let g = 0;
  let b = 0;
  if (match6) {
    const intVal = Number.parseInt(match6[1], 16);
    r = (intVal >> 16) & 255;
    g = (intVal >> 8) & 255;
    b = intVal & 255;
  } else if (match3) {
    r = Number.parseInt(match3[1][0] + match3[1][0], 16);
    g = Number.parseInt(match3[1][1] + match3[1][1], 16);
    b = Number.parseInt(match3[1][2] + match3[1][2], 16);
  } else {
    return null;
  }
  const toLinear = (c: number) => {
    const srgb = c / 255;
    return srgb <= 0.03928
      ? srgb / 12.92
      : Math.pow((srgb + 0.055) / 1.055, 2.4);
  };
  const lum =
    0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b);
  return lum > 0.179 ? "rgb(15 23 42)" : "rgb(255 255 255)";
}

function getRadiusValue(radius?: RadiusPreset): string {
  switch (radius) {
    case "sharp":
      return "4px";
    case "rounded":
      return "12px";
    default:
      return "6px";
  }
}

const UNSAFE_CSS_VALUE_RE = /[{};<>]|(?:url|expression|@import)\s*\(/i;

function isSafeCssColorOrGradient(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > 256) return false;
  return !UNSAFE_CSS_VALUE_RE.test(trimmed);
}

function isSafeSameOriginImageUrl(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const trimmed = value.trim();
  return (
    trimmed.startsWith("/") &&
    !trimmed.startsWith("//") &&
    !/[\r\n"'()<>\\]/.test(trimmed)
  );
}

function getFontStackFamily(fontStack?: FontStackPreset): string {
  switch (fontStack) {
    case "sans":
      return 'ui-sans-serif, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", "WenQuanYi Micro Hei", sans-serif';
    case "serif":
      return '"Georgia", "Songti SC", "STSong", "Noto Serif CJK SC", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", "WenQuanYi Micro Hei", serif';
    case "cjk":
      return '"PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", "WenQuanYi Micro Hei", sans-serif';
    default:
      return '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", "WenQuanYi Micro Hei", sans-serif';
  }
}

function folderIcon(id: PreviewFolderId) {
  switch (id) {
    case "inbox":
      return Inbox;
    case "starred":
      return Star;
    case "sent":
      return Send;
    case "drafts":
      return FileText;
    case "trash":
      return Trash2;
  }
}

export function PreviewFramePage() {
  const { i18n, t } = useTranslation();
  const [snapshot, setSnapshot] =
    useState<PreviewFrameSnapshot>(DEFAULT_SNAPSHOT);
  const [localViewOverride, setLocalViewOverride] =
    useState<PreviewView | null>(null);
  const [selectedEmailId, setSelectedEmailId] = useState<string>("sample-1");
  const [activeFolder, setActiveFolder] = useState<PreviewFolderId>("inbox");
  const [selectedNoteIdx, setSelectedNoteIdx] = useState<number>(0);
  const [selectedContactIdx, setSelectedContactIdx] = useState<number>(0);
  const [completedTaskIds, setCompletedTaskIds] = useState<Set<string>>(
    () => new Set(["t-3"]),
  );

  useEffect(() => {
    const handleMessage = (event: MessageEvent) => {
      if (event.origin !== window.location.origin) return;
      const data = event.data;
      if (!isRecord(data) || data.type !== "urmail:appearance-preview") return;
      setSnapshot(data as unknown as PreviewFrameSnapshot);
      setLocalViewOverride(null);
    };

    window.addEventListener("message", handleMessage);
    if (window.parent && window.parent !== window) {
      window.parent.postMessage(
        { type: "urmail:appearance-preview-ready" },
        window.location.origin,
      );
    }
    return () => {
      window.removeEventListener("message", handleMessage);
    };
  }, []);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const root = document.documentElement;
    if (snapshot.colorMode === "dark") {
      root.classList.add("dark");
    } else {
      root.classList.remove("dark");
    }
    return () => {
      root.classList.remove("dark");
    };
  }, [snapshot.colorMode]);

  const mergedTokens = useMemo(
    () =>
      resolveMergedSkinTokens({
        baseTokens: snapshot.tokens,
        styleVariations: snapshot.styleVariations,
        activeStyleVariation: snapshot.options.style_variation,
        tokenBindings: snapshot.tokenBindings,
        customOptions: snapshot.options.custom,
        identity: snapshot.identity,
      }),
    [snapshot],
  );

  useEffect(() => {
    return applySkinTokensToDocument(mergedTokens, "urmail-preview-tokens");
  }, [mergedTokens]);

  const activeView = localViewOverride ?? snapshot.view;

  const activeTokens =
    snapshot.colorMode === "dark" ? mergedTokens.dark : mergedTokens.light;
  const ctaForeground =
    (typeof activeTokens["--um-cta-foreground"] === "string" &&
      activeTokens["--um-cta-foreground"].trim()) ||
    getContrastForeground(activeTokens["--brand-primary"]) ||
    "var(--um-cta-foreground)";

  const locale = i18n?.language || "zh-CN";
  const sample = useMemo(() => getPreviewSampleData(locale), [locale]);
  const selectedEmail =
    sample.emails.find((item) => item.id === selectedEmailId) ??
    sample.emails[0];

  const layout = snapshot.options.layout ?? {};
  const sidebarMode = layout.sidebar ?? "full";
  const listRowMode = layout.list_row ?? "two_line";
  const readingPaneMode = layout.reading_pane ?? "flat";
  const composeMode = layout.compose ?? "dock";
  const topbarMode = layout.topbar ?? "standalone";
  const radiusPreset = snapshot.options.radius ?? "standard";
  const fontStackPreset = snapshot.options.font_stack ?? "system";
  const isMobile = snapshot.viewport === "mobile";

  const siteName = snapshot.identity.site_name?.trim() || "urMail";
  const logoUrl = snapshot.identity.logo_url?.trim();
  const radiusCss = getRadiusValue(radiusPreset);
  const fontFamily = getFontStackFamily(fontStackPreset);

  const containerWidthClass = isMobile
    ? "max-w-[390px] mx-auto w-full border-x"
    : "w-full";

  const previewTabsBar = (
    <div
      data-testid="preview-frame-view-tabs"
      className="fixed bottom-3 right-3 z-20 flex flex-wrap max-w-[92vw] items-center gap-1 rounded-full border px-1.5 py-1 shadow-md backdrop-blur-sm"
      style={{
        backgroundColor: "var(--um-surface)",
        borderColor: "var(--um-border)",
      }}
    >
      {(
        [
          {
            id: "home",
            icon: Home,
            label: t("appearance.customizer.preview_home", {
              defaultValue: "首页",
            }),
          },
          {
            id: "mail",
            icon: Mail,
            label: t("appearance.customizer.preview_mail", {
              defaultValue: "邮件",
            }),
          },
          {
            id: "compose",
            icon: PenSquare,
            label: t("appearance.customizer.preview_compose", {
              defaultValue: "写信",
            }),
          },
          {
            id: "calendar",
            icon: Calendar,
            label: t("appearance.customizer.preview_calendar", {
              defaultValue: "日历",
            }),
          },
          {
            id: "tasks",
            icon: CheckSquare,
            label: t("appearance.customizer.preview_tasks", {
              defaultValue: "任务",
            }),
          },
          {
            id: "notes",
            icon: FileText,
            label: t("appearance.customizer.preview_notes", {
              defaultValue: "笔记",
            }),
          },
          {
            id: "contacts",
            icon: Users,
            label: t("appearance.customizer.preview_contacts", {
              defaultValue: "通讯录",
            }),
          },
          {
            id: "login",
            icon: LogIn,
            label: t("appearance.customizer.preview_login", {
              defaultValue: "登录",
            }),
          },
        ] as const
      ).map((tab) => {
        const Icon = tab.icon;
        const isCurrent =
          tab.id === "mail"
            ? activeView === "mail" || activeView === "webmail"
            : activeView === tab.id;
        return (
          <button
            key={tab.id}
            type="button"
            onClick={() => setLocalViewOverride(tab.id)}
            className="inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-[11px] font-medium transition-colors cursor-pointer"
            style={{
              backgroundColor: isCurrent
                ? "var(--brand-primary)"
                : "transparent",
              color: isCurrent ? ctaForeground : "var(--um-ink-secondary)",
            }}
          >
            <Icon className="h-3 w-3" />
            <span>{tab.label}</span>
          </button>
        );
      })}
    </div>
  );

  if (activeView === "login") {
    const loginBg = snapshot.options.login_background;
    const taglineObj = snapshot.options.login_tagline;
    const tagline =
      (locale.toLowerCase().startsWith("zh")
        ? taglineObj?.["zh-CN"] || taglineObj?.en
        : taglineObj?.en || taglineObj?.["zh-CN"]) ||
      sample.loginDefaultTagline;

    const bgStyle: React.CSSProperties = { fontFamily };
    if (loginBg?.type === "solid" && isSafeCssColorOrGradient(loginBg.value)) {
      bgStyle.backgroundColor = loginBg.value.trim();
    } else if (
      loginBg?.type === "gradient" &&
      isSafeCssColorOrGradient(loginBg.value)
    ) {
      bgStyle.backgroundImage = loginBg.value.trim();
    } else if (
      loginBg?.type === "image" &&
      isSafeSameOriginImageUrl(loginBg.value)
    ) {
      bgStyle.backgroundImage = `url("${loginBg.value.trim()}")`;
      bgStyle.backgroundSize = "cover";
      bgStyle.backgroundPosition = "center";
    }

    return (
      <div
        data-testid="preview-frame-root"
        data-view="login"
        data-viewport={snapshot.viewport}
        data-color-mode={snapshot.colorMode}
        data-radius={radiusPreset}
        data-font-stack={fontStackPreset}
        className={`um-workspace-root min-h-screen flex items-center justify-center p-4 transition-colors ${containerWidthClass}`}
        style={bgStyle}
      >
        <div
          className="w-full max-w-sm border bg-[var(--um-surface)] p-6 shadow-sm"
          style={{
            borderRadius: radiusCss,
            borderColor: "var(--um-border)",
          }}
        >
          <div className="mb-6 flex flex-col items-center text-center gap-2">
            {logoUrl ? (
              <img
                src={logoUrl}
                alt={siteName}
                className="h-10 max-w-[160px] object-contain"
              />
            ) : (
              <div
                className="flex h-10 w-10 items-center justify-center font-semibold"
                style={{
                  backgroundColor: "var(--brand-primary)",
                  color: ctaForeground,
                  borderRadius: radiusCss,
                }}
              >
                <Mail className="h-5 w-5" />
              </div>
            )}
            <h1 className="text-lg font-semibold tracking-tight">{siteName}</h1>
            <p className="text-xs text-[var(--um-ink-secondary)]">{tagline}</p>
          </div>

          <div className="space-y-3">
            <div className="space-y-1">
              <label className="block text-xs font-medium">
                {sample.loginEmailLabel}
              </label>
              <input
                type="email"
                readOnly
                value="user@example.com"
                className="w-full border bg-transparent px-3 py-2 text-xs outline-none"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--um-border)",
                }}
              />
            </div>
            <div className="space-y-1">
              <label className="block text-xs font-medium">
                {sample.loginPasswordLabel}
              </label>
              <input
                type="password"
                readOnly
                value="••••••••••••"
                className="w-full border bg-transparent px-3 py-2 text-xs outline-none"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--um-border)",
                }}
              />
            </div>
            <button
              type="button"
              className="w-full py-2 text-xs font-medium transition-opacity hover:opacity-90"
              style={{
                backgroundColor: "var(--brand-primary)",
                color: ctaForeground,
                borderRadius: radiusCss,
              }}
            >
              {sample.loginButtonLabel}
            </button>
          </div>
        </div>
        {previewTabsBar}
      </div>
    );
  }

  return (
    <div
      data-testid="preview-frame-root"
      data-view={activeView}
      data-viewport={snapshot.viewport}
      data-color-mode={snapshot.colorMode}
      data-layout-sidebar={sidebarMode}
      data-layout-list-row={listRowMode}
      data-layout-reading-pane={readingPaneMode}
      data-layout-compose={composeMode}
      data-layout-topbar={topbarMode}
      data-radius={radiusPreset}
      data-font-stack={fontStackPreset}
      className={`um-workspace-root min-h-screen flex flex-col ${containerWidthClass}`}
      style={{ fontFamily }}
    >
      {(topbarMode === "standalone" || isMobile) && (
        <header
          className="flex h-12 shrink-0 items-center justify-between border-b px-4"
          style={{
            borderColor: "var(--um-border)",
            backgroundColor: "var(--um-surface)",
          }}
        >
          <div className="flex items-center gap-2.5">
            {logoUrl ? (
              <img
                src={logoUrl}
                alt={siteName}
                className="h-6 max-w-[120px] object-contain"
              />
            ) : (
              <span
                className="flex h-6 w-6 items-center justify-center"
                style={{
                  backgroundColor: "var(--brand-primary)",
                  color: ctaForeground,
                  borderRadius: radiusCss,
                }}
              >
                <Mail className="h-3.5 w-3.5" />
              </span>
            )}
            <span className="text-sm font-semibold">{siteName}</span>
          </div>
          {!isMobile && (
            <div
              className="flex w-64 items-center gap-2 border px-2.5 py-1 text-xs text-[var(--um-ink-secondary)]"
              style={{ borderRadius: radiusCss }}
            >
              <Search className="h-3.5 w-3.5 shrink-0" />
              <span className="truncate">{sample.searchPlaceholder}</span>
            </div>
          )}
          <div
            className="h-6 w-6 rounded-full text-[11px] font-medium flex items-center justify-center"
            style={{
              backgroundColor: "var(--brand-primary)",
              color: ctaForeground,
            }}
          >
            U
          </div>
        </header>
      )}

      <div className="flex flex-1 min-h-0">
        {/* WorkspaceShell-style Navigation Rail */}
        {!isMobile && (
          <aside
            data-testid="preview-workspace-rail"
            className={`shrink-0 border-r flex flex-col gap-2 py-3 px-2 ${
              sidebarMode === "floating"
                ? "m-2 rounded-lg border shadow-sm"
                : ""
            } w-14 items-center`}
            style={{
              borderColor: "var(--um-border)",
              backgroundColor: "var(--um-surface-muted)",
              borderRadius: sidebarMode === "floating" ? radiusCss : undefined,
            }}
          >
            {topbarMode === "merged" && (
              <div className="mb-1 flex items-center justify-center">
                {logoUrl ? (
                  <img
                    src={logoUrl}
                    alt={siteName}
                    className="h-6 w-6 object-contain"
                  />
                ) : (
                  <span
                    className="flex h-7 w-7 items-center justify-center"
                    style={{
                      backgroundColor: "var(--brand-primary)",
                      color: ctaForeground,
                      borderRadius: radiusCss,
                    }}
                  >
                    <Mail className="h-3.5 w-3.5" />
                  </span>
                )}
              </div>
            )}

            {(
              [
                {
                  id: "home",
                  icon: Home,
                  label: t("appearance.customizer.preview_home", {
                    defaultValue: "首页",
                  }),
                },
                {
                  id: "mail",
                  icon: Mail,
                  label: t("appearance.customizer.preview_mail", {
                    defaultValue: "邮件",
                  }),
                },
                {
                  id: "calendar",
                  icon: Calendar,
                  label: t("appearance.customizer.preview_calendar", {
                    defaultValue: "日历",
                  }),
                },
                {
                  id: "tasks",
                  icon: CheckSquare,
                  label: t("appearance.customizer.preview_tasks", {
                    defaultValue: "任务",
                  }),
                },
                {
                  id: "notes",
                  icon: FileText,
                  label: t("appearance.customizer.preview_notes", {
                    defaultValue: "笔记",
                  }),
                },
                {
                  id: "contacts",
                  icon: Users,
                  label: t("appearance.customizer.preview_contacts", {
                    defaultValue: "通讯录",
                  }),
                },
              ] as const
            ).map((navItem) => {
              const Icon = navItem.icon;
              const isCurrent =
                navItem.id === "mail"
                  ? activeView === "mail" ||
                    activeView === "webmail" ||
                    activeView === "compose"
                  : activeView === navItem.id;
              return (
                <button
                  key={navItem.id}
                  type="button"
                  title={navItem.label}
                  onClick={() => setLocalViewOverride(navItem.id)}
                  className="flex flex-col items-center justify-center gap-0.5 w-10 h-10 transition-colors cursor-pointer"
                  style={{
                    borderRadius: radiusCss,
                    backgroundColor: isCurrent
                      ? "var(--um-brand-soft)"
                      : "transparent",
                    color: isCurrent
                      ? "var(--brand-primary)"
                      : "var(--um-ink-secondary)",
                  }}
                >
                  <Icon className="h-4 w-4 shrink-0" />
                  <span className="text-[9px] font-medium leading-none truncate max-w-[38px]">
                    {navItem.label}
                  </span>
                </button>
              );
            })}
          </aside>
        )}

        {/* Contextual Mail Folders Sidebar (shown in mail / compose on desktop) */}
        {!isMobile &&
          (activeView === "mail" ||
            activeView === "webmail" ||
            activeView === "compose") && (
            <aside
              className={`shrink-0 border-r flex flex-col gap-3 p-2.5 ${
                sidebarMode === "rail"
                  ? "w-14 items-center"
                  : sidebarMode === "floating"
                    ? "w-44 my-2 mr-2 rounded-lg border shadow-sm"
                    : "w-44"
              }`}
              style={{
                borderColor: "var(--um-border)",
                backgroundColor: "var(--um-surface-muted)",
                borderRadius:
                  sidebarMode === "floating" ? radiusCss : undefined,
              }}
            >
              <button
                type="button"
                onClick={() => setLocalViewOverride("compose")}
                className="flex items-center justify-center gap-1.5 px-3 py-1.5 text-xs font-medium cursor-pointer"
                style={{
                  backgroundColor: "var(--brand-primary)",
                  color: ctaForeground,
                  borderRadius: radiusCss,
                }}
              >
                <PenSquare className="h-3.5 w-3.5 shrink-0" />
                {sidebarMode !== "rail" && <span>{sample.composeLabel}</span>}
              </button>

              <nav className="space-y-0.5 w-full">
                {sample.folders.map((folder) => {
                  const Icon = folderIcon(folder.id);
                  const active = activeFolder === folder.id;
                  return (
                    <button
                      key={folder.id}
                      type="button"
                      onClick={() => setActiveFolder(folder.id)}
                      className={`w-full flex items-center gap-2 px-2.5 py-1.5 text-xs transition-colors cursor-pointer ${
                        sidebarMode === "rail"
                          ? "justify-center"
                          : "justify-between"
                      }`}
                      style={{
                        borderRadius: radiusCss,
                        backgroundColor: active
                          ? "var(--um-brand-soft)"
                          : "transparent",
                        color: active ? "var(--brand-primary)" : "inherit",
                      }}
                    >
                      <span className="flex items-center gap-2 min-w-0">
                        <Icon className="h-3.5 w-3.5 shrink-0" />
                        {sidebarMode !== "rail" && (
                          <span className="truncate">{folder.label}</span>
                        )}
                      </span>
                      {sidebarMode !== "rail" && folder.unreadCount ? (
                        <span className="text-[11px] font-semibold">
                          {folder.unreadCount}
                        </span>
                      ) : null}
                    </button>
                  );
                })}
              </nav>
            </aside>
          )}

        <div
          className={`flex-1 min-w-0 ${
            activeView === "mail" || activeView === "webmail"
              ? `grid ${isMobile ? "grid-cols-1" : "grid-cols-12"}`
              : activeView === "notes" || activeView === "contacts"
                ? `grid ${isMobile ? "grid-cols-1" : "grid-cols-12"}`
                : "overflow-y-auto p-5"
          }`}
        >
          {activeView === "home" ? (
            <div className="max-w-4xl mx-auto space-y-4">
              <div
                className="border p-4 flex flex-wrap items-center justify-between gap-3"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface)",
                }}
              >
                <div>
                  <h2 className="text-base font-semibold">
                    {t("appearance.customizer.preview_home_greeting", {
                      defaultValue: "欢迎回到 {{site}}",
                      site: siteName,
                    })}
                  </h2>
                  <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
                    {t("appearance.customizer.preview_home_summary", {
                      defaultValue: "今日有 3 封未读邮件与 2 项待处理日程。",
                    })}
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => setLocalViewOverride("compose")}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium cursor-pointer"
                  style={{
                    backgroundColor: "var(--brand-primary)",
                    color: ctaForeground,
                    borderRadius: radiusCss,
                  }}
                >
                  <PenSquare className="h-3.5 w-3.5" />
                  <span>{sample.composeLabel}</span>
                </button>
              </div>

              {/* Workspace Widget Grid */}
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                {[
                  {
                    label: t("appearance.customizer.preview_widget_unread", {
                      defaultValue: "未读邮件",
                    }),
                    value: "3",
                    view: "mail" as const,
                  },
                  {
                    label: t("appearance.customizer.preview_widget_events", {
                      defaultValue: "今日日程",
                    }),
                    value: "2",
                    view: "calendar" as const,
                  },
                  {
                    label: t("appearance.customizer.preview_widget_tasks", {
                      defaultValue: "待办任务",
                    }),
                    value: "4",
                    view: "tasks" as const,
                  },
                ].map((widget) => (
                  <button
                    key={widget.label}
                    type="button"
                    onClick={() => setLocalViewOverride(widget.view)}
                    className="border p-3 text-left transition-colors hover:opacity-90 cursor-pointer"
                    style={{
                      borderRadius: radiusCss,
                      borderColor: "var(--um-border)",
                      backgroundColor: "var(--um-surface)",
                    }}
                  >
                    <div className="text-xs text-[var(--um-ink-secondary)]">
                      {widget.label}
                    </div>
                    <div
                      className="text-lg font-semibold mt-1"
                      style={{ color: "var(--brand-primary)" }}
                    >
                      {widget.value}
                    </div>
                  </button>
                ))}
              </div>

              <div
                className={`grid gap-3 ${isMobile ? "grid-cols-1" : "grid-cols-2"}`}
              >
                <div
                  className="border divide-y"
                  style={{
                    borderRadius: radiusCss,
                    borderColor: "var(--um-border)",
                    backgroundColor: "var(--um-surface)",
                  }}
                >
                  <div className="px-3.5 py-2 text-xs font-semibold flex items-center gap-1.5">
                    <Mail
                      className="h-3.5 w-3.5"
                      style={{ color: "var(--brand-primary)" }}
                    />
                    <span>
                      {t("appearance.customizer.preview_widget_recent_mail", {
                        defaultValue: "最新邮件",
                      })}
                    </span>
                  </div>
                  {sample.emails.slice(0, 3).map((email) => (
                    <div
                      key={email.id}
                      className="px-3.5 py-2.5 flex items-center justify-between gap-2 text-xs"
                    >
                      <div className="min-w-0">
                        <div className="font-medium truncate">
                          {email.subject}
                        </div>
                        <div className="text-[11px] text-[var(--um-ink-secondary)] truncate">
                          {email.senderName} · {email.snippet}
                        </div>
                      </div>
                      <span className="text-[11px] shrink-0 text-[var(--um-ink-secondary)]">
                        {email.time}
                      </span>
                    </div>
                  ))}
                </div>

                <div
                  className="border divide-y"
                  style={{
                    borderRadius: radiusCss,
                    borderColor: "var(--um-border)",
                    backgroundColor: "var(--um-surface)",
                  }}
                >
                  <div className="px-3.5 py-2 text-xs font-semibold flex items-center gap-1.5">
                    <Calendar
                      className="h-3.5 w-3.5"
                      style={{ color: "var(--brand-primary)" }}
                    />
                    <span>
                      {t("appearance.customizer.preview_widget_upcoming", {
                        defaultValue: "即将开始",
                      })}
                    </span>
                  </div>
                  {[
                    {
                      time: "10:00",
                      title: t("appearance.customizer.preview_cal_event_1", {
                        defaultValue: "产品周会与外观评审",
                      }),
                    },
                    {
                      time: "14:30",
                      title: t("appearance.customizer.preview_cal_event_2", {
                        defaultValue: "安全策略同步",
                      }),
                    },
                    {
                      time: "16:00",
                      title: t("appearance.customizer.preview_cal_event_3", {
                        defaultValue: "发布前检查",
                      }),
                    },
                  ].map((ev) => (
                    <div
                      key={ev.time}
                      className="px-3.5 py-2.5 flex items-center gap-3 text-xs"
                    >
                      <span
                        className="text-[11px] font-mono px-1.5 py-0.5"
                        style={{
                          borderRadius: radiusCss,
                          backgroundColor: "var(--um-brand-soft)",
                          color: "var(--brand-primary)",
                        }}
                      >
                        {ev.time}
                      </span>
                      <span className="truncate font-medium">{ev.title}</span>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          ) : activeView === "calendar" ? (
            <div className="max-w-4xl mx-auto space-y-4">
              <div className="flex items-center justify-between">
                <div>
                  <h2 className="text-base font-semibold">
                    {t("appearance.customizer.preview_calendar_heading", {
                      defaultValue: "2026 年 12 月",
                    })}
                  </h2>
                  <p className="text-xs text-[var(--um-ink-secondary)]">
                    {t("appearance.customizer.preview_calendar_subheading", {
                      defaultValue: "团队日程与会议室安排",
                    })}
                  </p>
                </div>
                <button
                  type="button"
                  className="inline-flex items-center gap-1 px-3 py-1.5 text-xs font-medium"
                  style={{
                    backgroundColor: "var(--brand-primary)",
                    color: ctaForeground,
                    borderRadius: radiusCss,
                  }}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>
                    {t("appearance.customizer.preview_calendar_new", {
                      defaultValue: "新建日程",
                    })}
                  </span>
                </button>
              </div>
              <div
                className="border overflow-hidden"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface)",
                }}
              >
                <div
                  className="grid grid-cols-7 border-b text-[11px] font-medium text-center py-2 text-[var(--um-ink-secondary)]"
                  style={{
                    borderColor: "var(--um-border)",
                    backgroundColor: "var(--um-surface-muted)",
                  }}
                >
                  {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map(
                    (d) => (
                      <div key={d}>{d}</div>
                    ),
                  )}
                </div>
                <div className="grid grid-cols-7 divide-x divide-y">
                  {Array.from({ length: 14 }, (_, idx) => {
                    const day = idx + 7;
                    const isToday = day === 8;
                    const hasEvent = day === 8 || day === 10 || day === 12;
                    return (
                      <div
                        key={day}
                        className="min-h-[76px] p-1.5 text-xs flex flex-col gap-1"
                        style={{ borderColor: "var(--um-border)" }}
                      >
                        <span
                          className="inline-flex h-5 w-5 items-center justify-center text-[11px] font-medium"
                          style={{
                            borderRadius: "9999px",
                            backgroundColor: isToday
                              ? "var(--brand-primary)"
                              : "transparent",
                            color: isToday ? ctaForeground : "inherit",
                          }}
                        >
                          {day}
                        </span>
                        {hasEvent && (
                          <div
                            className="px-1.5 py-0.5 text-[10px] font-medium truncate"
                            style={{
                              borderRadius: radiusCss,
                              backgroundColor: "var(--um-brand-soft)",
                              color: "var(--brand-primary)",
                            }}
                          >
                            {day === 8
                              ? t("appearance.customizer.preview_cal_event_1", {
                                  defaultValue: "产品周会",
                                })
                              : day === 10
                                ? t(
                                    "appearance.customizer.preview_cal_event_2",
                                    { defaultValue: "安全评审" },
                                  )
                                : t(
                                    "appearance.customizer.preview_cal_event_3",
                                    { defaultValue: "版本发布" },
                                  )}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>
          ) : activeView === "tasks" ? (
            <div className="max-w-3xl mx-auto space-y-4">
              <div className="flex items-center justify-between">
                <div>
                  <h2 className="text-base font-semibold">
                    {t("appearance.customizer.preview_tasks_heading", {
                      defaultValue: "我的任务",
                    })}
                  </h2>
                  <p className="text-xs text-[var(--um-ink-secondary)]">
                    {t("appearance.customizer.preview_tasks_subheading", {
                      defaultValue: "按优先级与截止时间跟踪团队待办",
                    })}
                  </p>
                </div>
                <button
                  type="button"
                  className="inline-flex items-center gap-1 px-3 py-1.5 text-xs font-medium"
                  style={{
                    backgroundColor: "var(--brand-primary)",
                    color: ctaForeground,
                    borderRadius: radiusCss,
                  }}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>
                    {t("appearance.customizer.preview_tasks_new", {
                      defaultValue: "新建任务",
                    })}
                  </span>
                </button>
              </div>
              <div
                className="border divide-y"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface)",
                }}
              >
                {[
                  {
                    id: "t-1",
                    title: t("appearance.customizer.preview_task_1", {
                      defaultValue: "确认主题色板与暗色模式对比度",
                    }),
                    due: t("appearance.customizer.preview_due_today", {
                      defaultValue: "今天",
                    }),
                    priority: t("appearance.customizer.preview_prio_high", {
                      defaultValue: "高",
                    }),
                  },
                  {
                    id: "t-2",
                    title: t("appearance.customizer.preview_task_2", {
                      defaultValue: "更新企业域名登录页品牌标语",
                    }),
                    due: t("appearance.customizer.preview_due_tomorrow", {
                      defaultValue: "明天",
                    }),
                    priority: t("appearance.customizer.preview_prio_med", {
                      defaultValue: "中",
                    }),
                  },
                  {
                    id: "t-3",
                    title: t("appearance.customizer.preview_task_3", {
                      defaultValue: "完成插件目录多语言元数据校验",
                    }),
                    due: t("appearance.customizer.preview_due_done", {
                      defaultValue: "已完成",
                    }),
                    priority: t("appearance.customizer.preview_prio_low", {
                      defaultValue: "低",
                    }),
                  },
                ].map((task) => {
                  const done = completedTaskIds.has(task.id);
                  return (
                    <button
                      key={task.id}
                      type="button"
                      onClick={() => {
                        setCompletedTaskIds((prev) => {
                          const next = new Set(prev);
                          if (next.has(task.id)) next.delete(task.id);
                          else next.add(task.id);
                          return next;
                        });
                      }}
                      className="w-full px-4 py-3 flex items-center justify-between gap-3 text-left text-xs cursor-pointer"
                      style={{ borderColor: "var(--um-border)" }}
                    >
                      <div className="flex items-center gap-3 min-w-0">
                        <span
                          className="h-4 w-4 shrink-0 border flex items-center justify-center"
                          style={{
                            borderRadius: radiusCss,
                            borderColor: done
                              ? "var(--brand-primary)"
                              : "var(--um-border)",
                            backgroundColor: done
                              ? "var(--brand-primary)"
                              : "transparent",
                            color: ctaForeground,
                          }}
                        >
                          {done && <Check className="h-3 w-3" />}
                        </span>
                        <span
                          className={`truncate font-medium ${
                            done
                              ? "line-through text-[var(--um-ink-secondary)]"
                              : ""
                          }`}
                        >
                          {task.title}
                        </span>
                      </div>
                      <div className="flex items-center gap-2 shrink-0">
                        <span
                          className="px-1.5 py-0.5 text-[10px] font-medium"
                          style={{
                            borderRadius: radiusCss,
                            backgroundColor: "var(--um-brand-soft)",
                            color: "var(--brand-primary)",
                          }}
                        >
                          {task.priority}
                        </span>
                        <span className="inline-flex items-center gap-1 text-[11px] text-[var(--um-ink-secondary)]">
                          <Clock className="h-3 w-3" />
                          {task.due}
                        </span>
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          ) : activeView === "notes" ? (
            <>
              <div
                className={`${
                  isMobile ? "col-span-1" : "col-span-4 border-r"
                } overflow-y-auto divide-y`}
                style={{
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface)",
                }}
              >
                {[
                  {
                    title: t("appearance.customizer.preview_note_1_title", {
                      defaultValue: "工作台视觉规范备忘",
                    }),
                    updated: "10:15",
                    body: t("appearance.customizer.preview_note_1_body", {
                      defaultValue:
                        "# 工作台视觉规范\n\n- 主色 Token：`--brand-primary`\n- 纸面背景：`--um-surface`\n- 圆角支持 Sharp / Standard / Rounded 三档切换。",
                    }),
                  },
                  {
                    title: t("appearance.customizer.preview_note_2_title", {
                      defaultValue: "Q4 团队协作路线图",
                    }),
                    updated: "昨天",
                    body: t("appearance.customizer.preview_note_2_body", {
                      defaultValue:
                        "# Q4 路线图\n\n1. 统一邮箱工作台导航栏\n2. 完善多语言插件与主题元数据\n3. 发布桌面与移动端响应式预览",
                    }),
                  },
                ].map((note, idx) => {
                  const selected = idx === selectedNoteIdx;
                  return (
                    <button
                      key={note.title}
                      type="button"
                      onClick={() => setSelectedNoteIdx(idx)}
                      className="w-full text-left px-3.5 py-3 text-xs transition-colors cursor-pointer"
                      style={{
                        borderLeft: selected
                          ? "3px solid var(--brand-primary)"
                          : undefined,
                        backgroundColor: selected
                          ? "var(--um-brand-soft)"
                          : "transparent",
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-semibold truncate flex items-center gap-1.5">
                          <StickyNote className="h-3.5 w-3.5 shrink-0" />
                          <span className="truncate">{note.title}</span>
                        </span>
                        <span className="text-[11px] text-[var(--um-ink-secondary)] shrink-0">
                          {note.updated}
                        </span>
                      </div>
                      <p className="text-[11px] text-[var(--um-ink-secondary)] line-clamp-2 mt-1">
                        {note.body.replace(/[#\n]/g, " ")}
                      </p>
                    </button>
                  );
                })}
              </div>
              {!isMobile && (
                <main
                  className="col-span-8 p-5 overflow-y-auto"
                  style={{ backgroundColor: "var(--um-surface)" }}
                >
                  {(() => {
                    const notes = [
                      {
                        title: t("appearance.customizer.preview_note_1_title", {
                          defaultValue: "工作台视觉规范备忘",
                        }),
                        updated: "10:15",
                        body: t("appearance.customizer.preview_note_1_body", {
                          defaultValue:
                            "# 工作台视觉规范\n\n- 主色 Token：`--brand-primary`\n- 纸面背景：`--um-surface`\n- 圆角支持 Sharp / Standard / Rounded 三档切换。",
                        }),
                      },
                      {
                        title: t("appearance.customizer.preview_note_2_title", {
                          defaultValue: "Q4 团队协作路线图",
                        }),
                        updated: "昨天",
                        body: t("appearance.customizer.preview_note_2_body", {
                          defaultValue:
                            "# Q4 路线图\n\n1. 统一邮箱工作台导航栏\n2. 完善多语言插件与主题元数据\n3. 发布桌面与移动端响应式预览",
                        }),
                      },
                    ];
                    const activeNote = notes[selectedNoteIdx] ?? notes[0];
                    return (
                      <article className="space-y-3">
                        <div
                          className="border-b pb-2 flex items-center justify-between"
                          style={{ borderColor: "var(--um-border)" }}
                        >
                          <h2 className="text-base font-semibold">
                            {activeNote.title}
                          </h2>
                          <span className="text-xs text-[var(--um-ink-secondary)]">
                            {activeNote.updated}
                          </span>
                        </div>
                        <pre className="whitespace-pre-wrap font-sans text-xs leading-relaxed text-[var(--um-ink-secondary)]">
                          {activeNote.body}
                        </pre>
                      </article>
                    );
                  })()}
                </main>
              )}
            </>
          ) : activeView === "contacts" ? (
            <>
              <div
                className={`${
                  isMobile ? "col-span-1" : "col-span-5 border-r"
                } overflow-y-auto divide-y`}
                style={{
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface)",
                }}
              >
                {[
                  {
                    name: t("appearance.customizer.preview_contact_1_name", {
                      defaultValue: "林晓 (Claire Lin)",
                    }),
                    email: "linxiao@example.cn",
                    role: t("appearance.customizer.preview_contact_1_role", {
                      defaultValue: "产品设计负责人",
                    }),
                    dept: t("appearance.customizer.preview_contact_1_dept", {
                      defaultValue: "设计体验部",
                    }),
                  },
                  {
                    name: t("appearance.customizer.preview_contact_2_name", {
                      defaultValue: "陈默 (Mo Chen)",
                    }),
                    email: "chenmo@example.cn",
                    role: t("appearance.customizer.preview_contact_2_role", {
                      defaultValue: "平台架构师",
                    }),
                    dept: t("appearance.customizer.preview_contact_2_dept", {
                      defaultValue: "基础设施部",
                    }),
                  },
                  {
                    name: t("appearance.customizer.preview_contact_3_name", {
                      defaultValue: "安全审计组",
                    }),
                    email: "security@example.cn",
                    role: t("appearance.customizer.preview_contact_3_role", {
                      defaultValue: "安全与合规",
                    }),
                    dept: t("appearance.customizer.preview_contact_3_dept", {
                      defaultValue: "安全中心",
                    }),
                  },
                ].map((contact, idx) => {
                  const selected = idx === selectedContactIdx;
                  return (
                    <button
                      key={contact.email}
                      type="button"
                      onClick={() => setSelectedContactIdx(idx)}
                      className="w-full text-left px-3.5 py-3 text-xs flex items-center gap-3 transition-colors cursor-pointer"
                      style={{
                        borderLeft: selected
                          ? "3px solid var(--brand-primary)"
                          : undefined,
                        backgroundColor: selected
                          ? "var(--um-brand-soft)"
                          : "transparent",
                      }}
                    >
                      <div
                        className="h-8 w-8 shrink-0 rounded-full flex items-center justify-center text-xs font-semibold"
                        style={{
                          backgroundColor: "var(--brand-primary)",
                          color: ctaForeground,
                        }}
                      >
                        {contact.name.slice(0, 1).toUpperCase()}
                      </div>
                      <div className="min-w-0">
                        <div className="font-semibold truncate">
                          {contact.name}
                        </div>
                        <div className="text-[11px] text-[var(--um-ink-secondary)] truncate">
                          {contact.email}
                        </div>
                      </div>
                    </button>
                  );
                })}
              </div>
              {!isMobile && (
                <main
                  className="col-span-7 p-5 overflow-y-auto"
                  style={{ backgroundColor: "var(--um-surface)" }}
                >
                  {(() => {
                    const contacts = [
                      {
                        name: t(
                          "appearance.customizer.preview_contact_1_name",
                          {
                            defaultValue: "林晓 (Claire Lin)",
                          },
                        ),
                        email: "linxiao@example.cn",
                        role: t(
                          "appearance.customizer.preview_contact_1_role",
                          {
                            defaultValue: "产品设计负责人",
                          },
                        ),
                        dept: t(
                          "appearance.customizer.preview_contact_1_dept",
                          {
                            defaultValue: "设计体验部",
                          },
                        ),
                      },
                      {
                        name: t(
                          "appearance.customizer.preview_contact_2_name",
                          {
                            defaultValue: "陈默 (Mo Chen)",
                          },
                        ),
                        email: "chenmo@example.cn",
                        role: t(
                          "appearance.customizer.preview_contact_2_role",
                          {
                            defaultValue: "平台架构师",
                          },
                        ),
                        dept: t(
                          "appearance.customizer.preview_contact_2_dept",
                          {
                            defaultValue: "基础设施部",
                          },
                        ),
                      },
                      {
                        name: t(
                          "appearance.customizer.preview_contact_3_name",
                          {
                            defaultValue: "安全审计组",
                          },
                        ),
                        email: "security@example.cn",
                        role: t(
                          "appearance.customizer.preview_contact_3_role",
                          {
                            defaultValue: "安全与合规",
                          },
                        ),
                        dept: t(
                          "appearance.customizer.preview_contact_3_dept",
                          {
                            defaultValue: "安全中心",
                          },
                        ),
                      },
                    ];
                    const c = contacts[selectedContactIdx] ?? contacts[0];
                    return (
                      <div
                        className="border p-5 space-y-4"
                        style={{
                          borderRadius: radiusCss,
                          borderColor: "var(--um-border)",
                        }}
                      >
                        <div className="flex items-center gap-3">
                          <div
                            className="h-12 w-12 rounded-full flex items-center justify-center text-base font-semibold"
                            style={{
                              backgroundColor: "var(--brand-primary)",
                              color: ctaForeground,
                            }}
                          >
                            {c.name.slice(0, 1).toUpperCase()}
                          </div>
                          <div>
                            <h2 className="text-base font-semibold">
                              {c.name}
                            </h2>
                            <p className="text-xs text-[var(--um-ink-secondary)]">
                              {c.role} · {c.dept}
                            </p>
                          </div>
                        </div>
                        <dl
                          className="grid grid-cols-2 gap-3 text-xs pt-2 border-t"
                          style={{ borderColor: "var(--um-border)" }}
                        >
                          <div>
                            <dt className="text-[var(--um-ink-secondary)]">
                              {t(
                                "appearance.customizer.preview_contact_email",
                                {
                                  defaultValue: "邮箱",
                                },
                              )}
                            </dt>
                            <dd className="font-mono mt-0.5">{c.email}</dd>
                          </div>
                          <div>
                            <dt className="text-[var(--um-ink-secondary)]">
                              {t("appearance.customizer.preview_contact_dept", {
                                defaultValue: "部门",
                              })}
                            </dt>
                            <dd className="mt-0.5">{c.dept}</dd>
                          </div>
                        </dl>
                      </div>
                    );
                  })()}
                </main>
              )}
            </>
          ) : activeView === "compose" ? (
            <div
              className={`border shadow-sm overflow-hidden flex flex-col ${
                composeMode === "fullscreen"
                  ? "w-full min-h-[420px]"
                  : composeMode === "modal"
                    ? "max-w-xl mx-auto mt-4"
                    : "max-w-lg ml-auto mt-8"
              }`}
              style={{
                borderRadius: radiusCss,
                borderColor: "var(--um-border)",
                backgroundColor: "var(--um-surface)",
              }}
            >
              <div
                className="px-4 py-2.5 border-b flex items-center justify-between text-xs font-semibold"
                style={{
                  borderColor: "var(--um-border)",
                  backgroundColor: "var(--um-surface-muted)",
                }}
              >
                <span>{sample.composeLabel}</span>
                <span className="text-[11px] font-normal text-[var(--um-ink-secondary)]">
                  {composeMode}
                </span>
              </div>
              <div className="p-4 space-y-3 text-xs">
                <div
                  className="border-b pb-2 flex items-center gap-2"
                  style={{ borderColor: "var(--um-border)" }}
                >
                  <span className="text-[var(--um-ink-secondary)] w-12">
                    To:
                  </span>
                  <span>team@example.com</span>
                </div>
                <div
                  className="border-b pb-2 flex items-center gap-2"
                  style={{ borderColor: "var(--um-border)" }}
                >
                  <span className="text-[var(--um-ink-secondary)] w-12">
                    Subject:
                  </span>
                  <span className="font-medium">
                    {sample.emails[0]?.subject}
                  </span>
                </div>
                <p className="min-h-[140px] text-[var(--um-ink-secondary)] leading-relaxed">
                  {sample.emails[0]?.bodyParagraphs[0]}
                </p>
                <div className="flex justify-end">
                  <button
                    type="button"
                    className="px-4 py-1.5 text-xs font-medium"
                    style={{
                      backgroundColor: "var(--brand-primary)",
                      color: ctaForeground,
                      borderRadius: radiusCss,
                    }}
                  >
                    {t("action.send", { defaultValue: "发送" })}
                  </button>
                </div>
              </div>
            </div>
          ) : (
            <>
              <div
                className={`${
                  isMobile ? "col-span-1" : "col-span-5 border-r"
                } overflow-y-auto ${listRowMode === "card" ? "p-2 space-y-1.5" : "divide-y"}`}
                style={{ borderColor: "var(--um-border)" }}
              >
                {sample.emails.map((email) => {
                  const selected = email.id === selectedEmail.id;
                  return (
                    <button
                      key={email.id}
                      type="button"
                      onClick={() => setSelectedEmailId(email.id)}
                      className={`w-full text-left transition-colors ${
                        listRowMode === "compact"
                          ? "px-3 py-2"
                          : listRowMode === "card"
                            ? "p-3 border"
                            : "px-3.5 py-3"
                      }`}
                      style={{
                        borderRadius:
                          listRowMode === "card" ? radiusCss : undefined,
                        borderColor: "var(--um-border)",
                        borderLeft: selected
                          ? "3px solid var(--brand-primary)"
                          : undefined,
                        backgroundColor: selected
                          ? "var(--um-brand-soft)"
                          : "var(--um-surface)",
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {email.unread && (
                            <span
                              className="h-2 w-2 rounded-full shrink-0"
                              style={{
                                backgroundColor: "var(--brand-primary)",
                              }}
                            />
                          )}
                          <span
                            className={`text-xs truncate ${
                              email.unread ? "font-semibold" : "font-medium"
                            }`}
                          >
                            {email.senderName}
                          </span>
                        </div>
                        <span className="text-[11px] shrink-0 text-[var(--um-ink-secondary)]">
                          {email.time}
                        </span>
                      </div>
                      <div
                        className={`text-xs truncate mt-0.5 ${
                          email.unread ? "font-semibold" : ""
                        }`}
                      >
                        {email.subject}
                      </div>
                      {listRowMode !== "compact" && (
                        <div className="text-[11px] text-[var(--um-ink-secondary)] line-clamp-1 mt-0.5">
                          {email.snippet}
                        </div>
                      )}
                    </button>
                  );
                })}
              </div>

              {!isMobile && (
                <main
                  className={`col-span-7 overflow-y-auto ${
                    readingPaneMode === "card" ? "p-3" : "p-5"
                  }`}
                  style={{
                    backgroundColor:
                      readingPaneMode === "card"
                        ? "var(--um-surface-muted)"
                        : "var(--um-surface)",
                  }}
                >
                  <article
                    className={
                      readingPaneMode === "card" ? "border p-4 shadow-sm" : ""
                    }
                    style={
                      readingPaneMode === "card"
                        ? {
                            borderRadius: radiusCss,
                            borderColor: "var(--um-border)",
                            backgroundColor: "var(--um-surface)",
                          }
                        : undefined
                    }
                  >
                    <h2 className="text-base font-semibold leading-snug">
                      {selectedEmail.subject}
                    </h2>
                    <div
                      className="mt-2 flex items-center justify-between text-xs text-[var(--um-ink-secondary)] border-b pb-3"
                      style={{ borderColor: "var(--um-border)" }}
                    >
                      <span>
                        {selectedEmail.senderName} &lt;
                        {selectedEmail.senderEmail}&gt;
                      </span>
                      <span>{selectedEmail.time}</span>
                    </div>
                    <div className="mt-4 space-y-3 text-xs leading-relaxed">
                      {selectedEmail.bodyParagraphs.map((paragraph, index) => (
                        <p key={index}>{paragraph}</p>
                      ))}
                    </div>
                  </article>
                </main>
              )}
            </>
          )}
        </div>
      </div>
      {previewTabsBar}
    </div>
  );
}
