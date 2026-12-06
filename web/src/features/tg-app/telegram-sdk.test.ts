import { afterEach, describe, expect, it, vi } from "vitest";
import {
  applyTelegramTheme,
  loadTelegramSDK,
  subscribeTelegramEvents,
  type TelegramWebApp,
} from "./telegram-sdk";

describe("telegram-sdk safe area and fullscreen handling", () => {
  it("sets --tg-safe-top from safeAreaInset + contentSafeAreaInset and resets to 0px when exiting fullscreen", () => {
    const wa: TelegramWebApp = {
      initData: "test",
      colorScheme: "light",
      safeAreaInset: { top: 32, bottom: 20 },
      contentSafeAreaInset: { top: 44, bottom: 0 },
      ready: vi.fn(),
      expand: vi.fn(),
    };

    applyTelegramTheme(wa);
    expect(
      document.documentElement.style.getPropertyValue("--tg-safe-top"),
    ).toBe("76px");
    expect(
      document.documentElement.style.getPropertyValue("--tg-safe-bottom"),
    ).toBe("20px");

    wa.safeAreaInset = { top: 0, bottom: 0 };
    wa.contentSafeAreaInset = { top: 0, bottom: 0 };
    applyTelegramTheme(wa);
    expect(
      document.documentElement.style.getPropertyValue("--tg-safe-top"),
    ).toBe("0px");
    expect(
      document.documentElement.style.getPropertyValue("--tg-safe-bottom"),
    ).toBe("0px");
  });

  it("subscribes to and cleans up safeAreaChanged, contentSafeAreaChanged, and fullscreenChanged", () => {
    const handlers = new Map<string, () => void>();
    const wa: TelegramWebApp = {
      initData: "test",
      colorScheme: "light",
      safeAreaInset: { top: 0 },
      contentSafeAreaInset: { top: 0 },
      ready: vi.fn(),
      expand: vi.fn(),
      onEvent: vi.fn((eventType, cb) => {
        handlers.set(eventType, cb);
      }),
      offEvent: vi.fn((eventType) => {
        handlers.delete(eventType);
      }),
    };

    const unsub = subscribeTelegramEvents(wa);
    expect(handlers.has("safeAreaChanged")).toBe(true);
    expect(handlers.has("contentSafeAreaChanged")).toBe(true);
    expect(handlers.has("fullscreenChanged")).toBe(true);

    wa.safeAreaInset = { top: 28 };
    wa.contentSafeAreaInset = { top: 52 };
    handlers.get("fullscreenChanged")?.();
    expect(
      document.documentElement.style.getPropertyValue("--tg-safe-top"),
    ).toBe("80px");

    unsub();
    expect(handlers.size).toBe(0);
  });

  afterEach(() => {
    delete window.Telegram;
  });

  it("requests fullscreen on mobile platforms when not already fullscreen", async () => {
    const requestFullscreen = vi.fn();
    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "android",
        isFullscreen: false,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).toHaveBeenCalledTimes(1);

    requestFullscreen.mockClear();
    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "tdesktop",
        isFullscreen: false,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).not.toHaveBeenCalled();

    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "ios",
        isFullscreen: true,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).not.toHaveBeenCalled();
  });
});
