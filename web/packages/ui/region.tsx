import { useEffect, useSyncExternalStore, type ReactNode } from "react";
import { useHookRegistry } from "@urmail/hooks";
import {
  defaultRegionRegistry,
  type RegionItem,
  type RegionRegistry,
} from "@urmail/sdk";
import { ExtensionErrorBoundary } from "./error-boundary";

export interface RegionProps<TContext = Record<string, unknown>> {
  name: string;
  context?: TContext;
  layout?: "vertical" | "horizontal";
  fallback?: ReactNode;
  className?: string;
  regionRegistry?: RegionRegistry;
  itemOrder?: string[];
  namespaceFilter?: string | string[];
  maxItemsPerNamespace?: number;
  /**
   * Allows `region.override:<name>` filters to replace the whole region.
   * Defaults to `false`: only regions that explicitly opt in (typically theme
   * regions declared in a theme manifest) can be replaced by extensions.
   */
  allowOverride?: boolean;
}

function RegionItemRenderer<TContext>({
  item,
  context,
}: {
  item: RegionItem<TContext>;
  context: TContext;
}) {
  return <>{item.render(context)}</>;
}

export function Region<
  TContext extends Record<string, unknown> = Record<string, unknown>,
>({
  name,
  context = {} as TContext,
  layout = "vertical",
  fallback = null,
  className,
  regionRegistry = defaultRegionRegistry,
  itemOrder,
  namespaceFilter,
  maxItemsPerNamespace,
  allowOverride = false,
}: RegionProps<TContext>) {
  const hookRegistry = useHookRegistry();

  useSyncExternalStore(
    regionRegistry.subscribe,
    regionRegistry.getVersion,
    regionRegistry.getVersion,
  );

  useEffect(() => {
    return regionRegistry.mountRegion(name);
  }, [regionRegistry, name]);

  // Level 1: Registered items sorted by (priority, namespace, insertionSeq)
  const registeredItems = regionRegistry.getItemsForRegion<TContext>(
    name,
    context,
  );

  // Level 2: region.items:<name> Filter
  const filteredItemsRaw = hookRegistry.applyFilters<RegionItem<TContext>[]>(
    `region.items:${name}`,
    registeredItems,
    context,
  );
  let guardedItems: RegionItem<TContext>[] = Array.isArray(filteredItemsRaw)
    ? filteredItemsRaw.filter(
        (it): it is RegionItem<TContext> =>
          Boolean(it) &&
          typeof it === "object" &&
          typeof it.id === "string" &&
          it.id.length > 0 &&
          typeof it.namespace === "string" &&
          it.namespace.length > 0 &&
          typeof it.render === "function",
      )
    : registeredItems;
  if (namespaceFilter !== undefined) {
    const allowedNamespaces = new Set(
      Array.isArray(namespaceFilter) ? namespaceFilter : [namespaceFilter],
    );
    guardedItems = guardedItems.filter((it) =>
      allowedNamespaces.has(it.namespace),
    );
  }
  if (maxItemsPerNamespace && maxItemsPerNamespace > 0) {
    const counts = new Map<string, number>();
    guardedItems = guardedItems.filter((it) => {
      const nextCount = (counts.get(it.namespace) ?? 0) + 1;
      if (nextCount > maxItemsPerNamespace) {
        return false;
      }
      counts.set(it.namespace, nextCount);
      return true;
    });
  }
  const filteredItems =
    itemOrder && itemOrder.length > 0 && guardedItems.length > 1
      ? [...guardedItems].sort((a, b) => {
          const rank = (it: RegionItem<TContext>) => {
            const slug = it.namespace.replace(/^plugin:/, "");
            const idx = itemOrder.findIndex(
              (key) => key === slug || key === it.namespace || key === it.id,
            );
            return idx === -1 ? Number.MAX_SAFE_INTEGER : idx;
          };
          return rank(a) - rank(b);
        })
      : guardedItems;

  // Level 4: region.override:<name> Filter (full replacement)
  const override = allowOverride
    ? hookRegistry.applyFilters<ReactNode | null>(
        `region.override:${name}`,
        null,
        { context, items: filteredItems, fallback },
      )
    : null;

  if (override !== null && override !== undefined) {
    return (
      <ExtensionErrorBoundary
        namespace={`region.override:${name}`}
        fallback={fallback}
      >
        {override}
      </ExtensionErrorBoundary>
    );
  }

  if (!filteredItems || filteredItems.length === 0) {
    return <>{fallback}</>;
  }

  const layoutClass =
    layout === "horizontal"
      ? "flex flex-row items-center gap-2"
      : "flex flex-col gap-2";
  const mergedClassName = className
    ? `${layoutClass} ${className}`
    : layoutClass;

  const listContent = (
    <div data-region={name} className={mergedClassName}>
      {filteredItems.map((item) => (
        <ExtensionErrorBoundary key={item.id} namespace={item.namespace}>
          <RegionItemRenderer item={item} context={context} />
        </ExtensionErrorBoundary>
      ))}
    </div>
  );

  // Level 3: region.wrap:<name> Filter (HOC/wrapper)
  const wrapped = hookRegistry.applyFilters<ReactNode>(
    `region.wrap:${name}`,
    listContent,
    context,
  );

  return (
    <ExtensionErrorBoundary
      namespace={`region.wrap:${name}`}
      fallback={fallback}
    >
      {wrapped}
    </ExtensionErrorBoundary>
  );
}
