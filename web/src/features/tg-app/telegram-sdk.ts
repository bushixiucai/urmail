export interface TelegramWebApp {
  initData: string;
  colorScheme?: "light" | "dark";
  themeParams?: Record<string, string>;
  isExpanded?: boolean;
  ready: () => void;
  expand: () => void;
  close?: () => void;
  BackButton?: {
    show: () => void;
    hide: () => void;
    onClick: (cb: () => void) => void;
    offClick: (cb: () => void) => void;
  };
  HapticFeedback?: {
    impactOccurred?: (style: "light" | "medium" | "heavy") => void;
    notificationOccurred?: (type: "error" | "success" | "warning") => void;
  };
}

declare global {
  interface Window {
    Telegram?: {
      WebApp?: TelegramWebApp;
    };
  }
}

const SCRIPT_SRC = "https://telegram.org/js/telegram-web-app.js";

export function getTelegramWebApp(): TelegramWebApp | null {
  return window.Telegram?.WebApp ?? null;
}

export function applyTelegramTheme(wa: TelegramWebApp | null): void {
  if (!wa) return;
  const root = document.documentElement;
  if (wa.colorScheme === "dark") {
    root.classList.add("dark");
  } else if (wa.colorScheme === "light") {
    root.classList.remove("dark");
  }
  const tp = wa.themeParams;
  if (!tp) return;
  if (tp.bg_color) root.style.setProperty("--tg-theme-bg-color", tp.bg_color);
  if (tp.text_color) root.style.setProperty("--tg-theme-text-color", tp.text_color);
  if (tp.hint_color) root.style.setProperty("--tg-theme-hint-color", tp.hint_color);
  if (tp.button_color) root.style.setProperty("--tg-theme-button-color", tp.button_color);
  if (tp.button_text_color) root.style.setProperty("--tg-theme-button-text-color", tp.button_text_color);
  if (tp.secondary_bg_color) root.style.setProperty("--tg-theme-secondary-bg-color", tp.secondary_bg_color);
}

export async function loadTelegramSDK(timeoutMs = 2500): Promise<TelegramWebApp | null> {
  const existing = getTelegramWebApp();
  if (existing) {
    existing.ready();
    existing.expand();
    applyTelegramTheme(existing);
    return existing;
  }

  await new Promise<void>((resolve) => {
    const script = document.createElement("script");
    script.src = SCRIPT_SRC;
    script.async = true;
    const timer = window.setTimeout(() => resolve(), timeoutMs);
    script.onload = () => {
      window.clearTimeout(timer);
      resolve();
    };
    script.onerror = () => {
      window.clearTimeout(timer);
      resolve();
    };
    document.head.appendChild(script);
  });

  const wa = getTelegramWebApp();
  if (wa) {
    wa.ready();
    wa.expand();
    applyTelegramTheme(wa);
  }
  return wa;
}

export function hapticSuccess(): void {
  getTelegramWebApp()?.HapticFeedback?.notificationOccurred?.("success");
}
