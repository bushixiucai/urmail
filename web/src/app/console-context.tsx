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
      request<PaginatedResponse<ConsoleDomainItem>>(
        "/api/v1/domains?page_size=100",
        { signal },
      ),
    enabled: canFetchDomains,
    staleTime: 60_000,
    retry: false,
  });

  const domains = useMemo<ConsoleDomainItem[]>(
    () => (Array.isArray(domainsResponse?.items) ? domainsResponse.items : []),
    [domainsResponse],
  );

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
    }),
    [
      domains,
      domainsLoading,
      selectedDomainId,
      selectedDomain,
      setSelectedDomainId,
      entityLabel,
      fullBleed,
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
