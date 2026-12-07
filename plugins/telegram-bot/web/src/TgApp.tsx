import { Suspense } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { I18nProvider } from "@/app/providers";
import {
  AppErrorBoundary,
  RouteErrorBoundary,
  lazyWithRetry,
} from "@/app/app-error-boundary";

const TgAppPage = lazyWithRetry(() =>
  import("@/features/tg-app/tg-app-page").then((m) => ({
    default: m.TgAppPage,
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

export function TgApp() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <BrowserRouter>
            <RouteErrorBoundary>
              <Suspense fallback={<RouteFallback />}>
                <Routes>
                  <Route path="/" element={<TgAppPage />} />
                  <Route path="/tg" element={<TgAppPage />} />
                  <Route path="/tg-app" element={<TgAppPage />} />
                  <Route path="*" element={<TgAppPage />} />
                </Routes>
              </Suspense>
            </RouteErrorBoundary>
          </BrowserRouter>
        </I18nProvider>
      </QueryClientProvider>
    </AppErrorBoundary>
  );
}
