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

  it("opens generic approval dialog in platform mode", async () => {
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

  it("displays disabled_incompatible diagnostics and failed contracts", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "legacy-sync",
              plugin_id: "legacy-sync",
              name: "Legacy Sync",
              version: "1.0.0",
              active_version: "1.0.0",
              status: "disabled_incompatible",
              approved_by_operator: true,
              enabled: false,
              incompatible_reason: {
                compatible: false,
                failed_contracts: [
                  {
                    kind: "core_api",
                    id: "mail.send",
                    required: ">=2.0.0",
                    actual: "1.5.0",
                  },
                ],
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
        screen.getByText(
          "page.open_platform.plugins.status_disabled_incompatible",
        ),
      ).toBeTruthy();
    });
    expect(
      screen.getByText(
        "page.open_platform.plugins.incompatible_diagnostics_title",
      ),
    ).toBeTruthy();
    expect(
      screen.getByText(/core_api · mail\.send: >=2\.0\.0 \(1\.5\.0\)/),
    ).toBeTruthy();
  });

  it("triggers one-click restore for ready_to_restore plugins", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "telegram-bot",
              plugin_id: "telegram-bot",
              name: "Telegram Bot",
              version: "2.2.0",
              active_version: "2.2.0",
              status: "ready_to_restore",
              approved_by_operator: true,
              enabled: false,
            },
          ],
        };
      }
      if (path === "/api/open/v1/plugins/telegram-bot/restore") {
        return { ok: true };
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
        screen.getByText("page.open_platform.plugins.restore"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.plugins.restore"));

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/restore",
        {
          method: "POST",
          body: {},
        },
      );
    });
  });

  it("renders safe-mode alert banner when unacked stages exist", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins/safe-mode") {
        return {
          stages: [
            {
              stage: "inbound.filter",
              reason: "repeated_panics",
              entered_at: "2026-12-07T08:00:00Z",
              acked_at: null,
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
        screen.getByText("page.open_platform.plugins.safe_mode_banner_title"),
      ).toBeTruthy();
    });
    expect(screen.getByText("inbound.filter")).toBeTruthy();
    expect(
      screen.getByText("page.open_platform.plugins.ack_safe_mode"),
    ).toBeTruthy();
  });

  it("renders extension dev-mode warning banner when dev_mode is true", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins") {
        return {
          dev_mode: true,
          plugins: [],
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
        screen.getByText("page.open_platform.plugins.dev_mode_banner_title"),
      ).toBeTruthy();
    });
    expect(
      screen.getByText("page.open_platform.plugins.dev_mode_banner_desc"),
    ).toBeTruthy();
  });

  it("displays compatible catalog update badge and triggers one-click upgrade", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins") {
        return {
          plugins: [
            {
              id: "legacy-sync",
              plugin_id: "legacy-sync",
              name: "Legacy Sync",
              version: "1.0.0",
              active_version: "1.0.0",
              status: "disabled_incompatible",
              approved_by_operator: true,
              enabled: false,
            },
          ],
        };
      }
      if (path === "/api/open/v1/plugins/catalog-updates") {
        return {
          updates: [
            {
              id: "legacy-sync",
              kind: "plugin",
              current_version: "1.0.0",
              source_name: "official",
              release: {
                version: "2.0.0",
                digest: "sha256:abc123",
              },
            },
          ],
        };
      }
      if (path === "/api/open/v1/plugins/legacy-sync/upgrade-from-catalog") {
        return { ok: true };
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
        screen.getByText("page.open_platform.plugins.compatible_update_badge"),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.upgrade_from_catalog"),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/legacy-sync/upgrade-from-catalog",
        {
          method: "POST",
          body: {},
        },
      );
    });
  });

  it("toggles per-plugin auto-update preference", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins/telegram-bot/auto-update") {
        return { ok: true };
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
        screen.getByRole("switch", {
          name: "page.open_platform.plugins.auto_update telegram-bot",
        }),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByRole("switch", {
        name: "page.open_platform.plugins.auto_update telegram-bot",
      }),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/auto-update",
        {
          method: "POST",
          body: { auto_update: true },
        },
      );
    });
  });

  it("updates per-plugin domain scope and domain IDs", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins/telegram-bot/domain-scope") {
        return { ok: true };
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
        screen.getByText("page.open_platform.plugins.domain_scope"),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.domain_scope"),
    );

    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.domain_scope_selected"),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.domain_scope_selected"),
    );

    const idsInput = await screen.findByPlaceholderText(
      "page.open_platform.plugins.domain_scope_ids_placeholder",
    );
    fireEvent.change(idsInput, { target: { value: "10, 20, 10" } });
    fireEvent.click(screen.getByText("action.save"));

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/telegram-bot/domain-scope",
        {
          method: "PUT",
          body: {
            domain_scope: "selected",
            domain_ids: [10, 20],
          },
        },
      );
    });
  });

  it("lists capability providers and sets default provider", async () => {
    const baseImpl = mockRequest.getMockImplementation()!;
    mockRequest.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/open/v1/plugins/capabilities") {
        return {
          providers: [
            {
              plugin_id: "alpha-ai",
              version: "1.0.0",
              capability: "ai.assistant@1",
              is_default: true,
              priority: 100,
              enabled: true,
              domain_scope: "all",
            },
            {
              plugin_id: "beta-ai",
              version: "1.2.0",
              capability: "ai.assistant@1",
              is_default: false,
              priority: 50,
              enabled: true,
              domain_scope: "all",
            },
          ],
        };
      }
      if (
        path === "/api/open/v1/plugins/capabilities/ai.assistant%401/default"
      ) {
        return { ok: true };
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
        screen.getByText("page.open_platform.plugins.capabilities"),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.capabilities"),
    );

    await waitFor(() => {
      expect(screen.getByText("beta-ai")).toBeTruthy();
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.capability_set_default"),
    );

    await waitFor(() => {
      expect(mockRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/capabilities/ai.assistant%401/default",
        {
          method: "PUT",
          body: { plugin_id: "beta-ai" },
        },
      );
    });
  });
});
