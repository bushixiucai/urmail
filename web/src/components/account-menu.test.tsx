import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@/app/theme-provider";
import { AccountMenu } from "./account-menu";

let mockAuth: Record<string, unknown> | null = null;

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => mockAuth,
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "zh-CN", setLocale: vi.fn() }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  getMailboxAddress: () => "alice@example.test",
  deleteMailboxSession: vi.fn().mockResolvedValue(undefined),
  clearMailboxSession: vi.fn(),
}));

afterEach(() => {
  mockAuth = null;
  cleanup();
});

describe("AccountMenu", () => {
  it("renders on webmail surface without AuthProvider", () => {
    render(
      <MemoryRouter>
        <ThemeProvider>
          <AccountMenu compact currentSurface="webmail" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    const trigger = screen.getByRole("button", { name: "account_menu.label" });
    expect(trigger).toBeTruthy();
    expect(trigger.textContent).toContain("AL");
  });

  it("shows Console and Dashboard links on webmail surface when admin session is active", async () => {
    mockAuth = {
      isAuthenticated: true,
      isAdmin: true,
      admin: {
        role_preset: "super_admin",
        is_super_admin: true,
        permissions: ["monitoring:read"],
        domain_scope: "all",
        allowed_domain_ids: [],
      },
      user: {
        id: 1,
        email: "admin@example.test",
        display_name: "Admin",
        locale: "zh-CN",
      },
      hasAnyPermission: () => true,
    };

    render(
      <MemoryRouter>
        <ThemeProvider>
          <AccountMenu compact currentSurface="webmail" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    const trigger = screen.getByRole("button", { name: "account_menu.label" });
    fireEvent.keyDown(trigger, { key: "Enter" });
    expect(await screen.findByText("account_menu.admin_console")).toBeTruthy();
    expect(await screen.findByText("nav.monitoring")).toBeTruthy();
  });

  it("displays role label below display name on console surface when not compact", () => {
    mockAuth = {
      isAuthenticated: true,
      isAdmin: true,
      admin: {
        role_preset: "super_admin",
        is_super_admin: true,
        permissions: [],
        domain_scope: "all",
        allowed_domain_ids: [],
      },
      user: {
        id: 1,
        email: "admin@example.test",
        display_name: "Admin User",
        locale: "zh-CN",
      },
      hasAnyPermission: () => true,
    };

    render(
      <MemoryRouter>
        <ThemeProvider>
          <AccountMenu compact={false} currentSurface="console" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    const trigger = screen.getByRole("button", { name: "account_menu.label" });
    expect(trigger.textContent).toContain("Admin User");
    expect(trigger.textContent).toContain("admins.preset_super_admin");
  });

  it("navigates to /workspace from Workspace menu item and /login on sign out", async () => {
    const logoutMock = vi.fn().mockResolvedValue(undefined);
    mockAuth = {
      isAuthenticated: true,
      isAdmin: true,
      admin: {
        role_preset: "super_admin",
        is_super_admin: true,
        permissions: [],
        domain_scope: "all",
        allowed_domain_ids: [],
      },
      user: {
        id: 1,
        email: "admin@example.test",
        display_name: "Admin User",
        locale: "zh-CN",
      },
      hasAnyPermission: () => true,
      logout: logoutMock,
    };

    function LocationSpy() {
      const loc = useLocation();
      return <div data-testid="loc">{loc.pathname}</div>;
    }

    render(
      <MemoryRouter initialEntries={["/webmail/inbox"]}>
        <ThemeProvider>
          <LocationSpy />
          <Routes>
            <Route
              path="*"
              element={<AccountMenu compact currentSurface="webmail" />}
            />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );

    fireEvent.keyDown(
      screen.getByRole("button", { name: "account_menu.label" }),
      {
        key: "Enter",
      },
    );
    const wsItem = await screen.findByText("workspace.nav.home");
    fireEvent.click(wsItem);
    await waitFor(() => {
      expect(screen.getByTestId("loc").textContent).toBe("/workspace");
    });

    fireEvent.keyDown(
      screen.getByRole("button", { name: "account_menu.label" }),
      {
        key: "Enter",
      },
    );
    const signOutItem = await screen.findByText("account_menu.sign_out");
    fireEvent.click(signOutItem);
    await waitFor(() => {
      expect(logoutMock).toHaveBeenCalled();
      expect(screen.getByTestId("loc").textContent).toBe("/login");
    });
  });

  it("navigates via SPA router between /console and /workspace without full page reload", async () => {
    mockAuth = {
      isAuthenticated: true,
      isAdmin: true,
      admin: {
        role_preset: "super_admin",
        is_super_admin: true,
        permissions: [],
        domain_scope: "all",
        allowed_domain_ids: [],
      },
      user: {
        id: 1,
        email: "admin@example.test",
        display_name: "Admin User",
        locale: "zh-CN",
      },
      hasAnyPermission: () => true,
      logout: vi.fn(),
    };

    function LocationSpy() {
      const loc = useLocation();
      return <div data-testid="loc">{loc.pathname}</div>;
    }

    render(
      <MemoryRouter initialEntries={["/console"]}>
        <ThemeProvider>
          <LocationSpy />
          <Routes>
            <Route
              path="/console"
              element={<AccountMenu compact={false} currentSurface="console" />}
            />
            <Route
              path="/workspace"
              element={<AccountMenu compact currentSurface="webmail" />}
            />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );

    fireEvent.keyDown(
      screen.getByRole("button", { name: "account_menu.label" }),
      { key: "Enter" },
    );
    fireEvent.click(await screen.findByText("workspace.nav.home"));
    await waitFor(() => {
      expect(screen.getByTestId("loc").textContent).toBe("/workspace");
    });

    fireEvent.keyDown(
      screen.getByRole("button", { name: "account_menu.label" }),
      { key: "Enter" },
    );
    fireEvent.click(await screen.findByText("account_menu.admin_console"));
    await waitFor(() => {
      expect(screen.getByTestId("loc").textContent).toBe("/console");
    });
  });
});
