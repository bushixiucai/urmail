import {
  render,
  screen,
  cleanup,
  fireEvent,
  waitFor,
} from "@testing-library/react";
import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { MemoryRouter } from "react-router-dom";
import { OpenPlatformPage } from "./open-platform-page";
import { PluginsSection } from "./plugins-section";
import { request } from "@/lib/api/client";

const authMock = vi.hoisted(() => ({
  value: null as null | {
    hasAnyPermission: (...perms: string[]) => boolean;
    hasPermission: (perm: string) => boolean;
    isSuperAdmin: boolean;
  },
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      key.startsWith("plugin.") ? (opts?.defaultValue ?? key) : key,
  }),
}));

vi.mock("@/app/auth-context", () => ({
  useOptionalAuth: () => authMock.value,
}));

vi.mock("@/lib/api/client", () => ({
  request: vi.fn().mockResolvedValue({ service: "gateway", status: "ok" }),
  getSessionToken: () => "test-token",
  ApiRequestError: class extends Error {
    status = 500;
    code = "ERROR";
  },
}));

vi.mock("@/lib/api/use-api-error-message", () => ({
  useApiErrorMessage: () => (err: unknown) =>
    err instanceof Error ? err.message : "error",
}));

const mockedRequest = vi.mocked(request);

describe("OpenPlatformPage", () => {
  beforeEach(() => {
    mockedRequest.mockReset();
    mockedRequest.mockResolvedValue({ service: "gateway", status: "ok" });
  });

  afterEach(() => {
    cleanup();
    authMock.value = null;
  });

  it("renders all unified tabs by default", () => {
    render(
      <MemoryRouter>
        <OpenPlatformPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.title")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_overview")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_credentials")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_plugins")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_themes")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_webhooks")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_sso")).toBeTruthy();
  });

  it("gates tabs by caller permissions", () => {
    authMock.value = {
      isSuperAdmin: false,
      hasPermission: (p) => p === "sso:read",
      hasAnyPermission: (...perms) => perms.includes("sso:read"),
    };
    render(
      <MemoryRouter>
        <OpenPlatformPage />
      </MemoryRouter>,
    );
    expect(screen.getByText("page.open_platform.tab_overview")).toBeTruthy();
    expect(screen.getByText("page.open_platform.tab_sso")).toBeTruthy();
    expect(screen.queryByText("page.open_platform.tab_credentials")).toBeNull();
    expect(screen.queryByText("page.open_platform.tab_plugins")).toBeNull();
    expect(screen.queryByText("page.open_platform.tab_themes")).toBeNull();
    expect(screen.queryByText("page.open_platform.tab_webhooks")).toBeNull();
  });
});

describe("PluginsSection (Generic WASM Plugins UI)", () => {
  const samplePlugins = [
    {
      id: "acme-notifier",
      plugin_id: "acme-notifier",
      version: "1.2.0",
      active_version: "1.2.0",
      image_digest: "sha256:abc123",
      publisher: "acme-org",
      approved_by_operator: true,
      enabled: true,
      status: "running",
      config: { api_key: "********", endpoint: "https://hooks.acme.test" },
      manifest: {
        id: "acme-notifier",
        name: "Acme Notifier",
        version: "1.2.0",
        scopes: ["ops:read"],
        delegated_scopes: ["mail:read"],
        allowed_hosts: ["hooks.acme.test"],
        actions: [
          {
            id: "test_connection",
            label_key: "plugin.acme.action.test",
            kind: "primary",
          },
        ],
        ui_slots: [
          {
            id: "acme-settings",
            slot: "console.plugin.settings@1",
            title: "Acme Custom Settings",
            action: {
              type: "open_iframe_panel",
              entry: "ui/settings.html",
            },
          },
        ],
        config_schema: {
          type: "object",
          properties: {
            api_key: { type: "string", title: "API Key", format: "password" },
            endpoint: { type: "string", title: "Endpoint URL" },
          },
        },
      },
    },
    {
      id: "risky-plugin",
      plugin_id: "risky-plugin",
      version: "0.9.0",
      active_version: "0.9.0",
      image_digest: "sha256:def456",
      publisher: "third-party",
      approved_by_operator: false,
      enabled: false,
      status: "degraded",
      last_error: "wasm trap: timeout",
      manifest: {
        id: "risky-plugin",
        name: "Risky Plugin",
        version: "0.9.0",
        scopes: ["alerts:read"],
        delegated_scopes: ["mail:send", "auth:challenge:respond"],
        high_risk_scopes: ["auth:challenge:respond", "mail:send"],
        allowed_hosts: ["api.risky.example"],
      },
    },
  ];

  beforeEach(() => {
    mockedRequest.mockReset();
    mockedRequest.mockImplementation(async (path: string) => {
      if (path === "/api/open/v1/plugins") {
        return { plugins: samplePlugins };
      }
      if (path === "/api/open/v1/marketplace/catalog") {
        return { items: [] };
      }
      if (path === "/api/open/v1/marketplace/indexes") {
        return { indexes: [] };
      }
      if (
        path === "/api/open/v1/plugins/acme-notifier/actions/test_connection"
      ) {
        return { ok: true, message: "Connection verified" };
      }
      if (path === "/api/open/v1/plugins/acme-notifier/packages") {
        return {
          packages: [
            {
              plugin_id: "acme-notifier",
              version: "1.2.0",
              digest: "sha256:abc123",
              installed_at: "2026-12-06T12:00:00Z",
            },
            {
              plugin_id: "acme-notifier",
              version: "1.1.0",
              digest: "sha256:old110",
              installed_at: "2026-12-01T12:00:00Z",
            },
          ],
        };
      }
      if (path === "/api/open/v1/plugins/acme-notifier/rollback") {
        return { ok: true };
      }
      if (path === "/api/v1/auth/mfa/status") {
        return { mfa_enabled: false };
      }
      return {};
    });
  });

  afterEach(() => {
    cleanup();
    authMock.value = null;
  });

  it("renders runtime status, last_error, and executes dynamic manifest.actions", async () => {
    render(
      <MemoryRouter>
        <PluginsSection />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Acme Notifier")).toBeTruthy();
    });

    expect(
      screen.getByText("page.open_platform.plugins.runtime_status_running"),
    ).toBeTruthy();
    expect(screen.getByText("status.disabled")).toBeTruthy();
    expect(
      screen.getByText("page.open_platform.plugins.pending_approval"),
    ).toBeTruthy();
    expect(screen.getByText("wasm trap: timeout")).toBeTruthy();

    fireEvent.click(screen.getByText("plugin.acme.action.test"));

    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/acme-notifier/actions/test_connection",
        { method: "POST" },
      );
      expect(screen.getByText("Connection verified")).toBeTruthy();
    });
  });

  it("opens Scope & Host Approval Dialog with high-risk scope highlighting and confirmation", async () => {
    render(
      <MemoryRouter>
        <PluginsSection />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Risky Plugin")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.plugins.approve"));

    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.high_risk_scopes_title"),
      ).toBeTruthy();
    });

    expect(screen.getByText("api.risky.example")).toBeTruthy();
    expect(
      screen.getAllByText("auth:challenge:respond").length,
    ).toBeGreaterThan(0);

    const proceedBtn = screen.getByText(
      "page.open_platform.plugins.approval_proceed",
    ) as HTMLButtonElement;
    expect(proceedBtn.disabled).toBe(true);

    const confirmCheckbox = screen.getByText(
      "page.open_platform.plugins.approval_confirm",
    );
    fireEvent.click(confirmCheckbox);
    expect(proceedBtn.disabled).toBe(false);

    fireEvent.click(proceedBtn);
    await waitFor(() => {
      expect(screen.getByText("page.open_platform.step_up.title")).toBeTruthy();
    });
  });

  it("opens generic JsonSchemaForm config and version rollback dialogs", async () => {
    render(
      <MemoryRouter>
        <PluginsSection />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("Acme Notifier")).toBeTruthy();
    });

    // Open generic Configure dialog
    expect(screen.queryByTestId("plugin-iframe-acme-notifier")).toBeNull();
    const configureButtons = screen.getAllByText(
      "page.open_platform.plugins.configure",
    );
    fireEvent.click(configureButtons[0]);

    await waitFor(() => {
      expect(
        screen.getByText("page.open_platform.plugins.secret_configured"),
      ).toBeTruthy();
    });
    expect(screen.getByLabelText("Endpoint URL")).toBeTruthy();
    const settingsIframe = screen.getByTestId(
      "plugin-iframe-acme-notifier",
    ) as HTMLIFrameElement;
    expect(settingsIframe.getAttribute("src")).toBe(
      "/_plugin-ui/acme-notifier/ui/settings.html",
    );
    expect(settingsIframe.getAttribute("sandbox")).toBe(
      "allow-scripts allow-forms",
    );
    fireEvent.click(screen.getByText("action.cancel"));

    // Open Versions & Rollback dialog
    const versionButtons = screen.getAllByText(
      "page.open_platform.plugins.versions",
    );
    fireEvent.click(versionButtons[0]);

    await waitFor(() => {
      expect(screen.getByText("v1.1.0")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("page.open_platform.plugins.rollback"));
    await waitFor(() => {
      expect(mockedRequest).toHaveBeenCalledWith(
        "/api/open/v1/plugins/acme-notifier/rollback",
        { method: "POST", body: { version: "1.1.0" } },
      );
    });
  });
});
