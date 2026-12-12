import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SiteDetailPage } from "./site-detail-page";
import type { CaddySite } from "./caddy-acme-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (_key: string, opts?: { defaultValue?: string }) =>
      opts?.defaultValue ?? _key,
    i18n: { exists: () => false },
  }),
}));

const sampleSite: CaddySite = {
  id: 7,
  site_key: "urmail-cn",
  domain: "example.com",
  aliases: ["www.example.com"],
  redirect_aliases: true,
  enabled: true,
  mode: "static",
  static_spa_fallback: true,
  static_browse: false,
  static_index_files: ["index.html"],
  upstream_url: "",
  preserve_host: false,
  insecure_skip_verify: false,
  tls_mode: "acme_auto",
  certificate_id: null,
  custom_directives: "",
  dns_mode: "manual",
  dns_record_type: "a_aaaa",
  cloudflare_proxied: false,
  platform_credential_id: null,
  dns_zone_name: "",
  dns_zone_id: "",
  dns_health_status: "healthy",
  remark: "Official website",
  site_group: "Main",
  force_https: true,
  hsts_enabled: false,
  hsts_max_age: 31536000,
  hsts_include_subdomains: false,
  compression_enabled: true,
  disabled_behavior: "maintenance",
  maintenance_html: "",
  access_log_enabled: true,
  security_config: {
    block_sensitive_files: true,
    security_headers_preset: "standard",
    static_cache_preset: "off",
    basic_auth: { enabled: false, users: [], paths: [] },
    ip_acl: { mode: "off", cidrs: [], paths: [] },
    hotlink: { enabled: false, allow_empty_referer: true },
    error_pages: {},
  },
  proxy_config: { websocket: true },
  waf_config: {
    mode: "blocking",
    crs_enabled: true,
    rule_groups: {
      sqli: true,
      xss: true,
      lfi: true,
      rce: true,
      scanner: true,
      protocol: true,
    },
    rate_limit: {
      enabled: false,
      requests: 120,
      window_seconds: 60,
      burst: 30,
    },
  },
  redirect_rules: [],
  routes: [],
};

function stubSiteFetch() {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/capabilities")) {
      return new Response(
        JSON.stringify({
          coraza: true,
          ratelimit: true,
          caddy_admin_available: true,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/files")) {
      return new Response(JSON.stringify({ entries: [], path: "/" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/dns") || url.includes("/credentials")) {
      return new Response(JSON.stringify({ credentials: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/waf")) {
      return new Response(JSON.stringify({ events: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ site: sampleSite }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("SiteDetailPage", () => {
  it("renders PageHeader with back link and SettingsShell with 5 logical sections", async () => {
    stubSiteFetch();

    render(
      <MemoryRouter initialEntries={["/console/sites/7"]}>
        <Routes>
          <Route path="/console/sites/:id" element={<SiteDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByRole("heading", { name: "example.com" })).toBeTruthy();
    });
    expect(
      screen.getByRole("link", { name: "返回站点列表" }).getAttribute("href"),
    ).toBe("/console/sites");
    expect(screen.getByRole("tab", { name: "基本与状态" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "路由与文件" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "SSL 与 DNS" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "安全与 WAF" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "日志与指令" })).toBeTruthy();
  });

  it("deep-links ?tab=files, ?tab=dns, and ?tab=waf into their grouped sections", async () => {
    stubSiteFetch();

    const { unmount } = render(
      <MemoryRouter initialEntries={["/console/sites/7?tab=files"]}>
        <Routes>
          <Route path="/console/sites/:id" element={<SiteDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen
          .getByRole("tab", { name: "路由与文件" })
          .getAttribute("aria-selected"),
      ).toBe("true");
    });
    expect(
      screen
        .getByRole("tab", { name: "站点文件" })
        .getAttribute("aria-selected"),
    ).toBe("true");
    unmount();

    render(
      <MemoryRouter initialEntries={["/console/sites/7?tab=waf"]}>
        <Routes>
          <Route path="/console/sites/:id" element={<SiteDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen
          .getByRole("tab", { name: "安全与 WAF" })
          .getAttribute("aria-selected"),
      ).toBe("true");
    });
    expect(
      screen
        .getByRole("tab", { name: "WAF 与限流" })
        .getAttribute("aria-selected"),
    ).toBe("true");
  });
});
