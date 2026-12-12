import { useState } from "react";
import { useTranslation } from "react-i18next";
import type {
  DetailNode,
  ListNode,
  StatNode,
  TableNode,
  TimelineNode,
} from "@urmail/dsl";
import { cn } from "@/lib/utils";
import { formatValue, type DslFormat } from "../eval";
import type { DslRow } from "../host";
import {
  RowContext,
  useResolve,
  useRunActions,
  useRuntime,
  useText,
} from "../runtime";
import {
  asTone,
  clampPageSize,
  DefaultEmpty,
  PagerButton,
  rowKey,
  SourceGate,
  SpecBadge,
  type NodeProps,
  ToneBadge,
  toneText,
} from "./shared";

function isRecord(v: unknown): v is DslRow {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function useWords() {
  const { t } = useTranslation();
  return { yes: t("dsl.yes"), no: t("dsl.no") };
}

function ActionRow({
  row,
  actions,
  path,
  className,
  children,
}: {
  row: DslRow;
  actions: ListNode["item"]["on_click"];
  path: string;
  className?: string;
  children: React.ReactNode;
}) {
  const run = useRunActions();
  if (!actions?.length) return <div className={className}>{children}</div>;
  return (
    <button
      type="button"
      className={cn(
        "w-full text-left transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        className,
      )}
      data-row-id={String(row.id ?? "")}
      onClick={() => void run(actions, path)}
    >
      {children}
    </button>
  );
}

export function ListView({ node, path }: NodeProps<ListNode>) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  const pageSize = clampPageSize(node.page_size);
  const [shown, setShown] = useState(pageSize);
  return (
    <div data-dsl="list" className="space-y-1">
      <SourceGate
        name={node.source}
        state={state}
        empty={
          node.empty ? (
            rt.renderNode(node.empty, `${path}/empty`)
          ) : (
            <DefaultEmpty />
          )
        }
      >
        {(s) => (
          <>
            <ul className="divide-y divide-border rounded-md border border-border">
              {s.items.slice(0, shown).map((row, i) => (
                <RowContext.Provider key={rowKey(row, i)} value={row}>
                  <ListItem node={node} row={row} path={path} />
                </RowContext.Provider>
              ))}
            </ul>
            <PagerButton
              name={node.source}
              shown={shown}
              state={s}
              pageSize={pageSize}
              onShowMore={setShown}
            />
          </>
        )}
      </SourceGate>
    </div>
  );
}

function ListItem({
  node,
  row,
  path,
}: {
  node: ListNode;
  row: DslRow;
  path: string;
}) {
  const text = useText();
  const title = text(node.item.title);
  const subtitle = text(node.item.subtitle);
  const meta = text(node.item.meta);
  return (
    <li>
      <ActionRow
        row={row}
        actions={node.item.on_click}
        path={`${path}/item/on_click`}
        className="flex items-center gap-3 px-3 py-2"
      >
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-medium">{title}</p>
          {subtitle && (
            <p className="truncate text-xs text-muted-foreground">{subtitle}</p>
          )}
        </div>
        <SpecBadge spec={node.item.badge} />
        {meta && (
          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
            {meta}
          </span>
        )}
      </ActionRow>
    </li>
  );
}

const ALIGN: Record<string, string> = {
  start: "text-left",
  center: "text-center",
  end: "text-right",
};

export function TableView({ node, path }: NodeProps<TableNode>) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  const pageSize = clampPageSize(node.page_size);
  const [shown, setShown] = useState(pageSize);
  const columns = Array.isArray(node.columns) ? node.columns : [];
  return (
    <div data-dsl="table" className="space-y-1">
      <SourceGate
        name={node.source}
        state={state}
        empty={
          node.empty ? (
            rt.renderNode(node.empty, `${path}/empty`)
          ) : (
            <DefaultEmpty />
          )
        }
      >
        {(s) => (
          <>
            <div className="overflow-x-auto rounded-md border border-border">
              <table className="w-full border-collapse text-sm">
                <thead className="bg-muted/40 text-xs text-muted-foreground">
                  <tr>
                    {columns.map((c, i) => (
                      <TableHead key={i} column={c} />
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {s.items.slice(0, shown).map((row, i) => (
                    <RowContext.Provider key={rowKey(row, i)} value={row}>
                      <TableRow node={node} path={path} />
                    </RowContext.Provider>
                  ))}
                </tbody>
              </table>
            </div>
            <PagerButton
              name={node.source}
              shown={shown}
              state={s}
              pageSize={pageSize}
              onShowMore={setShown}
            />
          </>
        )}
      </SourceGate>
    </div>
  );
}

function TableHead({ column }: { column: TableNode["columns"][number] }) {
  const text = useText();
  return (
    <th
      scope="col"
      className={cn("px-3 py-2 font-medium", ALIGN[column.align ?? "start"])}
    >
      {text(column.label)}
    </th>
  );
}

function TableRow({ node, path }: NodeProps<TableNode>) {
  const resolve = useResolve();
  const run = useRunActions();
  const words = useWords();
  const clickable = Boolean(node.on_row_click?.length);
  return (
    <tr
      className={cn(
        "border-t border-border",
        clickable &&
          "cursor-pointer hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
      )}
      tabIndex={clickable ? 0 : undefined}
      onClick={
        clickable
          ? () => void run(node.on_row_click, `${path}/on_row_click`)
          : undefined
      }
      onKeyDown={
        clickable
          ? (e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                void run(node.on_row_click, `${path}/on_row_click`);
              }
            }
          : undefined
      }
    >
      {node.columns.map((c, i) => {
        const value = resolve(c.value);
        return (
          <td
            key={i}
            className={cn("px-3 py-2 align-top", ALIGN[c.align ?? "start"])}
          >
            {c.format === "badge" ? (
              <ToneBadge
                text={formatValue(value, "text", words)}
                tone="neutral"
              />
            ) : (
              formatValue(value, c.format as DslFormat | undefined, words)
            )}
          </td>
        );
      })}
    </tr>
  );
}

export function DetailView({ node, path }: NodeProps<DetailNode>) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  const text = useText();
  const words = useWords();
  return (
    <div data-dsl="detail">
      <SourceGate name={node.source} state={state} empty={<DefaultEmpty />}>
        {(s) => {
          const row = s.items[0] ?? (isRecord(s.value) ? s.value : undefined);
          if (!row) return <DefaultEmpty />;
          return (
            <RowContext.Provider value={row}>
              <section className="rounded-lg border border-border bg-card p-4">
                <header className="mb-3 flex items-start justify-between gap-3">
                  <h3 className="text-sm font-semibold">
                    {text(node.title, { row })}
                  </h3>
                  {!!node.actions?.length && (
                    <div className="flex shrink-0 items-center gap-2">
                      {node.actions.map((a, i) =>
                        rt.renderNode(a, `${path}/actions/${i}`),
                      )}
                    </div>
                  )}
                </header>
                <dl className="grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-[minmax(6rem,12rem)_1fr]">
                  {node.fields.map((f, i) => (
                    <DetailField key={i} field={f} words={words} />
                  ))}
                </dl>
              </section>
            </RowContext.Provider>
          );
        }}
      </SourceGate>
    </div>
  );
}

function DetailField({
  field,
  words,
}: {
  field: DetailNode["fields"][number];
  words: { yes: string; no: string };
}) {
  const resolve = useResolve();
  const text = useText();
  return (
    <>
      <dt className="text-muted-foreground">{text(field.label)}</dt>
      <dd className="min-w-0 break-words">
        {formatValue(resolve(field.value), field.format as DslFormat, words)}
      </dd>
    </>
  );
}

export function StatView({ node }: { node: StatNode }) {
  const resolve = useResolve();
  const text = useText();
  const words = useWords();
  const delta = text(node.delta);
  return (
    <div
      data-dsl="stat"
      role="group"
      aria-label={text(node.label)}
      className="rounded-lg border border-border bg-card p-4"
    >
      <p className="text-xs text-muted-foreground">{text(node.label)}</p>
      <p className="mt-1 text-2xl font-semibold tabular-nums tracking-tight">
        {formatValue(resolve(node.value), node.format as DslFormat, words)}
      </p>
      {delta && (
        <p className={cn("mt-1 text-xs", toneText(asTone(node.tone)))}>
          {delta}
        </p>
      )}
    </div>
  );
}

export function TimelineView({ node, path }: NodeProps<TimelineNode>) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  const [shown, setShown] = useState(clampPageSize(undefined));
  return (
    <div data-dsl="timeline">
      <SourceGate
        name={node.source}
        state={state}
        empty={
          node.empty ? (
            rt.renderNode(node.empty, `${path}/empty`)
          ) : (
            <DefaultEmpty />
          )
        }
      >
        {(s) => (
          <>
            <ol className="relative space-y-4 border-l border-border pl-5">
              {s.items.slice(0, shown).map((row, i) => (
                <RowContext.Provider key={rowKey(row, i)} value={row}>
                  <TimelineItem node={node} />
                </RowContext.Provider>
              ))}
            </ol>
            <PagerButton
              name={node.source}
              shown={shown}
              state={s}
              pageSize={clampPageSize(undefined)}
              onShowMore={setShown}
            />
          </>
        )}
      </SourceGate>
    </div>
  );
}

function TimelineItem({ node }: { node: TimelineNode }) {
  const resolve = useResolve();
  const text = useText();
  const words = useWords();
  const time = resolve(node.item.time);
  const raw = typeof time === "string" || typeof time === "number" ? time : "";
  const parsed = raw === "" ? NaN : new Date(raw).getTime();
  const body = text(node.item.body);
  return (
    <li className="relative">
      <span
        aria-hidden="true"
        className="absolute -left-[1.62rem] top-1.5 h-2.5 w-2.5 rounded-full border border-border bg-primary"
      />
      <div className="flex flex-wrap items-center gap-2">
        {raw !== "" &&
          (Number.isNaN(parsed) ? (
            <span className="text-xs text-muted-foreground">{text(time)}</span>
          ) : (
            <time
              dateTime={new Date(parsed).toISOString()}
              className="text-xs text-muted-foreground tabular-nums"
            >
              {formatValue(time, "datetime", words)}
            </time>
          ))}
        <SpecBadge spec={node.item.badge} />
      </div>
      <p className="text-sm font-medium">{text(node.item.title)}</p>
      {body && (
        <p className="whitespace-pre-wrap text-sm text-muted-foreground">
          {body}
        </p>
      )}
    </li>
  );
}
