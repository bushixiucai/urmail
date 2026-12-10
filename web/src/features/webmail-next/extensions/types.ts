import type { ReactNode } from "react";

export type ExtensionIconName = "mail-plus" | "plug" | "sparkles" | "settings";

export interface WebmailSettingsTabContribution {
  id: string;
  labelKey: string;
  fallbackLabel?: string;
  iconName?: ExtensionIconName;
  isVisible?: () => Promise<boolean> | boolean;
  render: () => ReactNode;
}

export interface WebmailExtension {
  pluginId: string;
  capability?: string;
  settingsTabs?: WebmailSettingsTabContribution[];
  onMount?: () => void | (() => void);
}
