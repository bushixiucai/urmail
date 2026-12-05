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
import { TenantLayout } from "@/app/layouts/tenant-layout";
import { PlatformAdminLayout } from "@/app/layouts/platform-admin-layout";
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
const MfaSettingsPage = lazy(() =>
  import("@/features/auth/mfa-settings-page").then((m) => ({
    default: m.MfaSettingsPage,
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
const PlatformPage = lazy(() =>
  import("@/features/platform/platform-page").then((m) => ({
    default: m.PlatformPage,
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
const SupportPage = lazy(() =>
  import("@/features/support/support-page").then((m) => ({
    default: m.SupportPage,
  })),
);
const PlatformSupportPage = lazy(() =>
  import("@/features/support/support-page").then((m) => ({
    default: m.PlatformSupportPage,
  })),
);
const OpenPlatformPage = lazy(() =>
  import("@/features/openplatform/open-platform-page").then((m) => ({
    default: m.OpenPlatformPage,
  })),
);
const PersonalTokensPage = lazy(() =>
  import("@/features/openplatform/personal-tokens-page").then((m) => ({
    default: m.PersonalTokensPage,
  })),
);
const AISettingsPage = lazy(() =>
  import("@/features/ai/ai-settings-page").then((m) => ({
    default: m.AISettingsPage,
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
    <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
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

function ProtectedRoute({ children }: { children: React.ReactNode }) {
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
  return <TenantLayout>{children}</TenantLayout>;
}

function PlatformAdminRoute({ children }: { children: React.ReactNode }) {
  const { isAuthenticated, isLoading, isAdmin, sessionUnavailable } = useAuth();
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
  if (!isAdmin) {
    return <Navigate to="/console" replace />;
  }
  return <PlatformAdminLayout>{children}</PlatformAdminLayout>;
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
    // FE-001 品牌链接契约：?brand=<slug> 必须跨 /webmail→/webmail/inbox 归一化保留，
    // 否则邮箱面的品牌消费（?brand= link 源）在挂载前即被剥参（#174 集成实证）。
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
  // Mount-time gate only (REVIEW-UX-001): a session dying while the tree is
  // already loaded is owned by the in-place recovery banner — route-tree
  // re-renders must not hard-bounce it to /webmail/login. Fresh navigations
  // with no live session still land on the login page via the fresh ref.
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

// The monitoring entry verifies the browser and mailbox sessions itself.
// Avoid mounting the console bootstrap and its credential cleanup on this route.
function RouteSession({ children }: { children: React.ReactNode }) {
  return useMatch("/dashboard/*") ? (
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
                path="/ai"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <AISettingsPage />
                    </LazyPage>
                  </ProtectedRoute>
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
                path="/console"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <DashboardPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/archive"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <ArchivePage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/delivery"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <DeliveryPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/marketing"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <MarketingPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/notifications"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <NotificationsPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/support"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <SupportPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/platform/support"
                element={
                  <PlatformAdminRoute>
                    <LazyPage>
                      <PlatformSupportPage />
                    </LazyPage>
                  </PlatformAdminRoute>
                }
              />
              <Route
                path="/platform/open-api"
                element={
                  <PlatformAdminRoute>
                    <LazyPage>
                      <OpenPlatformPage mode="platform" />
                    </LazyPage>
                  </PlatformAdminRoute>
                }
              />
              <Route
                path="/open-api"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <OpenPlatformPage mode="tenant" />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/open-platform"
                element={<Navigate to="/platform/open-api" replace />}
              />
              <Route
                path="/domains"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <DomainListPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/domains/:id"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <DomainDetailPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/mailboxes"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <MailboxListPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/aliases"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <AliasListPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/audit"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <AuditPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/platform"
                element={
                  <PlatformAdminRoute>
                    <LazyPage>
                      <PlatformPage />
                    </LazyPage>
                  </PlatformAdminRoute>
                }
              />
              <Route
                path="/admin"
                element={
                  <PlatformAdminRoute>
                    <LazyPage>
                      <PlatformPage />
                    </LazyPage>
                  </PlatformAdminRoute>
                }
              />
              <Route
                path="/settings/mfa"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <MfaSettingsPage />
                    </LazyPage>
                  </ProtectedRoute>
                }
              />
              <Route
                path="/settings/tokens"
                element={
                  <ProtectedRoute>
                    <LazyPage>
                      <PersonalTokensPage />
                    </LazyPage>
                  </ProtectedRoute>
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
