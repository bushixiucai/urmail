import * as React from "react";

function sanitizeUrl(raw: string): string | null {
  const trimmed = raw.trim();
  if (
    trimmed.startsWith("/") ||
    trimmed.startsWith("https://") ||
    trimmed.startsWith("http://")
  ) {
    return trimmed;
  }
  return null;
}

/**
 * Strict mode is for untrusted app content (declarative-app views): images are
 * never loaded (the alt text is shown instead), only in-app paths, http(s) and
 * mailto links are kept, and every link click goes through `onLink`.
 */
export interface MarkdownStrictOptions {
  strict?: boolean;
  onLink?: (href: string) => void;
}

function sanitizeStrictUrl(raw: string): string | null {
  const trimmed = raw.trim();
  // eslint-disable-next-line no-control-regex
  if (!trimmed || /[\u0000-\u001f\s\\]/.test(trimmed)) return null;
  if (trimmed.startsWith("/")) {
    return trimmed.startsWith("//") ? null : trimmed;
  }
  try {
    const url = new URL(trimmed);
    return url.protocol === "https:" ||
      url.protocol === "http:" ||
      url.protocol === "mailto:"
      ? trimmed
      : null;
  } catch {
    return null;
  }
}

function renderInline(
  text: string,
  keyPrefix: string,
  opts: MarkdownStrictOptions = {},
): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  // Matches: ![alt](url), [label](url), `code`, **bold**, *italic*
  const tokenRe =
    /(!\[([^\]]*)\]\(([^)]+)\)|\[([^\]]+)\]\(([^)]+)\)|`([^`]+)`|\*\*([^*]+)\*\*|\*([^*]+)\*)/g;

  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let idx = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match[0].length === 0) {
      tokenRe.lastIndex += 1;
      continue;
    }
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }

    const key = `${keyPrefix}-${idx++}`;
    if (match[2] !== undefined && match[3] !== undefined) {
      const safeSrc = opts.strict ? null : sanitizeUrl(match[3]);
      if (safeSrc) {
        nodes.push(
          <img
            key={key}
            src={safeSrc}
            alt={match[2]}
            className="my-4 max-h-80 rounded-lg border border-[var(--um-border)] object-contain"
          />,
        );
      } else {
        nodes.push(opts.strict ? match[2] : match[0]);
      }
    } else if (match[4] !== undefined && match[5] !== undefined) {
      const safeHref = opts.strict
        ? sanitizeStrictUrl(match[5])
        : sanitizeUrl(match[5]);
      if (safeHref) {
        const onLink = opts.onLink;
        nodes.push(
          <a
            key={key}
            href={safeHref}
            target="_blank"
            rel="noopener noreferrer"
            onClick={
              onLink
                ? (e) => {
                    e.preventDefault();
                    onLink(safeHref);
                  }
                : undefined
            }
            className="text-[var(--um-ink)] underline decoration-[var(--um-border-strong)] underline-offset-4 transition-colors hover:decoration-[var(--um-ink)]"
          >
            {match[4]}
          </a>,
        );
      } else {
        nodes.push(match[4]);
      }
    } else if (match[6] !== undefined) {
      nodes.push(
        <code
          key={key}
          className="rounded-md bg-[var(--um-surface-muted)] px-1.5 py-0.5 font-mono text-[0.86em] text-[var(--um-ink)]"
        >
          {match[6]}
        </code>,
      );
    } else if (match[7] !== undefined) {
      nodes.push(
        <strong key={key} className="font-semibold text-[var(--um-ink)]">
          {match[7]}
        </strong>,
      );
    } else if (match[8] !== undefined) {
      nodes.push(
        <em key={key} className="italic">
          {match[8]}
        </em>,
      );
    }

    lastIndex = tokenRe.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }

  return nodes;
}

function splitTableRow(line: string): string[] {
  return line
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split("|")
    .map((cell) => cell.trim());
}

function isTableSeparator(line: string): boolean {
  const trimmed = line.trim();
  return (
    trimmed.includes("-") &&
    trimmed.includes("|") &&
    /^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$/.test(trimmed)
  );
}

export interface MarkdownPreviewProps extends MarkdownStrictOptions {
  content: string;
  emptyText?: string;
}

export const MarkdownPreview = React.memo(function MarkdownPreview({
  content,
  emptyText,
  strict,
  onLink,
}: MarkdownPreviewProps) {
  const inlineOpts = { strict, onLink };
  const inline = (text: string, keyPrefix: string) =>
    renderInline(text, keyPrefix, inlineOpts);
  if (!content.trim()) {
    return (
      <p className="text-[13px] italic text-[var(--um-ink-muted)]">
        {emptyText ?? ""}
      </p>
    );
  }

  const lines = content.split(/\r?\n/);
  const blocks: React.ReactNode[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Fenced code block
    if (line.trimStart().startsWith("```")) {
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !lines[i].trimStart().startsWith("```")) {
        codeLines.push(lines[i]);
        i += 1;
      }
      i += 1; // skip closing fence
      blocks.push(
        <pre
          key={`code-${blocks.length}`}
          className="my-4 overflow-x-auto rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] px-4 py-3.5 font-mono text-[13px] leading-[1.7] text-[var(--um-ink)]"
        >
          <code>{codeLines.join("\n")}</code>
        </pre>,
      );
      continue;
    }

    // Blank line
    if (!line.trim()) {
      i += 1;
      continue;
    }

    // Horizontal rule
    if (/^---+$/.test(line.trim())) {
      blocks.push(
        <hr
          key={`hr-${blocks.length}`}
          className="my-7 border-0 border-t border-[var(--um-border-strong)]"
        />,
      );
      i += 1;
      continue;
    }

    // Headings
    const headingMatch = /^(#{1,6})\s+(.*)$/.exec(line);
    if (headingMatch) {
      const level = headingMatch[1].length;
      const text = headingMatch[2].trim();
      if (text) {
        const key = `h-${blocks.length}`;
        if (level === 1) {
          blocks.push(
            <h1
              key={key}
              className="mb-3 mt-8 text-[22px] font-semibold leading-[1.3] tracking-[-0.02em] text-[var(--um-ink)] first:mt-0"
            >
              {inline(text, key)}
            </h1>,
          );
        } else if (level === 2) {
          blocks.push(
            <h2
              key={key}
              className="mb-2.5 mt-7 text-[18px] font-semibold leading-[1.35] tracking-[-0.015em] text-[var(--um-ink)] first:mt-0"
            >
              {inline(text, key)}
            </h2>,
          );
        } else {
          blocks.push(
            <h3
              key={key}
              className="mb-2 mt-6 text-[15px] font-semibold leading-[1.5] tracking-[-0.01em] text-[var(--um-ink)] first:mt-0"
            >
              {inline(text, key)}
            </h3>,
          );
        }
      }
      i += 1;
      continue;
    }

    // Blockquote
    if (line.startsWith("> ")) {
      const quoteLines: string[] = [];
      while (i < lines.length && lines[i].startsWith("> ")) {
        quoteLines.push(lines[i].slice(2));
        i += 1;
      }
      const key = `bq-${blocks.length}`;
      blocks.push(
        <blockquote
          key={key}
          className="my-4 border-l-2 border-[var(--um-border-strong)] pl-4 text-[15px] leading-[1.78] text-[var(--um-ink-secondary)]"
        >
          {inline(quoteLines.join(" "), key)}
        </blockquote>,
      );
      continue;
    }

    // Table (pipe syntax: header row + separator row)
    if (
      line.includes("|") &&
      i + 1 < lines.length &&
      isTableSeparator(lines[i + 1])
    ) {
      const header = splitTableRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
        rows.push(splitTableRow(lines[i]));
        i += 1;
      }
      const key = `tbl-${blocks.length}`;
      blocks.push(
        <div key={key} className="my-4 overflow-x-auto">
          <table className="w-full border-collapse text-[14px] leading-[1.6]">
            <thead>
              <tr className="border-b border-[var(--um-border-strong)]">
                {header.map((cell, ci) => (
                  <th
                    key={`${key}-h-${ci}`}
                    className="px-3 py-2 text-left font-semibold text-[var(--um-ink)]"
                  >
                    {inline(cell, `${key}-h-${ci}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, ri) => (
                <tr
                  key={`${key}-r-${ri}`}
                  className="border-b border-[var(--um-border)] last:border-b-0"
                >
                  {row.map((cell, ci) => (
                    <td
                      key={`${key}-r-${ri}-${ci}`}
                      className="px-3 py-2 align-top text-[var(--um-ink)]"
                    >
                      {inline(cell, `${key}-r-${ri}-${ci}`)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      );
      continue;
    }

    // Unordered list
    if (/^[-*]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^[-*]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^[-*]\s+/, ""));
        i += 1;
      }
      const key = `ul-${blocks.length}`;
      blocks.push(
        <ul
          key={key}
          className="my-3 list-disc space-y-1.5 pl-6 text-[15px] leading-[1.78] text-[var(--um-ink)] marker:text-[var(--um-ink-muted)]"
        >
          {items.map((item, idx) => (
            <li key={`${key}-${idx}`}>{inline(item, `${key}-${idx}`)}</li>
          ))}
        </ul>,
      );
      continue;
    }

    // Ordered list
    if (/^\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\d+\.\s+/, ""));
        i += 1;
      }
      const key = `ol-${blocks.length}`;
      blocks.push(
        <ol
          key={key}
          className="my-3 list-decimal space-y-1.5 pl-6 text-[15px] leading-[1.78] text-[var(--um-ink)] marker:text-[var(--um-ink-muted)]"
        >
          {items.map((item, idx) => (
            <li key={`${key}-${idx}`}>{inline(item, `${key}-${idx}`)}</li>
          ))}
        </ol>,
      );
      continue;
    }

    // Paragraph (do-while guarantees forward progress on every iteration)
    const paraLines: string[] = [];
    do {
      paraLines.push(lines[i]);
      i += 1;
    } while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !/^(#{1,6}\s+|[-*]\s+|\d+\.\s+|>\s|```|---+$)/.test(lines[i])
    );
    const key = `p-${blocks.length}`;
    blocks.push(
      <p
        key={key}
        className="my-3 text-[15px] leading-[1.78] text-[var(--um-ink)]"
      >
        {inline(paraLines.join(" "), key)}
      </p>,
    );
  }

  return (
    <div data-testid="markdown-preview" className="break-words">
      {blocks}
    </div>
  );
});
