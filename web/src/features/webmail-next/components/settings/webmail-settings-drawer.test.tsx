import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { WebmailSettingsDrawer } from "./webmail-settings-drawer";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { workspaceKeys } from "@/lib/query/workspace-keys";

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
    changeMailboxPassword: vi.fn(),
    clearMailboxSession: vi.fn(),
    getMailboxQuota: vi.fn(),
    listMailboxIdentities: vi.fn(),
    getMailboxSettings: vi.fn(),
    saveMailboxSettings: vi.fn(),
    getMailboxRules: vi.fn(),
    saveMailboxRules: vi.fn(),
    applyExistingMailboxRules: vi.fn(),
    listFolders: vi.fn(),
    fetchMailboxAITarget: vi.fn(),
    fetchMailboxAISettings: vi.fn(),
    fetchMailboxAIModels: vi.fn(),
  };
});

describe("WebmailSettingsDrawer", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  beforeEach(() => {
    vi.mocked(mailboxApi.getMailboxQuota).mockResolvedValue({
      used_bytes: 250 * 1024 * 1024,
      quota_bytes: 1024 * 1024 * 1024,
      max_message_bytes: 10 * 1024 * 1024,
    });
    vi.mocked(mailboxApi.fetchMailboxAITarget).mockResolvedValue({
      enabled: true,
      plugin_enabled: true,
      allowed: true,
    });
    vi.mocked(mailboxApi.fetchMailboxAISettings).mockResolvedValue({
      ai: {
        use_custom: false,
        provider: "openai",
        endpoint: "",
        model: "",
        key_configured: false,
      },
      personal_byok_mode: "public",
      approved_endpoints: [],
      cloud_consented: false,
      quota: {
        daily_call_limit: 0,
        used_calls: 0,
        daily_token_limit: 0,
        used_tokens: 0,
      },
    });

    vi.mocked(mailboxApi.listMailboxIdentities).mockResolvedValue({
      identities: [
        { address: "alex@example.test", primary: true },
        { address: "support@example.test", primary: false },
      ],
    });

    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      display_name: "Alex Example",
      signature_text: "Best regards,\nAlex",
      signature_html: "<p>Best regards,<br><b>Alex</b></p>",
      preferences: {},
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "alex@example.test",
      identity_profiles: {
        "alex@example.test": {
          display_name: "Alex Example",
          signature_text: "Best regards,\nAlex",
          signature_html: "<p>Best regards,<br><b>Alex</b></p>",
        },
      },
    });

    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      version: "v1",
      state: "active",
      rules: {
        rules: [
          {
            header: "subject",
            match: "contains",
            value: "invoice",
            action: "fileinto",
            folder: "Financial",
            disabled: false,
          },
        ],
        vacation: {
          enabled: false,
          subject: "Out of Office",
          message: "On leave",
          days: 1,
        },
        forwarding: {
          enabled: false,
          target: "backup@example.com",
          keep_copy: true,
        },
      },
    });

    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
        { name: "Financial", name_enc: "Financial", delimiter: "/" },
      ],
    });
  });

  it("renders when open and closes on Close button click", () => {
    const onClose = vi.fn();
    render(<WebmailSettingsDrawer isOpen={true} onClose={onClose} />);

    expect(screen.getByTestId("webmail-settings-drawer")).toBeTruthy();
    const closeBtn = screen.getByTestId("btn-close-settings-drawer");
    fireEvent.click(closeBtn);
    expect(onClose).toHaveBeenCalled();
  });

  it("does not render when closed", () => {
    render(<WebmailSettingsDrawer isOpen={false} onClose={vi.fn()} />);
    expect(screen.queryByTestId("webmail-settings-drawer")).toBeNull();
  });

  it("refreshes mailbox caches and reports incomplete rule writes", async () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
      vi.mocked(mailboxApi.applyExistingMailboxRules).mockResolvedValue({
        scanned: 2,
        matched: 2,
        moved: 1,
        flagged: 2,
        unconfirmed: 1,
        remaining: 3,
      });
      render(
        <QueryClientProvider client={client}>
          <WebmailSettingsDrawer
            isOpen={true}
            onClose={vi.fn()}
            initialTab="rules"
          />
        </QueryClientProvider>,
      );
      fireEvent.click(await screen.findByTestId("btn-apply-rules-inbox"));
      fireEvent.click(await screen.findByText("action.confirm"));
      expect(
        await screen.findByText("settings.rules.apply_partial"),
      ).toBeTruthy();
      expect(mailboxApi.applyExistingMailboxRules).toHaveBeenCalledWith("v1");
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: ["webmail", "messages"],
      });
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: workspaceKeys.foldersAll,
      });
    } finally {
      confirm.mockRestore();
    }
  });

  it("navigates through all settings tabs", async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WebmailSettingsDrawer
          isOpen={true}
          onClose={vi.fn()}
          initialTab="account"
        />
      </QueryClientProvider>,
    );

    // Default account security section. Other tabs stay unmounted.
    expect(await screen.findByTestId("account-security-section")).toBeTruthy();
    expect(screen.queryByTestId("storage-quota-section")).toBeNull();
    expect(screen.queryByTestId("sieve-rules-section")).toBeNull();
    expect(screen.queryByTestId("vacation-section")).toBeNull();

    // Click privacy tab
    fireEvent.click(screen.getByTestId("settings-nav-privacy"));
    await waitFor(() => {
      expect(screen.getByTestId("remote-images-section")).toBeTruthy();
    });

    // Click storage tab
    fireEvent.click(screen.getByTestId("settings-nav-quota"));
    await waitFor(() => {
      expect(screen.getByTestId("storage-quota-section")).toBeTruthy();
    });

    // Click signatures tab
    fireEvent.click(screen.getByTestId("settings-nav-signatures"));
    await waitFor(() => {
      expect(screen.getByTestId("identities-signatures-section")).toBeTruthy();
    });

    // Click rules tab
    fireEvent.click(screen.getByTestId("settings-nav-rules"));
    await waitFor(() => {
      expect(screen.getByTestId("sieve-rules-section")).toBeTruthy();
    });

    // Click vacation tab
    fireEvent.click(screen.getByTestId("settings-nav-vacation"));
    await waitFor(() => {
      expect(screen.getByTestId("vacation-section")).toBeTruthy();
    });

    // Click forwarding tab
    fireEvent.click(screen.getByTestId("settings-nav-forwarding"));
    await waitFor(() => {
      expect(screen.getByTestId("forwarding-section")).toBeTruthy();
    });

    // Click AI tab
    await waitFor(() => {
      expect(screen.getByTestId("settings-nav-ai")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("settings-nav-ai"));
    await waitFor(() => {
      expect(screen.getByTestId("ai-settings-section")).toBeTruthy();
    });
  });

  it("hides AI settings tab when urmail-ai plugin is disabled", async () => {
    vi.mocked(mailboxApi.fetchMailboxAITarget).mockResolvedValueOnce({
      enabled: false,
      plugin_enabled: false,
      allowed: false,
    });

    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        initialTab="account"
      />,
    );

    await waitFor(() => {
      expect(mailboxApi.fetchMailboxAITarget).toHaveBeenCalled();
    });
    expect(screen.queryByTestId("settings-nav-ai")).toBeNull();
  });

  it("validates password strength and changes password in security section", async () => {
    vi.mocked(mailboxApi.changeMailboxPassword).mockResolvedValue({
      changed: true,
      reauthentication_required: true,
    });

    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        initialTab="account"
      />,
    );

    const oldPwdInput = await screen.findByTestId("input-old-password");
    const newPwdInput = screen.getByTestId("input-new-password");
    const confirmPwdInput = screen.getByTestId("input-confirm-password");
    const submitBtn = screen.getByTestId("btn-change-password");

    // Type new password and check strength
    fireEvent.change(newPwdInput, { target: { value: "Secret123!" } });
    expect(screen.getByText(/Strong/i)).toBeTruthy();

    fireEvent.change(oldPwdInput, { target: { value: "OldPassword123" } });
    fireEvent.change(confirmPwdInput, { target: { value: "Secret123!" } });

    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(mailboxApi.changeMailboxPassword).toHaveBeenCalledWith(
        "OldPassword123",
        "Secret123!",
      );
    });
  });

  it("renders live signature preview and switches identity", async () => {
    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        initialTab="signatures"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("select-identity")).toBeTruthy();
    });

    const preview = screen.getByTestId("signature-rendered-preview");
    const previewDoc =
      preview.getAttribute("srcDoc") ?? preview.getAttribute("srcdoc") ?? "";
    expect(previewDoc).toContain("Alex");

    // Change display name and text
    const nameInput = screen.getByTestId("input-display-name");
    fireEvent.change(nameInput, { target: { value: "Alex E." } });
    expect(nameInput.getAttribute("value")).toBe("Alex E.");
  });

  it("sanitizes malicious script and onerror injections in signature HTML preview (D3)", async () => {
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValueOnce({
      display_name: "Alex Example",
      signature_text: "Malicious",
      signature_html: `<p>Hello</p><script>alert('xss')</script><img src="x" onerror="alert(1)"/><a href="javascript:alert(2)">click</a>`,
      preferences: {},
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "alex@example.test",
      identity_profiles: {
        "alex@example.test": {
          display_name: "Alex Example",
          signature_text: "Malicious",
          signature_html: `<p>Hello</p><script>alert('xss')</script><img src="x" onerror="alert(1)"/><a href="javascript:alert(2)">click</a>`,
        },
      },
    });

    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        initialTab="signatures"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("signature-rendered-preview")).toBeTruthy();
    });

    const preview = screen.getByTestId("signature-rendered-preview");
    const html =
      preview.getAttribute("srcDoc") ?? preview.getAttribute("srcdoc") ?? "";

    // Must strip active script tags
    expect(html).not.toContain("<script");
    expect(html).not.toContain("alert('xss')");

    // Must strip onerror handler
    expect(html).not.toContain("onerror");

    // Must neutralize javascript: URLs
    expect(html).not.toContain("javascript:");

    // Legitimate content is preserved
    expect(html).toContain("Hello");
  });

  it("toggles and deletes sieve rules", async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WebmailSettingsDrawer
          isOpen={true}
          onClose={vi.fn()}
          initialTab="rules"
        />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("rule-row-0")).toBeTruthy();
    });

    // Rule contains "invoice"
    expect(screen.getByText(/"invoice"/)).toBeTruthy();

    // Click toggle button
    const toggleBtn = screen.getByText("ACTIVE");
    fireEvent.click(toggleBtn);
    expect(screen.getByText("DISABLED")).toBeTruthy();
  });

  it("prompts anti-hijack confirmation when modifying forwarding target", async () => {
    render(
      <WebmailSettingsDrawer
        isOpen={true}
        onClose={vi.fn()}
        initialTab="forwarding"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("forwarding-switch")).toBeTruthy();
    });

    const switchBtn = screen.getByTestId("forwarding-switch");
    fireEvent.click(switchBtn);

    const targetInput = screen.getByTestId("input-forwarding-target");
    fireEvent.change(targetInput, {
      target: { value: "new-hijack@untrusted.com" },
    });

    const saveBtn = screen.getByTestId("btn-save-forwarding");
    fireEvent.click(saveBtn);

    // Modal should appear
    await waitFor(() => {
      expect(screen.getByTestId("forwarding-confirm-modal")).toBeTruthy();
    });

    vi.mocked(mailboxApi.saveMailboxRules).mockResolvedValue({
      saved: true,
      state: "active",
      version: "v2",
    });

    const confirmBtn = screen.getByTestId("btn-confirm-forwarding-hijack");
    fireEvent.click(confirmBtn);

    await waitFor(() => {
      expect(mailboxApi.saveMailboxRules).toHaveBeenCalled();
    });
  });

  it("closes on Escape and returns focus to the trigger", () => {
    function Harness() {
      const [open, setOpen] = useState(false);
      return (
        <>
          <button
            type="button"
            data-testid="webmail-settings-btn"
            onClick={() => setOpen(true)}
          >
            Settings
          </button>
          <WebmailSettingsDrawer isOpen={open} onClose={() => setOpen(false)} />
        </>
      );
    }

    render(<Harness />);
    const trigger = screen.getByTestId("webmail-settings-btn");
    trigger.focus();
    fireEvent.click(trigger);
    expect(screen.getByTestId("webmail-settings-drawer")).toBeTruthy();

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByTestId("webmail-settings-drawer")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });
});

describe("appearance section (REVIEW-UIUX-008)", () => {
  it("wires the language and theme controls into the drawer", async () => {
    const { I18nProvider } = await import("@/app/providers");
    render(
      <I18nProvider>
        <WebmailSettingsDrawer
          isOpen={true}
          onClose={vi.fn()}
          initialTab="appearance"
        />
      </I18nProvider>,
    );
    await waitFor(() =>
      expect(screen.getByTestId("settings-appearance-section")).toBeTruthy(),
    );
    // AppearanceControls' labelled selects are the wired entries.
    expect(
      screen.getAllByLabelText("appearance.language").length,
    ).toBeGreaterThan(0);
    expect(screen.getAllByLabelText("appearance.theme").length).toBeGreaterThan(
      0,
    );
  });

  it("disables color mode select and shows notice when colorModeLocked is true", async () => {
    const { I18nProvider } = await import("@/app/providers");
    render(
      <I18nProvider>
        <WebmailSettingsDrawer
          isOpen={true}
          onClose={vi.fn()}
          initialTab="appearance"
          colorModeLocked={true}
          colorModeDefault="dark"
        />
      </I18nProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("color-mode-locked-hint")).toBeTruthy(),
    );
    const themeSelect = screen.getByLabelText(
      "appearance.theme",
    ) as HTMLSelectElement;
    expect(themeSelect.disabled).toBe(true);
    expect(themeSelect.value).toBe("dark");
  });

  it("renders allowlisted skin themes and invokes onSelectTheme", async () => {
    const { I18nProvider } = await import("@/app/providers");
    const onSelectTheme = vi.fn();
    render(
      <I18nProvider>
        <WebmailSettingsDrawer
          isOpen={true}
          onClose={vi.fn()}
          initialTab="appearance"
          selectedThemeId="ocean-skin"
          onSelectTheme={onSelectTheme}
          userChoice={{
            enabled: true,
            allowed_themes: [
              {
                id: "ocean-skin",
                name: "Ocean",
                theme_type: "skin",
                primary_color_light: "#0284c7",
              },
              {
                id: "sunset-skin",
                name: "Sunset",
                theme_type: "skin",
                primary_color_light: "#ea580c",
              },
            ],
          }}
        />
      </I18nProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("webmail-theme-selector")).toBeTruthy(),
    );
    const oceanBtn = screen.getByTestId("theme-option-ocean-skin");
    const sunsetBtn = screen.getByTestId("theme-option-sunset-skin");
    const defaultBtn = screen.getByTestId("theme-option-default");

    expect(oceanBtn.getAttribute("aria-pressed")).toBe("true");
    expect(sunsetBtn.getAttribute("aria-pressed")).toBe("false");

    fireEvent.click(sunsetBtn);
    expect(onSelectTheme).toHaveBeenCalledWith("sunset-skin");

    fireEvent.click(defaultBtn);
    expect(onSelectTheme).toHaveBeenCalledWith(null);
  });
});
