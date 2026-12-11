import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, fireEvent } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import {
  WorkspaceHomeWidgets,
  type CoreHomeWidgetDefinition,
} from "./workspace-home-widgets";

const mockMailboxRequest = vi.fn();

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: (...args: unknown[]) => mockMailboxRequest(...args),
  getMailboxAddress: () => "alice@example.com",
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

const CORE_WIDGETS: CoreHomeWidgetDefinition[] = [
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
      <div data-testid="core-mail-card">limit:{String(config.limit)}</div>
    ),
  },
];

describe("WorkspaceHomeWidgets", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockMailboxRequest.mockImplementation(
      async (url: string, init?: { method?: string; body?: unknown }) => {
        if (url === "/api/v1/mailbox/preferences/appearance") {
          if (init?.method === "PATCH") {
            return { preferences: init.body };
          }
          return { preferences: {} };
        }
        return {};
      },
    );
  });

  it("renders nothing when there are no core widgets", () => {
    const { container } = renderWithProviders(
      <WorkspaceHomeWidgets mailboxScope="alice@example.com" />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("does not request plugin widget RPC endpoints", async () => {
    renderWithProviders(
      <WorkspaceHomeWidgets
        coreWidgets={CORE_WIDGETS}
        mailboxScope="alice@example.com"
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("core-mail-card")).toBeTruthy();
    });
    const urls = mockMailboxRequest.mock.calls.map((call) => String(call[0]));
    expect(urls.some((url) => url.includes("/plugins/"))).toBe(false);
  });

  it("renders approved provider widgets, retries one failed provider without disturbing the others", async () => {
    let attempts = 0;
    mockMailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/workspace/widgets") {
        return {
          widgets: [
            {
              plugin_id: "mail-stats",
              id: "unread",
              name: "Mail",
              size: "1x1",
            },
            {
              plugin_id: "calendar",
              id: "upcoming",
              name: "Calendar",
              size: "2x1",
            },
          ],
        };
      }
      if (url.endsWith("/mail-stats/unread")) {
        return {
          title: "Unread mail",
          count: 0,
          items: [{ title: "Browse mail", link: "/workspace/mail" }],
        };
      }
      if (url.endsWith("/calendar/upcoming")) {
        if (++attempts === 1) throw new Error("Provider unavailable");
        return { title: "Later today", count: 2 };
      }
      return { preferences: {} };
    });
    renderWithProviders(
      <WorkspaceHomeWidgets
        coreWidgets={CORE_WIDGETS}
        mailboxScope="alice@example.com"
      />,
    );
    expect(
      (await screen.findByRole("link", { name: "Browse mail" })).getAttribute(
        "href",
      ),
    ).toBe("/workspace/mail");
    const failed = await screen.findByRole("alert");
    fireEvent.click(failed.closest("section")!.querySelector("button")!);
    expect(await screen.findByText("Later today")).toBeTruthy();
    expect(screen.getByText("Unread mail")).toBeTruthy();
    expect(attempts).toBe(2);
  });

  it("renders core widgets in KPI strip and 7:5 2-column layout, supports size toggle, config_schema form and reset layout", async () => {
    renderWithProviders(
      <WorkspaceHomeWidgets
        coreWidgets={CORE_WIDGETS}
        mailboxScope="alice@example.com"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("core-kpi-card").textContent).toBe("4");
      expect(screen.getByTestId("core-mail-card").textContent).toBe("limit:5");
    });

    // Single-container KPI strip & overview column are rendered
    expect(screen.getByTestId("home-kpi-widgets-grid")).toBeTruthy();
    expect(screen.getByTestId("home-widgets-col-0")).toBeTruthy();

    fireEvent.click(screen.getByTestId("customize-home-widgets-btn"));
    const sizeToggle = screen.getByTestId(
      "widget-size-toggle-core:unread-mail",
    );
    expect(sizeToggle.textContent).toBe("2x1");
    fireEvent.click(sizeToggle);
    expect(
      screen.getByTestId("widget-size-toggle-core:unread-mail").textContent,
    ).toBe("1x1");

    // Open the widget config form and save config
    fireEvent.click(screen.getByTestId("widget-configure-core:unread-mail"));
    expect(
      screen.getByTestId("widget-config-form-core:unread-mail"),
    ).toBeTruthy();
    fireEvent.click(screen.getByTestId("widget-config-save-core:unread-mail"));
    await waitFor(() => {
      expect(
        (screen.getByTestId("reset-home-widgets-btn") as HTMLButtonElement)
          .disabled,
      ).toBe(false);
      expect(
        screen.queryByTestId("widget-config-form-core:unread-mail"),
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
});
