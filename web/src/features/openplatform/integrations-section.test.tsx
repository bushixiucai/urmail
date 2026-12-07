import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { IntegrationsSection } from "./integrations-section";

const mockRequest = vi.fn();

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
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
                name: "Telegram Bot",
                version: "2.1.0",
                active_version: "2.1.0",
                status: "running",
                approved_by_operator: false,
                enabled: false,
                manifest: {
                  id: "telegram-bot",
                  name: "Telegram Bot",
                  version: "2.1.0",
                  publisher: "urmail-official",
                  scopes: ["ops:read"],
                  delegated_scopes: ["mail:read"],
                  allowed_hosts: ["api.telegram.org"],
                  actions: [
                    {
                      id: "test",
                      label_key: "plugin.telegram.action.test",
                      kind: "primary",
                    },
                  ],
                  config_schema: {
                    type: "object",
                    properties: {
                      bot_token: {
                        type: "string",
                        title: "Bot Token",
                        format: "password",
                      },
                      mode: {
                        type: "string",
                        title: "Mode",
                        default: "webhook",
                      },
                    },
                  },
                },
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
        if (path === "/api/open/v1/plugins/telegram-bot/config") {
          if (init?.method === "PUT") {
            return { ok: true };
          }
          return {
            config: {
              bot_token: "********",
              mode: "webhook",
            },
            configured_fields: ["bot_token"],
          };
        }
        if (path === "/api/open/v1/plugins/telegram-bot/actions/test") {
          return {
            ok: true,
            message_key: "plugin.telegram.action.test_ok",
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
    render(
      <MemoryRouter>
        <IntegrationsSection />
      </MemoryRouter>,
    );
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

  it("opens generic approval dialog and oauth_app from install in platform mode", async () => {
    render(
      <MemoryRouter>
        <IntegrationsSection />
      </MemoryRouter>,
    );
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
      expect(
        screen.getByText("page.open_platform.plugins.approval_title"),
      ).toBeTruthy();
    });
    fireEvent.click(
      screen.getByText("page.open_platform.plugins.approval_confirm"),
    );
    fireEvent.click(
      screen.getByText("page.open_platform.plugins.approval_proceed"),
    );
    await waitFor(() => {
      expect(screen.getByText("page.open_platform.step_up.title")).toBeTruthy();
    });
  });

  it("opens generic schema config dialog, saves config, and runs manifest action", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "telegram-bot",
              plugin_id: "telegram-bot",
              name: "Telegram Bot",
              version: "2.1.0",
              active_version: "2.1.0",
              status: "running",
              approved_by_operator: true,
              enabled: true,
              config: {
                bot_token: "********",
                mode: "webhook",
              },
              manifest: {
                id: "telegram-bot",
                name: "Telegram Bot",
                version: "2.1.0",
                publisher: "urmail-official",
                scopes: ["ops:read"],
                delegated_scopes: ["mail:read"],
                allowed_hosts: ["api.telegram.org"],
                actions: [
                  {
                    id: "test",
                    label_key: "plugin.telegram.action.test",
                    kind: "primary",
                  },
                ],
                config_schema: {
                  type: "object",
                  properties: {
                    bot_token: {
                      type: "string",
                      title: "Bot Token",
                      format: "password",
                    },
                    mode: {
                      type: "string",
                      title: "Mode",
                      default: "webhook",
                    },
                  },
                },
              },
            },
          ],
        };
      }
      return baseImpl(path, init as { method?: string });
    });

    render(
      <MemoryRouter>
        <IntegrationsSection />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.configure"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByText("plugin.telegram.action.test"));
    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/actions/test",
        { method: "POST" },
      );
    });

    fireEvent.click(screen.getByText("page.open_platform.plugins.configure"));

    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.secret_configured"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByText("action.save"));

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/config",
        {
          method: "PUT",
          body: {
            bot_token: "********",
            mode: "webhook",
          },
        },
      );
    });
  });
});
