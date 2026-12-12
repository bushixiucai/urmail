import { createElement, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@/app/theme-provider";
import { WorkspaceThemeContext } from "@/features/workspace/workspace-theme-context";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import {
  HIGH_CONTRAST_SUPPLEMENT_ID,
  useWebmailPreferences,
} from "./use-webmail-preferences";

function wrapper({ children }: { children: ReactNode }) {
  return createElement(ThemeProvider, null, children);
}

describe("useWebmailPreferences", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it("hydrates server preferences over stale localStorage without triggering PUT", () => {
    vi.useFakeTimers();
    localStorage.setItem("urmail.webmail.density", "compact");
    localStorage.setItem("urmail.webmail.split_mode", "vertical");
    localStorage.setItem("urmail.webmail.paper_light", "1");
    localStorage.setItem("urmail.webmail.high_contrast", "0");
    localStorage.setItem("urmail.theme", "light");

    const fetchMock = vi.fn().mockResolvedValue({ ok: true });
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(mailboxApi, "getMailboxToken").mockReturnValue("tok-123");

    const { result } = renderHook(
      () =>
        useWebmailPreferences({
          serverPreferences: {
            supplement_theme_ids: [HIGH_CONTRAST_SUPPLEMENT_ID],
            theme_mode: "dark",
            density: "comfortable",
            split_mode: "horizontal",
            mail_paper_light: false,
          },
        }),
      { wrapper },
    );

    expect(result.current.highContrast).toBe(true);
    expect(result.current.themeMode).toBe("dark");
    expect(result.current.density).toBe("comfortable");
    expect(result.current.splitMode).toBe("horizontal");
    expect(result.current.mailPaperLight).toBe(false);

    expect(localStorage.getItem("urmail.webmail.high_contrast")).toBe("1");
    expect(localStorage.getItem("urmail.webmail.density")).toBe("comfortable");
    expect(localStorage.getItem("urmail.webmail.split_mode")).toBe(
      "horizontal",
    );
    expect(localStorage.getItem("urmail.webmail.paper_light")).toBe("0");

    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("debounces PATCH /api/v1/mailbox/preferences/appearance (~300ms) on user preference changes", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValue({ ok: true });
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(mailboxApi, "getMailboxToken").mockReturnValue("tok-xyz");

    const { result } = renderHook(() => useWebmailPreferences(), { wrapper });

    act(() => {
      result.current.setDensity("list_only");
      result.current.setSplitMode("none");
      result.current.setThemeMode("dark");
      result.current.setMailPaperLight(false);
    });

    expect(fetchMock).not.toHaveBeenCalled();

    await act(async () => {
      vi.advanceTimersByTime(300);
      await Promise.resolve();
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/v1/mailbox/preferences/appearance");
    expect(init.method).toBe("PATCH");
    expect(init.credentials).toBe("include");
    expect((init.headers as Record<string, string>).Authorization).toBe(
      "Bearer tok-xyz",
    );
    expect(JSON.parse(String(init.body))).toEqual({
      supplement_theme_ids: [],
      theme_mode: "dark",
      density: "list_only",
      split_mode: "none",
      mail_paper_light: false,
    });
  });

  it("enforces colorModeLocked + colorModeDefault and makes setThemeMode a no-op", () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValue({ ok: true });
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(mailboxApi, "getMailboxToken").mockReturnValue("tok-locked");

    const { result } = renderHook(
      () =>
        useWebmailPreferences({
          colorModeLocked: true,
          colorModeDefault: "light",
          serverPreferences: {
            theme_mode: "dark",
          },
        }),
      { wrapper },
    );

    expect(result.current.themeMode).toBe("light");

    act(() => {
      result.current.setThemeMode("dark");
    });

    expect(result.current.themeMode).toBe("light");
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("swallows network errors gracefully when setHighContrast persists", async () => {
    const fetchMock = vi.fn().mockRejectedValue(new Error("network down"));
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(mailboxApi, "getMailboxToken").mockReturnValue("tok-err");

    const { result } = renderHook(() => useWebmailPreferences(), { wrapper });

    await expect(
      act(async () => {
        await result.current.setHighContrast(true);
      }),
    ).resolves.toBeUndefined();

    expect(result.current.highContrast).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body)).supplement_theme_ids).toEqual([
      HIGH_CONTRAST_SUPPLEMENT_ID,
    ]);
  });

  it("unwraps data.preferences from GET /api/v1/mailbox/preferences/appearance on mount", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        preferences: {
          supplement_theme_ids: [HIGH_CONTRAST_SUPPLEMENT_ID],
          density: "comfortable",
          split_mode: "horizontal",
          mail_paper_light: false,
        },
      }),
    });
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(mailboxApi, "getMailboxToken").mockReturnValue("tok-mount");

    const { result } = renderHook(
      () => useWebmailPreferences({ fetchOnMount: true }),
      { wrapper },
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(result.current.highContrast).toBe(true);
    expect(result.current.density).toBe("comfortable");
    expect(result.current.splitMode).toBe("horizontal");
    expect(result.current.mailPaperLight).toBe(false);
  });

  it("propagates theme_mode and preference edits to WorkspaceThemeContext.patchUserPreferences", () => {
    const patchUserPreferences = vi.fn();
    const ctxWrapper = ({ children }: { children: ReactNode }) =>
      createElement(
        ThemeProvider,
        null,
        createElement(
          WorkspaceThemeContext.Provider,
          {
            value: {
              userPreferences: { theme_mode: "light" },
              reloadThemeBootstrap: vi.fn(),
              patchUserPreferences,
            },
          },
          children,
        ),
      );

    const { result } = renderHook(
      () =>
        useWebmailPreferences({
          serverPreferences: { theme_mode: "light" },
        }),
      { wrapper: ctxWrapper },
    );

    expect(result.current.themeMode).toBe("light");

    act(() => {
      result.current.setThemeMode("dark");
      result.current.setDensity("comfortable");
    });

    expect(result.current.themeMode).toBe("dark");
    expect(patchUserPreferences).toHaveBeenCalledWith({ theme_mode: "dark" });
    expect(patchUserPreferences).toHaveBeenCalledWith({
      density: "comfortable",
    });
  });
});
