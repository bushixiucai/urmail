import { render, screen, cleanup } from "@testing-library/react";
import { describe, it, expect, vi, afterEach } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { OpenPlatformPage } from "./open-platform-page";

const authMock = vi.hoisted(() => ({
  value: null as null | {
    hasAnyPermission: (...perms: string[]) => boolean;
    hasPermission: (perm: string) => boolean;
    isSuperAdmin: boolean;
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authMock.value,
}));

vi.mock("@/lib/api/client", () => ({
  request: vi.fn().mockResolvedValue({ service: "gateway", status: "ok" }),
  getSessionToken: () => "test-token",
  ApiRequestError: class extends Error {},
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

describe("OpenPlatformPage", () => {
  afterEach(() => {
    cleanup();
    authMock.value = null;
  });

  it("renders all unified tabs by default", () => {
    render(
      <MemoryRouter>
        <OpenPlatformPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.title")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_overview")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_credentials")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_plugins")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_webhooks")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_sso")).toBeTruthy();
  });

  it("gates tabs by caller permissions", () => {
    authMock.value = {
      isSuperAdmin: false,
      hasPermission: (p) => p === "sso:read",
      hasAnyPermission: (...perms) => perms.includes("sso:read"),
    };
    render(
      <MemoryRouter>
        <OpenPlatformPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.tab_overview")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_sso")).toBeTruthy();
    expect(screen.queryByText("page.open_platform.tab_credentials")).toBeNull();
    expect(screen.queryByText("page.open_platform.tab_plugins")).toBeNull();
    expect(screen.queryByText("page.open_platform.tab_webhooks")).toBeNull();
  });
});
