import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { WorkspaceSettingsPage } from "./workspace-settings-page";

const mocks = vi.hoisted(() => ({
  mailboxRequest: vi.fn(),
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
  getMailboxToken: () => "tok",
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "en", setLocale: vi.fn() }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    setMode: vi.fn(),
    resolvedTheme: "light",
  }),
}));

vi.mock(
  "@/features/webmail-next/components/settings/account-security-section",
  () => ({
    AccountSecuritySection: ({ hideHeader }: { hideHeader?: boolean }) => (
      <div
        data-testid="mock-account-section"
        data-hide-header={String(Boolean(hideHeader))}
      >
        Account
      </div>
    ),
  }),
);

vi.mock(
  "@/features/webmail-next/components/settings/sieve-rules-section",
  () => ({
    SieveRulesSection: ({
      initialRuleDraft,
      hideHeader,
    }: {
      initialRuleDraft?: { from?: string; folder?: string };
      hideHeader?: boolean;
    }) => (
      <div
        data-testid="mock-rules-section"
        data-from={initialRuleDraft?.from ?? ""}
        data-hide-header={String(Boolean(hideHeader))}
      >
        Rules
      </div>
    ),
  }),
);

function renderSettings(initialEntry = "/workspace/settings") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route
            path="/workspace/settings"
            element={<WorkspaceSettingsPage />}
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  mocks.mailboxRequest.mockReset();
  mocks.mailboxRequest.mockResolvedValue({
    apps: [
      {
        plugin_id: "external-mail",
        name: "External Mail",
        provides: ["mail.source@1"],
        connected: true,
        user_settings_schema: {
          type: "object",
          "x-endpoint": "/settings",
          properties: { digest: { type: "boolean", title: "digest" } },
        },
      },
      {
        plugin_id: "urmail-ai",
        name: "urMail AI",
        provides: ["ai.assistant@1"],
        connected: true,
        user_settings_schema: {
          type: "object",
          "x-endpoint": "/settings",
          properties: { summary: { type: "boolean", title: "summary" } },
        },
      },
    ],
  });
});

afterEach(() => {
  cleanup();
});

describe("WorkspaceSettingsPage", () => {
  it("renders grouped nav and switches between account, rules, and plugin tabs", async () => {
    renderSettings("/workspace/settings?tab=account");

    expect(await screen.findByTestId("mock-account-section")).toBeTruthy();

    await waitFor(() => {
      expect(
        screen.getByTestId("workspace-settings-nav-plugin:external-mail"),
      ).toBeTruthy();
      expect(
        screen.getByTestId("workspace-settings-nav-plugin:urmail-ai"),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("workspace-settings-nav-rules"));
    expect(await screen.findByTestId("mock-rules-section")).toBeTruthy();

    fireEvent.click(
      screen.getByTestId("workspace-settings-nav-plugin:external-mail"),
    );
    expect(
      await screen.findByTestId("plugin-schema-settings-external-mail"),
    ).toBeTruthy();

    fireEvent.click(
      screen.getByTestId("workspace-settings-nav-plugin:urmail-ai"),
    );
    expect(
      await screen.findByTestId("plugin-schema-settings-urmail-ai"),
    ).toBeTruthy();
  });

  it("passes rule_from query parameter to SieveRulesSection", async () => {
    renderSettings("/workspace/settings?tab=rules&rule_from=boss@acme.test");

    const rules = await screen.findByTestId("mock-rules-section");
    expect(rules.getAttribute("data-from")).toBe("boss@acme.test");
  });

  it("renders native PluginSchemaSettings when plugin declares user_settings_schema", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/apps") {
        return {
          apps: [
            {
              plugin_id: "telegram-bot",
              name: "Telegram Bot",
              connected: true,
              user_settings_schema: {
                type: "object",
                "x-endpoint": "/settings",
                properties: {
                  digest: { type: "boolean", title: "Daily Digest" },
                },
              },
            },
          ],
        };
      }
      if (url === "/api/v1/mailbox/plugins/telegram-bot/rpc/settings") {
        return { digest: true };
      }
      return {};
    });

    renderSettings("/workspace/settings?tab=plugin:telegram-bot");

    expect(
      await screen.findByTestId("plugin-schema-settings-telegram-bot"),
    ).toBeTruthy();
    expect(
      screen.queryByTestId("workspace-app-iframe-telegram-bot"),
    ).toBeNull();
  });

  it("keeps the plugin settings deep link when v5 declares its account panel", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/apps")
        return {
          apps: [
            {
              plugin_id: "external-mail",
              name: "External Mail",
              settings_tab: "accounts-settings",
              connected: true,
              entry: "ui/accounts.html",
              render_mode: "iframe",
            },
          ],
        };
      if (url === "/api/v1/workspace/ui-actions")
        return {
          actions: [
            {
              plugin_id: "external-mail",
              id: "accounts-settings",
              point: "settings.tabs",
              page: "ui/accounts.html",
              label_key: "plugin.external_mail.ui.manage_accounts",
            },
          ],
        };
      return {};
    });
    renderSettings("/workspace/settings?tab=plugin%3Aexternal-mail");
    const frame = await screen.findByTestId(
      "workspace-app-iframe-external-mail",
    );
    expect(frame.getAttribute("src")).toBe(
      "/_plugin-ui/external-mail/accounts.html",
    );
    expect(frame.getAttribute("sandbox")).not.toContain("allow-same-origin");
  });

  it("does not expose a settings tab for plugins that only declare legacy ui_slots", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/apps") {
        return {
          apps: [
            {
              plugin_id: "urmail-ai",
              name: "urMail AI",
              connected: true,
              user_settings_schema: {
                type: "object",
                "x-endpoint": "/settings",
                properties: {
                  auto_summarize: { type: "boolean", title: "Auto Summarize" },
                },
              },
            },
            {
              plugin_id: "external-mail",
              name: "External Mail",
              connected: true,
              ui_slots: [
                { slot: "workspace.settings.nav@1", entry: "ui/index.html" },
              ],
            },
          ],
        };
      }
      if (url === "/api/v1/mailbox/plugins/urmail-ai/rpc/settings") {
        return { auto_summarize: false };
      }
      return {};
    });

    renderSettings("/workspace/settings?tab=plugin:urmail-ai");

    expect(
      await screen.findByTestId("plugin-schema-settings-urmail-ai"),
    ).toBeTruthy();
    expect(screen.queryByTestId("workspace-app-iframe-urmail-ai")).toBeNull();
    expect(
      screen.queryByTestId("workspace-settings-nav-plugin:external-mail"),
    ).toBeNull();
  });

  it("passes hideHeader to built-in sections and uses app name for settings.tabs actions & action:* headers", async () => {
    mocks.mailboxRequest.mockImplementation(async (url: string) => {
      if (url === "/api/v1/mailbox/workspace/apps") {
        return {
          apps: [
            {
              plugin_id: "external-mail",
              name: "External Mail",
              settings_tab: "accounts-settings",
              connected: true,
            },
            {
              plugin_id: "multi-app",
              name: "Multi App",
              connected: true,
            },
          ],
        };
      }
      if (url === "/api/v1/workspace/ui-actions") {
        return {
          actions: [
            {
              plugin_id: "external-mail",
              id: "accounts-settings",
              point: "settings.tabs",
              page: "ui/accounts.html",
              label_key: "Manage Accounts",
            },
            {
              plugin_id: "multi-app",
              id: "tab-one",
              point: "settings.tabs",
              page: "ui/one.html",
              label_key: "First",
            },
            {
              plugin_id: "multi-app",
              id: "tab-two",
              point: "settings.tabs",
              page: "ui/two.html",
              label_key: "Second",
            },
          ],
        };
      }
      return {};
    });

    renderSettings("/workspace/settings?tab=account");

    const accountSection = await screen.findByTestId("mock-account-section");
    expect(accountSection.getAttribute("data-hide-header")).toBe("true");

    const extNav = await screen.findByTestId(
      "workspace-settings-nav-plugin:external-mail",
    );
    expect(extNav.textContent).toBe("External Mail");

    const multiTabNav = await screen.findByTestId(
      "workspace-settings-nav-action:multi-app/tab-one",
    );
    expect(multiTabNav.textContent).toBe("Multi App · tab-one");

    fireEvent.click(multiTabNav);
    await waitFor(() => {
      expect(screen.getByRole("heading", { level: 1 }).textContent).toBe(
        "Multi App · tab-one",
      );
    });
  });
});
