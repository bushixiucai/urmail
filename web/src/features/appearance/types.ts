import type { LocalizedMeta } from "@/lib/extension-meta";

export type { LocalizedMeta };

export type AppearanceScope = "platform" | "domain";

export const DEFAULT_PRIMARY_COLOR_LIGHT = "#2563eb";
export const DEFAULT_PRIMARY_COLOR_DARK = "#60a5fa";

export type RadiusPreset = "sharp" | "standard" | "rounded";
export type FontStackPreset = "system" | "sans" | "serif" | "cjk";
export type ColorModeDefault = "light" | "dark" | "system";
export type DensityDefault = "compact" | "comfortable" | "list_only";

export type SidebarLayout = "full" | "rail" | "floating";
export type ListRowLayout = "compact" | "two_line" | "card";
export type ReadingPaneLayout = "flat" | "card";
export type ComposeLayout = "dock" | "modal" | "fullscreen";
export type TopbarLayout = "standalone" | "merged";
export type ExtMailAccountsStyle = "tree" | "switcher";
export type ExtAIPanelPosition = "sidebar" | "drawer";
export type ExtBannerStyle = "inline" | "card";

export interface ThemeExtensionLayout {
  mail_accounts_style?: ExtMailAccountsStyle;
  ai_panel_position?: ExtAIPanelPosition;
  banner_style?: ExtBannerStyle;
}

export interface ThemeLayoutOptions {
  sidebar?: SidebarLayout;
  list_row?: ListRowLayout;
  reading_pane?: ReadingPaneLayout;
  compose?: ComposeLayout;
  topbar?: TopbarLayout;
}

export interface SiteIdentity {
  site_name?: string;
  logo_asset_sha256?: string;
  logo_url?: string;
  favicon_asset_sha256?: string;
  favicon_url?: string;
  primary_color_light?: string;
  primary_color_dark?: string;
}

export interface LoginBackground {
  type?: "solid" | "gradient" | "image";
  value?: string;
  asset_sha256?: string;
}

export interface LoginTagline {
  "zh-CN"?: string;
  en?: string;
}

export interface ThemeStyleVariation {
  id: string;
  name: string;
  name_i18n?: Record<string, string>;
  description?: string;
  tokens: {
    light?: Record<string, string>;
    dark?: Record<string, string>;
    [key: string]: unknown;
  };
  default_options?: Record<string, unknown>;
  swatches?: string[];
}

export interface ThemeTokenBinding {
  css_var?: string;
  light?: string;
  dark?: string;
  unit?: string;
}

export interface AppearanceSlotPluginEntry {
  plugin_id: string;
  plugin_name: string;
  version: string;
  slot_id?: string;
  slot: string;
  kind?: string;
  label_key?: string;
  title_key?: string;
  icon?: string;
  path?: string;
  iframe_url?: string;
}

export interface AppearanceSlotsResponse {
  theme_id: string;
  supported_ui_slots: string[];
  slots: Record<string, AppearanceSlotPluginEntry[]>;
}

export interface LoginBgPreset {
  id: string;
  labelKey: string;
  defaultLabel: string;
  type: "solid" | "gradient";
  value: string;
}

export const LOGIN_BG_SOLID_PRESETS: LoginBgPreset[] = [
  {
    id: "vellum-ground",
    labelKey: "appearance.customizer.bg_preset_vellum",
    defaultLabel: "Vellum",
    type: "solid",
    value: "#faf8f5",
  },
  {
    id: "slate-mist",
    labelKey: "appearance.customizer.bg_preset_slate",
    defaultLabel: "Slate",
    type: "solid",
    value: "#f1f5f9",
  },
  {
    id: "midnight-ink",
    labelKey: "appearance.customizer.bg_preset_midnight",
    defaultLabel: "Midnight",
    type: "solid",
    value: "#0f172a",
  },
  {
    id: "forest-deep",
    labelKey: "appearance.customizer.bg_preset_forest",
    defaultLabel: "Forest",
    type: "solid",
    value: "#064e3b",
  },
];

export const LOGIN_BG_GRADIENT_PRESETS: LoginBgPreset[] = [
  {
    id: "dawn-paper",
    labelKey: "appearance.customizer.bg_preset_dawn",
    defaultLabel: "Dawn",
    type: "gradient",
    value: "linear-gradient(135deg, #faf8f5 0%, #e7e5e4 100%)",
  },
  {
    id: "ocean-breeze",
    labelKey: "appearance.customizer.bg_preset_ocean",
    defaultLabel: "Ocean",
    type: "gradient",
    value: "linear-gradient(135deg, #eff6ff 0%, #dbeafe 50%, #e0e7ff 100%)",
  },
  {
    id: "dusk-slate",
    labelKey: "appearance.customizer.bg_preset_dusk",
    defaultLabel: "Dusk",
    type: "gradient",
    value: "linear-gradient(135deg, #0f172a 0%, #1e293b 50%, #334155 100%)",
  },
  {
    id: "emerald-aurora",
    labelKey: "appearance.customizer.bg_preset_aurora",
    defaultLabel: "Aurora",
    type: "gradient",
    value: "linear-gradient(135deg, #ecfdf5 0%, #d1fae5 50%, #cffafe 100%)",
  },
];

export interface ThemeOptionsPayload {
  style_variation?: string;
  radius?: RadiusPreset;
  font_stack?: FontStackPreset;
  color_mode_default?: ColorModeDefault;
  color_mode_locked?: boolean;
  density_default?: DensityDefault;
  login_background?: LoginBackground;
  login_tagline?: LoginTagline;
  layout?: ThemeLayoutOptions;
  extension_layout?: ThemeExtensionLayout;
  custom?: Record<string, unknown>;
}

export type ThemeType = "theme" | string;

export interface AppearanceThemeSummary {
  id: string;
  theme_type: ThemeType;
  active_version: string;
  publisher?: string;
  is_builtin: boolean;
  install_source?: string;
  auto_update: boolean;
  status: string;
  warning_untested?: boolean;
  manifest?: {
    name?: string;
    description?: string;
    readme?: string;
    i18n?: Record<string, LocalizedMeta>;
    license?: string;
    supported_ui_slots?: string[];
    supported_capabilities?: string[];
    stylesheets?: string[];
    config_schema?: Record<string, unknown>;
    default_options?: Record<string, unknown>;
    style_variations?: ThemeStyleVariation[];
    token_bindings?: Record<string, ThemeTokenBinding>;
    compatibility?: {
      webmail_api?: string;
      theme_sdk?: string;
      urmail_version?: string;
      tested_up_to?: string;
    };
  };
  incompatible_reason?: {
    compatible?: boolean;
    reasons?: string[];
  };
}

export interface AppearanceSettingsRecord {
  id: number;
  scope: AppearanceScope;
  domain_id?: number | null;
  theme_id: string;
  draft_theme_id?: string | null;
  identity: SiteIdentity;
  identity_draft?: SiteIdentity | null;
  user_choice_enabled: boolean;
  user_choice_theme_ids: string[];
  revision: number;
  published_at?: string | null;
  updated_at: string;
}

export interface ThemeOptionsRecord {
  id: number;
  scope: AppearanceScope;
  domain_id?: number | null;
  theme_id: string;
  options: ThemeOptionsPayload;
  options_draft?: ThemeOptionsPayload | null;
  revision: number;
  updated_at: string;
}

export interface AppearanceSettingsResponse {
  settings: AppearanceSettingsRecord;
  platform_baseline: AppearanceSettingsRecord;
  theme_options: ThemeOptionsRecord;
  platform_options: ThemeOptionsRecord;
  effective: {
    theme_id: string;
    identity: SiteIdentity;
    options: ThemeOptionsPayload;
    tokens?: Record<string, unknown>;
    style_variations?: ThemeStyleVariation[];
    token_bindings?: Record<string, ThemeTokenBinding>;
    active_style_variation?: string;
    stylesheets?: string[];
  };
  tokens?: Record<string, unknown>;
  theme_tokens?: Record<string, unknown>;
  style_variations?: ThemeStyleVariation[];
  token_bindings?: Record<string, ThemeTokenBinding>;
  active_style_variation?: string;
}

export interface SaveAppearanceDraftResponse {
  settings: AppearanceSettingsRecord;
  theme_options?: ThemeOptionsRecord;
}

export interface AppearanceAssetUploadResult {
  sha256: string;
  mime: string;
  size_bytes: number;
  url: string;
}

export interface AppearanceMigrationReport {
  id: number;
  brand_id?: number | null;
  brand_slug: string;
  brand_name: string;
  reason: string;
  payload: Record<string, unknown>;
  created_at: string;
}

export type PreviewView =
  | "home"
  | "mail"
  | "compose"
  | "calendar"
  | "tasks"
  | "notes"
  | "contacts"
  | "login"
  | "webmail";

export interface PreviewFrameSnapshot {
  type: "urmail:appearance-preview";
  view: PreviewView;
  colorMode: "light" | "dark";
  viewport: "desktop" | "mobile";
  themeId: string;
  tokens?: Record<string, unknown>;
  styleVariations?: ThemeStyleVariation[];
  tokenBindings?: Record<string, ThemeTokenBinding>;
  identity: SiteIdentity;
  options: ThemeOptionsPayload;
}

export interface CatalogEntryCompatibility {
  host_abi?: string;
  host_api?: string;
  webmail_api?: string;
  theme_sdk?: string;
  urmail_version?: string;
  tested_up_to?: string;
}

export interface CatalogEntryRelease {
  version: string;
  digest?: string;
  download_url?: string;
  published_at?: string;
  compatibility?: CatalogEntryCompatibility;
}

export interface CatalogEntryRecord {
  id: string;
  name: string;
  kind: "theme" | "plugin" | string;
  theme_type?: ThemeType;
  publisher?: string;
  description?: string;
  readme?: string;
  i18n?: Record<string, LocalizedMeta>;
  source_id?: number | string;
  source_name?: string;
  version?: string;
  latest_version?: string;
  compatible?: boolean;
  warning_untested?: boolean;
  compatibility_reason?: string;
  installed?: boolean;
  installed_version?: string;
  upgrade_available?: boolean;
  release?: CatalogEntryRelease;
  releases?: CatalogEntryRelease[];
}

export interface ThemePackageVersion {
  id?: number;
  theme_id: string;
  version: string;
  digest: string;
  signature?: string;
  publisher?: string;
  installed_at: string;
  install_source?: string;
}

export interface ThemeInspectContractFailure {
  kind: string;
  id: string;
  required: string;
  actual: string;
}

export interface ThemeInspectResult {
  id: string;
  name?: string;
  version: string;
  theme_type?: string;
  publisher?: string;
  signature?: string;
  trusted?: boolean;
  signed?: boolean;
  compatible?: boolean;
  warning_untested?: boolean;
  compatibility_reason?: string;
  failed_contracts?: ThemeInspectContractFailure[];
  manifest?: AppearanceThemeSummary["manifest"];
}
