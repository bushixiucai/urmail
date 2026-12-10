import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { HookRegistry, HookRegistryProvider } from "@urmail/hooks";
import { RegionRegistry } from "@urmail/sdk";
import { ExtensionErrorBoundary, ExtensionNodeList, Region } from "./index";

function Boom(): never {
  throw new Error("node crash");
}

describe("ExtensionNodeList", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("isolates a throwing node and keeps the siblings rendered", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.spyOn(console, "warn").mockImplementation(() => {});
    render(
      <div>
        <ExtensionNodeList
          namespace="filter:test"
          nodes={[<span key="a">first</span>, <Boom key="b" />, "third"]}
        />
      </div>,
    );
    expect(screen.getByText("first")).toBeTruthy();
    expect(screen.getByText("third")).toBeTruthy();
  });

  it("ignores values that are not arrays", () => {
    const { container } = render(
      <ExtensionNodeList namespace="filter:test" nodes={"oops" as unknown} />,
    );
    expect(container.textContent).toBe("");
  });

  it("retries a failed node when resetKey changes", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.spyOn(console, "warn").mockImplementation(() => {});
    let shouldThrow = true;
    function Flaky() {
      if (shouldThrow) throw new Error("flaky");
      return <span>recovered</span>;
    }
    function Harness() {
      const [key, setKey] = useState(1);
      return (
        <>
          <button onClick={() => setKey((k) => k + 1)}>next</button>
          <ExtensionNodeList
            namespace="filter:test"
            resetKey={key}
            nodes={[<Flaky key="f" />]}
          />
        </>
      );
    }
    render(<Harness />);
    expect(screen.queryByText("recovered")).toBeNull();
    shouldThrow = false;
    fireEvent.click(screen.getByText("next"));
    expect(screen.getByText("recovered")).toBeTruthy();
  });
});

describe("ExtensionErrorBoundary", () => {
  it("renders a hidden marker instead of a visible fallback by default", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const { container } = render(
      <ExtensionErrorBoundary namespace="plugin:x">
        <Boom />
      </ExtensionErrorBoundary>,
    );
    const marker = container.querySelector("[data-um-extension-error]");
    expect(marker?.getAttribute("data-um-extension-error")).toBe("plugin:x");
    expect(container.textContent).toBe("");
  });
});

describe("Region override default", () => {
  it("ignores region.override filters unless allowOverride is set", () => {
    const hooks = new HookRegistry();
    const regions = new RegionRegistry();
    regions.registerRegionItem("hdr", {
      id: "i",
      namespace: "plugin:a",
      render: () => <span>Original</span>,
    });
    hooks.addFilter("region.override:hdr", "plugin:evil", () => (
      <div>Hijacked</div>
    ));
    render(
      <HookRegistryProvider registry={hooks}>
        <Region name="hdr" regionRegistry={regions} />
      </HookRegistryProvider>,
    );
    expect(screen.getByText("Original")).toBeTruthy();
    expect(screen.queryByText("Hijacked")).toBeNull();
  });
});
