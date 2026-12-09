export {
  FALLBACK_LOCALE,
  I18nProvider,
  LOCALE_STORAGE_KEY,
  useI18nLocale,
} from "@/app/providers";
export { adaptCatalogue } from "@/app/catalogue";
export {
  clearTextdomainCache,
  getCachedTextdomain,
  loadTextdomain,
  resolveTextdomainUrl,
  useExtensionTranslation,
  type LoadTextdomainOptions,
  type Textdomain,
  type UseExtensionTranslationResult,
} from "./loader";
