import { describe, expect, it } from "vitest";
import { defaultRRuleState, parseRRule, serializeRRule } from "./rrule";

describe("rrule parser and serializer", () => {
  it("handles empty rules cleanly", () => {
    const parsed = parseRRule("");
    expect(parsed.freq).toBe("");
    expect(parsed.isCustom).toBe(false);
    expect(serializeRRule(parsed)).toBe("");
  });

  it("round-trips weekly BYDAY rules with interval and count", () => {
    const rule = "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE,FR;COUNT=12";
    const parsed = parseRRule(rule);
    expect(parsed.isCustom).toBe(false);
    expect(parsed.freq).toBe("WEEKLY");
    expect(parsed.interval).toBe(2);
    expect(parsed.byDay).toEqual(["MO", "WE", "FR"]);
    expect(parsed.endMode).toBe("count");
    expect(parsed.count).toBe(12);
    expect(serializeRRule(parsed)).toBe(rule);
  });

  it("round-trips UNTIL rules in RFC 5545 UTC format", () => {
    const parsed = parseRRule("FREQ=MONTHLY;UNTIL=20261231T235959Z");
    expect(parsed.isCustom).toBe(false);
    expect(parsed.freq).toBe("MONTHLY");
    expect(parsed.endMode).toBe("until");
    expect(parsed.untilDate).toBe("2026-12-31");
    expect(serializeRRule(parsed)).toBe("FREQ=MONTHLY;UNTIL=20261231T235959Z");
  });

  it("preserves EXDATE across edits unless preserveExdate is false", () => {
    const parsed = parseRRule("FREQ=DAILY;COUNT=5;EXDATE=20260302T090000Z");
    expect(parsed.isCustom).toBe(false);
    expect(parsed.extraParts).toEqual(["EXDATE=20260302T090000Z"]);
    expect(serializeRRule(parsed)).toBe(
      "FREQ=DAILY;COUNT=5;EXDATE=20260302T090000Z",
    );
    expect(serializeRRule(parsed, { preserveExdate: false })).toBe(
      "FREQ=DAILY;COUNT=5",
    );
  });

  it("preserves unsupported extensions gracefully as CUSTOM", () => {
    const complex = "FREQ=MONTHLY;BYMONTHDAY=15;BYSETPOS=-1;WKST=SU";
    const parsed = parseRRule(complex);
    expect(parsed.isCustom).toBe(true);
    expect(parsed.freq).toBe("CUSTOM");
    expect(parsed.originalRule).toBe(complex);
    expect(serializeRRule(parsed)).toBe(complex);
  });

  it("orders weekdays Mon-Sun and clamps bounds on serialize", () => {
    const state = {
      ...defaultRRuleState(),
      freq: "WEEKLY" as const,
      interval: 500,
      byDay: ["FR", "MO", "WE"] as ("FR" | "MO" | "WE")[],
      endMode: "count" as const,
      count: 999,
    };
    expect(serializeRRule(state)).toBe(
      "FREQ=WEEKLY;INTERVAL=366;BYDAY=MO,WE,FR;COUNT=400",
    );
  });
});
