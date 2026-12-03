export const WEEKDAYS = ["MO", "TU", "WE", "TH", "FR", "SA", "SU"] as const;
export type RRuleWeekday = (typeof WEEKDAYS)[number];

export type RRuleFreq =
  "" | "DAILY" | "WEEKLY" | "MONTHLY" | "YEARLY" | "CUSTOM";

export type RRuleEndMode = "never" | "until" | "count";

export interface ParsedRRule {
  freq: RRuleFreq;
  interval: number;
  byDay: RRuleWeekday[];
  endMode: RRuleEndMode;
  count: number;
  untilDate: string;
  extraParts: string[];
  originalRule: string;
  isCustom: boolean;
}

export const WEEKDAY_LABEL_KEY: Record<RRuleWeekday, string> = {
  MO: "webmail_next.calendar_week_mon",
  TU: "webmail_next.calendar_week_tue",
  WE: "webmail_next.calendar_week_wed",
  TH: "webmail_next.calendar_week_thu",
  FR: "webmail_next.calendar_week_fri",
  SA: "webmail_next.calendar_week_sat",
  SU: "webmail_next.calendar_week_sun",
};

const SUPPORTED_FREQS = new Set(["DAILY", "WEEKLY", "MONTHLY", "YEARLY"]);
const WEEKDAY_SET = new Set<string>(WEEKDAYS);

export function defaultRRuleState(): ParsedRRule {
  return {
    freq: "",
    interval: 1,
    byDay: [],
    endMode: "never",
    count: 10,
    untilDate: "",
    extraParts: [],
    originalRule: "",
    isCustom: false,
  };
}

function parseUntilToDateInput(raw: string): string | null {
  const full = /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z?$/.exec(raw);
  const dateOnly = /^(\d{4})(\d{2})(\d{2})$/.exec(raw);
  const match = full ?? dateOnly;
  if (!match) return null;
  const [, y, m, d] = match;
  const year = Number(y);
  const month = Number(m);
  const day = Number(d);
  const check = new Date(Date.UTC(year, month - 1, day));
  if (
    check.getUTCFullYear() !== year ||
    check.getUTCMonth() + 1 !== month ||
    check.getUTCDate() !== day
  ) {
    return null;
  }
  return `${y}-${m}-${d}`;
}

function makeCustom(originalRule: string): ParsedRRule {
  return {
    ...defaultRRuleState(),
    freq: "CUSTOM",
    originalRule,
    isCustom: true,
  };
}

export function parseRRule(rule: string): ParsedRRule {
  const trimmed = rule.trim();
  if (!trimmed) return defaultRRuleState();

  const segments = trimmed
    .split(";")
    .map((s) => s.trim())
    .filter(Boolean);
  if (segments.length === 0) return defaultRRuleState();

  const seen = new Set<string>();
  let freq: RRuleFreq = "";
  let interval = 1;
  let byDay: RRuleWeekday[] = [];
  let endMode: RRuleEndMode = "never";
  let count = 10;
  let untilDate = "";
  const extraParts: string[] = [];

  for (const segment of segments) {
    const eqIndex = segment.indexOf("=");
    if (eqIndex <= 0) return makeCustom(trimmed);
    const key = segment.slice(0, eqIndex).trim().toUpperCase();
    const val = segment
      .slice(eqIndex + 1)
      .trim()
      .toUpperCase();
    if (!val || seen.has(key)) return makeCustom(trimmed);
    seen.add(key);

    switch (key) {
      case "FREQ": {
        if (!SUPPORTED_FREQS.has(val)) return makeCustom(trimmed);
        freq = val as RRuleFreq;
        break;
      }
      case "INTERVAL": {
        if (!/^\d+$/.test(val)) return makeCustom(trimmed);
        const parsed = Number(val);
        if (parsed < 1 || parsed > 366) return makeCustom(trimmed);
        interval = parsed;
        break;
      }
      case "BYDAY": {
        const days = val.split(",").map((d) => d.trim());
        if (days.some((d) => !WEEKDAY_SET.has(d))) return makeCustom(trimmed);
        byDay = WEEKDAYS.filter((wd) => days.includes(wd));
        break;
      }
      case "COUNT": {
        if (seen.has("UNTIL") || !/^\d+$/.test(val)) return makeCustom(trimmed);
        const parsed = Number(val);
        if (parsed < 1 || parsed > 400) return makeCustom(trimmed);
        endMode = "count";
        count = parsed;
        break;
      }
      case "UNTIL": {
        if (seen.has("COUNT")) return makeCustom(trimmed);
        const formatted = parseUntilToDateInput(val);
        if (!formatted) return makeCustom(trimmed);
        endMode = "until";
        untilDate = formatted;
        break;
      }
      case "EXDATE": {
        extraParts.push(`EXDATE=${val}`);
        break;
      }
      default: {
        return makeCustom(trimmed);
      }
    }
  }

  if (!freq) return makeCustom(trimmed);
  if (byDay.length > 0 && freq !== "WEEKLY") return makeCustom(trimmed);

  return {
    freq,
    interval,
    byDay,
    endMode,
    count,
    untilDate,
    extraParts,
    originalRule: trimmed,
    isCustom: false,
  };
}

export function serializeRRule(
  state: ParsedRRule,
  opts?: { preserveExdate?: boolean },
): string {
  if (!state.freq) return "";
  if (state.freq === "CUSTOM") return state.originalRule.trim();

  const parts: string[] = [`FREQ=${state.freq}`];
  const interval = Math.max(
    1,
    Math.min(366, Math.round(Number(state.interval) || 1)),
  );
  if (interval > 1) {
    parts.push(`INTERVAL=${interval}`);
  }

  if (state.freq === "WEEKLY" && state.byDay.length > 0) {
    const ordered = WEEKDAYS.filter((wd) => state.byDay.includes(wd));
    if (ordered.length > 0) {
      parts.push(`BYDAY=${ordered.join(",")}`);
    }
  }

  if (state.endMode === "count") {
    const count = Math.max(
      1,
      Math.min(400, Math.round(Number(state.count) || 10)),
    );
    parts.push(`COUNT=${count}`);
  } else if (
    state.endMode === "until" &&
    /^\d{4}-\d{2}-\d{2}$/.test(state.untilDate)
  ) {
    parts.push(`UNTIL=${state.untilDate.replaceAll("-", "")}T235959Z`);
  }

  if (opts?.preserveExdate !== false && state.extraParts.length > 0) {
    parts.push(...state.extraParts);
  }

  return parts.join(";");
}
