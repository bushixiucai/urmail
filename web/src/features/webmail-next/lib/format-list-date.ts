// web/src/features/webmail-next/lib/format-list-date.ts

import { usableMessageDate } from "@/features/webmail/message-date";

export interface ListDateLabels {
  /** Localized "Yesterday" label (e.g. 昨天 / Yesterday). */
  yesterday: string;
}

/**
 * Spark-style list timestamp gradient (local calendar days, not rolling
 * 24-hour windows):
 *   today      → HH:mm (24h, zero padded)
 *   yesterday  → localized "Yesterday"
 *   this year  → M月D日 (locale-aware, e.g. "11月8日" / "Nov 8")
 *   other year → YYYY年M月D日 (e.g. "2024年11月8日" / "Nov 8, 2024")
 *   missing    → em dash
 *
 * The locale follows the interface language, not the browser default.
 */
const listDateFormatterCache = new Map<string, Intl.DateTimeFormat>();

function getListDateFormatter(
  locale: string | undefined,
  kind: "time" | "monthDay" | "yearMonthDay" | "full",
  options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
  const key = `${locale ?? ""}::${kind}`;
  let formatter = listDateFormatterCache.get(key);
  if (!formatter) {
    if (listDateFormatterCache.size >= 64) {
      listDateFormatterCache.clear();
    }
    formatter = new Intl.DateTimeFormat(locale, options);
    listDateFormatterCache.set(key, formatter);
  }
  return formatter;
}

export function formatListDate(
  date: string | undefined,
  locale: string | undefined,
  labels: ListDateLabels,
  now: Date = new Date(),
): string {
  const parsed = usableMessageDate(date);
  if (!parsed) return "—";

  const startOfDay = (d: Date) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const dayDiff = Math.round(
    (startOfDay(now) - startOfDay(parsed)) / 86_400_000,
  );

  try {
    if (dayDiff === 0) {
      // 24-hour clock, independent of the locale's default hour cycle.
      return getListDateFormatter(locale, "time", {
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
        hourCycle: "h23",
      }).format(parsed);
    }
    if (dayDiff === 1) {
      return labels.yesterday;
    }
    if (parsed.getFullYear() === now.getFullYear()) {
      return getListDateFormatter(locale, "monthDay", {
        month: "short",
        day: "numeric",
      }).format(parsed);
    }
    return getListDateFormatter(locale, "yearMonthDay", {
      year: "numeric",
      month: "short",
      day: "numeric",
    }).format(parsed);
  } catch {
    // Unknown locale → locale-independent numeric fallback.
    const pad = (n: number) => String(n).padStart(2, "0");
    if (dayDiff === 0) {
      return `${pad(parsed.getHours())}:${pad(parsed.getMinutes())}`;
    }
    if (dayDiff === 1) return labels.yesterday;
    const md = `${parsed.getMonth() + 1}/${parsed.getDate()}`;
    return parsed.getFullYear() === now.getFullYear()
      ? md
      : `${parsed.getFullYear()}/${md}`;
  }
}

/**
 * Full local date-time used for the hover tooltip and the accessible name
 * (e.g. "2024年11月8日 09:30" / "Nov 8, 2024, 09:30"). The visible label
 * stays short so hovering never changes the row width.
 */
export function formatFullDate(
  date: string | undefined,
  locale: string | undefined,
): string {
  const parsed = usableMessageDate(date);
  if (!parsed) return "—";
  try {
    return getListDateFormatter(locale, "full", {
      year: "numeric",
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
      hourCycle: "h23",
    }).format(parsed);
  } catch {
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${parsed.getFullYear()}/${parsed.getMonth() + 1}/${parsed.getDate()} ${pad(
      parsed.getHours(),
    )}:${pad(parsed.getMinutes())}`;
  }
}
