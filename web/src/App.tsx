import { lazy, Suspense, useRef } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  BrowserRouter,
  Route,
  Routes,
  Navigate,
  useMatch,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import { I18nProvider } from "@/app/providers";
import { AuthProvider, useAuth } from "@/app/auth-context";
import { ConsoleLayout } from "@/app/layouts/console-layout";
import { ForbiddenState } from "@/components/console";
import { hasMailboxSession } from "@/features/webmail/mailbox-api";

const LoginPage = lazy(() =>
  import("@/features/auth/login-page").then((m) => ({ default: m.LoginPage })),
);
const MonitoringAccessPage = lazy(() =>
  import("@/features/dashboard/monitoring-access").then((m) => ({
    default: m.MonitoringAccessPage,
  })),
);
const DashboardPage = lazy(() =>
  import("@/features/dashboard/dashboard-page").then((m) => ({
    default: m.DashboardPage,
  })),
);
const DomainListPage = lazy(() =>
  import("@/features/domains/domain-list-page").then((m) => ({
    default: m.DomainListPage,
  })),
);
const DomainDetailPage = lazy(() =>
  import("@/features/domains/domain-detail-page").then((m) => ({
    default: m.DomainDetailPage,
  })),
);
const MailboxListPage = lazy(() =>
  import("@/features/mailboxes/mailbox-list-page").then((m) => ({
    default: m.MailboxListPage,
  })),
);
const AliasListPage = lazy(() =>
  import("@/features/aliases/alias-list-page").then((m) => ({
    default: m.AliasListPage,
  })),
);
const AuditPage = lazy(() =>
  import("@/features/audit/audit-page").then((m) => ({
    default: m.AuditPage,
  })),
);
const ArchivePage = lazy(() =>
  import("@/features/archive/archive-page").then((m) => ({
    default: m.ArchivePage,
  })),
);
const DeliveryPage = lazy(() =>
  import("@/features/delivery/delivery-page").then((m) => ({
    default: m.DeliveryPage,
  })),
);
const AdminsPage = lazy(() =>
  import("@/features/admins/admins-page").then((m) => ({
    default: m.AdminsPage,
  })),
);
const SystemPage = lazy(() =>
  import("@/features/system/system-page").then((m) => ({
    default: m.SystemPage,
  })),
);
const SitesPage = lazy(() =>
  import("@/features/system/sites-page").then((m) => ({
    default: m.SitesPage,
  })),
);
const SiteDetailPage = lazy(() =>
  import("@/features/system/site-detail-page").then((m) => ({
    default: m.SiteDetailPage,
  })),
);
const CertificatesPage = lazy(() =>
  import("@/features/system/certificates-page").then((m) => ({
    default: m.CertificatesPage,
  })),
);
const BackupPage = lazy(() =>
  import("@/features/system/backup-page").then((m) => ({
    default: m.BackupPage,
  })),
);
const AccountPage = lazy(() =>
  import("@/features/account/account-page").then((m) => ({
    default: m.AccountPage,
  })),
);
const MarketingPage = lazy(() =>
  import("@/features/marketing/marketing-page").then((m) => ({
    default: m.MarketingPage,
  })),
);
const NotificationsPage = lazy(() =>
  import("@/features/notifications/notifications-page").then((m) => ({
    default: m.NotificationsPage,
  })),
);
const OpenPlatformPage = lazy(() =>
  import("@/features/openplatform/open-platform-page").then((m) => ({
    default: m.OpenPlatformPage,
  })),
);
const AISettingsPage = lazy(() =>
  import("@/features/ai/ai-settings-page").then((m) => ({
    default: m.AISettingsPage,
  })),
);
const TgAppPage = lazy(() =>
  import("@/features/tg-app/tg-app-page").then((m) => ({
    default: m.TgAppPage,
  })),
);
const ConsoleOAuthAuthorizePage = lazy(() =>
  import("@/features/oauth/console-oauth-authorize-page").then((m) => ({
    default: m.ConsoleOAuthAuthorizePage,
  })),
);
const WebmailOAuthAuthorizePage = lazy(() =>
  import("@/features/oauth/webmail-oauth-authorize-page").then((m) => ({
    default: m.WebmailOAuthAuthorizePage,
  })),
);

const MailboxStandaloneRead = lazy(() =>
  import("@/features/webmail/mailbox-standalone-read").then((m) => ({
    default: m.MailboxStandaloneRead,
  })),
);
const MailboxStandaloneCompose = lazy(() =>
  import("@/features/webmail/mailbox-standalone-compose").then((m) => ({
    default: m.MailboxStandaloneCompose,
  })),
);
const ClientGuidesPage = lazy(() =>
  import("@/features/guides/client-guides-page").then((m) => ({
    default: m.ClientGuidesPage,
  })),
);
const MailboxLoginPage = lazy(() =>
  import("@/features/webmail/mailbox-login-page").then((m) => ({
    default: m.MailboxLoginPage,
  })),
);
const WebmailNextEntry = lazy(() =>
  import("@/features/webmail-next/webmail-next-entry").then((m) => ({
    default: m.WebmailNextEntry,
  })),
);
const NotFoundPage = lazy(() =>
  import("@/features/not-found/not-found-page").then((m) => ({
    default: m.NotFoundPage,
  })),
);
const HomePage = lazy(() =>
  import("@/features/home/home-page").then((m) => ({
    default: m.HomePage,
  })),
);

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

function RouteFallback() {
  const { t } = useTranslation();
  return (
    <div className="min-h-[40vh] flex items-center justify-center text-sm text-muted-foreground">
      {t("state.loading")}
    </div>
  );
}

function LazyPage({ children }: { children: React.ReactNode }) {
  return <Suspense fallback={<RouteFallback />}>{children}</Suspense>;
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
    return <Navigate to="/login" replace />;
  }
  return <ConsoleLayout />;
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

function MailAliasRoute() {
  const search = window.location.search || "";
  if (hasMailboxSession()) {
    return <Navigate to={`/webmail/inbox${search}`} replace />;
  }
  return <Navigate to={`/webmail/login${search}`} replace />;
}

function WebmailRoute() {
  if (hasMailboxSession()) {
    const brand = new URLSearchParams(window.location.search).get("brand");
    return (
      <Navigate
        to={{
          pathname: "/webmail/inbox",
          search: brand ? `?brand=${encodeURIComponent(brand)}` : "",
        }}
        replace
      />
    );
  }
  return <MailboxLoginPage />;
}

function WebmailInboxRoute() {
  const mountedWithSessionRef = useRef(hasMailboxSession());
  if (!mountedWithSessionRef.current) {
    return <Navigate to="/webmail/login" replace />;
  }
  return <WebmailNextEntry />;
}

function PeopleRedirect() {
  const tab = new URLSearchParams(window.location.search).get("tab");
  const target =
    tab === "calendar"
      ? "/webmail/inbox?module=calendar"
      : "/webmail/inbox?module=contacts";
  return <Navigate to={target} replace />;
}

function RouteSession({ children }: { children: React.ReactNode }) {
  const isDashboard = Boolean(useMatch("/dashboard/*"));
  const isTgApp = Boolean(useMatch("/tg-app/*"));
  return isDashboard || isTgApp ? (
    children
  ) : (
    <AuthProvider>{children}</AuthProvider>
  );
}

export function App() {
  return (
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
                path="/tg-app"
                element={
                  <LazyPage>
                    <TgAppPage />
                  </LazyPage>
                }
              />
              <Route
                path="/mailbox/sieve"
                element={
                  <Navigate to="/webmail/inbox?settings=rules" replace />
                }
              />
              <Route
                path="/mail"
                element={
                  <LazyPage>
                    <MailAliasRoute />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/login"
                element={
                  <LazyPage>
                    <MailboxLoginPage />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/inbox"
                element={
                  <LazyPage>
                    <WebmailInboxRoute />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/folder/:folderEnc"
                element={
                  <LazyPage>
                    <WebmailInboxRoute />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/calendar"
                element={
                  <LazyPage>
                    <WebmailInboxRoute />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/contacts"
                element={
                  <LazyPage>
                    <WebmailInboxRoute />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/settings"
                element={
                  <Navigate to="/webmail/inbox?settings=account" replace />
                }
              />
              <Route path="/webmail/people" element={<PeopleRedirect />} />
              <Route
                path="/webmail/help"
                element={<Navigate to="/webmail/inbox?guides=1" replace />}
              />
              <Route
                path="/webmail/read"
                element={
                  <LazyPage>
                    <MailboxStandaloneRead />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/compose"
                element={
                  <LazyPage>
                    <MailboxStandaloneCompose />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail/oauth/authorize"
                element={
                  <LazyPage>
                    <WebmailOAuthAuthorizePage />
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
                path="/"
                element={
                  <LazyPage>
                    <HomePage />
                  </LazyPage>
                }
              />
              <Route
                path="/webmail"
                element={
                  <LazyPage>
                    <WebmailRoute />
                  </LazyPage>
                }
              />

              {/* Single-Platform Admin Console (/console/*) */}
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
                  path="archive"
                  element={
                    <PermissionGate
                      anyOf={[
                        "archive:read",
                        "archive:content",
                        "archive:manage",
                      ]}
                    >
                      <LazyPage>
                        <ArchivePage />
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
                  path="marketing"
                  element={
                    <PermissionGate
                      anyOf={["marketing:read", "marketing:write"]}
                    >
                      <LazyPage>
                        <MarketingPage />
                      </LazyPage>
                    </PermissionGate>
                  }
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
                  path="ai"
                  element={
                    <PermissionGate anyOf={["ai:read", "ai:manage"]}>
                      <LazyPage>
                        <AISettingsPage />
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
                        "sso:read",
                        "sso:write",
                      ]}
                    >
                      <LazyPage>
                        <OpenPlatformPage />
                      </LazyPage>
                    </PermissionGate>
                  }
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
                    <PermissionGate anyOf={["admins:read", "admins:manage"]}>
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
  );
}
