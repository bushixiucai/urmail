import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";
import {
  loadWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
} from "@urmail/sdk";
import { resetWorkspaceExtensionStateForTests } from "../../packages/sdk/esm-loader";
import { ExtensionRuntimeGuard } from "./extension-runtime-guard";

afterEach(() => {
  cleanup();
  unloadAllWorkspaceExtensions();
  resetWorkspaceExtensionStateForTests();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function dirtyRealm() {
  vi.spyOn(console, "warn").mockImplementation(() => {});
  await loadWorkspaceExtensions({
    pathname: "/workspace",
    extensions: [{ id: "g", kind: "plugin", entryUrl: "/ext/g.js" }],
    importer: async () => ({ activate: () => {} }),
  });
}

describe("ExtensionRuntimeGuard", () => {
  it("replaces an SPA transition to /login or /console with a full load when extension code is live", async () => {
    await dirtyRealm();
    const replace = vi.fn();
    vi.stubGlobal("location", { ...window.location, replace });
    render(
      <MemoryRouter initialEntries={["/login?next=/workspace"]}>
        <ExtensionRuntimeGuard />
      </MemoryRouter>,
    );
    expect(replace).toHaveBeenCalledWith("/login?next=/workspace");
  });

  it("does nothing inside the workspace or when no extension code was loaded", async () => {
    const replace = vi.fn();
    vi.stubGlobal("location", { ...window.location, replace });
    render(
      <MemoryRouter initialEntries={["/login"]}>
        <ExtensionRuntimeGuard />
      </MemoryRouter>,
    );
    expect(replace).not.toHaveBeenCalled();
    cleanup();

    await dirtyRealm();
    render(
      <MemoryRouter initialEntries={["/workspace/mail"]}>
        <ExtensionRuntimeGuard />
      </MemoryRouter>,
    );
    expect(replace).not.toHaveBeenCalled();
  });
});
