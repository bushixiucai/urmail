import type { McpConfirmation } from "./use-mcp-confirmations";

/** Preview length of the argument block before the member expands it. */
export const ARGS_PREVIEW_CHARS = 600;
/** Hard cap on what is ever rendered, even when expanded. */
export const ARGS_MAX_CHARS = 8000;
/** Names (app id / tool id) are short identifiers; anything longer is cut. */
export const NAME_MAX_CHARS = 80;

/**
 * Remove characters that can be used to disguise what the member is approving:
 * C0/C1 control characters (except newline and tab), zero-width and
 * bidirectional-override characters, and the tag block. React already escapes
 * HTML, so this is about spoofing, not markup injection.
 */
export function sanitizeDisplayText(value: string): string {
  let out = "";
  for (const ch of value) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp === 0x0a || cp === 0x09) {
      out += ch;
      continue;
    }
    if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) continue;
    if (
      (cp >= 0x200b && cp <= 0x200f) ||
      (cp >= 0x202a && cp <= 0x202e) ||
      (cp >= 0x2060 && cp <= 0x2064) ||
      (cp >= 0x2066 && cp <= 0x2069) ||
      cp === 0xfeff ||
      cp === 0x00ad ||
      cp === 0x061c ||
      cp === 0x180e ||
      (cp >= 0xe0000 && cp <= 0xe007f)
    ) {
      continue;
    }
    out += ch;
  }
  return out;
}

/** Sanitized, single-line, length-limited identifier for display. */
export function displayName(value: string | undefined | null): string {
  const clean = sanitizeDisplayText(value ?? "")
    .replace(/\s+/g, " ")
    .trim();
  const chars = Array.from(clean);
  return chars.length > NAME_MAX_CHARS
    ? chars.slice(0, NAME_MAX_CHARS).join("") + "…"
    : clean;
}

export interface FormattedArgs {
  /** Sanitized text, cut to `limit` characters. */
  text: string;
  /** Total length of the sanitized text before cutting. */
  total: number;
  truncated: boolean;
  empty: boolean;
}

/**
 * Pretty-print tool arguments for the member to review. The result is plain
 * text that must be rendered as a text node (never as HTML).
 */
export function formatArgs(
  item: Pick<McpConfirmation, "args" | "summary">,
  limit: number,
): FormattedArgs {
  let raw: string;
  const args = item.args;
  if (args === undefined || args === null) {
    raw = item.summary ?? "";
  } else if (
    typeof args === "object" &&
    !Array.isArray(args) &&
    Object.keys(args as Record<string, unknown>).length === 0
  ) {
    return { text: "", total: 0, truncated: false, empty: true };
  } else {
    try {
      raw = JSON.stringify(args, null, 2) ?? "";
    } catch {
      raw = String(args);
    }
  }
  const clean = sanitizeDisplayText(raw);
  const chars = Array.from(clean);
  const cap = Math.min(limit, ARGS_MAX_CHARS);
  const truncated = chars.length > cap;
  return {
    text: truncated ? chars.slice(0, cap).join("") : clean,
    total: chars.length,
    truncated,
    empty: chars.length === 0,
  };
}

/** Milliseconds left before the confirmation expires (never negative). */
export function remainingMs(
  item: Pick<McpConfirmation, "expires_at">,
  now: number,
): number {
  const exp = Date.parse(item.expires_at);
  if (Number.isNaN(exp)) return 0;
  return Math.max(0, exp - now);
}

/** mm:ss countdown. */
export function formatCountdown(ms: number): string {
  const total = Math.ceil(ms / 1000);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

/** A pending request can still be approved or denied. */
export function isDecidable(item: McpConfirmation, now: number): boolean {
  return item.status === "pending" && remainingMs(item, now) > 0;
}

/** Number of requests that currently wait for the member's decision. */
export function countDecidable(
  items: McpConfirmation[] | undefined,
  now: number,
): number {
  return (items ?? []).filter((c) => isDecidable(c, now)).length;
}

/** Catalogue key describing which kind of MCP credential sent the request. */
export function sourceKey(authType: string | undefined): {
  key: string;
  defaultValue: string;
} {
  switch (authType) {
    case "oauth":
      return {
        key: "workspace.mcp_confirmations.source_oauth",
        defaultValue: "MCP client authorized with OAuth",
      };
    case "pat":
      return {
        key: "workspace.mcp_confirmations.source_pat",
        defaultValue: "MCP client using a personal access token",
      };
    default:
      return {
        key: "workspace.mcp_confirmations.source_unknown",
        defaultValue: "Unknown MCP client",
      };
  }
}
