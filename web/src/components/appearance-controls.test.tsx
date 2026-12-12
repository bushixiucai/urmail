import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ThemeProvider } from "@/app/theme-provider";
import { WorkspaceThemeContext } from "@/features/workspace/workspace-theme-context";
import { AppearanceControls } from "./appearance-controls";
const state = vi.hoisted(() => ({
  setLocale: vi.fn(),
  hasMailboxSession: false,
  mailboxToken: null as string | null,
}));
vi.mock("@/features/webmail/mailbox-api", () => ({
  hasMailboxSession: () => state.hasMailboxSession,
  getMailboxToken: () => state.mailboxToken,
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
vi.mock("@/app/providers", () => ({
  useI18nLocale: () => ({ locale: "en", setLocale: state.setLocale }),
}));
afterEach(() => {
  cleanup();
  state.setLocale.mockClear();
  state.hasMailboxSession = false;
  state.mailboxToken = null;
  vi.unstubAllGlobals();
  localStorage.clear();
  document.documentElement.classList.remove("dark");
});
it("exposes native named controls for both languages and all appearance modes", () => {
  const view = render(
    <ThemeProvider>
      <AppearanceControls />
    </ThemeProvider>,
  );
  const language = view.getByRole("combobox", { name: "appearance.language" });
  fireEvent.change(language, { target: { value: "zh-CN" } });
  expect(state.setLocale).toHaveBeenCalledWith("zh-CN");
  const theme = view.getByRole("combobox", { name: "appearance.theme" });
  expect(
    Array.from((theme as HTMLSelectElement).options, (option) => option.value),
  ).toEqual(["system", "light", "dark"]);
  fireEvent.change(theme, { target: { value: "dark" } });
  expect(document.documentElement.classList.contains("dark")).toBe(true);
});

it("syncs mailbox theme mode for cookie-only sessions without Authorization header", async () => {
  state.hasMailboxSession = true;
  state.mailboxToken = null;
  const fetchMock = vi.fn(
    async () => new Response(JSON.stringify({}), { status: 200 }),
  );
  vi.stubGlobal("fetch", fetchMock);

  const view = render(
    <ThemeProvider>
      <AppearanceControls />
    </ThemeProvider>,
  );
  fireEvent.change(view.getByRole("combobox", { name: "appearance.theme" }), {
    target: { value: "dark" },
  });

  await waitFor(() => {
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
  const patchInit = (fetchMock.mock.calls[0] as unknown[])[1] as RequestInit;
  expect(
    (patchInit.headers as Record<string, string>).Authorization,
  ).toBeUndefined();
});

it("updates WorkspaceThemeContext.userPreferences when theme mode changes", () => {
  const patchUserPreferences = vi.fn();
  const view = render(
    <ThemeProvider>
      <WorkspaceThemeContext.Provider
        value={{
          userPreferences: { theme_mode: "light" },
          reloadThemeBootstrap: vi.fn(),
          patchUserPreferences,
        }}
      >
        <AppearanceControls />
      </WorkspaceThemeContext.Provider>
    </ThemeProvider>,
  );

  fireEvent.change(view.getByRole("combobox", { name: "appearance.theme" }), {
    target: { value: "dark" },
  });

  expect(patchUserPreferences).toHaveBeenCalledWith({ theme_mode: "dark" });
});
