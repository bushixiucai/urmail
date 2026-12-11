import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as tasksApi from "@/features/workspace/tasks/api";
import { WorkspaceShell } from "./workspace-shell";

const authState = {
  isAuthenticated: true,
  isAdmin: false,
  admin: null as null | { is_super_admin: boolean },
  user: {
    id: 1,
    email: "member@acme.test",
    display_name: "Member",
    locale: "en",
  },
  logout: vi.fn(),
};

const themeState = {
  mode: "light" as "light" | "dark" | "system",
  resolvedTheme: "light" as "light" | "dark",
  setMode: vi.fn(),
};

const localeState = {
  locale: "en",
  setLocale: vi.fn((next: string) => {
    localeState.locale = next;
  }),
};

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authState,
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => localeState,
}));

vi.mock("@/app/theme-provider", () => ({
  useOptionalThemeMode: () => themeState,
}));

vi.mock("@/components/brand/public-brand", () => ({
  usePublicBrand: () => ({ name: "Acme Workspace", theme: {} }),
  BrandAppearance: () => null,
  safeBrandURL: () => undefined,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

function renderWithQuery(
  ui: ReactElement,
  availableBuiltins = ["tasks", "notes"],
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  qc.setQueryData(["workspace", "builtin-apps", authState.user.email], {
    apps: availableBuiltins.map((id) => ({ id })),
  });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  window.localStorage.clear();
  themeState.mode = "light";
  themeState.resolvedTheme = "light";
  themeState.setMode.mockReset();
  authState.logout.mockReset();
  localeState.locale = "en";
  localeState.setLocale.mockClear();
  vi.spyOn(mailboxApi, "listFolders").mockResolvedValue({ folders: [] });
  vi.spyOn(mailboxApi, "mailboxRequest").mockResolvedValue({ apps: [] });
  vi.spyOn(tasksApi, "listTasks").mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  authState.isAdmin = false;
  authState.admin = null;
  document.getElementById("urmail-theme-tokens")?.remove();
});

describe("WorkspaceShell", () => {
  it("renders single-shell rail without outer top bar and hides Admin Console for regular members", async () => {
    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="mail" element={<div>Mail App View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.queryByTestId("workspace-context-bar")).toBeNull();

    expect(
      screen.getByRole("link", { name: "Acme Workspace" }).getAttribute("href"),
    ).toBe("/workspace");
    expect(screen.getByTestId("workspace-nav-home").getAttribute("href")).toBe(
      "/workspace",
    );
    expect(screen.getByTestId("workspace-nav-mail").getAttribute("href")).toBe(
      "/workspace/mail",
    );
    expect(
      screen.getByTestId("workspace-nav-calendar").getAttribute("href"),
    ).toBe("/workspace/calendar");
    expect(
      screen.getByTestId("workspace-nav-contacts").getAttribute("href"),
    ).toBe("/workspace/contacts");
    expect(screen.getByTestId("workspace-nav-tasks").getAttribute("href")).toBe(
      "/workspace/tasks",
    );
    expect(screen.getByTestId("workspace-nav-notes").getAttribute("href")).toBe(
      "/workspace/notes",
    );
    expect(screen.getByTestId("workspace-nav-apps").getAttribute("href")).toBe(
      "/workspace/apps",
    );

    const footer = screen.getByTestId("workspace-sidebar-footer");
    const settingsLink = screen.getByTestId("workspace-nav-settings");
    expect(settingsLink.getAttribute("href")).toBe("/workspace/settings");
    // Settings is a persistent nav entry directly below Apps, not in the footer.
    expect(footer.contains(settingsLink)).toBe(false);
    expect(
      screen
        .getByTestId("workspace-nav-apps")
        .compareDocumentPosition(settingsLink) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      footer.querySelector('[data-testid="workspace-footer-quick-controls"]'),
    ).toBeTruthy();

    expect(screen.queryByTestId("workspace-nav-console")).toBeNull();
    expect(screen.getByText("Mail App View")).toBeTruthy();
    expect(document.title).toBe("workspace.nav.mail · Acme Workspace");

    // Open concise upward user menu: no duplicate name/email header, client guides link, and sign out
    expect(screen.queryByTestId("workspace-user-menu")).toBeNull();
    fireEvent.keyDown(screen.getByTestId("workspace-user-menu-btn"), {
      key: "Enter",
    });
    await waitFor(() => {
      expect(screen.getByTestId("workspace-user-menu")).toBeTruthy();
    });
    expect(screen.queryByTestId("workspace-user-name")).toBeNull();
    expect(screen.queryByTestId("workspace-user-email")).toBeNull();
    expect(screen.queryByTestId("workspace-user-theme-selector")).toBeNull();
    expect(screen.queryByTestId("workspace-user-locale-selector")).toBeNull();
    expect(screen.getByTestId("workspace-user-help").getAttribute("href")).toBe(
      "/guides/clients",
    );
    expect(screen.getByTestId("workspace-sign-out")).toBeTruthy();
  });

  it("hides disabled builtins and blocks their direct route without fetching task data", () => {
    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/tasks"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="tasks" element={<div>Task records</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
      ["notes"],
    );
    expect(screen.queryByText("Task records")).toBeNull();
    expect(screen.queryByTestId("workspace-nav-tasks")).toBeNull();
    expect(screen.getByTestId("workspace-nav-notes")).toBeTruthy();
    expect(tasksApi.listTasks).not.toHaveBeenCalled();
  });

  it("shows Admin Console link when user is an admin and toggles theme", () => {
    authState.isAdmin = true;

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/tasks"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route
              path="tasks"
              element={<div data-testid="workspace-tasks-view" />}
            />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const consoleNav = screen.getByTestId("workspace-nav-console");
    expect(consoleNav.getAttribute("href")).toBe("/console");
    expect(screen.getByTestId("workspace-tasks-view")).toBeTruthy();
    expect(document.title).toBe("workspace.nav.tasks · Acme Workspace");

    const themeBtn = screen.getByTestId("workspace-theme-toggle");
    expect(themeBtn.querySelector("svg")?.getAttribute("data-icon")).toBe(
      "sun",
    );
    fireEvent.click(themeBtn);
    expect(themeState.setMode).toHaveBeenCalledWith("dark");
  });

  it("applies theme bootstrap tokens and cleans up on unmount", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        theme: {
          tokens: {
            light: { "--um-surface": "#fafafa" },
            dark: { "--um-surface": "#111111" },
          },
        },
      }),
    });
    vi.stubGlobal("fetch", fetchMock);

    try {
      const { unmount } = renderWithQuery(
        <MemoryRouter initialEntries={["/workspace/apps/urmail-ai"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route
                path="notes"
                element={<div data-testid="workspace-notes-view" />}
              />
              <Route
                path="apps/:pluginId"
                element={
                  <div data-testid="workspace-apps-view">
                    workspace.apps.plugin_label
                  </div>
                }
              />
            </Route>
          </Routes>
        </MemoryRouter>,
      );

      expect(screen.getByTestId("workspace-apps-view")).toBeTruthy();
      expect(screen.getByText("workspace.apps.plugin_label")).toBeTruthy();

      await waitFor(() => {
        expect(document.getElementById("urmail-theme-tokens")).toBeTruthy();
        expect(document.documentElement.getAttribute("data-urmail-skin")).toBe(
          "active",
        );
      });

      unmount();
      expect(document.getElementById("urmail-theme-tokens")).toBeNull();
      expect(
        document.documentElement.getAttribute("data-urmail-skin"),
      ).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("applies bootstrap tokens without mounting external theme stylesheets and cleans up on unmount", async () => {
    const fetchMock = vi
      .fn()
      .mockImplementation(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input.toString();
        if (url.startsWith("/api/v1/mailbox/theme/bootstrap")) {
          return new Response(
            JSON.stringify({
              theme: {
                stylesheets: [
                  "/themes/obsidian/main.css",
                  "/themes/obsidian/tokens.css",
                ],
                tokens: {
                  light: { "--um-surface": "#f4f4f5" },
                },
              },
            }),
            { status: 200 },
          );
        }
        if (url === "/api/v1/mailbox/plugins/runtime") {
          return new Response(
            JSON.stringify({
              ui_slots: [],
              home_widgets: [],
              command_actions: [],
              capabilities: {},
            }),
            { status: 200 },
          );
        }
        return new Response(JSON.stringify({}), { status: 200 });
      });
    vi.stubGlobal("fetch", fetchMock);

    try {
      const { unmount } = renderWithQuery(
        <MemoryRouter initialEntries={["/workspace"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route index element={<div data-testid="home-slot" />} />
            </Route>
          </Routes>
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(document.documentElement.getAttribute("data-urmail-skin")).toBe(
          "active",
        );
        expect(
          document.getElementById("urmail-theme-tokens")?.textContent,
        ).toContain("--um-surface: #f4f4f5");
      });
      expect(
        document.querySelectorAll('link[data-urmail-theme-css="1"]').length,
      ).toBe(0);

      unmount();
      expect(document.getElementById("urmail-theme-tokens")).toBeNull();
      expect(
        document.documentElement.getAttribute("data-urmail-skin"),
      ).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("purges mailbox session, auth session, and client caches on sign-out", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    window.localStorage.setItem("urmail.ext.sample.todo_99_0", "true");
    window.sessionStorage.setItem("urmail.webmail.list-scroll:INBOX", "120");

    try {
      renderWithQuery(
        <MemoryRouter initialEntries={["/workspace/mail"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route path="mail" element={<div>Mail App View</div>} />
            </Route>
            <Route path="/login" element={<div data-testid="login-page" />} />
          </Routes>
        </MemoryRouter>,
      );

      fireEvent.keyDown(screen.getByTestId("workspace-user-menu-btn"), {
        key: "Enter",
      });
      await waitFor(() => {
        expect(screen.getByTestId("workspace-sign-out")).toBeTruthy();
      });
      fireEvent.click(screen.getByTestId("workspace-sign-out"));

      await waitFor(() => {
        expect(authState.logout).toHaveBeenCalled();
        expect(screen.getByTestId("login-page")).toBeTruthy();
      });
      expect(
        window.localStorage.getItem("urmail.ext.sample.todo_99_0"),
      ).toBeNull();
      expect(
        window.sessionStorage.getItem("urmail.webmail.list-scroll:INBOX"),
      ).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("highlights workspace-nav-home only on /workspace and workspace-nav-mail on /workspace/mail", () => {
    const { unmount } = renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
            <Route path="mail" element={<div>Mail View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("workspace-nav-home").className).toContain(
      "bg-[var(--um-nav-active)]",
    );
    expect(screen.getByTestId("workspace-nav-home").className).toContain(
      "font-semibold",
    );
    expect(screen.getByTestId("workspace-nav-mail").className).not.toContain(
      "bg-[var(--um-nav-active)]",
    );

    unmount();

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
            <Route path="mail" element={<div>Mail View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("workspace-nav-mail").className).toContain(
      "bg-[var(--um-nav-active)]",
    );
    expect(screen.getByTestId("workspace-nav-home").className).not.toContain(
      "bg-[var(--um-nav-active)]",
    );
  });

  it("applies um-shell class, radius/font-stack attributes, and highlights mobile More button on secondary routes", () => {
    const { container } = renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/settings"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="settings" element={<div>Settings View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const root = container.querySelector(".um-shell");
    expect(root).toBeTruthy();
    expect(root?.getAttribute("data-radius")).toBe("standard");
    expect(root?.getAttribute("data-font-stack")).toBe("system");
    expect(root?.className).toContain("h-dvh");
    expect(root?.className).toContain("w-full");
    expect(screen.getByTestId("workspace-mobile-more-btn").className).toContain(
      "bg-[var(--um-nav-active)]",
    );
  });

  it("renders mail and task counts and explicit pins independent of consent", async () => {
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify(["app-1", "app-2", "app-3", "app-off"]),
    );
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        {
          name: "INBOX",
          name_enc: "INBOX",
          delimiter: "/",
          unseen: 128,
          messages: 200,
        },
      ],
    });
    vi.mocked(tasksApi.listTasks).mockResolvedValue([
      {
        id: 1,
        title: "Overdue task",
        description: "",
        status: "todo",
        priority: "high",
        due_at: "2020-01-01T00:00:00Z",
        scope_type: "personal",
        created_at: "2020-01-01T00:00:00Z",
        updated_at: "2020-01-01T00:00:00Z",
      },
      {
        id: 2,
        title: "Done task",
        description: "",
        status: "done",
        priority: "low",
        scope_type: "personal",
        created_at: "2020-01-01T00:00:00Z",
        updated_at: "2020-01-01T00:00:00Z",
      },
    ]);
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [
        { plugin_id: "app-1", name: "App One", connected: true },
        { plugin_id: "app-2", name: "App Two", connected: true },
        { plugin_id: "app-3", name: "App Three", connected: true },
        { plugin_id: "app-4", name: "App Four", connected: true },
        { plugin_id: "app-5", name: "App Five", connected: true },
        { plugin_id: "app-off", name: "Disconnected", connected: false },
      ],
    });

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/apps/app-2"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route
              path="apps/:pluginId"
              element={<div data-testid="workspace-apps-view" />}
            />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("workspace-nav-mail-badge").textContent).toBe(
        "99+",
      );
      expect(screen.getByTestId("workspace-nav-tasks-badge").textContent).toBe(
        "1",
      );
    });
    expect(screen.getByTestId("workspace-nav-tasks-badge").className).toContain(
      "bg-[var(--um-warning-fill)]",
    );

    expect(screen.getByTestId("workspace-pinned-app-app-1")).toBeTruthy();
    expect(
      screen.getByTestId("workspace-pinned-app-app-2").className,
    ).toContain("bg-[var(--um-nav-active)]");
    expect(screen.getByTestId("workspace-pinned-app-app-3")).toBeTruthy();
    expect(screen.queryByTestId("workspace-pinned-app-app-4")).toBeNull();
    expect(screen.queryByTestId("workspace-pinned-app-app-5")).toBeNull();
    expect(screen.getByTestId("workspace-pinned-app-app-off")).toBeTruthy();
  });

  it("opens WorkspaceCommandPalette from desktop trigger and mobile More menu, and tolerates query errors", async () => {
    vi.mocked(mailboxApi.listFolders).mockRejectedValue(new Error("401"));
    vi.mocked(tasksApi.listTasks).mockRejectedValue(new Error("401"));
    vi.mocked(mailboxApi.mailboxRequest).mockRejectedValue(new Error("401"));

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("Home View")).toBeTruthy();
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    fireEvent.click(screen.getByTestId("workspace-command-trigger"));
    expect(screen.getByTestId("workspace-command-palette")).toBeTruthy();

    fireEvent.keyDown(screen.getByTestId("workspace-command-input"), {
      key: "Escape",
    });
    expect(screen.queryByTestId("workspace-command-palette")).toBeNull();

    fireEvent.click(screen.getByTestId("workspace-mobile-more-btn"));
    fireEvent.click(screen.getByTestId("workspace-mobile-command-trigger"));
    expect(screen.getByTestId("workspace-command-palette")).toBeTruthy();
  });

  it("toggles collapsible hybrid sidebar between rail and expanded and persists via PATCH", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          options: { layout: { sidebar: "rail" } },
        }),
        { status: 200 },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    try {
      renderWithQuery(
        <MemoryRouter initialEntries={["/workspace"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route index element={<div>Home View</div>} />
            </Route>
          </Routes>
        </MemoryRouter>,
      );

      const aside = screen.getByTestId("workspace-app-rail");
      expect(aside.getAttribute("data-sidebar-mode")).toBe("rail");
      expect(aside.className).toContain("w-[68px]");

      const expandBtn = screen.getByTestId("workspace-sidebar-toggle");
      expect(expandBtn.getAttribute("aria-label")).toBe(
        "workspace.nav.expand_sidebar",
      );
      expect(expandBtn.className).toContain("opacity-0");
      expect(expandBtn.className).toContain("group-hover:opacity-100");
      expect(expandBtn.className).toContain("group-focus-within:opacity-100");

      fireEvent.click(expandBtn);

      expect(aside.getAttribute("data-sidebar-mode")).toBe("expanded");
      expect(aside.className).toContain("w-[224px]");
      expect(
        screen
          .getByTestId("workspace-sidebar-toggle")
          .getAttribute("aria-label"),
      ).toBe("workspace.nav.collapse_sidebar");
      expect(window.localStorage.getItem("urmail.workspace.sidebar_mode")).toBe(
        "expanded",
      );

      await waitFor(() => {
        const patchCall = fetchMock.mock.calls.find(
          ([url, init]) =>
            url === "/api/v1/mailbox/preferences/appearance" &&
            (init as RequestInit | undefined)?.method === "PATCH",
        );
        expect(patchCall).toBeTruthy();
        expect(JSON.parse(String((patchCall![1] as RequestInit).body))).toEqual(
          { sidebar_mode: "expanded" },
        );
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("manages pinned apps in expanded mode and deduplicates sidebar slots", async () => {
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify(["app-1", "app-2"]),
    );
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [
        {
          plugin_id: "app-1",
          name: "App One",
          connected: true,
          icon: "sparkles",
        },
        {
          plugin_id: "app-2",
          name: "App Two",
          connected: true,
          icon: "send",
        },
      ],
    });
    const fetchMock = vi
      .fn()
      .mockImplementation(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input.toString();
        if (url === "/api/v1/mailbox/plugins/runtime") {
          return new Response(
            JSON.stringify({
              ui_slots: [
                {
                  plugin_id: "app-1",
                  slot: "workspace.sidebar.nav@1",
                  label: "App One Slot",
                  icon: "sparkles",
                },
                {
                  plugin_id: "extra-slot",
                  slot: "workspace.sidebar.nav@1",
                  label: "Extra Slot",
                  icon: "bot",
                },
              ],
            }),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify({
            options: { layout: { sidebar: "full" } },
          }),
          { status: 200 },
        );
      });
    vi.stubGlobal("fetch", fetchMock);

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen
          .getByTestId("workspace-app-rail")
          .getAttribute("data-sidebar-mode"),
      ).toBe("expanded");
    });

    expect(screen.getByTestId("workspace-pinned-app-app-1")).toBeTruthy();

    // Open Manage Pinned popover and unpin app-1
    fireEvent.click(screen.getByTestId("workspace-manage-pinned-btn"));
    expect(screen.getByTestId("workspace-manage-pinned-popover")).toBeTruthy();

    fireEvent.click(screen.getByTestId("workspace-pin-toggle-app-1"));
    await waitFor(() => {
      const patchCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          url === "/api/v1/mailbox/preferences/appearance" &&
          (init as RequestInit | undefined)?.method === "PATCH",
      );
      expect(patchCall).toBeTruthy();
      expect(JSON.parse(String((patchCall![1] as RequestInit).body))).toEqual({
        pinned_apps: ["app-2"],
      });
    });
    vi.unstubAllGlobals();
  });

  it("renders mobile bottom nav badges and pinned/slot apps inside mobile More drawer", async () => {
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify(["app-1"]),
    );
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        {
          name: "INBOX",
          name_enc: "INBOX",
          delimiter: "/",
          unseen: 12,
          messages: 20,
        },
      ],
    });
    vi.mocked(tasksApi.listTasks).mockResolvedValue([
      {
        id: 1,
        title: "Open task",
        description: "",
        status: "todo",
        priority: "medium",
        scope_type: "personal",
        created_at: "2020-01-01T00:00:00Z",
        updated_at: "2020-01-01T00:00:00Z",
      },
    ]);
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [{ plugin_id: "app-1", name: "App One", connected: true }],
    });

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId("workspace-mobile-nav-mail-badge").textContent,
      ).toBe("12");
      expect(
        screen.getByTestId("workspace-mobile-nav-tasks-badge").textContent,
      ).toBe("1");
    });

    fireEvent.click(screen.getByTestId("workspace-mobile-more-btn"));
    expect(screen.getByTestId("workspace-mobile-apps-section")).toBeTruthy();
    expect(
      screen.getByTestId("workspace-mobile-pinned-app-app-1"),
    ).toBeTruthy();
  });

  it("renders manage pinned apps popover in the same order as the displayed pinned apps", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [
        { plugin_id: "external-mail", name: "External Mail", connected: true },
        { plugin_id: "telegram-bot", name: "Telegram", connected: true },
      ],
    });
    const fetchMock = vi
      .fn()
      .mockImplementation(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input.toString();
        if (url === "/api/v1/mailbox/themes/bootstrap") {
          return new Response(
            JSON.stringify({
              options: { layout: { sidebar: "full" } },
              user_preferences: {
                sidebar_mode: "expanded",
                pinned_apps: ["telegram-bot", "external-mail"],
              },
            }),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify({ options: { layout: { sidebar: "full" } } }),
          {
            status: 200,
          },
        );
      });
    vi.stubGlobal("fetch", fetchMock);
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify(["telegram-bot", "external-mail"]),
    );

    try {
      renderWithQuery(
        <MemoryRouter initialEntries={["/workspace"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route index element={<div>Home View</div>} />
            </Route>
          </Routes>
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(screen.getByTestId("workspace-manage-pinned-btn")).toBeTruthy();
      });

      fireEvent.click(screen.getByTestId("workspace-manage-pinned-btn"));
      const popover = screen.getByTestId("workspace-manage-pinned-popover");
      const toggles = Array.from(
        popover.querySelectorAll('[data-testid^="workspace-pin-toggle-"]'),
      ).map((el) => el.getAttribute("data-testid"));

      expect(toggles).toEqual([
        "workspace-pin-toggle-telegram-bot",
        "workspace-pin-toggle-external-mail",
      ]);
      expect(
        (
          screen.getByTestId(
            "workspace-pin-up-telegram-bot",
          ) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
      expect(
        (
          screen.getByTestId(
            "workspace-pin-down-external-mail",
          ) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
    } finally {
      window.localStorage.removeItem("urmail.workspace.pinned_apps");
      vi.unstubAllGlobals();
    }
  });

  it("places desktop notification bell in sidebar without empty desktop topbar, keeps mobile header, and pads sidebar footer", () => {
    const { container } = renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="mail" element={<div>Mail App View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const aside = screen.getByTestId("workspace-app-rail");
    const sidebarBellWrap = screen.getByTestId(
      "workspace-sidebar-notifications",
    );
    expect(aside.contains(sidebarBellWrap)).toBe(true);
    const sidebarBellLink = sidebarBellWrap.querySelector(
      'a[href="/workspace/notifications"]',
    );
    expect(sidebarBellLink).toBeTruthy();
    expect(sidebarBellLink?.getAttribute("aria-label")).toBe(
      "workspace.notifications.title",
    );

    // Main content should not contain a full-width notification topbar strip
    const main = container.querySelector("main");
    expect(
      main?.querySelector('a[href="/workspace/notifications"]'),
    ).toBeNull();

    // Mobile-only compact header holds menu toggle + brand + notification bell
    const mobileHeader = screen.getByTestId("workspace-mobile-header");
    expect(mobileHeader.className).toContain("md:hidden");
    expect(
      mobileHeader.contains(
        screen.getByTestId("workspace-mobile-header-menu-btn"),
      ),
    ).toBe(true);
    expect(
      mobileHeader.querySelector('a[href="/workspace/notifications"]'),
    ).toBeTruthy();

    // Sidebar footer has bottom breathing room
    const footer = screen.getByTestId("workspace-sidebar-footer");
    expect(footer.className).toContain("border-t");
  });

  it("maps pinned app icons from icon tokens, capabilities, and generic fallback", async () => {
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify([
        "alpha-app",
        "beta-app",
        "gamma-app",
        "delta-app",
        "epsilon-app",
      ]),
    );
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [
        {
          plugin_id: "alpha-app",
          name: "Alpha",
          connected: true,
          icon: "brain",
        },
        {
          plugin_id: "beta-app",
          name: "Beta",
          connected: true,
          nav: { icon: "send" },
        },
        {
          plugin_id: "gamma-app",
          name: "Gamma",
          connected: true,
          provides: ["ai.summary@1"],
        },
        {
          plugin_id: "delta-app",
          name: "Delta",
          connected: true,
          provides: ["mail.source@1"],
        },
        {
          plugin_id: "epsilon-app",
          name: "Epsilon",
          connected: true,
        },
      ],
    });

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen
          .getByTestId("workspace-pinned-app-alpha-app")
          .querySelector("svg")
          ?.getAttribute("data-icon"),
      ).toBe("brain");
    });
    expect(
      screen
        .getByTestId("workspace-pinned-app-beta-app")
        .querySelector("svg")
        ?.getAttribute("data-icon"),
    ).toBe("send");
    expect(
      screen
        .getByTestId("workspace-pinned-app-gamma-app")
        .querySelector("svg")
        ?.getAttribute("data-icon"),
    ).toBe("sparkles");
    expect(
      screen
        .getByTestId("workspace-pinned-app-delta-app")
        .querySelector("svg")
        ?.getAttribute("data-icon"),
    ).toBe("refresh");
    expect(
      screen
        .getByTestId("workspace-pinned-app-epsilon-app")
        .querySelector("svg")
        ?.getAttribute("data-icon"),
    ).toBe("app-window");
  });

  it("orders expanded sidebar footer rows (Direction 02 theme/locale -> settings -> console -> user) and keeps upward user menu concise", async () => {
    window.localStorage.setItem("urmail.workspace.sidebar_mode", "expanded");
    authState.isAdmin = true;
    themeState.mode = "dark";
    themeState.resolvedTheme = "dark";

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="mail" element={<div>Mail App View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const footer = screen.getByTestId("workspace-sidebar-footer");
    const consoleLink = screen.getByTestId("workspace-nav-console");
    const settingsLink = screen.getByTestId("workspace-nav-settings");
    const quickControls = screen.getByTestId("workspace-footer-quick-controls");
    const accountBtn = screen.getByTestId("workspace-user-menu-btn");

    expect(footer.contains(consoleLink)).toBe(true);
    expect(footer.contains(settingsLink)).toBe(false);
    expect(footer.contains(quickControls)).toBe(true);
    expect(footer.contains(accountBtn)).toBe(true);

    // Settings sits right below Apps in the nav (above the footer); footer
    // order stays Quick Theme/Locale -> Console -> User Profile.
    expect(
      settingsLink.compareDocumentPosition(quickControls) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      quickControls.compareDocumentPosition(consoleLink) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      consoleLink.compareDocumentPosition(accountBtn) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Direct settings link & console entry with a single ArrowUpRight icon
    expect(settingsLink.getAttribute("href")).toBe("/workspace/settings");
    expect(consoleLink.querySelectorAll("svg").length).toBe(1);

    // Direction 02 3-state direct-select theme segmented radiogroup
    const themeGroup = screen.getByTestId("workspace-theme-segmented");
    expect(themeGroup.getAttribute("role")).toBe("radiogroup");
    const lightBtn = screen.getByTestId("workspace-theme-light");
    const darkBtn = screen.getByTestId("workspace-theme-dark");
    const systemBtn = screen.getByTestId("workspace-theme-system");

    expect(darkBtn.getAttribute("aria-checked")).toBe("true");
    expect(darkBtn.className).toContain("bg-[var(--um-surface)]");
    expect(lightBtn.getAttribute("aria-checked")).toBe("false");
    expect(systemBtn.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(systemBtn);
    expect(themeState.setMode).toHaveBeenCalledWith("system");
    fireEvent.click(lightBtn);
    expect(themeState.setMode).toHaveBeenCalledWith("light");

    // Locale pill toggles en -> zh-CN
    const localeToggle = screen.getByTestId("workspace-locale-toggle");
    expect(localeToggle.textContent).toContain("EN");
    fireEvent.click(localeToggle);
    expect(localeState.setLocale).toHaveBeenCalledWith("zh-CN");

    // Expanded account trigger shows display name and mailbox subtitle
    expect(accountBtn.textContent).toContain("Member");
    expect(screen.getByTestId("workspace-user-subtitle").textContent).toBe(
      "member@acme.test",
    );

    // Open concise upward account menu without duplicate name/email header
    fireEvent.keyDown(accountBtn, { key: "Enter" });
    await waitFor(() => {
      expect(screen.getByTestId("workspace-user-menu")).toBeTruthy();
    });
    const userMenu = screen.getByTestId("workspace-user-menu");
    expect(userMenu.className).toContain("w-[220px]");
    expect(screen.queryByTestId("workspace-user-name")).toBeNull();
    expect(screen.queryByTestId("workspace-user-email")).toBeNull();
    expect(screen.getByTestId("workspace-user-help").getAttribute("href")).toBe(
      "/guides/clients",
    );
    expect(screen.getByTestId("workspace-sign-out")).toBeTruthy();
  });

  it("renders mobile bottom sheet with Direction 02 controls, backdrop dismiss, comfortable touch targets, and safe-area bar padding", async () => {
    window.localStorage.setItem(
      "urmail.workspace.pinned_apps",
      JSON.stringify(["app-1"]),
    );
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      apps: [
        {
          plugin_id: "app-1",
          name: "App One",
          connected: true,
          icon: "sparkles",
        },
      ],
    });

    renderWithQuery(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route index element={<div>Home View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("workspace-pinned-app-app-1")).toBeTruthy();
    });
    expect(
      screen.getByTestId("workspace-pinned-app-app-1").className,
    ).toContain("justify-center");

    // Mobile header button has 40x40 touch target and bottom bar has safe-area padding
    const headerMenuBtn = screen.getByTestId(
      "workspace-mobile-header-menu-btn",
    );
    expect(headerMenuBtn.className).toContain("h-10");
    expect(headerMenuBtn.className).toContain("w-10");
    const mobileBar = screen.getByTestId("workspace-mobile-bar");
    expect(mobileBar.className).toContain("pb-[env(safe-area-inset-bottom)]");

    // Clicking mobile header hamburger opens bottom sheet with backdrop
    fireEvent.click(headerMenuBtn);
    const sheet = screen.getByTestId("workspace-mobile-menu");
    expect(sheet.getAttribute("role")).toBe("dialog");
    expect(sheet.className).toContain("fixed");
    expect(sheet.className).toContain("inset-x-0");
    expect(sheet.className).toContain("bottom-0");
    expect(sheet.className).toContain("rounded-t-2xl");
    expect(screen.getByTestId("workspace-mobile-sheet-backdrop")).toBeTruthy();

    // Direction 02 3-state theme selector + language pill (no duplicate switchers)
    const mobileThemeGroup = screen.getByTestId(
      "workspace-mobile-theme-segmented",
    );
    expect(mobileThemeGroup.getAttribute("role")).toBe("radiogroup");
    expect(sheet.querySelectorAll('[role="radiogroup"]').length).toBe(1);
    expect(sheet.querySelectorAll('[role="menuitemradio"]').length).toBe(0);

    fireEvent.click(screen.getByTestId("workspace-mobile-theme-dark"));
    expect(themeState.setMode).toHaveBeenCalledWith("dark");

    fireEvent.click(screen.getByTestId("workspace-mobile-locale-toggle"));
    expect(localeState.setLocale).toHaveBeenCalledWith("zh-CN");

    // Semantic pinned app icon inside mobile bottom sheet
    expect(
      screen
        .getByTestId("workspace-mobile-pinned-app-app-1")
        .querySelector("svg")
        ?.getAttribute("data-icon"),
    ).toBe("sparkles");

    // Mobile help link points directly to /guides/clients
    expect(
      screen.getByTestId("workspace-mobile-help").getAttribute("href"),
    ).toBe("/guides/clients");

    // Clicking backdrop closes the bottom sheet
    fireEvent.click(screen.getByTestId("workspace-mobile-sheet-backdrop"));
    expect(screen.queryByTestId("workspace-mobile-menu")).toBeNull();

    // Clicking mobile bottom More button also opens the bottom sheet
    fireEvent.click(screen.getByTestId("workspace-mobile-more-btn"));
    expect(screen.getByTestId("workspace-mobile-menu")).toBeTruthy();
  });
});
