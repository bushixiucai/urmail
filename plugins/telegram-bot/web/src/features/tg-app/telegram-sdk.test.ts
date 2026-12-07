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
    Reflect.deleteProperty(navigator, "maxTouchPoints");
    vi.restoreAllMocks();
  });

  it("requests fullscreen on mobile platforms only and exits fullscreen on desktop/macOS", async () => {
    const setEnv = (ua: string, maxTouchPoints: number) => {
      vi.spyOn(navigator, "userAgent", "get").mockReturnValue(ua);
      Object.defineProperty(navigator, "maxTouchPoints", {
        value: maxTouchPoints,
        configurable: true,
      });
    };

    const requestFullscreen = vi.fn();
    const exitFullscreen = vi.fn();

    setEnv("Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36", 5);
    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "android",
        isFullscreen: false,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
        exitFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).toHaveBeenCalledTimes(1);
    expect(exitFullscreen).not.toHaveBeenCalled();

    // macOS client reporting platform: "ios" with desktop UA / 0 touch points
    requestFullscreen.mockClear();
    setEnv(
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15",
      0,
    );
    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "ios",
        isFullscreen: true,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
        exitFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).not.toHaveBeenCalled();
    expect(exitFullscreen).toHaveBeenCalledTimes(1);

    // Explicit macos / tdesktop platforms never request fullscreen
    exitFullscreen.mockClear();
    for (const platform of ["macos", "tdesktop"]) {
      window.Telegram = {
        WebApp: {
          initData: "test",
          platform,
          isFullscreen: false,
          ready: vi.fn(),
          expand: vi.fn(),
          requestFullscreen,
          exitFullscreen,
        },
      };
      await loadTelegramSDK();
      expect(requestFullscreen).not.toHaveBeenCalled();
    }

    setEnv("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)", 5);
    window.Telegram = {
      WebApp: {
        initData: "test",
        platform: "ios",
        isFullscreen: true,
        ready: vi.fn(),
        expand: vi.fn(),
        requestFullscreen,
        exitFullscreen,
      },
    };
    await loadTelegramSDK();
    expect(requestFullscreen).not.toHaveBeenCalled();
    expect(exitFullscreen).not.toHaveBeenCalled();
  });
});
