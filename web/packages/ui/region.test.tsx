import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { HookRegistry, HookRegistryProvider } from "@urmail/hooks";
import { RegionRegistry, type RegionItem } from "@urmail/sdk";
import { ExtensionErrorBoundary, Region } from "./index";

describe("@urmail/ui ExtensionErrorBoundary & Region", () => {
  it("isolates throwing extension components in ExtensionErrorBoundary", () => {
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    const Boom = () => {
      throw new Error("render boom");
    };

    render(
      <div>
        <ExtensionErrorBoundary
          namespace="plugin:broken"
          fallback={<span>Safe Fallback</span>}
        >
          <Boom />
        </ExtensionErrorBoundary>
        <span>Healthy Sibling</span>
      </div>,
    );

    expect(screen.getByText("Safe Fallback")).toBeTruthy();
    expect(screen.getByText("Healthy Sibling")).toBeTruthy();
    expect(warnSpy).toHaveBeenCalledTimes(1);
    expect(String(warnSpy.mock.calls[0]?.[0])).toContain("plugin:broken");
    warnSpy.mockRestore();
  });

  it("renders Region items sorted by priority and isolates per-item render errors", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    regions.registerRegionItem("mail.toolbar", {
      id: "second",
      namespace: "plugin:b",
      priority: 20,
      render: () => <span>Second</span>,
    });
    regions.registerRegionItem("mail.toolbar", {
      id: "broken",
      namespace: "plugin:bad",
      priority: 15,
      render: () => {
        throw new Error("item crash");
      },
    });
    regions.registerRegionItem("mail.toolbar", {
      id: "first",
      namespace: "plugin:a",
      priority: 10,
      render: () => <span>First</span>,
    });

    const { container } = render(
      <HookRegistryProvider registry={hooks}>
        <Region
          name="mail.toolbar"
          layout="horizontal"
          regionRegistry={regions}
        />
      </HookRegistryProvider>,
    );

    const regionEl = container.querySelector('[data-region="mail.toolbar"]');
    expect(regionEl?.className).toContain("flex-row");
    expect(regionEl?.textContent).toBe("FirstSecond");
    expect(warnSpy).toHaveBeenCalled();
    warnSpy.mockRestore();
  });

  it("supports region.items:<name> and region.wrap:<name> filters", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();

    regions.registerRegionItem("sidebar", {
      id: "a",
      namespace: "plugin:a",
      render: () => <span>Item A</span>,
    });
    regions.registerRegionItem("sidebar", {
      id: "b",
      namespace: "plugin:b",
      render: () => <span>Item B</span>,
    });

    hooks.addFilter(
      "region.items:sidebar",
      "theme:filter",
      (items: RegionItem[]) => items.filter((i) => i.id !== "a"),
    );

    hooks.addFilter<ReactNode>("region.wrap:sidebar", "theme:wrap", (node) => (
      <section data-testid="wrapped-sidebar">{node}</section>
    ));

    render(
      <HookRegistryProvider registry={hooks}>
        <Region name="sidebar" regionRegistry={regions} />
      </HookRegistryProvider>,
    );

    expect(screen.getByTestId("wrapped-sidebar")).toBeTruthy();
    expect(screen.queryByText("Item A")).toBeNull();
    expect(screen.getByText("Item B")).toBeTruthy();
  });

  it("supports region.override:<name> filter wrapped in ExtensionErrorBoundary", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();

    regions.registerRegionItem("header", {
      id: "default-item",
      namespace: "plugin:a",
      render: () => <span>Original</span>,
    });

    hooks.addFilter("region.override:header", "theme:override", () => (
      <div>Custom Header Override</div>
    ));

    render(
      <HookRegistryProvider registry={hooks}>
        <Region name="header" regionRegistry={regions} allowOverride />
      </HookRegistryProvider>,
    );

    expect(screen.getByText("Custom Header Override")).toBeTruthy();
    expect(screen.queryByText("Original")).toBeNull();
  });

  it("renders fallback when no items are registered", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();

    render(
      <HookRegistryProvider registry={hooks}>
        <Region
          name="empty.region"
          regionRegistry={regions}
          fallback={<span>Nothing here</span>}
        />
      </HookRegistryProvider>,
    );

    expect(screen.getByText("Nothing here")).toBeTruthy();
  });
});
