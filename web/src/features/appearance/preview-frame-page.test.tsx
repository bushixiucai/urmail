import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PreviewFramePage } from "./preview-frame-page";
import type { PreviewFrameSnapshot } from "./types";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? _key,
    i18n: { language: "en" },
  }),
}));

describe("PreviewFramePage", () => {
  beforeEach(() => {
    document.documentElement.classList.remove("dark");
    document.getElementById("urmail-preview-tokens")?.remove();
  });

  afterEach(() => {
    cleanup();
    document.documentElement.classList.remove("dark");
    document.getElementById("urmail-preview-tokens")?.remove();
  });

  it("ignores cross-origin postMessage events", () => {
    render(<PreviewFramePage />);
    const root = screen.getByTestId("preview-frame-root");
    expect(root.getAttribute("data-view")).toBe("webmail");
    expect(root.className).not.toContain("um-shell");

    const crossOriginSnapshot: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "login",
      colorMode: "dark",
      viewport: "mobile",
      themeId: "builtin-default",
      identity: { site_name: "Evil Mail" },
      options: {},
    };

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "https://evil.example",
          data: crossOriginSnapshot,
        }),
      );
    });

    expect(
      screen.getByTestId("preview-frame-root").getAttribute("data-view"),
    ).toBe("webmail");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    expect(screen.queryByText("Evil Mail")).toBeNull();
  });

  it("applies same-origin snapshot for webmail layout, tokens, and dark mode", () => {
    render(<PreviewFramePage />);

    const snapshot: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "webmail",
      colorMode: "dark",
      viewport: "mobile",
      themeId: "builtin-default",
      tokens: {
        light: { "--um-ink": "#111111" },
        dark: { "--um-ink": "#f4f4f5" },
      },
      identity: {
        site_name: "Acme Mail",
        primary_color_light: "#e11d48",
        primary_color_dark: "#fb7185",
      },
      options: {
        radius: "rounded",
        font_stack: "serif",
        layout: {
          sidebar: "rail",
          list_row: "card",
          reading_pane: "card",
          compose: "modal",
          topbar: "merged",
        },
      },
    };

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: snapshot,
        }),
      );
    });

    const root = screen.getByTestId("preview-frame-root");
    expect(root.getAttribute("data-view")).toBe("webmail");
    expect(root.className).not.toContain("um-shell");
    expect(root.getAttribute("data-color-mode")).toBe("dark");
    expect(root.getAttribute("data-viewport")).toBe("mobile");
    expect(root.getAttribute("data-layout-sidebar")).toBe("rail");
    expect(root.getAttribute("data-layout-list-row")).toBe("card");
    expect(root.getAttribute("data-layout-reading-pane")).toBe("card");
    expect(root.getAttribute("data-layout-compose")).toBe("modal");
    expect(root.getAttribute("data-layout-topbar")).toBe("merged");
    expect(root.getAttribute("data-radius")).toBe("rounded");
    expect(root.getAttribute("data-font-stack")).toBe("serif");
    expect(root.className).toContain("max-w-[390px]");

    expect(document.documentElement.classList.contains("dark")).toBe(true);
    const styleEl = document.getElementById("urmail-preview-tokens");
    expect(styleEl?.textContent).toContain("--brand-primary: #e11d48;");
    expect(styleEl?.textContent).toContain("--brand-primary: #fb7185;");
    expect(screen.getByText("Acme Mail")).toBeTruthy();
  });

  it("switches to login view with background and tagline", () => {
    render(<PreviewFramePage />);

    const snapshot: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "login",
      colorMode: "light",
      viewport: "desktop",
      themeId: "builtin-default",
      identity: {
        site_name: "Northwind Mail",
      },
      options: {
        radius: "sharp",
        font_stack: "sans",
        login_background: {
          type: "solid",
          value: "rgb(240, 244, 248)",
        },
        login_tagline: {
          en: "Secure mail for teams",
        },
      },
    };

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: snapshot,
        }),
      );
    });

    const root = screen.getByTestId("preview-frame-root");
    expect(root.getAttribute("data-view")).toBe("login");
    expect(root.getAttribute("data-radius")).toBe("sharp");
    expect(root.getAttribute("data-font-stack")).toBe("sans");
    expect(root.style.backgroundColor).toBe("rgb(240, 244, 248)");
    expect(screen.getByText("Northwind Mail")).toBeTruthy();
    expect(screen.getByText("Secure mail for teams")).toBeTruthy();
    expect(screen.getByText("Sign in")).toBeTruthy();
  });

  it("uses dark contrast foreground on light primary color such as Frost dark #38bdf8", () => {
    render(<PreviewFramePage />);

    const snapshot: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "webmail",
      colorMode: "dark",
      viewport: "desktop",
      themeId: "frost",
      tokens: {
        light: { "--brand-primary": "#0284c7" },
        dark: { "--brand-primary": "#38bdf8" },
      },
      identity: {
        site_name: "Frost Mail",
      },
      options: {},
    };

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: snapshot,
        }),
      );
    });

    const composeBtn = screen.getByRole("button", { name: "Compose" });
    expect(composeBtn.className).not.toContain("text-white");
    expect(composeBtn.style.color).toBe("rgb(15, 23, 42)");
  });

  it("applies styleVariations and tokenBindings and supports home and compose views", () => {
    render(<PreviewFramePage />);

    const snapshot: PreviewFrameSnapshot = {
      type: "urmail:appearance-preview",
      view: "home",
      colorMode: "light",
      viewport: "desktop",
      themeId: "builtin-default",
      styleVariations: [
        {
          id: "warm-paper",
          name: "Warm Paper",
          tokens: {
            light: { "--um-ground": "#faf8f5" },
          },
        },
      ],
      tokenBindings: {
        card_radius: { css_var: "--um-radius", unit: "px" },
      },
      identity: { site_name: "Home Mail" },
      options: {
        style_variation: "warm-paper",
        custom: { card_radius: 14 },
      },
    };

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: snapshot,
        }),
      );
    });

    expect(
      screen.getByTestId("preview-frame-root").getAttribute("data-view"),
    ).toBe("home");
    const styleEl = document.getElementById("urmail-preview-tokens");
    expect(styleEl?.textContent).toContain("--um-ground: #faf8f5;");
    expect(styleEl?.textContent).toContain("--um-radius: 14px;");

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: { ...snapshot, view: "compose" },
        }),
      );
    });

    expect(
      screen.getByTestId("preview-frame-root").getAttribute("data-view"),
    ).toBe("compose");
  });
});
