import { render, screen, waitFor, cleanup } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import {
  clearWebmailExtensionsForTest,
  registerWebmailExtension,
  useActiveWebmailExtensions,
} from "./registry";
import { useWebmailMailSources } from "./use-mail-sources";
import { WebmailSettingsDrawer } from "../components/settings/webmail-settings-drawer";
import { WebmailNavigationRail } from "../components/webmail-navigation-rail";

vi.mock("react-i18next", () => ({
  initReactI18next: { type: "3rdParty", init: () => {} },
  useTranslation: () => ({
    t: (k: string, defaultOrParams?: unknown) =>
      typeof defaultOrParams === "string" ? defaultOrParams : k,
  }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    resolvedTheme: "light",
    setMode: vi.fn(),
  }),
  ThemeProvider: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    hasMailboxSession: vi.fn(() => true),
    mailboxRequest: vi.fn(),
    fetchMailboxAITarget: vi.fn().mockResolvedValue({
      enabled: false,
      plugin_enabled: false,
      allowed: false,
    }),
  };
});

function RegistryProbe({
  onResult,
}: {
  onResult: (ids: string[], accountCount: number) => void;
}) {
  const { extensions } = useActiveWebmailExtensions(true);
  const sources = useWebmailMailSources(extensions);
  onResult(
    extensions.map((e) => e.pluginId),
    sources.accounts.length,
  );
  return (
    <div data-testid="probe">
      {extensions.map((e) => e.pluginId).join(",")}
    </div>
  );
}

describe("Webmail IoC Extension Registry", () => {
  beforeEach(() => {
    clearWebmailExtensionsForTest();
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("activates only extensions listed in /api/v1/mailbox/plugins/active and makes zero /external/* calls when disabled", async () => {
    const listAccountsSpy = vi.fn().mockResolvedValue([]);
    registerWebmailExtension({
      pluginId: "external-mail",
      settingsTabs: [
        {
          id: "external_accounts",
          labelKey: "webmail_next.external_mail.nav_label",
          fallbackLabel: "External Mail",
          render: () => <div data-testid="ext-tab-body" />,
        },
      ],
      mailSources: [
        {
          id: "external-mail",
          labelKey: "webmail_next.external_mail.sidebar_title",
          listAccounts: listAccountsSpy,
          listFolders: vi.fn().mockResolvedValue([]),
          listMessages: vi.fn().mockResolvedValue({ messages: [], total: 0 }),
          getMessage: vi.fn(),
          getAttachmentUrl: () => "",
          markRead: vi.fn(),
          markStarred: vi.fn(),
          deleteMessages: vi.fn(),
          sendMessage: vi.fn(),
        },
      ],
    });

    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({ plugins: [] });

    const seen: string[][] = [];
    render(
      <RegistryProbe
        onResult={(ids) => {
          seen.push(ids);
        }}
      />,
    );

    await waitFor(() => {
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/active",
      );
    });

    expect(screen.getByTestId("probe").textContent).toBe("");
    expect(listAccountsSpy).not.toHaveBeenCalled();

    // Pure native Settings Drawer and Navigation Rail render zero external UI
    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        activeExtensions={[]}
      />,
    );
    expect(screen.queryByTestId("settings-nav-external_accounts")).toBeNull();

    render(
      <WebmailNavigationRail
        isCollapsed={false}
        activeFolder="INBOX"
        onSelectFolder={vi.fn()}
        folders={[{ name: "Inbox", name_enc: "INBOX", delimiter: "/" }]}
        onCompose={vi.fn()}
        mailSourcesEnabled={false}
        mailSourceAccounts={[]}
      />,
    );
    expect(screen.queryByTestId("nav-folder-unified-inbox")).toBeNull();
    expect(screen.queryByTestId("nav-mail-sources-section")).toBeNull();
    expect(screen.queryByTestId("btn-nav-add-mail-source")).toBeNull();
  });

  it("swallows errors from /api/v1/mailbox/plugins/active silently and renders pure native Webmail", async () => {
    const listAccountsSpy = vi.fn().mockResolvedValue([]);
    registerWebmailExtension({
      pluginId: "external-mail",
      mailSources: [
        {
          id: "external-mail",
          labelKey: "webmail_next.external_mail.sidebar_title",
          listAccounts: listAccountsSpy,
          listFolders: vi.fn().mockResolvedValue([]),
          listMessages: vi.fn().mockResolvedValue({ messages: [], total: 0 }),
          getMessage: vi.fn(),
          getAttachmentUrl: () => "",
          markRead: vi.fn(),
          markStarred: vi.fn(),
          deleteMessages: vi.fn(),
          sendMessage: vi.fn(),
        },
      ],
    });

    vi.mocked(mailboxApi.mailboxRequest).mockRejectedValue(
      new Error("503 Service Unavailable"),
    );

    render(<RegistryProbe onResult={vi.fn()} />);

    await waitFor(() => {
      expect(mailboxApi.mailboxRequest).toHaveBeenCalledWith(
        "/api/v1/mailbox/plugins/active",
      );
    });
    expect(screen.getByTestId("probe").textContent).toBe("");
    expect(listAccountsSpy).not.toHaveBeenCalled();
  });

  it("activates registered extension when present in /api/v1/mailbox/plugins/active", async () => {
    const listAccountsSpy = vi.fn().mockResolvedValue([
      {
        id: "acc-1",
        sourceId: "external-mail",
        email: "user@qq.com",
        authStatus: "ok",
      },
    ]);
    registerWebmailExtension({
      pluginId: "external-mail",
      settingsTabs: [
        {
          id: "external_accounts",
          labelKey: "webmail_next.external_mail.nav_label",
          fallbackLabel: "External Mail",
          iconName: "mail-plus",
          isVisible: () => true,
          render: () => <div data-testid="ext-tab-body">External Tab</div>,
        },
      ],
      mailSources: [
        {
          id: "external-mail",
          labelKey: "webmail_next.external_mail.sidebar_title",
          listAccounts: listAccountsSpy,
          listFolders: vi.fn().mockResolvedValue([]),
          listMessages: vi.fn().mockResolvedValue({ messages: [], total: 0 }),
          getMessage: vi.fn(),
          getAttachmentUrl: () => "",
          markRead: vi.fn(),
          markStarred: vi.fn(),
          deleteMessages: vi.fn(),
          sendMessage: vi.fn(),
        },
      ],
    });

    vi.mocked(mailboxApi.mailboxRequest).mockResolvedValue({
      plugins: [{ id: "external-mail", version: "1.0.0" }],
    });

    render(<RegistryProbe onResult={vi.fn()} />);

    await waitFor(() => {
      expect(screen.getByTestId("probe").textContent).toBe("external-mail");
    });
    await waitFor(() => {
      expect(listAccountsSpy).toHaveBeenCalledTimes(1);
    });
  });
});
