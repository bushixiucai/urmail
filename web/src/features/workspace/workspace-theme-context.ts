import { createContext, useContext } from "react";
import type {
  ThemeBootstrapIdentity,
  ThemeBootstrapOptions,
  ThemeUserChoice,
} from "@/features/webmail-next/theme-tokens";
import type { UserAppearanceSyncPayload } from "@/features/webmail-next/use-webmail-preferences";
import type { SafeModeReason } from "@urmail/sdk";

export interface ThemeBootstrapRecord {
  tokens?: unknown;
  stylesheets?: string[];
  options?: ThemeBootstrapOptions;
  identity?: ThemeBootstrapIdentity;
}

export interface ThemeBootstrapPreview {
  active?: boolean;
  theme_id?: string;
}

export interface ThemeBootstrapResponse extends ThemeBootstrapRecord {
  theme?: ThemeBootstrapRecord;
  layout?: ThemeBootstrapOptions["layout"];
  user_choice?: ThemeUserChoice;
  user_preferences?: UserAppearanceSyncPayload;
  preview?: ThemeBootstrapPreview;
}

/** Unknown fields in the runtime payload are ignored on purpose. */
export interface PluginRuntimeResponse {
  capabilities?: Record<string, string[]>;
}

export interface WorkspaceSafeModeState {
  active: boolean;
  reason?: SafeModeReason;
}

export interface WorkspaceThemeContextValue {
  themeOptions?: ThemeBootstrapOptions;
  themeIdentity?: ThemeBootstrapIdentity;
  themeStylesheets?: string[];
  themePreview?: ThemeBootstrapPreview;
  userChoice?: ThemeUserChoice;
  userPreferences?: UserAppearanceSyncPayload;
  capabilities?: Record<string, string[]>;
  hiddenCoreApps?: string[];
  toggleCoreAppPin?: (appId: string) => void;
  reloadThemeBootstrap: () => void;
  /** Number of successful theme bootstrap responses applied so far. */
  bootstrapVersion?: number;
  /** Optimistically merges a preference patch into `userPreferences`. */
  patchUserPreferences?: (patch: Partial<UserAppearanceSyncPayload>) => void;
  /** Extension namespaces that finished loading in this workspace session. */
  loadedExtensionNamespaces?: string[];
  /** Safe mode: extensions and third-party theme ESM/CSS are not loaded. */
  safeMode?: WorkspaceSafeModeState;
}

export const WorkspaceThemeContext =
  createContext<WorkspaceThemeContextValue | null>(null);

export function useWorkspaceTheme(): WorkspaceThemeContextValue | null {
  return useContext(WorkspaceThemeContext);
}
