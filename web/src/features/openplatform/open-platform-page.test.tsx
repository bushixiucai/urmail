import { render, screen, cleanup } from "@testing-library/react";
import { describe, it, expect, vi, afterEach } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { OpenPlatformPage } from "./open-platform-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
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
  });

  it("renders platform mode without SSO tab", () => {
    render(
      <MemoryRouter>
        <OpenPlatformPage mode="platform" />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.title")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_overview")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_credentials")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_integrations")).toBeTruthy();
    expect(screen.queryByText("page.open_platform.tab_sso")).toBeNull();
  });

  it("renders tenant mode with SSO tab", () => {
    render(
      <MemoryRouter>
        <OpenPlatformPage mode="tenant" />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.tenant_title")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_sso")).toBeTruthy();
  });
});
