import { describe, expect, it } from "vitest";
import {
  isDangerousUrl,
  isRemoteUrl,
  sanitizeHtmlMail,
  stripRemoteImages,
} from "./sanitize-html-mail";

function bodyHtml(sanitized: string): string {
  const doc = new DOMParser().parseFromString(sanitized, "text/html");
  return doc.body.innerHTML;
}

describe("isDangerousUrl / isRemoteUrl", () => {
  it("flags javascript and whitespace tricks", () => {
    expect(isDangerousUrl("javascript:alert(1)")).toBe(true);
    expect(isDangerousUrl(" JavaScript:alert(1)")).toBe(true);
    expect(isDangerousUrl("java\nscript:alert(1)")).toBe(true);
    expect(isDangerousUrl("vbscript:msgbox(1)")).toBe(true);
  });

  it("flags HTML data URLs but not image data URLs", () => {
    expect(isDangerousUrl("data:text/html,<script>")).toBe(true);
    expect(isDangerousUrl("data:image/png;base64,abc")).toBe(false);
  });

  it("detects remote and protocol-relative URLs", () => {
    expect(isRemoteUrl("https://evil.test/p.png")).toBe(true);
    expect(isRemoteUrl("http://evil.test/p.png")).toBe(true);
    expect(isRemoteUrl("//evil.test/p.png")).toBe(true);
    expect(isRemoteUrl("cid:part1")).toBe(false);
    expect(isRemoteUrl("data:image/png;base64,aa")).toBe(false);
  });
});

describe("stripRemoteImages", () => {
  it("removes remote http(s) and protocol-relative img tags", () => {
    expect(
      stripRemoteImages('<p><img src="https://t.example/px.gif">ok</p>'),
    ).toBe("<p>ok</p>");
    expect(stripRemoteImages('<img src="//cdn.example/a.png">')).toBe("");
    expect(stripRemoteImages('<img src="http://x/y.jpg">')).toBe("");
  });

  it("keeps cid: and data: images", () => {
    const cid = '<img src="cid:logo@mail">';
    const data = '<img src="data:image/png;base64,abc">';
    expect(stripRemoteImages(cid)).toBe(cid);
    expect(stripRemoteImages(data)).toBe(data);
  });
});

describe("sanitizeHtmlMail", () => {
  it("strips script tags and content", () => {
    const out = sanitizeHtmlMail(
      "<p>hi</p><script>alert(1)</script><p>bye</p>",
    );
    expect(bodyHtml(out)).not.toMatch(/script/i);
    expect(bodyHtml(out)).toContain("hi");
    expect(bodyHtml(out)).toContain("bye");
  });

  it("removes event handler attributes", () => {
    const out = sanitizeHtmlMail(
      '<p onclick="alert(1)" onmouseover="evil()">text</p>',
    );
    const html = bodyHtml(out);
    expect(html).not.toMatch(/onclick/i);
    expect(html).not.toMatch(/onmouseover/i);
    expect(html).toContain("text");
  });

  it("neutralizes javascript: URLs on anchors", () => {
    const out = sanitizeHtmlMail('<a href="javascript:alert(1)">click</a>');
    const doc = new DOMParser().parseFromString(out, "text/html");
    const a = doc.querySelector("a");
    expect(a).not.toBeNull();
    expect(a!.getAttribute("href")).toBeNull();
    expect(a!.getAttribute("rel")).toBe("noopener noreferrer");
    expect(a!.getAttribute("target")).toBe("_blank");
  });

  it("rewrites safe anchors with noopener noreferrer and _blank", () => {
    const out = sanitizeHtmlMail('<a href="https://example.com/path">go</a>');
    const doc = new DOMParser().parseFromString(out, "text/html");
    const a = doc.querySelector("a");
    expect(a!.getAttribute("href")).toBe("https://example.com/path");
    expect(a!.getAttribute("rel")).toBe("noopener noreferrer");
    expect(a!.getAttribute("target")).toBe("_blank");
  });

  it("strips iframe, object, and embed", () => {
    const out = sanitizeHtmlMail(
      '<p>x</p><iframe src="https://evil"></iframe><object data="x"></object><embed src="y">',
    );
    const html = bodyHtml(out);
    expect(html).not.toMatch(/iframe|object|embed/i);
    expect(html).toContain("x");
  });

  it("strips meta refresh", () => {
    const out = sanitizeHtmlMail(
      '<html><head><meta http-equiv="refresh" content="0;url=https://evil"></head><body>ok</body></html>',
    );
    expect(out).not.toMatch(/refresh/i);
    expect(out).toContain("ok");
  });

  it("drops sender data images, unresolved CID and remote images", () => {
    const out = sanitizeHtmlMail(
      [
        '<img src="cid:part1">',
        '<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">',
        '<img src="https://tracker.example/pixel.gif">',
        '<img src="//cdn.example/x.png">',
      ].join(""),
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    const imgs = [...doc.querySelectorAll("img")];
    expect(imgs).toHaveLength(0);
  });

  it("strips noscript and template to prevent mXSS when mounted in live DOM", () => {
    const out = sanitizeHtmlMail(
      '<p>safe</p><noscript><p title="</noscript><img src=x onerror=alert(1)>"></noscript><template><img src=x onerror=alert(2)></template>',
    );
    expect(out.toLowerCase()).not.toContain("<noscript");
    expect(out.toLowerCase()).not.toContain("<template");
    expect(out.toLowerCase()).not.toContain("onerror");
    expect(out).toContain("safe");
  });

  it("removes untrusted stylesheets while preserving message text and controlled base CSS", () => {
    const out = sanitizeHtmlMail(
      '<html><head><style>.x{color:red}</style></head><body><p class="x">hi</p><img src="/api/v1/mailbox/images/proxy?u=a&sig=b" width="800" height="400"></body></html>',
    );
    expect(out).not.toContain(".x{color:red}");
    expect(out).not.toContain("color:red");
    expect(out).toContain('data-urmail-base="1"');
    expect(out).toContain(
      "img{max-width:100%!important;height:auto!important}",
    );
    expect(out).toContain("hi");
  });

  it("does not alter plain-text callers (empty / non-HTML passthrough shape)", () => {
    expect(sanitizeHtmlMail("")).toBe("");
    // Fragment text still wraps in a document; body text preserved.
    const out = sanitizeHtmlMail("Just plain words &amp; symbols");
    expect(bodyHtml(out)).toContain("Just plain words");
  });
});

const PROXY_SRC =
  "/api/v1/mailbox/images/proxy?u=aHR0cHM6Ly9jZG4uZXhhbXBsZQ&sig=YWJj&exp=1234";

describe("same-origin image proxy (server-rewritten src)", () => {
  it("keeps proxied remote images with the signed query verbatim", () => {
    const out = sanitizeHtmlMail(
      `<p>before</p><img src="${PROXY_SRC}" alt="banner"><p>after</p>`,
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    const imgs = [...doc.querySelectorAll("img")];
    expect(imgs).toHaveLength(1);
    // getAttribute returns the unescaped attribute value — the signed
    // query must survive byte-for-byte (& not rewritten, params untouched).
    expect(imgs[0]!.getAttribute("src")).toBe(PROXY_SRC);
  });

  it("keeps proxied images even when remote images are blocked", () => {
    // allowRemoteImages is unrelated: the proxy URL is already same-origin.
    const out = sanitizeHtmlMail(`<img src="${PROXY_SRC}">`, {
      allowRemoteImages: false,
    });
    const doc = new DOMParser().parseFromString(out, "text/html");
    expect(doc.querySelector("img")?.getAttribute("src")).toBe(PROXY_SRC);
  });

  it("still drops non-proxy mailbox URLs and hostile proxy impostors", () => {
    const out = sanitizeHtmlMail(
      [
        '<img src="/api/v1/mailbox/folders/x/messages/1/attachments/2">',
        '<img src="https://evil.example/api/v1/mailbox/images/proxy?u=x&sig=y">',
        '<img src="//evil.example/api/v1/mailbox/images/proxy?u=x&sig=y">',
        '<img src="/api/v1/mailbox/images/proxy-other?u=x">',
      ].join(""),
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    expect([...doc.querySelectorAll("img")]).toHaveLength(0);
  });

  it("treats whitespace-padded proxy URLs as proxies (trimmed match)", () => {
    const out = sanitizeHtmlMail(`<img src="  ${PROXY_SRC}">`);
    expect(out).toContain("images/proxy");
  });
});

describe("CSP injection idempotency (server-injected policy)", () => {
  const SERVER_CSP =
    "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'";

  it("does not inject a second CSP when the server already wrapped the body", () => {
    const serverHtml =
      `<!doctype html><html><head><meta charset="utf-8">` +
      `<meta http-equiv="Content-Security-Policy" content="${SERVER_CSP.replace(/"/g, "&quot;")}">` +
      `</head><body><p>hello</p></body></html>`;
    const out = sanitizeHtmlMail(serverHtml);
    const doc = new DOMParser().parseFromString(out, "text/html");
    const csps = [...doc.querySelectorAll("meta")].filter(
      (m) =>
        m.getAttribute("http-equiv")?.trim().toLowerCase() ===
        "content-security-policy",
    );
    expect(csps).toHaveLength(1);
    expect(csps[0]!.getAttribute("content")).toBe(SERVER_CSP);
  });

  it("detects a case-variant http-equiv as an existing policy", () => {
    const serverHtml =
      `<html><head><meta HTTP-EQUIV="Content-Security-Policy" content="${SERVER_CSP}"></head>` +
      `<body><img src="/api/v1/mailbox/images/proxy?u=x&sig=y"></body></html>`;
    const out = sanitizeHtmlMail(serverHtml);
    const doc = new DOMParser().parseFromString(out, "text/html");
    const csps = [...doc.querySelectorAll("meta")].filter(
      (m) =>
        m.getAttribute("http-equiv")?.trim().toLowerCase() ===
        "content-security-policy",
    );
    expect(csps).toHaveLength(1);
  });

  it("still injects its own policy when no server CSP is present (legacy path)", () => {
    const out = sanitizeHtmlMail("<p>legacy body</p>");
    const doc = new DOMParser().parseFromString(out, "text/html");
    const policy = doc.querySelector(
      'meta[http-equiv="Content-Security-Policy"]',
    );
    expect(policy).toBeTruthy();
    expect(policy?.getAttribute("content")).toContain("default-src 'none'");
    expect(policy?.getAttribute("content")).toContain("img-src 'none'");
  });

  it("grants img-src 'self' when same-origin proxy images are present", () => {
    const out = sanitizeHtmlMail(`<img src="${PROXY_SRC}">`);
    const doc = new DOMParser().parseFromString(out, "text/html");
    const policy = doc.querySelector(
      'meta[http-equiv="Content-Security-Policy"]',
    );
    expect(policy?.getAttribute("content")).toContain("img-src 'self'");
  });

  it("strips root-relative non-proxy and relative img src (only proxy allowed)", () => {
    const out = sanitizeHtmlMail(
      [
        '<img src="/__tracker/img.gif">',
        '<img src="/relative/img.png">',
        '<img src="relative.png">',
        `<img src="${PROXY_SRC}">`,
      ].join(""),
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    const imgs = [...doc.querySelectorAll("img")];
    expect(imgs).toHaveLength(1);
    expect(imgs[0]?.getAttribute("src")).toBe(PROXY_SRC);
  });
});

describe("HTML mail network policy", () => {
  it("places an independent restrictive CSP before attacker styles and policies", () => {
    const out = sanitizeHtmlMail(
      "<head><style>@import url(https://tracker.test/a.css);p{background:url(https://tracker.test/pixel)}</style></head><body><p>readable</p></body>",
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    const policy = doc.head.firstElementChild;
    expect(policy?.getAttribute("http-equiv")).toBe("Content-Security-Policy");
    const csp = policy?.getAttribute("content") ?? "";
    expect(csp).toContain("default-src 'none'");
    // When no proxy/remote/inline images are present, img-src collapses to 'none'.
    expect(csp).toContain("img-src 'none'");
    expect(csp).toContain("style-src 'unsafe-inline'");
    expect(csp).toContain("font-src 'none'");
    expect(csp).toContain("connect-src 'none'");
    expect(doc.body.textContent).toContain("readable");
  });
});

it("renders only verified CID mappings and drops protected URLs without bearer access", () => {
  const html =
    '<img src="cid:logo"><img src="/api/v1/mailbox/folders/x/messages/1/attachments/2"><img src="cid:missing">';
  const result = sanitizeHtmlMail(html, {
    inlineImages: {
      "cid:logo": "data:image/png;base64,aGVsbG8=",
    },
  });
  expect(result).toContain('src="data:image/png;base64,aGVsbG8="');
  expect(result).not.toContain('src="cid:');
  expect(result).not.toContain('src="/api/v1/mailbox/');
  expect(result).toContain("connect-src 'none'");
});

it("keeps paired foreground/background colors so dark-themed mail stays legible", () => {
  // Dark marketing mail: white text over a dark canvas. Stripping
  // background-color collapses it into white-on-white (prod: Infura mail).
  const darkMail =
    '<body style="background-color:#0b0b0f;color:#ffffff"><div style="background-color:#1a1a22;color:#f5f5f5">Weekly stats</div><table><td bgcolor="#101018" style="color:#e5e5e5">Cell copy</td></table></body>';
  const out = sanitizeHtmlMail(darkMail);
  expect(out).toContain("background-color:#0b0b0f");
  expect(out).toMatch(/background-color:\s*#1a1a22/i);
  expect(out).toMatch(/color:\s*#ffffff/i);
  // The HTML bgcolor attribute survives for table-driven layouts.
  expect(out).toContain('bgcolor="#101018"');
});

it("still strips background-color payloads that try to fetch resources", () => {
  const hostile =
    '<div style="background-color: url(https://tracker.test/x.png)">p</div><div style="background-color:expression(alert(1))">q</div>';
  const out = sanitizeHtmlMail(hostile);
  expect(out).not.toContain("tracker.test");
  expect(out).not.toContain("expression");
});

it("recovers the color from a background shorthand with no explicit longhand", () => {
  // Real MJML mail (prod Infura) paints dark canvases with the shorthand
  // `background:#121212` — it enumerates as "background", which the
  // allowlist drops, so the color must be recovered from CSSOM before the
  // shorthand goes or dark mail collapses to white-on-white even with
  // background-color allowlisted.
  const out = sanitizeHtmlMail(
    '<body style="background:#121212;color:#ffffff"><p>Weekly stats</p></body>',
  );
  expect(out).toMatch(/background-color:\s*(#121212|rgb\(18,\s*18,\s*18\))/i);
  expect(out).toMatch(/color:\s*(#ffffff|rgb\(255,\s*255,\s*255\))/i);
});

it("keeps the longhand when a background shorthand sits beside it (MJML pattern)", () => {
  // MJML emits `background:#fff;background-color:#fff` on the same wrapper;
  // the shorthand removal must not take the allowlisted longhand with it.
  const out = sanitizeHtmlMail(
    '<div style="background:#ffffff;background-color:#ffffff;margin:0px auto;max-width:550px"><p>Body</p></div>',
  );
  expect(out).toMatch(
    /background-color:\s*(#ffffff|rgb\(255,\s*255,\s*255\))/i,
  );
  // The shorthand itself is dropped (no raw `background:` stays behind) and
  // a fetch-bearing neighbor is still stripped.
  expect(out).not.toMatch(/background:/i);
  const hostileNeighbor = sanitizeHtmlMail(
    '<div style="background:#fff;background-image:url(https://t.test/x.png)"><p>B</p></div>',
  );
  expect(hostileNeighbor).not.toContain("t.test");
  expect(hostileNeighbor).not.toMatch(/background-image/i);
});

it("leaves MSO conditional comments (and any inline residue) untouched", () => {
  // Real mail fences Outlook-only blocks in conditional comments that may
  // contain <style> markup; dropping comment nodes swallows visible content
  // scoped between the fences (observed with a bgcolor'd table). The
  // sandbox+CSP iframe keeps such residue inert for modern engines.
  const mail =
    '<!--[if mso]><style>p{width:100% !important}</style><![endif]--><table><td bgcolor="#101018">Cell</td></table>';
  const out = sanitizeHtmlMail(mail);
  expect(out).toContain('bgcolor="#101018"');
  expect(out).toContain("Cell");
});
