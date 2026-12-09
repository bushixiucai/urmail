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

function renderInline(text: string, keyPrefix: string): React.ReactNode[] {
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
      const safeSrc = sanitizeUrl(match[3]);
      if (safeSrc) {
        nodes.push(
          <img
            key={key}
            src={safeSrc}
            alt={match[2]}
            className="my-2 max-h-72 rounded-md border border-border object-contain"
          />,
        );
      } else {
        nodes.push(match[0]);
      }
    } else if (match[4] !== undefined && match[5] !== undefined) {
      const safeHref = sanitizeUrl(match[5]);
      if (safeHref) {
        nodes.push(
          <a
            key={key}
            href={safeHref}
            target="_blank"
            rel="noopener noreferrer"
            className="underline text-primary hover:opacity-80"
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
          className="rounded bg-muted px-1 py-0.5 font-mono text-xs text-foreground"
        >
          {match[6]}
        </code>,
      );
    } else if (match[7] !== undefined) {
      nodes.push(
        <strong key={key} className="font-semibold text-foreground">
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

export interface MarkdownPreviewProps {
  content: string;
  emptyText?: string;
}

export function MarkdownPreview({ content, emptyText }: MarkdownPreviewProps) {
  if (!content.trim()) {
    return (
      <p className="text-xs italic text-muted-foreground">{emptyText ?? ""}</p>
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
          className="my-2 overflow-x-auto rounded-md border border-border bg-muted p-3 font-mono text-xs text-foreground"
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
        <hr key={`hr-${blocks.length}`} className="my-3 border-border" />,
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
              className="mt-3 mb-1.5 text-lg font-bold text-foreground"
            >
              {renderInline(text, key)}
            </h1>,
          );
        } else if (level === 2) {
          blocks.push(
            <h2
              key={key}
              className="mt-2.5 mb-1 text-base font-semibold text-foreground"
            >
              {renderInline(text, key)}
            </h2>,
          );
        } else {
          blocks.push(
            <h3
              key={key}
              className="mt-2 mb-1 text-sm font-semibold text-foreground"
            >
              {renderInline(text, key)}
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
          className="my-2 border-l-2 border-border pl-3 text-sm italic text-muted-foreground"
        >
          {renderInline(quoteLines.join(" "), key)}
        </blockquote>,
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
          className="my-2 list-disc space-y-1 pl-5 text-sm leading-relaxed"
        >
          {items.map((item, idx) => (
            <li key={`${key}-${idx}`}>{renderInline(item, `${key}-${idx}`)}</li>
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
          className="my-2 list-decimal space-y-1 pl-5 text-sm leading-relaxed"
        >
          {items.map((item, idx) => (
            <li key={`${key}-${idx}`}>{renderInline(item, `${key}-${idx}`)}</li>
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
      <p key={key} className="my-1.5 text-sm leading-relaxed text-foreground">
        {renderInline(paraLines.join(" "), key)}
      </p>,
    );
  }

  return (
    <div data-testid="markdown-preview" className="space-y-1">
      {blocks}
    </div>
  );
}
