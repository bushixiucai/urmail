import { useEffect } from "react";

export interface BrandTheme {
  primary?: string;
  secondary?: string;
  background?: string;
  foreground?: string;
  accent?: string;
  ring?: string;
  radius?: string;
  [key: string]: string | undefined;
}

/** Theme variables that may be injected into :root — everything else is dropped. */
const ALLOWED_KEYS = new Set([
  "primary",
  "secondary",
  "background",
  "foreground",
  "accent",
  "ring",
  "radius",
]);

const COLOR_KEYS = new Set([
  "primary",
  "secondary",
  "background",
  "foreground",
  "accent",
  "ring",
]);

/** Length cap for any theme value before it may enter a CSS custom property. */
const MAX_VALUE_LENGTH = 32;

const HEX_COLOR_PATTERN = /^#[0-9a-fA-F]{3,8}$/;
const NAMED_COLORS = new Set([
  "transparent",
  "currentcolor",
  "white",
  "black",
  "red",
  "green",
  "blue",
  "orange",
  "yellow",
  "purple",
  "gray",
  "grey",
]);
const RADIUS_PATTERN = /^\d{1,4}(\.\d{1,3})?(px|rem|em|%)?$/;

export function isValidThemeValue(
  key: string,
  value: unknown,
): value is string {
  if (typeof value !== "string") return false;
  const trimmed = value.trim();
  if (trimmed.length === 0 || trimmed.length > MAX_VALUE_LENGTH) return false;

  if (COLOR_KEYS.has(key)) {
    if (HEX_COLOR_PATTERN.test(trimmed)) return true;
    return NAMED_COLORS.has(trimmed.toLowerCase());
  }
  if (key === "radius") {
    return RADIUS_PATTERN.test(trimmed);
  }
  return false;
}

/** Keep only whitelisted keys with well-formed values; drop everything else. */
export function sanitizeTheme(
  theme: Record<string, unknown>,
): Record<string, string> {
  const result: Record<string, string> = {};
  for (const [key, value] of Object.entries(theme)) {
    if (!ALLOWED_KEYS.has(key)) continue;
    if (!isValidThemeValue(key, value)) continue;
    result[key] = (value as string).trim();
  }
  return result;
}

interface ThemeInjectorProps {
  theme?: BrandTheme | null;
}

function contrastForeground(hex: string): string {
  const raw = hex.trim().replace(/^#/, "");
  if (raw.length !== 3 && raw.length !== 6) return "rgb(255, 255, 255)";
  const full =
    raw.length === 3
      ? raw
          .split("")
          .map((c) => c + c)
          .join("")
      : raw;
  const r = parseInt(full.slice(0, 2), 16);
  const g = parseInt(full.slice(2, 4), 16);
  const b = parseInt(full.slice(4, 6), 16);
  const luminance = (0.299 * r + 0.587 * g + 0.114 * b) / 255;
  return luminance > 0.62 ? "rgb(24, 24, 27)" : "rgb(255, 255, 255)";
}

export function ThemeInjector({ theme }: ThemeInjectorProps) {
  useEffect(() => {
    if (!theme) return;

    const safe = sanitizeTheme(theme);
    if (Object.keys(safe).length === 0) return;

    let styleEl = document.getElementById(
      "urmail-brand-theme",
    ) as HTMLStyleElement | null;
    if (!styleEl) {
      styleEl = document.createElement("style");
      styleEl.id = "urmail-brand-theme";
      document.head.appendChild(styleEl);
    }

    const rootEntries: string[] = [];
    const lightOnlyEntries: string[] = [];
    for (const [key, value] of Object.entries(safe)) {
      if (key === "primary" || key === "background" || key === "foreground") {
        continue;
      }
      if (key === "radius") {
        rootEntries.push(`--radius: ${value};`);
      } else {
        lightOnlyEntries.push(`--${key}: ${value};`);
      }
    }
    if (safe.primary) {
      const fg = contrastForeground(safe.primary);
      rootEntries.push(`--brand-primary: ${safe.primary};`);
      rootEntries.push(`--console-brand-accent: ${safe.primary};`);
      rootEntries.push(`--console-brand-accent-foreground: ${fg};`);
    }

    const rules: string[] = [];
    if (rootEntries.length > 0) {
      rules.push(`:root { ${rootEntries.join(" ")} }`);
    }
    if (lightOnlyEntries.length > 0) {
      rules.push(`:root:not(.dark) { ${lightOnlyEntries.join(" ")} }`);
    }
    styleEl.textContent = rules.join("\n");
    return () => styleEl?.remove();
  }, [theme]);

  return null;
}
