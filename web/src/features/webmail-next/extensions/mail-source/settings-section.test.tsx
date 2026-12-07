import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, afterEach } from "vitest";
import { MailSourceAccountsSection } from "./settings-section";
import * as api from "./api";

vi.mock("react-i18next", () => ({
  initReactI18next: { type: "3rdParty", init: () => {} },
  useTranslation: () => ({
    t: (k: string, defaultOrParams?: unknown) =>
      typeof defaultOrParams === "string" ? defaultOrParams : k,
  }),
}));

vi.mock("./api", async (importOriginal) => {
  const actual = await importOriginal<typeof api>();
  return {
    ...actual,
    getMailSourceStatus: vi.fn(),
    listMailSourceAccounts: vi.fn(),
    testMailSourceAccount: vi.fn(),
    createMailSourceAccount: vi.fn(),
    updateMailSourceAccount: vi.fn(),
    deleteMailSourceAccount: vi.fn(),
    syncMailSourceAccount: vi.fn(),
    startMailSourceOAuth: vi.fn(),
  };
});

describe("MailSourceAccountsSection", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders linked accounts with auth_status badges and triggers manual sync", async () => {
    vi.mocked(api.syncMailSourceAccount).mockResolvedValue({
      ok: true,
      synced: 3,
    });

    render(
      <MailSourceAccountsSection
        status={{
          enabled: true,
          allow_user_binding: true,
          google_oauth_enabled: true,
          msgraph_oauth_enabled: true,
        }}
        accounts={[
          {
            id: "acc-ok",
            provider: "generic_imap_smtp",
            email: "user@qq.com",
            enabled: true,
            imap_host: "imap.qq.com",
            auth_status: "ok",
            last_sync_unix: 1730000000,
          },
          {
            id: "acc-reauth",
            provider: "gmail",
            email: "me@gmail.com",
            enabled: true,
            auth_status: "reauth_required",
            last_error: "OAuth token expired",
          },
        ]}
        onAccountsChanged={vi.fn()}
      />,
    );

    expect(screen.getByTestId("btn-oauth-gmail")).toBeTruthy();
    expect(screen.getByTestId("btn-oauth-msgraph")).toBeTruthy();
    expect(
      screen.getByTestId("external-status-badge-acc-ok").textContent,
    ).toContain("Healthy");
    expect(
      screen.getByTestId("external-status-badge-acc-reauth").textContent,
    ).toContain("Re-auth Required");

    fireEvent.click(screen.getByTestId("btn-sync-external-acc-ok"));
    await waitFor(() => {
      expect(api.syncMailSourceAccount).toHaveBeenCalledWith("acc-ok");
    });

    vi.mocked(api.startMailSourceOAuth).mockResolvedValue({
      auth_url: "",
      state: "s1",
    });
    fireEvent.click(screen.getByTestId("btn-oauth-gmail"));
    await waitFor(() => {
      expect(api.startMailSourceOAuth).toHaveBeenCalledWith("gmail");
    });
  });

  it("normalizes oauth_providers from getMailSourceStatus response", async () => {
    vi.mocked(api.getMailSourceStatus).mockResolvedValue({
      enabled: true,
      allow_user_binding: true,
      google_oauth_enabled: true,
      msgraph_oauth_enabled: false,
      oauth_providers: { gmail: true, msgraph: false },
    });
    vi.mocked(api.listMailSourceAccounts).mockResolvedValue([]);

    render(<MailSourceAccountsSection />);

    await waitFor(() => {
      expect(screen.getByTestId("btn-oauth-gmail")).toBeTruthy();
    });
    expect(screen.queryByTestId("btn-oauth-msgraph")).toBeNull();
  });

  it("populates IMAP/SMTP fields from preset picker and runs connection test", async () => {
    vi.mocked(api.testMailSourceAccount).mockResolvedValue({
      ok: true,
      imap_ok: true,
      smtp_ok: true,
    });

    render(
      <MailSourceAccountsSection
        status={{ enabled: true, allow_user_binding: true }}
        accounts={[]}
        onAccountsChanged={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("btn-add-external-account"));
    fireEvent.change(screen.getByTestId("external-preset-select"), {
      target: { value: "icloud" },
    });

    expect(
      (screen.getByTestId("external-imap-host-input") as HTMLInputElement)
        .value,
    ).toBe("imap.mail.me.com");
    expect(
      (screen.getByTestId("external-smtp-port-input") as HTMLInputElement)
        .value,
    ).toBe("587");
    expect(
      (screen.getByTestId("external-smtp-tls-select") as HTMLSelectElement)
        .value,
    ).toBe("starttls");

    fireEvent.change(screen.getByTestId("external-email-input"), {
      target: { value: "alex@icloud.com" },
    });
    fireEvent.change(screen.getByTestId("external-password-input"), {
      target: { value: "app-pass-1234" },
    });

    fireEvent.click(screen.getByTestId("btn-test-external-connection"));
    await waitFor(() => {
      expect(api.testMailSourceAccount).toHaveBeenCalledWith(
        expect.objectContaining({
          email: "alex@icloud.com",
          imap_host: "imap.mail.me.com",
          smtp_port: 587,
          smtp_tls_mode: "starttls",
        }),
      );
    });
    expect(screen.getByTestId("external-test-result").textContent).toContain(
      "Connection verified",
    );
  });
});
