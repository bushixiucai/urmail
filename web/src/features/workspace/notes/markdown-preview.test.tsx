import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { MarkdownPreview } from "./markdown-preview";

afterEach(() => {
  cleanup();
});

describe("MarkdownPreview", () => {
  it("does not hang or crash on incomplete headings and edge-case markdown", () => {
    const cases = [
      "[ ] sd\n* 1\n\n** 23 **\n## ",
      "# ",
      "### ",
      "#### ",
      "###### ",
      "- ",
      "* ",
      "1. ",
      "> ",
      "---",
      "```\nunclosed code block",
      "#### Heading level 4",
    ];

    for (const content of cases) {
      const { unmount } = render(<MarkdownPreview content={content} />);
      expect(screen.getByTestId("markdown-preview")).toBeTruthy();
      unmount();
    }
  });

  it("renders headings, lists, blockquotes, code, links, images, bold, and italic", () => {
    const md = [
      "# Title",
      "## Subtitle",
      "### Section",
      "",
      "A paragraph with **bold**, *italic*, `code`, and [link](https://example.com).",
      "",
      "> Quoted text",
      "",
      "- Item A",
      "* Item B",
      "",
      "1. First",
      "2. Second",
      "",
      "---",
      "",
      "```ts",
      "const x = 1;",
      "```",
    ].join("\n");

    render(<MarkdownPreview content={md} />);
    const preview = screen.getByTestId("markdown-preview");
    expect(preview.querySelector("h1")?.textContent).toBe("Title");
    expect(preview.querySelector("h2")?.textContent).toBe("Subtitle");
    expect(preview.querySelector("h3")?.textContent).toBe("Section");
    expect(preview.querySelector("strong")?.textContent).toBe("bold");
    expect(preview.querySelector("em")?.textContent).toBe("italic");
    expect(preview.querySelector("code")?.textContent).toBe("code");
    expect(preview.querySelector("a")?.getAttribute("href")).toBe(
      "https://example.com",
    );
    expect(preview.querySelector("blockquote")?.textContent).toBe(
      "Quoted text",
    );
    expect(preview.querySelectorAll("ul li")).toHaveLength(2);
    expect(preview.querySelectorAll("ol li")).toHaveLength(2);
    expect(preview.querySelector("hr")).toBeTruthy();
    expect(preview.querySelector("pre")?.textContent).toContain("const x = 1;");
  });

  it("renders pipe tables with a header row and body rows", () => {
    const md = ["| Name | Qty |", "| --- | ---: |", "| Ink | **2** |"].join(
      "\n",
    );
    render(<MarkdownPreview content={md} />);
    const table = screen.getByTestId("markdown-preview").querySelector("table");
    expect(table).toBeTruthy();
    expect(table?.querySelectorAll("th")).toHaveLength(2);
    expect(table?.querySelector("tbody td strong")?.textContent).toBe("2");
  });
});
