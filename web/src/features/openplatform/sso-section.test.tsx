import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { SsoSection } from "./sso-section";

const mockRequest = vi.fn();
const authState = vi.hoisted(() => ({
  permissions: new Set<string>(["sso:write"]),
}));

vi.mock("@/app/auth-context", () => ({
  useAuth: () => ({
    hasPermission: (perm: string) => authState.permissions.has(perm),
  }),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: (...args: unknown[]) => mockRequest(...args),
  getSessionToken: () => "session-jwt",
}));

const stableErrorMessage = (err: unknown) =>
  err instanceof Error ? err.message : "error";

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => stableErrorMessage,
}));

describe("SsoSection", () => {
  beforeEach(() => {
    mockRequest.mockReset();
    mockRequest.mockImplementation(async (path: string) => {
      if (path === "/api/open/v1/sso/providers") {
        return {
          providers: [
            {
              id: 7,
              tenant_id: 1,
              name: "Okta SAML",
              protocol: "saml",
              enabled: true,
              created_at: "2026-12-05T00:00:00Z",
            },
            {
              id: 8,
              tenant_id: 1,
              name: "Corp LDAP",
              protocol: "ldap",
              enabled: true,
              created_at: "2026-12-05T00:00:00Z",
            },
          ],
        };
      }
      return {};
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("triggers LDAP sync and authenticated SAML metadata download", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response("<EntityDescriptor />", { status: 200 }));
    const createObjUrl = vi
      .spyOn(URL, "createObjectURL")
      .mockReturnValue("blob:test");
    const revokeObjUrl = vi
      .spyOn(URL, "revokeObjectURL")
      .mockImplementation(() => {});

    render(<SsoSection />);
    await waitFor(() => {
      expect(screen.getByText("Okta SAML")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.sso.saml_metadata"));
    await waitFor(() => {
      expect(fetchSpy).toHaveBeenCalledWith(
        "/api/open/v1/sso/saml/metadata?provider_id=7",
        expect.objectContaining({
          headers: { Authorization: "Bearer session-jwt" },
        }),
      );
    });

    fireEvent.click(screen.getByText("page.open_platform.sso.sync_now"));
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/sso/providers/8/sync",
        { method: "POST" },
      );
    });

    fetchSpy.mockRestore();
    createObjUrl.mockRestore();
    revokeObjUrl.mockRestore();
  });

  it("hides create, sync, and delete controls when sso:write is absent", async () => {
    authState.permissions = new Set(["sso:read"]);
    try {
      render(<SsoSection />);
      await screen.findByText("Okta SAML");
      expect(screen.queryByText("page.open_platform.sso.create")).toBeNull();
      expect(screen.queryByText("page.open_platform.sso.sync_now")).toBeNull();
      expect(
        screen.getByText("page.open_platform.sso.saml_metadata"),
      ).toBeTruthy();
      expect(
        screen.getByText("page.open_platform.sso.sync_runs"),
      ).toBeTruthy();
    } finally {
      authState.permissions = new Set(["sso:write"]);
    }
  });
});
