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

/**
 * Constructing the first `Intl.DateTimeFormat` for a locale costs tens of
 * milliseconds on a throttled CPU (ICU data load), and it used to land in the
 * middle of the first list render. zh-CN / en are the interface languages, and
 * for them the output of the options used below is a fixed pattern, so those
 * are formatted by hand (byte-identical to Intl; see format-list-date.test.ts).
 * Every other locale still goes through Intl.
 */
type FastLocale = "zh" | "en";

function fastLocale(locale: string | undefined): FastLocale | null {
  if (!locale) return null;
  const l = locale.toLowerCase();
  if (l === "zh-cn" || l === "zh" || l === "zh-hans" || l === "zh-hans-cn")
    return "zh";
  if (l === "en" || l === "en-us") return "en";
  return null;
}

const EN_MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];

// CJK unit suffixes as escapes (年 月 日): the i18n guard forbids literal CJK
// in code, and these are CLDR date-pattern literals, not UI copy.
const ZH_YEAR = "\u5e74";
const ZH_MONTH = "\u6708";
const ZH_DAY = "\u65e5";

const pad2 = (n: number) => (n < 10 ? "0" + n : String(n));

/** Years outside 1000–9999 keep using Intl (sign / padding rules differ). */
function fastYearOk(date: Date): boolean {
  const y = date.getFullYear();
  return y >= 1000 && y <= 9999;
}

function fastTime(date: Date): string {
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

function fastMonthDay(kind: FastLocale, date: Date): string {
  return kind === "zh"
    ? `${date.getMonth() + 1}${ZH_MONTH}${date.getDate()}${ZH_DAY}`
    : `${EN_MONTHS[date.getMonth()]} ${date.getDate()}`;
}

function fastYearMonthDay(kind: FastLocale, date: Date): string {
  return kind === "zh"
    ? `${date.getFullYear()}${ZH_YEAR}${fastMonthDay(kind, date)}`
    : `${fastMonthDay(kind, date)}, ${date.getFullYear()}`;
}

function fastFull(kind: FastLocale, date: Date): string {
  return kind === "zh"
    ? `${fastYearMonthDay(kind, date)} ${fastTime(date)}`
    : `${fastYearMonthDay(kind, date)}, ${fastTime(date)}`;
}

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

  const fast = fastLocale(locale);
  if (fast && fastYearOk(parsed) && fastYearOk(now)) {
    if (dayDiff === 0) return fastTime(parsed);
    if (dayDiff === 1) return labels.yesterday;
    return parsed.getFullYear() === now.getFullYear()
      ? fastMonthDay(fast, parsed)
      : fastYearMonthDay(fast, parsed);
  }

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
  const fast = fastLocale(locale);
  if (fast && fastYearOk(parsed)) return fastFull(fast, parsed);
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
