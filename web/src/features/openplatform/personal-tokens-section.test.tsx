import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { PersonalTokensSection } from "./personal-tokens-section";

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

describe("PersonalTokensSection", () => {
  beforeEach(() => {
    mockRequest.mockReset();
    mockRequest.mockImplementation(async (path: string) => {
      if (path === "/api/open/v1/pats") {
        return { pats: [] };
      }
      if (path === "/api/open/v1/oauth/authorizations") {
        return {
          authorizations: [
            {
              client_id: "cli_1",
              client_name: "Telegram Bot",
              tenant_id: 1,
              user_id: 2,
              mailbox_id: 3,
              scopes: ["mail:read"],
              authorized_at: "2026-12-05T00:00:00Z",
              expires_at: "2026-12-06T00:00:00Z",
            },
          ],
        };
      }
      if (path.startsWith("/api/open/v1/mailboxes")) {
        return { items: [{ id: 3, address: "alice@example.com" }] };
      }
      return {};
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("renders personal OAuth authorizations and allows revoking", async () => {
    render(<PersonalTokensSection authMode="panel" />);
    await waitFor(() => {
      expect(screen.getByText("Telegram Bot")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.common.revoke"));
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.common.revoke_confirm_title"),
      ).toBeTruthy();
    });
  });
});
