import { useCallback, useRef, useSyncExternalStore } from "react";
import { defaultRegionRegistry } from "@urmail/sdk";

/**
 * Subscribes the calling component to region registry changes so that values
 * derived from `defaultRegionRegistry` during render stay fresh when
 * extensions register or unregister items.
 */
export function useRegionRegistryVersion(): number {
  return useSyncExternalStore(
    defaultRegionRegistry.subscribe,
    defaultRegionRegistry.getVersion,
    defaultRegionRegistry.getVersion,
  );
}

/**
 * Number of items currently registered for a region (reactive).
 *
 * The snapshot is the count itself, so the caller only re-renders when the
 * count changes, not on every registry notification (regions notify whenever
 * any region mounts or unmounts, which would otherwise re-render the caller
 * during its own commit).
 */
export function useRegionItemCount(
  regionName: string,
  context: Record<string, unknown> = {},
): number {
  const contextRef = useRef(context);
  contextRef.current = context;
  const getSnapshot = useCallback(
    () =>
      defaultRegionRegistry.getItemsForRegion(regionName, contextRef.current)
        .length,
    [regionName],
  );
  return useSyncExternalStore(
    defaultRegionRegistry.subscribe,
    getSnapshot,
    getSnapshot,
  );
}
