export type FilterCallback<T = unknown> = (value: T, ...args: unknown[]) => T;
export type AsyncFilterCallback<T = unknown> = (
  value: T,
  ...args: unknown[]
) => T | Promise<T>;
export type ActionCallback = (...args: unknown[]) => void;
export type AsyncActionCallback = (...args: unknown[]) => void | Promise<void>;

interface HookEntry<TCallback> {
  hookName: string;
  namespace: string;
  callback: TCallback;
  priority: number;
  insertionSeq: number;
  isAsync: boolean;
}

function compareEntries<T>(a: HookEntry<T>, b: HookEntry<T>): number {
  if (a.priority !== b.priority) {
    return a.priority - b.priority;
  }
  if (a.namespace !== b.namespace) {
    return a.namespace < b.namespace ? -1 : 1;
  }
  return a.insertionSeq - b.insertionSeq;
}

function assertNonEmpty(value: string, label: string): void {
  if (!value || value.trim().length === 0) {
    throw new Error(`${label} must be a non-empty string`);
  }
}

/** Type guard / predicate deciding whether a filtered value is acceptable. */
export type FilterValidator<T> = (value: unknown) => value is T;

/**
 * Returns `result` when `validate(result)` holds; otherwise warns and falls
 * back to `initialValue`. A throwing validator counts as a failed validation.
 */
function acceptFilterResult<T>(
  hookName: string,
  initialValue: T,
  result: T,
  validate: FilterValidator<T>,
): T {
  let ok = false;
  try {
    ok = validate(result);
  } catch {
    ok = false;
  }
  if (ok) return result;
  console.warn(
    `[hooks] filter "${hookName}" returned an invalid value; falling back to the initial value`,
  );
  return initialValue;
}

const DEFAULT_ASYNC_HOOK_TIMEOUT_MS = 3000;

/** Maximum nesting of synchronous applyFilters/doAction calls. */
const MAX_HOOK_CALL_DEPTH = 24;
/**
 * Maximum number of subscriber flushes within one macrotask. Beyond this the
 * delivery is deferred to a timer so a registration storm cannot starve the
 * event loop with an endless microtask chain.
 */
const MAX_NOTIFY_FLUSHES_PER_TASK = 100;
const STORM_DEFER_MS = 16;

function isThenable(value: unknown): value is PromiseLike<unknown> {
  return (
    value !== null &&
    (typeof value === "object" || typeof value === "function") &&
    typeof (value as { then?: unknown }).then === "function"
  );
}

function withAsyncHookTimeout<T>(
  promise: Promise<T>,
  timeoutMs: number,
  label: string,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`Hook timeout (${timeoutMs}ms): ${label}`));
    }, timeoutMs);
    promise.then(
      (val) => {
        clearTimeout(timer);
        resolve(val);
      },
      (err) => {
        clearTimeout(timer);
        reject(err);
      },
    );
  });
}

export class HookRegistry {
  private readonly filters = new Map<
    string,
    HookEntry<AsyncFilterCallback<never>>[]
  >();
  private readonly actions = new Map<
    string,
    HookEntry<AsyncActionCallback>[]
  >();
  private readonly listeners = new Set<() => void>();
  private seq = 0;
  private version = 0;
  private callDepth = 0;
  private flushQueued = false;
  private flushDeferred = false;
  private flushStreak = 0;
  private streakResetQueued = false;

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getVersion = (): number => {
    return this.version;
  };

  /**
   * Bumps the snapshot version synchronously (so `getVersion` is always
   * current) and coalesces subscriber notifications of the same tick into a
   * single microtask. A storm guard defers delivery when flushes keep
   * re-triggering within the same macrotask.
   */
  private notify(): void {
    this.version += 1;
    if (this.flushQueued) return;
    this.flushQueued = true;
    queueMicrotask(this.flush);
  }

  private flush = (): void => {
    this.flushQueued = false;
    this.flushStreak += 1;
    if (!this.streakResetQueued) {
      this.streakResetQueued = true;
      setTimeout(() => {
        this.streakResetQueued = false;
        this.flushStreak = 0;
      }, 0);
    }
    if (this.flushStreak > MAX_NOTIFY_FLUSHES_PER_TASK) {
      if (!this.flushDeferred) {
        this.flushDeferred = true;
        console.warn(
          "[hooks] registration storm detected; deferring subscriber notifications",
        );
        setTimeout(() => {
          this.flushDeferred = false;
          this.deliver();
        }, STORM_DEFER_MS);
      }
      return;
    }
    this.deliver();
  };

  private deliver(): void {
    for (const listener of Array.from(this.listeners)) {
      try {
        listener();
      } catch (err) {
        console.warn("[hooks] subscriber notification failed:", err);
      }
    }
  }

  private enterCall(hookName: string): boolean {
    if (this.callDepth >= MAX_HOOK_CALL_DEPTH) {
      console.warn(
        `[hooks] recursion depth limit (${MAX_HOOK_CALL_DEPTH}) reached at "${hookName}"; skipping`,
      );
      return false;
    }
    this.callDepth += 1;
    return true;
  }

  private leaveCall(): void {
    this.callDepth -= 1;
  }

  addFilter<T = unknown>(
    hookName: string,
    namespace: string,
    callback: FilterCallback<T>,
    priority = 10,
  ): () => void {
    return this.registerFilter(hookName, namespace, callback, priority, false);
  }

  addFilterAsync<T = unknown>(
    hookName: string,
    namespace: string,
    callback: AsyncFilterCallback<T>,
    priority = 10,
  ): () => void {
    return this.registerFilter(hookName, namespace, callback, priority, true);
  }

  private registerFilter<T>(
    hookName: string,
    namespace: string,
    callback: AsyncFilterCallback<T>,
    priority: number,
    isAsync: boolean,
  ): () => void {
    assertNonEmpty(hookName, "hookName");
    assertNonEmpty(namespace, "namespace");

    const entry: HookEntry<AsyncFilterCallback<T>> = {
      hookName,
      namespace,
      callback,
      priority,
      insertionSeq: ++this.seq,
      isAsync,
    };

    const list = (this.filters.get(hookName) ?? []) as unknown as HookEntry<
      AsyncFilterCallback<T>
    >[];
    list.push(entry);
    list.sort(compareEntries);
    this.filters.set(
      hookName,
      list as unknown as HookEntry<AsyncFilterCallback<never>>[],
    );
    this.notify();

    return () => {
      this.removeFilterEntry(
        hookName,
        entry as unknown as HookEntry<AsyncFilterCallback<never>>,
      );
    };
  }

  private removeFilterEntry(
    hookName: string,
    entry: HookEntry<AsyncFilterCallback<never>>,
  ): void {
    const list = this.filters.get(hookName);
    if (!list) return;
    const idx = list.indexOf(entry);
    if (idx === -1) return;
    list.splice(idx, 1);
    if (list.length === 0) {
      this.filters.delete(hookName);
    }
    this.notify();
  }

  removeFilter(hookName: string, namespace: string): number {
    const list = this.filters.get(hookName);
    if (!list) return 0;
    const next = list.filter((entry) => entry.namespace !== namespace);
    const removed = list.length - next.length;
    if (removed === 0) return 0;
    if (next.length === 0) {
      this.filters.delete(hookName);
    } else {
      this.filters.set(hookName, next);
    }
    this.notify();
    return removed;
  }

  applyFilters<T>(hookName: string, initialValue: T, ...args: unknown[]): T {
    const list = this.filters.get(hookName);
    if (!list || list.length === 0) {
      return initialValue;
    }

    if (!this.enterCall(hookName)) {
      return initialValue;
    }
    let current = initialValue;
    try {
      // Snapshot to remain deterministic if a callback mutates registrations.
      for (const entry of [...list]) {
        if (entry.isAsync) {
          console.warn(
            `[hooks] skipping async filter "${hookName}" from namespace "${entry.namespace}" during synchronous applyFilters`,
          );
          continue;
        }
        try {
          const next = (entry.callback as FilterCallback<T>)(current, ...args);
          if (isThenable(next)) {
            Promise.resolve(next).catch((err) => {
              console.warn(
                `[hooks] async return from sync filter "${hookName}" in namespace "${entry.namespace}" rejected:`,
                err,
              );
            });
            console.warn(
              `[hooks] sync filter "${hookName}" in namespace "${entry.namespace}" returned a Promise; ignoring`,
            );
            continue;
          }
          current = next;
        } catch (err) {
          console.warn(
            `[hooks] filter "${hookName}" failed in namespace "${entry.namespace}":`,
            err,
          );
        }
      }
    } finally {
      this.leaveCall();
    }
    return current;
  }

  /**
   * Like `applyFilters`, but the filtered result must satisfy `validate`.
   * Extensions can return anything from a filter; callers that feed the value
   * into rendering or data paths use this variant so a wrong-typed result
   * (e.g. `null` instead of an array) falls back to `initialValue` with a
   * `console.warn` instead of crashing the host.
   */
  applyFiltersChecked<T>(
    hookName: string,
    initialValue: T,
    validate: FilterValidator<T>,
    ...args: unknown[]
  ): T {
    return acceptFilterResult(
      hookName,
      initialValue,
      this.applyFilters<T>(hookName, initialValue, ...args),
      validate,
    );
  }

  /** Async counterpart of {@link HookRegistry.applyFiltersChecked}. */
  async applyFiltersAsyncChecked<T>(
    hookName: string,
    initialValue: T,
    validate: FilterValidator<T>,
    ...args: unknown[]
  ): Promise<T> {
    return acceptFilterResult(
      hookName,
      initialValue,
      await this.applyFiltersAsync<T>(hookName, initialValue, ...args),
      validate,
    );
  }

  async applyFiltersAsync<T>(
    hookName: string,
    initialValue: T,
    ...args: unknown[]
  ): Promise<T> {
    const list = this.filters.get(hookName);
    if (!list || list.length === 0) {
      return initialValue;
    }

    let current = initialValue;
    for (const entry of [...list]) {
      try {
        current = await withAsyncHookTimeout(
          Promise.resolve(
            (entry.callback as unknown as AsyncFilterCallback<T>)(
              current,
              ...args,
            ),
          ),
          DEFAULT_ASYNC_HOOK_TIMEOUT_MS,
          `${hookName}:${entry.namespace}`,
        );
      } catch (err) {
        console.warn(
          `[hooks] async filter "${hookName}" failed in namespace "${entry.namespace}":`,
          err,
        );
      }
    }
    return current;
  }

  addAction(
    hookName: string,
    namespace: string,
    callback: ActionCallback,
    priority = 10,
  ): () => void {
    return this.registerAction(hookName, namespace, callback, priority, false);
  }

  addActionAsync(
    hookName: string,
    namespace: string,
    callback: AsyncActionCallback,
    priority = 10,
  ): () => void {
    return this.registerAction(hookName, namespace, callback, priority, true);
  }

  private registerAction(
    hookName: string,
    namespace: string,
    callback: AsyncActionCallback,
    priority: number,
    isAsync: boolean,
  ): () => void {
    assertNonEmpty(hookName, "hookName");
    assertNonEmpty(namespace, "namespace");

    const entry: HookEntry<AsyncActionCallback> = {
      hookName,
      namespace,
      callback,
      priority,
      insertionSeq: ++this.seq,
      isAsync,
    };

    const list = this.actions.get(hookName) ?? [];
    list.push(entry);
    list.sort(compareEntries);
    this.actions.set(hookName, list);

    return () => {
      this.removeActionEntry(hookName, entry);
    };
  }

  private removeActionEntry(
    hookName: string,
    entry: HookEntry<AsyncActionCallback>,
  ): void {
    const list = this.actions.get(hookName);
    if (!list) return;
    const idx = list.indexOf(entry);
    if (idx === -1) return;
    list.splice(idx, 1);
    if (list.length === 0) {
      this.actions.delete(hookName);
    }
  }

  removeAction(hookName: string, namespace: string): number {
    const list = this.actions.get(hookName);
    if (!list) return 0;
    const next = list.filter((entry) => entry.namespace !== namespace);
    const removed = list.length - next.length;
    if (removed === 0) return 0;
    if (next.length === 0) {
      this.actions.delete(hookName);
    } else {
      this.actions.set(hookName, next);
    }
    return removed;
  }

  doAction(hookName: string, ...args: unknown[]): void {
    const list = this.actions.get(hookName);
    if (!list || list.length === 0) {
      return;
    }

    if (!this.enterCall(hookName)) {
      return;
    }
    try {
      for (const entry of [...list]) {
        if (entry.isAsync) {
          console.warn(
            `[hooks] skipping async action "${hookName}" from namespace "${entry.namespace}" during synchronous doAction`,
          );
          continue;
        }
        try {
          const res = (entry.callback as ActionCallback)(...args);
          if (isThenable(res)) {
            Promise.resolve(res).catch((err) => {
              console.warn(
                `[hooks] async return from sync action "${hookName}" in namespace "${entry.namespace}" rejected:`,
                err,
              );
            });
            console.warn(
              `[hooks] sync action "${hookName}" in namespace "${entry.namespace}" returned a Promise`,
            );
          }
        } catch (err) {
          console.warn(
            `[hooks] action "${hookName}" failed in namespace "${entry.namespace}":`,
            err,
          );
        }
      }
    } finally {
      this.leaveCall();
    }
  }

  async doActionAsync(hookName: string, ...args: unknown[]): Promise<void> {
    const list = this.actions.get(hookName);
    if (!list || list.length === 0) {
      return;
    }

    for (const entry of [...list]) {
      try {
        await withAsyncHookTimeout(
          Promise.resolve(entry.callback(...args)),
          DEFAULT_ASYNC_HOOK_TIMEOUT_MS,
          `${hookName}:${entry.namespace}`,
        );
      } catch (err) {
        console.warn(
          `[hooks] async action "${hookName}" failed in namespace "${entry.namespace}":`,
          err,
        );
      }
    }
  }

  removeAllByNamespace(namespace: string): number {
    let removedFilters = 0;
    let removedActions = 0;

    for (const [hookName, list] of this.filters.entries()) {
      const next = list.filter((entry) => entry.namespace !== namespace);
      const diff = list.length - next.length;
      if (diff > 0) {
        removedFilters += diff;
        if (next.length === 0) {
          this.filters.delete(hookName);
        } else {
          this.filters.set(hookName, next);
        }
      }
    }

    for (const [hookName, list] of this.actions.entries()) {
      const next = list.filter((entry) => entry.namespace !== namespace);
      const diff = list.length - next.length;
      if (diff > 0) {
        removedActions += diff;
        if (next.length === 0) {
          this.actions.delete(hookName);
        } else {
          this.actions.set(hookName, next);
        }
      }
    }

    if (removedFilters > 0) {
      this.notify();
    }
    return removedFilters + removedActions;
  }

  hasFilter(hookName: string): boolean {
    const list = this.filters.get(hookName);
    return Boolean(list && list.length > 0);
  }

  hasAction(hookName: string): boolean {
    const list = this.actions.get(hookName);
    return Boolean(list && list.length > 0);
  }
}

export const defaultHookRegistry = new HookRegistry();
