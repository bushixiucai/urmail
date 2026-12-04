import { afterEach } from "vitest";
import { configure } from "@testing-library/dom";

configure({ asyncUtilTimeout: 10000 });

if (typeof globalThis.ResizeObserver === "undefined") {
  globalThis.ResizeObserver = class ResizeObserver {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}

afterEach(() => {
  if (typeof window !== "undefined") {
    try {
      window.sessionStorage?.clear();
      window.localStorage?.clear();
    } catch {
      // ignore
    }
  }
});
