import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AuthProvider, useAuth } from "./auth-context";
import { ADMIN_SESSION_EXPIRED_EVENT, ApiRequestError } from "@/lib/api/client";
import {
  clearMailboxSession,
  getMailboxAddress,
  hasMailboxSession,
} from "@/features/webmail/mailbox-session";

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  purgeClientSessionCaches: vi.fn(),
  publishAuthSync: vi.fn(),
}));

vi.mock("@/lib/api/client", async (original) => ({
  ...(await original<typeof import("@/lib/api/client")>()),
  request: (...args: unknown[]) => mocks.request(...args),
}));

vi.mock("@/lib/query-client", () => ({
  purgeClientSessionCaches: () => mocks.purgeClientSessionCaches(),
}));

vi.mock("@/lib/auth-sync", () => ({
  publishAuthSync: (type: string) => mocks.publishAuthSync(type),
  subscribeAuthSync: () => () => {},
}));

function Probe({
  onAuth,
}: {
  onAuth: (auth: ReturnType<typeof useAuth>) => void;
}) {
  const auth = useAuth();
  onAuth(auth);
  return (
    <div data-testid="auth-status">{auth.isAuthenticated ? "in" : "out"}</div>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  clearMailboxSession({ silent: true });
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
});

it("purges client caches on 401 from fetchAuthMe and on logout", async () => {
  mocks.request.mockRejectedValueOnce(
    new ApiRequestError(401, { error: { code: "UNAUTHORIZED" } }),
  );
  let latestAuth!: ReturnType<typeof useAuth>;
  render(
    <AuthProvider>
      <Probe onAuth={(a) => (latestAuth = a)} />
    </AuthProvider>,
  );

  await waitFor(() => expect(latestAuth.isLoading).toBe(false));
  expect(latestAuth.isAuthenticated).toBe(false);
  expect(mocks.purgeClientSessionCaches).toHaveBeenCalledTimes(1);

  mocks.request.mockResolvedValueOnce({});
  await act(async () => {
    await latestAuth.logout();
  });
  expect(mocks.purgeClientSessionCaches).toHaveBeenCalledTimes(2);
});

it("clears auth state and purges caches when urmail:admin-session-expired fires", async () => {
  mocks.request.mockResolvedValueOnce({
    user: {
      id: 1,
      email: "admin@example.test",
      display_name: "Admin",
      locale: "en",
    },
    tenants: [],
    is_admin: true,
    admin: {
      role_preset: "super_admin",
      is_super_admin: true,
      permissions: [],
      domain_scope: "all",
      allowed_domain_ids: [],
    },
  });
  let latestAuth!: ReturnType<typeof useAuth>;
  render(
    <AuthProvider>
      <Probe onAuth={(a) => (latestAuth = a)} />
    </AuthProvider>,
  );

  await waitFor(() => expect(latestAuth.isAuthenticated).toBe(true));

  act(() => {
    window.dispatchEvent(new CustomEvent(ADMIN_SESSION_EXPIRED_EVENT));
  });

  expect(latestAuth.isAuthenticated).toBe(false);
  expect(latestAuth.user).toBeNull();
  expect(mocks.purgeClientSessionCaches).toHaveBeenCalled();
});

it("hydrates mailbox and syncs cookie-backed mailbox session from /api/v1/auth/me", async () => {
  mocks.request.mockResolvedValueOnce({
    user: {
      id: 2,
      email: "member@example.test",
      display_name: "Member",
      locale: "en",
    },
    tenants: [],
    is_admin: false,
    mailbox: {
      id: 42,
      address: "member@example.test",
      display_name: "Member",
      mfa_enabled: true,
    },
    needs_mailbox_binding: false,
  });
  let latestAuth!: ReturnType<typeof useAuth>;
  render(
    <AuthProvider>
      <Probe onAuth={(a) => (latestAuth = a)} />
    </AuthProvider>,
  );

  await waitFor(() => expect(latestAuth.isLoading).toBe(false));
  expect(latestAuth.isAuthenticated).toBe(true);
  expect(latestAuth.mailbox).toEqual({
    id: 42,
    address: "member@example.test",
    display_name: "Member",
    mfa_enabled: true,
  });
  expect(latestAuth.needsMailboxBinding).toBe(false);
  expect(hasMailboxSession()).toBe(true);
  expect(getMailboxAddress()).toBe("member@example.test");
});

it("hydrates needsMailboxBinding when /api/v1/auth/me reports legacy admin without mailbox", async () => {
  mocks.request.mockResolvedValueOnce({
    user: {
      id: 1,
      email: "legacy@example.test",
      display_name: "Legacy",
      locale: "en",
    },
    tenants: [],
    is_admin: true,
    mailbox: null,
    needs_mailbox_binding: true,
  });
  let latestAuth!: ReturnType<typeof useAuth>;
  render(
    <AuthProvider>
      <Probe onAuth={(a) => (latestAuth = a)} />
    </AuthProvider>,
  );

  await waitFor(() => expect(latestAuth.isLoading).toBe(false));
  expect(latestAuth.isAuthenticated).toBe(true);
  expect(latestAuth.mailbox).toBeNull();
  expect(latestAuth.needsMailboxBinding).toBe(true);
  expect(hasMailboxSession()).toBe(false);
});
