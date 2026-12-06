import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { AiSettingsSection } from "./ai-settings-section";
import * as mailboxApi from "@/features/webmail/mailbox-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_key: string, defaultVal?: unknown) =>
      typeof defaultVal === "string" ? defaultVal : _key,
  }),
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    fetchMailboxAISettings: vi.fn(),
    updateMailboxAISettings: vi.fn(),
    grantMailboxAIConsent: vi.fn(),
    fetchMailboxAIModels: vi.fn(),
  };
});

describe("AiSettingsSection", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  const baseAISettings: mailboxApi.MailboxAISettingsResponse = {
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
      daily_call_limit: 100,
      used_calls: 15,
      daily_token_limit: 100000,
      used_tokens: 1200,
    },
  };

  beforeEach(() => {
    vi.mocked(mailboxApi.fetchMailboxAISettings).mockResolvedValue(
      baseAISettings,
    );
    vi.mocked(mailboxApi.updateMailboxAISettings).mockResolvedValue({
      saved: true,
      ai: baseAISettings.ai,
    });
    vi.mocked(mailboxApi.grantMailboxAIConsent).mockResolvedValue({
      cloud_consented: true,
    });
    vi.mocked(mailboxApi.fetchMailboxAIModels).mockResolvedValue({
      status: "ok",
      models: ["gpt-4o", "gpt-4o-mini", "deepseek-chat"],
    });
  });

  it("renders initial state with billing banner and unexpanded BYOK", async () => {
    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("ai-settings-section")).toBeTruthy();
    });

    const checkbox = screen.getByTestId("checkbox-use-custom-ai");
    expect((checkbox as HTMLInputElement).checked).toBe(false);

    // BYOK fields should be hidden initially
    expect(screen.queryByTestId("select-ai-provider")).toBeNull();
    expect(screen.queryByTestId("input-ai-endpoint")).toBeNull();

    // Budget card should be rendered
    expect(screen.getByTestId("ai-budget-container")).toBeTruthy();
    expect(screen.getByText("15 / 100")).toBeTruthy();
  });

  it("expands BYOK configuration and handles write-only API key state", async () => {
    vi.mocked(mailboxApi.fetchMailboxAISettings).mockResolvedValueOnce({
      ...baseAISettings,
      ai: {
        use_custom: true,
        provider: "openai",
        endpoint: "https://api.openai.com/v1",
        model: "gpt-4o",
        key_configured: true,
      },
    });

    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("checkbox-use-custom-ai")).toBeTruthy();
    });

    // Checkbox is checked
    expect(
      (screen.getByTestId("checkbox-use-custom-ai") as HTMLInputElement)
        .checked,
    ).toBe(true);

    // Form inputs are visible
    expect(screen.getByTestId("select-ai-provider")).toBeTruthy();
    expect(screen.getByTestId("input-ai-endpoint")).toBeTruthy();

    // Key is configured: badge rendered, NO password input
    expect(screen.getByTestId("badge-key-configured")).toBeTruthy();
    expect(screen.getByTestId("btn-clear-ai-key")).toBeTruthy();
    expect(screen.queryByTestId("input-ai-api-key")).toBeNull();

    // Click "Clear Key"
    fireEvent.click(screen.getByTestId("btn-clear-ai-key"));

    // Badge disappears and password input is revealed
    expect(screen.queryByTestId("badge-key-configured")).toBeNull();
    const apiKeyInput = screen.getByTestId("input-ai-api-key");
    expect(apiKeyInput).toBeTruthy();

    // Click Save
    fireEvent.click(screen.getByTestId("btn-save-ai-settings"));

    await waitFor(() => {
      expect(mailboxApi.updateMailboxAISettings).toHaveBeenCalledWith(
        expect.objectContaining({
          use_custom: true,
          clear_api_key: true,
        }),
      );
    });
  });

  it("validates endpoint URL and blocks save when invalid", async () => {
    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("checkbox-use-custom-ai")).toBeTruthy();
    });

    // Turn on BYOK
    fireEvent.click(screen.getByTestId("checkbox-use-custom-ai"));

    const endpointInput = screen.getByTestId("input-ai-endpoint");
    fireEvent.change(endpointInput, {
      target: { value: "invalid-url-no-scheme" },
    });

    // Error message shown
    expect(
      screen.getByText("Endpoint URL must start with http:// or https://"),
    ).toBeTruthy();

    // Save button disabled
    const saveBtn = screen.getByTestId(
      "btn-save-ai-settings",
    ) as HTMLButtonElement;
    expect(saveBtn.disabled).toBe(true);

    // Fix URL
    fireEvent.change(endpointInput, {
      target: { value: "https://api.deepseek.com/v1" },
    });
    expect(saveBtn.disabled).toBe(false);
  });

  it("tests connection and loads models", async () => {
    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("checkbox-use-custom-ai")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("checkbox-use-custom-ai"));

    const endpointInput = screen.getByTestId("input-ai-endpoint");
    fireEvent.change(endpointInput, {
      target: { value: "https://api.openai.com/v1" },
    });

    const apiKeyInput = screen.getByTestId("input-ai-api-key");
    fireEvent.change(apiKeyInput, { target: { value: "sk-test-secret" } });

    const testBtn = screen.getByTestId("btn-test-ai-models");
    fireEvent.click(testBtn);

    await waitFor(() => {
      expect(mailboxApi.fetchMailboxAIModels).toHaveBeenCalledWith({
        provider: "openai",
        endpoint: "https://api.openai.com/v1",
        model: undefined,
        api_key: "sk-test-secret",
      });
      expect(screen.getByTestId("test-connection-result")).toBeTruthy();
    });

    // Filled models dropdown with first model selected
    const modelSelect = screen.getByTestId(
      "select-ai-model",
    ) as HTMLSelectElement;
    expect(modelSelect.value).toBe("gpt-4o");
    expect(screen.getByText("gpt-4o-mini")).toBeTruthy();

    // Toggle to manual input and back
    fireEvent.click(screen.getByText("Manual input"));
    expect(screen.getByTestId("input-ai-model")).toBeTruthy();
    fireEvent.click(screen.getByText("Select from list"));
    expect(screen.getByTestId("select-ai-model")).toBeTruthy();
  });

  it("handles test connection failure gracefully", async () => {
    vi.mocked(mailboxApi.fetchMailboxAIModels).mockRejectedValueOnce(
      new Error("ECONNREFUSED"),
    );

    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("checkbox-use-custom-ai")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("checkbox-use-custom-ai"));

    const testBtn = screen.getByTestId("btn-test-ai-models");
    fireEvent.click(testBtn);

    await waitFor(() => {
      expect(
        screen.getByText(
          "Connection test failed, please check endpoint and key",
        ),
      ).toBeTruthy();
    });
  });

  it("hides BYOK toggle when personal_byok_mode is disabled", async () => {
    vi.mocked(mailboxApi.fetchMailboxAISettings).mockResolvedValueOnce({
      ...baseAISettings,
      personal_byok_mode: "disabled",
    });

    render(<AiSettingsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("ai-settings-section")).toBeTruthy();
    });

    expect(screen.queryByTestId("checkbox-use-custom-ai")).toBeNull();
    expect(
      screen.getByText(
        "Personal BYOK is disabled by the administrator. System-configured AI service is used.",
      ),
    ).toBeTruthy();
  });
});
