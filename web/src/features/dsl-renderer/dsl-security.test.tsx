import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { dealsSource, docWith, makeHost, renderDsl } from "./test-helpers";

const i18n = vi.hoisted(() => {
  const t = (key: string) => key;
  const value = { t, i18n: { language: "en", resolvedLanguage: "en" } };
  return { useTranslation: () => value };
});
vi.mock("react-i18next", () => i18n);

const expr = (e: string) => ({ $expr: e });
const REPO = path.resolve(__dirname, "../../../..");
const FIXTURES = path.join(REPO, "sdk/dsl/fixtures/documents");

afterEach(cleanup);

function fixture(name: string): unknown {
  return JSON.parse(readFileSync(path.join(FIXTURES, name), "utf8")).doc;
}

describe("conformance fixtures", () => {
  const files = readdirSync(FIXTURES).filter((f) => /^valid-.*\.json$/.test(f));

  it("finds the shared fixtures", () => {
    expect(files.length).toBeGreaterThanOrEqual(30);
  });

  it.each(files)(
    "smoke-renders %s without throwing or injecting HTML",
    async (file) => {
      const errors = vi.spyOn(console, "error").mockImplementation(() => {});
      const { container, host } = renderDsl(fixture(file));
      // Let sources settle and run a few effects.
      await waitFor(() =>
        expect(
          container.querySelector("[data-dsl]") ??
            container.querySelector("[data-testid]"),
        ).toBeTruthy(),
      );
      await new Promise((r) => setTimeout(r, 20));
      expect(host).toBeTruthy();
      expect(
        container.querySelector("script, iframe, object, embed, style"),
      ).toBeNull();
      for (const el of Array.from(container.querySelectorAll("*"))) {
        for (const attr of Array.from(el.attributes)) {
          expect(attr.name.startsWith("on")).toBe(false);
          if (attr.name === "href" || attr.name === "src") {
            expect(attr.value.toLowerCase()).not.toMatch(
              /^\s*(javascript|data):/,
            );
          }
        }
      }
      // No remote resource is ever requested by the markup itself.
      expect(container.querySelector('img[src^="http"]')).toBeNull();
      // React reports render errors through console.error.
      const reactErrors = errors.mock.calls.filter((c) =>
        String(c[0]).includes("The above error occurred"),
      );
      expect(reactErrors).toEqual([]);
      errors.mockRestore();
    },
  );
});

describe("adversarial content", () => {
  it("renders hostile text as text", () => {
    const payload = '<img src=x onerror="alert(1)"><script>alert(2)</script>';
    const { container } = renderDsl(docWith({ type: "text", value: payload }));
    expect(container.querySelector("img, script")).toBeNull();
    expect(container.textContent).toContain(payload);
  });

  it("neutralises markdown HTML, javascript: links and remote images", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const md = [
      "<script>alert(1)</script>",
      "<img src=x onerror=alert(2)>",
      "[evil](javascript:alert(3))",
      "[data](data:text/html,<script>alert(4)</script>)",
      "[proto](//evil.example/path)",
      "![pixel](https://evil.example/pixel.png)",
      '[inject](https://ok.example/" onclick="alert(5))',
      "[good](https://example.com/a)",
    ].join("\n\n");
    const { container, host } = renderDsl(
      docWith({ type: "markdown", sanitized: true, value: md }),
    );
    expect(container.querySelector("script, img, iframe")).toBeNull();
    for (const a of Array.from(container.querySelectorAll("a"))) {
      expect(a.getAttribute("href") ?? "").not.toMatch(
        /javascript|data:|^\/\//i,
      );
    }
    expect(container.querySelector("[onclick], [onerror]")).toBeNull();
    // A markdown link never navigates on its own: external ones ask first.
    const good = screen.getByText("good");
    fireEvent.click(good);
    expect(open).not.toHaveBeenCalled();
    expect(await screen.findByTestId("dsl-external-url")).toBeTruthy();
    expect(host.navigate).not.toHaveBeenCalled();
    open.mockRestore();
  });

  it("keeps a javascript: link from data inert", async () => {
    const host = makeHost({
      rows: [{ id: "1", url: "javascript:alert(1)", label: "click me" }],
    });
    const { container } = renderDsl(
      docWith(
        {
          type: "list",
          source: "deals",
          item: { title: expr("row.label") },
        },
        { data: dealsSource },
      ),
      host,
    );
    await screen.findByText("click me");
    expect(container.querySelector("a, [href]")).toBeNull();
  });

  it("keeps a state-driven javascript: / data: link inert even when declared external", () => {
    for (const bad of [
      "javascript:alert(1)",
      "data:text/html,<script>alert(1)</script>",
      "//evil.example/x",
      "https://exa mple.com",
      " https://example.com",
    ]) {
      const { container, unmount } = renderDsl(
        docWith(
          {
            type: "link",
            label: "dyn",
            url: expr("state.u"),
            external: true,
          },
          { state: { u: bad } },
        ),
      );
      expect(
        container.querySelector('[role="link"], a, [href]'),
        bad,
      ).toBeNull();
      expect(screen.getByText("dyn").getAttribute("data-inert")).toBe("true");
      unmount();
    }
  });

  it("refuses link nodes whose expression yields javascript:", () => {
    // Expression-built URLs must declare `external: true`; the document is
    // rejected before it renders, so nothing clickable exists.
    const { container } = renderDsl(
      docWith({
        type: "link",
        label: "x",
        url: expr("concat('java', 'script:alert(1)')"),
      }),
    );
    expect(container.querySelector('[role="link"], a')).toBeNull();
  });

  it("never renders an image from a URL", () => {
    const { container } = renderDsl(
      docWith({
        type: "image",
        alt: "pixel",
        src: { kind: "url", url: "https://evil.example/pixel.png" },
      }),
    );
    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByTestId("dsl-invalid")).toBeTruthy();
  });

  it("ignores a non-blob URL returned by the host for an image", async () => {
    const host = makeHost({
      resolveImage: vi.fn(async () => "https://evil.example/pixel.png"),
    });
    const { container } = renderDsl(
      docWith({
        type: "image",
        alt: "pic",
        src: { kind: "resource", id: "icons.crm" },
      }),
      host,
    );
    await waitFor(() => expect(host.resolveImage).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 10));
    expect(container.querySelector("img")).toBeNull();
  });

  it("does not let attribute-breaking values escape into the DOM", async () => {
    const hostile = "\"><img src=x onerror=alert(1)> ' onmouseover='x";
    const host = makeHost({
      rows: [{ id: "1", title: hostile, stage: hostile }],
    });
    const { container } = renderDsl(
      docWith(
        {
          type: "stack",
          children: [
            {
              type: "list",
              source: "deals",
              item: {
                title: expr("row.title"),
                badge: { text: expr("row.stage") },
              },
            },
            { type: "badge", text: hostile },
            { type: "alert", title: hostile, text: hostile },
            {
              type: "card",
              title: hostile,
              children: [{ type: "text", value: hostile }],
            },
          ],
        },
        { data: dealsSource },
      ),
      host,
    );
    await waitFor(() =>
      expect(
        container.querySelectorAll(
          '[data-dsl="list"] li, [data-dsl="list"] [role]',
        ).length,
      ).toBeGreaterThan(0),
    );
    expect(container.querySelector("img, script")).toBeNull();
    for (const el of Array.from(container.querySelectorAll("*"))) {
      for (const attr of Array.from(el.attributes)) {
        expect(attr.name.startsWith("on")).toBe(false);
      }
    }
  });

  it("keeps hostile form labels and select options as text", () => {
    const hostile = "<img src=x onerror=alert(1)>";
    const { container } = renderDsl(
      docWith({
        type: "form",
        id: "f",
        fields: [
          {
            name: "stage",
            type: "select",
            label: hostile,
            options: [{ value: "a", label: hostile }],
          },
        ],
        on_submit: [{ type: "notify", message: "x" }],
      }),
    );
    expect(container.querySelector("img")).toBeNull();
    expect(container.textContent).toContain(hostile);
  });

  it("does not use dangerouslySetInnerHTML, eval or Function in the renderer sources", () => {
    const roots = [
      path.join(REPO, "web/src/features/dsl-renderer"),
      path.join(REPO, "web/src/features/declarative-apps"),
    ];
    const files: string[] = [];
    const walk = (dir: string) => {
      for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) walk(full);
        else if (/\.(ts|tsx)$/.test(entry.name) && !/\.test\./.test(entry.name))
          files.push(full);
      }
    };
    roots.forEach(walk);
    expect(files.length).toBeGreaterThan(10);
    for (const file of files) {
      const src = readFileSync(file, "utf8");
      expect(src, file).not.toMatch(/dangerouslySetInnerHTML/);
      expect(src, file).not.toMatch(/\beval\s*\(/);
      expect(src, file).not.toMatch(/new\s+Function\s*\(/);
      expect(src, file).not.toMatch(/\.innerHTML\s*=/);
    }
  });
});

describe("degradation and robustness", () => {
  it("degrades an unknown node into a card and keeps its siblings", () => {
    renderDsl(fixture("invalid-unknown-node.json"));
    expect(screen.getByText("a")).toBeTruthy();
    expect(screen.getByTestId("dsl-degraded")).toBeTruthy();
    expect(screen.getByText("dsl.unsupported.title")).toBeTruthy();
  });

  it("shows the unsupported-version card for a future DSL version", () => {
    renderDsl(fixture("invalid-dsl-future.json"));
    expect(screen.getByTestId("dsl-degraded")).toBeTruthy();
  });

  it("refuses to render a structurally invalid document", () => {
    renderDsl(fixture("invalid-bad-enum.json"), makeHost(), {
      showIssues: true,
    });
    expect(screen.getByTestId("dsl-invalid")).toBeTruthy();
    expect(screen.queryByTestId("dsl-degraded")).toBeNull();
  });

  it("does not crash when an expression fails at run time", async () => {
    const onExprError = vi.fn();
    const { container } = renderDsl(
      docWith(
        {
          type: "stack",
          children: [
            { type: "text", value: expr("div(1, state.zero)") },
            { type: "text", value: "still here" },
          ],
        },
        { state: { zero: 0 } },
      ),
      makeHost({ onExprError }),
    );
    expect(screen.getByText("still here")).toBeTruthy();
    expect(onExprError).toHaveBeenCalledWith(
      "EXPR_DIV_ZERO",
      "div(1, state.zero)",
    );
    expect(
      container.querySelector('[data-testid="dsl-node-error"]'),
    ).toBeNull();
  });
});
