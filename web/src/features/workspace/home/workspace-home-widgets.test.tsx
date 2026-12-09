import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, fireEvent } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { WorkspaceHomeWidgets } from "./workspace-home-widgets";
import type { NormalizedWorkspaceAppItem } from "@/features/workspace/apps/workspace-apps-page";
import { ApiRequestError } from "@/lib/api/client";

const mockMailboxRequest = vi.fn();

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: (...args: unknown[]) => mockMailboxRequest(...args),
  getMailboxAddress: () => "alice@example.com",
}));

vi.mock("@/features/workspace/apps/workspace-app-frame", () => ({
  WorkspaceAppFrame: ({
    pluginId,
    borderless,
    entry,
  }: {
    pluginId: string;
    borderless?: boolean;
    entry?: string;
  }) => (
    <div
      data-testid={`mock-app-frame-${pluginId}`}
      data-borderless={borderless ? "true" : "false"}
      data-entry={entry ?? ""}
    />
  ),
}));

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

const SAMPLE_APPS: NormalizedWorkspaceAppItem[] = [
  {
    plugin_id: "ai-assistant",
    name: "AI Assistant",
    connected: true,
    needs_consent: false,
    delegated_scopes: ["mail:read"],
    home_widgets: [
      {
        id: "digest",
        title_key: "AI Digest",
        icon: "sparkles",
        size: "2x1",
        kind: "declarative",
        rpc_path: "/widgets/digest",
      },
      {
        id: "mini-panel",
        title_key: "Mini Panel",
        icon: "blocks",
        size: "1x1",
        kind: "iframe",
        iframe_url: "/widgets/mini.html",
      },
    ],
  },
];

describe("WorkspaceHomeWidgets", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders nothing when no plugin declares home_widgets", () => {
    const { container } = renderWithProviders(
      <WorkspaceHomeWidgets apps={[]} mailboxScope="alice@example.com" />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("renders declarative and iframe widgets and handles customize popover", async () => {
    mockMailboxRequest.mockImplementation(
      async (url: string, init?: { method?: string; body?: unknown }) => {
        if (url === "/api/v1/mailbox/preferences/appearance") {
          if (init?.method === "PATCH") {
            return { preferences: init.body };
          }
          return {
            preferences: {
              home_widgets: [
                { id: "plugin:ai-assistant:digest", enabled: true, order: 1 },
                {
                  id: "plugin:ai-assistant:mini-panel",
                  enabled: true,
                  order: 2,
                },
              ],
            },
          };
        }
        if (url === "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest") {
          return {
            title: "Morning Digest",
            value: 12,
            subtitle: "Unread priority threads",
            badge: "Today",
            action_route: "/workspace/mail",
          };
        }
        return {};
      },
    );

    renderWithProviders(
      <WorkspaceHomeWidgets
        apps={SAMPLE_APPS}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Morning Digest")).toBeTruthy();
      expect(screen.getByText("12")).toBeTruthy();
      expect(screen.getByText("Today")).toBeTruthy();
    });

    const frame = screen.getByTestId("mock-app-frame-ai-assistant");
    expect(frame.getAttribute("data-borderless")).toBe("true");

    fireEvent.click(screen.getByTestId("customize-home-widgets-btn"));
    expect(screen.getByTestId("home-widgets-edit-bar")).toBeTruthy();

    fireEvent.click(
      screen.getByTestId("widget-hide-plugin:ai-assistant:mini-panel"),
    );
    fireEvent.click(screen.getByTestId("save-home-widgets-btn"));

    await waitFor(() => {
      expect(mockMailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/preferences/appearance",
        expect.objectContaining({
          method: "PATCH",
          body: {
            home_widgets: [
              {
                id: "plugin:ai-assistant:digest",
                enabled: true,
                order: 1,
                size: "2x1",
              },
              {
                id: "plugin:ai-assistant:mini-panel",
                enabled: false,
                order: 2,
                size: "1x1",
              },
            ],
          },
        }),
      );
    });
  });

  it("shows Authorize button on 403 PLUGIN_CONSENT_REQUIRED", async () => {
    mockMailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/preferences/appearance") {
        return { preferences: {} };
      }
      if (url === "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest") {
        throw new ApiRequestError(403, {
          error: {
            code: "PLUGIN_CONSENT_REQUIRED",
            message: "Consent required",
            params: {
              plugin_id: "ai-assistant",
              required_scopes: ["mail:read"],
            },
          },
        });
      }
      return {};
    });

    renderWithProviders(
      <WorkspaceHomeWidgets
        apps={[
          {
            ...SAMPLE_APPS[0],
            home_widgets: [SAMPLE_APPS[0].home_widgets![0]],
          },
        ]}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId("widget-authorize-ai-assistant-digest"),
      ).toBeTruthy();
    });
  });

  it("hides declarative widget when RPC returns visible: false and respects default_enabled: false", async () => {
    mockMailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/preferences/appearance") {
        return { preferences: {} };
      }
      if (url === "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest") {
        return { visible: false, title: "Hidden Digest" };
      }
      return {};
    });

    renderWithProviders(
      <WorkspaceHomeWidgets
        apps={[
          {
            ...SAMPLE_APPS[0],
            home_widgets: [
              SAMPLE_APPS[0].home_widgets![0],
              {
                ...SAMPLE_APPS[0].home_widgets![1],
                default_enabled: false,
              },
            ],
          },
        ]}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(mockMailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest",
      );
    });

    await waitFor(() => {
      expect(
        screen.queryByTestId("home-widget-ai-assistant-digest"),
      ).toBeNull();
    });
    expect(
      screen.queryByTestId("home-widget-ai-assistant-mini-panel"),
    ).toBeNull();
  });

  it("merges core + plugin widgets in masonry columns, supports config_schema form, kpi slot, and reset layout", async () => {
    mockMailboxRequest.mockImplementation(
      async (url: string, init?: { method?: string; body?: unknown }) => {
        if (url === "/api/v1/mailbox/preferences/appearance") {
          if (init?.method === "PATCH") {
            return { preferences: init.body };
          }
          return { preferences: {} };
        }
        if (
          url.startsWith(
            "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest",
          )
        ) {
          return { title: "Morning Digest", value: 7 };
        }
        if (
          url.startsWith("/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/kpi")
        ) {
          return { title: "AI Quota", value: "12/30" };
        }
        return {};
      },
    );

    renderWithProviders(
      <WorkspaceHomeWidgets
        coreWidgets={[
          {
            id: "core:kpi-unread",
            titleKey: "Unread",
            slot: "kpi",
            defaultSize: "1x1",
            render: () => <div data-testid="core-kpi-card">4</div>,
          },
          {
            id: "core:unread-mail",
            titleKey: "Recent Mail",
            defaultSize: "2x1",
            defaultConfig: { limit: 5 },
            configSchema: {
              type: "object",
              properties: {
                limit: { type: "number", title: "Limit", default: 5 },
              },
            },
            render: ({ config }) => (
              <div data-testid="core-mail-card">
                limit:{String(config.limit)}
              </div>
            ),
          },
        ]}
        apps={[
          {
            ...SAMPLE_APPS[0],
            home_widgets: [
              {
                ...SAMPLE_APPS[0].home_widgets![0],
                config_schema: {
                  type: "object",
                  properties: {
                    mode: { type: "string", title: "Mode", default: "brief" },
                  },
                },
              },
              {
                id: "ai-kpi",
                title_key: "AI Quota",
                slot: "kpi",
                kind: "declarative",
                rpc_path: "/widgets/kpi",
              },
            ],
          },
        ]}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("core-kpi-card").textContent).toBe("4");
      expect(screen.getByTestId("core-mail-card").textContent).toBe("limit:5");
      expect(screen.getByText("Morning Digest")).toBeTruthy();
      expect(screen.getByText("12/30")).toBeTruthy();
    });

    // Masonry columns & KPI grid are both rendered, and size toggle is removed
    expect(screen.getByTestId("home-kpi-widgets-grid")).toBeTruthy();
    expect(screen.getByTestId("home-widgets-col-0")).toBeTruthy();

    fireEvent.click(screen.getByTestId("customize-home-widgets-btn"));
    expect(
      screen.queryByTestId("widget-size-toggle-core:unread-mail"),
    ).toBeNull();

    // Open plugin widget config form and save config
    fireEvent.click(
      screen.getByTestId("widget-configure-plugin:ai-assistant:digest"),
    );
    expect(
      screen.getByTestId("widget-config-form-plugin:ai-assistant:digest"),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByTestId("widget-config-save-plugin:ai-assistant:digest"),
    );
    await waitFor(() => {
      expect(
        (screen.getByTestId("reset-home-widgets-btn") as HTMLButtonElement)
          .disabled,
      ).toBe(false);
      expect(
        screen.queryByTestId("widget-config-form-plugin:ai-assistant:digest"),
      ).toBeNull();
    });

    // Reset layout & Done
    fireEvent.click(screen.getByTestId("reset-home-widgets-btn"));
    fireEvent.click(screen.getByTestId("save-home-widgets-btn"));
    await waitFor(() => {
      expect(mockMailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/preferences/appearance",
        expect.objectContaining({
          method: "PATCH",
          body: { home_widgets: [] },
        }),
      );
    });
  });

  it("deduplicates actions and suppresses redundant footer action_route link when actions exist", async () => {
    mockMailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/preferences/appearance") {
        return { preferences: {} };
      }
      if (
        url.startsWith(
          "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest",
        )
      ) {
        return {
          title: "AI Assistant",
          value: "0 / 30",
          action_route: "/workspace/settings?tab=plugin:ai-assistant",
          action_label: "AI Settings",
          actions: [
            {
              id: "open_mail",
              label: "Open Mail",
              route: "/workspace/mail",
              variant: "outline",
            },
            {
              id: "open_settings",
              label: "AI Settings",
              route: "/workspace/settings?tab=plugin:ai-assistant",
              variant: "ghost",
            },
            {
              id: "dup_settings",
              label: "AI Settings",
              route: "/workspace/settings?tab=plugin:ai-assistant",
              variant: "ghost",
            },
          ],
        };
      }
      if (url.startsWith("/api/v1/mailbox/plugins/telegram-bot/rpc/widget")) {
        return {
          title: "Telegram Bot",
          action_route: "/workspace/settings?tab=plugin:telegram-bot",
          action_label: "Manage Notifications",
        };
      }
      return {};
    });

    renderWithProviders(
      <WorkspaceHomeWidgets
        apps={[
          {
            ...SAMPLE_APPS[0],
            home_widgets: [SAMPLE_APPS[0].home_widgets![0]],
          },
          {
            plugin_id: "telegram-bot",
            id: "telegram-bot",
            name: "Telegram Bot",
            connected: true,
            granted_scopes: [],
            home_widgets: [
              {
                id: "telegram_link",
                title_key: "Telegram Bot",
                kind: "declarative",
                rpc_path: "/widget",
              },
            ],
          },
        ]}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Open Mail")).toBeTruthy();
      expect(screen.getByText("Manage Notifications")).toBeTruthy();
    });

    // Duplicate "AI Settings" entries and redundant footer link should collapse to 1
    expect(screen.getAllByText("AI Settings")).toHaveLength(1);
    // Widget without actions still renders its footer action_route link
    expect(screen.getAllByText("Manage Notifications")).toHaveLength(1);
  });
});
