import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import type { BoardNode } from "@urmail/dsl";
import { cn } from "@/lib/utils";
import type { DslRow } from "../host";
import { RowContext, useRunActions, useRuntime, useText } from "../runtime";
import {
  DefaultEmpty,
  PagerButton,
  SourceGate,
  SpecBadge,
  type NodeProps,
} from "./shared";

const DRAG_TYPE = "application/x-urmail-dsl-card";

function cardId(row: DslRow, index: number): string {
  const id = row.id ?? row._id;
  return typeof id === "string" || typeof id === "number"
    ? String(id)
    : `row-${index}`;
}

function same(a: unknown, b: unknown): boolean {
  return a === b || (a == null && b == null);
}

function optionValue(v: unknown): string {
  return JSON.stringify(v ?? null);
}

export function BoardView({ node, path }: NodeProps<BoardNode>) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  return (
    <div data-dsl="board">
      <SourceGate name={node.source} state={state} empty={<DefaultEmpty />}>
        {(s) => <BoardBody node={node} path={path} rows={s.items} />}
      </SourceGate>
    </div>
  );
}

function BoardBody({
  node,
  path,
  rows,
}: {
  node: BoardNode;
  path: string;
  rows: DslRow[];
}) {
  const { t } = useTranslation();
  const rt = useRuntime();
  const state = rt.sources[node.source];
  const run = useRunActions();
  const text = useText();
  const [moved, setMoved] = useState<Record<string, unknown>>({});
  const [overColumn, setOverColumn] = useState<number | null>(null);
  const [shown, setShown] = useState(200);
  const columns = Array.isArray(node.columns) ? node.columns : [];

  // Fresh rows from the server replace any optimistic placement.
  useEffect(() => {
    setMoved({});
  }, [rows]);

  const move = async (row: DslRow, index: number, to: unknown) => {
    const id = cardId(row, index);
    const current = id in moved ? moved[id] : row[node.group_by];
    if (same(current, to)) return;
    setMoved((m) => ({ ...m, [id]: to }));
    const ok = await run(node.on_move, `${path}/on_move`, {
      input: { id: row.id ?? id, to },
      row,
    });
    if (!ok) {
      setMoved((m) => {
        const next = { ...m };
        delete next[id];
        return next;
      });
    }
  };

  const placed = rows.slice(0, shown).map((row, i) => {
    const id = cardId(row, i);
    return {
      row,
      id,
      index: i,
      group: id in moved ? moved[id] : row[node.group_by],
    };
  });

  return (
    <div>
      <div
        className="flex gap-3 overflow-x-auto pb-2"
        role="list"
        aria-label={t("dsl.board.label")}
      >
        {columns.map((col, ci) => {
          const colText = text(col.label);
          const cards = placed.filter((p) => same(p.group, col.value));
          return (
            <section
              key={ci}
              role="listitem"
              aria-label={colText}
              data-testid={`dsl-board-column-${ci}`}
              onDragOver={(e) => {
                if (!node.on_move?.length) return;
                e.preventDefault();
                setOverColumn(ci);
              }}
              onDragLeave={() => setOverColumn((c) => (c === ci ? null : c))}
              onDrop={(e) => {
                e.preventDefault();
                setOverColumn(null);
                const raw = e.dataTransfer?.getData(DRAG_TYPE);
                const hit = placed.find((p) => p.id === raw);
                if (hit) void move(hit.row, hit.index, col.value);
              }}
              className={cn(
                "flex w-64 shrink-0 flex-col gap-2 rounded-lg border border-border bg-muted/30 p-2",
                overColumn === ci && "ring-2 ring-ring",
              )}
            >
              <h4 className="flex items-center justify-between px-1 text-xs font-semibold">
                <span>{colText}</span>
                <span className="text-muted-foreground tabular-nums">
                  {cards.length}
                </span>
              </h4>
              {cards.length === 0 && (
                <p className="px-1 py-3 text-center text-xs text-muted-foreground">
                  {t("dsl.board.column_empty")}
                </p>
              )}
              {cards.map((c) => (
                <RowContext.Provider key={c.id} value={c.row}>
                  <article
                    draggable={Boolean(node.on_move?.length)}
                    data-testid={`dsl-board-card-${c.id}`}
                    onDragStart={(e) => {
                      e.dataTransfer?.setData(DRAG_TYPE, c.id);
                      e.dataTransfer?.setData("text/plain", c.id);
                      if (e.dataTransfer) e.dataTransfer.effectAllowed = "move";
                    }}
                    className="space-y-1 rounded-md border border-border bg-card p-2 text-sm shadow-sm"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <p className="min-w-0 break-words font-medium">
                        {text(node.card.title, { row: c.row })}
                      </p>
                      <SpecBadge spec={node.card.badge} />
                    </div>
                    {node.card.subtitle && (
                      <p className="text-xs text-muted-foreground">
                        {text(node.card.subtitle, { row: c.row })}
                      </p>
                    )}
                    {!!node.on_move?.length && (
                      <label className="block text-xs text-muted-foreground">
                        <span className="sr-only">
                          {t("dsl.board.move_to")}
                        </span>
                        <select
                          aria-label={`${t("dsl.board.move_to")}: ${text(node.card.title, { row: c.row })}`}
                          className="mt-1 h-7 w-full rounded-md border border-input bg-background px-1 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                          value={optionValue(c.group)}
                          onChange={(e) =>
                            void move(
                              c.row,
                              c.index,
                              JSON.parse(e.target.value),
                            )
                          }
                        >
                          {columns.map((target, ti) => (
                            <option key={ti} value={optionValue(target.value)}>
                              {text(target.label)}
                            </option>
                          ))}
                        </select>
                      </label>
                    )}
                  </article>
                </RowContext.Provider>
              ))}
            </section>
          );
        })}
      </div>
      {state && (
        <PagerButton
          name={node.source}
          shown={shown}
          state={state}
          pageSize={200}
          onShowMore={setShown}
        />
      )}
    </div>
  );
}
