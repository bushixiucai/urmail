import { Suspense, useEffect, useState } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient, purgeClientSessionCaches } from "@/lib/query-client";
import {
  BrowserRouter,
  Link,
  Outlet,
  Route,
  Routes,
  Navigate,
  useLocation,
  useMatch,
  useParams,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AlertCircle, Mail } from "lucide-react";
import { ApiRequestError, request } from "@/lib/api/client";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { I18nProvider } from "@/app/providers";
import { AuthProvider, useAuth } from "@/app/auth-context";
import {
  AppErrorBoundary,
  RouteErrorBoundary,
  lazyWithRetry,
} from "@/app/app-error-boundary";
import { ForbiddenState } from "@/components/console/forbidden-state";
import {
  clearMailboxSession,
  getMailboxToken,
  hasMailboxSession,
} from "@/features/webmail/mailbox-session";
import { loadConsoleLayout, loadWorkspaceShell } from "@/app/surface-prefetch";
import { workspaceRouteLoaders } from "@/app/workspace-route-prefetch";
import {
  RouteProgressBar,
  RouteProgressFallback,
} from "@/components/route-progress-bar";

const ConsoleLayout = lazyWithRetry(() =>
  loadConsoleLayout().then((m) => ({
    default: m.ConsoleLayout,
  })),
);

const LoginPage = lazyWithRetry(() =>
  import("@/features/auth/login-page").then((m) => ({ default: m.LoginPage })),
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
const AliasListPage = lazyWithRetry(() =>
  import("@/features/aliases/alias-list-page").then((m) => ({
    default: m.AliasListPage,
  })),
);
const AuditPage = lazyWithRetry(() =>
  import("@/features/audit/audit-page").then((m) => ({
    default: m.AuditPage,
  })),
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
const PluginsInstalledPage = lazyWithRetry(() =>
  import("@/features/plugins/plugins-installed-page").then((m) => ({
    default: m.PluginsInstalledPage,
  })),
);
const PluginsCatalogPage = lazyWithRetry(() =>
  import("@/features/plugins/plugins-catalog-page").then((m) => ({
    default: m.PluginsCatalogPage,
  })),
);
const PluginsSourcesPage = lazyWithRetry(() =>
  import("@/features/plugins/plugins-sources-page").then((m) => ({
    default: m.PluginsSourcesPage,
  })),
);
const DeclarativeAppsPage = lazyWithRetry(() =>
  import("@/features/declarative-apps/declarative-apps-page").then((m) => ({
    default: m.DeclarativeAppsPage,
  })),
);
const PluginsGovernancePage = lazyWithRetry(() =>
  import("@/features/plugins/plugins-governance-page").then((m) => ({
    default: m.PluginsGovernancePage,
  })),
);
const PluginDetailPage = lazyWithRetry(() =>
  import("@/features/plugins/plugin-detail-page").then((m) => ({
    default: m.PluginDetailPage,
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
const WebmailOAuthAuthorizePage = lazyWithRetry(() =>
  import("@/features/oauth/webmail-oauth-authorize-page").then((m) => ({
    default: m.WebmailOAuthAuthorizePage,
  })),
);

const MailboxStandaloneRead = lazyWithRetry(() =>
  import("@/features/webmail/mailbox-standalone-read").then((m) => ({
    default: m.MailboxStandaloneRead,
  })),
);
const MailboxStandaloneCompose = lazyWithRetry(() =>
  import("@/features/webmail/mailbox-standalone-compose").then((m) => ({
    default: m.MailboxStandaloneCompose,
  })),
);
const ClientGuidesPage = lazyWithRetry(() =>
  import("@/features/guides/client-guides-page").then((m) => ({
    default: m.ClientGuidesPage,
  })),
);
const SetupPage = lazyWithRetry(() =>
  import("@/features/setup/setup-page").then((m) => ({ default: m.SetupPage })),
);
const WorkspaceShell = lazyWithRetry(() =>
  loadWorkspaceShell().then((m) => ({
    default: m.WorkspaceShell,
  })),
);
const MemberNotificationsPage = lazyWithRetry(() =>
  import("@/features/workspace/notifications-page").then((m) => ({
    default: m.NotificationsPage,
  })),
);
const WorkspaceHomePage = lazyWithRetry(() =>
  workspaceRouteLoaders.home().then((m) => ({
    default: m.WorkspaceHomePage,
  })),
);
const WorkspaceTasksPage = lazyWithRetry(() =>
  workspaceRouteLoaders.tasks().then((m) => ({
    default: m.TasksPage,
  })),
);
const WorkspaceNotesPage = lazyWithRetry(() =>
  workspaceRouteLoaders.notes().then((m) => ({
    default: m.NotesPage,
  })),
);
const WorkspaceContactsPage = lazyWithRetry(() =>
  workspaceRouteLoaders.contacts().then((m) => ({
    default: m.WorkspaceContactsPage,
  })),
);
const WorkspaceSettingsPage = lazyWithRetry(() =>
  workspaceRouteLoaders.settings().then((m) => ({
    default: m.WorkspaceSettingsPage,
  })),
);
const OrganizationPage = lazyWithRetry(() =>
  import("@/features/organization/organization-page").then((m) => ({
    default: m.OrganizationPage,
  })),
);
const WorkspaceAppsPage = lazyWithRetry(() =>
  workspaceRouteLoaders.apps().then((m) => ({
    default: m.WorkspaceAppsPage,
  })),
);
const McpConfirmationsPage = lazyWithRetry(() =>
  import("@/features/workspace/apps/mcp-confirmations-page").then((m) => ({
    default: m.McpConfirmationsPage,
  })),
);
const WorkspaceTrashPage = lazyWithRetry(() =>
  import("@/features/workspace/trash/trash-page").then((m) => ({
    default: m.TrashPage,
  })),
);
const WebmailNextEntry = lazyWithRetry(() =>
  workspaceRouteLoaders.mail().then((m) => ({
    default: m.WebmailNextEntry,
  })),
);
const SyncConfirmHostMount = lazyWithRetry(() =>
  import("@/features/workspace/sync/sync-confirm-provider").then((m) => ({
    default: m.SyncConfirmHostMount,
  })),
);
const CalendarEntry = lazyWithRetry(() =>
  workspaceRouteLoaders.calendar().then((m) => ({
    default: m.CalendarEntry,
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

function LazyPage({ children }: { children: React.ReactNode }) {
  return (
    <RouteErrorBoundary>
      <Suspense fallback={<RouteProgressFallback />}>{children}</Suspense>
    </RouteErrorBoundary>
  );
}

function OpenPlatformRoute() {
  const location = useLocation();
  const tab = new URLSearchParams(location.search).get("tab");
  if (tab === "plugins") {
    return <Navigate to="/console/plugins" replace />;
  }
  return <OpenPlatformPage />;
}

function WebmailHelpRoute() {
  return (
    <Navigate
      to={hasMailboxSession() ? "/workspace/mail?guides=1" : "/guides/clients"}
      replace
    />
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
  const location = useLocation();
  if (isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
        {t("state.loading")}
      </div>
    );
  }
  if (sessionUnavailable) return <SessionUnavailable />;
  if (!isAuthenticated) {
    const next = encodeURIComponent(location.pathname + location.search);
    return <Navigate to={`/login?next=${next}`} replace />;
  }
  return <ConsoleLayout />;
}

function ConsoleBareGuard() {
  const { isAuthenticated, isLoading, sessionUnavailable } = useAuth();
  const { t } = useTranslation();
  const location = useLocation();
  if (isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
        {t("state.loading")}
      </div>
    );
  }
  if (sessionUnavailable) return <SessionUnavailable />;
  if (!isAuthenticated) {
    const next = encodeURIComponent(location.pathname + location.search);
    return <Navigate to={`/login?next=${next}`} replace />;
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

function MailAliasRoute() {
  const search = window.location.search || "";
  if (hasMailboxSession()) {
    return <Navigate to={`/workspace/mail${search}`} replace />;
  }
  return <Navigate to={`/login${search}`} replace />;
}

export function WorkspaceGuard() {
  const {
    isAuthenticated,
    isLoading,
    user,
    mailbox,
    needsMailboxBinding,
    logout,
    refresh,
  } = useAuth();
  const { t } = useTranslation();
  const [identityMismatch, setIdentityMismatch] = useState(false);
  const [binding, setBinding] = useState(false);
  const [bindError, setBindError] = useState<string | null>(null);

  const hasSession = hasMailboxSession();
  const hasWorkspaceAccess = Boolean(mailbox || hasSession);
  const authEmail = user?.email?.trim().toLowerCase() ?? "";

  useEffect(() => {
    if (isLoading || mailbox || !isAuthenticated || !authEmail || !hasSession) {
      return;
    }
    if (typeof fetch !== "function") return;
    let cancelled = false;
    const headers: Record<string, string> = { Accept: "application/json" };
    const token = getMailboxToken();
    if (token) headers.Authorization = `Bearer ${token}`;

    void fetch("/api/v1/mailbox/me", {
      credentials: "include",
      headers,
    })
      .then(async (res) => {
        if (cancelled || !res.ok) return;
        const data = (await res.json()) as { address?: string } | null;
        const mbAddress =
          typeof data?.address === "string"
            ? data.address.trim().toLowerCase()
            : "";
        if (mbAddress && mbAddress !== authEmail) {
          clearMailboxSession({ silent: true });
          purgeClientSessionCaches();
          void logout();
          setIdentityMismatch(true);
        }
      })
      .catch(() => {
        // Ignore transient network errors
      });

    return () => {
      cancelled = true;
    };
  }, [isLoading, mailbox, isAuthenticated, authEmail, hasSession, logout]);

  const handleBindMailbox = async () => {
    setBinding(true);
    setBindError(null);
    try {
      await request("/api/v1/auth/bind-mailbox", { method: "POST" });
      await refresh();
    } catch (err: unknown) {
      if (err instanceof ApiRequestError) {
        setBindError(
          t(`error.${err.code}`, {
            defaultValue: t("workspace.bind_mailbox.failed"),
          }),
        );
      } else {
        setBindError(t("workspace.bind_mailbox.failed"));
      }
    } finally {
      setBinding(false);
    }
  };

  if (isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
        {t("state.loading")}
      </div>
    );
  }
  if (identityMismatch) {
    return <Navigate to="/login" replace />;
  }
  if (hasWorkspaceAccess) {
    return <WorkspaceShell />;
  }
  if (isAuthenticated && needsMailboxBinding && !mailbox) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-background p-4">
        <Card className="w-full max-w-md" data-testid="bind-mailbox-card">
          <CardHeader>
            <div className="flex items-center gap-2">
              <Mail className="h-5 w-5 text-primary" />
              <CardTitle>{t("workspace.bind_mailbox.title")}</CardTitle>
            </div>
            <CardDescription>
              {t("workspace.bind_mailbox.description")}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {bindError && (
              <div
                role="alert"
                className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive"
              >
                <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
                <span>{bindError}</span>
              </div>
            )}
            <div className="flex flex-col gap-2">
              <Button
                type="button"
                onClick={() => void handleBindMailbox()}
                disabled={binding}
              >
                {binding
                  ? t("workspace.bind_mailbox.binding")
                  : t("workspace.bind_mailbox.action")}
              </Button>
              <Button type="button" variant="outline" asChild>
                <Link to="/console">
                  {t("workspace.bind_mailbox.open_console")}
                </Link>
              </Button>
            </div>
          </CardContent>
        </Card>
      </div>
    );
  }
  if (isAuthenticated) {
    return <Navigate to="/console" replace />;
  }
  return <Navigate to="/login" replace />;
}

function WebmailFolderRedirect() {
  const { folderEnc } = useParams<{ folderEnc?: string }>();
  const target = folderEnc
    ? `/workspace/mail/folder/${encodeURIComponent(folderEnc)}`
    : "/workspace/mail";
  return <Navigate to={target} replace />;
}

function WebmailSearchRedirect({ to }: { to: string }) {
  const { search } = useLocation();
  return <Navigate to={`${to}${search}`} replace />;
}

function PeopleRedirect() {
  const tab = new URLSearchParams(window.location.search).get("tab");
  const target =
    tab === "calendar" ? "/workspace/calendar" : "/workspace/contacts";
  return <Navigate to={target} replace />;
}

/**
 * M5 全局确认宿主：成员面（工作区 / 网页邮箱）里任何入口的写入遇到服务端 428 都能弹出二次确认，
 * 并在删除后显示撤销条；不依赖具体页面是否自带 Provider。
 */
function SyncConfirmHostGate() {
  const inWorkspace = useMatch("/workspace/*");
  const inWebmail = useMatch("/webmail/*");
  const inMail = useMatch("/mail");
  const onMemberSurface = Boolean(inWorkspace || inWebmail || inMail);
  if (!onMemberSurface) return null;
  return (
    <Suspense fallback={null}>
      <SyncConfirmHostMount />
    </Suspense>
  );
}

function RouteSession({ children }: { children: React.ReactNode }) {
  const isDashboard = Boolean(useMatch("/dashboard/*"));
  return isDashboard ? children : <AuthProvider>{children}</AuthProvider>;
}

export function App() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <BrowserRouter>
            <RouteProgressBar />
            <RouteSession>
              <SyncConfirmHostGate />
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
                  path="/mailbox/sieve"
                  element={
                    <Navigate to="/workspace/settings?tab=rules" replace />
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
                  element={<WebmailSearchRedirect to="/login" />}
                />
                <Route
                  path="/webmail/inbox"
                  element={<Navigate to="/workspace/mail" replace />}
                />
                <Route
                  path="/webmail/folder/:folderEnc"
                  element={<WebmailFolderRedirect />}
                />
                <Route
                  path="/webmail/calendar"
                  element={<Navigate to="/workspace/calendar" replace />}
                />
                <Route
                  path="/webmail/contacts"
                  element={<Navigate to="/workspace/contacts" replace />}
                />
                <Route
                  path="/webmail/settings"
                  element={
                    <Navigate to="/workspace/settings?tab=account" replace />
                  }
                />
                <Route path="/webmail/people" element={<PeopleRedirect />} />
                <Route path="/webmail/help" element={<WebmailHelpRoute />} />
                <Route
                  path="/webmail/read"
                  element={<WebmailSearchRedirect to="/workspace/mail/read" />}
                />
                <Route
                  path="/webmail/compose"
                  element={
                    <WebmailSearchRedirect to="/workspace/mail/compose" />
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
                  path="/webmail/*"
                  element={<WebmailSearchRedirect to="/workspace/mail" />}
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
                  path="/webmail"
                  element={<WebmailSearchRedirect to="/workspace/mail" />}
                />

                {/* Unified Workspace (/workspace/*) */}
                <Route
                  path="/workspace"
                  element={
                    <LazyPage>
                      <WorkspaceGuard />
                    </LazyPage>
                  }
                >
                  <Route
                    index
                    element={
                      <LazyPage>
                        <WorkspaceHomePage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="notifications"
                    element={
                      <LazyPage>
                        <MemberNotificationsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="notifications/preferences"
                    element={
                      <LazyPage>
                        <MemberNotificationsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="mail"
                    element={
                      <LazyPage>
                        <WebmailNextEntry />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="mail/folder/:folderEnc"
                    element={
                      <LazyPage>
                        <WebmailNextEntry />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="mail/read"
                    element={
                      <LazyPage>
                        <MailboxStandaloneRead />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="mail/compose"
                    element={
                      <LazyPage>
                        <MailboxStandaloneCompose />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="calendar"
                    element={
                      <LazyPage>
                        <CalendarEntry />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="contacts"
                    element={
                      <LazyPage>
                        <WorkspaceContactsPage defaultTab="org" />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="directory"
                    element={
                      <LazyPage>
                        <WorkspaceContactsPage defaultTab="org" />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="settings"
                    element={
                      <LazyPage>
                        <WorkspaceSettingsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="tasks"
                    element={
                      <LazyPage>
                        <WorkspaceTasksPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="notes"
                    element={
                      <LazyPage>
                        <WorkspaceNotesPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="apps"
                    element={
                      <LazyPage>
                        <WorkspaceAppsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="mcp-confirmations"
                    element={
                      <LazyPage>
                        <McpConfirmationsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="trash"
                    element={
                      <LazyPage>
                        <WorkspaceTrashPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="apps/:pluginId"
                    element={
                      <LazyPage>
                        <WorkspaceAppsPage />
                      </LazyPage>
                    }
                  />
                  <Route
                    path="apps/:pluginId/:view"
                    element={
                      <LazyPage>
                        <WorkspaceAppsPage />
                      </LazyPage>
                    }
                  />
                </Route>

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
                    element={<Navigate to="/console/appearance" replace />}
                  />
                  <Route
                    path="appearance/catalog"
                    element={<Navigate to="/console/appearance" replace />}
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
                    path="plugins"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <PluginsInstalledPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="plugins/catalog"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <PluginsCatalogPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="plugins/sources"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <PluginsSourcesPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="plugins/declarative"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <DeclarativeAppsPage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="plugins/governance"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <PluginsGovernancePage />
                        </LazyPage>
                      </PermissionGate>
                    }
                  />
                  <Route
                    path="plugins/:pluginId"
                    element={
                      <PermissionGate anyOf={["plugins:read", "plugins:write"]}>
                        <LazyPage>
                          <PluginDetailPage />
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
                          <OpenPlatformRoute />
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
