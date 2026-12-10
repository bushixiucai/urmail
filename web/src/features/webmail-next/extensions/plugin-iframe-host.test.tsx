import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, waitFor } from "@testing-library/react";
import { PluginIframeHost } from "./plugin-iframe-host";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string) => fallback ?? key,
    i18n: { language: "en" },
  }),
}));

describe("PluginIframeHost", () => {
  afterEach(() => {
    cleanup();
    document.documentElement.classList.remove("dark");
    document.documentElement.style.removeProperty("--um-ground");
    vi.restoreAllMocks();
  });

  it("pushes theme CSS variables via postMessage on ready and theme change", async () => {
    document.documentElement.style.setProperty("--um-ground", "#f5f4f0");

    render(
      <PluginIframeHost
        pluginId="ai-assistant"
        entry="index.html"
        title="AI Assistant"
      />,
    );

    const iframe = document.querySelector("iframe") as HTMLIFrameElement;
    expect(iframe).toBeTruthy();

    const postMessageMock = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      value: { postMessage: postMessageMock },
      configurable: true,
    });

    // Simulate iframe ready handshake
    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: iframe.contentWindow as Window,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-ready",
          method: "ready",
        },
      }),
    );

    await waitFor(() => {
      expect(postMessageMock).toHaveBeenCalledWith(
        expect.objectContaining({
          channel: "urmail:plugin-ui-bridge",
          event: "themeChanged",
          theme_mode: "light",
          tokens: expect.objectContaining({
            "--um-ground": "#f5f4f0",
          }),
        }),
        "*",
      );
    });

    postMessageMock.mockClear();

    // Simulate theme change on documentElement
    document.documentElement.classList.add("dark");
    document.documentElement.style.setProperty("--um-ground", "#18181b");

    await waitFor(() => {
      expect(postMessageMock).toHaveBeenCalledWith(
        expect.objectContaining({
          channel: "urmail:plugin-ui-bridge",
          event: "themeChanged",
          theme_mode: "dark",
          tokens: expect.objectContaining({
            "--um-ground": "#18181b",
          }),
        }),
        "*",
      );
    });
  });

  it("includes widgetConfig in getContext response when provided", async () => {
    render(
      <PluginIframeHost
        pluginId="weather-widget"
        context={{ slot: "home" }}
        widgetConfig={{ city: "Tokyo", unit: "metric" }}
      />,
    );

    const iframe = document.querySelector("iframe") as HTMLIFrameElement;
    const postMessageMock = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      value: { postMessage: postMessageMock },
      configurable: true,
    });

    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "null",
        source: iframe.contentWindow as Window,
        data: {
          channel: "urmail:plugin-ui-bridge",
          id: "req-ctx",
          method: "getContext",
        },
      }),
    );

    await waitFor(() => {
      expect(postMessageMock).toHaveBeenCalledWith(
        {
          channel: "urmail:plugin-ui-bridge",
          id: "req-ctx",
          result: {
            slot: "home",
            widgetConfig: { city: "Tokyo", unit: "metric" },
          },
        },
        "*",
      );
    });
  });
});
