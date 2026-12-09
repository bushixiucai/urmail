import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";

export interface CapabilityCallOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  provider?: string;
  query?: Record<string, string | number | boolean | undefined>;
  body?: unknown;
  signal?: AbortSignal;
}

export function buildCapabilityUrl(
  capability: string,
  path: string,
  opts?: Pick<CapabilityCallOptions, "provider" | "query">,
): string {
  const cleanPath = path.replace(/^\/+/, "");
  const base = cleanPath
    ? `/api/v1/mailbox/capabilities/${encodeURIComponent(capability)}/${cleanPath}`
    : `/api/v1/mailbox/capabilities/${encodeURIComponent(capability)}`;
  const qs = new URLSearchParams();
  if (opts?.provider) {
    qs.set("provider", opts.provider);
  }
  if (opts?.query) {
    for (const [k, v] of Object.entries(opts.query)) {
      if (v !== undefined && v !== "") {
        qs.set(k, String(v));
      }
    }
  }
  const encoded = qs.toString();
  return encoded ? `${base}?${encoded}` : base;
}

export async function callCapability<T = unknown>(
  capability: string,
  path: string,
  opts: CapabilityCallOptions = {},
): Promise<T> {
  const url = buildCapabilityUrl(capability, path, opts);
  return mailboxRequest<T>(url, {
    method: opts.method ?? "GET",
    body: opts.body,
    signal: opts.signal,
  });
}

export function getCapabilityProviders(
  capabilities: Record<string, string[]> | undefined,
  capability: string,
): string[] {
  const list = capabilities?.[capability];
  return Array.isArray(list)
    ? list.filter((id) => typeof id === "string" && id.length > 0)
    : [];
}

export function tryExtractCapabilityConsent(
  err: unknown,
  pluginId: string,
  pluginName?: string,
): PluginConsentRequest | null {
  return extractPluginConsentRequired(err, {
    pluginId,
    pluginName: pluginName ?? pluginId,
  });
}
