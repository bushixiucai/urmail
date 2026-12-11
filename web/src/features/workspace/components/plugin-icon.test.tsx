import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { isSafePluginIconUrl, PluginIcon } from "./plugin-icon";

describe("isSafePluginIconUrl", () => {
  it("accepts same-origin /_ext/plugins/ asset paths", () => {
    expect(
      isSafePluginIconUrl(
        "/_ext/plugins/sample-app/1.0.0/0123456789abcdef/assets/icon.svg",
      ),
    ).toBe(true);
  });

  it("rejects external, traversal, or malformed URLs", () => {
    expect(isSafePluginIconUrl("https://evil.example/icon.svg")).toBe(false);
    expect(isSafePluginIconUrl("//evil.example/icon.svg")).toBe(false);
    expect(isSafePluginIconUrl("javascript:alert(1)")).toBe(false);
    expect(
      isSafePluginIconUrl(
        "/_ext/plugins/sample-app/1.0.0/0123456789abcdef/../secret.svg",
      ),
    ).toBe(false);
    expect(
      isSafePluginIconUrl(
        "/_ext/plugins/sample-app/1.0.0/0123456789abcdef/assets\\icon.svg",
      ),
    ).toBe(false);
    expect(isSafePluginIconUrl("")).toBe(false);
    expect(isSafePluginIconUrl(null)).toBe(false);
  });
});

describe("PluginIcon", () => {
  it("renders an <img> when iconUrl is a safe /_ext/plugins/ path", () => {
    const url =
      "/_ext/plugins/sample-app/1.0.0/0123456789abcdef/assets/icon.svg";
    const { container } = render(
      <PluginIcon name="sparkles" iconUrl={url} className="h-5 w-5" />,
    );
    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    expect(img?.getAttribute("src")).toBe(url);
    expect(img?.getAttribute("alt")).toBe("");
    expect(img?.getAttribute("aria-hidden")).toBe("true");
    expect(img?.className).toContain("object-contain");
    expect(img?.className).toContain("h-5 w-5");
  });

  it("falls back to the Lucide icon on image load error and resets when iconUrl changes", () => {
    const url1 =
      "/_ext/plugins/sample-app/1.0.0/0123456789abcdef/assets/broken.svg";
    const url2 =
      "/_ext/plugins/sample-app/1.0.1/fedcba9876543210/assets/fixed.png";

    const { container, rerender } = render(
      <PluginIcon name="sparkles" iconUrl={url1} />,
    );
    const img1 = container.querySelector("img");
    expect(img1).not.toBeNull();

    fireEvent.error(img1!);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();

    rerender(<PluginIcon name="sparkles" iconUrl={url2} />);
    const img2 = container.querySelector("img");
    expect(img2).not.toBeNull();
    expect(img2?.getAttribute("src")).toBe(url2);
  });

  it("ignores unsafe iconUrl and falls back to Lucide icon", () => {
    const { container } = render(
      <PluginIcon name="mail" iconUrl="https://evil.example/icon.svg" />,
    );
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });
});
