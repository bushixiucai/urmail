import { useEffect, useState } from "react";
import { request } from "@/lib/api/client";
import { ThemeInjector, type BrandTheme } from "./theme-injector";

export interface PublicBrand {
  slug: string;
  name: string;
  mail_host?: string;
  theme: BrandTheme;
  primary_color?: string | null;
  logo_url?: string | null;
  favicon_url?: string | null;
}

export function safeBrandURL(
  value: string | null | undefined,
): string | undefined {
  if (!value) return undefined;
  try {
    const url = new URL(value, window.location.origin);
    if (
      url.protocol === "https:" ||
      (url.origin === window.location.origin && url.protocol === "http:")
    )
      return url.href;
  } catch {
    /* Invalid operator configuration must not become a navigable URL. */
  }
  return undefined;
}

// Branding is public, tiny and nearly static, but usePublicBrand() is mounted by
// the shell *and* by several pages (home, mail header/workbench, ...), so every
// route change used to re-issue GET /api/v1/branding and flash a brand-less
// first render. Keep a short-lived module cache (stale-while-revalidate) and
// share one in-flight request between concurrent mounts. Disabled under
// vitest so each test controls its own mocked response.
const BRAND_CACHE_TTL_MS = 30_000;
const brandCacheEnabled = import.meta.env.MODE !== "test";
const brandCache = new Map<string, { brand: PublicBrand; at: number }>();
const brandInflight = new Map<string, Promise<PublicBrand>>();

function loadPublicBrand(slug: string | null): Promise<PublicBrand> {
  const key = slug ?? "";
  const pending = brandInflight.get(key);
  if (pending) return pending;
  const p = request<{ brand: PublicBrand }>(
    "/api/v1/branding" + (slug ? `?brand=${encodeURIComponent(slug)}` : ""),
  )
    .then((data) => {
      brandCache.set(key, { brand: data.brand, at: Date.now() });
      return data.brand;
    })
    .finally(() => {
      brandInflight.delete(key);
    });
  brandInflight.set(key, p);
  return p;
}

function currentBrandSlug(): string | null {
  return new URLSearchParams(window.location.search).get("brand");
}

export function usePublicBrand() {
  const [brand, setBrand] = useState<PublicBrand | null>(() =>
    brandCacheEnabled
      ? (brandCache.get(currentBrandSlug() ?? "")?.brand ?? null)
      : null,
  );
  useEffect(() => {
    const slug = currentBrandSlug();
    const cached = brandCacheEnabled ? brandCache.get(slug ?? "") : undefined;
    if (cached && Date.now() - cached.at < BRAND_CACHE_TTL_MS) return;
    let active = true;
    const run = brandCacheEnabled
      ? loadPublicBrand(slug)
      : request<{ brand: PublicBrand }>(
          "/api/v1/branding" +
            (slug ? `?brand=${encodeURIComponent(slug)}` : ""),
        ).then((data) => data.brand);
    run.then((next) => active && setBrand(next)).catch(() => {});
    return () => {
      active = false;
    };
  }, []);
  return brand;
}

export function BrandAppearance({
  brand,
  applyTheme = true,
  applyTitle = true,
}: {
  brand: PublicBrand | null;
  applyTheme?: boolean;
  /** 面板自管标题（如 webmail 未读前缀）时置 false，消除双写竞争。 */
  applyTitle?: boolean;
}) {
  useEffect(() => {
    const previousTitle = applyTitle ? document.title : null;
    const icon = document.createElement("link");
    icon.rel = "icon";
    const favicon = safeBrandURL(brand?.favicon_url);
    if (favicon) {
      icon.href = favicon;
      document.head.appendChild(icon);
    }
    if (applyTitle && brand?.name) document.title = brand.name;
    return () => {
      icon.remove();
      if (applyTitle && previousTitle !== null) {
        document.title = previousTitle;
      }
    };
  }, [brand, applyTitle]);
  return applyTheme ? (
    <ThemeInjector
      theme={
        brand
          ? {
              ...brand.theme,
              ...(brand.primary_color ? { primary: brand.primary_color } : {}),
            }
          : null
      }
    />
  ) : null;
}
