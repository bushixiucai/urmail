import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { DataSource, DslDocument } from "@urmail/dsl";
import { collectStateRefs } from "./eval";
import type { DslHost, DslRow } from "./host";

export interface SourceState {
  status: "loading" | "ready" | "error";
  items: DslRow[];
  value: unknown;
  count: number;
  /** Set when `status === "error"`. */
  error?: unknown;
  nextCursor: string | null;
  loadingMore: boolean;
}

const LOADING: SourceState = {
  status: "loading",
  items: [],
  value: null,
  count: 0,
  nextCursor: null,
  loadingMore: false,
};

const EMPTY_ROWS: DslRow[] = [];

function isRecord(v: unknown): v is DslRow {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function staticState(def: DataSource & { kind: "static" }): SourceState {
  const items = (def.items ?? EMPTY_ROWS).filter(isRecord);
  return {
    status: "ready",
    items,
    value: def.value ?? null,
    count: items.length,
    nextCursor: null,
    loadingMore: false,
  };
}

/** Hard ceiling for rows kept in memory per source (pagination appends up to it). */
export const MAX_ROWS_PER_SOURCE = 2000;

/**
 * Loads every data source of a document. A source reloads when a state key
 * it references changes or when `reload()` is called; static sources never
 * touch the host. Errors stay per source so one failing binding cannot take
 * the rest of the view down.
 */
export function useSources(
  doc: DslDocument,
  host: DslHost,
  state: Record<string, unknown>,
) {
  const sourceNames = useMemo(
    () => Object.keys(doc.data ?? {}).filter((n) => doc.data?.[n]),
    [doc.data],
  );
  const stateRefs = useMemo(() => {
    const out: Record<string, Set<string>> = {};
    for (const name of sourceNames) {
      out[name] = collectStateRefs(doc.data?.[name]);
    }
    return out;
  }, [doc.data, sourceNames]);

  const [results, setResults] = useState<Record<string, SourceState>>({});
  const [epoch, setEpoch] = useState(0);
  const stateRef = useRef(state);
  stateRef.current = state;
  const hostRef = useRef(host);
  hostRef.current = host;
  const cursorsRef = useRef<Record<string, string | null>>({});

  // One dependency string per source, covering only the state keys it reads.
  const depKeys = sourceNames.map((name) => {
    const refs = stateRefs[name];
    if (!refs || refs.size === 0) return "";
    if (refs.has("*")) return JSON.stringify(state);
    return JSON.stringify([...refs].sort().map((k) => state[k] ?? null));
  });
  const depSignature = depKeys.join("\u0001");

  useEffect(() => {
    const controllers: AbortController[] = [];
    let cancelled = false;
    sourceNames.forEach((name) => {
      const def = doc.data?.[name];
      if (!def || def.kind === "static") return;
      const controller = new AbortController();
      controllers.push(controller);
      setResults((prev) => {
        const old = prev[name];
        // Keep stale rows visible while refreshing.
        return old?.status === "ready"
          ? prev
          : { ...prev, [name]: { ...LOADING } };
      });
      hostRef.current
        .query({
          source: name,
          def,
          state: stateRef.current,
          signal: controller.signal,
        })
        .then((res) => {
          if (cancelled || controller.signal.aborted) return;
          const items = Array.isArray(res.items)
            ? res.items.filter(isRecord).slice(0, MAX_ROWS_PER_SOURCE)
            : EMPTY_ROWS;
          cursorsRef.current[name] = res.next_cursor ?? null;
          setResults((prev) => ({
            ...prev,
            [name]: {
              status: "ready",
              items,
              value: res.value ?? null,
              count: typeof res.count === "number" ? res.count : items.length,
              nextCursor: res.next_cursor ?? null,
              loadingMore: false,
            },
          }));
        })
        .catch((error: unknown) => {
          if (cancelled || controller.signal.aborted) return;
          setResults((prev) => ({
            ...prev,
            [name]: { ...LOADING, status: "error", error },
          }));
        });
    });
    return () => {
      cancelled = true;
      controllers.forEach((c) => c.abort());
    };
    // `depSignature` stands in for the per-source state dependencies.
  }, [doc.data, sourceNames, depSignature, epoch]);

  const sources = useMemo(() => {
    const out: Record<string, SourceState> = {};
    for (const name of sourceNames) {
      const def = doc.data?.[name];
      if (!def) continue;
      out[name] =
        def.kind === "static"
          ? staticState(def)
          : (results[name] ?? { ...LOADING });
    }
    return out;
  }, [doc.data, sourceNames, results]);

  const loadMore = useCallback(
    (name: string) => {
      const def = doc.data?.[name];
      const cursor = cursorsRef.current[name];
      if (!def || def.kind === "static" || !cursor) return;
      setResults((prev) =>
        prev[name]
          ? { ...prev, [name]: { ...prev[name], loadingMore: true } }
          : prev,
      );
      hostRef.current
        .query({ source: name, def, state: stateRef.current, cursor })
        .then((res) => {
          const more = Array.isArray(res.items)
            ? res.items.filter(isRecord)
            : [];
          cursorsRef.current[name] = res.next_cursor ?? null;
          setResults((prev) => {
            const old = prev[name];
            if (!old) return prev;
            const items = [...old.items, ...more].slice(0, MAX_ROWS_PER_SOURCE);
            return {
              ...prev,
              [name]: {
                ...old,
                items,
                count: typeof res.count === "number" ? res.count : items.length,
                nextCursor:
                  items.length >= MAX_ROWS_PER_SOURCE
                    ? null
                    : (res.next_cursor ?? null),
                loadingMore: false,
              },
            };
          });
        })
        .catch(() => {
          setResults((prev) =>
            prev[name]
              ? { ...prev, [name]: { ...prev[name], loadingMore: false } }
              : prev,
          );
        });
    },
    [doc.data],
  );

  const reload = useCallback(() => setEpoch((n) => n + 1), []);

  return { sources, loadMore, reload };
}
