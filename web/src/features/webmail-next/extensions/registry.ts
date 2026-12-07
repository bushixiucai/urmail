import { useEffect, useMemo, useState } from "react";
import { hasMailboxSession, mailboxRequest } from "@/features/webmail/mailbox-api";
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

export function useActiveWebmailExtensions(enabled = true): {
  extensions: WebmailExtension[];
  loading: boolean;
  refresh: () => Promise<void>;
} {
  const [registered, setRegistered] = useState<WebmailExtension[]>(() =>
    getRegisteredWebmailExtensions(),
  );
  const [activeIds, setActiveIds] = useState<Set<string> | null>(null);
  const [loading, setLoading] = useState<boolean>(false);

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
      return;
    }
    setLoading(true);
    try {
      const plugins = await fetchActiveMailboxPlugins();
      setActiveIds(new Set(plugins.map((p) => p.id)));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    let cancelled = false;
    if (!enabled || !hasMailboxSession()) {
      setActiveIds(new Set());
      return;
    }
    setLoading(true);
    void fetchActiveMailboxPlugins()
      .then((plugins) => {
        if (!cancelled) {
          setActiveIds(new Set(plugins.map((p) => p.id)));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [enabled]);

  const extensions = useMemo(() => {
    if (!activeIds || activeIds.size === 0) return [];
    return registered.filter((ext) => activeIds.has(ext.pluginId));
  }, [registered, activeIds]);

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
