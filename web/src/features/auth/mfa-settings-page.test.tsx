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

describe("MfaSettingsPage Telegram Bot status", () => {
  beforeEach(() => {
    mockRequest.mockReset();
  });

  it("shows active badge and workspace link when telegram-bot is present in workspace apps", async () => {
    mockRequest.mockImplementation((url: string) => {
      if (url === "/api/v1/auth/mfa/status") {
        return Promise.resolve({ mfa_enabled: false, pending: false });
      }
      if (url === "/api/v1/auth/sessions") {
        return Promise.resolve({ sessions: [] });
      }
      if (url === "/api/v1/mailbox/workspace/apps") {
        return Promise.resolve({
          apps: [
            {
              plugin_id: "telegram-bot",
              connected: false,
              provides: ["approval.channel@1"],
            },
          ],
        });
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    render(<MfaSettingsPage section="mfa" />);

    await waitFor(() => {
      expect(
        screen.getByText("page.settings.telegram.plugin_active"),
      ).toBeTruthy();
    });
    const link = screen
      .getByText("page.settings.telegram.open_workspace_app")
      .closest("a");
    expect(link?.getAttribute("href")).toBe("/workspace/apps/telegram-bot");

    const calledUrls = mockRequest.mock.calls.map((c) => c[0]);
    expect(calledUrls).not.toContain("/api/v1/auth/telegram/binding");
    expect(calledUrls).not.toContain("/api/v1/plugins");
  });

  it("falls back to /api/open/v1/plugins and recognizes status=running", async () => {
    mockRequest.mockImplementation((url: string) => {
      if (url === "/api/v1/auth/mfa/status") {
        return Promise.resolve({ mfa_enabled: false, pending: false });
      }
      if (url === "/api/v1/auth/sessions") {
        return Promise.resolve({ sessions: [] });
      }
      if (url === "/api/v1/mailbox/workspace/apps") {
        return Promise.reject(new Error("403"));
      }
      if (url === "/api/open/v1/plugins") {
        return Promise.resolve({
          plugins: [
            {
              id: "telegram-bot",
              enabled: true,
              status: "running",
              provides: ["approval.channel@1"],
            },
          ],
        });
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    render(<MfaSettingsPage section="mfa" />);

    await waitFor(() => {
      expect(
        screen.getByText("page.settings.telegram.plugin_active"),
      ).toBeTruthy();
    });
  });

  it("shows plugin_disabled when telegram-bot is absent from both endpoints", async () => {
    mockRequest.mockImplementation((url: string) => {
      if (url === "/api/v1/auth/mfa/status") {
        return Promise.resolve({ mfa_enabled: false, pending: false });
      }
      if (url === "/api/v1/auth/sessions") {
        return Promise.resolve({ sessions: [] });
      }
      if (url === "/api/v1/mailbox/workspace/apps") {
        return Promise.resolve({ apps: [] });
      }
      if (url === "/api/open/v1/plugins") {
        return Promise.resolve({ plugins: [] });
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    render(<MfaSettingsPage section="mfa" />);

    await waitFor(() => {
      expect(
        screen.getByText("page.settings.telegram.plugin_disabled"),
      ).toBeTruthy();
    });
  });
});
