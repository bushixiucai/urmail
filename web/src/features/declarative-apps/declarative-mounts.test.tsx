import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import {
  WorkspaceThemeContext,
  type WorkspaceThemeContextValue,
} from "@/features/workspace/workspace-theme-context";
import { WorkspaceActionPanel } from "@/features/workspace/ui-actions";
import { WorkspaceAppsPage } from "@/features/workspace/apps/workspace-apps-page";
import { DeclarativeAppContent } from "./declarative-app-content";
import { toWorkspaceRoute } from "./declarative-view";
import { createMemberHost } from "./member-host";
import { useDeclarativeWidgets } from "./use-declarative-widgets";
import type { DeclarativeViewsResponse } from "./types";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
  getMailboxAddress: vi.fn(() => "alice@acme.test"),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarning: vi.fn(),
}));

vi.mock("react-i18next", () => {
  const t = (key: string, opts?: Record<string, unknown>) =>
    (opts?.defaultValue as string | undefined) ?? key;
  const value = { t, i18n: { language: "en", resolvedLanguage: "en" } };
  return { useTranslation: () => value };
});

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: mocks.getMailboxAddress,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: mocks.toastSuccess,
    error: mocks.toastError,
    warning: mocks.toastWarning,
  }),
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    `generic:${(err as { code?: string }).code ?? "unknown"}`,
}));

const expr = (e: string) => ({ $expr: e });

const LIST_VIEW = {
  dsl: 1,
  data: { deals: { kind: "collection", collection: "deals", limit: 20 } },
  root: {
    type: "stack",
    children: [
      {
        type: "list",
        source: "deals",
        item: { title: expr("row.title") },
      },
      {
        type: "button",
        label: "Archive all",
        on_click: [
          {
            type: "submit_form",
            target: {
              kind: "collection",
              collection: "deals",
              mode: "delete",
              id: "x",
            },
            values: { stage: "archived" },
          },
        ],
      },
    ],
  },
};

const STATS_VIEW = {
  dsl: 1,
  root: { type: "text", value: "stats view body" },
};

const RESPONSE: DeclarativeViewsResponse = {
  app: {
    id: "local.crm",
    name: "Mini CRM",
    version: "1.0.0",
    publisher: "local",
    unsigned: true,
  },
  views: [
    { id: "main", title: "Deals", dsl: LIST_VIEW },
    { id: "stats", title: "Stats", dsl: STATS_VIEW },
  ],
  nav: [
    { id: "n2", label: "Stats", view: "stats", order: 2 },
    { id: "n1", label: "Deals", view: "main", order: 1 },
  ],
  dashboard_widgets: [
    { id: "w1", title: "Open deals", view: "stats", size: "1x1" },
  ],
  granted: { read: true, write: true },
};

const APPS = {
  apps: [
    {
      plugin_id: "local.crm",
      name: "Mini CRM",
      // Exactly what GET /api/v1/mailbox/workspace/apps returns for local.* apps.
      render_mode: "declarative",
      unsigned: true,
      connected: true,
    },
    { plugin_id: "plain-app", name: "Plain", connected: true, entry: "i.html" },
  ],
};

function route(url: string, body?: unknown) {
  return mocks.mailboxRequest.mock.calls.filter(
    (c) => c[0] === url && (body === undefined || c[1]?.method === "POST"),
  );
}

function setup(safeMode = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const theme = {
    reloadThemeBootstrap: () => {},
    safeMode: { active: safeMode },
  } satisfies WorkspaceThemeContextValue;
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>
      <WorkspaceThemeContext.Provider value={theme}>
        <MemoryRouter initialEntries={["/workspace/apps/local.crm/main"]}>
          {children}
        </MemoryRouter>
      </WorkspaceThemeContext.Provider>
    </QueryClientProvider>
  );
  return { qc, wrapper };
}

describe("declarative app mounts", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.mailboxRequest.mockImplementation(
      async (url: string, init?: { method?: string; body?: unknown }) => {
        if (url === "/api/v1/mailbox/workspace/apps") return APPS;
        if (url === "/api/v1/mailbox/apps/local.crm/views") return RESPONSE;
        if (url === "/api/v1/mailbox/apps/local.crm/query") {
          return {
            items: [
              { id: "d1", title: "Acme renewal" },
              { id: "d2", title: "Globex pilot" },
            ],
            count: 2,
          };
        }
        if (url === "/api/v1/mailbox/apps/local.crm/actions") {
          return { effect: "record" };
        }
        void init;
        return {};
      },
    );
  });
  afterEach(cleanup);

  describe("app.nav page (/workspace/apps/:id/:view)", () => {
    function renderPage(entry = "/workspace/apps/local.crm/main") {
      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      return render(
        <QueryClientProvider client={qc}>
          <MemoryRouter initialEntries={[entry]}>
            <Routes>
              <Route
                path="/workspace/apps/:pluginId"
                element={<WorkspaceAppsPage />}
              />
              <Route
                path="/workspace/apps/:pluginId/:view"
                element={<WorkspaceAppsPage />}
              />
            </Routes>
          </MemoryRouter>
        </QueryClientProvider>,
      );
    }

    it("renders the DSL view through the M2-B runtime endpoints instead of an iframe", async () => {
      const { container } = renderPage();
      expect(await screen.findByText("Acme renewal")).toBeTruthy();
      expect(screen.getByText("Globex pilot")).toBeTruthy();
      expect(container.querySelector("iframe")).toBeNull();
      expect(screen.getByTestId("declarative-unsigned-badge")).toBeTruthy();

      const [, init] = route("/api/v1/mailbox/apps/local.crm/query", true)[0];
      expect(init.method).toBe("POST");
      expect(init.body).toMatchObject({ view: "main", source: "deals" });
    });

    it("builds the view switcher from the nav declaration in order", async () => {
      renderPage();
      await screen.findByText("Acme renewal");
      const nav = screen.getByRole("navigation", {
        name: "declarative_app.nav_label",
      });
      const links = within(nav).getAllByRole("link");
      expect(links.map((l) => l.textContent)).toEqual(["Deals", "Stats"]);
      expect(links[0].getAttribute("aria-current")).toBe("page");
      expect(links[1].getAttribute("href")).toBe(
        "/workspace/apps/local.crm/stats",
      );
    });

    it("switches views through the nav", async () => {
      renderPage();
      await screen.findByText("Acme renewal");
      fireEvent.click(screen.getByRole("link", { name: "Stats" }));
      expect(await screen.findByText("stats view body")).toBeTruthy();
      expect(screen.queryByText("Acme renewal")).toBeNull();
    });

    it("opens the first nav view when no view is in the URL", async () => {
      renderPage("/workspace/apps/local.crm");
      expect(await screen.findByText("Acme renewal")).toBeTruthy();
    });

    it("still loads an iframe app the old way", async () => {
      const { container } = renderPage("/workspace/apps/plain-app");
      await waitFor(() =>
        expect(container.querySelector("iframe, [data-testid]")).toBeTruthy(),
      );
      expect(route("/api/v1/mailbox/apps/plain-app/views").length).toBe(0);
    });

    it("sends write actions by JSON pointer and retries a confirmed delete with the same request id", async () => {
      let first = true;
      mocks.mailboxRequest.mockImplementation(async (url: string) => {
        if (url === "/api/v1/mailbox/workspace/apps") return APPS;
        if (url === "/api/v1/mailbox/apps/local.crm/views") return RESPONSE;
        if (url === "/api/v1/mailbox/apps/local.crm/query") {
          return { items: [{ id: "d1", title: "Acme renewal" }], count: 1 };
        }
        if (url === "/api/v1/mailbox/apps/local.crm/actions") {
          if (first) {
            first = false;
            throw new ApiRequestError(428, {
              error: { code: "CONFIRMATION_REQUIRED" },
            });
          }
          return { effect: "record" };
        }
        return {};
      });
      renderPage();
      fireEvent.click(
        await screen.findByRole("button", { name: "Archive all" }),
      );
      fireEvent.click(
        await screen.findByRole("button", { name: "dsl.confirm.ok" }),
      );
      await waitFor(() =>
        expect(
          route("/api/v1/mailbox/apps/local.crm/actions", true).length,
        ).toBe(2),
      );
      const [a, b] = route("/api/v1/mailbox/apps/local.crm/actions", true).map(
        (c) => c[1].body,
      );
      expect(a).toMatchObject({
        view: "main",
        path: "/root/children/1/on_click/0",
      });
      expect(a.confirmed).toBeUndefined();
      expect(b.confirmed).toBe(true);
      expect(b.request_id).toBe(a.request_id);
      expect(a.request_id).toBeTruthy();
      // Only plain values go out: no document, no expression, no target.
      expect(Object.keys(a).sort()).toEqual(
        ["input", "path", "request_id", "state", "view"].sort(),
      );
    });
  });

  describe("safe mode", () => {
    it("loads nothing and renders nothing for a declarative app", async () => {
      const { wrapper } = setup(true);
      const { container } = render(
        <DeclarativeAppContent appId="local.crm" viewId="main" />,
        { wrapper },
      );
      await new Promise((r) => setTimeout(r, 30));
      expect(route("/api/v1/mailbox/apps/local.crm/views").length).toBe(0);
      expect(container.querySelector("[data-dsl]")).toBeNull();
    });

    it("contributes no home widgets", async () => {
      const { wrapper } = setup(true);
      const { result } = renderHook(
        () => useDeclarativeWidgets("alice@acme.test"),
        { wrapper },
      );
      await new Promise((r) => setTimeout(r, 30));
      expect(result.current).toEqual([]);
      expect(mocks.mailboxRequest).not.toHaveBeenCalled();
    });
  });

  describe("dashboard.widget", () => {
    it("turns declared widgets of enabled declarative apps into home widgets", async () => {
      const { wrapper } = setup();
      const { result } = renderHook(
        () => useDeclarativeWidgets("alice@acme.test"),
        { wrapper },
      );
      await waitFor(() => expect(result.current.length).toBe(1));
      const widget = result.current[0];
      expect(widget.id).toBe("declarative:local.crm/w1");
      expect(widget.titleFallback).toBe("Open deals");
      expect(widget.defaultSize).toBe("1x1");
      // Plain (iframe) apps never go through the declarative views API.
      expect(route("/api/v1/mailbox/apps/plain-app/views").length).toBe(0);

      render(<>{widget.render({ size: "1x1", config: {} })}</>, { wrapper });
      expect(await screen.findByText("stats view body")).toBeTruthy();
    });
  });

  describe("ui.action panel", () => {
    it("renders a DSL view for an action that declares one, inside the router", async () => {
      const { wrapper } = setup();
      const { container } = render(
        <WorkspaceActionPanel
          action={{
            plugin_id: "local.crm",
            id: "panel",
            point: "mail.message.sidebar",
            label_key: "x",
            label: "Panel",
            view: "stats",
          }}
          context={{}}
        />,
        { wrapper },
      );
      expect(await screen.findByText("stats view body")).toBeTruthy();
      expect(container.querySelector("iframe")).toBeNull();
    });
  });
});

describe("member host", () => {
  it("maps the renderer's requests onto the runtime endpoints", async () => {
    mocks.mailboxRequest.mockReset();
    mocks.mailboxRequest.mockResolvedValue({ items: [], count: 0 });
    const host = createMemberHost({
      appId: "local.crm",
      viewId: "main",
      navigate: vi.fn(),
      openComposer: vi.fn(),
      notify: vi.fn(),
    });
    await host.query({
      source: "deals",
      def: { kind: "collection", collection: "deals" },
      state: { q: "x" },
      cursor: "c1",
      limit: 10,
    });
    expect(mocks.mailboxRequest).toHaveBeenLastCalledWith(
      "/api/v1/mailbox/apps/local.crm/query",
      expect.objectContaining({
        method: "POST",
        body: {
          view: "main",
          source: "deals",
          state: { q: "x" },
          cursor: "c1",
          limit: 10,
        },
      }),
    );

    await host.submitForm({
      path: "/root/on_submit/0",
      form: "f",
      input: { title: "t" },
      state: {},
      requestId: "rid",
      confirmed: true,
      action: {
        type: "submit_form",
        form: "f",
        target: { kind: "collection", collection: "deals", mode: "create" },
      },
    });
    expect(mocks.mailboxRequest).toHaveBeenLastCalledWith(
      "/api/v1/mailbox/apps/local.crm/actions",
      expect.objectContaining({
        method: "POST",
        idempotencyKey: "rid",
        body: {
          view: "main",
          path: "/root/on_submit/0",
          state: {},
          input: { title: "t" },
          request_id: "rid",
          confirmed: true,
        },
      }),
    );
  });

  it("refuses invoke: declarative apps have no code", async () => {
    const host = createMemberHost({
      appId: "local.crm",
      viewId: "main",
      navigate: vi.fn(),
      openComposer: vi.fn(),
      notify: vi.fn(),
    });
    await expect(
      host.invoke({ target: "export", name: "x", params: {}, path: "/root" }),
    ).rejects.toMatchObject({ code: "UNSUPPORTED_ACTION" });
  });

  it("only routes DSL navigation into the workspace", () => {
    expect(toWorkspaceRoute("/workspace/mail")).toBe("/workspace/mail");
    expect(toWorkspaceRoute("/apps/local.crm/stats")).toBe(
      "/workspace/apps/local.crm/stats",
    );
    expect(toWorkspaceRoute("/console/plugins")).toBeNull();
    expect(toWorkspaceRoute("//evil.example")).toBeNull();
    expect(toWorkspaceRoute("/workspaceX")).toBeNull();
  });
});
