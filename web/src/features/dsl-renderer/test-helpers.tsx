import { render } from "@testing-library/react";
import { vi, type Mock } from "vitest";
import { DslView } from "./dsl-view";
import type { DslHost, DslQueryResult, DslRow } from "./host";

export const SAMPLE_ROWS: DslRow[] = [
  {
    id: "r1",
    title: "Alpha",
    name: "Alpha",
    stage: "lead",
    status: "open",
    amount: 120,
    created_at: "2026-01-02T03:04:05Z",
  },
  {
    id: "r2",
    title: "Beta",
    name: "Beta",
    stage: "won",
    status: "done",
    amount: 80,
    created_at: "2026-02-03T03:04:05Z",
  },
];

type Spied =
  | "query"
  | "submitForm"
  | "invoke"
  | "navigate"
  | "openComposer"
  | "notify"
  | "resolveImage";

export type MockHost = Omit<DslHost, Spied> & {
  [K in Spied]: Mock<NonNullable<DslHost[K]>>;
};

/** A host whose every member is a spy; `rows` feeds every collection source. */
export function makeHost(
  overrides: { [K in keyof DslHost]?: unknown } & { rows?: DslRow[] } = {},
): MockHost {
  const { rows = SAMPLE_ROWS, ...rest } = overrides;
  return {
    appId: "local.test",
    viewId: "main",
    user: { email: "me@example.com" },
    query: vi.fn(async (): Promise<DslQueryResult> => ({
      items: rows,
      count: rows.length,
      value: rows.length,
      next_cursor: null,
    })),
    submitForm: vi.fn(async () => undefined),
    invoke: vi.fn(async () => undefined),
    navigate: vi.fn(),
    openComposer: vi.fn(),
    notify: vi.fn(),
    resolveImage: vi.fn(async () => {
      throw new Error("no image");
    }),
    ...rest,
  } as MockHost;
}

export function renderDsl<H extends DslHost = MockHost>(
  doc: unknown,
  host: H = makeHost() as unknown as H,
  props: { showIssues?: boolean } = {},
) {
  const result = render(<DslView document={doc} host={host} {...props} />);
  return { ...result, host };
}

/** Minimal valid document around one root node. */
export function docWith(
  root: unknown,
  extra: Record<string, unknown> = {},
): Record<string, unknown> {
  return { dsl: 1, root, ...extra };
}

export const dealsSource = {
  deals: { kind: "collection", collection: "deals", limit: 50 },
};
