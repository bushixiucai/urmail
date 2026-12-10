import type { FilterValidator } from "@urmail/hooks";
import type { ReactNode } from "react";

/**
 * Validators for values that the host takes back from extension filters
 * (`hooks.applyFiltersChecked`). A filter may return anything, so every
 * consumer that indexes, maps or renders the result checks the shape it
 * actually relies on; on mismatch the hook registry warns and falls back to
 * the initial value.
 */

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function nonEmptyString(v: unknown): v is string {
  return typeof v === "string" && v.length > 0;
}

export const isFilteredString: FilterValidator<string> = (v): v is string =>
  typeof v === "string";

/** A list of React nodes to render (`nodes={...}` slots). */
export const isNodeList: FilterValidator<ReactNode[]> = (
  v,
): v is ReactNode[] => Array.isArray(v);

/** `{ id, name }` source rows (address books, calendars). */
export function isSourceList<T extends { id: string; name: string }>(): FilterValidator<
  T[]
> {
  return (v): v is T[] =>
    Array.isArray(v) &&
    v.every((it) => isObject(it) && nonEmptyString(it.id) && typeof it.name === "string");
}

/** Mailbox folder tree rows (`name` / `name_enc` are used for lookups). */
export function isFolderTree<
  T extends { name: string; name_enc: string },
>(): FilterValidator<T[]> {
  return (v): v is T[] =>
    Array.isArray(v) &&
    v.every(
      (it) =>
        isObject(it) && typeof it.name === "string" && typeof it.name_enc === "string",
    );
}

/** The message list query object handed to the list API. */
export function isQueryObject<T extends object>(): FilterValidator<T> {
  return (v): v is T => isObject(v);
}

/** A draft that is about to be sent: object with a recipients array. */
export function isDraftObject<T extends { to: unknown[] }>(): FilterValidator<T> {
  return (v): v is T => isObject(v) && Array.isArray(v.to);
}

/** `null` (no plugin answer) or a list response carrying a `messages` array. */
export function isListResponseOrNull<T extends { messages: unknown[] }>(): FilterValidator<
  T | null
> {
  return (v): v is T | null =>
    v === null || (isObject(v) && Array.isArray(v.messages));
}

/** `null` (no plugin answer) or a message detail with a numeric uid. */
export function isMessageDetailOrNull<T extends { uid: number }>(): FilterValidator<
  T | null
> {
  return (v): v is T | null =>
    v === null ||
    (isObject(v) &&
      typeof v.uid === "number" &&
      (v.attachments === undefined || Array.isArray(v.attachments)));
}

/** Customizer sections contributed by extensions. */
export function isCustomizerSectionList<
  T extends { id: string; title: string },
>(): FilterValidator<T[]> {
  return (v): v is T[] =>
    Array.isArray(v) &&
    v.every(
      (it) =>
        isObject(it) &&
        nonEmptyString(it.id) &&
        typeof it.title === "string" &&
        (it.render === undefined || typeof it.render === "function"),
    );
}
