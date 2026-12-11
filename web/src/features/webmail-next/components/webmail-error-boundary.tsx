import { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RotateCcw, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";

export interface WebmailErrorBoundaryProps {
  children: ReactNode;
  fallback?:
    ReactNode | ((props: { error: Error; reset: () => void }) => ReactNode);
  title?: string;
  description?: string;
  onError?: (error: Error, errorInfo: ErrorInfo) => void;
  onReset?: () => void;
}

interface State {
  hasError: boolean;
  error: Error | null;
}

class ErrorBoundaryClass extends Component<
  WebmailErrorBoundaryProps & {
    defaultTitle?: string;
    defaultDescription?: string;
    retryLabel?: string;
    fallbackThemeLabel?: string;
  },
  State
> {
  constructor(
    props: WebmailErrorBoundaryProps & {
      defaultTitle?: string;
      defaultDescription?: string;
      retryLabel?: string;
      fallbackThemeLabel?: string;
    },
  ) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error: Error): State {
    return { hasError: true, error };
  }

  componentDidCatch(error: Error, errorInfo: ErrorInfo) {
    if (this.props.onError) {
      this.props.onError(error, errorInfo);
    }
  }

  reset = () => {
    if (this.props.onReset) {
      this.props.onReset();
    }
    this.setState({ hasError: false, error: null });
  };

  switchToFallbackTheme = () => {
    if (typeof window === "undefined") return;
    try {
      const url = new URL(window.location.href);
      url.searchParams.set("fallback_theme", "1");
      if (typeof window.location.assign === "function") {
        window.location.assign(url.toString());
      } else {
        window.location.href = url.toString();
      }
    } catch {
      if (typeof window.location.assign === "function") {
        window.location.assign("?fallback_theme=1");
      } else {
        window.location.href = "?fallback_theme=1";
      }
    }
  };

  render() {
    if (this.state.hasError) {
      if (typeof this.props.fallback === "function") {
        return this.props.fallback({
          error: this.state.error || new Error("Unknown error"),
          reset: this.reset,
        });
      }
      if (this.props.fallback) {
        return this.props.fallback;
      }

      const title =
        this.props.title || this.props.defaultTitle || "Something went wrong";
      const desc =
        this.props.description ||
        this.props.defaultDescription ||
        "An unexpected error occurred while rendering this section. Your data is safe.";
      const retryText = this.props.retryLabel || "Try Again";
      const fallbackThemeText =
        this.props.fallbackThemeLabel || "Switch to Built-in Default Theme";

      return (
        <div
          data-testid="webmail-error-boundary-fallback"
          className="p-6 bg-[var(--um-surface)] border border-[var(--um-border)] rounded-xl text-center space-y-3 m-4 shadow-[var(--um-shadow-card)]"
        >
          <div className="w-10 h-10 mx-auto rounded-full bg-[var(--um-danger-fill-soft)] flex items-center justify-center text-[var(--um-danger-strong)]">
            <AlertTriangle className="w-5 h-5" />
          </div>
          <div>
            <h4 className="text-sm font-semibold text-[var(--um-ink)]">
              {title}
            </h4>
            <p className="text-xs text-[var(--um-ink-secondary)] mt-1 max-w-md mx-auto">
              {desc}
            </p>
            {this.state.error && (
              <p className="text-xs font-mono text-[var(--um-danger-text)] bg-[var(--um-danger-fill)] px-2 py-1 rounded mt-2 inline-block max-w-full truncate">
                {this.state.error.message}
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <button
              data-testid="btn-error-boundary-retry"
              type="button"
              onClick={this.reset}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 bg-[var(--um-cta)] text-[var(--um-cta-foreground)] text-xs font-medium rounded-lg hover:bg-[var(--um-cta-hover)] transition-colors"
            >
              <RotateCcw className="w-3.5 h-3.5" />
              <span>{retryText}</span>
            </button>
            <button
              data-testid="btn-error-boundary-fallback-theme"
              type="button"
              onClick={this.switchToFallbackTheme}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 border border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] text-xs font-medium rounded-lg hover:bg-[var(--um-surface-muted)] transition-colors"
            >
              <ShieldCheck className="w-3.5 h-3.5" />
              <span>{fallbackThemeText}</span>
            </button>
          </div>
        </div>
      );
    }

    return this.props.children;
  }
}

export function WebmailErrorBoundary(props: WebmailErrorBoundaryProps) {
  const { t } = useTranslation();
  return (
    <ErrorBoundaryClass
      {...props}
      defaultTitle={t(
        "webmail_next.error_boundary.title",
        "Something went wrong",
      )}
      defaultDescription={t(
        "webmail_next.error_boundary.description",
        "An unexpected error occurred while rendering this section. Your data is safe.",
      )}
      retryLabel={t("webmail_next.error_boundary.retry", "Try Again")}
      fallbackThemeLabel={t(
        "webmail_next.error_boundary.fallback_theme",
        "Switch to Built-in Default Theme",
      )}
    />
  );
}
