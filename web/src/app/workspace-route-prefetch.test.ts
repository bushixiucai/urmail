import { afterEach, describe, expect, it, vi } from "vitest";
import {
  prefetchWorkspaceRoute,
  workspacePrefetchHandlers,
  workspaceRouteIdForPath,
  workspaceRouteLoaders,
} from "./workspace-route-prefetch";

describe("workspaceRouteIdForPath", () => {
  it("maps nav paths onto route ids", () => {
    expect(workspaceRouteIdForPath("/workspace")).toBe("home");
    expect(workspaceRouteIdForPath("/workspace/")).toBe("home");
    expect(workspaceRouteIdForPath("/workspace/mail/folder/x")).toBe("mail");
    expect(workspaceRouteIdForPath("/workspace/directory")).toBe("contacts");
    expect(workspaceRouteIdForPath("/workspace/apps/foo")).toBe("apps");
    expect(workspaceRouteIdForPath("/workspace/notifications")).toBeUndefined();
    expect(workspaceRouteIdForPath("/console")).toBeUndefined();
  });

  it("returns no handlers for non-prefetchable links", () => {
    expect(workspacePrefetchHandlers("/console")).toEqual({});
    expect(Object.keys(workspacePrefetchHandlers("/workspace/tasks"))).toEqual([
      "onMouseEnter",
      "onFocus",
      "onTouchStart",
    ]);
  });
});

describe("prefetchWorkspaceRoute", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    Object.defineProperty(navigator, "connection", {
      configurable: true,
      value: undefined,
    });
  });

  it("does nothing under Save-Data", () => {
    Object.defineProperty(navigator, "connection", {
      configurable: true,
      value: { saveData: true },
    });
    const spy = vi
      .spyOn(workspaceRouteLoaders, "notes")
      .mockResolvedValue({} as never);
    prefetchWorkspaceRoute("notes");
    expect(spy).not.toHaveBeenCalled();
  });

  it("loads a chunk once and tolerates loader failures", async () => {
    const spy = vi
      .spyOn(workspaceRouteLoaders, "tasks")
      .mockRejectedValue(new Error("offline"));
    prefetchWorkspaceRoute("tasks");
    await Promise.resolve();
    await Promise.resolve();
    // failure releases the slot, so a later hover may retry
    prefetchWorkspaceRoute("tasks");
    expect(spy).toHaveBeenCalledTimes(2);
  });
});
