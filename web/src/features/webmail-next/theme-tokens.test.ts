import { afterEach, describe, expect, it } from "vitest";
import {
  applySkinTokensToDocument,
  applyThemeBootstrapTokens,
  resolveMergedSkinTokens,
  sanitizeSkinTokens,
} from "./theme-tokens";

afterEach(() => {
  document.getElementById("urmail-theme-tokens")?.remove();
  document.getElementById("custom-style-id")?.remove();
});

describe("sanitizeSkinTokens", () => {
  it("supports nested light/dark format and preserves whitelisted tokens", () => {
    const result = sanitizeSkinTokens({
      light: {
        "--um-ground": "#faf8f5",
        "--brand-accent": "#2563eb",
      },
      dark: {
        "--um-ground": "#121214",
        "--brand-accent-foreground": "#ffffff",
      },
    });

    expect(result).toEqual({
      light: {
        "--um-ground": "#faf8f5",
        "--brand-accent": "#2563eb",
      },
      dark: {
        "--um-ground": "#121214",
        "--brand-accent-foreground": "#ffffff",
      },
    });
  });

  it("places legacy flat format into light and leaves dark empty", () => {
    const result = sanitizeSkinTokens({
      "--um-ground": "#ffffff",
      "--brand-primary": "#0f172a",
    });

    expect(result).toEqual({
      light: {
        "--um-ground": "#ffffff",
        "--brand-primary": "#0f172a",
      },
      dark: {},
    });
  });

  it("filters out non-whitelisted CSS variable names", () => {
    const result = sanitizeSkinTokens({
      light: {
        "--z-index": "9999",
        "--skin-custom": "4px",
        "--vellum_bad": "#000",
        "--um-UPPER": "#000",
        "bad-key": "1px",
        "--um-surface": "#f4f4f5",
        "--brand-ring": "#3b82f6",
      },
      dark: {
        "--z-index": "9999",
        "--um-surface": "#18181b",
      },
    });

    expect(result).toEqual({
      light: {
        "--um-surface": "#f4f4f5",
        "--brand-ring": "#3b82f6",
      },
      dark: {
        "--um-surface": "#18181b",
      },
    });
  });

  it("rejects unsafe or invalid token values", () => {
    const tooLong = "a".repeat(257);
    const result = sanitizeSkinTokens({
      "--um-empty": "   ",
      "--um-long": tooLong,
      "--um-semi": "red; color: blue",
      "--um-brace-open": "red { color: blue",
      "--um-brace-close": "red } body { color: blue",
      "--um-lt": "<script>",
      "--um-gt": "1 > 0",
      "--um-url": "URL(https://evil.example/a.png)",
      "--um-import": "@import 'https://evil.example/a.css'",
      "--um-expr": "EXPRESSION(alert(1))",
      "--um-nonstring": 123,
      "--um-safe": " #101010 ",
    });

    expect(result).toEqual({
      light: {
        "--um-safe": "#101010",
      },
      dark: {},
    });
  });
});

describe("applySkinTokensToDocument", () => {
  it("injects :root and :root.dark, .dark rules into a <style> tag and cleans up", () => {
    const cleanup = applySkinTokensToDocument({
      light: { "--um-ground": "#ffffff" },
      dark: { "--um-ground": "#101010" },
    });

    const styleEl = document.getElementById("urmail-theme-tokens");
    expect(styleEl).not.toBeNull();
    expect(styleEl?.tagName).toBe("STYLE");
    expect(styleEl?.textContent).toContain(
      ":root {\n  --um-ground: #ffffff;\n}",
    );
    expect(styleEl?.textContent).toContain(
      ":root.dark, .dark {\n  --um-ground: #101010;\n}",
    );

    cleanup();
    expect(document.getElementById("urmail-theme-tokens")).toBeNull();
  });

  it("removes existing style element and returns no-op when both light and dark are empty", () => {
    applySkinTokensToDocument(
      { light: { "--um-ground": "#ffffff" }, dark: {} },
      "custom-style-id",
    );
    expect(document.getElementById("custom-style-id")).not.toBeNull();

    const cleanup = applySkinTokensToDocument(
      { light: { "--z-index": "10" }, dark: {} },
      "custom-style-id",
    );
    expect(document.getElementById("custom-style-id")).toBeNull();
    expect(() => cleanup()).not.toThrow();
  });
});

describe("applyThemeBootstrapTokens", () => {
  it("applies identity primary_color_light/dark as --brand-primary fallback when not overridden by skin tokens", () => {
    const cleanup = applyThemeBootstrapTokens(
      { light: { "--um-ground": "#faf8f5" }, dark: {} },
      {
        primary_color_light: "#e11d48",
        primary_color_dark: "#fb7185",
      },
    );

    const styleEl = document.getElementById("urmail-theme-tokens");
    expect(styleEl?.textContent).toContain("--brand-primary: #e11d48;");
    expect(styleEl?.textContent).toContain("--brand-primary: #fb7185;");
    expect(styleEl?.textContent).toContain("--um-ground: #faf8f5;");
    cleanup();
  });

  it("always overrides skin --brand-primary and derives brand-soft/strong when identity primary colors are set", () => {
    const cleanup = applyThemeBootstrapTokens(
      {
        light: { "--brand-primary": "#0f172a" },
        dark: { "--brand-primary": "#38bdf8" },
      },
      {
        primary_color_light: "#e11d48",
        primary_color_dark: "#fb7185",
      },
    );

    const styleEl = document.getElementById("urmail-theme-tokens");
    expect(styleEl?.textContent).toContain("--brand-primary: #e11d48;");
    expect(styleEl?.textContent).toContain(
      "--um-brand-soft: rgba(225, 29, 72, 0.12);",
    );
    expect(styleEl?.textContent).toContain("--um-brand-strong:");
    expect(styleEl?.textContent).toContain("--brand-primary: #fb7185;");
    expect(styleEl?.textContent).toContain(
      "--um-brand-soft: rgba(251, 113, 133, 0.18);",
    );
    expect(styleEl?.textContent).not.toContain("#0f172a");
    expect(styleEl?.textContent).not.toContain("#38bdf8");
    cleanup();
  });

  it("leaves skin --brand-primary untouched when identity primary colors are empty", () => {
    const cleanup = applyThemeBootstrapTokens(
      {
        light: { "--brand-primary": "#0f172a" },
        dark: { "--brand-primary": "#38bdf8" },
      },
      {
        primary_color_light: "",
        primary_color_dark: "",
      },
    );

    const styleEl = document.getElementById("urmail-theme-tokens");
    expect(styleEl?.textContent).toContain("--brand-primary: #0f172a;");
    expect(styleEl?.textContent).toContain("--brand-primary: #38bdf8;");
    cleanup();
  });
});

describe("resolveMergedSkinTokens", () => {
  it("merges base tokens, active style_variation, token_bindings, and identity primary colors in precedence order", () => {
    const merged = resolveMergedSkinTokens({
      baseTokens: {
        light: { "--um-ground": "#ffffff", "--brand-primary": "#111111" },
        dark: { "--um-ground": "#09090b" },
      },
      styleVariations: [
        {
          id: "warm",
          tokens: {
            light: { "--um-ground": "#faf8f5", "--um-surface": "#f5f0e8" },
            dark: { "--um-ground": "#1c1917" },
          },
        },
        {
          id: "midnight",
          tokens: {
            light: { "--um-ground": "#f1f5f9", "--brand-primary": "#0f172a" },
            dark: { "--um-ground": "#020617" },
          },
        },
      ],
      activeStyleVariation: "midnight",
      tokenBindings: {
        corner_radius: { css_var: "--um-radius", unit: "px" },
        accent: { light: "--brand-accent" },
        unsafe_key: { css_var: "--arbitrary-non-vellum" },
      },
      customOptions: {
        corner_radius: 10,
        accent: "#7c3aed",
        unsafe_key: "red",
      },
      identity: {
        primary_color_light: "#2563eb",
      },
    });

    expect(merged.light["--um-ground"]).toBe("#f1f5f9");
    expect(merged.dark["--um-ground"]).toBe("#020617");
    expect(merged.light["--um-radius"]).toBe("10px");
    expect(merged.dark["--um-radius"]).toBe("10px");
    expect(merged.light["--brand-accent"]).toBe("#7c3aed");
    expect(merged.light["--arbitrary-non-vellum"]).toBeUndefined();
    expect(merged.light["--brand-primary"]).toBe("#2563eb");
  });
});
