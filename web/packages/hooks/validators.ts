import type { FilterValidator } from "./registry";

/**
 * Small, dependency-free validators for `applyFiltersChecked`. They check the
 * shape the host relies on (container type, and where cheap, the element
 * type); they are not full schema validators.
 */

export const isString: FilterValidator<string> = (v): v is string =>
  typeof v === "string";

export const isBoolean: FilterValidator<boolean> = (v): v is boolean =>
  typeof v === "boolean";

export const isFiniteNumber: FilterValidator<number> = (v): v is number =>
  typeof v === "number" && Number.isFinite(v);

/** Plain object (not `null`, not an array). */
export const isPlainObject: FilterValidator<Record<string, unknown>> = (
  v,
): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

export const isArray: FilterValidator<unknown[]> = (v): v is unknown[] =>
  Array.isArray(v);

/** Array whose every element satisfies `element`. */
export function isArrayOf<T>(
  element: (value: unknown) => boolean,
): FilterValidator<T[]> {
  return (v): v is T[] => Array.isArray(v) && v.every((item) => element(item));
}

/** Accepts `null` / `undefined` in addition to what `inner` accepts. */
export function isNullable<T>(
  inner: (value: unknown) => boolean,
): FilterValidator<T | null> {
  return (v): v is T | null => v === null || v === undefined || inner(v);
}

/** Plain object that has the given own keys with the given validators. */
export function hasShape<T extends object>(shape: {
  [K in keyof T]?: (value: unknown) => boolean;
}): FilterValidator<T> {
  return (v): v is T => {
    if (!isPlainObject(v)) return false;
    return Object.entries(shape).every(([key, check]) =>
      (check as (value: unknown) => boolean)(
        (v as Record<string, unknown>)[key],
      ),
    );
  };
}
