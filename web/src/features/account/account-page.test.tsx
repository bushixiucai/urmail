import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AccountPage } from "./account-page";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? key,
    i18n: { language: "zh-CN" },
  }),
}));

vi.mock("@/features/auth/mfa-settings-page", () => ({
  MfaSettingsPage: ({ section }: { section?: string }) => (
    <div data-testid="mfa-settings-page" data-section={section}>
      MfaSettingsPage:{section}
    </div>
  ),
}));

vi.mock("@/features/openplatform/personal-tokens-section", () => ({
  PersonalTokensSection: ({ authMode }: { authMode?: string }) => (
    <div data-testid="personal-tokens-section" data-auth-mode={authMode}>
      PersonalTokensSection:{authMode}
    </div>
  ),
}));

function LocationSearch() {
  const loc = useLocation();
  return <div data-testid="location-search">{loc.search}</div>;
}

function renderAccount(initialEntry = "/console/account") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AccountPage />
        <LocationSearch />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AccountPage", () => {
  afterEach(() => {
    cleanup();
  });

  it("renders all 4 unified tabs and switches between password, mfa, sessions, and tokens", () => {
    renderAccount("/console/account");

    expect(
      screen.getByRole("heading", { name: "个人账号与安全" }),
    ).toBeTruthy();

    const passwordTab = screen.getByRole("tab", { name: "修改密码" });
    const mfaTab = screen.getByRole("tab", { name: "MFA 与 Telegram" });
    const sessionsTab = screen.getByRole("tab", { name: "活跃会话" });
    const tokensTab = screen.getByRole("tab", { name: "个人访问令牌 (PAT)" });

    // Default tab is mfa
    expect(mfaTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("mfa-settings-page").textContent).toBe(
      "MfaSettingsPage:mfa",
    );

    // Switch to password
    fireEvent.click(passwordTab);
    expect(passwordTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("mfa-settings-page").textContent).toBe(
      "MfaSettingsPage:password",
    );
    expect(screen.getByTestId("location-search").textContent).toBe(
      "?tab=password",
    );

    // Switch to sessions
    fireEvent.click(sessionsTab);
    expect(sessionsTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("mfa-settings-page").textContent).toBe(
      "MfaSettingsPage:sessions",
    );
    expect(screen.getByTestId("location-search").textContent).toBe(
      "?tab=sessions",
    );

    // Switch to tokens
    fireEvent.click(tokensTab);
    expect(tokensTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.queryByTestId("mfa-settings-page")).toBeNull();
    expect(screen.getByTestId("personal-tokens-section").textContent).toBe(
      "PersonalTokensSection:panel",
    );
    expect(screen.getByTestId("location-search").textContent).toBe(
      "?tab=tokens",
    );
  });

  it("falls back legacy ?tab=security to the mfa tab", () => {
    renderAccount("/console/account?tab=security");

    const mfaTab = screen.getByRole("tab", { name: "MFA 与 Telegram" });
    expect(mfaTab.getAttribute("aria-selected")).toBe("true");
    expect(screen.getByTestId("mfa-settings-page").textContent).toBe(
      "MfaSettingsPage:mfa",
    );
  });
});
