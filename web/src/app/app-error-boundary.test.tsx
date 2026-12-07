import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { AppErrorBoundary, isChunkLoadError } from "./app-error-boundary";

function Bomb({ shouldThrow }: { shouldThrow: boolean }) {
  if (shouldThrow) {
    throw new Error("boom render failure");
  }
  return <div data-testid="healthy-child">ok</div>;
}

describe("isChunkLoadError", () => {
  it("recognizes Vite and browser dynamic import chunk errors", () => {
    expect(
      isChunkLoadError(
        new Error("Failed to fetch dynamically imported module: /assets/x.js"),
      ),
    ).toBe(true);
    expect(
      isChunkLoadError(new Error("Importing a module script failed.")),
    ).toBe(true);
    expect(
      isChunkLoadError(new Error("ChunkLoadError: Loading chunk 12")),
    ).toBe(true);
    expect(isChunkLoadError(new Error("Cannot read properties of null"))).toBe(
      false,
    );
  });
});

describe("AppErrorBoundary", () => {
  it("catches render errors and recovers on retry or resetKey change", () => {
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      let shouldThrow = true;
      function DynamicBomb() {
        return <Bomb shouldThrow={shouldThrow} />;
      }

      const { rerender } = render(
        <AppErrorBoundary resetKey="/a">
          <DynamicBomb />
        </AppErrorBoundary>,
      );

      expect(screen.getByTestId("app-error-boundary-fallback")).toBeTruthy();
      expect(screen.getByText("boom render failure")).toBeTruthy();

      shouldThrow = false;
      fireEvent.click(screen.getByTestId("app-error-boundary-retry"));
      expect(screen.getByTestId("healthy-child")).toBeTruthy();

      shouldThrow = true;
      rerender(
        <AppErrorBoundary resetKey="/a">
          <DynamicBomb />
        </AppErrorBoundary>,
      );
      expect(screen.getByTestId("app-error-boundary-fallback")).toBeTruthy();

      shouldThrow = false;
      rerender(
        <AppErrorBoundary resetKey="/b">
          <DynamicBomb />
        </AppErrorBoundary>,
      );
      expect(screen.getByTestId("healthy-child")).toBeTruthy();
    } finally {
      spy.mockRestore();
    }
  });
});
