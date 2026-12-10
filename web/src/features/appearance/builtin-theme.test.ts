import { describe, expect, it } from "vitest";
import {
  BUILTIN_DEFAULT_THEME_ID,
  isBuiltinDefaultThemeId,
  normalizeThemeId,
} from "./builtin-theme";

describe("builtin theme id normalization", () => {
  it("trims ids and no longer aliases retired legacy ids", () => {
    expect(normalizeThemeId(" builtin-default ")).toBe(
      BUILTIN_DEFAULT_THEME_ID,
    );
    expect(normalizeThemeId("builtin-vellum")).toBe("builtin-vellum");
  });

  it("keeps other ids and tolerates empty input", () => {
    expect(normalizeThemeId("frost")).toBe("frost");
    expect(normalizeThemeId(undefined)).toBe("");
    expect(normalizeThemeId(null)).toBe("");
  });

  it("recognizes only the current built-in default id", () => {
    expect(isBuiltinDefaultThemeId("builtin-default")).toBe(true);
    expect(isBuiltinDefaultThemeId("builtin-vellum")).toBe(false);
    expect(isBuiltinDefaultThemeId("frost")).toBe(false);
  });
});
