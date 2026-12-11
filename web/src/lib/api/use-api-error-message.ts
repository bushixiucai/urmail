import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { ApiRequestError, getApiErrorKey } from "@/lib/api/client";

/**
 * Resolve any thrown error to a localised, user-visible message.
 *
 * Resolution order:
 * 1. `error.<CODE>` in the core catalogue;
 * 2. the same key in any loaded `plugin:<id>` / `theme:<id>` namespace
 *    (plugin-owned error codes stay out of the core locales);
 * 3. the backend `message` field when it is itself a catalogue key;
 * 4. the raw backend message string (so Chinese users at least see the
 *    server text instead of a bare English code);
 * 5. `error.REQUEST_FAILED`.
 */
export function useApiErrorMessage(fallbackKey = "error.REQUEST_FAILED") {
  const { t, i18n } = useTranslation();

  return useCallback(
    (err: unknown): string => {
      const { key, params } = getApiErrorKey(err, fallbackKey);
      if (typeof i18n?.exists === "function" && i18n.exists(key)) {
        return t(key, params);
      }
      const namespaces = i18n.options?.ns;
      const list = Array.isArray(namespaces)
        ? namespaces
        : typeof namespaces === "string"
          ? [namespaces]
          : [];
      for (const ns of list) {
        if (
          typeof ns === "string" &&
          (ns.startsWith("plugin:") || ns.startsWith("theme:")) &&
          i18n.exists(key, { ns })
        ) {
          return t(key, { ...params, ns });
        }
      }
      // Also probe every resource store: textdomains may be loaded without
      // being listed in `options.ns` yet.
      const bundle = (
        i18n.store?.data as
          Record<string, Record<string, Record<string, unknown>>> | undefined
      )?.[i18n.language];
      if (bundle) {
        for (const ns of Object.keys(bundle)) {
          if (
            (ns.startsWith("plugin:") || ns.startsWith("theme:")) &&
            i18n.exists(key, { ns })
          ) {
            return t(key, { ...params, ns });
          }
        }
      }
      if (
        err instanceof Error &&
        "messageKey" in err &&
        typeof (err as { messageKey?: unknown }).messageKey === "string" &&
        i18n.exists((err as { messageKey: string }).messageKey)
      ) {
        return t((err as { messageKey: string }).messageKey, params);
      }
      if (err instanceof ApiRequestError && err.message.trim()) {
        // Prefer the server message over a generic fallback when the code is
        // owned by a plugin that has not published a locale pack (yet).
        return err.message;
      }
      return t(fallbackKey);
    },
    [t, i18n, fallbackKey],
  );
}
