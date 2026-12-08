import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PluginSlotHost } from "./plugin-slot-host";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (k: string, opts?: unknown) =>
      typeof opts === "string"
        ? opts
        : (((opts as Record<string, unknown> | undefined)?.defaultValue as
            | string
            | undefined) ?? k),
    i18n: { language: "en" },
  }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  mailboxRequest: vi.fn(),
  getMailboxAddress: () => "member@acme.test",
  getMailboxToken: () => "tok",
}));

afterEach(() => {
  cleanup();
});

function renderWithQuery(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

describe("PluginSlotHost", () => {
  it("forwards non-navigation actions (e.g. insert_text) from iframe modal to onAction", async () => {
    const onAction = vi.fn();
    renderWithQuery(
      <PluginSlotHost
        slot="workspace.mail.compose.toolbar@1"
        slots={[
          {
            plugin_id: "urmail-ai",
            slot: "workspace.mail.compose.toolbar@1",
            label: "AI Draft",
            entry: "ui/compose.html",
          },
        ]}
        onAction={onAction}
      />,
    );

    fireEvent.click(screen.getByTestId("plugin-slot-btn-urmail-ai"));
    const iframe = (await screen.findByTestId(
      "plugin-iframe-urmail-ai",
    )) as HTMLIFrameElement;
    const fakeSource = {} as Window;
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: fakeSource,
    });

    window.dispatchEvent(
      new MessageEvent("message", {
        source: fakeSource,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-1",
          method: "emitAction",
          params: {
            type: "insert_text",
            payload: { text: "Hello from plugin" },
          },
        },
      }),
    );

    await waitFor(() => {
      expect(onAction).toHaveBeenCalledWith("insert_text", {
        text: "Hello from plugin",
      });
    });
  });

  it("does not render unconsented banner iframes and hides banner wrapper until resize(h > 0)", async () => {
    renderWithQuery(
      <PluginSlotHost
        slot="workspace.mail.message.banner@1"
        slots={[
          {
            plugin_id: "unconsented-plugin",
            slot: "workspace.mail.message.banner@1",
            entry: "ui/banner.html",
            consent_required: true,
            granted: false,
          },
          {
            plugin_id: "consented-plugin",
            slot: "workspace.mail.message.banner@1",
            entry: "ui/banner.html",
            consent_required: true,
            granted: true,
          },
        ]}
      />,
    );

    expect(screen.queryByTestId("plugin-iframe-unconsented-plugin")).toBeNull();
    const wrapper = screen.getByTestId(
      "plugin-slot-banner-wrapper-consented-plugin",
    );
    expect(wrapper.className).toContain("h-0");

    const iframe = screen.getByTestId(
      "plugin-iframe-consented-plugin",
    ) as HTMLIFrameElement;
    const fakeSource = {} as Window;
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: fakeSource,
    });

    window.dispatchEvent(
      new MessageEvent("message", {
        source: fakeSource,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-resize",
          method: "resize",
          params: { height: 72 },
        },
      }),
    );

    await waitFor(() => {
      expect(wrapper.className).not.toContain("h-0");
    });
  });
});
