import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  FileText,
  Inbox,
  Mail,
  PenSquare,
  Search,
  Send,
  Star,
  Trash2,
} from "lucide-react";
import "@/features/webmail-next/theme-vellum.css";
import { applySkinTokensToDocument } from "@/features/webmail-next/theme-tokens";
import { getPreviewSampleData, type PreviewFolderId } from "./preview-sample-data";
import type {
  FontStackPreset,
  PreviewFrameSnapshot,
  RadiusPreset,
} from "./types";

const DEFAULT_SNAPSHOT: PreviewFrameSnapshot = {
  type: "urmail:appearance-preview",
  view: "webmail",
  colorMode: "light",
  viewport: "desktop",
  themeId: "vellum",
  identity: {
    site_name: "urMail",
    primary_color_light: "#2563eb",
    primary_color_dark: "#60a5fa",
  },
  options: {
    radius: "standard",
    font_stack: "system",
    color_mode_default: "light",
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

function hexToSoftRgba(hex: string, alpha: number): string | null {
  const normalized = hex.trim();
  const match = /^#([0-9a-fA-F]{6})$/.exec(normalized);
  if (!match) return null;
  const intVal = Number.parseInt(match[1], 16);
  const r = (intVal >> 16) & 255;
  const g = (intVal >> 8) & 255;
  const b = intVal & 255;
  return `rgba(${r}, ${g}, ${b}, ${alpha})`;
}

function buildMergedPreviewTokens(snapshot: PreviewFrameSnapshot): {
  light: Record<string, unknown>;
  dark: Record<string, unknown>;
} {
  const rawTokens = snapshot.tokens;
  let baseLight: Record<string, unknown> = {};
  let baseDark: Record<string, unknown> = {};

  if (isRecord(rawTokens)) {
    const hasNested =
      isRecord(rawTokens.light) || isRecord(rawTokens.dark);
    if (hasNested) {
      baseLight = isRecord(rawTokens.light) ? { ...rawTokens.light } : {};
      baseDark = isRecord(rawTokens.dark) ? { ...rawTokens.dark } : {};
    } else {
      baseLight = { ...rawTokens };
    }
  }

  const lightPrimary = snapshot.identity.primary_color_light?.trim();
  if (lightPrimary) {
    baseLight["--brand-primary"] = lightPrimary;
    const soft = hexToSoftRgba(lightPrimary, 0.12);
    if (soft) {
      baseLight["--vellum-brand-soft"] = soft;
    }
  }

  const darkPrimary = snapshot.identity.primary_color_dark?.trim();
  if (darkPrimary) {
    baseDark["--brand-primary"] = darkPrimary;
    const soft = hexToSoftRgba(darkPrimary, 0.18);
    if (soft) {
      baseDark["--vellum-brand-soft"] = soft;
    }
  }

  return { light: baseLight, dark: baseDark };
}

function getRadiusValue(radius?: RadiusPreset): string {
  switch (radius) {
    case "sharp":
      return "2px";
    case "rounded":
      return "12px";
    default:
      return "6px";
  }
}

function getFontStackFamily(fontStack?: FontStackPreset): string {
  switch (fontStack) {
    case "sans":
      return 'Inter, "Helvetica Neue", Arial, sans-serif';
    case "serif":
      return 'Georgia, "Noto Serif SC", "Songti SC", serif';
    case "cjk":
      return '"PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", sans-serif';
    default:
      return '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif';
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
  const { i18n } = useTranslation();
  const [snapshot, setSnapshot] =
    useState<PreviewFrameSnapshot>(DEFAULT_SNAPSHOT);
  const [selectedEmailId, setSelectedEmailId] = useState<string>("sample-1");
  const [activeFolder, setActiveFolder] = useState<PreviewFolderId>("inbox");

  useEffect(() => {
    const handleMessage = (event: MessageEvent) => {
      if (event.origin !== window.location.origin) return;
      const data = event.data;
      if (!isRecord(data) || data.type !== "urmail:appearance-preview") return;
      setSnapshot(data as unknown as PreviewFrameSnapshot);
    };

    window.addEventListener("message", handleMessage);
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

  useEffect(() => {
    const mergedTokens = buildMergedPreviewTokens(snapshot);
    return applySkinTokensToDocument(mergedTokens, "urmail-preview-tokens");
  }, [snapshot]);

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

  if (snapshot.view === "login") {
    const loginBg = snapshot.options.login_background;
    const taglineObj = snapshot.options.login_tagline;
    const tagline =
      (locale.toLowerCase().startsWith("zh")
        ? taglineObj?.["zh-CN"] || taglineObj?.en
        : taglineObj?.en || taglineObj?.["zh-CN"]) ||
      sample.loginDefaultTagline;

    const bgStyle: React.CSSProperties = { fontFamily };
    if (loginBg?.type === "solid" && loginBg.value) {
      bgStyle.backgroundColor = loginBg.value;
    } else if (loginBg?.type === "gradient" && loginBg.value) {
      bgStyle.backgroundImage = loginBg.value;
    } else if (loginBg?.type === "image" && loginBg.value) {
      bgStyle.backgroundImage = `url(${loginBg.value})`;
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
        className={`webmail-vellum-root vellum-shell min-h-screen flex items-center justify-center p-4 transition-colors ${containerWidthClass}`}
        style={bgStyle}
      >
        <div
          className="w-full max-w-sm border bg-[var(--vellum-surface,#ffffff)] p-6 shadow-sm"
          style={{
            borderRadius: radiusCss,
            borderColor: "var(--vellum-border, #ebe8e0)",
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
                className="flex h-10 w-10 items-center justify-center text-white font-semibold"
                style={{
                  backgroundColor: "var(--brand-primary, #2563eb)",
                  borderRadius: radiusCss,
                }}
              >
                <Mail className="h-5 w-5" />
              </div>
            )}
            <h1 className="text-lg font-semibold tracking-tight">{siteName}</h1>
            <p className="text-xs text-[var(--vellum-ink-secondary,#52525b)]">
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
                  borderColor: "var(--vellum-border, #ebe8e0)",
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
                  borderColor: "var(--vellum-border, #ebe8e0)",
                }}
              />
            </div>
            <button
              type="button"
              className="w-full py-2 text-xs font-medium text-white transition-opacity hover:opacity-90"
              style={{
                backgroundColor: "var(--brand-primary, #2563eb)",
                borderRadius: radiusCss,
              }}
            >
              {sample.loginButtonLabel}
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div
      data-testid="preview-frame-root"
      data-view="webmail"
      data-viewport={snapshot.viewport}
      data-color-mode={snapshot.colorMode}
      data-layout-sidebar={sidebarMode}
      data-layout-list-row={listRowMode}
      data-layout-reading-pane={readingPaneMode}
      data-layout-compose={composeMode}
      data-layout-topbar={topbarMode}
      data-radius={radiusPreset}
      data-font-stack={fontStackPreset}
      className={`webmail-vellum-root vellum-shell min-h-screen flex flex-col ${containerWidthClass}`}
      style={{ fontFamily }}
    >
      {(topbarMode === "standalone" || isMobile) && (
        <header
          className="flex h-12 shrink-0 items-center justify-between border-b px-4"
          style={{
            borderColor: "var(--vellum-border, #ebe8e0)",
            backgroundColor: "var(--vellum-surface, #ffffff)",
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
                className="flex h-6 w-6 items-center justify-center text-white"
                style={{
                  backgroundColor: "var(--brand-primary, #2563eb)",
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
              className="flex w-64 items-center gap-2 border px-2.5 py-1 text-xs text-[var(--vellum-ink-secondary,#52525b)]"
              style={{ borderRadius: radiusCss }}
            >
              <Search className="h-3.5 w-3.5 shrink-0" />
              <span className="truncate">{sample.searchPlaceholder}</span>
            </div>
          )}
          <div
            className="h-6 w-6 rounded-full text-[11px] font-medium flex items-center justify-center text-white"
            style={{ backgroundColor: "var(--brand-primary, #2563eb)" }}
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
              borderColor: "var(--vellum-border, #ebe8e0)",
              backgroundColor: "var(--vellum-surface-muted, #f6f4ee)",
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
                    className="flex h-5 w-5 items-center justify-center text-white"
                    style={{
                      backgroundColor: "var(--brand-primary, #2563eb)",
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
              className="flex items-center justify-center gap-1.5 px-3 py-1.5 text-xs font-medium text-white"
              style={{
                backgroundColor: "var(--brand-primary, #2563eb)",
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
                      sidebarMode === "rail" ? "justify-center" : "justify-between"
                    }`}
                    style={{
                      borderRadius: radiusCss,
                      backgroundColor: active
                        ? "var(--vellum-brand-soft, #eff6ff)"
                        : "transparent",
                      color: active
                        ? "var(--brand-primary, #2563eb)"
                        : "inherit",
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
          className={`flex-1 min-w-0 grid ${
            isMobile ? "grid-cols-1" : "grid-cols-12"
          }`}
        >
          <div
            className={`${
              isMobile ? "col-span-1" : "col-span-5 border-r"
            } overflow-y-auto ${listRowMode === "card" ? "p-2 space-y-1.5" : "divide-y"}`}
            style={{ borderColor: "var(--vellum-border, #ebe8e0)" }}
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
                    borderRadius: listRowMode === "card" ? radiusCss : undefined,
                    borderColor: "var(--vellum-border, #ebe8e0)",
                    borderLeft: selected
                      ? "3px solid var(--brand-primary, #2563eb)"
                      : undefined,
                    backgroundColor: selected
                      ? "var(--vellum-brand-soft, #eff6ff)"
                      : "var(--vellum-surface, #ffffff)",
                  }}
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {email.unread && (
                        <span
                          className="h-2 w-2 rounded-full shrink-0"
                          style={{
                            backgroundColor: "var(--brand-primary, #2563eb)",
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
                    <span className="text-[11px] shrink-0 text-[var(--vellum-ink-secondary,#52525b)]">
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
                    <div className="text-[11px] text-[var(--vellum-ink-secondary,#52525b)] line-clamp-1 mt-0.5">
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
                    ? "var(--vellum-surface-muted, #f6f4ee)"
                    : "var(--vellum-surface, #ffffff)",
              }}
            >
              <article
                className={readingPaneMode === "card" ? "border p-4 shadow-sm" : ""}
                style={
                  readingPaneMode === "card"
                    ? {
                        borderRadius: radiusCss,
                        borderColor: "var(--vellum-border, #ebe8e0)",
                        backgroundColor: "var(--vellum-surface, #ffffff)",
                      }
                    : undefined
                }
              >
                <h2 className="text-base font-semibold leading-snug">
                  {selectedEmail.subject}
                </h2>
                <div className="mt-2 flex items-center justify-between text-xs text-[var(--vellum-ink-secondary,#52525b)] border-b pb-3"
                  style={{ borderColor: "var(--vellum-border, #ebe8e0)" }}
                >
                  <span>
                    {selectedEmail.senderName} &lt;{selectedEmail.senderEmail}&gt;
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
        </div>
      </div>
    </div>
  );
}
