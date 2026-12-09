/**
 * Module-level cache of already-adapted message catalogues keyed by locale.
 * Prevents re-fetching and re-running placeholder regexes across language switches.
 */
export const adaptedCatalogueCache = new Map<string, Record<string, string>>();

/** Adapt the backend's identifier placeholders without changing the shared catalog. */
export function adaptCatalogue(
  catalogue: Record<string, string>,
): Record<string, string> {
  const adapted: Record<string, string> = {};
  for (const [key, message] of Object.entries(catalogue)) {
    adapted[key] = message.includes("{")
      ? message.replace(/(?<!\{)\{([A-Za-z_][A-Za-z0-9_]*)\}(?!\})/g, "{{$1}}")
      : message;
  }
  return adapted;
}
