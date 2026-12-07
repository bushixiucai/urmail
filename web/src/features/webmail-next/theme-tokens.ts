export interface SanitizedThemeTokens {
  light: Record<string, string>;
  dark: Record<string, string>;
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

export function applySkinTokensToDocument(
  tokens: unknown,
  styleId = "urmail-theme-tokens",
): () => void {
  if (typeof document === "undefined") {
    return () => {};
  }

  const { light, dark } = sanitizeSkinTokens(tokens);
  const blocks = [
    formatCssBlock(":root", light),
    formatCssBlock(":root.dark, .dark", dark),
  ].filter((block): block is string => block !== null);

  if (blocks.length === 0) {
    document.getElementById(styleId)?.remove();
    return () => {};
  }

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
  };
}
