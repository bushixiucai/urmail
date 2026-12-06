import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@/app/theme-provider";
import { AccountMenu } from "./account-menu";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "zh-CN", setLocale: vi.fn() }),
}));

vi.mock("@/features/webmail/mailbox-api", () => ({
  getMailboxAddress: () => "alice@example.test",
  deleteMailboxSession: vi.fn().mockResolvedValue(undefined),
  clearMailboxSession: vi.fn(),
}));

afterEach(() => {
  cleanup();
});

describe("AccountMenu", () => {
  it("renders on webmail surface without AuthProvider", () => {
    render(
      <MemoryRouter>
        <ThemeProvider>
          <AccountMenu compact currentSurface="webmail" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    const trigger = screen.getByRole("button", { name: "account_menu.label" });
    expect(trigger).toBeTruthy();
    expect(trigger.textContent).toContain("AL");
  });
});
