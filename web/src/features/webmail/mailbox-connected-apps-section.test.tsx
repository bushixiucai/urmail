import {
  render,
  screen,
  waitFor,
  cleanup,
  fireEvent,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { MailboxConnectedAppsSection } from "./mailbox-connected-apps-section";
import { request } from "@/lib/api/client";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; count?: number }) => {
      if (key.startsWith("plugin.") && opts?.defaultValue !== undefined) {
        return opts.defaultValue;
      }
      if (opts?.count !== undefined) {
        return `${key}:${opts.count}`;
      }
      return key;
    },
  }),
}));

vi.mock("./mailbox-api", () => ({
  getMailboxToken: () => "",
  hasMailboxSession: () => true,
}));

vi.mock("@/lib/api/client", () => ({
  request: vi.fn(),
  getCSRFToken: () => "csrf",
  ApiRequestError: class extends Error {
    status = 500;
    code = "ERROR";
  },
}));

const mockedRequest = vi.mocked(request);

describe("MailboxConnectedAppsSection", () => {
  beforeEach(() => {
    mockedRequest.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders unified plugin cards with active links and orphan fallback", async () => {
    mockedRequest.mockResolvedValue({
      apps: [
        {
          plugin_id: "telegram-bot",
          name: "Telegram Bot",
          version: "2.1.0",
          description: "Official Telegram plugin",
          content_policy: "summary",
          delegated_scopes: ["mail:read", "mail:send"],
          links: [
            {
              id: 11,
              plugin_id: "telegram-bot",
              external_subject: "5131924767",
              delegated_scopes: ["mail:read", "mail:send"],
              created_at: "2026-12-07T00:02:42Z",
            },
          ],
        },
      ],
      links: [
        {
          id: 11,
          plugin_id: "telegram-bot",
          external_subject: "5131924767",
          delegated_scopes: ["mail:read", "mail:send"],
          created_at: "2026-12-07T00:02:42Z",
        },
        {
          id: 99,
          plugin_id: "legacy-bot",
          external_subject: "old-user",
          delegated_scopes: ["mail:read"],
          created_at: "2026-12-01T00:00:00Z",
        },
      ],
    });

    render(<MailboxConnectedAppsSection />);

    await waitFor(() => {
      expect(screen.getByText("Telegram Bot")).toBeTruthy();
    });

    // Unified single card: only one "Telegram Bot" title, with bound count & bind_new_account button
    expect(screen.getAllByText("Telegram Bot").length).toBe(1);
    expect(
      screen.getByText("page.webmail.connected_apps.bound_count:1"),
    ).toBeTruthy();
    expect(
      screen.getByText("page.webmail.connected_apps.bind_new_account"),
    ).toBeTruthy();
    expect(
      screen.getByText("page.webmail.connected_apps.policy_summary"),
    ).toBeTruthy();
    expect(screen.getByText("5131924767")).toBeTruthy();

    // Orphan link fallback card
    expect(
      screen.getByText("page.webmail.connected_apps.other_bound_title"),
    ).toBeTruthy();
    expect(screen.getByText("old-user")).toBeTruthy();

    // Generate bind token calls POST /api/v1/mailbox/connected-apps/telegram-bot/bind-token
    mockedRequest.mockResolvedValueOnce({
      token: "tok123",
      command: "/bind tok123",
      deep_link: "https://t.me/my_bot?start=bind_tok123",
    });
    fireEvent.click(
      screen.getByText("page.webmail.connected_apps.bind_new_account"),
    );
    await waitFor(() => {
      expect(screen.getByText("/bind tok123")).toBeTruthy();
    });
  });
});
