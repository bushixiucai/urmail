import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { CredentialsSection } from "./credentials-section";

const mockRequest = vi.fn();

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: (...args: unknown[]) => mockRequest(...args),
}));

const stableErrorMessage = (err: unknown) =>
  err instanceof Error ? err.message : "error";

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => stableErrorMessage,
}));

describe("CredentialsSection", () => {
  beforeEach(() => {
    mockRequest.mockReset();
    mockRequest.mockImplementation(
      async (path: string, opts?: { method?: string }) => {
        if (
          path.startsWith("/api/open/v1/api-keys") &&
          (!opts?.method || opts.method === "GET")
        ) {
          return { api_keys: [] };
        }
        if (path === "/api/open/v1/oauth/settings") {
          return {
            dynamic_registration_enabled: false,
            require_operator_approval: true,
          };
        }
        if (path === "/api/open/v1/oauth/clients") {
          return { clients: [] };
        }
        if (path.startsWith("/api/open/v1/tenants")) {
          return { items: [{ id: 10, name: "Acme" }] };
        }
        if (path === "/api/open/v1/api-keys" && opts?.method === "POST") {
          return { token: "urk_test_secret_123" };
        }
        return {};
      },
    );
  });

  afterEach(() => {
    cleanup();
  });

  it("submits expires_in_days and blocks body-read scopes in ScopeSelector", async () => {
    render(<CredentialsSection />);
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.api_keys.create"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.api_keys.create"));

    // Body-read scope button must be disabled for urk_
    const mailReadBtn = screen.getByRole("button", { name: "mail:read" });
    expect((mailReadBtn as HTMLButtonElement).disabled).toBe(true);

    const nameInput = screen.getByPlaceholderText(
      "page.open_platform.api_keys.name_placeholder",
    );
    fireEvent.change(nameInput, { target: { value: "CI Key" } });
    fireEvent.click(screen.getByText("action.create"));

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/api-keys",
        expect.objectContaining({
          method: "POST",
          body: expect.objectContaining({
            name: "CI Key",
            expires_in_days: 90,
          }),
        }),
      );
    });
  });
});
