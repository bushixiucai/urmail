import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createCaddySite,
  deployCaddySiteZip,
  previewCaddySite,
  type CaddySiteInput,
} from "./caddy-acme-api";

const sampleInput: CaddySiteInput = {
  site_key: "home_urmail_cn",
  domain: "example.com",
  aliases: ["www.example.com"],
  redirect_aliases: true,
  enabled: true,
  mode: "static",
  static_spa_fallback: true,
  static_browse: false,
  upstream_url: "",
  preserve_host: true,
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
  routes: [],
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("caddy-acme-api serialization", () => {
  it("sends single-encoded JSON objects for previewCaddySite and createCaddySite", async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(
          JSON.stringify({ valid: true, rendered: "", site: { id: 1 } }),
          {
            status: 200,
            headers: { "Content-Type": "application/json" },
          },
        ),
    );
    vi.stubGlobal("fetch", fetchMock);

    await previewCaddySite(sampleInput);
    await createCaddySite(sampleInput);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const call of fetchMock.mock.calls) {
      const init = (call as unknown[])[1] as RequestInit;
      expect(typeof init.body).toBe("string");
      const parsed = JSON.parse(init.body as string) as CaddySiteInput;
      expect(parsed.domain).toBe("example.com");
      expect(parsed.site_key).toBe("home_urmail_cn");
    }
  });

  it("sends multipart FormData without Content-Type application/json for deployCaddySiteZip", async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(JSON.stringify({ deployed: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const file = new File(["zip-bytes"], "site.zip", {
      type: "application/zip",
    });
    await deployCaddySiteZip(42, file);

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const init = (fetchMock.mock.calls[0] as unknown[])[1] as RequestInit;
    expect(init.body).toBeInstanceOf(FormData);
    const headers = init.headers as Record<string, string>;
    expect(headers["Content-Type"]).toBeUndefined();
  });
});
