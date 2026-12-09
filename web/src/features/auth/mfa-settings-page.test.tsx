import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { MfaSettingsPage } from "./mfa-settings-page";

const mockRequest = vi.fn();

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  ApiRequestError: class ApiRequestError extends Error {
    status: number;
    code: string;
    constructor(status: number, code: string, message?: string) {
      super(message ?? code);
      this.status = status;
      this.code = code;
    }
  },
  getApiErrorKey: () => ({ key: "common.invalid_params" }),
  request: (...args: unknown[]) => mockRequest(...args),
}));

describe("MfaSettingsPage", () => {
  beforeEach(() => {
    mockRequest.mockReset();
  });

  it("renders MFA status without Telegram card or third-party plugin calls", async () => {
    mockRequest.mockImplementation((url: string) => {
      if (url === "/api/v1/auth/mfa/status") {
        return Promise.resolve({ mfa_enabled: true, pending: false });
      }
      if (url === "/api/v1/auth/sessions") {
        return Promise.resolve({ sessions: [] });
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    render(<MfaSettingsPage section="mfa" />);

    await waitFor(() => {
      expect(screen.getByText("page.settings.mfa.status_enabled")).toBeTruthy();
    });

    expect(screen.queryByText("page.settings.telegram.title")).toBeNull();
    const calledUrls = mockRequest.mock.calls.map((c) => c[0]);
    expect(calledUrls).not.toContain("/api/v1/auth/telegram/binding");
    expect(calledUrls).not.toContain("/api/v1/mailbox/workspace/apps");
  });
});
