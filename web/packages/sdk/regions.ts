import type { ReactNode } from "react";

export interface RegionItem<TContext = Record<string, unknown>> {
  id: string;
  namespace: string;
  priority?: number;
  when?: (context: TContext) => boolean;
  render: (context: TContext) => ReactNode;
  fallbackRegions?: string[];
}

interface StoredRegionItem {
  primaryRegion: string;
  item: RegionItem<Record<string, unknown>>;
  priority: number;
  insertionSeq: number;
}

export interface UnmountedRegionDiagnostic {
  itemId: string;
  namespace: string;
  primaryRegion: string;
  fallbackRegions: string[];
}

function compareRegionItems(a: StoredRegionItem, b: StoredRegionItem): number {
  if (a.priority !== b.priority) {
    return a.priority - b.priority;
  }
  if (a.item.namespace !== b.item.namespace) {
    return a.item.namespace < b.item.namespace ? -1 : 1;
  }
  return a.insertionSeq - b.insertionSeq;
}

export class RegionRegistry {
  private readonly items: StoredRegionItem[] = [];
  private readonly mountedCounts = new Map<string, number>();
  private readonly listeners = new Set<() => void>();
  private seq = 0;
  private version = 0;

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getVersion = (): number => {
    return this.version;
  };

  private notify(): void {
    this.version += 1;
    for (const listener of this.listeners) {
      try {
        listener();
      } catch (err) {
        console.warn("[sdk/regions] subscriber notification failed:", err);
      }
    }
  }

  mountRegion(regionName: string): () => void {
    const prev = this.mountedCounts.get(regionName) ?? 0;
    this.mountedCounts.set(regionName, prev + 1);
    if (prev === 0) {
      this.notify();
    }
    return () => {
      const current = this.mountedCounts.get(regionName) ?? 0;
      if (current <= 1) {
        this.mountedCounts.delete(regionName);
        this.notify();
      } else {
        this.mountedCounts.set(regionName, current - 1);
      }
    };
  }

  isRegionMounted(regionName: string): boolean {
    return (this.mountedCounts.get(regionName) ?? 0) > 0;
  }

  getMountedRegions(): string[] {
    return Array.from(this.mountedCounts.keys());
  }

  registerRegionItem<
    TContext extends Record<string, unknown> = Record<string, unknown>,
  >(regionName: string, item: RegionItem<TContext>): () => void {
    if (!regionName || !regionName.trim()) {
      throw new Error("regionName must be a non-empty string");
    }
    if (!item.id || !item.namespace) {
      throw new Error("RegionItem requires non-empty id and namespace");
    }

    const stored: StoredRegionItem = {
      primaryRegion: regionName,
      item: item as unknown as RegionItem<Record<string, unknown>>,
      priority: item.priority ?? 10,
      insertionSeq: ++this.seq,
    };

    for (let i = this.items.length - 1; i >= 0; i -= 1) {
      const existing = this.items[i];
      if (
        existing &&
        existing.primaryRegion === regionName &&
        existing.item.namespace === item.namespace &&
        existing.item.id === item.id
      ) {
        this.items.splice(i, 1);
      }
    }

    this.items.push(stored);
    this.items.sort(compareRegionItems);
    this.notify();

    // Emit host diagnostics if neither primary nor fallback region is mounted
    // after the current synchronous render/mount cycle settles.
    queueMicrotask(() => {
      if (!this.items.includes(stored)) return;
      const target = this.resolveTargetRegion(stored);
      if (target === null) {
        const fallbacks = stored.item.fallbackRegions ?? [];
        console.warn(
          `[sdk/regions] Region item "${stored.item.id}" from "${stored.item.namespace}" has no mounted target region (primary: "${stored.primaryRegion}", fallbacks: [${fallbacks.join(", ")}])`,
        );
      }
    });

    return () => {
      const idx = this.items.indexOf(stored);
      if (idx !== -1) {
        this.items.splice(idx, 1);
        this.notify();
      }
    };
  }

  private resolveTargetRegion(stored: StoredRegionItem): string | null {
    if (this.isRegionMounted(stored.primaryRegion)) {
      return stored.primaryRegion;
    }
    const fallbacks = stored.item.fallbackRegions ?? [];
    for (const fb of fallbacks) {
      if (this.isRegionMounted(fb)) {
        return fb;
      }
    }
    return null;
  }

  getItemsForRegion<
    TContext extends Record<string, unknown> = Record<string, unknown>,
  >(regionName: string, context?: TContext): RegionItem<TContext>[] {
    const matched: RegionItem<TContext>[] = [];
    for (const stored of this.items) {
      const target = this.resolveTargetRegion(stored);
      const isDirect =
        target === regionName ||
        (target === null && stored.primaryRegion === regionName);
      if (!isDirect) {
        continue;
      }
      if (stored.item.when) {
        try {
          if (!stored.item.when((context ?? {}) as Record<string, unknown>)) {
            continue;
          }
        } catch (err) {
          console.warn(
            `[sdk/regions] "when" predicate failed for "${stored.item.id}" in "${stored.item.namespace}":`,
            err,
          );
          continue;
        }
      }
      matched.push(stored.item as unknown as RegionItem<TContext>);
    }
    return matched;
  }

  diagnoseUnmountedRegions(): UnmountedRegionDiagnostic[] {
    const diagnostics: UnmountedRegionDiagnostic[] = [];
    for (const stored of this.items) {
      if (this.resolveTargetRegion(stored) === null) {
        diagnostics.push({
          itemId: stored.item.id,
          namespace: stored.item.namespace,
          primaryRegion: stored.primaryRegion,
          fallbackRegions: stored.item.fallbackRegions ?? [],
        });
      }
    }
    return diagnostics;
  }

  removeItemsByNamespace(namespace: string): number {
    let removed = 0;
    for (let i = this.items.length - 1; i >= 0; i -= 1) {
      if (this.items[i]?.item.namespace === namespace) {
        this.items.splice(i, 1);
        removed += 1;
      }
    }
    if (removed > 0) {
      this.notify();
    }
    return removed;
  }
}

export const defaultRegionRegistry = new RegionRegistry();

export function registerRegionItem<
  TContext extends Record<string, unknown> = Record<string, unknown>,
>(regionName: string, item: RegionItem<TContext>): () => void {
  return defaultRegionRegistry.registerRegionItem(regionName, item);
}
