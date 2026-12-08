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
  }: {
    pluginId: string;
    borderless?: boolean;
  }) => (
    <div
      data-testid={`mock-app-frame-${pluginId}`}
      data-borderless={borderless ? "true" : "false"}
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
                { id: "digest", enabled: true, order: 1 },
                { id: "mini-panel", enabled: true, order: 2 },
              ],
            },
          };
        }
        if (
          url === "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest"
        ) {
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
    expect(screen.getByTestId("customize-home-widgets-popover")).toBeTruthy();

    fireEvent.click(screen.getByTestId("widget-toggle-mini-panel"));

    await waitFor(() => {
      expect(mockMailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/preferences/appearance",
        expect.objectContaining({
          method: "PATCH",
          body: {
            home_widgets: [
              { id: "digest", enabled: true, order: 1 },
              { id: "mini-panel", enabled: false, order: 2 },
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
      if (
        url === "/api/v1/mailbox/plugins/ai-assistant/rpc/widgets/digest"
      ) {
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
});
