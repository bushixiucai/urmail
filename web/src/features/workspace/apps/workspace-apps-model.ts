// Pure data model + helpers for workspace apps. Kept free of React/UI
// imports so the workspace shell can use them without pulling in the apps page.

export interface WorkspaceAppItem {
  plugin_id?: string;
  id?: string;
  name?: string;
  publisher?: string;
  description?: string;
  version?: string;
  icon?: string;
  icon_url?: string;
  provides?: string[];
  delegated_scopes?: string[];
  granted_scopes?: string[];
  connected?: boolean;
  added_to_workspace?: boolean;
  needs_consent?: boolean;
  /** Iframe entry (relative to the plugin UI root); absent for ESM plugins. */
  entry?: string;
  /**
   * `iframe` / `esm` for signed apps; `declarative` for self-built code-less
   * apps rendered through the DSL renderer (the API has no `runtime` field).
   */
  render_mode?: string;
  /** True for self-built (unsigned, `local.*`) apps. */
  unsigned?: boolean;
  settings_tab?: string;
  user_settings_schema?: Record<string, unknown>;
}

export interface NormalizedWorkspaceAppItem extends WorkspaceAppItem {
  plugin_id: string;
  connected: boolean;
}

export type WorkspaceAppsResponse =
  | WorkspaceAppItem[]
  | {
      apps?: WorkspaceAppItem[];
      plugins?: WorkspaceAppItem[];
      items?: WorkspaceAppItem[];
    };

/** True when the plugin declares a schema-driven user settings form. */
export function hasUserSettingsSchema(
  app: Pick<WorkspaceAppItem, "user_settings_schema">,
): boolean {
  return Boolean(
    app.user_settings_schema &&
    typeof app.user_settings_schema === "object" &&
    Object.keys(app.user_settings_schema).length > 0,
  );
}

/** True for code-less apps whose views are rendered by the DSL renderer. */
export function isDeclarativeWorkspaceApp(
  app: Pick<WorkspaceAppItem, "render_mode">,
): boolean {
  return app.render_mode === "declarative";
}

export function hasPluginSettingsTab(app: NormalizedWorkspaceAppItem): boolean {
  return hasUserSettingsSchema(app) || Boolean(app.settings_tab);
}

export function normalizeWorkspaceApps(
  res: WorkspaceAppsResponse | undefined,
): NormalizedWorkspaceAppItem[] {
  if (!res) return [];
  const rawList = Array.isArray(res)
    ? res
    : (res.apps ?? res.plugins ?? res.items ?? []);
  return rawList
    .map<NormalizedWorkspaceAppItem | null>((item) => {
      const pluginId = (item.plugin_id || item.id || "").trim();
      if (!pluginId) return null;
      return {
        ...item,
        plugin_id: pluginId,
        connected: Boolean(item.connected || item.added_to_workspace),
        publisher: item.publisher?.trim() || undefined,
        description: item.description?.trim() || undefined,
        version: item.version?.trim() || undefined,
        icon: item.icon?.trim() || undefined,
        icon_url: item.icon_url?.trim() || undefined,
      };
    })
    .filter((item): item is NormalizedWorkspaceAppItem => item !== null);
}

export function getLocalizedAppName(
  app: { plugin_id: string; name?: string },
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const fallback = app.name?.trim() || app.plugin_id;
  return t(`plugin.${app.plugin_id}.name`, { defaultValue: fallback });
}

export function getLocalizedAppDescription(
  app: { plugin_id: string; description?: string },
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const fallback =
    app.description?.trim() || t("workspace.apps.no_description");
  return t(`plugin.${app.plugin_id}.description`, { defaultValue: fallback });
}

export function isSettingsOnlyWorkspaceApp(
  app:
    | Pick<
        WorkspaceAppItem,
        "plugin_id" | "entry" | "user_settings_schema" | "settings_tab"
      >
    | undefined,
): boolean {
  return Boolean(
    app?.plugin_id &&
    !app.entry?.trim() &&
    (hasUserSettingsSchema(app) || app.settings_tab),
  );
}
