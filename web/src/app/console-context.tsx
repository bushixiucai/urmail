import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { useOptionalAuth } from "@/app/auth-context";
import { isPluginNeedsAttention } from "@/features/plugins/api";
import { request } from "@/lib/api/client";
import type { PaginatedResponse } from "@/lib/query/keys";

const DOMAIN_CONTEXT_STORAGE_KEY = "urmail.console.domain_id";

const DOMAIN_CONTEXT_PERMISSIONS = [
  "domains:read",
  "domains:write",
  "mailboxes:read",
  "mailboxes:write",
  "aliases:read",
  "aliases:write",
  "delivery:read",
  "delivery:manage",
  "appearance:read",
  "appearance:write",
] as const;

export interface ConsoleDomainItem {
  id: number;
  fqdn: string;
  status?: string;
}

export interface PluginConsoleMenuItem {
  pluginId: string;
  pluginName: string;
  id: string;
  labelKey: string;
  icon?: string;
  path: string;
  order: number;
}

interface RawConsoleMenuManifest {
  id: string;
  label_key?: string;
  icon?: string;
  path?: string;
  permission?: string;
  order?: number;
}

interface ConsolePluginItem {
  id?: string | number;
  plugin_id?: string;
  enabled?: boolean;
  status?: string;
  last_error?: string;
  incompatible_reason?: unknown;
  permission_diff?: unknown;
  approved_by_operator?: boolean;
  console_menus?: RawConsoleMenuManifest[];
  manifest?: {
    id?: string;
    name?: string;
    console_menus?: RawConsoleMenuManifest[];
  };
}

type DomainsContextResponse = PaginatedResponse<ConsoleDomainItem> & {
  domains?: ConsoleDomainItem[];
};

export interface ConsoleContextValue {
  domains: ConsoleDomainItem[];
  domainsLoading: boolean;
  selectedDomainId: number | null;
  selectedDomain: ConsoleDomainItem | null;
  setSelectedDomainId: (id: number | null) => void;
  entityLabel: string | null;
  setEntityLabel: (label: string | null) => void;
  fullBleed: boolean;
  setFullBleed: (enabled: boolean) => void;
  pluginAttentionCount: number;
  pluginConsoleMenus: PluginConsoleMenuItem[];
}

const ConsoleContext = createContext<ConsoleContextValue | null>(null);

function readStoredDomainId(): number | null {
  try {
    const raw = window.sessionStorage.getItem(DOMAIN_CONTEXT_STORAGE_KEY);
    if (!raw) return null;
    const parsed = Number(raw);
    return Number.isInteger(parsed) && parsed > 0 ? parsed : null;
  } catch {
    return null;
  }
}

export function ConsoleProvider({ children }: { children: ReactNode }) {
  const auth = useOptionalAuth();
  const [selectedDomainId, setSelectedDomainIdState] = useState<number | null>(
    readStoredDomainId,
  );
  const [entityLabel, setEntityLabel] = useState<string | null>(null);
  const [fullBleed, setFullBleed] = useState(false);

  const canFetchDomains = Boolean(
    auth &&
    auth.isAuthenticated !== false &&
    (auth.admin || auth.isAdmin || auth.isSuperAdmin) &&
    auth.hasAnyPermission(...DOMAIN_CONTEXT_PERMISSIONS),
  );

  const { data: domainsResponse, isLoading: domainsLoading } = useQuery({
    queryKey: ["console", "context-domains"] as const,
    queryFn: ({ signal }) =>
      request<DomainsContextResponse>("/api/v1/domains?page_size=100", {
        signal,
      }),
    enabled: canFetchDomains,
    staleTime: 60_000,
    retry: false,
  });

  const domains = useMemo<ConsoleDomainItem[]>(() => {
    const raw = domainsResponse?.domains ?? domainsResponse?.items;
    return Array.isArray(raw) ? raw : [];
  }, [domainsResponse]);

  const canFetchPlugins = Boolean(
    auth &&
    auth.isAuthenticated !== false &&
    (auth.admin || auth.isAdmin || auth.isSuperAdmin) &&
    auth.hasPermission("plugins:read"),
  );

  const { data: pluginsResponse } = useQuery({
    queryKey: ["console", "context-plugins"] as const,
    queryFn: async ({ signal }) => {
      try {
        return await request<
          { plugins?: ConsolePluginItem[] } | ConsolePluginItem[]
        >("/api/open/v1/plugins", { signal });
      } catch {
        return [];
      }
    },
    enabled: canFetchPlugins,
    staleTime: 60_000,
    retry: false,
  });

  const { data: catalogUpdatesResponse } = useQuery({
    queryKey: ["console", "context-plugin-updates"] as const,
    queryFn: async ({ signal }) => {
      try {
        return await request<
          | { updates?: Array<{ id?: string; kind?: string }> }
          | Array<{ id?: string; kind?: string }>
        >("/api/open/v1/plugins/catalog-updates", { signal });
      } catch {
        return [];
      }
    },
    enabled: canFetchPlugins,
    staleTime: 60_000,
    retry: false,
  });

  const pluginsList = useMemo<ConsolePluginItem[]>(() => {
    if (Array.isArray(pluginsResponse)) return pluginsResponse;
    return Array.isArray(pluginsResponse?.plugins)
      ? pluginsResponse.plugins
      : [];
  }, [pluginsResponse]);

  const updatesList = useMemo<Array<{ id?: string; kind?: string }>>(() => {
    if (Array.isArray(catalogUpdatesResponse)) return catalogUpdatesResponse;
    return Array.isArray(catalogUpdatesResponse?.updates)
      ? catalogUpdatesResponse.updates
      : [];
  }, [catalogUpdatesResponse]);

  const pluginAttentionCount = useMemo(() => {
    const installedPluginIds = new Set<string>();
    const attentionIds = new Set<string>();
    for (const p of pluginsList) {
      const pid = String(p.plugin_id ?? p.manifest?.id ?? p.id ?? "");
      if (!pid) continue;
      installedPluginIds.add(pid);
      if (isPluginNeedsAttention(p)) {
        attentionIds.add(pid);
      }
    }
    for (const u of updatesList) {
      if (
        u?.id &&
        (u.kind === "plugin" || !u.kind) &&
        installedPluginIds.has(String(u.id))
      ) {
        attentionIds.add(String(u.id));
      }
    }
    return attentionIds.size;
  }, [pluginsList, updatesList]);

  const pluginConsoleMenus = useMemo<PluginConsoleMenuItem[]>(() => {
    const menus: PluginConsoleMenuItem[] = [];
    for (const p of pluginsList) {
      if (!p.enabled) continue;
      const pluginId = String(p.plugin_id ?? p.manifest?.id ?? p.id ?? "");
      if (!pluginId) continue;
      const pluginName = p.manifest?.name ?? pluginId;
      const rawMenus = p.manifest?.console_menus ?? p.console_menus;
      if (!Array.isArray(rawMenus)) continue;
      for (const m of rawMenus) {
        if (!m || !m.id) continue;
        if (m.permission && !auth?.hasPermission(m.permission)) continue;
        menus.push({
          pluginId,
          pluginName,
          id: m.id,
          labelKey: m.label_key || m.id,
          icon: m.icon,
          path:
            m.path && m.path.startsWith("/console/")
              ? m.path
              : `/console/plugins/${encodeURIComponent(pluginId)}?tab=settings`,
          order: typeof m.order === "number" ? m.order : 0,
        });
      }
    }
    menus.sort((a, b) => a.order - b.order);
    return menus;
  }, [pluginsList, auth]);

  const setSelectedDomainId = useCallback((id: number | null) => {
    setSelectedDomainIdState(id);
    try {
      if (id === null) {
        window.sessionStorage.removeItem(DOMAIN_CONTEXT_STORAGE_KEY);
      } else {
        window.sessionStorage.setItem(DOMAIN_CONTEXT_STORAGE_KEY, String(id));
      }
    } catch {
      // ignore storage errors
    }
  }, []);

  const selectedDomain = useMemo<ConsoleDomainItem | null>(
    () => domains.find((d) => d.id === selectedDomainId) ?? null,
    [domains, selectedDomainId],
  );

  const value = useMemo<ConsoleContextValue>(
    () => ({
      domains,
      domainsLoading,
      selectedDomainId,
      selectedDomain,
      setSelectedDomainId,
      entityLabel,
      setEntityLabel,
      fullBleed,
      setFullBleed,
      pluginAttentionCount,
      pluginConsoleMenus,
    }),
    [
      domains,
      domainsLoading,
      selectedDomainId,
      selectedDomain,
      setSelectedDomainId,
      entityLabel,
      fullBleed,
      pluginAttentionCount,
      pluginConsoleMenus,
    ],
  );

  return (
    <ConsoleContext.Provider value={value}>{children}</ConsoleContext.Provider>
  );
}

export function useConsoleContext(): ConsoleContextValue {
  const ctx = useContext(ConsoleContext);
  if (!ctx) {
    throw new Error("useConsoleContext must be used within ConsoleProvider");
  }
  return ctx;
}

export function useOptionalConsoleContext(): ConsoleContextValue | null {
  return useContext(ConsoleContext);
}

const NOOP_SET_DOMAIN = () => {};
const EMPTY_DOMAINS: ConsoleDomainItem[] = [];

export function useOptionalConsoleDomain() {
  const ctx = useContext(ConsoleContext);
  return {
    selectedDomainId: ctx?.selectedDomainId ?? null,
    selectedDomain: ctx?.selectedDomain ?? null,
    setSelectedDomainId: ctx?.setSelectedDomainId ?? NOOP_SET_DOMAIN,
    domains: ctx?.domains ?? EMPTY_DOMAINS,
  };
}

export function useConsoleBreadcrumb(label?: string | null) {
  const ctx = useOptionalConsoleContext();
  const setEntityLabel = ctx?.setEntityLabel;

  useEffect(() => {
    if (!setEntityLabel) return;
    setEntityLabel(label ?? null);
    return () => {
      setEntityLabel(null);
    };
  }, [label, setEntityLabel]);
}

export function useConsoleFullBleed(enabled = true) {
  const ctx = useOptionalConsoleContext();
  const setFullBleed = ctx?.setFullBleed;

  useEffect(() => {
    if (!setFullBleed) return;
    setFullBleed(enabled);
    return () => {
      setFullBleed(false);
    };
  }, [enabled, setFullBleed]);
}
