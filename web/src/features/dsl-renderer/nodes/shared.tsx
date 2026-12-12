import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { DslNode, Tone } from "@urmail/dsl";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { useRuntime, useText } from "../runtime";
import type { SourceState } from "../use-sources";

export const GAP_CLASS = {
  none: "gap-0",
  sm: "gap-2",
  md: "gap-4",
  lg: "gap-6",
} as const;

export function gapClass(gap: string | undefined): string {
  return GAP_CLASS[(gap ?? "md") as keyof typeof GAP_CLASS] ?? GAP_CLASS.md;
}

const TONE_BORDER: Record<Tone, string> = {
  neutral: "border-border",
  info: "border-border",
  success: "border-[var(--um-success-border)]",
  warning: "border-[var(--um-warning-border)]",
  danger: "border-[var(--um-danger-border)]",
};
const TONE_FILL: Record<Tone, string> = {
  neutral: "bg-muted/40 text-foreground",
  info: "bg-muted/40 text-foreground",
  success: "bg-[var(--um-success-fill)] text-[var(--um-success-text)]",
  warning: "bg-[var(--um-warning-fill)] text-[var(--um-warning-text)]",
  danger: "bg-[var(--um-danger-fill)] text-[var(--um-danger-text)]",
};

export function asTone(v: unknown): Tone {
  return v === "info" ||
    v === "success" ||
    v === "warning" ||
    v === "danger" ||
    v === "neutral"
    ? v
    : "neutral";
}

export function toneBox(tone: Tone): string {
  return cn("border", TONE_BORDER[tone], TONE_FILL[tone]);
}

export function toneText(tone: Tone): string {
  switch (tone) {
    case "success":
      return "text-[var(--um-success-text)]";
    case "warning":
      return "text-[var(--um-warning-text)]";
    case "danger":
      return "text-[var(--um-danger-text)]";
    default:
      return "text-muted-foreground";
  }
}

export function ToneBadge({ text, tone }: { text: string; tone: Tone }) {
  if (!text) return null;
  const variant =
    tone === "success"
      ? "success"
      : tone === "warning"
        ? "warning"
        : tone === "danger"
          ? "destructive"
          : tone === "info"
            ? "secondary"
            : "outline";
  return <Badge variant={variant}>{text}</Badge>;
}

/** Evaluates a `{text, tone}` badge spec in the current row scope. */
export function SpecBadge({
  spec,
}: {
  spec: { text: unknown; tone?: Tone } | undefined;
}) {
  const text = useText();
  if (!spec) return null;
  return <ToneBadge text={text(spec.text)} tone={asTone(spec.tone)} />;
}

/** Props every node view receives: the node and its JSON Pointer in the document. */
export interface NodeProps<T> {
  node: T;
  path: string;
}

export function Children({
  nodes,
  path,
}: {
  nodes: DslNode[] | undefined;
  path: string;
}) {
  const rt = useRuntime();
  return (
    <>
      {(nodes ?? []).map((n, i) => rt.renderNode(n, `${path}/children/${i}`))}
    </>
  );
}

/** Stable React key for a data row. */
export function rowKey(row: Record<string, unknown>, index: number): string {
  const id = row.id;
  return `${index}:${typeof id === "string" || typeof id === "number" ? id : ""}`;
}

/**
 * Handles the loading / error / empty states shared by every data node.
 * `children` only renders when the source has rows (or is not required to).
 */
export function SourceGate({
  name,
  state,
  empty,
  children,
}: {
  name: string;
  state: SourceState | undefined;
  empty?: ReactNode;
  children: (state: SourceState) => ReactNode;
}) {
  const { t } = useTranslation();
  const rt = useRuntime();
  if (!state) {
    return (
      <p
        role="alert"
        data-testid={`dsl-source-missing-${name}`}
        className="text-sm text-muted-foreground"
      >
        {t("dsl.load_failed")}
      </p>
    );
  }
  if (state.status === "loading") {
    return (
      <div
        role="status"
        aria-busy="true"
        aria-label={t("dsl.loading")}
        data-testid="dsl-loading"
        className="space-y-2"
      >
        <Skeleton className="h-8 w-full" />
        <Skeleton className="h-8 w-2/3" />
      </div>
    );
  }
  if (state.status === "error") {
    return (
      <div
        role="alert"
        data-testid="dsl-source-error"
        className="flex items-center justify-between gap-3 rounded-md border border-[var(--um-danger-border)] bg-[var(--um-danger-fill)] px-3 py-2 text-sm text-[var(--um-danger-text)]"
      >
        <span>{t("dsl.load_failed")}</span>
        <Button type="button" size="sm" variant="outline" onClick={rt.reload}>
          {t("dsl.retry")}
        </Button>
      </div>
    );
  }
  if (state.items.length === 0 && empty !== undefined) return <>{empty}</>;
  return <>{children(state)}</>;
}

export function DefaultEmpty() {
  const { t } = useTranslation();
  return (
    <p
      data-testid="dsl-empty"
      className="rounded-md border border-dashed border-border px-3 py-6 text-center text-sm text-muted-foreground"
    >
      {t("dsl.empty")}
    </p>
  );
}

/** Shows the next local page, then asks the server for the next cursor page. */
export function PagerButton({
  name,
  shown,
  state,
  pageSize,
  onShowMore,
}: {
  name: string;
  shown: number;
  state: SourceState;
  pageSize: number;
  onShowMore: (next: number) => void;
}) {
  const { t } = useTranslation();
  const rt = useRuntime();
  const hasLocal = shown < state.items.length;
  const hasRemote = Boolean(state.nextCursor);
  if (!hasLocal && !hasRemote) return null;
  return (
    <div className="flex justify-center pt-2">
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={state.loadingMore}
        data-testid={`dsl-load-more-${name}`}
        onClick={() => {
          if (!hasLocal) rt.loadMore(name);
          onShowMore(shown + pageSize);
        }}
      >
        {state.loadingMore ? t("dsl.loading") : t("dsl.load_more")}
      </Button>
    </div>
  );
}

export function clampPageSize(n: unknown): number {
  return typeof n === "number" && Number.isInteger(n) && n > 0
    ? Math.min(n, 200)
    : 20;
}
