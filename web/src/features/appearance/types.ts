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

export interface ThemeOptionsPayload {
  radius?: RadiusPreset;
  font_stack?: FontStackPreset;
  color_mode_default?: ColorModeDefault;
  color_mode_locked?: boolean;
  density_default?: DensityDefault;
  login_background?: LoginBackground;
  login_tagline?: LoginTagline;
  layout?: ThemeLayoutOptions;
  custom?: Record<string, unknown>;
}

export interface AppearanceThemeSummary {
  id: string;
  theme_type: "skin" | "app" | string;
  active_version: string;
  publisher?: string;
  is_builtin: boolean;
  auto_update: boolean;
  status: string;
  warning_untested?: boolean;
  manifest?: {
    name?: string;
    description?: string;
    license?: string;
    supported_ui_slots?: string[];
    supported_capabilities?: string[];
    config_schema?: Record<string, unknown>;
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
  };
  tokens?: Record<string, unknown>;
  theme_tokens?: Record<string, unknown>;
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

export interface PreviewFrameSnapshot {
  type: "urmail:appearance-preview";
  view: "webmail" | "login";
  colorMode: "light" | "dark";
  viewport: "desktop" | "mobile";
  themeId: string;
  tokens?: Record<string, unknown>;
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
  theme_type?: "skin" | "app" | string;
  publisher?: string;
  description?: string;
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
