import { Component, type ErrorInfo, type ReactNode } from "react";

export interface ExtensionErrorBoundaryProps {
  namespace: string;
  fallback?: ReactNode | ((error: Error) => ReactNode);
  onError?: (error: Error, info: ErrorInfo) => void;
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

  render(): ReactNode {
    const { error } = this.state;
    if (error) {
      const { fallback = null } = this.props;
      return typeof fallback === "function" ? fallback(error) : fallback;
    }
    return this.props.children;
  }
}
