import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  FileText,
  Home,
  Inbox,
  LogIn,
  Mail,
  PenSquare,
  Search,
  Send,
  Star,
  Trash2,
} from "lucide-react";
import "@/features/webmail-next/theme-vellum.css";
import {
  applySkinTokensToDocument,
  resolveMergedSkinTokens,
} from "@/features/webmail-next/theme-tokens";
import {
  getPreviewSampleData,
  type PreviewFolderId,
} from "./preview-sample-data";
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
  themeId: "builtin-vellum",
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
    (typeof activeTokens["--vellum-cta-foreground"] === "string" &&
      activeTokens["--vellum-cta-foreground"].trim()) ||
    getContrastForeground(activeTokens["--brand-primary"]) ||
    "var(--vellum-cta-foreground)";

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
      className="fixed bottom-3 right-3 z-20 flex items-center gap-1 rounded-full border px-1.5 py-1 shadow-md backdrop-blur-sm"
      style={{
        backgroundColor: "var(--vellum-surface)",
        borderColor: "var(--vellum-border)",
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
              color: isCurrent ? ctaForeground : "var(--vellum-ink-secondary)",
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
    if (
      loginBg?.type === "solid" &&
      isSafeCssColorOrGradient(loginBg.value)
    ) {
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
        className={`webmail-vellum-root min-h-screen flex items-center justify-center p-4 transition-colors ${containerWidthClass}`}
        style={bgStyle}
      >
        <div
          className="w-full max-w-sm border bg-[var(--vellum-surface)] p-6 shadow-sm"
          style={{
            borderRadius: radiusCss,
            borderColor: "var(--vellum-border)",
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
            <p className="text-xs text-[var(--vellum-ink-secondary)]">
              {tagline}
            </p>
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
                  borderColor: "var(--vellum-border)",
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
                  borderColor: "var(--vellum-border)",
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
      className={`webmail-vellum-root min-h-screen flex flex-col ${containerWidthClass}`}
      style={{ fontFamily }}
    >
      {(topbarMode === "standalone" || isMobile) && (
        <header
          className="flex h-12 shrink-0 items-center justify-between border-b px-4"
          style={{
            borderColor: "var(--vellum-border)",
            backgroundColor: "var(--vellum-surface)",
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
              className="flex w-64 items-center gap-2 border px-2.5 py-1 text-xs text-[var(--vellum-ink-secondary)]"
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
        {!isMobile && (
          <aside
            className={`shrink-0 border-r flex flex-col gap-3 p-2.5 ${
              sidebarMode === "rail"
                ? "w-14 items-center"
                : sidebarMode === "floating"
                  ? "w-48 m-2 rounded-lg border shadow-sm"
                  : "w-48"
            }`}
            style={{
              borderColor: "var(--vellum-border)",
              backgroundColor: "var(--vellum-surface-muted)",
              borderRadius: sidebarMode === "floating" ? radiusCss : undefined,
            }}
          >
            {topbarMode === "merged" && (
              <div className="flex items-center gap-2 px-1 py-1">
                {logoUrl ? (
                  <img
                    src={logoUrl}
                    alt={siteName}
                    className="h-5 max-w-[100px] object-contain"
                  />
                ) : (
                  <span
                    className="flex h-5 w-5 items-center justify-center"
                    style={{
                      backgroundColor: "var(--brand-primary)",
                      color: ctaForeground,
                      borderRadius: radiusCss,
                    }}
                  >
                    <Mail className="h-3 w-3" />
                  </span>
                )}
                {sidebarMode !== "rail" && (
                  <span className="text-xs font-semibold truncate">
                    {siteName}
                  </span>
                )}
              </div>
            )}

            <button
              type="button"
              className="flex items-center justify-center gap-1.5 px-3 py-1.5 text-xs font-medium"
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
                    className={`w-full flex items-center gap-2 px-2.5 py-1.5 text-xs transition-colors ${
                      sidebarMode === "rail"
                        ? "justify-center"
                        : "justify-between"
                    }`}
                    style={{
                      borderRadius: radiusCss,
                      backgroundColor: active
                        ? "var(--vellum-brand-soft)"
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
            activeView === "home" || activeView === "compose"
              ? "overflow-y-auto p-5"
              : `grid ${isMobile ? "grid-cols-1" : "grid-cols-12"}`
          }`}
        >
          {activeView === "home" ? (
            <div className="max-w-3xl mx-auto space-y-4">
              <div
                className="border p-4"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--vellum-border)",
                  backgroundColor: "var(--vellum-surface)",
                }}
              >
                <h2 className="text-base font-semibold">
                  {t("appearance.customizer.preview_home_greeting", {
                    defaultValue: "欢迎回到 {{site}}",
                    site: siteName,
                  })}
                </h2>
                <p className="text-xs text-[var(--vellum-ink-secondary)] mt-1">
                  {t("appearance.customizer.preview_home_summary", {
                    defaultValue: "今日有 3 封未读邮件与 2 项待处理日程。",
                  })}
                </p>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                {sample.folders.slice(0, 3).map((folder) => (
                  <div
                    key={folder.id}
                    className="border p-3"
                    style={{
                      borderRadius: radiusCss,
                      borderColor: "var(--vellum-border)",
                      backgroundColor: "var(--vellum-surface)",
                    }}
                  >
                    <div className="text-xs text-[var(--vellum-ink-secondary)]">
                      {folder.label}
                    </div>
                    <div
                      className="text-lg font-semibold mt-1"
                      style={{ color: "var(--brand-primary)" }}
                    >
                      {folder.unreadCount ?? 0}
                    </div>
                  </div>
                ))}
              </div>
              <div
                className="border divide-y"
                style={{
                  borderRadius: radiusCss,
                  borderColor: "var(--vellum-border)",
                  backgroundColor: "var(--vellum-surface)",
                }}
              >
                {sample.emails.slice(0, 3).map((email) => (
                  <div
                    key={email.id}
                    className="px-3.5 py-2.5 flex items-center justify-between gap-2 text-xs"
                  >
                    <div className="min-w-0">
                      <div className="font-medium truncate">
                        {email.subject}
                      </div>
                      <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
                        {email.senderName} · {email.snippet}
                      </div>
                    </div>
                    <span className="text-[11px] shrink-0 text-[var(--vellum-ink-secondary)]">
                      {email.time}
                    </span>
                  </div>
                ))}
              </div>
            </div>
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
                borderColor: "var(--vellum-border)",
                backgroundColor: "var(--vellum-surface)",
              }}
            >
              <div
                className="px-4 py-2.5 border-b flex items-center justify-between text-xs font-semibold"
                style={{
                  borderColor: "var(--vellum-border)",
                  backgroundColor: "var(--vellum-surface-muted)",
                }}
              >
                <span>{sample.composeLabel}</span>
                <span className="text-[11px] font-normal text-[var(--vellum-ink-secondary)]">
                  {composeMode}
                </span>
              </div>
              <div className="p-4 space-y-3 text-xs">
                <div
                  className="border-b pb-2 flex items-center gap-2"
                  style={{ borderColor: "var(--vellum-border)" }}
                >
                  <span className="text-[var(--vellum-ink-secondary)] w-12">
                    To:
                  </span>
                  <span>team@example.com</span>
                </div>
                <div
                  className="border-b pb-2 flex items-center gap-2"
                  style={{ borderColor: "var(--vellum-border)" }}
                >
                  <span className="text-[var(--vellum-ink-secondary)] w-12">
                    Subject:
                  </span>
                  <span className="font-medium">
                    {sample.emails[0]?.subject}
                  </span>
                </div>
                <p className="min-h-[140px] text-[var(--vellum-ink-secondary)] leading-relaxed">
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
                style={{ borderColor: "var(--vellum-border)" }}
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
                        borderColor: "var(--vellum-border)",
                        borderLeft: selected
                          ? "3px solid var(--brand-primary)"
                          : undefined,
                        backgroundColor: selected
                          ? "var(--vellum-brand-soft)"
                          : "var(--vellum-surface)",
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
                        <span className="text-[11px] shrink-0 text-[var(--vellum-ink-secondary)]">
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
                        <div className="text-[11px] text-[var(--vellum-ink-secondary)] line-clamp-1 mt-0.5">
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
                        ? "var(--vellum-surface-muted)"
                        : "var(--vellum-surface)",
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
                            borderColor: "var(--vellum-border)",
                            backgroundColor: "var(--vellum-surface)",
                          }
                        : undefined
                    }
                  >
                    <h2 className="text-base font-semibold leading-snug">
                      {selectedEmail.subject}
                    </h2>
                    <div
                      className="mt-2 flex items-center justify-between text-xs text-[var(--vellum-ink-secondary)] border-b pb-3"
                      style={{ borderColor: "var(--vellum-border)" }}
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
