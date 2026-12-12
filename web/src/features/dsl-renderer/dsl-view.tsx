import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { FileWarning } from "lucide-react";
import {
  IssueCodes,
  isDegradable,
  validateDocument,
  type DslDocument,
  type Issue,
  type ValidateOptions,
} from "@urmail/dsl";
import { cn } from "@/lib/utils";
import type { DslHost } from "./host";
import { DegradedCard, RenderNode } from "./node";
import { DslRuntimeProvider } from "./runtime";

export type DslViewVerdict =
  | { kind: "ok"; doc: DslDocument; issues: Issue[] }
  | { kind: "unsupported"; issues: Issue[] }
  | { kind: "invalid"; issues: Issue[] };

/**
 * Validates a document the way the renderer will treat it. Reference checks
 * (collections, providers, slots) are the server's job at import time, so only
 * the structural and content-safety rules run here — which is still enough to
 * keep a tampered document from reaching the renderer.
 */
export function judgeDocument(
  input: unknown,
  options: ValidateOptions = {},
): DslViewVerdict {
  const issues = validateDocument(input, { skipRefChecks: true, ...options });
  if (issues.length === 0) {
    const doc = (
      typeof input === "string" ? JSON.parse(input) : input
    ) as DslDocument;
    return { kind: "ok", doc, issues };
  }
  if (isDegradable(issues)) {
    const doc = (
      typeof input === "string" ? JSON.parse(input) : input
    ) as DslDocument;
    return { kind: "ok", doc, issues };
  }
  if (issues.every((i) => i.code === IssueCodes.UnsupportedVersion)) {
    return { kind: "unsupported", issues };
  }
  return { kind: "invalid", issues };
}

export interface DslViewProps {
  /** JSON text or an already parsed document. */
  document: unknown;
  host: DslHost;
  className?: string;
  /** Show the validation issues of an invalid document (console preview). */
  showIssues?: boolean;
  validateOptions?: ValidateOptions;
}

function InvalidCard({
  issues,
  showIssues,
}: {
  issues: Issue[];
  showIssues: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div
      role="alert"
      data-testid="dsl-invalid"
      className="rounded-md border border-[var(--um-danger-border)] bg-[var(--um-danger-fill)] px-3 py-3 text-sm text-[var(--um-danger-text)]"
    >
      <p className="flex items-center gap-2 font-medium">
        <FileWarning className="h-4 w-4" aria-hidden="true" />
        {t("dsl.invalid.title")}
      </p>
      <p className="mt-1 text-xs">{t("dsl.invalid.description")}</p>
      {showIssues && (
        <ul className="mt-2 space-y-0.5 font-mono text-xs">
          {issues.slice(0, 20).map((i, idx) => (
            <li key={idx}>
              {i.code} {i.path}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/**
 * Renders one DSL v1 document. All content is untrusted: nothing is injected as
 * HTML, no expression runs outside the sandboxed evaluator, and a node the
 * renderer does not know collapses into a "not supported" card.
 */
export function DslView({
  document: input,
  host,
  className,
  showIssues = false,
  validateOptions,
}: DslViewProps) {
  const verdict = useMemo(
    () => judgeDocument(input, validateOptions),
    [input, validateOptions],
  );
  if (verdict.kind === "unsupported") {
    return (
      <div className={className} data-testid="dsl-view">
        <DegradedCard />
      </div>
    );
  }
  if (verdict.kind === "invalid") {
    return (
      <div className={className} data-testid="dsl-view">
        <InvalidCard issues={verdict.issues} showIssues={showIssues} />
      </div>
    );
  }
  return (
    <DslDocumentView doc={verdict.doc} host={host} className={className} />
  );
}

function DslDocumentView({
  doc,
  host,
  className,
}: {
  doc: DslDocument;
  host: DslHost;
  className?: string;
}) {
  const renderNode = useCallback(
    (node: Parameters<typeof RenderNode>[0]["node"], path: string) => (
      <RenderNode key={path} node={node} path={path} />
    ),
    [],
  );
  return (
    <DslRuntimeProvider doc={doc} host={host} renderNode={renderNode}>
      <div
        data-testid="dsl-view"
        className={cn("min-w-0 space-y-3", className)}
      >
        <RenderNode node={doc.root} path="/root" />
      </div>
    </DslRuntimeProvider>
  );
}
