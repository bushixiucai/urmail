/** Id of the theme that ships inside the core binary. */
export const BUILTIN_DEFAULT_THEME_ID = "builtin-default";

/**
 * Normalizes a theme id read from the server or storage (trim only). The
 * retired legacy built-in ids were rewritten in the database by migration
 * 0210, so no read-side aliasing is kept here.
 */
export function normalizeThemeId(id: string | null | undefined): string {
  return (id ?? "").trim();
}

export function isBuiltinDefaultThemeId(
  id: string | null | undefined,
): boolean {
  return normalizeThemeId(id) === BUILTIN_DEFAULT_THEME_ID;
}
