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
export type ThemeExtMailAccountsStyle = "tree" | "switcher";
export type ThemeExtAIPanelPosition = "sidebar" | "drawer";
export type ThemeExtBannerStyle = "inline" | "card";

export interface ThemeExtensionLayout {
  mail_accounts_style?: ThemeExtMailAccountsStyle;
  ai_panel_position?: ThemeExtAIPanelPosition;
  banner_style?: ThemeExtBannerStyle;
}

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
  extension_layout?: ThemeExtensionLayout;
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

function parseHexRgb(hex: string): [number, number, number] | null {
  const normalized = hex.trim();
  const match6 = /^#([0-9a-fA-F]{6})$/.exec(normalized);
  if (match6) {
    const intVal = Number.parseInt(match6[1], 16);
    return [(intVal >> 16) & 255, (intVal >> 8) & 255, intVal & 255];
  }
  const match3 = /^#([0-9a-fA-F]{3})$/.exec(normalized);
  if (match3) {
    return [
      Number.parseInt(match3[1][0] + match3[1][0], 16),
      Number.parseInt(match3[1][1] + match3[1][1], 16),
      Number.parseInt(match3[1][2] + match3[1][2], 16),
    ];
  }
  return null;
}

function hexToSoftRgba(hex: string, alpha: number): string | null {
  const rgb = parseHexRgb(hex);
  if (!rgb) return null;
  return `rgba(${rgb[0]}, ${rgb[1]}, ${rgb[2]}, ${alpha})`;
}

function adjustHexLuminance(hex: string, factor: number): string | null {
  const rgb = parseHexRgb(hex);
  if (!rgb) return null;
  const adjusted = rgb.map((c) => {
    const next =
      factor >= 0 ? c + (255 - c) * factor : c * (1 + factor);
    return Math.max(0, Math.min(255, Math.round(next)))
      .toString(16)
      .padStart(2, "0");
  });
  return `#${adjusted.join("")}`;
}

export interface ThemeVariationInput {
  id: string;
  tokens?: unknown;
}

export interface ThemeTokenBindingInput {
  css_var?: string;
  light?: string;
  dark?: string;
  unit?: string;
}

export interface ResolveThemeTokensInput {
  baseTokens?: unknown;
  styleVariations?: ThemeVariationInput[] | null;
  activeStyleVariation?: string | null;
  tokenBindings?: Record<string, ThemeTokenBindingInput> | null;
  customOptions?: Record<string, unknown> | null;
  identity?: ThemeBootstrapIdentity | null;
}

export function resolveMergedSkinTokens(
  input: ResolveThemeTokensInput,
): SanitizedThemeTokens {
  const { light, dark } = sanitizeSkinTokens(input.baseTokens);

  const variations = input.styleVariations ?? [];
  if (variations.length > 0) {
    const requestedId = input.activeStyleVariation?.trim();
    const matched = requestedId
      ? variations.find((v) => v.id === requestedId)
      : variations[0];
    if (matched?.tokens) {
      const varTokens = sanitizeSkinTokens(matched.tokens);
      Object.assign(light, varTokens.light);
      Object.assign(dark, varTokens.dark);
    }
  }

  if (input.tokenBindings && input.customOptions) {
    for (const [customKey, binding] of Object.entries(input.tokenBindings)) {
      const rawVal = input.customOptions[customKey];
      if (rawVal === undefined || rawVal === null) continue;
      let strVal = String(rawVal);
      if (binding.unit && typeof rawVal === "number" && Number.isFinite(rawVal)) {
        strVal = `${rawVal}${binding.unit}`;
      }
      const safeVal = sanitizeTokenValue(strVal);
      if (safeVal === null) continue;
      if (binding.css_var && SAFE_SKIN_TOKEN_NAME_RE.test(binding.css_var)) {
        light[binding.css_var] = safeVal;
        dark[binding.css_var] = safeVal;
      }
      if (binding.light && SAFE_SKIN_TOKEN_NAME_RE.test(binding.light)) {
        light[binding.light] = safeVal;
      }
      if (binding.dark && SAFE_SKIN_TOKEN_NAME_RE.test(binding.dark)) {
        dark[binding.dark] = safeVal;
      }
    }
  }

  const lightPrimary = sanitizeTokenValue(input.identity?.primary_color_light);
  if (lightPrimary !== null) {
    light["--brand-primary"] = lightPrimary;
    const soft = hexToSoftRgba(lightPrimary, 0.12);
    if (soft) light["--vellum-brand-soft"] = soft;
    const strong = adjustHexLuminance(lightPrimary, -0.18);
    if (strong) light["--vellum-brand-strong"] = strong;
  }
  const darkPrimary = sanitizeTokenValue(input.identity?.primary_color_dark);
  if (darkPrimary !== null) {
    dark["--brand-primary"] = darkPrimary;
    const soft = hexToSoftRgba(darkPrimary, 0.18);
    if (soft) dark["--vellum-brand-soft"] = soft;
    const strong = adjustHexLuminance(darkPrimary, 0.22);
    if (strong) dark["--vellum-brand-strong"] = strong;
  }

  return { light, dark };
}

export function applyThemeBootstrapTokens(
  tokens: unknown,
  identity?: ThemeBootstrapIdentity | null,
  styleId = "urmail-theme-tokens",
  extra?: Omit<ResolveThemeTokensInput, "baseTokens" | "identity">,
): () => void {
  if (typeof document === "undefined") {
    return () => {};
  }

  const { light, dark } = resolveMergedSkinTokens({
    baseTokens: tokens,
    identity,
    ...extra,
  });

  return writeThemeStyleElement(light, dark, styleId);
}
