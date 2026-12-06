import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { IntegrationsSection } from "./integrations-section";

const mockRequest = vi.fn();

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/lib/api/client", () => ({
  request: (...args: unknown[]) => mockRequest(...args),
  ApiRequestError: class extends Error {
    status = 500;
    code = "ERR";
  },
}));

const stableErrorMessage = (err: unknown) =>
  err instanceof Error ? err.message : "error";

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => stableErrorMessage,
}));

describe("IntegrationsSection", () => {
  beforeEach(() => {
    mockRequest.mockReset();
    mockRequest.mockImplementation(
      async (path: string, init?: { method?: string }) => {
        if (path === "/api/open/v1/webhooks") {
          return {
            webhooks: [
              {
                id: 5,
                tenant_id: 1,
                url: "https://hooks.example.com/ev",
                event_types: ["message.received.v1"],
                enabled: true,
                consecutive_failures: 0,
                created_at: "2026-12-05T00:00:00Z",
              },
            ],
          };
        }
        if (path.startsWith("/api/open/v1/webhooks/5/deliveries")) {
          return {
            items: [
              {
                id: 99,
                tenant_id: 1,
                endpoint_id: 5,
                event_id: 1,
                event_type: "message.received.v1",
                attempt: 1,
                status: "failed",
                http_status: 500,
                created_at: "2026-12-05T00:01:00Z",
              },
            ],
            page_info: { has_more: false },
          };
        }
        if (path === "/api/open/v1/plugins") {
          return {
            plugins: [
              {
                id: "telegram-bot",
                plugin_id: "telegram-bot",
                version: "1.0.0",
                approved_by_operator: false,
                enabled: false,
              },
            ],
          };
        }
        if (path === "/api/open/v1/marketplace/catalog") {
          return {
            items: [
              {
                id: "ext-crm",
                kind: "oauth_app",
                name: "External CRM",
                installed: false,
              },
            ],
          };
        }
        if (path === "/api/open/v1/marketplace/indexes") {
          return { indexes: [] };
        }
        if (path === "/api/open/v1/plugins/telegram-bot/platform-config") {
          if (init?.method === "PUT") {
            return { ok: true };
          }
          return {
            bot_token_configured: true,
            bot_token_masked: "1234***abcd",
            bot_username: "urmail_test_bot",
            mode: "webhook",
            webhook_url: "https://mail.example.com/tg/webhook",
            api_base_url: "https://api.telegram.org",
            ops_chat_ids: [1001, -2002],
          };
        }
        if (path === "/api/open/v1/plugins/telegram-bot/test") {
          return {
            ok: true,
            bot_username: "urmail_test_bot",
            mode: "webhook",
            webhook_synced: true,
          };
        }
        return {};
      },
    );
  });

  afterEach(() => {
    cleanup();
  });

  it("loads webhook delivery logs and triggers replay in tenant mode", async () => {
    render(<IntegrationsSection />);
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.webhooks.deliveries"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.webhooks.deliveries"));
    await waitFor(() => {
      expect(screen.getByText("#99")).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.webhooks.replay_button"),
    );
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/webhooks/deliveries/99/replay",
        { method: "POST" },
      );
    });
  });

  it("separates plugin approval from toggle and oauth_app from install in platform mode", async () => {
    render(<IntegrationsSection />);
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.approve"),
      ).toBeTruthy();
    });

    // oauth_app must not show plugin install button
    expect(screen.getByText("OAuth 2.1")).toBeTruthy();
    expect(
      screen.queryByText("page.open_platform.marketplace.install"),
    ).toBeNull();

    fireEvent.click(screen.getByText("page.open_platform.plugins.approve"));
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/approve",
        { method: "POST", body: { enabled: true } },
      );
    });
  });

  it("opens platform config dialog for telegram-bot, saves config, and runs test & sync", async () => {
    render(<IntegrationsSection />);
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.platform_config"),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.platform_config"),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/platform-config",
        { cache: "no-store" },
      );
      expect(
        screen.getByText(
          "page.open_platform.plugins.telegram.token_configured (1234***abcd)",
        ),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.telegram.test_and_sync"),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/test",
        { method: "POST" },
      );
      expect(
        screen.getByText("page.open_platform.plugins.telegram.test_ok"),
      ).toBeTruthy();
    });

    const opsInput = screen.getByLabelText(
      "page.open_platform.plugins.telegram.ops_chat_ids",
    ) as HTMLInputElement;
    fireEvent.change(opsInput, { target: { value: "1001, -2002, 3003" } });

    fireEvent.click(screen.getByText("action.save"));

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/platform-config",
        {
          method: "PUT",
          body: {
            bot_username: "urmail_test_bot",
            mode: "webhook",
            webhook_url: "https://mail.example.com/tg/webhook",
            api_base_url: "https://api.telegram.org",
            mini_app_url: "",
            ops_chat_ids: [1001, -2002, 3003],
          },
        },
      );
    });
  });
});
