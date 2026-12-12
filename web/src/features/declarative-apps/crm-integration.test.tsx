/**
 * M2-G: the CRM reference app (sdk/examples/declarative-crm) rendered through
 * the real DSL renderer, the real member host and the real mailbox API client.
 * Only `fetch` is faked, by a backend that mirrors the wire contract of
 * `/api/v1/mailbox/apps/{id}/views|query|actions` (see `crm-fixture.ts`).
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearApiEtagCache } from "@/lib/api/client";
import {
  clearMailboxSession,
  setMailboxSession,
} from "@/features/webmail/mailbox-session";
import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { DeclarativeAppContent } from "./declarative-app-content";
import { DeclarativeViewPanel } from "./declarative-view";
import { useDeclarativeWidgets } from "./use-declarative-widgets";
import { ApproveDialog } from "./approve-dialog";
import { ImportPanel } from "./import-panel";
import { SLOT_CTX_KEYS } from "./member-host";
import {
  CRM_APP_ID,
  CRM_DIGEST,
  buildViewsResponse,
  createCrmBackend,
  loadCrmManifest,
  readRepoFile,
  SLOT_CTX_KEYS as FIXTURE_SLOT_CTX_KEYS,
  type CrmBackend,
  type CrmManifest,
} from "./crm-fixture";
import type {
  DeclarativeAppDetail,
  DeclarativeAppRecord,
  DeclarativePreview,
} from "./types";

// ---- i18n: the real message catalogues, so strings and keys are checked ----

function catalogue(name: string): Record<string, string> {
  return JSON.parse(readRepoFile(`internal/i18n/locales/${name}`));
}

const state = vi.hoisted(() => ({ language: "en" }));
const catalogues = {
  en: catalogue("en.json"),
  "zh-CN": catalogue("zh-CN.json"),
} as Record<string, Record<string, string>>;

function translate(key: string, opts?: Record<string, unknown>): string {
  const table = catalogues[state.language] ?? catalogues.en;
  const text = table[key];
  if (text === undefined) {
    return typeof opts?.defaultValue === "string" ? opts.defaultValue : key;
  }
  return text.replace(/\{\{(\w+)\}\}/g, (_, name: string) =>
    String(opts?.[name] ?? ""),
  );
}

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: translate,
    i18n: {
      get language() {
        return state.language;
      },
      get resolvedLanguage() {
        return state.language;
      },
    },
  }),
}));

vi.mock("@urmail/i18n", () => ({
  loadTextdomain: async () => ({}) as Record<string, string>,
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

const toast = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
}));
vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), toast),
}));

// ---- harness ----------------------------------------------------------------

let manifest: CrmManifest;
let backend: CrmBackend;
let consoleError: ReturnType<typeof vi.spyOn>;

function install(options: Parameters<typeof createCrmBackend>[1] = {}) {
  manifest = loadCrmManifest();
  backend = createCrmBackend(manifest, options);
  vi.stubGlobal("fetch", vi.fn(backend.fetch));
  return backend;
}

function Providers({
  children,
  entry = "/workspace/apps/local.crm/pipeline",
}: {
  children: ReactNode;
  entry?: string;
}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  return (
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[entry]}>
        {children}
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

function LocationProbe() {
  const loc = useLocation();
  return <output data-testid="location">{loc.pathname + loc.search}</output>;
}

function renderPage(viewId: string) {
  return render(
    <Providers>
      <Routes>
        <Route
          path="/workspace/apps/:appId/:view"
          element={<DeclarativeAppContent appId={CRM_APP_ID} viewId={viewId} />}
        />
      </Routes>
    </Providers>,
  );
}

async function settled() {
  await waitFor(() => {
    expect(screen.queryByTestId("declarative-view-loading")).toBeNull();
    expect(screen.queryAllByTestId("dsl-loading")).toHaveLength(0);
  });
}

/** No degraded cards, crashed nodes, invalid documents or failed sources. */
function expectCleanRender() {
  expect(screen.queryAllByTestId("dsl-degraded")).toHaveLength(0);
  expect(screen.queryAllByTestId("dsl-node-error")).toHaveLength(0);
  expect(screen.queryAllByTestId("dsl-invalid")).toHaveLength(0);
  expect(screen.queryAllByTestId("dsl-source-error")).toHaveLength(0);
  expect(
    screen.queryAllByTestId(/^dsl-source-missing-/),
    "a source the view references is missing",
  ).toHaveLength(0);
  expect(screen.queryByTestId("declarative-view-error")).toBeNull();
}

const ctxOf = (call: { body?: Record<string, unknown> }) =>
  call.body?.ctx as Record<string, unknown> | undefined;

beforeEach(() => {
  state.language = "en";
  vi.clearAllMocks();
  clearApiEtagCache();
  setMailboxSession(
    {
      token: "tok",
      address: "me@acme.test",
      expires_at: "2099-01-01T00:00:00Z",
    },
    false,
  );
  consoleError = vi.spyOn(console, "error").mockImplementation(() => undefined);
  install();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  clearMailboxSession();
  expect(
    consoleError.mock.calls.map(
      (c: unknown[]) => String(c[0]).slice(0, 40) + " " + String(c[1]),
    ),
    "the renderer must not log console errors",
  ).toEqual([]);
  consoleError.mockRestore();
});

// ---------------------------------------------------------------------------

describe("CRM reference app: wire contract of the fixture", () => {
  it("serves the nine views of the example, shaped like declarative.Runtime.Views", async () => {
    const res = buildViewsResponse(manifest);
    expect(res.views.map((v) => v.id)).toEqual([
      "pipeline",
      "deals",
      "customers",
      "overview",
      "widget",
      "contact_card",
      "mail_card",
      "deal_from_mail",
      "customer_from_mail",
    ]);
    expect(res.app).toMatchObject({
      id: "local.crm",
      publisher: "local",
      unsigned: true,
    });
    expect(res.nav).toHaveLength(4);
    expect(res.dashboard_widgets).toEqual([
      expect.objectContaining({
        id: "crm_glance",
        view: "widget",
        size: "2x1",
      }),
    ]);
    // The delete operation is the only one that asks for confirmation.
    expect(
      res.operations?.filter((o) => (o as { confirm?: boolean }).confirm),
    ).toHaveLength(1);
  });

  it("keeps the TS slot-context whitelist identical to the Go runtime", () => {
    const go = readRepoFile(
      "internal/services/integration/declarative/dslx.go",
    );
    const block = /var slotCtxKeys = map\[string\]bool\{([^}]*)\}/s.exec(go);
    expect(block, "slotCtxKeys not found in dslx.go").toBeTruthy();
    const goKeys = [...block![1].matchAll(/"([a-z_]+)":/g)].map((m) => m[1]);
    expect([...SLOT_CTX_KEYS].sort()).toEqual(goKeys.sort());
    expect([...FIXTURE_SLOT_CTX_KEYS].sort()).toEqual(goKeys.sort());

    // Every key of the UI contract's slots is accepted by the runtime.
    const contract = JSON.parse(readRepoFile("sdk/ui-contract.json")) as {
      uiSlots: { context: string[] }[];
    };
    for (const slot of contract.uiSlots) {
      for (const key of slot.context) expect(SLOT_CTX_KEYS.has(key)).toBe(true);
    }
  });
});

// ---- 1. every view renders ---------------------------------------------------

describe("1. all nine CRM views render", () => {
  it("pipeline: stats, six lanes and the cards in their stage", async () => {
    renderPage("pipeline");
    await settled();
    expectCleanRender();
    const lanes = [0, 1, 2, 3, 4, 5].map((i) =>
      screen.getByTestId(`dsl-board-column-${i}`),
    );
    expect(lanes.map((l) => l.getAttribute("aria-label"))).toEqual([
      "Lead",
      "Qualified",
      "Proposal",
      "Negotiation",
      "Won",
      "Lost",
    ]);
    expect(within(lanes[0]).getByText("Acme renewal")).toBeTruthy();
    expect(within(lanes[2]).getByText("Globex pilot")).toBeTruthy();
    expect(within(lanes[4]).getByText("Initech upsell")).toBeTruthy();
    expect(screen.getByText("Pipeline value")).toBeTruthy();
    expect(screen.getByText("65,000")).toBeTruthy();
    // every request is `{view, source, state}` only: no collection / filter
    for (const q of backend.queries()) {
      expect(
        Object.keys(q.body ?? {}).every((k) =>
          ["view", "source", "state", "ctx", "cursor", "limit"].includes(k),
        ),
      ).toBe(true);
      expect(q.status).toBe(200);
    }
  });

  it("pipeline: the new-deal dialog hosts the form", async () => {
    renderPage("pipeline");
    await settled();
    fireEvent.click(screen.getByRole("button", { name: "New deal" }));
    const dialog = await screen.findByTestId("dsl-dialog");
    expect(within(dialog).getByLabelText(/Deal title/)).toBeTruthy();
    expect(within(dialog).getByTestId("dsl-form-submit-new_deal")).toBeTruthy();
    expectCleanRender();
  });

  it("pipeline: saving the new-deal form creates the deal and closes the dialog", async () => {
    renderPage("pipeline");
    await settled();
    fireEvent.click(screen.getByRole("button", { name: "New deal" }));
    const dialog = await screen.findByTestId("dsl-dialog");
    fireEvent.change(within(dialog).getByLabelText(/Deal title/), {
      target: { value: "Umbrella rollout" },
    });
    fireEvent.click(within(dialog).getByTestId("dsl-form-submit-new_deal"));
    await waitFor(() => expect(backend.writes).toHaveLength(1));
    expect(backend.writes[0]).toMatchObject({
      mode: "create",
      collection: "deals",
      data: { title: "Umbrella rollout" },
    });
    // the form is done: the dialog closes (no accidental second submit) and the board reloads
    await waitFor(() => expect(screen.queryByTestId("dsl-dialog")).toBeNull());
    expect(await screen.findByText("Umbrella rollout")).toBeTruthy();
    expect(toast.error).not.toHaveBeenCalled();
    await settled();
  });

  it("deals: table with every deal, amounts and stage badges", async () => {
    renderPage("deals");
    await settled();
    expectCleanRender();
    const table = screen.getByRole("table");
    for (const title of ["Acme renewal", "Globex pilot", "Initech upsell"]) {
      expect(within(table).getByText(title)).toBeTruthy();
    }
    expect(within(table).getByText("50,000")).toBeTruthy();
    expect(within(table).getByText("lead")).toBeTruthy();
  });

  it("customers: list, selection drives the dependent sources", async () => {
    renderPage("customers");
    await settled();
    expectCleanRender();
    expect(screen.getByText("Acme")).toBeTruthy();
    expect(screen.getByText("Globex")).toBeTruthy();
  });

  it("overview: charts and stats from the grouped aggregates", async () => {
    renderPage("overview");
    await settled();
    expectCleanRender();
    expect(
      screen.getAllByTestId("dsl-chart-svg").length,
    ).toBeGreaterThanOrEqual(1);
    // the aggregate sources answered the `{items: groups, value: items[0]}` shape
    const by = backend.queries().find((q) => q.body?.source === "by_stage");
    expect(by?.status).toBe(200);
  });

  it("widget: three stats from two aggregates", async () => {
    renderPage("widget");
    await settled();
    expectCleanRender();
    expect(screen.getByText("Deals")).toBeTruthy();
    expect(screen.getByText("Value")).toBeTruthy();
    expect(screen.getByText("Overdue")).toBeTruthy();
    expect(screen.getByText("3")).toBeTruthy();
  });

  const slotViews: [string, Record<string, unknown>, RegExp][] = [
    [
      "contact_card",
      { contact_id: "7", email: "bob@acme.com", display_name: "Bob" },
      /^Bob$/,
    ],
    [
      "mail_card",
      { folder: "INBOX", uid: 42, uid_validity: 7, from_email: "bob@acme.com" },
      /^Bob$/,
    ],
    [
      "deal_from_mail",
      {
        folder: "INBOX",
        uid: 42,
        uid_validity: 7,
        from_email: "bob@acme.com",
        from_name: "Bob",
        subject: "Renewal quote",
      },
      /Create deal/,
    ],
    [
      "customer_from_mail",
      {
        folder: "INBOX",
        uid: 42,
        uid_validity: 7,
        from_email: "bob@acme.com",
        from_name: "Bob",
      },
      /Create/,
    ],
  ];
  it.each(slotViews)(
    "slot view %s renders with its slot context",
    async (id, context, marker) => {
      render(
        <Providers>
          <DeclarativeViewPanel
            appId={CRM_APP_ID}
            viewId={id}
            context={context}
          />
        </Providers>,
      );
      await settled();
      expectCleanRender();
      expect(await screen.findAllByText(marker)).not.toHaveLength(0);
    },
  );

  it("an unknown view id is reported, never rendered as a blank page", async () => {
    render(
      <Providers>
        <DeclarativeViewPanel appId={CRM_APP_ID} viewId="nope" />
      </Providers>,
    );
    expect(await screen.findByTestId("declarative-view-missing")).toBeTruthy();
  });
});

// ---- 2. board drag -----------------------------------------------------------

describe("2. pipeline board drag-and-drop", () => {
  const dataTransfer = () => {
    const store = new Map<string, string>();
    return {
      setData: (k: string, v: string) => void store.set(k, v),
      getData: (k: string) => store.get(k) ?? "",
      effectAllowed: "",
    };
  };

  function drag(cardId: string, laneIndex: number) {
    const dt = dataTransfer();
    fireEvent.dragStart(screen.getByTestId(`dsl-board-card-${cardId}`), {
      dataTransfer: dt,
    });
    fireEvent.drop(screen.getByTestId(`dsl-board-column-${laneIndex}`), {
      dataTransfer: dt,
    });
  }

  it("sends the JSON Pointer path with {id, to} and a request id, then shows the new stage", async () => {
    renderPage("pipeline");
    await settled();
    drag("deal-1", 1);
    // optimistic placement
    expect(
      within(screen.getByTestId("dsl-board-column-1")).getByText(
        "Acme renewal",
      ),
    ).toBeTruthy();
    await waitFor(() => expect(backend.actions()).toHaveLength(1));
    const call = backend.actions()[0];
    expect(call.method).toBe("POST");
    expect(call.url).toBe("/api/v1/mailbox/apps/local.crm/actions");
    expect(call.body).toMatchObject({
      view: "pipeline",
      path: "/root/children/2/on_move/0",
      input: { id: "deal-1", to: "qualified" },
    });
    expect(Object.keys(call.body!).sort()).toEqual(
      ["input", "path", "request_id", "row", "state", "view"].sort(),
    );
    expect(call.body).not.toHaveProperty("operation");
    expect(call.body).not.toHaveProperty("collection");
    expect(String(call.body!.request_id)).toMatch(/\S{8,}/);
    expect(call.headers["Idempotency-Key"]).toBe(call.body!.request_id);
    expect(call.status).toBe(200);
    expect(backend.writes).toHaveLength(1);
    expect(backend.writes[0]).toMatchObject({
      mode: "update",
      collection: "deals",
      id: "deal-1",
      data: { stage: "qualified" },
    });
    // the reload shows the persisted stage
    await waitFor(() =>
      expect(
        within(screen.getByTestId("dsl-board-column-1")).getByText(
          "Acme renewal",
        ),
      ).toBeTruthy(),
    );
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("the keyboard path (move-to select) uses the same action", async () => {
    renderPage("pipeline");
    await settled();
    const select = screen.getByLabelText("Move to: Globex pilot");
    fireEvent.change(select, {
      target: { value: JSON.stringify("negotiation") },
    });
    await waitFor(() => expect(backend.actions()).toHaveLength(1));
    expect(backend.actions()[0].body).toMatchObject({
      path: "/root/children/2/on_move/0",
      input: { id: "deal-2", to: "negotiation" },
    });
  });

  it("rolls the card back and tells the user when the server refuses", async () => {
    backend.failNext.push({ status: 403, code: "SCOPE_DENIED" });
    renderPage("pipeline");
    await settled();
    drag("deal-1", 1);
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(toast.error).toHaveBeenCalledWith(
      catalogues.en["error.SCOPE_DENIED"],
    );
    expect(backend.writes).toHaveLength(0);
    // back in its original lane, nothing in the target lane
    expect(
      within(screen.getByTestId("dsl-board-column-0")).getByText(
        "Acme renewal",
      ),
    ).toBeTruthy();
    expect(
      within(screen.getByTestId("dsl-board-column-1")).queryByText(
        "Acme renewal",
      ),
    ).toBeNull();
  });

  it("a retry after a failure uses a fresh request id and then succeeds", async () => {
    backend.failNext.push({ status: 503, code: "WORKSPACE_UNAVAILABLE" });
    renderPage("pipeline");
    await settled();
    drag("deal-1", 1);
    await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(1));
    drag("deal-1", 1);
    await waitFor(() => expect(backend.writes).toHaveLength(1));
    const [first, second] = backend.actions();
    expect(first.body!.request_id).not.toBe(second.body!.request_id);
  });
});

// ---- 3. locale ---------------------------------------------------------------

describe("3. ctx.locale picks the manifest's own zh / en text", () => {
  it("renders English with an English UI language", async () => {
    renderPage("pipeline");
    await settled();
    expect(screen.getByRole("button", { name: "New deal" })).toBeTruthy();
    expect(screen.getByText("Deals")).toBeTruthy();
    expect(screen.queryByText("商机数")).toBeNull();
  });

  it.each(["zh-CN", "zh"])(
    "renders Chinese with the %s language",
    async (lang) => {
      state.language = lang === "zh" ? "zh-CN" : lang;
      renderPage("pipeline");
      await settled();
      expect(screen.getByRole("button", { name: "新建商机" })).toBeTruthy();
      expect(screen.getByText("商机数")).toBeTruthy();
      expect(screen.getByText("商机金额合计")).toBeTruthy();
      const lanes = [0, 1, 2, 3, 4, 5].map((i) =>
        screen.getByTestId(`dsl-board-column-${i}`).getAttribute("aria-label"),
      );
      expect(lanes).toEqual([
        "线索",
        "已确认",
        "方案中",
        "谈判中",
        "已赢单",
        "已丢失",
      ]);
      expectCleanRender();
    },
  );

  it("table headers and stage labels switch with the language", async () => {
    state.language = "zh-CN";
    renderPage("deals");
    await settled();
    const table = screen.getByRole("table");
    for (const head of ["商机", "客户", "金额", "阶段", "下次跟进"]) {
      expect(within(table).getByText(head)).toBeTruthy();
    }
    expect(within(table).getByText("线索")).toBeTruthy();
    expect(within(table).getByText("方案中")).toBeTruthy();
    expect(within(table).getByText("已赢单")).toBeTruthy();
  });

  it("the form labels follow the language inside the dialog too", async () => {
    state.language = "zh-CN";
    renderPage("pipeline");
    await settled();
    fireEvent.click(screen.getByRole("button", { name: "新建商机" }));
    const dialog = await screen.findByTestId("dsl-dialog");
    expect(within(dialog).getByLabelText(/商机名称/)).toBeTruthy();
    expect(
      within(dialog).getByTestId("dsl-form-submit-new_deal").textContent,
    ).toBe("创建商机");
  });

  it("never sends the locale to the server (it is client-side text only)", async () => {
    state.language = "zh-CN";
    renderPage("pipeline");
    await settled();
    for (const q of backend.queries()) {
      expect(JSON.stringify(q.body)).not.toContain("locale");
    }
  });
});

// ---- 4. home widget ----------------------------------------------------------

describe("4. home.widgets: the 2x1 dashboard widget", () => {
  const apps = {
    apps: [
      {
        plugin_id: "local.crm",
        name: "CRM",
        render_mode: "declarative",
        unsigned: true,
        connected: true,
      },
    ],
  };

  function installWithApps() {
    const base = backend.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: RequestInfo | URL, init?: RequestInit) =>
        String(url) === "/api/v1/mailbox/workspace/apps"
          ? new Response(JSON.stringify(apps), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            })
          : base(url, init),
      ),
    );
  }

  it("registers one 2x1 widget titled by the manifest and renders the stats", async () => {
    installWithApps();
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        <MemoryRouter>{children}</MemoryRouter>
      </QueryClientProvider>
    );
    const { result } = renderHook(() => useDeclarativeWidgets("me@acme.test"), {
      wrapper,
    });
    await waitFor(() => expect(result.current).toHaveLength(1));
    const widget = result.current[0];
    expect(widget).toMatchObject({
      id: "declarative:local.crm/crm_glance",
      defaultSize: "2x1",
      titleFallback: "CRM 概览 / CRM glance",
      slot: "overview",
    });
    render(<Providers>{widget.render({} as never)}</Providers>);
    expect(
      await screen.findByTestId("declarative-widget-local.crm-crm_glance"),
    ).toBeTruthy();
    await waitFor(() => expect(screen.getByText("Overdue")).toBeTruthy());
    await settled();
    expectCleanRender();
    expect(screen.getByText("Value")).toBeTruthy();
  });

  it("accepts the legacy size names as 2x1 and 1x1 as 1x1", async () => {
    installWithApps();
    const res = buildViewsResponse(manifest);
    res.dashboard_widgets = [
      { id: "a", title: "A", view: "widget", size: "medium" },
      { id: "b", title: "B", view: "widget", size: "1x1" },
      { id: "c", title: "C", view: "widget", size: "2x1" },
    ];
    backend.setViews(res);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const { result } = renderHook(() => useDeclarativeWidgets("me@acme.test"), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    });
    await waitFor(() => expect(result.current).toHaveLength(3));
    expect(result.current.map((w) => w.defaultSize)).toEqual([
      "2x1",
      "1x1",
      "2x1",
    ]);
  });
});

// ---- 5. mail slots -----------------------------------------------------------

describe("5. mail.reading.sidebar / mail.message.toolbar slots", () => {
  const slotActions = () => ({
    actions: loadSlotActions(),
  });

  function loadSlotActions() {
    return manifest.views
      .filter((v) => typeof v.dsl.slot === "string")
      .map((v) => ({
        id: `view-${v.id}`,
        point: v.dsl.slot as string,
        label_key: `view.${v.id}`,
        plugin_id: "local.crm",
        granted_scopes: ["collections:read", "collections:write"],
        view: v.id,
        title: v.title,
      }));
  }

  function installSlots() {
    const base = backend.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: RequestInfo | URL, init?: RequestInit) =>
        String(url) === "/api/v1/workspace/ui-actions"
          ? new Response(JSON.stringify(slotActions()), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            })
          : base(url, init),
      ),
    );
  }

  const mail = (from: string | undefined) => ({
    folder: "INBOX",
    uid: 42,
    uid_validity: 7,
    ...(from
      ? { from_email: from, from_name: "Bob", subject: "Renewal quote" }
      : {}),
  });

  function sidebar(from: string | undefined) {
    const { from_email, from_name, subject, ...base } = mail(from) as Record<
      string,
      unknown
    >;
    return render(
      <Providers>
        <WorkspaceUIActions
          point="mail.reading.sidebar"
          context={base}
          viewContext={from ? { from_email, from_name, subject } : undefined}
        />
      </Providers>,
    );
  }

  it("matches the sender to the contact and lists their deals inline", async () => {
    installSlots();
    sidebar("bob@acme.com");
    expect(await screen.findByText("Bob")).toBeTruthy();
    await settled();
    expectCleanRender();
    expect(screen.getByText("Acme")).toBeTruthy();
    expect(screen.getByText("Deals for this contact")).toBeTruthy();
    expect(screen.getByText("Acme renewal")).toBeTruthy();
    expect(screen.queryByText("Globex pilot")).toBeNull();
    // sender context reaches the server, as whitelisted scalars only
    const sender = backend.queries().find((q) => q.body?.source === "sender");
    expect(ctxOf(sender!)).toEqual({
      folder: "INBOX",
      uid: 42,
      uid_validity: 7,
      from_email: "bob@acme.com",
      from_name: "Bob",
      subject: "Renewal quote",
    });
    expect(backend.queries().every((q) => q.status === 200)).toBe(true);
  });

  it("shows the empty state for an unknown sender", async () => {
    installSlots();
    sidebar("nobody@x.test");
    expect(await screen.findByText("Sender is not in CRM")).toBeTruthy();
    expect(
      screen.getByText(
        "Use the toolbar action to create a deal from this mail.",
      ),
    ).toBeTruthy();
    expect(await screen.findByText("No deals")).toBeTruthy();
    expectCleanRender();
  });

  it("shows the empty state (never everyone) when no sender is known", async () => {
    installSlots();
    sidebar(undefined);
    expect(await screen.findByText("Sender is not in CRM")).toBeTruthy();
    expect(screen.queryByText("Bob")).toBeNull();
    expect(screen.queryByText("Acme renewal")).toBeNull();
  });

  it("Chinese sidebar text follows the UI language", async () => {
    state.language = "zh-CN";
    installSlots();
    sidebar("nobody@x.test");
    expect(await screen.findByText("发件人不在 CRM 中")).toBeTruthy();
    expect(screen.getByText("该联系人的商机")).toBeTruthy();
  });

  it("toolbar buttons carry the manifest titles, not internal ids", async () => {
    installSlots();
    render(
      <Providers>
        <WorkspaceUIActions
          point="mail.message.toolbar"
          context={mail("bob@acme.com")}
        />
      </Providers>,
    );
    // Titles are the manifest's literal (bilingual) view titles.
    expect(
      await screen.findByRole("button", {
        name: "从邮件创建商机 / Deal from mail",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "从邮件创建客户 / Customer from mail",
      }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^view-/ })).toBeNull();
  });

  it("creating a deal from the toolbar form links the source mail", async () => {
    installSlots();
    const { from_email, from_name, subject, ...base } = mail(
      "bob@acme.com",
    ) as Record<string, unknown>;
    render(
      <Providers>
        <WorkspaceUIActions
          point="mail.message.toolbar"
          context={base}
          viewContext={{ from_email, from_name, subject }}
        />
      </Providers>,
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "从邮件创建商机 / Deal from mail",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    // the title and customer are prefilled from the mail
    const title = (await within(dialog).findByLabelText(
      /Deal title/,
    )) as HTMLInputElement;
    expect(title.value).toBe("Renewal quote");
    expect(
      (within(dialog).getByLabelText(/Customer/) as HTMLInputElement).value,
    ).toBe("Bob");
    fireEvent.click(within(dialog).getByTestId("dsl-form-submit-mail_deal"));
    await waitFor(() => expect(backend.writes).toHaveLength(1));
    const write = backend.writes[0];
    expect(write).toMatchObject({
      mode: "create",
      collection: "deals",
      data: {
        title: "Renewal quote",
        stage: "lead",
        contact_email: "bob@acme.com",
        source_folder: "INBOX",
        source_uid: 42,
        source_uid_validity: 7,
      },
    });
    expect(write.path).toBe("/root/on_submit/0");
    expect(backend.actions()[0].body).toMatchObject({ view: "deal_from_mail" });
    expect(ctxOf(backend.actions()[0])).toMatchObject({
      folder: "INBOX",
      uid: 42,
      from_email: "bob@acme.com",
    });
    // saved: the host dialog closes, so the mail cannot be turned into a second deal by accident
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await act(async () => undefined);
    expect(backend.writes).toHaveLength(1);
  });

  it("the sidebar card follows the open mail (sender changes -> new contact)", async () => {
    installSlots();
    const view = (from: string, name: string) => {
      const {
        from_email,
        from_name: _ignored,
        subject,
        ...base
      } = mail(from) as Record<string, unknown>;
      return (
        <Providers>
          <WorkspaceUIActions
            point="mail.reading.sidebar"
            context={base}
            viewContext={{ from_email, from_name: name, subject }}
          />
        </Providers>
      );
    };
    const { rerender } = render(view("bob@acme.com", "Bob"));
    expect(await screen.findByText("Acme renewal")).toBeTruthy();
    await settled();
    rerender(view("nobody@x.test", "Nobody"));
    expect(await screen.findByText("Sender is not in CRM")).toBeTruthy();
    expect(screen.queryByText("Acme renewal")).toBeNull();
    expectCleanRender();
  });

  it("contacts.card renders in the contact pane by contact email", async () => {
    installSlots();
    render(
      <Providers>
        <WorkspaceUIActions
          point="contacts.card"
          display="panel"
          context={{
            contact_id: "7",
            email: "bob@acme.com",
            display_name: "Bob",
          }}
        />
      </Providers>,
    );
    expect(await screen.findByText("Bob")).toBeTruthy();
    expect(await screen.findByText("Acme renewal")).toBeTruthy();
    // a panel view is the content itself: no second "open" button next to it
    expect(
      screen.queryByRole("button", { name: /Contact card|联系人/ }),
    ).toBeNull();
    expect(ctxOf(backend.queries()[0])).toEqual({
      contact_id: "7",
      email: "bob@acme.com",
      display_name: "Bob",
    });
  });
});

// ---- 6. approve dialog -------------------------------------------------------

describe("6. approve dialog", () => {
  function record(): DeclarativeAppRecord {
    return {
      id: "local.crm",
      version: "1.0.0",
      manifest: {
        id: "local.crm",
        name: manifest.name,
        version: "1.0.0",
        collections: manifest.collections,
      },
      approved_by_operator: false,
      enabled: false,
      status: "pending_approval",
    } as DeclarativeAppRecord;
  }

  // GET /declarative-apps/{id}: `pending_permissions` is the manifest's PermissionSnapshot().
  const detail = (added: string[] = []): DeclarativeAppDetail =>
    ({
      plugin: {
        ...record(),
        permission_diff: added.length
          ? { added_delegated_scopes: added }
          : undefined,
      },
      unsigned: true,
      pending_digest: CRM_DIGEST,
      pending_version: "1.0.0",
      pending_permissions: {
        scopes: [
          "collections:read",
          "collections:write",
          "workspace.tasks:write",
        ],
        delegated_scopes: [
          "collections:read",
          "collections:write",
          "workspace.tasks:write",
        ],
        host_capabilities: [
          "core:collections@1",
          "core:jobs@1",
          "core:workspace@1",
        ],
        collections: ["contacts", "customers", "deals"],
        declarative_ops: [
          "op:add_customer:collection.insert:customers",
          "op:delete_deal:collection.delete:deals",
          "reminder:deal_followup:deals.next_followup",
          "view:pipeline:deals:update",
        ],
      },
    }) as DeclarativeAppDetail;

  function installAdmin(body: DeclarativeAppDetail) {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: RequestInfo | URL) => {
        if (String(url) !== "/api/open/v1/declarative-apps/local.crm") {
          return new Response("{}", { status: 404 });
        }
        return new Response(JSON.stringify(body), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }),
    );
  }

  function open(onConfirm = vi.fn()) {
    render(
      <Providers>
        <ApproveDialog
          app={record()}
          busy={false}
          onCancel={vi.fn()}
          onConfirm={onConfirm}
        />
      </Providers>,
    );
    return onConfirm;
  }

  it("marks the app 自建（未签名） and lists what the pending version asks for", async () => {
    state.language = "zh-CN";
    installAdmin(detail());
    const onConfirm = open();
    const dialog = await screen.findByTestId("declarative-approve");
    expect(await within(dialog).findByText("自建（未签名）")).toBeTruthy();
    expect(
      within(dialog).getByText(`摘要: ${CRM_DIGEST}`, { exact: false }),
    ).toBeTruthy();
    const perms = within(dialog).getByTestId("declarative-permissions");
    for (const text of [
      "数据集合",
      "contacts",
      "customers",
      "deals",
      "委托权限范围",
      "workspace.tasks:write",
      "白名单操作与提醒",
      "reminder:deal_followup:deals.next_followup",
      "宿主能力",
      "core:jobs@1",
    ]) {
      expect(within(perms).getAllByText(text).length).toBeGreaterThan(0);
    }
    fireEvent.click(within(dialog).getByTestId("declarative-approve-confirm"));
    expect(onConfirm).toHaveBeenCalledWith(
      expect.objectContaining({ id: "local.crm" }),
      CRM_DIGEST,
    );
  });

  it("highlights only the permissions the upgrade adds (pending diff)", async () => {
    installAdmin(detail(["workspace.tasks:write"]));
    open();
    const perms = await screen.findByTestId("declarative-permissions");
    const added = within(perms).getAllByTitle(
      catalogues.en["declarative_app.perm.new"],
    );
    expect(added.map((b) => b.textContent)).toEqual(["workspace.tasks:write"]);
    // and unchanged ones are not flagged
    expect(
      within(perms).getAllByText("collections:read")[0].getAttribute("title"),
    ).toBeNull();
  });

  it("cannot be confirmed until the pending digest is known", async () => {
    installAdmin({ ...detail(), pending_digest: undefined });
    const onConfirm = open();
    const dialog = await screen.findByTestId("declarative-approve");
    await within(dialog).findByTestId("declarative-permissions");
    const confirm = within(dialog).getByTestId("declarative-approve-confirm");
    expect((confirm as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(confirm);
    expect(onConfirm).not.toHaveBeenCalled();
  });
});

// ---- 7. destructive actions: 428 -> confirm -> retry ---------------------------

describe("7. delete asks twice: the button's own prompt, then the server's 428", () => {
  async function openDeal() {
    renderPage("deals");
    await settled();
    fireEvent.click(screen.getByText("Acme renewal"));
    return screen.findByTestId("dsl-dialog");
  }

  /** The Radix dialog (portal) that contains `text`. */
  async function dialogWith(text: string): Promise<HTMLElement> {
    const el = await screen.findByText(text);
    return el.closest('[role="dialog"]') as HTMLElement;
  }

  async function startDelete(dialog: HTMLElement) {
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Delete deal" }),
    );
    // the author's confirm text from the manifest
    const ask = await dialogWith("Delete this deal?");
    expect(within(ask).getByText("This cannot be undone.")).toBeTruthy();
    fireEvent.click(
      within(ask).getByRole("button", {
        name: catalogues.en["action.confirm"],
      }),
    );
  }

  async function coreConfirm(label: "dsl.confirm.ok" | "dsl.confirm.cancel") {
    const ask = await dialogWith(catalogues.en["dsl.confirm.title"]);
    // ConfirmDialog settles its own pending state asynchronously
    await act(async () => {
      fireEvent.click(
        within(ask).getByRole("button", { name: catalogues.en[label] }),
      );
    });
  }

  it("retries with confirmed=true and the same request id after the core confirmation", async () => {
    const dialog = await openDeal();
    await startDelete(dialog);
    // 428 arrives; the core asks again
    await dialogWith(catalogues.en["dsl.confirm.title"]);
    expect(backend.actions()).toHaveLength(1);
    expect(backend.actions()[0].status).toBe(428);
    expect(backend.actions()[0].body).not.toHaveProperty("confirmed");
    expect(backend.writes).toHaveLength(0);

    await coreConfirm("dsl.confirm.ok");
    await waitFor(() => expect(backend.writes).toHaveLength(1));
    const [first, second] = backend.actions();
    expect(second.status).toBe(200);
    expect(second.body).toMatchObject({
      view: "deals",
      path: first.body!.path,
      confirmed: true,
      request_id: first.body!.request_id,
    });
    expect(first.body!.path).toBe(
      "/root/on_row_click/0/content/children/3/on_click/0",
    );
    expect(backend.writes[0]).toMatchObject({ mode: "delete", id: "deal-1" });
    // the deal is gone after the reload
    await waitFor(() =>
      expect(screen.queryByRole("table")?.textContent).not.toContain(
        "Acme renewal",
      ),
    );
    expect(toast.success).toHaveBeenCalledWith("Deal deleted");
    expect(toast.error).not.toHaveBeenCalled();
    // a deleted record's dialog closes instead of staying open on a dead row
    await waitFor(() => expect(screen.queryByTestId("dsl-dialog")).toBeNull());
    await settled();
  });

  it("does not retry when the core confirmation is declined", async () => {
    const dialog = await openDeal();
    await startDelete(dialog);
    await coreConfirm("dsl.confirm.cancel");
    await act(async () => undefined);
    expect(backend.actions()).toHaveLength(1);
    expect(backend.writes).toHaveLength(0);
    expect(backend.data.deals.some((d) => d.id === "deal-1")).toBe(true);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("reports a failure of the confirmed retry", async () => {
    const dialog = await openDeal();
    await startDelete(dialog);
    await dialogWith(catalogues.en["dsl.confirm.title"]);
    backend.failNext.push({ status: 404, code: "RECORD_NOT_FOUND" });
    await coreConfirm("dsl.confirm.ok");
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(backend.writes).toHaveLength(0);
    await act(async () => undefined);
    // a failed delete keeps the dialog open so the user can retry
    expect(screen.getByTestId("dsl-dialog")).toBeTruthy();
  });
});

// ---- 8. reminders in the console preview ---------------------------------------

describe("8. reminders are shown in the console preview", () => {
  function preview(): DeclarativePreview {
    return {
      valid: true,
      issues: [],
      app_id: "local.crm",
      name: manifest.name,
      version: "1.0.0",
      digest: CRM_DIGEST,
      unsigned: true,
      action: "install",
      compatible: true,
      permissions: {
        delegated_scopes: ["collections:read", "collections:write"],
        collections: ["contacts", "customers", "deals"],
        declarative_ops: ["reminder:deal_followup:deals.next_followup"],
      },
      permission_diff: {
        added_collections: ["contacts", "customers", "deals"],
        added_declarative_ops: ["reminder:deal_followup:deals.next_followup"],
      },
      summary: {
        collections: 3,
        views: 9,
        forms: 2,
        operations: 10,
        reminders: 1,
        bytes: 74_553,
      },
    };
  }

  async function dryRun() {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: RequestInfo | URL) => {
        if (String(url) === "/api/open/v1/declarative-apps/preview") {
          return new Response(JSON.stringify({ preview: preview() }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response("{}", { status: 404 });
      }),
    );
    render(
      <Providers>
        <ImportPanel
          canImport
          withStepUp={(run) => run()}
          onImported={vi.fn()}
          errorMessage={(e) => String(e)}
        />
      </Providers>,
    );
    fireEvent.change(screen.getByTestId("declarative-import-text"), {
      target: { value: JSON.stringify(manifest) },
    });
    fireEvent.click(screen.getByTestId("declarative-dry-run"));
    return screen.findByTestId("declarative-dry-run-result");
  }

  it("lists each reminder with its collection, date field, lead time and recipients", async () => {
    const result = await dryRun();
    expect(
      within(result).getByText(catalogues.en["declarative_app.unsigned_badge"]),
    ).toBeTruthy();
    const reminders = await within(result).findByTestId(
      "declarative-reminders",
    );
    expect(within(reminders).getByText("Due reminders (1)")).toBeTruthy();
    expect(within(reminders).getByText("deal_followup")).toBeTruthy();
    expect(
      within(reminders).getByText("1 d before deals.next_followup"),
    ).toBeTruthy();
    expect(
      within(reminders).getByText(
        catalogues.en["declarative_app.reminders.notify_owner"],
      ),
    ).toBeTruthy();
    expect(within(reminders).getByText("deal.followup_due")).toBeTruthy();
    expect(
      within(reminders).getByText(/Deal follow-up due: \{title\}/),
    ).toBeTruthy();
  });

  it("states the reminder count in the summary", async () => {
    const result = await dryRun();
    expect(within(result).getByText(/Reminders: 1/)).toBeTruthy();
  });
});
