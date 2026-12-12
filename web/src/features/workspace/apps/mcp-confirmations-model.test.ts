import { describe, expect, it } from "vitest";
import {
  ARGS_MAX_CHARS,
  ARGS_PREVIEW_CHARS,
  NAME_MAX_CHARS,
  countDecidable,
  displayName,
  formatArgs,
  formatCountdown,
  isDecidable,
  remainingMs,
  sanitizeDisplayText,
  sourceKey,
} from "./mcp-confirmations-model";
import type { McpConfirmation } from "./use-mcp-confirmations";

const NOW = Date.parse("2026-12-11T12:00:00Z");

function conf(over: Partial<McpConfirmation> = {}): McpConfirmation {
  return {
    confirm_id: "mc_x",
    plugin_id: "crm",
    tool_id: "purge",
    risk: "destructive",
    status: "pending",
    expires_at: new Date(NOW + 60_000).toISOString(),
    created_at: new Date(NOW).toISOString(),
    ...over,
  };
}

describe("sanitizeDisplayText", () => {
  it("drops control, zero-width and bidirectional characters but keeps newlines", () => {
    expect(
      sanitizeDisplayText("a\u0000b\u202ec\u200bd\u2066e\ufeff\u0007f"),
    ).toBe("abcdef");
    expect(sanitizeDisplayText("line1\nline2\tx")).toBe("line1\nline2\tx");
    expect(sanitizeDisplayText("tag\u{e0041}s")).toBe("tags");
  });

  it("leaves markup untouched (escaping is React's job)", () => {
    expect(sanitizeDisplayText("<script>x</script>")).toBe(
      "<script>x</script>",
    );
  });
});

describe("displayName", () => {
  it("collapses whitespace and truncates long identifiers", () => {
    expect(displayName("  a \n b  ")).toBe("a b");
    expect(displayName(undefined)).toBe("");
    const out = displayName("z".repeat(500));
    expect(Array.from(out)).toHaveLength(NAME_MAX_CHARS + 1);
    expect(out.endsWith("…")).toBe(true);
  });
});

describe("formatArgs", () => {
  it("pretty prints, reports empty arguments and falls back to the summary", () => {
    expect(formatArgs({ args: { b: 1 } }, 100).text).toBe('{\n  "b": 1\n}');
    expect(formatArgs({ args: {} }, 100).empty).toBe(true);
    expect(formatArgs({ summary: "crm.purge {}" }, 100).text).toBe(
      "crm.purge {}",
    );
  });

  it("truncates to the preview limit and never exceeds the hard cap", () => {
    const args = { v: "y".repeat(50_000) };
    const preview = formatArgs({ args }, ARGS_PREVIEW_CHARS);
    expect(Array.from(preview.text)).toHaveLength(ARGS_PREVIEW_CHARS);
    expect(preview.truncated).toBe(true);
    expect(preview.total).toBeGreaterThan(50_000);
    const full = formatArgs({ args }, 1_000_000);
    expect(Array.from(full.text)).toHaveLength(ARGS_MAX_CHARS);
    expect(full.truncated).toBe(true);
  });

  it("does not split surrogate pairs when truncating", () => {
    const out = formatArgs({ args: { e: "😀".repeat(1000) } }, 50);
    expect(out.text).not.toMatch(/[\ud800-\udbff](?![\udc00-\udfff])/);
  });
});

describe("expiry helpers", () => {
  it("computes the remaining time and formats mm:ss", () => {
    expect(remainingMs(conf(), NOW)).toBe(60_000);
    expect(remainingMs(conf(), NOW + 90_000)).toBe(0);
    expect(remainingMs(conf({ expires_at: "garbage" }), NOW)).toBe(0);
    expect(formatCountdown(600_000)).toBe("10:00");
    expect(formatCountdown(61_001)).toBe("01:02");
    expect(formatCountdown(0)).toBe("00:00");
  });

  it("only pending, unexpired requests are decidable", () => {
    expect(isDecidable(conf(), NOW)).toBe(true);
    expect(isDecidable(conf(), NOW + 61_000)).toBe(false);
    expect(isDecidable(conf({ status: "approved" }), NOW)).toBe(false);
    expect(
      countDecidable(
        [conf(), conf({ status: "approved" }), conf({ expires_at: "x" })],
        NOW,
      ),
    ).toBe(1);
    expect(countDecidable(undefined, NOW)).toBe(0);
  });
});

describe("sourceKey", () => {
  it("maps credential types and falls back to unknown", () => {
    expect(sourceKey("oauth").key).toBe(
      "workspace.mcp_confirmations.source_oauth",
    );
    expect(sourceKey("pat").key).toBe("workspace.mcp_confirmations.source_pat");
    expect(sourceKey("").key).toBe(
      "workspace.mcp_confirmations.source_unknown",
    );
    expect(sourceKey("<script>").key).toBe(
      "workspace.mcp_confirmations.source_unknown",
    );
  });
});
