export interface SanitizedThemeTokens {
  light: Record<string, string>;
  dark: Record<string, string>;
}

export type ThemeRadiusPreset = "sharp" | "standard" | "rounded";
export type ThemeFontStackPreset = "system" | "sans" | "serif" | "cjk";
export type ThemeColorModeDefault = "light" | "dark" | "system";
export type ThemeSidebarLayout = "full" | "rail" | "floating";
export type ThemeListRowLayout = "compact" | "two_line" | "card";
export type ThemeReadingPaneLayout = "flat" | "card";
export type ThemeTopbarLayout = "standalone" | "merged";
export type ThemeComposeLayout = "dock" | "modal" | "fullscreen";

export interface ThemeBootstrapLayout {
  sidebar?: ThemeSidebarLayout;
  list_row?: ThemeListRowLayout;
  reading_pane?: ThemeReadingPaneLayout;
  topbar?: ThemeTopbarLayout;
  compose?: ThemeComposeLayout;
}

export interface ThemeBootstrapOptions {
  radius?: ThemeRadiusPreset;
  font_stack?: ThemeFontStackPreset;
  color_mode_default?: ThemeColorModeDefault;
  color_mode_locked?: boolean;
  layout?: ThemeBootstrapLayout;
}

export interface ThemeBootstrapIdentity {
  primary_color_light?: string;
  primary_color_dark?: string;
  site_name?: string;
  logo_url?: string;
}

export interface AllowedSkinTheme {
  id: string;
  name?: string;
  description?: string;
  theme_type?: string;
  primary_color_light?: string;
  primary_color_dark?: string;
}

export interface ThemeUserChoice {
  enabled: boolean;
  theme_ids?: string[];
  allowed_themes?: AllowedSkinTheme[];
  selected_theme_id?: string | null;
}

const SAFE_SKIN_TOKEN_NAME_RE = /^--(vellum|brand)-[a-z0-9-]+$/;
const UNSAFE_CHARS_RE = /[{};<>]/;
const UNSAFE_CSS_FN_RE = /(?:url\(|@import|expression\()/i;
const MAX_TOKEN_VALUE_LENGTH = 256;

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function sanitizeTokenValue(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (trimmed.length === 0 || trimmed.length > MAX_TOKEN_VALUE_LENGTH) {
    return null;
  }
  if (UNSAFE_CHARS_RE.test(trimmed)) return null;
  if (UNSAFE_CSS_FN_RE.test(trimmed)) return null;
  return trimmed;
}

function sanitizeTokenMap(raw: unknown): Record<string, string> {
  if (!isRecord(raw)) return {};
  const result: Record<string, string> = {};
  for (const [key, value] of Object.entries(raw)) {
    if (!SAFE_SKIN_TOKEN_NAME_RE.test(key)) continue;
    const safeValue = sanitizeTokenValue(value);
    if (safeValue !== null) {
      result[key] = safeValue;
    }
  }
  return result;
}

export function sanitizeSkinTokens(raw: unknown): SanitizedThemeTokens {
  if (!isRecord(raw)) {
    return { light: {}, dark: {} };
  }

  const hasNestedLight = "light" in raw && isRecord(raw.light);
  const hasNestedDark = "dark" in raw && isRecord(raw.dark);

  if (hasNestedLight || hasNestedDark) {
    return {
      light: sanitizeTokenMap(raw.light),
      dark: sanitizeTokenMap(raw.dark),
    };
  }

  return {
    light: sanitizeTokenMap(raw),
    dark: {},
  };
}

function formatCssBlock(
  selector: string,
  tokens: Record<string, string>,
): string | null {
  const entries = Object.entries(tokens);
  if (entries.length === 0) return null;
  const declarations = entries
    .map(([key, value]) => `  ${key}: ${value};`)
    .join("\n");
  return `${selector} {\n${declarations}\n}`;
}

function writeThemeStyleElement(
  light: Record<string, string>,
  dark: Record<string, string>,
  styleId: string,
): () => void {
  if (typeof document === "undefined") {
    return () => {};
  }

  const blocks = [
    formatCssBlock(":root", light),
    formatCssBlock(":root.dark, .dark", dark),
  ].filter((block): block is string => block !== null);

  if (blocks.length === 0) {
    document.getElementById(styleId)?.remove();
    document.documentElement.removeAttribute("data-urmail-skin");
    return () => {};
  }

  document.documentElement.setAttribute("data-urmail-skin", "active");
  const cssText = blocks.join("\n");
  const existing = document.getElementById(styleId);
  if (existing && existing.tagName === "STYLE") {
    existing.textContent = cssText;
  } else {
    existing?.remove();
    const styleEl = document.createElement("style");
    styleEl.id = styleId;
    styleEl.textContent = cssText;
    document.head.appendChild(styleEl);
  }

  return () => {
    if (typeof document === "undefined") return;
    document.getElementById(styleId)?.remove();
    document.documentElement.removeAttribute("data-urmail-skin");
  };
}

export function applySkinTokensToDocument(
  tokens: unknown,
  styleId = "urmail-theme-tokens",
): () => void {
  if (typeof document === "undefined") {
    return () => {};
  }

  const { light, dark } = sanitizeSkinTokens(tokens);
  return writeThemeStyleElement(light, dark, styleId);
}

export function applyThemeBootstrapTokens(
  tokens: unknown,
  identity?: ThemeBootstrapIdentity | null,
  styleId = "urmail-theme-tokens",
): () => void {
  if (typeof document === "undefined") {
    return () => {};
  }

  const { light, dark } = sanitizeSkinTokens(tokens);
  const lightPrimary = sanitizeTokenValue(identity?.primary_color_light);
  if (lightPrimary !== null && !light["--brand-primary"]) {
    light["--brand-primary"] = lightPrimary;
  }
  const darkPrimary = sanitizeTokenValue(identity?.primary_color_dark);
  if (darkPrimary !== null && !dark["--brand-primary"]) {
    dark["--brand-primary"] = darkPrimary;
  }

  return writeThemeStyleElement(light, dark, styleId);
}
