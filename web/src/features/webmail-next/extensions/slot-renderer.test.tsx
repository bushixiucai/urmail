import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { toast } from "@/components/ui/toast";
import { createPluginUIBridge } from "../../../../../sdk/plugin-ui/index";
import { WebmailNextEntry } from "../webmail-next-entry";
import { PluginIframeHost } from "./plugin-iframe-host";
import { SlotRenderer, type DeclarativeUISlot } from "./slot-renderer";

vi.mock("../webmail-next-workbench", () => ({
  WebmailNextWorkbench: () => <div data-testid="mock-workbench" />,
}));

vi.mock("../components/webmail-session-expired-banner", () => ({
  WebmailSessionExpiredBanner: () => null,
}));

vi.mock("../components/webmail-error-boundary", () => ({
  WebmailErrorBoundary: ({ children }: { children: React.ReactNode }) => (
    <>{children}</>
  ),
}));

vi.mock("react-i18next", () => ({
  initReactI18next: { type: "3rdParty", init: () => {} },
  useTranslation: () => ({
    t: (k: string, defaultOrParams?: unknown) =>
      typeof defaultOrParams === "string" ? defaultOrParams : k,
  }),
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    hasMailboxSession: vi.fn(() => true),
    mailboxRequest: vi.fn(),
  };
});

describe("Declarative SlotRenderer & Opaque-Origin PluginIframeHost", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
    document.documentElement.style.removeProperty("--vellum-ground");
    document.documentElement.style.removeProperty("--skin-accent");
  });

  it("renders declarative slot buttons matching the slot and opens an opaque-origin iframe panel without allow-same-origin", async () => {
    const items: DeclarativeUISlot[] = [
      {
        id: "policy-btn",
        plugin_id: "acme-dlp",
        slot: "webmail.message.toolbar@1",
        label: "Inspect DLP",
        icon: "sparkles",
        action: {
          type: "open_iframe_panel",
          entry: "/ui/index.html#/policy",
          title: "DLP Policy Inspector",
        },
      },
      {
        id: "other-slot-btn",
        plugin_id: "other-plugin",
        slot: "webmail.compose.toolbar@1",
        label: "Other Slot",
        action: {
          type: "open_iframe_panel",
          entry: "ui/other.html",
        },
      },
    ];

    render(
      <SlotRenderer
        slot="webmail.message.toolbar@1"
        items={items}
        context={{ messageUid: 42, folder: "INBOX" }}
      />,
    );

    const btn = screen.getByTestId("slot-item-acme-dlp-policy-btn");
    expect(btn.textContent).toContain("Inspect DLP");
    expect(
      screen.queryByTestId("slot-item-other-plugin-other-slot-btn"),
    ).toBeNull();

    fireEvent.click(btn);

    const dialog = await screen.findByTestId("slot-iframe-dialog-acme-dlp");
    expect(dialog).toBeTruthy();
    expect(dialog.textContent).toContain("DLP Policy Inspector");

    const iframe = screen.getByTestId(
      "plugin-iframe-acme-dlp",
    ) as HTMLIFrameElement;
    expect(iframe.getAttribute("src")).toBe(
      "/_plugin-ui/acme-dlp/ui/index.html#/policy",
    );

    const sandbox = iframe.getAttribute("sandbox") ?? "";
    expect(sandbox).toContain("allow-scripts");
    expect(sandbox).toContain("allow-forms");
    expect(sandbox).not.toContain("allow-same-origin");
  });

  it("never sets allow-same-origin on PluginIframeHost and completes postMessage rpc + getThemeTokens round-trips", async () => {
    document.documentElement.style.setProperty("--vellum-ground", "#faf9f5");
    document.documentElement.style.setProperty("--skin-accent", "#112233");

    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      ok: true,
      summary: "Scanned clean",
    });

    const onAction = vi.fn();
    render(
      <PluginIframeHost
        pluginId="urmail-ai"
        entry="ui/panel.html"
        context={{ folder: "INBOX", uid: 99 }}
        onAction={onAction}
      />,
    );

    const iframe = screen.getByTestId(
      "plugin-iframe-urmail-ai",
    ) as HTMLIFrameElement;
    const sandbox = iframe.getAttribute("sandbox") ?? "";
    expect(sandbox).toBe("allow-scripts allow-forms");
    expect(sandbox).not.toContain("allow-same-origin");
    expect(iframe.getAttribute("src")).toBe(
      "/_plugin-ui/urmail-ai/ui/panel.html",
    );

    const iframeWin = iframe.contentWindow;
    expect(iframeWin).toBeTruthy();

    const bridgeTarget = {
      postMessage: (msg: unknown) => {
        window.dispatchEvent(
          new MessageEvent("message", {
            data: msg,
            source: iframeWin as unknown as MessageEventSource,
          }),
        );
      },
    };

    vi.spyOn(iframeWin!, "postMessage").mockImplementation(
      (payload: unknown) => {
        window.dispatchEvent(
          new MessageEvent("message", {
            data: payload,
            source: bridgeTarget as unknown as MessageEventSource,
          }),
        );
      },
    );

    const bridge = createPluginUIBridge({
      targetWindow: bridgeTarget,
      timeoutMs: 2000,
    });

    try {
      const rpcResult = await bridge.rpc<{ ok: boolean; summary: string }>(
        "POST",
        "/summarize",
        { uid: 99 },
      );
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/urmail-ai/rpc/summarize",
        { method: "POST", body: { uid: 99 } },
      );
      expect(rpcResult).toEqual({ ok: true, summary: "Scanned clean" });

      const tokens = await bridge.getThemeTokens();
      expect(tokens["--vellum-ground"]).toBe("#faf9f5");
      expect(tokens["--skin-accent"]).toBe("#112233");

      const ctx = await bridge.getContext<{ folder: string; uid: number }>();
      expect(ctx).toEqual({ folder: "INBOX", uid: 99 });

      await bridge.emitAction("insert_draft", { text: "Hello" });
      expect(onAction).toHaveBeenCalledWith("insert_draft", { text: "Hello" });

      await act(async () => {
        await bridge.resize(3000);
      });
      await waitFor(() => {
        expect(iframe.style.height).toBe("2000px");
      });

      await act(async () => {
        await bridge.resize(40);
      });
      await waitFor(() => {
        expect(iframe.style.height).toBe("120px");
      });

      const toastSpy = vi.spyOn(toast, "success");
      await bridge.notify("success", "plugin.saved");
      expect(toastSpy).toHaveBeenCalledWith("plugin.saved");
    } finally {
      bridge.destroy();
    }
  });

  it("ignores postMessage events from foreign windows and handles call_plugin_rpc and open_route slots", async () => {
    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({ queued: true });
    const onAction = vi.fn();

    const items: DeclarativeUISlot[] = [
      {
        id: "rpc-btn",
        plugin_id: "telegram-bot",
        slot: "webmail.message.toolbar@1",
        label: "Forward to Telegram",
        action: {
          type: "call_plugin_rpc",
          method: "POST",
          path: "forward",
          body: { target: "chat" },
        },
      },
      {
        id: "route-btn",
        plugin_id: "external-mail",
        slot: "webmail.message.toolbar@1",
        label: "Open Settings",
        action: {
          type: "open_route",
          route: "/webmail?settings=appearance",
        },
      },
    ];

    render(
      <>
        <SlotRenderer
          slot="webmail.message.toolbar@1"
          items={items}
          onAction={onAction}
        />
        <PluginIframeHost pluginId="isolated-plugin" entry="ui/index.html" />
      </>,
    );

    // Foreign source postMessage must be ignored
    const foreignPostMessage = vi.fn();
    window.dispatchEvent(
      new MessageEvent("message", {
        data: { id: "foreign-1", method: "getContext" },
        source: {
          postMessage: foreignPostMessage,
        } as unknown as MessageEventSource,
      }),
    );
    expect(foreignPostMessage).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("slot-item-telegram-bot-rpc-btn"));
    await waitFor(() => {
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/telegram-bot/rpc/forward",
        { method: "POST", body: { target: "chat" } },
      );
    });
    expect(onAction).toHaveBeenCalledWith("call_plugin_rpc", {
      pluginId: "telegram-bot",
      slot: "webmail.message.toolbar@1",
      path: "forward",
      result: { queued: true },
    });

    fireEvent.click(screen.getByTestId("slot-item-external-mail-route-btn"));
    await waitFor(() => {
      expect(onAction).toHaveBeenCalledWith("open_route", {
        pluginId: "external-mail",
        slot: "webmail.message.toolbar@1",
        route: "/webmail?settings=appearance",
      });
    });
  });

  it("injects safe skin CSS tokens on WebmailNextEntry mount, forwards preview/fallback params, and cleans up on unmount", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        theme: {
          theme_type: "skin",
          tokens: {
            light: {
              "--vellum-ground": "#101010",
              "--brand-accent": "4px",
              "--z-index": "9999",
              "bad-key": "ignored",
              "--vellum-unsafe-brace": "red; } body { color: red",
            },
            dark: {
              "--vellum-ground": "#050505",
            },
          },
        },
      }),
    });
    vi.stubGlobal("fetch", fetchMock);

    try {
      const { unmount } = render(
        <MemoryRouter
          initialEntries={["/webmail?fallback_theme=1&preview_theme=ocean"]}
        >
          <WebmailNextEntry />
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(fetchMock).toHaveBeenCalledWith(
          "/api/v1/mailbox/theme/bootstrap?fallback_theme=1&preview_theme=ocean",
          expect.objectContaining({ method: "GET" }),
        );
      });

      await waitFor(() => {
        const styleEl = document.getElementById("urmail-theme-tokens");
        expect(styleEl).not.toBeNull();
        expect(styleEl?.textContent).toContain("--vellum-ground: #101010;");
      });
      const styleText =
        document.getElementById("urmail-theme-tokens")?.textContent ?? "";
      expect(styleText).toContain("--brand-accent: 4px;");
      expect(styleText).toContain(":root.dark, .dark");
      expect(styleText).toContain("--vellum-ground: #050505;");
      expect(styleText).not.toContain("--z-index");
      expect(styleText).not.toContain("bad-key");
      expect(styleText).not.toContain("--vellum-unsafe-brace");

      unmount();
      expect(document.getElementById("urmail-theme-tokens")).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("ignores 404 or network errors from /api/v1/mailbox/theme/bootstrap gracefully", async () => {
    const fetchMock = vi.fn().mockRejectedValue(new Error("Network failure"));
    vi.stubGlobal("fetch", fetchMock);

    try {
      render(
        <MemoryRouter initialEntries={["/webmail"]}>
          <WebmailNextEntry />
        </MemoryRouter>,
      );

      await waitFor(() => {
        expect(fetchMock).toHaveBeenCalledWith(
          "/api/v1/mailbox/theme/bootstrap",
          expect.objectContaining({ method: "GET" }),
        );
      });
      expect(screen.getByTestId("mock-workbench")).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
