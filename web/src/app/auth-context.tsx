import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  ReactNode,
} from "react";
import {
  ADMIN_SESSION_EXPIRED_EVENT,
  ApiRequestError,
  clearAuth,
  getSessionToken,
  request,
  setCSRFToken,
  setSessionToken,
} from "@/lib/api/client";
import {
  getMailboxAddress,
  hasMailboxSession,
  setMailboxSession,
} from "@/features/webmail/mailbox-session";
import { publishAuthSync, subscribeAuthSync } from "@/lib/auth-sync";
import { purgeClientSessionCaches } from "@/lib/query-client";

export interface User {
  id: number;
  email: string;
  display_name: string;
  locale: string;
}

export interface TenantInfo {
  id: number;
  name: string;
  slug: string;
  status: string;
  role: string;
}

export interface AdminAccess {
  role_preset:
    "super_admin" | "mail_admin" | "ops_admin" | "security_auditor" | "custom";
  is_super_admin: boolean;
  permissions: string[];
  domain_scope: "all" | "selected";
  allowed_domain_ids: number[];
}

export interface MailboxInfo {
  id: number;
  address: string;
  display_name?: string;
  mfa_enabled?: boolean;
}

interface AuthState {
  isAuthenticated: boolean;
  isLoading: boolean;
  sessionUnavailable: boolean;
  user: User | null;
  tenants: TenantInfo[];
  currentTenant: TenantInfo | null;
  isAdmin: boolean;
  admin: AdminAccess | null;
  mailbox: MailboxInfo | null;
  needsMailboxBinding: boolean;
  isSuperAdmin: boolean;
  hasPermission: (perm: string) => boolean;
  hasAnyPermission: (...perms: string[]) => boolean;
  domainScope: "all" | "selected";
  allowedDomainIds: number[];
  login: (
    token: string,
    csrfToken: string,
    user: User,
    tenants: TenantInfo[],
    isAdmin: boolean,
    currentTenantId?: number | null,
    remember?: boolean,
    admin?: AdminAccess | null,
  ) => void;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
}

const AuthContext = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [isAuthenticated, setIsAuthenticated] =
    useState<boolean>(!!getSessionToken());
  const [isLoading, setIsLoading] = useState<boolean>(true);
  const [sessionUnavailable, setSessionUnavailable] = useState(false);
  const [user, setUser] = useState<User | null>(null);
  const [tenants, setTenants] = useState<TenantInfo[]>([]);
  const [currentTenant, setCurrentTenant] = useState<TenantInfo | null>(null);
  const [isAdmin, setIsAdmin] = useState<boolean>(false);
  const [admin, setAdmin] = useState<AdminAccess | null>(null);
  const [mailbox, setMailbox] = useState<MailboxInfo | null>(null);
  const [needsMailboxBinding, setNeedsMailboxBinding] =
    useState<boolean>(false);
  const authEpochRef = useRef(0);
  const lastRefreshAtRef = useRef(0);

  const clearAdminSessionState = useCallback(() => {
    authEpochRef.current += 1;
    clearAuth({ keepMailbox: true });
    purgeClientSessionCaches();
    setSessionUnavailable(false);
    setUser(null);
    setTenants([]);
    setCurrentTenant(null);
    setAdmin(null);
    setIsAdmin(false);
    setMailbox(null);
    setNeedsMailboxBinding(false);
    setIsAuthenticated(false);
    setIsLoading(false);
  }, []);

  const fetchAuthMe = useCallback(async () => {
    const epoch = authEpochRef.current;
    lastRefreshAtRef.current = Date.now();
    try {
      const data = await request<{
        user: User | null;
        tenants?: TenantInfo[];
        is_admin: boolean;
        admin?: AdminAccess | null;
        current_tenant_id?: number | null;
        mailbox?: MailboxInfo | null;
        needs_mailbox_binding?: boolean;
      }>("/api/v1/auth/me");
      if (authEpochRef.current !== epoch) return;
      const nextTenants = data.tenants ?? [];
      setUser(data.user ?? null);
      setTenants(nextTenants);
      const current =
        data.current_tenant_id != null
          ? nextTenants.find((t) => t.id === data.current_tenant_id)
          : undefined;
      setCurrentTenant(current ?? nextTenants[0] ?? null);
      setAdmin(data.admin ?? null);
      setIsAdmin(Boolean(data.admin?.is_super_admin || data.is_admin));
      const nextMailbox = data.mailbox ?? null;
      setMailbox(nextMailbox);
      setNeedsMailboxBinding(Boolean(data.needs_mailbox_binding));
      if (nextMailbox?.address) {
        const addr = nextMailbox.address.trim();
        if (
          addr &&
          (!hasMailboxSession() ||
            getMailboxAddress()?.toLowerCase() !== addr.toLowerCase())
        ) {
          setMailboxSession({ token: "", address: addr, expires_at: "" }, true);
        }
      }
      setSessionUnavailable(false);
      setIsAuthenticated(true);
    } catch (error: unknown) {
      if (authEpochRef.current !== epoch) return;
      if (
        error instanceof ApiRequestError &&
        (error.status === 401 || error.status === 403)
      ) {
        clearAuth({ keepMailbox: true });
        purgeClientSessionCaches();
        setUser(null);
        setTenants([]);
        setCurrentTenant(null);
        setAdmin(null);
        setIsAdmin(false);
        setMailbox(null);
        setNeedsMailboxBinding(false);
      } else {
        setSessionUnavailable(true);
      }
      setIsAuthenticated(false);
    } finally {
      if (authEpochRef.current === epoch) setIsLoading(false);
    }
  }, []);

  const refresh = useCallback(async () => {
    authEpochRef.current += 1;
    await fetchAuthMe();
  }, [fetchAuthMe]);

  useEffect(() => {
    void fetchAuthMe();
  }, [fetchAuthMe]);

  useEffect(() => {
    const unsub = subscribeAuthSync((type) => {
      if (type === "admin:login") {
        void refresh();
      } else if (type === "admin:logout") {
        clearAdminSessionState();
      }
    });
    const onSessionExpired = () => {
      clearAdminSessionState();
    };
    const onVisibilityChange = () => {
      if (document.visibilityState !== "visible") return;
      if (Date.now() - lastRefreshAtRef.current < 5000) return;
      void refresh();
    };
    window.addEventListener(ADMIN_SESSION_EXPIRED_EVENT, onSessionExpired);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      unsub();
      window.removeEventListener(ADMIN_SESSION_EXPIRED_EVENT, onSessionExpired);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [clearAdminSessionState, refresh]);

  const login = (
    token: string,
    csrfToken: string,
    u: User,
    t: TenantInfo[],
    isAdminFlag: boolean,
    currentTenantId?: number | null,
    remember = true,
    adminData?: AdminAccess | null,
  ) => {
    authEpochRef.current += 1;
    setSessionToken(token, remember);
    setCSRFToken(csrfToken, remember);
    setSessionUnavailable(false);
    setIsLoading(false);
    setUser(u);
    setTenants(t);
    const current =
      currentTenantId != null
        ? t.find((tenant) => tenant.id === currentTenantId)
        : undefined;
    setCurrentTenant(current ?? t[0] ?? null);
    setAdmin(adminData ?? null);
    setIsAdmin(Boolean(adminData?.is_super_admin || isAdminFlag));
    setIsAuthenticated(true);
    publishAuthSync("admin:login");
  };

  const logout = useCallback(async () => {
    try {
      await request("/api/v1/auth/logout", { method: "POST" });
    } catch {
      // Ignore error on logout
    } finally {
      clearAdminSessionState();
      publishAuthSync("admin:logout");
    }
  }, [clearAdminSessionState]);

  const isSuperAdmin = Boolean(admin?.is_super_admin);
  const domainScope: "all" | "selected" = admin?.domain_scope ?? "all";
  const allowedDomainIds: number[] = admin?.allowed_domain_ids ?? [];

  const hasPermission = (perm: string): boolean => {
    if (isSuperAdmin) return true;
    return Boolean(admin?.permissions?.includes(perm));
  };

  const hasAnyPermission = (...perms: string[]): boolean => {
    if (isSuperAdmin) return true;
    return perms.some((perm) => admin?.permissions?.includes(perm));
  };

  return (
    <AuthContext.Provider
      value={{
        isAuthenticated,
        isLoading,
        sessionUnavailable,
        user,
        tenants,
        currentTenant,
        isAdmin,
        admin,
        mailbox,
        needsMailboxBinding,
        isSuperAdmin,
        hasPermission,
        hasAnyPermission,
        domainScope,
        allowedDomainIds,
        login,
        logout,
        refresh,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useOptionalAuth(): AuthState | null {
  return useContext(AuthContext);
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return ctx;
}
