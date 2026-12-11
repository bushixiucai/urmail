import { describe, expect, it } from "vitest";
import { formatFullDate, formatListDate } from "./format-list-date";

const labels = { yesterday: "昨天" };
// 2026-11-08 is a Sunday; use a fixed "now" so the cases are stable.
const NOW = new Date(2026, 10, 8, 15, 30, 0);

function at(hours: number, minutes: number, day = 8, month = 10) {
  return new Date(2026, month, day, hours, minutes, 0).toISOString();
}

describe("formatListDate", () => {
  it("shows HH:mm (24h) for today", () => {
    expect(formatListDate(at(9, 5), "zh-CN", labels, NOW)).toBe("09:05");
    expect(formatListDate(at(23, 59), "zh-CN", labels, NOW)).toBe("23:59");
    expect(formatListDate(at(0, 0), "zh-CN", labels, NOW)).toBe("00:00");
  });

  it("shows the localized yesterday label", () => {
    expect(formatListDate(at(10, 0, 7), "zh-CN", labels, NOW)).toBe("昨天");
    expect(
      formatListDate(at(10, 0, 7), "en", { yesterday: "Yesterday" }, NOW),
    ).toBe("Yesterday");
  });

  it("shows month/day for earlier dates in the same year", () => {
    const out = formatListDate(at(10, 0, 3), "zh-CN", labels, NOW);
    expect(out).toContain("11");
    expect(out).toContain("3");
    expect(out).not.toContain("2026");
  });

  it("includes the year for dates in earlier years", () => {
    const out = formatListDate(
      new Date(2025, 10, 3, 10, 0).toISOString(),
      "zh-CN",
      labels,
      NOW,
    );
    expect(out).toContain("2025");
    expect(out).toContain("11");
    expect(out).toContain("3");
  });

  it("falls back to an em dash for missing or invalid dates", () => {
    expect(formatListDate(undefined, "zh-CN", labels, NOW)).toBe("—");
    expect(formatListDate("", "zh-CN", labels, NOW)).toBe("—");
    expect(formatListDate("0001-01-01T00:00:00Z", "zh-CN", labels, NOW)).toBe(
      "—",
    );
    expect(formatListDate("not-a-date", "zh-CN", labels, NOW)).toBe("—");
  });
});

// The zh-CN / en fast path is hand-written to avoid constructing Intl on the
// first list render. It must stay byte-identical to the Intl output it
// replaces, so compare against a reference built from the original options.
describe("formatListDate / formatFullDate fast path equals Intl", () => {
  const timeOpts: Intl.DateTimeFormatOptions = {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
    hourCycle: "h23",
  };
  const startOfDay = (d: Date) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

  function referenceList(parsed: Date, locale: string, now: Date) {
    const dayDiff = Math.round(
      (startOfDay(now) - startOfDay(parsed)) / 86_400_000,
    );
    if (dayDiff === 0)
      return new Intl.DateTimeFormat(locale, timeOpts).format(parsed);
    if (dayDiff === 1) return "YESTERDAY";
    if (parsed.getFullYear() === now.getFullYear())
      return new Intl.DateTimeFormat(locale, {
        month: "short",
        day: "numeric",
      }).format(parsed);
    return new Intl.DateTimeFormat(locale, {
      year: "numeric",
      month: "short",
      day: "numeric",
    }).format(parsed);
  }
  const referenceFull = (parsed: Date, locale: string) =>
    new Intl.DateTimeFormat(locale, {
      year: "numeric",
      month: "short",
      day: "numeric",
      ...timeOpts,
    }).format(parsed);

  const locales = ["zh-CN", "zh", "en", "en-US"];

  it("matches Intl across years, months, days and clock times", () => {
    const nows = [
      new Date(2026, 10, 8, 15, 30),
      new Date(2026, 0, 1, 0, 0), // new year, "yesterday" crosses the year
      new Date(2026, 11, 31, 23, 59),
      new Date(2024, 1, 29, 12, 0), // leap day
    ];
    let compared = 0;
    for (const locale of locales) {
      for (const now of nows) {
        for (let year = 2018; year <= 2028; year++) {
          for (let month = 0; month < 12; month++) {
            for (const day of [1, 2, 8, 9, 10, 15, 28, 31]) {
              const hour = (year * 7 + month * 5 + day) % 24;
              const minute = (month * 11 + day * 3) % 60;
              const parsed = new Date(year, month, day, hour, minute);
              if (parsed.getMonth() !== month) continue; // 31st overflow
              expect(
                formatListDate(
                  parsed.toISOString(),
                  locale,
                  { yesterday: "YESTERDAY" },
                  now,
                ),
              ).toBe(referenceList(parsed, locale, now));
              expect(formatFullDate(parsed.toISOString(), locale)).toBe(
                referenceFull(parsed, locale),
              );
              compared++;
            }
          }
        }
      }
    }
    expect(compared).toBeGreaterThan(5000);
  });

  it("covers today, yesterday, same-day edges and the year boundary", () => {
    const now = new Date(2026, 0, 1, 8, 0);
    const cases = [
      new Date(2026, 0, 1, 0, 0), // today 00:00
      new Date(2026, 0, 1, 23, 59), // today (later than now)
      new Date(2025, 11, 31, 23, 59), // yesterday, previous year
      new Date(2025, 11, 30, 23, 59), // two days ago, previous year
      new Date(2026, 5, 9, 9, 5), // later this year (future)
    ];
    for (const locale of locales) {
      for (const parsed of cases) {
        expect(
          formatListDate(
            parsed.toISOString(),
            locale,
            { yesterday: "YESTERDAY" },
            now,
          ),
        ).toBe(referenceList(parsed, locale, now));
      }
    }
  });

  it("keeps using Intl for other locales", () => {
    const parsed = new Date(2025, 10, 3, 9, 5);
    const now = new Date(2026, 10, 8, 15, 30);
    for (const locale of ["de-DE", "ja-JP", "zh-TW", "fr"]) {
      expect(
        formatListDate(
          parsed.toISOString(),
          locale,
          { yesterday: "YESTERDAY" },
          now,
        ),
      ).toBe(referenceList(parsed, locale, now));
      expect(formatFullDate(parsed.toISOString(), locale)).toBe(
        referenceFull(parsed, locale),
      );
    }
  });
});
