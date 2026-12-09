import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Routes, Route, Navigate } from "react-router-dom";
import {
  clearMailboxSession,
  hasMailboxSession,
  setMailboxSession,
} from "@/features/webmail/mailbox-api";
import { WorkspaceGuard } from "./App";

const guardMocks = vi.hoisted(() => ({
  auth: {
    isAuthenticated: false,
    isLoading: false,
    sessionUnavailable: false,
    user: null as {
      id: number;
      email: string;
      display_name: string;
      locale: string;
    } | null,
    tenants: [],
    currentTenant: null,
    isAdmin: false,
    admin: null,
    mailbox: null as {
      id: number;
      address: string;
      display_name?: string;
      mfa_enabled?: boolean;
    } | null,
    needsMailboxBinding: false,
    isSuperAdmin: false,
    hasPermission: () => false,
    hasAnyPermission: () => false,
    domainScope: "all" as const,
    allowedDomainIds: [],
    login: vi.fn(),
    logout: vi.fn(),
    refresh: vi.fn(async () => {}),
  },
  request: vi.fn(),
}));

vi.mock("@/app/auth-context", async (original) => ({
  ...(await original<typeof import("@/app/auth-context")>()),
  useAuth: () => guardMocks.auth,
}));

vi.mock("@/app/surface-prefetch", () => ({
  loadConsoleLayout: async () => ({
    ConsoleLayout: () => <div data-testid="console-layout" />,
  }),
  loadWorkspaceShell: async () => ({
    WorkspaceShell: () => (
      <div data-testid="workspace-shell">WorkspaceShell</div>
    ),
  }),
}));

vi.mock("@/lib/api/client", async (original) => ({
  ...(await original<typeof import("@/lib/api/client")>()),
  request: (...args: unknown[]) => guardMocks.request(...args),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: "en", changeLanguage: async () => {} },
  }),
}));

// Test the routing logic as defined in App.tsx
function MailAliasRoute() {
  if (hasMailboxSession()) {
    return <Navigate to="/webmail/inbox" replace />;
  }
  return <Navigate to="/webmail/login" replace />;
}

function WebmailRoute() {
  if (hasMailboxSession()) {
    return <Navigate to="/webmail/inbox" replace />;
  }
  return <div data-testid="mailbox-login-view">Mailbox Login Page</div>;
}

describe("App Route Shunting", () => {
  beforeEach(() => {
    clearMailboxSession();
    window.sessionStorage.clear();
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
  });

  it("/mail redirects to /webmail/login when no mailbox session", async () => {
    render(
      <MemoryRouter initialEntries={["/mail"]}>
        <Routes>
          <Route path="/mail" element={<MailAliasRoute />} />
          <Route
            path="/webmail/login"
            element={<div>Webmail Login Destination</div>}
          />
          <Route
            path="/webmail/inbox"
            element={<div>Webmail Inbox Destination</div>}
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Webmail Login Destination")).toBeTruthy();
    });
  });

  it("/mail redirects to /webmail/inbox when mailbox session exists", async () => {
    setMailboxSession({
      token: "mb-session-token",
      address: "employee@domain.test",
      expires_at: "2099-01-01T00:00:00Z",
    });

    render(
      <MemoryRouter initialEntries={["/mail"]}>
        <Routes>
          <Route path="/mail" element={<MailAliasRoute />} />
          <Route
            path="/webmail/login"
            element={<div>Webmail Login Destination</div>}
          />
          <Route
            path="/webmail/inbox"
            element={<div>Webmail Inbox Destination</div>}
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Webmail Inbox Destination")).toBeTruthy();
    });
  });

  it("/webmail renders MailboxLoginPage directly without admin ProtectedRoute", async () => {
    render(
      <MemoryRouter initialEntries={["/webmail"]}>
        <Routes>
          <Route path="/webmail" element={<WebmailRoute />} />
          <Route
            path="/webmail/inbox"
            element={<div>Webmail Inbox Destination</div>}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("mailbox-login-view")).toBeTruthy();
  });

  it("/webmail redirects to /webmail/inbox when mailbox session is present", async () => {
    setMailboxSession({
      token: "mb-session-token",
      address: "employee@domain.test",
      expires_at: "2099-01-01T00:00:00Z",
    });

    render(
      <MemoryRouter initialEntries={["/webmail"]}>
        <Routes>
          <Route path="/webmail" element={<WebmailRoute />} />
          <Route
            path="/webmail/inbox"
            element={<div>Webmail Inbox Destination</div>}
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Webmail Inbox Destination")).toBeTruthy();
    });
  });
});

describe("WorkspaceGuard", () => {
  beforeEach(() => {
    clearMailboxSession({ silent: true });
    window.sessionStorage.clear();
    window.localStorage.clear();
    vi.clearAllMocks();
    guardMocks.auth = {
      ...guardMocks.auth,
      isAuthenticated: false,
      isLoading: false,
      user: null,
      isAdmin: false,
      mailbox: null,
      needsMailboxBinding: false,
      logout: vi.fn(),
      refresh: vi.fn(async () => {}),
    };
  });

  afterEach(() => {
    cleanup();
  });

  it("treats cookie-backed mailbox session (empty token, non-empty address) as active", () => {
    setMailboxSession(
      { token: "", address: "cookie@domain.test", expires_at: "" },
      true,
    );
    expect(hasMailboxSession()).toBe(true);
  });

  it("waits for AuthProvider isLoading before deciding", () => {
    guardMocks.auth.isLoading = true;
    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceGuard />} />
          <Route path="/login" element={<div>Login Page</div>} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("state.loading")).toBeTruthy();
  });

  it("allows /workspace when AuthProvider hydrates mailbox without localStorage session", async () => {
    guardMocks.auth.isAuthenticated = true;
    guardMocks.auth.user = {
      id: 2,
      email: "member@domain.test",
      display_name: "Member",
      locale: "en",
    };
    guardMocks.auth.mailbox = { id: 10, address: "member@domain.test" };

    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceGuard />} />
          <Route path="/console" element={<div>Console Page</div>} />
          <Route path="/login" element={<div>Login Page</div>} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("workspace-shell")).toBeTruthy();
  });

  it("renders bind-mailbox card when isAuthenticated && needsMailboxBinding && !mailbox and binds on click", async () => {
    guardMocks.auth.isAuthenticated = true;
    guardMocks.auth.isAdmin = true;
    guardMocks.auth.needsMailboxBinding = true;
    guardMocks.auth.mailbox = null;
    guardMocks.request.mockResolvedValueOnce({
      mailbox: { id: 11, address: "admin@domain.test" },
    });

    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceGuard />} />
          <Route path="/console" element={<div>Console Page</div>} />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("bind-mailbox-card")).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "workspace.bind_mailbox.action" }),
    );

    await waitFor(() => {
      expect(guardMocks.request).toHaveBeenCalledWith(
        "/api/v1/auth/bind-mailbox",
        {
          method: "POST",
        },
      );
      expect(guardMocks.auth.refresh).toHaveBeenCalledTimes(1);
    });
  });

  it("redirects to /login when unauthenticated and no mailbox session exists", async () => {
    render(
      <MemoryRouter initialEntries={["/workspace"]}>
        <Routes>
          <Route path="/workspace" element={<WorkspaceGuard />} />
          <Route path="/login" element={<div>Login Page</div>} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Login Page")).toBeTruthy();
    });
  });
});
