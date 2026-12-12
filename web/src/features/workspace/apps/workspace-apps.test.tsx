import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import { WorkspaceAppFrame } from "./workspace-app-frame";
import {
  isSettingsOnlyWorkspaceApp,
  WorkspaceAppsPage,
  type WorkspaceAppItem,
} from "./workspace-apps-page";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
  getMailboxAddress: vi.fn(() => "alice@acme.test"),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarning: vi.fn(),
  toastDefault: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      (opts?.defaultValue as string | undefined) ?? key,
    i18n: { language: "en" },
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: mocks.getMailboxAddress,
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(mocks.toastDefault, {
    success: mocks.toastSuccess,
    error: mocks.toastError,
    warning: mocks.toastWarning,
  }),
}));

function renderAppsPage(
  initialEntry = "/workspace/apps",
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route path="/workspace/apps" element={<WorkspaceAppsPage />} />
          <Route
            path="/workspace/apps/:pluginId"
            element={<WorkspaceAppsPage />}
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const SAMPLE_APPS: WorkspaceAppItem[] = [
  {
    plugin_id: "urmail-ai",
    name: "urMail AI",
    description: "Smart email assistant and thread summarizer.",
    version: "1.2.0",
    delegated_scopes: ["mail:read", "ai:summarize"],
    connected: false,
    needs_consent: true,
    entry: "ui/assistant.html",
  },
  {
    plugin_id: "crm-bridge",
    name: "CRM Bridge",
    description: "Sync contacts and deals with your team CRM.",
    version: "2.0.1",
    delegated_scopes: ["contacts:read"],
    granted_scopes: ["contacts:read"],
    connected: true,
    needs_consent: false,
  },
];

describe("WorkspaceAppsPage", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockReset();
    mocks.toastSuccess.mockReset();
    mocks.toastError.mockReset();
    mocks.toastWarning.mockReset();
    mocks.toastDefault.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("opens Consent Scope Dialog for ungranted plugins and submits POST .../grant", async () => {
    let granted = false;
    mocks.mailboxRequest.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/mailbox/workspace/apps" &&
          (!init?.method || init.method === "GET")
        ) {
          return {
            apps: SAMPLE_APPS.map((app) =>
              app.plugin_id === "urmail-ai" && granted
                ? {
                    ...app,
                    connected: true,
                    needs_consent: false,
                    granted_scopes: app.delegated_scopes,
                  }
                : app,
            ),
          };
        }
        if (
          url === "/api/v1/mailbox/workspace/apps/urmail-ai/grant" &&
          init?.method === "POST"
        ) {
          granted = true;
          return { granted: true };
        }
        return {};
      },
    );

    renderAppsPage();

    await waitFor(() => {
      expect(screen.getByTestId("workspace-app-card-urmail-ai")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("workspace-app-add-urmail-ai"));

    const dialog = await screen.findByTestId("workspace-app-consent-dialog");
    expect(dialog).toBeTruthy();
    const scopeList = screen.getByTestId("workspace-app-consent-scopes");
    expect(scopeList.textContent).toContain("mail:read");
    expect(scopeList.textContent).toContain("ai:summarize");

    fireEvent.click(screen.getByTestId("workspace-app-consent-confirm"));

    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/workspace/apps/urmail-ai/grant",
        expect.objectContaining({
          method: "POST",
          body: { scopes: ["mail:read", "ai:summarize"] },
        }),
      );
    });

    await waitFor(() => {
      expect(screen.getByTestId("workspace-app-detail-view")).toBeTruthy();
    });
    const iframe = screen.getByTestId("workspace-app-iframe-urmail-ai");
    expect(iframe.getAttribute("src")).toBe(
      "/_plugin-ui/urmail-ai/assistant.html",
    );
  });

  it("revokes access for connected plugins via DELETE .../grant", async () => {
    mocks.mailboxRequest.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/mailbox/workspace/apps" &&
          (!init?.method || init.method === "GET")
        ) {
          return { apps: SAMPLE_APPS };
        }
        if (
          url === "/api/v1/mailbox/workspace/apps/crm-bridge/grant" &&
          init?.method === "DELETE"
        ) {
          return { revoked: true };
        }
        return {};
      },
    );

    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const detail = [
      ...workspaceKeys.appContributions("alice@acme.test"),
      "mail-source-detail",
    ];
    client.setQueryData(detail, { subject: "Previously authorized message" });
    renderAppsPage("/workspace/apps", client);

    await waitFor(() => {
      expect(
        screen.getByTestId("workspace-app-revoke-crm-bridge"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("workspace-app-revoke-crm-bridge"));

    // Must require confirmation before sending DELETE
    expect(mocks.mailboxRequest).not.toHaveBeenCalledWith(
      "/api/v1/workspace/apps/crm-bridge/grant",
      { method: "DELETE" },
    );
    const dialog = await screen.findByRole("dialog");
    const confirmBtn = Array.from(dialog.querySelectorAll("button")).find(
      (btn) => btn.textContent?.includes("workspace.apps.revoke_access"),
    );
    expect(confirmBtn).toBeTruthy();
    fireEvent.click(confirmBtn!);

    await waitFor(() => {
      expect(client.getQueryData(detail)).toBeUndefined();
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/workspace/apps/crm-bridge/grant",
        { method: "DELETE" },
      );
    });
  });

  it("normalizes id/added_to_workspace, omits leading dot without publisher, and shows settings link for plugins with a user settings schema", async () => {
    mocks.mailboxRequest.mockResolvedValueOnce({
      apps: [
        {
          id: "external-mail",
          name: "External Mail",
          description: "IMAP/SMTP external mail sync",
          version: "1.0.0",
          added_to_workspace: true,
          delegated_scopes: ["mail:read"],
          user_settings_schema: {
            type: "object",
            properties: { account: { type: "string" } },
          },
        },
        {
          plugin_id: "urmail-ai",
          name: "urMail AI",
          publisher: "urMail",
          version: "2.1.0",
          connected: true,
          delegated_scopes: ["ai:summarize"],
          entry: "ui/app.html",
        },
      ],
    });

    renderAppsPage();

    await waitFor(() => {
      expect(
        screen.getByTestId("workspace-app-card-external-mail"),
      ).toBeTruthy();
    });

    const extCard = screen.getByTestId("workspace-app-card-external-mail");
    expect(extCard.textContent).toContain("v1.0.0");
    expect(extCard.textContent).not.toContain("· v1.0.0");

    const aiCard = screen.getByTestId("workspace-app-card-urmail-ai");
    expect(aiCard.textContent).toContain("urMail · v2.1.0");

    const settingsBtn = screen.getByTestId(
      "workspace-app-settings-external-mail",
    );
    expect(settingsBtn.getAttribute("href")).toBe(
      "/workspace/settings?tab=plugin%3Aexternal-mail",
    );
    expect(screen.queryByTestId("workspace-app-settings-urmail-ai")).toBeNull();
  });
});

describe("WorkspaceAppFrame", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockReset();
    document.documentElement.style.setProperty("--primary", "220 90% 56%");
    document.documentElement.classList.remove("dark");
  });

  afterEach(() => {
    cleanup();
    document.documentElement.style.removeProperty("--primary");
    document.documentElement.classList.remove("dark");
  });

  it("renders sandboxed iframe without allow-same-origin and defaults entry to ui/index.html", () => {
    render(<WorkspaceAppFrame pluginId="demo-plugin" entry="ui/index.html" />);
    const iframe = screen.getByTestId(
      "workspace-app-iframe-demo-plugin",
    ) as HTMLIFrameElement;

    const sandbox = iframe.getAttribute("sandbox") ?? "";
    expect(sandbox).toContain("allow-scripts");
    expect(sandbox).toContain("allow-forms");
    expect(sandbox).not.toContain("allow-same-origin");
    expect(iframe.getAttribute("src")).toBe(
      "/_plugin-ui/demo-plugin/index.html",
    );
  });

  it("strips leading ui/ from entry and always uses the restricted sandbox", () => {
    render(<WorkspaceAppFrame pluginId="urmail-ai" entry="ui/app.html?v=1" />);
    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;

    const sandbox = iframe.getAttribute("sandbox") ?? "";
    expect(sandbox).toBe("allow-scripts allow-forms");
    expect(iframe.getAttribute("src")).toBe(
      "/_plugin-ui/urmail-ai/app.html?v=1",
    );
  });

  it("responds to getContext and getThemeTokens postMessage calls from the iframe", async () => {
    document.documentElement.classList.add("dark");

    render(
      <WorkspaceAppFrame
        pluginId="urmail-ai"
        mailboxEmail="bob@acme.test"
        grantedScopes={["mail:read", "ai:summarize"]}
        entry="ui/index.html"
      />,
    );

    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;

    const postMessageSpy = vi.fn();
    const fakeContentWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      value: fakeContentWindow,
      configurable: true,
    });

    // Untrusted source should be ignored
    window.dispatchEvent(
      new MessageEvent("message", {
        source: window,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-untrusted",
          method: "getContext",
        },
      }),
    );
    expect(postMessageSpy).not.toHaveBeenCalled();

    // Valid getContext request
    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: fakeContentWindow,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-ctx",
          method: "getContext",
        },
      }),
    );

    await waitFor(() => {
      expect(postMessageSpy).toHaveBeenCalledWith(
        {
          channel: "urmail:plugin-ui-bridge",
          id: "req-ctx",
          result: {
            mailbox_email: "bob@acme.test",
            locale: "en",
            theme_mode: "dark",
            granted_scopes: ["mail:read", "ai:summarize"],
            plugin_id: "urmail-ai",
            slot: "workspace.app@1",
          },
        },
        "*",
      );
    });

    // Valid getThemeTokens request
    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: fakeContentWindow,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-theme",
          method: "getThemeTokens",
        },
      }),
    );

    await waitFor(() => {
      expect(postMessageSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          channel: "urmail:plugin-ui-bridge",
          id: "req-theme",
          result: expect.objectContaining({
            "--primary": "220 90% 56%",
          }),
        }),
        "*",
      );
    });
  });

  it("forwards rpc calls to /api/v1/mailbox/plugins/:pluginId/rpc/...", async () => {
    mocks.mailboxRequest.mockResolvedValue({ ok: true, items: [1, 2] });

    render(<WorkspaceAppFrame pluginId="urmail-ai" entry="ui/index.html" />);
    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;

    const postMessageSpy = vi.fn();
    const fakeContentWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      value: fakeContentWindow,
      configurable: true,
    });

    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: fakeContentWindow,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-rpc",
          method: "rpc",
          params: {
            method: "POST",
            path: "/summarize",
            body: { thread_id: 42 },
          },
        },
      }),
    );

    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/urmail-ai/rpc/summarize",
        { method: "POST", body: { thread_id: 42 } },
      );
      expect(postMessageSpy).toHaveBeenCalledWith(
        {
          channel: "urmail:plugin-ui-bridge",
          id: "req-rpc",
          result: { ok: true, items: [1, 2] },
        },
        "*",
      );
    });
  });

  it("pushes themeChanged on iframe load and on root/head theme mutations", async () => {
    render(<WorkspaceAppFrame pluginId="urmail-ai" entry="ui/index.html" />);
    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;

    const postMessageSpy = vi.fn();
    const fakeContentWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      value: fakeContentWindow,
      configurable: true,
    });

    // 1. Pushes on iframe load
    fireEvent.load(iframe);
    expect(postMessageSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        channel: "urmail:plugin-ui-bridge",
        event: "themeChanged",
        theme_mode: "light",
        tokens: expect.objectContaining({
          "--primary": "220 90% 56%",
        }),
      }),
      "*",
    );

    postMessageSpy.mockClear();

    // 2. Pushes on documentElement class/style/data-urmail-skin mutation
    document.documentElement.classList.add("dark");
    document.documentElement.style.setProperty("--primary", "160 80% 40%");
    document.documentElement.setAttribute("data-urmail-skin", "ocean");

    await waitFor(() => {
      expect(postMessageSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          channel: "urmail:plugin-ui-bridge",
          event: "themeChanged",
          theme_mode: "dark",
          tokens: expect.objectContaining({
            "--primary": "160 80% 40%",
          }),
        }),
        "*",
      );
    });

    postMessageSpy.mockClear();
    document.documentElement.removeAttribute("data-urmail-skin");

    // 3. Pushes on #urmail-theme-tokens style element mutation in document.head
    const styleEl = document.createElement("style");
    styleEl.id = "urmail-theme-tokens";
    styleEl.textContent = ":root { --accent: #ff0000; }";
    document.head.appendChild(styleEl);

    try {
      await waitFor(() => {
        expect(postMessageSpy).toHaveBeenCalledWith(
          expect.objectContaining({
            channel: "urmail:plugin-ui-bridge",
            event: "themeChanged",
          }),
          "*",
        );
      });
    } finally {
      styleEl.remove();
    }
  });

  it("supports borderless mode and getTranslations bridge call", async () => {
    mocks.mailboxRequest.mockResolvedValue({ "hello.world": "Hello World" });

    render(
      <WorkspaceAppFrame
        borderless
        pluginId="urmail-ai"
        entry="ui/index.html"
      />,
    );
    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;
    expect(iframe.className).toContain("border-0");

    const postMessageSpy = vi.fn();
    const fakeContentWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      value: fakeContentWindow,
      configurable: true,
    });

    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: fakeContentWindow,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-i18n",
          method: "getTranslations",
          params: { locale: "zh-CN" },
        },
      }),
    );

    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/urmail-ai/i18n/zh-CN",
        { method: "GET" },
      );
      expect(postMessageSpy).toHaveBeenCalledWith(
        {
          channel: "urmail:plugin-ui-bridge",
          id: "req-i18n",
          result: {
            locale: "zh-CN",
            messages: { "hello.world": "Hello World" },
          },
        },
        "*",
      );
    });
  });

  it("hides iframe with skeleton until ready/resize message or 400ms after onLoad", async () => {
    render(<WorkspaceAppFrame pluginId="urmail-ai" entry="ui/index.html" />);
    const iframe = screen.getByTestId(
      "workspace-app-iframe-urmail-ai",
    ) as HTMLIFrameElement;
    expect(
      screen.getByTestId("workspace-app-iframe-skeleton-urmail-ai"),
    ).toBeTruthy();
    expect(iframe.className).toContain("opacity-0");

    const postMessageSpy = vi.fn();
    const fakeContentWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      value: fakeContentWindow,
      configurable: true,
    });

    await act(async () => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "null",
          source: fakeContentWindow,
          data: {
            channel: "urmail:plugin-ui-bridge",
            id: "req-ready",
            method: "ready",
          },
        }),
      );
    });

    await waitFor(() => {
      expect(iframe.className).toContain("opacity-100");
      expect(
        screen.queryByTestId("workspace-app-iframe-skeleton-urmail-ai"),
      ).toBeNull();
    });
  });

  it("reveals legacy iframe 400ms after onLoad when no bridge ready arrives", async () => {
    vi.useFakeTimers();
    try {
      render(<WorkspaceAppFrame pluginId="legacy-app" entry="ui/index.html" />);
      const iframe = screen.getByTestId(
        "workspace-app-iframe-legacy-app",
      ) as HTMLIFrameElement;
      expect(iframe.className).toContain("opacity-0");

      fireEvent.load(iframe);
      expect(iframe.className).toContain("opacity-0");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(410);
      });
      expect(iframe.className).toContain("opacity-100");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("isSettingsOnlyWorkspaceApp & role separation", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  const SETTINGS_SCHEMA = {
    type: "object",
    properties: { token: { type: "string" } },
  };

  it("detects settings-only apps from missing app surface without hardcoded plugin IDs", () => {
    // Settings schema and no standalone surface.
    expect(
      isSettingsOnlyWorkspaceApp({
        plugin_id: "custom-sync",
        user_settings_schema: SETTINGS_SCHEMA,
      }),
    ).toBe(true);
    // An iframe entry means the app has its own view.
    expect(
      isSettingsOnlyWorkspaceApp({
        plugin_id: "custom-sync",
        entry: "ui/index.html",
        user_settings_schema: SETTINGS_SCHEMA,
      }),
    ).toBe(false);
    // Without any settings schema there is nothing to redirect to.
    expect(isSettingsOnlyWorkspaceApp({ plugin_id: "plain" })).toBe(false);
    expect(isSettingsOnlyWorkspaceApp(undefined)).toBe(false);
    // Legacy fields are ignored.
    expect(
      isSettingsOnlyWorkspaceApp({
        plugin_id: "custom-sync",
        nav_placement: "settings_only",
      } as never),
    ).toBe(false);
  });

  it("shows single Manage Settings button on card and redirects detail route for settings-only apps", async () => {
    mocks.mailboxRequest.mockResolvedValue({
      apps: [
        {
          plugin_id: "telegram-bot",
          name: "Telegram Bot",
          connected: true,
          needs_consent: false,
          delegated_scopes: ["mail:read"],
          user_settings_schema: {
            type: "object",
            properties: { chat: { type: "string" } },
          },
        },
      ],
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/workspace/apps"]}>
          <Routes>
            <Route path="/workspace/apps" element={<WorkspaceAppsPage />} />
            <Route
              path="/workspace/apps/:pluginId"
              element={<WorkspaceAppsPage />}
            />
            <Route
              path="/workspace/settings"
              element={<div data-testid="redirected-settings" />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId("workspace-app-settings-telegram-bot"),
      ).toBeTruthy();
    });
    expect(screen.queryByTestId("workspace-app-open-telegram-bot")).toBeNull();
    expect(
      screen.getByTestId("workspace-app-settings-telegram-bot").textContent,
    ).toContain("管理设置");

    cleanup();
    const qc2 = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc2}>
        <MemoryRouter initialEntries={["/workspace/apps/telegram-bot"]}>
          <Routes>
            <Route
              path="/workspace/apps/:pluginId"
              element={<WorkspaceAppsPage />}
            />
            <Route
              path="/workspace/settings"
              element={<div data-testid="redirected-settings" />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("redirected-settings")).toBeTruthy();
    });
  });

  it("links to the pending MCP confirmations page and badges the number waiting", async () => {
    const future = new Date(Date.now() + 5 * 60_000).toISOString();
    const past = new Date(Date.now() - 60_000).toISOString();
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/mcp-confirmations") {
        return {
          confirmations: [
            { confirm_id: "mc_1", status: "pending", expires_at: future },
            { confirm_id: "mc_2", status: "pending", expires_at: future },
            // Approved already / expired: nothing left to decide.
            { confirm_id: "mc_3", status: "approved", expires_at: future },
            { confirm_id: "mc_4", status: "pending", expires_at: past },
          ],
        };
      }
      return { apps: [] };
    });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/workspace/apps"]}>
          <WorkspaceAppsPage />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const link = screen.getByTestId("workspace-apps-mcp-confirmations-link");
    expect(link.getAttribute("href")).toBe("/workspace/mcp-confirmations");
    await waitFor(() =>
      expect(
        screen.getByTestId("workspace-apps-mcp-pending-count").textContent,
      ).toBe("2"),
    );
  });

  it("hides the pending badge when the confirmations endpoint fails", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/mcp-confirmations") {
        throw new Error("boom");
      }
      return { apps: [] };
    });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/workspace/apps"]}>
          <WorkspaceAppsPage />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(
      screen.getByTestId("workspace-apps-mcp-confirmations-link"),
    ).toBeTruthy();
    await waitFor(() =>
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/workspace/mcp-confirmations",
        expect.anything(),
      ),
    );
    expect(screen.queryByTestId("workspace-apps-mcp-pending-count")).toBeNull();
  });

  it("renders built-in workspace apps section with open and pin actions", async () => {
    mocks.mailboxRequest.mockResolvedValue({ apps: [] });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/workspace/apps"]}>
          <WorkspaceAppsPage />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByTestId("workspace-builtin-apps-section")).toBeTruthy();
    expect(screen.getByTestId("workspace-plugin-apps-section")).toBeTruthy();
    for (const id of ["mail", "calendar", "contacts", "tasks", "notes"]) {
      expect(
        screen.getByTestId(`workspace-builtin-app-card-${id}`),
      ).toBeTruthy();
      expect(screen.getByTestId(`workspace-builtin-pin-${id}`)).toBeTruthy();
      expect(screen.getByTestId(`workspace-builtin-open-${id}`)).toBeTruthy();
    }
  });
});
