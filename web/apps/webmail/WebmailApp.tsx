import { Suspense, useRef } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { I18nProvider } from "@urmail/i18n";
import {
  AppErrorBoundary,
  RouteErrorBoundary,
  lazyWithRetry,
} from "@/app/app-error-boundary";
import { hasMailboxSession } from "@/features/webmail/mailbox-api";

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
const MailboxLoginPage = lazyWithRetry(() =>
  import("@/features/webmail/mailbox-login-page").then((m) => ({
    default: m.MailboxLoginPage,
  })),
);
const WebmailNextEntry = lazyWithRetry(() =>
  import("@/features/webmail-next/webmail-next-entry").then((m) => ({
    default: m.WebmailNextEntry,
  })),
);
const WebmailOAuthAuthorizePage = lazyWithRetry(() =>
  import("@/features/oauth/webmail-oauth-authorize-page").then((m) => ({
    default: m.WebmailOAuthAuthorizePage,
  })),
);
const NotFoundPage = lazyWithRetry(() =>
  import("@/features/not-found/not-found-page").then((m) => ({
    default: m.NotFoundPage,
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
  return (
    <RouteErrorBoundary>
      <Suspense fallback={<RouteFallback />}>{children}</Suspense>
    </RouteErrorBoundary>
  );
}

function WebmailHelpRoute() {
  return (
    <Navigate
      to={hasMailboxSession() ? "/webmail/inbox?guides=1" : "/guides/clients"}
      replace
    />
  );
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

export function WebmailApp() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <BrowserRouter>
            <Routes>
              <Route
                path="/"
                element={
                  <LazyPage>
                    <WebmailRoute />
                  </LazyPage>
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
                path="/mailbox/sieve"
                element={
                  <Navigate to="/webmail/inbox?settings=rules" replace />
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
              <Route path="/webmail/help" element={<WebmailHelpRoute />} />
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
                path="/oauth/authorize"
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
                path="*"
                element={
                  <LazyPage>
                    <NotFoundPage />
                  </LazyPage>
                }
              />
            </Routes>
          </BrowserRouter>
        </I18nProvider>
      </QueryClientProvider>
    </AppErrorBoundary>
  );
}
