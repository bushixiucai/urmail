import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PluginsSection } from "./plugins-section";
import { request } from "@/lib/api/client";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string; name?: string }) => {
      let text = opts?.defaultValue ?? key;
      if (opts?.name) text = text.replace("{{name}}", opts.name);
      return text;
    },
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => ({
    hasAnyPermission: () => true,
    hasPermission: () => true,
    isSuperAdmin: true,
  }),
}));

vi.mock("@/lib/api/client", () => {
  class MockApiRequestError extends Error {
    status = 400;
    code = "ERR";
  }
  return {
    request: vi.fn(),
    ApiRequestError: MockApiRequestError,
  };
});

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

const mockedRequest = vi.mocked(request);

describe("PluginsSection Catalog Discovery", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
  });

  it("switches to 插件目录 tab, fetches plugin catalog entries, and installs or upgrades a plugin", async () => {
    let installedPlugins = [
      {
        id: 1,
        plugin_id: "telegram-bot",
        active_version: "1.0.0",
        enabled: true,
        status: "running",
        manifest: {
          id: "telegram-bot",
          name: "Telegram Bot",
          version: "1.0.0",
        },
      },
    ];

    mockedRequest.mockImplementation(
      async (url: string, init?: { method?: string }) => {
        if (url === "/api/open/v1/plugins") {
          return { plugins: installedPlugins, dev_mode: false };
        }
        if (url === "/api/open/v1/plugins/safe-mode") {
          return { stages: [] };
        }
        if (url === "/api/open/v1/plugins/catalog-updates") {
          return { updates: [] };
        }
        if (url === "/api/open/v1/catalog/entries?kind=plugin") {
          return {
            entries: [
              {
                id: "urmail-ai",
                name: "urMail AI",
                kind: "plugin",
                publisher: "urmail-official",
                version: "2.0.0",
                description: "AI assistant plugin",
                compatible: true,
              },
              {
                id: "telegram-bot",
                name: "Telegram Bot",
                kind: "plugin",
                publisher: "urmail-official",
                version: "1.2.0",
                description: "Telegram notifications",
                compatible: true,
              },
            ],
          };
        }
        if (
          url === "/api/open/v1/plugins/install-from-catalog" &&
          init?.method === "POST"
        ) {
          installedPlugins = [
            ...installedPlugins,
            {
              id: 2,
              plugin_id: "urmail-ai",
              active_version: "2.0.0",
              enabled: true,
              status: "running",
              manifest: {
                id: "urmail-ai",
                name: "urMail AI",
                version: "2.0.0",
              },
            },
          ];
          return { ok: true };
        }
        return {};
      },
    );

    render(<PluginsSection />);

    expect(screen.getByRole("tab", { name: "已安装插件" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "插件目录" })).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "page.open_platform.plugins.catalog_and_trust",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "page.open_platform.plugins.upload_package",
      }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "插件目录" }));

    expect(await screen.findByText("urMail AI")).toBeTruthy();
    expect(screen.getByText("v2.0.0")).toBeTruthy();
    expect(screen.getByRole("button", { name: "升级" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "安装插件" }));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/install-from-catalog",
        expect.objectContaining({
          method: "POST",
          body: { id: "urmail-ai", version: "2.0.0" },
        }),
      );
    });

    expect(
      await screen.findByRole("button", { name: "已安装最新版" }),
    ).toBeTruthy();
  });
});
