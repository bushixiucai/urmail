import {
  Component,
  useEffect,
  useState,
  useSyncExternalStore,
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

/** A function component, or a memo/forwardRef/lazy exotic component object. */
function isComponentLike<T>(value: unknown): value is T {
  return (
    typeof value === "function" ||
    (typeof value === "object" && value !== null && "$$typeof" in value)
  );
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

function resolveCandidateComponent<P extends object>(
  name: string,
  coreDefault: ComponentType<P>,
  requiredRegions: string[],
  hooks: HookRegistry,
  theme: ActiveTheme | null,
): ComponentType<P> {
  const themeComp = theme?.templates?.[name] as ComponentType<P> | undefined;
  const filterName = `theme.template:${name}`;
  const hasTemplateFilter = hooks.hasFilter(filterName);
  // Guardrail: if a theme both exports a template override and registers a
  // template filter, prefer the filter wrapping coreDefault so core content
  // is never accidentally wiped or double-wrapped.
  const baseCandidate =
    themeComp && hasTemplateFilter ? coreDefault : (themeComp ?? coreDefault);

  let filteredCandidate: ComponentType<P> = baseCandidate;
  try {
    // A filter may only hand back something React can render as a component.
    filteredCandidate = hooks.applyFiltersChecked<ComponentType<P>>(
      filterName,
      baseCandidate,
      isComponentLike<ComponentType<P>>,
      { name, requiredRegions, themeId: theme?.id ?? null },
    );
  } catch (err) {
    console.warn(
      `[sdk/templates] Filter "theme.template:${name}" failed; using core default:`,
      err,
    );
    filteredCandidate = coreDefault;
  }

  return filteredCandidate || coreDefault;
}

export function useResolvedTemplate<P extends object = Record<string, unknown>>(
  name: string,
  coreDefault: ComponentType<P>,
  requiredRegions: string[] = [],
  options: ResolveTemplateOptions = {},
): ComponentType<P> {
  const hooks = options.hooks ?? defaultHookRegistry;
  const subscribedTheme = useSyncExternalStore(
    subscribeActiveTheme,
    getActiveTheme,
    getActiveTheme,
  );
  useSyncExternalStore(hooks.subscribe, hooks.getVersion, hooks.getVersion);

  const theme =
    options.activeTheme !== undefined ? options.activeTheme : subscribedTheme;

  return resolveCandidateComponent(
    name,
    coreDefault,
    requiredRegions,
    hooks,
    theme,
  );
}

const resolvedTemplateCache = new WeakMap<
  ComponentType<never>,
  Map<string, ComponentType<never>>
>();

function createReactiveTemplate<P extends object>(
  name: string,
  coreDefault: ComponentType<P>,
  requiredRegions: string[],
  options: ResolveTemplateOptions,
): ComponentType<P> {
  const hooks = options.hooks ?? defaultHookRegistry;
  const regions = options.regions ?? defaultRegionRegistry;
  const CoreDefault = coreDefault;

  function ReactiveTemplate(props: P) {
    const subscribedTheme = useSyncExternalStore(
      subscribeActiveTheme,
      getActiveTheme,
      getActiveTheme,
    );
    useSyncExternalStore(hooks.subscribe, hooks.getVersion, hooks.getVersion);

    const theme =
      options.activeTheme !== undefined ? options.activeTheme : subscribedTheme;

    const Candidate = resolveCandidateComponent(
      name,
      CoreDefault,
      requiredRegions,
      hooks,
      theme,
    );

    const [failedCandidate, setFailedCandidate] =
      useState<ComponentType<P> | null>(null);
    const fellBack = failedCandidate === Candidate;

    useEffect(() => {
      if (
        Candidate === CoreDefault ||
        fellBack ||
        requiredRegions.length === 0
      ) {
        return;
      }
      const verifyRequired = () => {
        const missing = requiredRegions.filter(
          (regionName) => !regions.isRegionMounted(regionName),
        );
        if (missing.length > 0) {
          console.warn(
            `[sdk/templates] Template "${name}" is missing required region(s) [${missing.join(", ")}]; falling back to core default.`,
          );
          setFailedCandidate(() => Candidate);
        }
      };
      verifyRequired();
      return regions.subscribe(verifyRequired);
    }, [Candidate, fellBack]);

    if (Candidate === CoreDefault || fellBack) {
      return <CoreDefault {...props} />;
    }

    return (
      <TemplateErrorBoundary
        templateName={name}
        fallback={<CoreDefault {...props} />}
        onError={() => setFailedCandidate(() => Candidate)}
      >
        <Candidate {...props} />
      </TemplateErrorBoundary>
    );
  }

  ReactiveTemplate.displayName = `ResolvedTemplate(${name})`;
  return ReactiveTemplate;
}

/**
 * Resolves a template component using the hierarchy:
 * 1) ActiveTheme.templates[name]
 * 2) hooks.applyFilters('theme.template:' + name, Comp)
 * 3) coreDefault
 *
 * Subscribes to active theme & hook updates via `useSyncExternalStore` so
 * asynchronously loaded ESM themes re-render templates immediately.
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
  const canCache =
    options.activeTheme === undefined && !options.hooks && !options.regions;

  if (!canCache) {
    return createReactiveTemplate(name, coreDefault, requiredRegions, options);
  }

  const cacheKey = `${name}|${requiredRegions.join(",")}`;
  let byKey = resolvedTemplateCache.get(coreDefault as ComponentType<never>);
  if (!byKey) {
    byKey = new Map();
    resolvedTemplateCache.set(coreDefault as ComponentType<never>, byKey);
  }
  const cached = byKey.get(cacheKey);
  if (cached) {
    return cached as unknown as ComponentType<P>;
  }

  const created = createReactiveTemplate(
    name,
    coreDefault,
    requiredRegions,
    options,
  );
  byKey.set(cacheKey, created as unknown as ComponentType<never>);
  return created;
}
