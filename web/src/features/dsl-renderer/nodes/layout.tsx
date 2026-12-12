import { useId, useRef, useState, type KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight } from "lucide-react";
import type {
  CardNode,
  GridNode,
  SectionNode,
  SplitNode,
  StackNode,
  TabsNode,
} from "@urmail/dsl";
import { cn } from "@/lib/utils";
import { useRuntime, useText } from "../runtime";
import { Children, gapClass, type NodeProps } from "./shared";

const ALIGN_CLASS = {
  start: "items-start",
  center: "items-center",
  end: "items-end",
  stretch: "items-stretch",
} as const;

export function StackView({ node, path }: NodeProps<StackNode>) {
  const horizontal = node.direction === "horizontal";
  return (
    <div
      data-dsl="stack"
      className={cn(
        "flex",
        horizontal ? "flex-row flex-wrap" : "flex-col",
        gapClass(node.gap),
        node.align ? ALIGN_CLASS[node.align] : horizontal ? "items-center" : "",
      )}
    >
      <Children nodes={node.children} path={path} />
    </div>
  );
}

const GRID_COLS: Record<number, string> = {
  1: "sm:grid-cols-1",
  2: "sm:grid-cols-2",
  3: "sm:grid-cols-2 lg:grid-cols-3",
  4: "sm:grid-cols-2 lg:grid-cols-4",
  5: "sm:grid-cols-3 lg:grid-cols-5",
  6: "sm:grid-cols-3 lg:grid-cols-6",
};

export function GridView({ node, path }: NodeProps<GridNode>) {
  const cols = Math.min(
    6,
    Math.max(1, Number.isInteger(node.columns) ? (node.columns as number) : 2),
  );
  return (
    <div
      data-dsl="grid"
      className={cn("grid grid-cols-1", GRID_COLS[cols], gapClass(node.gap))}
    >
      <Children nodes={node.children} path={path} />
    </div>
  );
}

const SPLIT_CLASS: Record<string, string> = {
  "1:1": "md:grid-cols-[1fr_1fr]",
  "1:2": "md:grid-cols-[1fr_2fr]",
  "2:1": "md:grid-cols-[2fr_1fr]",
  "1:3": "md:grid-cols-[1fr_3fr]",
  "3:1": "md:grid-cols-[3fr_1fr]",
};

export function SplitView({ node, path }: NodeProps<SplitNode>) {
  const rt = useRuntime();
  return (
    <div
      data-dsl="split"
      className={cn(
        "grid grid-cols-1 gap-4",
        SPLIT_CLASS[node.ratio ?? "1:1"] ?? SPLIT_CLASS["1:1"],
      )}
    >
      <div className="min-w-0">
        {rt.renderNode(node.start, `${path}/start`)}
      </div>
      <div className="min-w-0">{rt.renderNode(node.end, `${path}/end`)}</div>
    </div>
  );
}

export function TabsView({ node, path }: NodeProps<TabsNode>) {
  const rt = useRuntime();
  const text = useText();
  const base = useId();
  const items = Array.isArray(node.items) ? node.items : [];
  const [local, setLocal] = useState(items[0]?.id ?? "");
  const stateKey = node.state_key;
  const fromState = stateKey ? rt.state[stateKey] : undefined;
  const active = items.some((i) => i.id === (stateKey ? fromState : local))
    ? String(stateKey ? fromState : local)
    : (items[0]?.id ?? "");
  const refs = useRef<(HTMLButtonElement | null)[]>([]);

  const select = (id: string) => {
    if (stateKey) {
      void rt.run([{ type: "set_state", key: stateKey, value: id }], "");
    } else {
      setLocal(id);
    }
  };

  const onKeyDown = (e: KeyboardEvent, idx: number) => {
    let next = -1;
    if (e.key === "ArrowRight") next = (idx + 1) % items.length;
    else if (e.key === "ArrowLeft")
      next = (idx - 1 + items.length) % items.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = items.length - 1;
    if (next < 0) return;
    e.preventDefault();
    select(items[next].id);
    refs.current[next]?.focus();
  };

  const current = items.find((i) => i.id === active);
  return (
    <div data-dsl="tabs" className="space-y-3">
      <div
        role="tablist"
        className="flex flex-wrap gap-1 border-b border-border"
      >
        {items.map((item, idx) => {
          const selected = item.id === active;
          return (
            <button
              key={item.id}
              ref={(el) => {
                refs.current[idx] = el;
              }}
              type="button"
              role="tab"
              id={`${base}-tab-${item.id}`}
              aria-selected={selected}
              aria-controls={`${base}-panel-${item.id}`}
              tabIndex={selected ? 0 : -1}
              onClick={() => select(item.id)}
              onKeyDown={(e) => onKeyDown(e, idx)}
              className={cn(
                "-mb-px border-b-2 px-3 py-2 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                selected
                  ? "border-primary text-foreground"
                  : "border-transparent text-muted-foreground hover:text-foreground",
              )}
            >
              {text(item.label)}
            </button>
          );
        })}
      </div>
      {current && (
        <div
          role="tabpanel"
          id={`${base}-panel-${current.id}`}
          aria-labelledby={`${base}-tab-${current.id}`}
          tabIndex={0}
          className="focus-visible:outline-none"
        >
          {rt.renderNode(
            current.content,
            `${path}/items/${items.indexOf(current)}/content`,
          )}
        </div>
      )}
    </div>
  );
}

export function CardView({ node, path }: NodeProps<CardNode>) {
  const rt = useRuntime();
  const text = useText();
  const title = text(node.title);
  const subtitle = text(node.subtitle);
  return (
    <section
      data-dsl="card"
      aria-label={title || undefined}
      className="rounded-lg border border-border bg-card p-4 text-card-foreground"
    >
      {(title || subtitle || node.actions?.length) && (
        <header className="mb-3 flex items-start justify-between gap-3">
          <div className="min-w-0">
            {title && (
              <h3 className="truncate text-sm font-semibold">{title}</h3>
            )}
            {subtitle && (
              <p className="text-xs text-muted-foreground">{subtitle}</p>
            )}
          </div>
          {!!node.actions?.length && (
            <div className="flex shrink-0 items-center gap-2">
              {node.actions.map((a, i) =>
                rt.renderNode(a, `${path}/actions/${i}`),
              )}
            </div>
          )}
        </header>
      )}
      <div className="space-y-3">
        <Children nodes={node.children} path={path} />
      </div>
    </section>
  );
}

export function SectionView({ node, path }: NodeProps<SectionNode>) {
  const { t } = useTranslation();
  const text = useText();
  const id = useId();
  const [open, setOpen] = useState(true);
  const title = text(node.title);
  const collapsible = node.collapsible === true;
  return (
    <section
      data-dsl="section"
      aria-labelledby={`${id}-title`}
      className="space-y-3"
    >
      <h3 id={`${id}-title`} className="text-sm font-semibold">
        {collapsible ? (
          <button
            type="button"
            aria-expanded={open}
            aria-controls={`${id}-body`}
            onClick={() => setOpen((v) => !v)}
            className="inline-flex items-center gap-1 rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {open ? (
              <ChevronDown className="h-4 w-4" aria-hidden="true" />
            ) : (
              <ChevronRight className="h-4 w-4" aria-hidden="true" />
            )}
            <span>{title}</span>
            <span className="sr-only">
              {open ? t("dsl.section.collapse") : t("dsl.section.expand")}
            </span>
          </button>
        ) : (
          title
        )}
      </h3>
      {open && (
        <div id={`${id}-body`} className="space-y-3">
          <Children nodes={node.children} path={path} />
        </div>
      )}
    </section>
  );
}
