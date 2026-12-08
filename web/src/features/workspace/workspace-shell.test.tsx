import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { WorkspaceShell } from "./workspace-shell";
import {
  WorkspaceAppsPlaceholder,
  WorkspaceNotesPlaceholder,
  WorkspaceTasksPlaceholder,
} from "./workspace-placeholders";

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

beforeEach(() => {
  themeState.mode = "light";
  themeState.resolvedTheme = "light";
  themeState.setMode.mockReset();
  authState.logout.mockReset();
  localeState.locale = "en";
  localeState.setLocale.mockClear();
});

afterEach(() => {
  cleanup();
  authState.isAdmin = false;
  authState.admin = null;
  document.getElementById("urmail-theme-tokens")?.remove();
});

describe("WorkspaceShell", () => {
  it("renders single-shell rail without outer top bar and hides Admin Console for regular members", async () => {
    render(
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
    expect(
      screen.getByTestId("workspace-nav-settings").getAttribute("href"),
    ).toBe("/workspace/settings");

    expect(screen.queryByTestId("workspace-nav-console")).toBeNull();
    expect(screen.getByText("Mail App View")).toBeTruthy();
    expect(document.title).toBe("workspace.nav.mail · Acme Workspace");

    // Open user popover to verify email, help, and sign out
    expect(screen.queryByTestId("workspace-user-menu")).toBeNull();
    fireEvent.keyDown(screen.getByTestId("workspace-user-menu-btn"), {
      key: "Enter",
    });
    await waitFor(() => {
      expect(screen.getByTestId("workspace-user-menu")).toBeTruthy();
    });
    expect(screen.getByTestId("workspace-user-email").textContent).toBe(
      "member@acme.test",
    );
    expect(screen.getByTestId("workspace-user-help").getAttribute("href")).toBe(
      "/webmail/help",
    );
    expect(screen.getByTestId("workspace-sign-out")).toBeTruthy();
  });

  it("shows Admin Console link when user is an admin and toggles theme", () => {
    authState.isAdmin = true;

    render(
      <MemoryRouter initialEntries={["/workspace/tasks"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="tasks" element={<WorkspaceTasksPlaceholder />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const consoleNav = screen.getByTestId("workspace-nav-console");
    expect(consoleNav.getAttribute("href")).toBe("/console");
    expect(screen.getByTestId("workspace-tasks-view")).toBeTruthy();
    expect(document.title).toBe("workspace.nav.tasks · Acme Workspace");

    fireEvent.click(screen.getByTestId("workspace-theme-toggle"));
    expect(themeState.setMode).toHaveBeenCalledWith("dark");
  });

  it("applies theme bootstrap tokens and cleans up on unmount", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        theme: {
          theme_type: "skin",
          tokens: {
            light: { "--vellum-surface": "#fafafa" },
            dark: { "--vellum-surface": "#111111" },
          },
        },
      }),
    });
    vi.stubGlobal("fetch", fetchMock);

    try {
      const { unmount } = render(
        <MemoryRouter initialEntries={["/workspace/apps/urmail-ai"]}>
          <Routes>
            <Route path="/workspace" element={<WorkspaceShell />}>
              <Route path="notes" element={<WorkspaceNotesPlaceholder />} />
              <Route
                path="apps/:pluginId"
                element={<WorkspaceAppsPlaceholder />}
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

  it("purges mailbox session, auth session, and client caches on sign-out", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    window.localStorage.setItem("urmail_ai_todo_99_0", "true");
    window.sessionStorage.setItem("urmail.webmail.list-scroll:INBOX", "120");

    try {
      render(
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
      expect(window.localStorage.getItem("urmail_ai_todo_99_0")).toBeNull();
      expect(
        window.sessionStorage.getItem("urmail.webmail.list-scroll:INBOX"),
      ).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("highlights workspace-nav-home only on /workspace and workspace-nav-mail on /workspace/mail", () => {
    const { unmount } = render(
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
      "bg-accent",
    );
    expect(screen.getByTestId("workspace-nav-mail").className).not.toContain(
      "bg-accent",
    );

    unmount();

    render(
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
      "bg-accent",
    );
    expect(screen.getByTestId("workspace-nav-home").className).not.toContain(
      "bg-accent",
    );
  });

  it("applies vellum-shell class, radius/font-stack attributes, and highlights mobile More button on secondary routes", () => {
    const { container } = render(
      <MemoryRouter initialEntries={["/workspace/settings"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceShell />}>
            <Route path="settings" element={<div>Settings View</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const root = container.querySelector(".vellum-shell");
    expect(root).toBeTruthy();
    expect(root?.getAttribute("data-radius")).toBe("standard");
    expect(root?.getAttribute("data-font-stack")).toBe("system");
    expect(root?.className).toContain("h-dvh");
    expect(root?.className).toContain("w-full");
    expect(screen.getByTestId("workspace-mobile-more-btn").className).toContain(
      "text-primary",
    );
  });
});
