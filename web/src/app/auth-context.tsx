import {
  createContext,
  useContext,
  useEffect,
  useState,
  ReactNode,
} from "react";
import {
  ApiRequestError,
  clearAuth,
  getSessionToken,
  request,
  setCSRFToken,
  setSessionToken,
} from "@/lib/api/client";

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
    | "super_admin"
    | "mail_admin"
    | "ops_admin"
    | "security_auditor"
    | "marketing_admin"
    | "custom";
  is_super_admin: boolean;
  permissions: string[];
  domain_scope: "all" | "selected";
  allowed_domain_ids: number[];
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
  switchTenant: (tenant: TenantInfo) => Promise<void>;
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

  useEffect(() => {
    const token = getSessionToken();
    if (!token) {
      setIsLoading(false);
      return;
    }

    let active = true;
    request<{
      user: User;
      tenants: TenantInfo[];
      is_admin: boolean;
      admin?: AdminAccess | null;
      current_tenant_id?: number | null;
    }>("/api/v1/auth/me")
      .then((data) => {
        if (!active || getSessionToken() !== token) return;
        setUser(data.user);
        setTenants(data.tenants);
        const current =
          data.current_tenant_id != null
            ? data.tenants.find((t) => t.id === data.current_tenant_id)
            : undefined;
        setCurrentTenant(current ?? data.tenants[0] ?? null);
        setAdmin(data.admin ?? null);
        setIsAdmin(Boolean(data.admin?.is_super_admin || data.is_admin));
        setIsAuthenticated(true);
      })
      .catch((error: unknown) => {
        if (!active || getSessionToken() !== token) return;
        if (
          error instanceof ApiRequestError &&
          (error.status === 401 || error.status === 403)
        ) {
          clearAuth({ keepMailbox: true });
        } else {
          setSessionUnavailable(true);
        }
        setIsAuthenticated(false);
      })
      .finally(() => {
        if (active) setIsLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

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
    setSessionToken(token, remember);
    setCSRFToken(csrfToken, remember);
    setSessionUnavailable(false);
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
  };

  const logout = async () => {
    try {
      await request("/api/v1/auth/logout", { method: "POST" });
    } catch {
      // Ignore error on logout
    } finally {
      clearAuth();
      setSessionUnavailable(false);
      setUser(null);
      setTenants([]);
      setCurrentTenant(null);
      setAdmin(null);
      setIsAdmin(false);
      setIsAuthenticated(false);
    }
  };

  // Tenant switching is authoritative on the backend: the session's tenant
  // context only changes after POST /auth/switch-tenant succeeds.
  const switchTenant = async (tenant: TenantInfo) => {
    const previous = currentTenant;
    try {
      await request("/api/v1/auth/switch-tenant", {
        method: "POST",
        body: { tenant_id: tenant.id },
      });
      const me = await request<{
        user: User;
        tenants: TenantInfo[];
        is_admin: boolean;
        admin?: AdminAccess | null;
        current_tenant_id?: number | null;
      }>("/api/v1/auth/me");
      setUser(me.user);
      setTenants(me.tenants);
      setAdmin(me.admin ?? null);
      setIsAdmin(Boolean(me.admin?.is_super_admin || me.is_admin));
      const currentId = me.current_tenant_id ?? tenant.id;
      const match = me.tenants.find((t) => t.id === currentId);
      setCurrentTenant(match ?? tenant);
      // Re-mount the current route so every page refetches under the new
      // tenant context instead of showing the previous tenant's rows.
      window.location.reload();
    } catch {
      setCurrentTenant(previous);
    }
  };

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
        isSuperAdmin,
        hasPermission,
        hasAnyPermission,
        domainScope,
        allowedDomainIds,
        login,
        logout,
        switchTenant,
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
