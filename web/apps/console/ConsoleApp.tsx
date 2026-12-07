import { Suspense } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient } from "@/lib/query-client";
import {
  BrowserRouter,
  Navigate,
  Outlet,
  Route,
  Routes,
  useMatch,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import { I18nProvider } from "@urmail/i18n";
import { AuthProvider, useAuth } from "@/app/auth-context";
import {
  AppErrorBoundary,
  RouteErrorBoundary,
  lazyWithRetry,
} from "@/app/app-error-boundary";
import { ConsoleLayout } from "@/app/layouts/console-layout";
import { ForbiddenState } from "@/components/console";

const LoginPage = lazyWithRetry(() =>
  import("@/features/auth/login-page").then((m) => ({ default: m.LoginPage })),
);
const SetupPage = lazyWithRetry(() =>
  import("@/features/setup/setup-page").then((m) => ({ default: m.SetupPage })),
);
const MonitoringAccessPage = lazyWithRetry(() =>
  import("@/features/dashboard/monitoring-access").then((m) => ({
    default: m.MonitoringAccessPage,
  })),
);
const DashboardPage = lazyWithRetry(() =>
  import("@/features/dashboard/dashboard-page").then((m) => ({
    default: m.DashboardPage,
  })),
);
const DomainListPage = lazyWithRetry(() =>
  import("@/features/domains/domain-list-page").then((m) => ({
    default: m.DomainListPage,
  })),
);
const DomainDetailPage = lazyWithRetry(() =>
  import("@/features/domains/domain-detail-page").then((m) => ({
    default: m.DomainDetailPage,
  })),
);
const MailboxListPage = lazyWithRetry(() =>
  import("@/features/mailboxes/mailbox-list-page").then((m) => ({
    default: m.MailboxListPage,
  })),
);
const OrganizationPage = lazyWithRetry(() =>
  import("@/features/organization/organization-page").then((m) => ({
    default: m.OrganizationPage,
  })),
);
const AliasListPage = lazyWithRetry(() =>
  import("@/features/aliases/alias-list-page").then((m) => ({
    default: m.AliasListPage,
  })),
);
const AuditPage = lazyWithRetry(() =>
  import("@/features/audit/audit-page").then((m) => ({ default: m.AuditPage })),
);
const DeliveryPage = lazyWithRetry(() =>
  import("@/features/delivery/delivery-page").then((m) => ({
    default: m.DeliveryPage,
  })),
);
const AdminsPage = lazyWithRetry(() =>
  import("@/features/admins/admins-page").then((m) => ({
    default: m.AdminsPage,
  })),
);
const SystemPage = lazyWithRetry(() =>
  import("@/features/system/system-page").then((m) => ({
    default: m.SystemPage,
  })),
);
const SitesPage = lazyWithRetry(() =>
  import("@/features/system/sites-page").then((m) => ({
    default: m.SitesPage,
  })),
);
const SiteDetailPage = lazyWithRetry(() =>
  import("@/features/system/site-detail-page").then((m) => ({
    default: m.SiteDetailPage,
  })),
);
const CertificatesPage = lazyWithRetry(() =>
  import("@/features/system/certificates-page").then((m) => ({
    default: m.CertificatesPage,
  })),
);
const BackupPage = lazyWithRetry(() =>
  import("@/features/system/backup-page").then((m) => ({
    default: m.BackupPage,
  })),
);
const AccountPage = lazyWithRetry(() =>
  import("@/features/account/account-page").then((m) => ({
    default: m.AccountPage,
  })),
);
const NotificationsPage = lazyWithRetry(() =>
  import("@/features/notifications/notifications-page").then((m) => ({
    default: m.NotificationsPage,
  })),
);
const OpenPlatformPage = lazyWithRetry(() =>
  import("@/features/openplatform/open-platform-page").then((m) => ({
    default: m.OpenPlatformPage,
  })),
);
const AppearancePage = lazyWithRetry(() =>
  import("@/features/appearance/appearance-page").then((m) => ({
    default: m.AppearancePage,
  })),
);
const CustomizerPage = lazyWithRetry(() =>
  import("@/features/appearance/customizer-page").then((m) => ({
    default: m.CustomizerPage,
  })),
);
const PreviewFramePage = lazyWithRetry(() =>
  import("@/features/appearance/preview-frame-page").then((m) => ({
    default: m.PreviewFramePage,
  })),
);
const ConsoleOAuthAuthorizePage = lazyWithRetry(() =>
  import("@/features/oauth/console-oauth-authorize-page").then((m) => ({
    default: m.ConsoleOAuthAuthorizePage,
  })),
);
const ClientGuidesPage = lazyWithRetry(() =>
  import("@/features/guides/client-guides-page").then((m) => ({
    default: m.ClientGuidesPage,
  })),
);
const NotFoundPage = lazyWithRetry(() =>
  import("@/features/not-found/not-found-page").then((m) => ({
    default: m.NotFoundPage,
  })),
);
const HomePage = lazyWithRetry(() =>
  import("@/features/home/home-page").then((m) => ({
    default: m.HomePage,
  })),
);

function RouteFallback() {
  const { t } = useTranslation();
  return (
    <div className="min-h-[40vh] flex items-center justify-center text-sm text-muted-foreground">
      {t("state.loading")}
    </div>
  );
}

function LazyPage({ children }: { children: React.ReactNode }) {
  return (
    <RouteErrorBoundary>
      <Suspense fallback={<RouteFallback />}>{children}</Suspense>
    </RouteErrorBoundary>
  );
}

function SessionUnavailable() {
  const { t } = useTranslation();
  return (
    <main className="min-h-screen flex flex-col items-center justify-center gap-3">
      <p role="alert">{t("error.DB_ERROR")}</p>
      <button
        type="button"
        className="underline"
        onClick={() => window.location.reload()}
      >
        {t("action.retry")}
      </button>
    </main>
  );
}

function ConsoleShellGuard() {
  const { isAuthenticated, isLoading, sessionUnavailable } = useAuth();
  const { t } = useTranslation();
  if (isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
        {t("state.loading")}
      </div>
    );
  }
  if (sessionUnavailable) return <SessionUnavailable />;
  if (!isAuthenticated) {
    return <Navigate to="/console/login" replace />;
  }
  return <ConsoleLayout />;
}

function ConsoleBareGuard() {
  const { isAuthenticated, isLoading, sessionUnavailable } = useAuth();
  const { t } = useTranslation();
  if (isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
        {t("state.loading")}
      </div>
    );
  }
  if (sessionUnavailable) return <SessionUnavailable />;
  if (!isAuthenticated) {
    return <Navigate to="/console/login" replace />;
  }
  return <Outlet />;
}

function PermissionGate({
  anyOf,
  children,
}: {
  anyOf?: string[];
  children: React.ReactNode;
}) {
  const { hasAnyPermission } = useAuth();
  if (anyOf && anyOf.length > 0 && !hasAnyPermission(...anyOf)) {
    return <ForbiddenState requiredPermissions={anyOf} />;
  }
  return <>{children}</>;
}

function RouteSession({ children }: { children: React.ReactNode }) {
  const isDashboard = Boolean(useMatch("/dashboard/*"));
  return isDashboard ? children : <AuthProvider>{children}</AuthProvider>;
}

export function ConsoleApp() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <BrowserRouter>
            <RouteSession>
              <Routes>
                <Route
                  path="/dashboard/*"
                  element={
                    <LazyPage>
                      <MonitoringAccessPage />
                    </LazyPage>
                  }
                />
                <Route
                  path="/setup"
                  element={
                    <LazyPage>
                      <SetupPage />
                    </LazyPage>
                  }
                />
                <Route
                  path="/guides/clients"
                  element={
                    <LazyPage>
                      <main className="mx-auto max-w-3xl px-4 py-10">
                        <ClientGuidesPage />
                      </main>
                    </LazyPage>
                  }
                />
                <Route
                  path="/login"
                  element={
                    <LazyPage>
                      <LoginPage />
                    </LazyPage>
                  }
                />
                <Route
                  path="/console/login"
                  element={<Navigate to="/login?next=/console" replace />}
                />
                <Route
                  path="/"
                  element={
                    <LazyPage>
                      <HomePage />
                    </LazyPage>
                  }
                />
                <Route
                  path="/console/appearance/preview-frame"
                  element={<ConsoleBareGuard />}
                >
                  <Route
                    index
                    element={
                      <PermissionGate
                        anyOf={["appearance:read", "appearance:write"]}
                      >
                        <LazyPage>
                          <PreviewFramePage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                </Route>
                <Route path="/console" element={<ConsoleShellGuard />}>
                  <Route
                    index
                    element={
                      <LazyPage>
                        <DashboardPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="domains"
                    element={
                      <PermissionGate anyOf={["domains:read", "domains:write"]}>
                        <LazyPage>
                          <DomainListPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="domains/:id"
                    element={
                      <PermissionGate anyOf={["domains:read", "domains:write"]}>
                        <LazyPage>
                          <DomainDetailPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="mailboxes"
                    element={
                      <PermissionGate
                        anyOf={["mailboxes:read", "mailboxes:write"]}
                      >
                        <LazyPage>
                          <MailboxListPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="organization"
                    element={
                      <PermissionGate
                        anyOf={["mailboxes:read", "mailboxes:write"]}
                      >
                        <LazyPage>
                          <OrganizationPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="aliases"
                    element={
                      <PermissionGate anyOf={["aliases:read", "aliases:write"]}>
                        <LazyPage>
                          <AliasListPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="delivery"
                    element={
                      <PermissionGate
                        anyOf={["delivery:read", "delivery:manage"]}
                      >
                        <LazyPage>
                          <DeliveryPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="audit"
                    element={
                      <PermissionGate anyOf={["audit:read", "audit:export"]}>
                        <LazyPage>
                          <AuditPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="audit-logs"
                    element={<Navigate to="/console/audit" replace />}
                  />
                  <Route
                    path="sites"
                    element={
                      <PermissionGate anyOf={["system:read", "system:manage"]}>
                        <LazyPage>
                          <SitesPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="sites/:id"
                    element={
                      <PermissionGate anyOf={["system:read", "system:manage"]}>
                        <LazyPage>
                          <SiteDetailPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="certificates"
                    element={
                      <PermissionGate anyOf={["system:read", "system:manage"]}>
                        <LazyPage>
                          <CertificatesPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="backup"
                    element={
                      <PermissionGate anyOf={["backup:read", "backup:manage"]}>
                        <LazyPage>
                          <BackupPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="appearance"
                    element={
                      <PermissionGate
                        anyOf={["appearance:read", "appearance:write"]}
                      >
                        <LazyPage>
                          <AppearancePage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="appearance/themes"
                    element={
                      <PermissionGate
                        anyOf={["appearance:read", "appearance:write"]}
                      >
                        <LazyPage>
                          <AppearancePage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="appearance/customize"
                    element={
                      <PermissionGate
                        anyOf={["appearance:read", "appearance:write"]}
                      >
                        <LazyPage>
                          <CustomizerPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="system"
                    element={
                      <PermissionGate anyOf={["system:read", "system:manage"]}>
                        <LazyPage>
                          <SystemPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="open-platform"
                    element={
                      <PermissionGate
                        anyOf={[
                          "open_api:read",
                          "open_api:write",
                          "plugins:read",
                          "plugins:write",
                        ]}
                      >
                        <LazyPage>
                          <OpenPlatformPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="open-api"
                    element={<Navigate to="/console/open-platform" replace />}
                  />
                  <Route
                    path="oauth/authorize"
                    element={
                      <LazyPage>
                        <ConsoleOAuthAuthorizePage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="notifications"
                    element={
                      <PermissionGate
                        anyOf={["notifications:read", "notifications:manage"]}
                      >
                        <LazyPage>
                          <NotificationsPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="admins"
                    element={
                      <PermissionGate
                        anyOf={[
                          "admins:read",
                          "admins:manage",
                          "sso:read",
                          "sso:write",
                        ]}
                      >
                        <LazyPage>
                          <AdminsPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="account"
                    element={
                      <LazyPage>
                        <AccountPage />
                      </LazyPage>
                    }
                  />
                </Route>
                <Route
                  path="*"
                  element={
                    <LazyPage>
                      <NotFoundPage />
                    </LazyPage>
                  }
                />
              </Routes>
            </RouteSession>
          </BrowserRouter>
        </I18nProvider>
      </QueryClientProvider>
    </AppErrorBoundary>
  );
}
