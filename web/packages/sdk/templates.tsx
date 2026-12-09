import {
  Component,
  useEffect,
  useState,
  type ComponentType,
  type ErrorInfo,
  type ReactNode,
} from "react";
import { defaultHookRegistry, type HookRegistry } from "@urmail/hooks";
import { defaultRegionRegistry, type RegionRegistry } from "./regions";

export interface ActiveTheme {
  id: string;
  name?: string;
  templates?: Record<string, ComponentType<Record<string, unknown>>>;
}

let currentActiveTheme: ActiveTheme | null = null;
const themeListeners = new Set<() => void>();

export function setActiveTheme(theme: ActiveTheme | null): void {
  currentActiveTheme = theme;
  for (const listener of themeListeners) {
    try {
      listener();
    } catch {
      // ignore
    }
  }
}

export function getActiveTheme(): ActiveTheme | null {
  return currentActiveTheme;
}

export function subscribeActiveTheme(listener: () => void): () => void {
  themeListeners.add(listener);
  return () => {
    themeListeners.delete(listener);
  };
}

interface TemplateErrorBoundaryProps {
  templateName: string;
  fallback: ReactNode;
  onError?: () => void;
  children: ReactNode;
}

interface TemplateErrorBoundaryState {
  hasError: boolean;
}

class TemplateErrorBoundary extends Component<
  TemplateErrorBoundaryProps,
  TemplateErrorBoundaryState
> {
  state: TemplateErrorBoundaryState = { hasError: false };

  static getDerivedStateFromError(): TemplateErrorBoundaryState {
    return { hasError: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    console.warn(
      `[sdk/templates] Template "${this.props.templateName}" threw during render; falling back to core default:`,
      error,
      info.componentStack,
    );
    this.props.onError?.();
  }

  render(): ReactNode {
    if (this.state.hasError) {
      return this.props.fallback;
    }
    return this.props.children;
  }
}

export interface ResolveTemplateOptions {
  hooks?: HookRegistry;
  regions?: RegionRegistry;
  activeTheme?: ActiveTheme | null;
}

/**
 * Resolves a template component using the hierarchy:
 * 1) ActiveTheme.templates[name]
 * 2) hooks.applyFilters('theme.template:' + name, Comp)
 * 3) coreDefault
 *
 * Wraps non-default templates with an error boundary and a required-regions
 * check; if rendering fails or any required region is not mounted, falls back
 * to `coreDefault`.
 */
export function resolveTemplate<P extends object = Record<string, unknown>>(
  name: string,
  coreDefault: ComponentType<P>,
  requiredRegions: string[] = [],
  options: ResolveTemplateOptions = {},
): ComponentType<P> {
  const hooks = options.hooks ?? defaultHookRegistry;
  const regions = options.regions ?? defaultRegionRegistry;
  const theme =
    options.activeTheme !== undefined
      ? options.activeTheme
      : currentActiveTheme;

  const themeComp = theme?.templates?.[name] as ComponentType<P> | undefined;
  const baseCandidate = themeComp ?? coreDefault;

  let filteredCandidate: ComponentType<P> = baseCandidate;
  try {
    filteredCandidate = hooks.applyFilters<ComponentType<P>>(
      `theme.template:${name}`,
      baseCandidate,
      { name, requiredRegions, themeId: theme?.id ?? null },
    );
  } catch (err) {
    console.warn(
      `[sdk/templates] Filter "theme.template:${name}" failed; using core default:`,
      err,
    );
    filteredCandidate = coreDefault;
  }

  const Candidate = filteredCandidate || coreDefault;
  if (Candidate === coreDefault) {
    return coreDefault;
  }

  const CoreDefault = coreDefault;

  function GuardedTemplate(props: P) {
    const [fellBack, setFellBack] = useState(false);

    useEffect(() => {
      if (fellBack || requiredRegions.length === 0) return;
      const missing = requiredRegions.filter(
        (regionName) => !regions.isRegionMounted(regionName),
      );
      if (missing.length > 0) {
        console.warn(
          `[sdk/templates] Template "${name}" is missing required region(s) [${missing.join(", ")}]; falling back to core default.`,
        );
        setFellBack(true);
      }
    }, [fellBack]);

    if (fellBack) {
      return <CoreDefault {...props} />;
    }

    return (
      <TemplateErrorBoundary
        templateName={name}
        fallback={<CoreDefault {...props} />}
        onError={() => setFellBack(true)}
      >
        <Candidate {...props} />
      </TemplateErrorBoundary>
    );
  }

  GuardedTemplate.displayName = `ResolvedTemplate(${name})`;
  return GuardedTemplate;
}
