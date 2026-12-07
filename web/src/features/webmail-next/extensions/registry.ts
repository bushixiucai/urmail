import { useEffect, useMemo, useState } from "react";
import {
  hasMailboxSession,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import type { WebmailExtension } from "./types";

const registry = new Map<string, WebmailExtension>();
const listeners = new Set<() => void>();

export const WEBMAIL_EXTENSIONS_REFRESH_EVENT =
  "urmail:webmail-extensions-refresh";

export function registerWebmailExtension(ext: WebmailExtension): void {
  registry.set(ext.pluginId, ext);
  for (const fn of listeners) fn();
}

export function getRegisteredWebmailExtensions(): WebmailExtension[] {
  return Array.from(registry.values());
}

export function clearWebmailExtensionsForTest(): void {
  registry.clear();
  for (const fn of listeners) fn();
}

export interface ActiveMailboxPlugin {
  id: string;
  version?: string;
}

export interface MailboxCapabilityProvider {
  plugin_id?: string;
  id?: string;
  enabled?: boolean;
}

export type MailboxCapabilitiesMap = Record<
  string,
  MailboxCapabilityProvider[] | string[] | boolean
>;

export function isCapabilityAvailable(
  capabilities: MailboxCapabilitiesMap | null | undefined,
  capability: string,
): boolean {
  if (!capabilities) return false;
  const entry = capabilities[capability];
  if (Array.isArray(entry)) {
    return entry.some((provider) =>
      typeof provider === "string"
        ? provider.length > 0
        : provider?.enabled !== false,
    );
  }
  return Boolean(entry);
}

export async function fetchActiveMailboxPlugins(): Promise<
  ActiveMailboxPlugin[]
> {
  if (!hasMailboxSession()) return [];
  try {
    const res = await mailboxRequest<{ plugins?: ActiveMailboxPlugin[] }>(
      "/api/v1/mailbox/plugins/active",
    );
    return Array.isArray(res.plugins) ? res.plugins : [];
  } catch {
    return [];
  }
}

export async function fetchMailboxPluginCapabilities(): Promise<MailboxCapabilitiesMap> {
  if (!hasMailboxSession()) return {};
  try {
    const res = await mailboxRequest<{
      capabilities?: MailboxCapabilitiesMap;
    }>("/api/v1/mailbox/plugins");
    return res.capabilities && typeof res.capabilities === "object"
      ? res.capabilities
      : {};
  } catch {
    return {};
  }
}

export function useActiveWebmailExtensions(enabled = true): {
  extensions: WebmailExtension[];
  loading: boolean;
  refresh: () => Promise<void>;
} {
  const [registered, setRegistered] = useState<WebmailExtension[]>(() =>
    getRegisteredWebmailExtensions(),
  );
  const [activeIds, setActiveIds] = useState<Set<string> | null>(null);
  const [activeCapabilities, setActiveCapabilities] =
    useState<MailboxCapabilitiesMap | null>(null);
  const [loading, setLoading] = useState<boolean>(false);

  const hasCapabilityExtensions = useMemo(
    () => registered.some((ext) => Boolean(ext.capability)),
    [registered],
  );

  useEffect(() => {
    const sync = () => setRegistered(getRegisteredWebmailExtensions());
    listeners.add(sync);
    return () => {
      listeners.delete(sync);
    };
  }, []);

  const refresh = async () => {
    if (!enabled || !hasMailboxSession()) {
      setActiveIds(new Set());
      setActiveCapabilities({});
      return;
    }
    setLoading(true);
    try {
      const [plugins, capabilities] = await Promise.all([
        fetchActiveMailboxPlugins(),
        hasCapabilityExtensions
          ? fetchMailboxPluginCapabilities()
          : Promise.resolve<MailboxCapabilitiesMap>({}),
      ]);
      setActiveIds(new Set(plugins.map((p) => p.id)));
      setActiveCapabilities(capabilities);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    let cancelled = false;
    if (!enabled || !hasMailboxSession()) {
      setActiveIds(new Set());
      setActiveCapabilities({});
      return;
    }
    setLoading(true);
    void Promise.all([
      fetchActiveMailboxPlugins(),
      hasCapabilityExtensions
        ? fetchMailboxPluginCapabilities()
        : Promise.resolve<MailboxCapabilitiesMap>({}),
    ])
      .then(([plugins, capabilities]) => {
        if (!cancelled) {
          setActiveIds(new Set(plugins.map((p) => p.id)));
          setActiveCapabilities(capabilities);
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [enabled, hasCapabilityExtensions]);

  const extensions = useMemo(() => {
    return registered.filter((ext) => {
      if (ext.capability) {
        return isCapabilityAvailable(activeCapabilities, ext.capability);
      }
      return activeIds ? activeIds.has(ext.pluginId) : false;
    });
  }, [registered, activeIds, activeCapabilities]);

  useEffect(() => {
    const cleanups: Array<() => void> = [];
    for (const ext of extensions) {
      const cleanup = ext.onMount?.();
      if (typeof cleanup === "function") {
        cleanups.push(cleanup);
      }
    }
    return () => {
      for (const fn of cleanups) fn();
    };
  }, [extensions]);

  return { extensions, loading, refresh };
}
