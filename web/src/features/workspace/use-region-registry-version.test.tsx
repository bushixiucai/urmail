import { describe, it, expect, afterEach } from "vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import { defaultRegionRegistry } from "@urmail/sdk";
import { useRegionItemCount } from "./use-region-registry-version";

let renders = 0;

function Probe({ region }: { region: string }) {
  renders += 1;
  const count = useRegionItemCount(region);
  return <span data-testid="count">{count}</span>;
}

afterEach(() => {
  cleanup();
  defaultRegionRegistry.removeItemsByNamespace("plugin:count-test");
  renders = 0;
});

describe("useRegionItemCount", () => {
  it("follows items registered and removed for the region", () => {
    render(<Probe region="test.count.region" />);
    expect(screen.getByTestId("count").textContent).toBe("0");

    let unregister = () => {};
    act(() => {
      unregister = defaultRegionRegistry.registerRegionItem(
        "test.count.region",
        {
          id: "item",
          namespace: "plugin:count-test",
          render: () => null,
        },
      );
    });
    expect(screen.getByTestId("count").textContent).toBe("1");

    act(() => unregister());
    expect(screen.getByTestId("count").textContent).toBe("0");
  });

  it("does not re-render for registry changes in other regions", () => {
    render(<Probe region="test.count.region" />);
    const before = renders;

    act(() => {
      defaultRegionRegistry.registerRegionItem("test.other.region", {
        id: "other",
        namespace: "plugin:count-test",
        render: () => null,
      });
    });

    expect(renders).toBe(before);
  });
});
