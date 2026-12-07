import { expect, it } from "vitest";
import { sanitizeHtmlMail } from "./sanitize-html-mail";
it("does not grant data image decoding through markup, srcset or CSS", () => {
  const html = sanitizeHtmlMail(
    '<img src="data:image/png;base64,YQ=="><img src="blob:https://mail.test/untrusted"><style>.bomb{background:url(data:image/gif;base64,YQ==)}</style><p style="background-image:url(data:image/png;base64,YQ==)">body</p><img srcset="data:image/png;base64,YQ==">',
  );
  const doc = new DOMParser().parseFromString(html, "text/html");
  expect(doc.querySelectorAll("img[src]")).toHaveLength(0);
  const policy = doc.querySelector("meta")!.content;
  expect(policy).toContain("img-src 'none'");
  expect(policy).not.toMatch(/img-src[^;]*(https?:|data:)/);
});
it("allows only authorized raster objects without enabling sender data URLs", () => {
  const doc = new DOMParser().parseFromString(
    sanitizeHtmlMail(
      '<img src="cid:verified"><img src="data:image/png;base64,YQ==">',
      { inlineImages: { "cid:verified": "data:image/png;base64,YQ==" } },
    ),
    "text/html",
  );
  expect(doc.querySelectorAll("img")).toHaveLength(1);
  expect(doc.querySelector("img")!.src).toBe("data:image/png;base64,YQ==");
  expect(doc.querySelector("meta")!.content).toContain("img-src data:");
  expect(doc.querySelector("style:not([data-urmail-base])")).toBeNull();
});
it("removes CSS and alternate-image decoding paths even with a trusted CID image", () => {
  const doc = new DOMParser().parseFromString(
    sanitizeHtmlMail(
      '<style>.x{background:url(data:image/png;base64,YQ==)}</style><picture><source srcset="data:image/png;base64,YQ=="><img src="cid:verified" srcset="data:image/png;base64,YQ=="></picture><svg><image href="data:image/png;base64,YQ=="/></svg><p style="color:red;font-size:14px;--bomb:url(data:image/png;base64,YQ==);background-image:var(--bomb);filter:url(data:image/svg+xml,x);cursor:url(data:image/png;base64,YQ==),auto" background="data:image/png;base64,YQ==">text</p>',
      { inlineImages: { "cid:verified": "data:image/png;base64,YQ==" } },
    ),
    "text/html",
  );
  expect(
    doc.querySelectorAll(
      "style:not([data-urmail-base]),source,svg,[srcset],[background]",
    ),
  ).toHaveLength(0);
  expect(
    doc.querySelector('style[data-urmail-base="1"]')?.textContent,
  ).not.toContain("url(");
  const paragraph = doc.querySelector("p")!;
  expect(paragraph.style.color).toBe("red");
  expect(paragraph.style.fontSize).toBe("14px");
  expect(paragraph.getAttribute("style")).not.toMatch(
    /url|var|--bomb|background|filter|cursor/,
  );
});
