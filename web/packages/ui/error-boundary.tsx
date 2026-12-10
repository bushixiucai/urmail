import { Component, type ErrorInfo, type ReactNode } from "react";

export interface ExtensionErrorBoundaryProps {
  namespace: string;
  /**
   * Rendered after a render error. Defaults to a hidden, text-free marker so a
   * broken extension contribution disappears without affecting the page.
   */
  fallback?: ReactNode | ((error: Error) => ReactNode);
  onError?: (error: Error, info: ErrorInfo) => void;
  /** When this value changes, a previously caught error is cleared and children are retried. */
  resetKey?: unknown;
  children: ReactNode;
}

interface ExtensionErrorBoundaryState {
  error: Error | null;
}

export class ExtensionErrorBoundary extends Component<
  ExtensionErrorBoundaryProps,
  ExtensionErrorBoundaryState
> {
  state: ExtensionErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ExtensionErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    console.warn(
      `[ui/error-boundary] Extension render error in namespace "${this.props.namespace}":`,
      error,
      info.componentStack,
    );
    this.props.onError?.(error, info);
  }

  componentDidUpdate(prevProps: ExtensionErrorBoundaryProps): void {
    if (
      this.state.error !== null &&
      !Object.is(prevProps.resetKey, this.props.resetKey)
    ) {
      this.setState({ error: null });
    }
  }

  render(): ReactNode {
    const { error } = this.state;
    if (error) {
      const { fallback } = this.props;
      if (fallback === undefined) {
        return <span hidden data-um-extension-error={this.props.namespace} />;
      }
      return typeof fallback === "function" ? fallback(error) : fallback;
    }
    return this.props.children;
  }
}
