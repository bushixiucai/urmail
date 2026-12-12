import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  dealsSource,
  docWith,
  makeHost,
  renderDsl,
  SAMPLE_ROWS,
} from "./test-helpers";

const i18n = vi.hoisted(() => {
  const t = (key: string) => key;
  const value = { t, i18n: { language: "en", resolvedLanguage: "en" } };
  return { useTranslation: () => value };
});
vi.mock("react-i18next", () => i18n);

const text = (value: unknown) => ({ type: "text", value });
const expr = (e: string) => ({ $expr: e });

afterEach(cleanup);

describe("layout primitives", () => {
  it("renders stack / grid / split / card / section children", () => {
    renderDsl(
      docWith({
        type: "stack",
        children: [
          { type: "grid", columns: 2, children: [text("g1"), text("g2")] },
          { type: "split", start: text("left"), end: text("right") },
          {
            type: "card",
            title: "Card title",
            subtitle: "sub",
            children: [text("in card")],
          },
          { type: "section", title: "Sec", children: [text("in section")] },
        ],
      }),
    );
    for (const s of [
      "g1",
      "g2",
      "left",
      "right",
      "Card title",
      "sub",
      "in card",
      "Sec",
      "in section",
    ]) {
      expect(screen.getByText(s)).toBeTruthy();
    }
  });

  it("switches tabs and keeps only the active panel", () => {
    renderDsl(
      docWith(
        {
          type: "tabs",
          state_key: "tab",
          items: [
            { id: "a", label: "Tab A", content: text("panel A") },
            { id: "b", label: "Tab B", content: text("panel B") },
          ],
        },
        { state: { tab: "a" } },
      ),
    );
    expect(screen.getByText("panel A")).toBeTruthy();
    expect(screen.queryByText("panel B")).toBeNull();
    const tabB = screen.getByRole("tab", { name: "Tab B" });
    fireEvent.click(tabB);
    expect(screen.getByText("panel B")).toBeTruthy();
    expect(screen.queryByText("panel A")).toBeNull();
    expect(
      screen.getByRole("tab", { name: "Tab B" }).getAttribute("aria-selected"),
    ).toBe("true");
  });

  it("collapses a collapsible section", () => {
    renderDsl(
      docWith({
        type: "section",
        title: "Overview",
        collapsible: true,
        children: [text("body text")],
      }),
    );
    expect(screen.getByText("body text")).toBeTruthy();
    const toggle = screen.getByRole("button", { name: /dsl\.section/ });
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(toggle);
    expect(screen.queryByText("body text")).toBeNull();
  });

  it("renders card actions as buttons", () => {
    const { host } = renderDsl(
      docWith({
        type: "card",
        title: "C",
        children: [text("x")],
        actions: [
          {
            type: "button",
            label: "Go",
            on_click: [{ type: "notify", message: "clicked" }],
          },
        ],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Go" }));
    expect(host.notify).toHaveBeenCalledWith("clicked", "info");
  });
});

describe("data primitives", () => {
  it("renders a list from a source and runs item actions in the row scope", async () => {
    const { host } = renderDsl(
      docWith(
        {
          type: "list",
          source: "deals",
          item: {
            title: expr("row.title"),
            subtitle: expr("row.stage"),
            on_click: [
              { type: "notify", message: expr("concat('open ', row.id)") },
            ],
          },
        },
        { data: dealsSource },
      ),
    );
    expect(await screen.findByText("Alpha")).toBeTruthy();
    expect(screen.getByText("Beta")).toBeTruthy();
    fireEvent.click(screen.getByText("Beta"));
    await waitFor(() =>
      expect(host.notify).toHaveBeenCalledWith("open r2", "info"),
    );
  });

  it("sends the view, source and state with every query", async () => {
    const { host } = renderDsl(
      docWith(
        { type: "list", source: "deals", item: { title: expr("row.title") } },
        {
          state: { stage: "lead" },
          data: {
            deals: {
              kind: "collection",
              collection: "deals",
              filter: [
                { field: "stage", op: "eq", value: expr("state.stage") },
              ],
            },
          },
        },
      ),
    );
    await screen.findByText("Alpha");
    const req = host.query.mock.calls[0][0];
    expect(req.source).toBe("deals");
    expect(req.state).toMatchObject({ stage: "lead" });
    expect(host.viewId).toBe("main");
  });

  it("shows loading, empty and error states", async () => {
    let reject!: (e: Error) => void;
    const failing = makeHost({
      query: vi.fn(
        () =>
          new Promise((_res, rej) => {
            reject = rej;
          }),
      ),
    });
    const doc = docWith(
      { type: "list", source: "deals", item: { title: expr("row.title") } },
      { data: dealsSource },
    );
    renderDsl(doc, failing);
    expect(screen.getByTestId("dsl-loading")).toBeTruthy();
    reject(new Error("boom"));
    expect(await screen.findByTestId("dsl-source-error")).toBeTruthy();
    cleanup();

    renderDsl(doc, makeHost({ rows: [] }));
    expect(await screen.findByTestId("dsl-empty")).toBeTruthy();
  });

  it("retries a failed source", async () => {
    const query = vi
      .fn()
      .mockRejectedValueOnce(new Error("down"))
      .mockResolvedValue({ items: SAMPLE_ROWS, count: 2, next_cursor: null });
    renderDsl(
      docWith(
        { type: "list", source: "deals", item: { title: expr("row.title") } },
        { data: dealsSource },
      ),
      makeHost({ query }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "dsl.retry" }));
    expect(await screen.findByText("Alpha")).toBeTruthy();
  });

  it("paginates with the server cursor", async () => {
    const query = vi
      .fn()
      .mockResolvedValueOnce({
        items: [SAMPLE_ROWS[0]],
        count: 1,
        next_cursor: "c2",
      })
      .mockResolvedValueOnce({
        items: [SAMPLE_ROWS[1]],
        count: 1,
        next_cursor: null,
      });
    renderDsl(
      docWith(
        { type: "list", source: "deals", item: { title: expr("row.title") } },
        { data: dealsSource },
      ),
      makeHost({ query }),
    );
    await screen.findByText("Alpha");
    fireEvent.click(screen.getByTestId("dsl-load-more-deals"));
    expect(await screen.findByText("Beta")).toBeTruthy();
    expect(query.mock.calls[1][0].cursor).toBe("c2");
    expect(screen.getByText("Alpha")).toBeTruthy();
    expect(screen.queryByTestId("dsl-load-more-deals")).toBeNull();
  });

  it("renders a table with headers, formats and row click dialog", async () => {
    renderDsl(
      docWith(
        {
          type: "table",
          source: "deals",
          columns: [
            { label: "Title", value: expr("row.title") },
            {
              label: "Amount",
              value: expr("row.amount"),
              format: "number",
              align: "end",
            },
          ],
          on_row_click: [
            {
              type: "open_dialog",
              title: expr("row.title"),
              content: text(expr("concat('stage: ', row.stage)")),
            },
          ],
        },
        { data: dealsSource },
      ),
    );
    expect(
      await screen.findByRole("columnheader", { name: "Title" }),
    ).toBeTruthy();
    expect(screen.getByText("120")).toBeTruthy();
    fireEvent.click(screen.getByText("Alpha"));
    const dialog = await screen.findByTestId("dsl-dialog");
    expect(within(dialog).getByText("stage: lead")).toBeTruthy();
  });

  it("renders detail fields for the first row", async () => {
    renderDsl(
      docWith(
        {
          type: "detail",
          source: "one",
          title: expr("row.name"),
          fields: [{ label: "Email", value: expr("row.email") }],
        },
        {
          data: {
            one: {
              kind: "static",
              items: [{ name: "Alice", email: "alice@example.com" }],
            },
          },
        },
      ),
    );
    expect(await screen.findByText("Alice")).toBeTruthy();
    expect(screen.getByText("alice@example.com")).toBeTruthy();
  });

  it("renders a stat from an aggregate value", async () => {
    renderDsl(
      docWith(
        {
          type: "stat",
          label: "Total",
          value: expr("data.deals.count"),
          delta: "up",
          tone: "success",
        },
        { data: dealsSource },
      ),
    );
    const group = await screen.findByRole("group", { name: "Total" });
    await waitFor(() => expect(within(group).getByText("2")).toBeTruthy());
    expect(within(group).getByText("up")).toBeTruthy();
  });

  it.each(["bar", "line", "pie"] as const)(
    "renders a %s chart with an accessible table",
    async (variant) => {
      renderDsl(
        docWith(
          {
            type: "chart",
            variant,
            source: "deals",
            category: expr("row.stage"),
            series: [{ label: "Amount", value: expr("row.amount") }],
          },
          { data: dealsSource },
        ),
      );
      expect(await screen.findByTestId("dsl-chart-svg")).toBeTruthy();
      const table = screen.getByTestId("dsl-chart-table");
      expect(within(table).getByText("lead")).toBeTruthy();
      expect(within(table).getByText("won")).toBeTruthy();
    },
  );

  it("renders timeline items", async () => {
    renderDsl(
      docWith(
        {
          type: "timeline",
          source: "events",
          item: {
            time: expr("row.at"),
            title: expr("row.what"),
            body: expr("row.note"),
          },
        },
        {
          data: {
            events: {
              kind: "static",
              items: [
                { id: "e1", at: "2026-12-01", what: "Phone", note: "Called" },
              ],
            },
          },
        },
      ),
    );
    expect(await screen.findByText("Phone")).toBeTruthy();
    expect(screen.getByText("Called")).toBeTruthy();
  });
});

describe("board", () => {
  const board = (extra: Record<string, unknown> = {}) =>
    docWith(
      {
        type: "board",
        source: "deals",
        group_by: "stage",
        columns: [
          { value: "lead", label: "Lead" },
          { value: "won", label: "Won" },
        ],
        card: { title: expr("row.title") },
        on_move: [
          {
            type: "submit_form",
            target: {
              kind: "collection",
              collection: "deals",
              mode: "update",
              id: expr("input.id"),
            },
            values: { stage: expr("input.to") },
          },
        ],
        ...extra,
      },
      { data: dealsSource },
    );

  it("places cards in their columns", async () => {
    renderDsl(board());
    await screen.findByText("Alpha");
    expect(
      within(screen.getByTestId("dsl-board-column-0")).getByText("Alpha"),
    ).toBeTruthy();
    expect(
      within(screen.getByTestId("dsl-board-column-1")).getByText("Beta"),
    ).toBeTruthy();
  });

  it("drags a card to another column and reports the move through submit_form", async () => {
    const { host } = renderDsl(board());
    const card = await screen.findByTestId("dsl-board-card-r1");
    const store = new Map<string, string>();
    const dataTransfer = {
      setData: (k: string, v: string) => store.set(k, v),
      getData: (k: string) => store.get(k) ?? "",
      effectAllowed: "",
    };
    fireEvent.dragStart(card, { dataTransfer });
    fireEvent.dragOver(screen.getByTestId("dsl-board-column-1"), {
      dataTransfer,
    });
    fireEvent.drop(screen.getByTestId("dsl-board-column-1"), { dataTransfer });
    await waitFor(() => expect(host.submitForm).toHaveBeenCalledTimes(1));
    const req = host.submitForm.mock.calls[0][0];
    expect(req.path).toBe("/root/on_move/0");
    expect(req.input).toEqual({ id: "r1", to: "won" });
    expect(req.row).toMatchObject({ id: "r1", stage: "lead" });
    expect(typeof req.requestId).toBe("string");
    // The card moved optimistically.
    expect(
      within(screen.getByTestId("dsl-board-column-1")).getByText("Alpha"),
    ).toBeTruthy();
  });

  it("moves a card with the keyboard-accessible select", async () => {
    const { host } = renderDsl(board());
    await screen.findByText("Alpha");
    const select = screen.getByRole("combobox", {
      name: /dsl\.board\.move_to: Alpha/,
    });
    fireEvent.change(select, { target: { value: JSON.stringify("won") } });
    await waitFor(() => expect(host.submitForm).toHaveBeenCalled());
    expect(host.submitForm.mock.calls[0][0].input).toEqual({
      id: "r1",
      to: "won",
    });
  });

  it("rolls the card back when the move fails", async () => {
    const host = makeHost({
      submitForm: vi.fn(async () => {
        throw Object.assign(new Error("denied"), { code: "SCOPE_DENIED" });
      }),
    });
    renderDsl(board(), host);
    await screen.findByText("Alpha");
    fireEvent.change(screen.getByRole("combobox", { name: /move_to: Alpha/ }), {
      target: { value: JSON.stringify("won") },
    });
    await waitFor(() => expect(host.notify).toHaveBeenCalled());
    expect(host.notify.mock.calls[0][1]).toBe("danger");
    await waitFor(() =>
      expect(
        within(screen.getByTestId("dsl-board-column-0")).getByText("Alpha"),
      ).toBeTruthy(),
    );
  });
});

describe("form", () => {
  const field = (name: string, type: string, extra = {}) => ({
    name,
    type,
    label: `L-${name}`,
    ...extra,
  });
  const formDoc = (fields: unknown[], extra: Record<string, unknown> = {}) =>
    docWith({
      type: "form",
      id: "f1",
      fields,
      submit_label: "Save",
      on_submit: [
        {
          type: "submit_form",
          form: "f1",
          target: { kind: "collection", collection: "deals", mode: "create" },
          then: [{ type: "notify", message: "saved", tone: "success" }],
        },
      ],
      ...extra,
    });

  it("renders all twelve field types", () => {
    renderDsl(
      formDoc([
        field("title", "text"),
        field("note", "textarea"),
        field("amount", "number"),
        field("stage", "select", {
          options: [{ value: "lead", label: "Lead" }],
        }),
        field("tags", "multiselect", {
          options: [{ value: "a", label: "A" }],
        }),
        field("due", "date"),
        field("at", "datetime"),
        field("done", "checkbox"),
        field("owner", "member"),
        field("contact", "contact"),
        field("mail", "mail_ref"),
        field("body", "markdown"),
      ]),
    );
    const form = document.querySelector('[data-dsl="form"]') as HTMLElement;
    expect(form.querySelectorAll("[data-field]").length).toBe(12);
    expect(screen.getByLabelText("L-title")).toBeTruthy();
    expect(screen.getByLabelText("L-amount").getAttribute("type")).toBe(
      "number",
    );
    expect(screen.getByLabelText("L-due").getAttribute("type")).toBe("date");
    expect(screen.getByLabelText("L-at").getAttribute("type")).toBe(
      "datetime-local",
    );
    expect(screen.getByLabelText("L-done").getAttribute("type")).toBe(
      "checkbox",
    );
    expect(screen.getByRole("combobox", { name: "L-stage" })).toBeTruthy();
  });

  it("blocks submission and reports every invalid field", async () => {
    const { host } = renderDsl(
      formDoc([
        field("title", "text", { required: true }),
        field("amount", "number", { min: 1, max: 10 }),
        field("owner", "member"),
      ]),
    );
    fireEvent.change(screen.getByLabelText(/L-amount/), {
      target: { value: "50" },
    });
    fireEvent.change(screen.getByLabelText(/L-owner/), {
      target: { value: "nope" },
    });
    fireEvent.click(screen.getByTestId("dsl-form-submit-f1"));
    const alerts = await screen.findAllByRole("alert");
    expect(alerts.map((a) => a.textContent)).toEqual(
      expect.arrayContaining([
        "dsl.form.required",
        "dsl.form.max",
        "dsl.form.invalid_email",
      ]),
    );
    expect(host.submitForm).not.toHaveBeenCalled();
    expect(screen.getByLabelText(/L-title/).getAttribute("aria-invalid")).toBe(
      "true",
    );
  });

  it("submits typed values with the action's JSON pointer", async () => {
    const { host } = renderDsl(
      formDoc([
        field("title", "text", { required: true }),
        field("amount", "number"),
        field("done", "checkbox"),
        field("stage", "select", {
          options: [
            { value: "lead", label: "Lead" },
            { value: "won", label: "Won" },
          ],
        }),
        field("tags", "multiselect", {
          options: [
            { value: "a", label: "A" },
            { value: "b", label: "B" },
          ],
        }),
      ]),
    );
    fireEvent.change(screen.getByLabelText(/L-title/), {
      target: { value: "Deal" },
    });
    fireEvent.change(screen.getByLabelText(/L-amount/), {
      target: { value: "12.5" },
    });
    fireEvent.click(screen.getByLabelText("L-done"));
    fireEvent.change(screen.getByRole("combobox", { name: "L-stage" }), {
      target: { value: "1" },
    });
    fireEvent.click(screen.getByLabelText("B"));
    fireEvent.click(screen.getByTestId("dsl-form-submit-f1"));
    await waitFor(() => expect(host.submitForm).toHaveBeenCalledTimes(1));
    const req = host.submitForm.mock.calls[0][0];
    expect(req.path).toBe("/root/on_submit/0");
    expect(req.form).toBe("f1");
    expect(req.input).toEqual({
      title: "Deal",
      amount: 12.5,
      done: true,
      stage: "won",
      tags: ["b"],
    });
    // The `then` chain runs after a successful write.
    await waitFor(() =>
      expect(host.notify).toHaveBeenCalledWith("saved", "success"),
    );
  });

  it("asks for confirmation on CONFIRMATION_REQUIRED and retries with the same request id", async () => {
    const submitForm = vi
      .fn()
      .mockRejectedValueOnce(
        Object.assign(new Error("confirm"), { code: "CONFIRMATION_REQUIRED" }),
      )
      .mockResolvedValue(undefined);
    renderDsl(formDoc([field("title", "text")]), makeHost({ submitForm }));
    fireEvent.click(screen.getByTestId("dsl-form-submit-f1"));
    fireEvent.click(
      await screen.findByRole("button", { name: "dsl.confirm.ok" }),
    );
    await waitFor(() => expect(submitForm).toHaveBeenCalledTimes(2));
    const [first, second] = submitForm.mock.calls.map((c) => c[0]);
    expect(first.confirmed).toBeUndefined();
    expect(second.confirmed).toBe(true);
    expect(second.requestId).toBe(first.requestId);
  });

  it("does not retry when the confirmation is declined", async () => {
    const submitForm = vi
      .fn()
      .mockRejectedValue(
        Object.assign(new Error("confirm"), { code: "CONFIRMATION_REQUIRED" }),
      );
    renderDsl(formDoc([field("title", "text")]), makeHost({ submitForm }));
    fireEvent.click(screen.getByTestId("dsl-form-submit-f1"));
    fireEvent.click(
      await screen.findByRole("button", { name: "dsl.confirm.cancel" }),
    );
    await waitFor(() =>
      expect(screen.queryByText("dsl.confirm.title")).toBeNull(),
    );
    expect(submitForm).toHaveBeenCalledTimes(1);
  });
});

describe("content primitives", () => {
  it("renders text, badge, alert, divider and empty", () => {
    renderDsl(
      docWith({
        type: "stack",
        children: [
          { type: "text", value: "Hello", variant: "title" },
          { type: "badge", text: "New", tone: "success" },
          {
            type: "alert",
            title: "Heads up",
            text: "Careful",
            tone: "warning",
          },
          { type: "divider" },
          { type: "empty", title: "Nothing", description: "Come back later" },
        ],
      }),
    );
    expect(screen.getByRole("heading", { name: "Hello" })).toBeTruthy();
    expect(screen.getByText("New")).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toContain("Careful");
    expect(document.querySelector("hr")).toBeTruthy();
    expect(screen.getByText("Nothing")).toBeTruthy();
  });

  it("renders markdown through the strict sanitizing renderer", () => {
    renderDsl(
      docWith({
        type: "markdown",
        sanitized: true,
        value: "# Title\n\n**bold** and `code`\n\n- one\n- two",
      }),
    );
    expect(screen.getByRole("heading", { name: "Title" })).toBeTruthy();
    expect(screen.getByText("bold").tagName).toBe("STRONG");
    expect(screen.getByText("one")).toBeTruthy();
  });

  it("navigates for in-app links and confirms before leaving for external ones", () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const { host } = renderDsl(
      docWith({
        type: "stack",
        children: [
          { type: "link", label: "Inside", url: "/apps/crm" },
          {
            type: "link",
            label: "Outside",
            url: "https://example.com/x?a=1",
            external: true,
          },
        ],
      }),
    );
    fireEvent.click(screen.getByRole("link", { name: "Inside" }));
    expect(host.navigate).toHaveBeenCalledWith("/apps/crm");

    fireEvent.click(screen.getByRole("link", { name: /Outside/ }));
    expect(open).not.toHaveBeenCalled();
    expect(screen.getByTestId("dsl-external-url").textContent).toBe(
      "https://example.com/x?a=1",
    );
    fireEvent.click(screen.getByTestId("dsl-external-continue"));
    expect(open).toHaveBeenCalledWith(
      "https://example.com/x?a=1",
      "_blank",
      "noopener,noreferrer",
    );
    open.mockRestore();
  });

  it("renders an approved image through a blob URL only", async () => {
    const host = makeHost({
      resolveImage: vi.fn(async () => "blob:http://localhost/abc"),
    });
    renderDsl(
      docWith({
        type: "image",
        alt: "Logo",
        src: { kind: "resource", id: "icons.crm" },
      }),
      host,
    );
    await waitFor(() =>
      expect(
        screen.getByRole("img", { name: "Logo" }).getAttribute("src"),
      ).toBe("blob:http://localhost/abc"),
    );
    expect(host.resolveImage.mock.calls[0][0]).toEqual({
      kind: "resource",
      id: "icons.crm",
    });
  });
});

describe("actions", () => {
  it("runs a button's action chain in order", async () => {
    const { host } = renderDsl(
      docWith(
        {
          type: "stack",
          children: [
            {
              type: "button",
              label: "Run",
              on_click: [
                { type: "set_state", key: "n", value: "seven" },
                { type: "notify", message: expr("state.n") },
                { type: "navigate", to: "/apps/crm/deals" },
                {
                  type: "open_composer",
                  to: "a@example.com",
                  subject: "Hi",
                  body: "Draft",
                },
              ],
            },
          ],
        },
        { state: { n: "zero" } },
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Run" }));
    await waitFor(() => expect(host.openComposer).toHaveBeenCalled());
    expect(host.notify).toHaveBeenCalledWith("seven", "info");
    expect(host.navigate).toHaveBeenCalledWith("/apps/crm/deals");
    expect(host.openComposer).toHaveBeenCalledWith({
      to: "a@example.com",
      subject: "Hi",
      body: "Draft",
    });
  });

  it("opens a dialog with the declared content", async () => {
    renderDsl(
      docWith({
        type: "button",
        label: "Open",
        on_click: [
          {
            type: "open_dialog",
            title: "Dialog T",
            content: text("dialog body"),
          },
        ],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    const dialog = await screen.findByTestId("dsl-dialog");
    expect(within(dialog).getByText("dialog body")).toBeTruthy();
  });

  it("invokes declared targets through the host with the action pointer", async () => {
    const { host } = renderDsl(
      docWith({
        type: "button",
        label: "Sync",
        on_click: [
          {
            type: "invoke",
            target: "ui_action",
            name: "sync_now",
            params: { id: expr("user.email") },
          },
        ],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Sync" }));
    await waitFor(() => expect(host.invoke).toHaveBeenCalled());
    expect(host.invoke).toHaveBeenCalledWith({
      target: "ui_action",
      name: "sync_now",
      params: { id: "me@example.com" },
      path: "/root/on_click/0",
    });
  });

  it("stops the chain and reports an error when an action fails", async () => {
    const host = makeHost({
      invoke: vi.fn(async () => {
        throw Object.assign(new Error("x"), { code: "UNSUPPORTED_ACTION" });
      }),
    });
    renderDsl(
      docWith({
        type: "button",
        label: "Sync",
        on_click: [
          { type: "invoke", target: "export", name: "recalc" },
          { type: "notify", message: "never" },
        ],
      }),
      host,
    );
    fireEvent.click(screen.getByRole("button", { name: "Sync" }));
    await waitFor(() => expect(host.notify).toHaveBeenCalledTimes(1));
    expect(host.notify.mock.calls[0][1]).toBe("danger");
    expect(host.notify).not.toHaveBeenCalledWith("never", expect.anything());
  });

  it("opens a menu, runs the chosen item and closes with Escape", async () => {
    const { host } = renderDsl(
      docWith({
        type: "menu",
        label: "More",
        items: [
          { label: "Ping", on_click: [{ type: "notify", message: "pong" }] },
          { label: "Other", on_click: [{ type: "notify", message: "no" }] },
        ],
      }),
    );
    const trigger = screen.getByRole("button", { name: /More/ });
    expect(trigger.getAttribute("aria-haspopup")).toBe("menu");
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Ping" }));
    await waitFor(() =>
      expect(host.notify).toHaveBeenCalledWith("pong", "info"),
    );
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /More/ }));
    expect(await screen.findByRole("menu")).toBeTruthy();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  });
});
