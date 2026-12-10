import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  EXT_BOOT_FAILURE_THRESHOLD,
  EXT_BOOT_IDLE_CLEAR_MS,
  EXT_BOOT_MIN_FAILURE_AGE_MS,
  EXT_BOOT_STORAGE_KEY,
  clearExtensionBootMarker,
  completeExtensionBoot,
  noteServerSafeMode,
  resetExtensionWatchdogForTests,
  resolveExtensionBoot,
} from "./extension-watchdog";

function memoryStorage() {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
    removeItem: (k: string) => void data.delete(k),
  };
}

describe("extension boot watchdog", () => {
  beforeEach(() => {
    resetExtensionWatchdogForTests();
    vi.useFakeTimers();
  });
  afterEach(() => {
    resetExtensionWatchdogForTests();
    vi.useRealTimers();
  });

  it("arms a marker on a clean start without entering safe mode", () => {
    const storage = memoryStorage();
    const decision = resolveExtensionBoot({ storage, search: "" });
    expect(decision.safeMode).toBe(false);
    const marker = JSON.parse(storage.data.get(EXT_BOOT_STORAGE_KEY) ?? "{}");
    expect(marker.failures).toBe(0);
    expect(typeof marker.ts).toBe("number");
  });

  it("clears the marker once the first activation round stayed idle", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    completeExtensionBoot({ storage });
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);
    vi.advanceTimersByTime(EXT_BOOT_IDLE_CLEAR_MS + 10);
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(false);
  });

  it("keeps the marker when a load timed out", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    completeExtensionBoot({ storage, timedOut: true });
    vi.advanceTimersByTime(EXT_BOOT_IDLE_CLEAR_MS * 3);
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);
  });

  it("counts consecutive incomplete boots and enters safe mode at the threshold", () => {
    const storage = memoryStorage();
    // Boot 1: marker armed (failures 0) but the page "hangs" and is reloaded.
    expect(resolveExtensionBoot({ storage, search: "" }).safeMode).toBe(false);

    // Boot 2 (new document): marker still present -> one failure.
    vi.advanceTimersByTime(EXT_BOOT_MIN_FAILURE_AGE_MS + 1);
    resetExtensionWatchdogForTests();
    const second = resolveExtensionBoot({ storage, search: "" });
    expect(second.safeMode).toBe(false);
    expect(second.failures).toBe(1);

    // Boot 3: second consecutive failure reaches the threshold.
    vi.advanceTimersByTime(EXT_BOOT_MIN_FAILURE_AGE_MS + 1);
    resetExtensionWatchdogForTests();
    const third = resolveExtensionBoot({ storage, search: "" });
    expect(EXT_BOOT_FAILURE_THRESHOLD).toBe(2);
    expect(third.safeMode).toBe(true);
    expect(third.reason).toBe("watchdog");
    expect(
      JSON.parse(storage.data.get(EXT_BOOT_STORAGE_KEY) ?? "{}").failures,
    ).toBeGreaterThanOrEqual(2);

    // The tab stays in safe mode on the next reload until the user exits.
    resetExtensionWatchdogForTests();
    expect(resolveExtensionBoot({ storage, search: "" }).safeMode).toBe(true);
  });

  it("does not count quick in-and-out visits before the idle window as failures", () => {
    const storage = memoryStorage();
    // Visit 1 starts and is left within a second (no hang).
    resolveExtensionBoot({ storage, search: "" });
    for (let i = 0; i < 5; i += 1) {
      vi.advanceTimersByTime(500);
      resetExtensionWatchdogForTests();
      const decision = resolveExtensionBoot({ storage, search: "" });
      expect(decision.safeMode).toBe(false);
      expect(decision.failures).toBe(0);
    }
  });

  it("still escalates a real hang: markers older than the minimum age are counted", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    vi.advanceTimersByTime(EXT_BOOT_MIN_FAILURE_AGE_MS + 1);
    resetExtensionWatchdogForTests();
    expect(resolveExtensionBoot({ storage, search: "" }).failures).toBe(1);
  });

  it("clears the marker on pagehide once the boot completed without a timeout", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    completeExtensionBoot({ storage });
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);
    window.dispatchEvent(new Event("pagehide"));
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(false);
  });

  it("keeps the marker on pagehide when the boot never completed or timed out", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    window.dispatchEvent(new Event("pagehide"));
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);

    completeExtensionBoot({ storage, timedOut: true });
    window.dispatchEvent(new Event("pagehide"));
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);
  });

  it("re-arming the boot cancels the pending pagehide clear", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    completeExtensionBoot({ storage });
    // e.g. a locale change reloads extensions in the same document.
    resolveExtensionBoot({ storage, search: "" });
    window.dispatchEvent(new Event("pagehide"));
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(true);
  });

  it("does not count a failure for repeated calls inside one document", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    const again = resolveExtensionBoot({ storage, search: "" });
    expect(again.safeMode).toBe(false);
    expect(again.failures).toBe(0);
  });

  it("enters safe mode for ?safe_mode=1 without arming the marker", () => {
    const storage = memoryStorage();
    const decision = resolveExtensionBoot({
      storage,
      search: "?safe_mode=1",
    });
    expect(decision).toMatchObject({ safeMode: true, reason: "query" });
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(false);
  });

  it("clears the marker when safe mode is exited or reported by the server", () => {
    const storage = memoryStorage();
    resolveExtensionBoot({ storage, search: "" });
    noteServerSafeMode({ storage });
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(false);

    resolveExtensionBoot({ storage, search: "" });
    clearExtensionBootMarker({ storage });
    expect(storage.data.has(EXT_BOOT_STORAGE_KEY)).toBe(false);
  });
});
