export interface LocalizedMeta {
  name?: string;
  description?: string;
  readme?: string;
}

export interface ExtensionMetaInput {
  id: string;
  kind?: "plugin" | "theme" | string;
  name?: string;
  description?: string;
  readme?: string;
  i18n?: Record<string, LocalizedMeta>;
}

export interface ResolvedExtensionMeta {
  name: string;
  description?: string;
  readme?: string;
}

export type ExtensionMetaTranslateFn = (
  key: string,
  options?: { defaultValue?: string },
) => string;

function nonEmpty(value: string | undefined | null): string | undefined {
  if (typeof value !== "string") return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function tryTranslate(
  t: ExtensionMetaTranslateFn | undefined,
  key: string,
): string | undefined {
  if (!t) return undefined;
  const translated = t(key, { defaultValue: "" });
  const trimmed = nonEmpty(translated);
  if (!trimmed || trimmed === key) {
    return undefined;
  }
  return trimmed;
}

function resolveField(
  field: keyof LocalizedMeta,
  meta: ExtensionMetaInput,
  kind: string,
  locale: string,
  baseLang: string,
  t?: ExtensionMetaTranslateFn,
): string | undefined {
  return (
    tryTranslate(t, `${kind}.${meta.id}.${field}`) ??
    nonEmpty(meta.i18n?.[locale]?.[field]) ??
    (baseLang && baseLang !== locale
      ? nonEmpty(meta.i18n?.[baseLang]?.[field])
      : undefined) ??
    nonEmpty(meta.i18n?.en?.[field]) ??
    nonEmpty(meta[field])
  );
}

export function resolveLocalizedExtensionMeta(
  meta: ExtensionMetaInput,
  locale: string,
  t?: ExtensionMetaTranslateFn,
): ResolvedExtensionMeta {
  const kind = nonEmpty(meta.kind) ?? "plugin";
  const normalizedLocale = locale.trim();
  const baseLang = normalizedLocale.split(/[-_]/)[0] ?? "";

  const name =
    resolveField("name", meta, kind, normalizedLocale, baseLang, t) ?? meta.id;
  const description = resolveField(
    "description",
    meta,
    kind,
    normalizedLocale,
    baseLang,
    t,
  );
  const readme = resolveField(
    "readme",
    meta,
    kind,
    normalizedLocale,
    baseLang,
    t,
  );

  return {
    name,
    description,
    readme,
  };
}
