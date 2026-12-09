import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import { PluginSchemaSettings } from "./plugin-schema-settings";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (k: string, opts?: unknown) =>
      typeof opts === "string"
        ? opts
        : (((opts as Record<string, unknown> | undefined)?.defaultValue as
            string | undefined) ?? k),
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: mocks.mailboxRequest,
  getMailboxAddress: () => "member@acme.test",
}));

vi.mock("@/components/ui/toast", () => ({
  toast: Object.assign(vi.fn(), {
    success: mocks.toastSuccess,
    error: mocks.toastError,
    warning: vi.fn(),
  }),
}));

const SAMPLE_SCHEMA: Record<string, unknown> = {
  type: "object",
  "x-endpoint": "/user-settings",
  "x-method": "PATCH",
  "x-sections": [
    {
      id: "general",
      title: "General",
      fields: ["enabled", "chat_id"],
      "x-actions": [
        {
          id: "generate_link_code",
          label: "Generate Link Code",
          rpc_path: "/link-code",
          method: "POST",
        },
      ],
    },
  ],
  properties: {
    enabled: {
      type: "boolean",
      title: "Enable Notifications",
      default: false,
    },
    chat_id: {
      type: "string",
      title: "Chat ID",
      "x-visible-when": { field: "enabled", equals: true },
    },
  },
};

function renderSchemaSettings(onAction = vi.fn()) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <PluginSchemaSettings
        pluginId="telegram-bot"
        pluginName="Telegram Bot"
        schema={SAMPLE_SCHEMA}
        onAction={onAction}
      />
    </QueryClientProvider>,
  );
}

describe("PluginSchemaSettings", () => {
  beforeEach(() => {
    mocks.mailboxRequest.mockReset();
    mocks.toastSuccess.mockReset();
    mocks.toastError.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("loads initial values, evaluates x-visible-when, saves via PATCH, and runs x-actions", async () => {
    mocks.mailboxRequest.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings" &&
          init?.method === "GET"
        ) {
          return { enabled: false, chat_id: "" };
        }
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings" &&
          init?.method === "PATCH"
        ) {
          return { enabled: true, chat_id: "123456" };
        }
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/link-code" &&
          init?.method === "POST"
        ) {
          return { link_code: "TG-9988", message: "Code generated" };
        }
        return {};
      },
    );

    renderSchemaSettings();

    const switchEl = await screen.findByTestId("plugin-schema-field-enabled");
    expect(screen.queryByTestId("plugin-schema-field-chat_id")).toBeNull();

    fireEvent.click(switchEl);
    const chatInput = await screen.findByTestId("plugin-schema-field-chat_id");
    fireEvent.change(chatInput, { target: { value: "123456" } });

    fireEvent.click(screen.getByTestId("plugin-schema-save-telegram-bot"));
    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings",
        {
          method: "PATCH",
          body: { enabled: true, chat_id: "123456" },
        },
      );
    });

    fireEvent.click(
      screen.getByTestId("plugin-schema-action-generate_link_code"),
    );
    await waitFor(() => {
      expect(screen.getByTestId("plugin-schema-action-result")).toBeTruthy();
      expect(screen.getByText("TG-9988")).toBeTruthy();
    });
  });

  it("opens PluginConsentDialog on 403 PLUGIN_CONSENT_REQUIRED", async () => {
    mocks.mailboxRequest.mockRejectedValueOnce(
      new ApiRequestError(403, {
        error: {
          code: "PLUGIN_CONSENT_REQUIRED",
          message: "Plugin consent required",
          params: {
            plugin_id: "telegram-bot",
            plugin_name: "Telegram Bot",
            required_scopes: ["mail:read"],
          },
        },
      }),
    );

    renderSchemaSettings();

    await waitFor(() => {
      expect(screen.getByTestId("plugin-consent-dialog")).toBeTruthy();
    });
  });

  it("renders x-status-endpoint card, unlinks accounts, invalidates queries, and dispatches state-changed event", async () => {
    let statusCalls = 0;
    let settingsCalls = 0;
    mocks.mailboxRequest.mockImplementation(
      async (url: string, init?: RequestInit) => {
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings" &&
          init?.method === "GET"
        ) {
          settingsCalls += 1;
          return { enabled: true, chat_id: "1001" };
        }
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/status" &&
          init?.method === "GET"
        ) {
          statusCalls += 1;
          return {
            configured: true,
            bot_username: "urmail_test_bot",
            links: [{ id: "link-1", username: "alice_tg", chat_id: "1001" }],
          };
        }
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/links/link-1" &&
          init?.method === "DELETE"
        ) {
          return { ok: true };
        }
        if (
          url === "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings" &&
          init?.method === "PATCH"
        ) {
          return { enabled: false, chat_id: "1001" };
        }
        return {};
      },
    );

    const events: string[] = [];
    const onStateChanged = (ev: Event) => {
      events.push((ev as CustomEvent<{ pluginId: string }>).detail.pluginId);
    };
    window.addEventListener("urmail:plugin-state-changed", onStateChanged);

    try {
      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      render(
        <QueryClientProvider client={qc}>
          <PluginSchemaSettings
            pluginId="telegram-bot"
            pluginName="Telegram Bot"
            schema={{
              ...SAMPLE_SCHEMA,
              "x-status-endpoint": "/status",
            }}
          />
        </QueryClientProvider>,
      );

      await waitFor(() => {
        expect(
          screen.getByTestId("plugin-schema-status-telegram-bot"),
        ).toBeTruthy();
      });
      expect(
        screen.getByTestId("plugin-schema-status-badge-telegram-bot")
          .textContent,
      ).toBe("已配置运行中");
      expect(screen.getByText("@urmail_test_bot")).toBeTruthy();
      expect(screen.getByText("@alice_tg")).toBeTruthy();

      const prevStatusCalls = statusCalls;
      const prevSettingsCalls = settingsCalls;
      fireEvent.click(screen.getByTestId("plugin-schema-unlink-link-1"));
      expect(mocks.mailboxRequest).not.toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/links/link-1",
        { method: "DELETE" },
      );
      fireEvent.click(
        screen.getByTestId("plugin-schema-unlink-confirm-link-1"),
      );

      await waitFor(() => {
        expect(mocks.mailboxRequest).toHaveBeenCalledWith(
          "/api/v1/mailbox/plugins/telegram-bot/rpc/links/link-1",
          { method: "DELETE" },
        );
        expect(statusCalls).toBeGreaterThan(prevStatusCalls);
        expect(settingsCalls).toBeGreaterThan(prevSettingsCalls);
      });
      expect(events).toContain("telegram-bot");

      const switchEl = await screen.findByTestId("plugin-schema-field-enabled");
      fireEvent.click(switchEl);
      fireEvent.click(screen.getByTestId("plugin-schema-save-telegram-bot"));

      await waitFor(() => {
        expect(events.length).toBeGreaterThanOrEqual(2);
      });
    } finally {
      window.removeEventListener("urmail:plugin-state-changed", onStateChanged);
    }
  });

  it("requires two-step confirmation for destructive x-actions", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/user-settings") {
        return { enabled: true };
      }
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/unlink") {
        return { ok: true };
      }
      return {};
    });

    const schemaWithDestructive = {
      type: "object",
      "x-endpoint": "/user-settings",
      "x-actions": [
        {
          id: "unlink",
          label: "Unlink Telegram",
          rpc_path: "/unlink",
          method: "POST",
          variant: "destructive",
        },
      ],
      properties: {
        enabled: { type: "boolean", title: "Enabled", default: true },
      },
    };

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <PluginSchemaSettings
          pluginId="telegram-bot"
          schema={schemaWithDestructive}
        />
      </QueryClientProvider>,
    );

    const triggerBtn = await screen.findByTestId("plugin-schema-action-unlink");
    fireEvent.click(triggerBtn);
    expect(mocks.mailboxRequest).not.toHaveBeenCalledWith(
      "/api/v1/mailbox/plugins/telegram-bot/rpc/unlink",
      expect.anything(),
    );

    fireEvent.click(screen.getByTestId("plugin-schema-action-confirm-unlink"));
    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/unlink",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("renders external_username and external_chat_id in status links and sends action body", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/preferences") {
        return { provider: "openai" };
      }
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/status") {
        return {
          configured: true,
          bot_username: "urmail_email_bot",
          links: [
            {
              id: 1,
              external_username: "tigerton_lee",
              external_chat_id: 5131924767,
            },
          ],
        };
      }
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/consent") {
        return { ok: true };
      }
      return {};
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <PluginSchemaSettings
          pluginId="telegram-bot"
          schema={{
            type: "object",
            "x-endpoint": "/preferences",
            "x-status-endpoint": "/status",
            "x-actions": [
              {
                id: "allow_cloud_ai",
                label: "Allow Cloud AI",
                rpc_path: "/consent",
                method: "POST",
                body: { allow_cloud: true },
              },
            ],
            properties: {
              provider: {
                type: "string",
                title: "Provider",
                enum: ["openai", "ollama"],
                "x-enum-labels": {
                  openai: "OpenAI / Compatible",
                  ollama: "Ollama",
                },
              },
            },
          }}
        />
      </QueryClientProvider>,
    );

    expect(await screen.findByText("@tigerton_lee")).toBeTruthy();
    expect(screen.getByText("Chat ID: 5131924767")).toBeTruthy();
    expect(screen.getByText("OpenAI / Compatible")).toBeTruthy();

    fireEvent.click(screen.getByTestId("plugin-schema-action-allow_cloud_ai"));
    await waitFor(() => {
      expect(mocks.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/consent",
        expect.objectContaining({
          method: "POST",
          body: { allow_cloud: true },
        }),
      );
    });
  });
});
