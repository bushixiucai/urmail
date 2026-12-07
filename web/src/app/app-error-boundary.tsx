import {
  Component,
  lazy,
  type ComponentType,
  type ErrorInfo,
  type LazyExoticComponent,
  type ReactNode,
} from "react";
import { useLocation } from "react-router-dom";
import i18n from "i18next";

const CHUNK_RELOAD_TS_KEY = "urmail.chunk-reload-ts";
const CHUNK_RELOAD_COOLDOWN_MS = 15_000;

let preloadListenerInstalled = false;

export function isChunkLoadError(error: unknown): boolean {
  const message =
    error instanceof Error
      ? `${error.name} ${error.message}`
      : typeof error === "string"
        ? error
        : "";
  if (!message) return false;
  return (
    message.includes("ChunkLoadError") ||
    message.includes("Failed to fetch dynamically imported module") ||
    message.includes("Importing a module script failed") ||
    message.includes("error loading dynamically imported module") ||
    message.includes("Loading chunk") ||
    message.includes("Unable to preload CSS")
  );
}

function canTriggerChunkReload(): boolean {
  if (typeof window === "undefined") return false;
  try {
    const raw = window.sessionStorage.getItem(CHUNK_RELOAD_TS_KEY);
    if (!raw) return true;
    const prev = Number(raw);
    if (!Number.isFinite(prev)) return true;
    return Date.now() - prev > CHUNK_RELOAD_COOLDOWN_MS;
  } catch {
    return false;
  }
}

function markChunkReloadAttempt(): void {
  if (typeof window === "undefined") return;
  try {
    window.sessionStorage.setItem(CHUNK_RELOAD_TS_KEY, String(Date.now()));
  } catch {
    // Ignore storage failures.
  }
}

export function installPreloadErrorRecovery(): void {
  if (typeof window === "undefined" || preloadListenerInstalled) return;
  preloadListenerInstalled = true;
  window.addEventListener("vite:preloadError", (event) => {
    if (!canTriggerChunkReload()) return;
    event.preventDefault();
    markChunkReloadAttempt();
    window.location.reload();
  });
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms));
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function lazyWithRetry<T extends ComponentType<any>>(
  importer: () => Promise<{ default: T }>,
): LazyExoticComponent<T> {
  return lazy(async () => {
    try {
      return await importer();
    } catch (firstErr) {
      if (!isChunkLoadError(firstErr)) {
        throw firstErr;
      }
      await sleep(250);
      try {
        return await importer();
      } catch (secondErr) {
        if (isChunkLoadError(secondErr) && canTriggerChunkReload()) {
          markChunkReloadAttempt();
          window.location.reload();
          return new Promise<{ default: T }>(() => {});
        }
        throw secondErr;
      }
    }
  });
}

function safeT(key: string, fallback: string): string {
  try {
    if (i18n.isInitialized && i18n.exists(key)) {
      return i18n.t(key);
    }
  } catch {
    // Fall back to static text when i18n is not ready.
  }
  return fallback;
}

export interface AppErrorBoundaryProps {
  children: ReactNode;
  resetKey?: string;
}

interface AppErrorBoundaryState {
  hasError: boolean;
  error: Error | null;
}

export class AppErrorBoundary extends Component<
  AppErrorBoundaryProps,
  AppErrorBoundaryState
> {
  constructor(props: AppErrorBoundaryProps) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error: Error): AppErrorBoundaryState {
    return { hasError: true, error };
  }

  componentDidUpdate(prevProps: AppErrorBoundaryProps): void {
    if (this.state.hasError && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ hasError: false, error: null });
    }
  }

  componentDidCatch(error: Error, errorInfo: ErrorInfo): void {
    console.error("[urmail] unhandled render error:", error, errorInfo);
  }

  reset = (): void => {
    this.setState({ hasError: false, error: null });
  };

  render(): ReactNode {
    if (!this.state.hasError) {
      return this.props.children;
    }

    const chunkError = isChunkLoadError(this.state.error);
    const title = chunkError
      ? safeT("error.chunk_load_title", "页面资源已更新或加载失败")
      : safeT("error.render_title", "页面渲染出现异常");
    const description = chunkError
      ? safeT(
          "error.chunk_load_desc",
          "应用版本可能刚更新或网络发生抖动，请刷新页面以获取最新资源。",
        )
      : safeT(
          "error.render_desc",
          "当前页面遇到意外错误，您可以重试或刷新页面恢复。",
        );
    const retryLabel = safeT("action.retry", "重试");
    const reloadLabel = safeT("action.reload", "刷新页面");

    return (
      <div
        role="alert"
        data-testid="app-error-boundary-fallback"
        className="min-h-[50vh] w-full flex items-center justify-center p-6 bg-background text-foreground"
      >
        <div className="max-w-md w-full rounded-xl border border-border bg-card p-6 text-center shadow-sm space-y-4">
          <div className="space-y-1.5">
            <h2 className="text-base font-semibold text-foreground">{title}</h2>
            <p className="text-sm text-muted-foreground">{description}</p>
            {this.state.error?.message && (
              <p className="mt-2 rounded bg-muted px-2.5 py-1.5 font-mono text-xs text-destructive break-all">
                {this.state.error.message}
              </p>
            )}
          </div>
          <div className="flex items-center justify-center gap-2.5">
            {!chunkError && (
              <button
                type="button"
                data-testid="app-error-boundary-retry"
                onClick={this.reset}
                className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground hover:bg-accent transition-colors cursor-pointer"
              >
                {retryLabel}
              </button>
            )}
            <button
              type="button"
              data-testid="app-error-boundary-reload"
              onClick={() => window.location.reload()}
              className="inline-flex items-center justify-center rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:opacity-90 transition-opacity cursor-pointer"
            >
              {reloadLabel}
            </button>
          </div>
        </div>
      </div>
    );
  }
}

export function RouteErrorBoundary({ children }: { children: ReactNode }) {
  const location = useLocation();
  return (
    <AppErrorBoundary resetKey={`${location.pathname}${location.search}`}>
      {children}
    </AppErrorBoundary>
  );
}
