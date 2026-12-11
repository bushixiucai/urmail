import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Copy,
  ExternalLink,
  Link2,
  Plug,
  RefreshCw,
  ShieldCheck,
  Unlink,
} from "lucide-react";
import { ApiRequestError, getCSRFToken, request } from "@/lib/api/client";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { getMailboxToken, hasMailboxSession } from "./mailbox-api";

export interface ConnectedAppLink {
  id: number | string;
  plugin_id: string;
  plugin_name?: string;
  mailbox_id?: number;
  external_subject: string;
  delegated_scopes?: string[];
  content_policy?: string;
  is_active_selection?: boolean;
  status?: string;
  created_at?: string;
  revoked_at?: string | null;
}

export interface ConnectedAppPlugin {
  id?: string;
  plugin_id?: string;
  name?: string;
  description?: string;
  version?: string;
  enabled?: boolean;
  status?: string;
  content_policy?: string;
  delegated_scopes?: string[];
  links?: ConnectedAppLink[];
}

export interface ConnectedAppsResponse {
  apps?: ConnectedAppPlugin[];
  plugins?: ConnectedAppPlugin[];
  items?: ConnectedAppPlugin[];
  links?: ConnectedAppLink[];
}

export interface ConnectedAppBindTokenResponse {
  token: string;
  deep_link?: string;
  instructions?: string;
  command?: string;
  delegated_scopes?: string[];
  expires_at?: string;
}

async function mailboxConnectedAppsRequest<T>(
  path: string,
  options: {
    method?: "GET" | "POST" | "PATCH" | "DELETE";
    body?: unknown;
  } = {},
): Promise<T> {
  const token = getMailboxToken();
  if (!token) {
    return request<T>(path, {
      method: options.method ?? "GET",
      body: options.body,
      cache: "no-store",
    });
  }
  const method = options.method ?? "GET";
  const csrf = getCSRFToken();
  const res = await fetch(path, {
    method,
    credentials: "include",
    headers: {
      Authorization: `Bearer ${token}`,
      ...(csrf && method !== "GET" ? { "X-CSRF-Token": csrf } : {}),
      ...(options.body !== undefined
        ? { "Content-Type": "application/json" }
        : {}),
    },
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    cache: "no-store",
  });
  if (!res.ok) {
    let code = "";
    let message = `HTTP ${res.status}`;
    try {
      const payload = (await res.json()) as {
        error?: { code?: string; message?: string };
      };
      if (payload?.error?.code) code = payload.error.code;
      if (payload?.error?.message) message = payload.error.message;
    } catch {
      // ignore json parse failure
    }
    throw new ApiRequestError(res.status, {
      error: {
        code: code || `HTTP_${res.status}`,
        message,
      },
    });
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

function normalizeConnectedApps(
  payload: ConnectedAppsResponse | ConnectedAppPlugin[],
): {
  plugins: ConnectedAppPlugin[];
  links: ConnectedAppLink[];
} {
  const rawPlugins = Array.isArray(payload)
    ? payload
    : (payload.apps ?? payload.plugins ?? payload.items ?? []);
  const topLinks = Array.isArray(payload) ? [] : (payload.links ?? []);

  const seenLinkIds = new Set<string>();
  const links: ConnectedAppLink[] = [];

  for (const link of topLinks) {
    const key = String(link.id);
    if (!seenLinkIds.has(key)) {
      seenLinkIds.add(key);
      links.push(link);
    }
  }

  for (const plugin of rawPlugins) {
    const pluginId = plugin.plugin_id ?? plugin.id ?? "";
    for (const link of plugin.links ?? []) {
      const key = String(link.id);
      if (!seenLinkIds.has(key)) {
        seenLinkIds.add(key);
        links.push({
          ...link,
          plugin_id: link.plugin_id || pluginId,
          plugin_name: link.plugin_name || plugin.name,
          content_policy: link.content_policy || plugin.content_policy,
        });
      }
    }
  }

  return { plugins: rawPlugins, links };
}

export interface MailboxConnectedAppsSectionProps {
  hideHeader?: boolean;
}

export function MailboxConnectedAppsSection({
  hideHeader = false,
}: MailboxConnectedAppsSectionProps = {}) {
  const { t } = useTranslation();
  const [plugins, setPlugins] = useState<ConnectedAppPlugin[]>([]);
  const [links, setLinks] = useState<ConnectedAppLink[]>([]);
  const [loading, setLoading] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [bindTokens, setBindTokens] = useState<
    Record<string, ConnectedAppBindTokenResponse>
  >({});
  const [error, setError] = useState<string | null>(null);

  const formatErr = useCallback(
    (err: unknown, fallbackKey: string): string => {
      if (err instanceof ApiRequestError && err.code) {
        return t(`error.${err.code}`, { defaultValue: t(fallbackKey) });
      }
      if (err instanceof Error && err.message) return err.message;
      return t(fallbackKey);
    },
    [t],
  );

  const loadConnectedApps = useCallback(async () => {
    if (!hasMailboxSession()) return;
    setLoading(true);
    setError(null);
    try {
      const data = await mailboxConnectedAppsRequest<
        ConnectedAppsResponse | ConnectedAppPlugin[]
      >("/api/v1/mailbox/connected-apps");
      const normalized = normalizeConnectedApps(data);
      setPlugins(normalized.plugins);
      setLinks(normalized.links);
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.connected_apps.load_failed"));
    } finally {
      setLoading(false);
    }
  }, [formatErr]);

  useEffect(() => {
    void loadConnectedApps();
  }, [loadConnectedApps]);

  const handleGenerateBindToken = async (pluginId: string) => {
    setBusyKey(`bind:${pluginId}`);
    setError(null);
    try {
      const res =
        await mailboxConnectedAppsRequest<ConnectedAppBindTokenResponse>(
          `/api/v1/mailbox/connected-apps/${encodeURIComponent(pluginId)}/bind-token`,
          { method: "POST", body: {} },
        );
      setBindTokens((prev) => ({ ...prev, [pluginId]: res }));
      if (res.deep_link) {
        window.open(res.deep_link, "_blank", "noopener,noreferrer");
      }
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.connected_apps.bind_failed"));
    } finally {
      setBusyKey(null);
    }
  };

  const handleUnbind = async (linkId: number | string) => {
    setBusyKey(`unbind:${linkId}`);
    setError(null);
    try {
      await mailboxConnectedAppsRequest(
        `/api/v1/mailbox/connected-apps/links/${encodeURIComponent(String(linkId))}`,
        { method: "DELETE" },
      );
      toast.success(t("page.webmail.connected_apps.unbind_success"));
      await loadConnectedApps();
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.connected_apps.unbind_failed"));
    } finally {
      setBusyKey(null);
    }
  };

  const handleCopyToken = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      toast.success(t("page.webmail.connected_apps.token_copied"));
    } catch {
      toast.error(t("common.copy_failed", { defaultValue: "Copy failed" }));
    }
  };

  const formatContentPolicy = (policy?: string): string => {
    if (!policy) return t("page.webmail.connected_apps.policy_default");
    return t(`page.webmail.connected_apps.policy_${policy}`, {
      defaultValue: policy,
    });
  };

  const activeLinks = links.filter((link) => !link.revoked_at);
  const pluginIds = new Set(
    plugins
      .map((plugin) => plugin.plugin_id ?? plugin.id ?? "")
      .filter((id) => id.length > 0),
  );
  const linksByPluginId = new Map<string, ConnectedAppLink[]>();
  const orphanLinks: ConnectedAppLink[] = [];
  for (const link of activeLinks) {
    if (pluginIds.has(link.plugin_id)) {
      const list = linksByPluginId.get(link.plugin_id) ?? [];
      list.push(link);
      linksByPluginId.set(link.plugin_id, list);
    } else {
      orphanLinks.push(link);
    }
  }

  if (loading && plugins.length === 0 && links.length === 0) {
    return (
      <p className="text-xs text-[var(--um-ink-muted)]">{t("state.loading")}</p>
    );
  }

  return (
    <div className="space-y-4">
      {error && (
        <p
          role="alert"
          className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
        >
          {error}
        </p>
      )}

      <div className="space-y-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] p-5 shadow-[var(--um-shadow-card)]">
        <div
          className={
            hideHeader
              ? "flex items-center justify-end gap-2"
              : "flex items-center justify-between gap-2"
          }
        >
          {!hideHeader && (
            <h3 className="flex items-center gap-1.5 text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
              <Plug className="h-4 w-4 text-[var(--um-ink-muted)]" />
              {t("page.webmail.connected_apps.title")}
            </h3>
          )}
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={loading || busyKey !== null}
            onClick={() => void loadConnectedApps()}
          >
            <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
            {t("page.webmail.connected_apps.refresh_status")}
          </Button>
        </div>

        {plugins.length === 0 && orphanLinks.length === 0 ? (
          <p className="py-4 text-center text-xs text-[var(--um-ink-muted)]">
            {t("page.webmail.connected_apps.empty")}
          </p>
        ) : (
          <div className="divide-y divide-[var(--um-border)]">
            {plugins.map((plugin) => {
              const pluginId = plugin.plugin_id ?? plugin.id ?? "";
              if (!pluginId) return null;
              const pluginLinks = linksByPluginId.get(pluginId) ?? [];
              const bindToken = bindTokens[pluginId];
              const bindBusy = busyKey === `bind:${pluginId}`;
              const scopes = plugin.delegated_scopes ?? [];
              const pluginDisabled = plugin.enabled === false;
              const copyValue = bindToken?.command || bindToken?.token || "";
              const localizedName = t(`plugin.${pluginId}.name`, {
                defaultValue: plugin.name || pluginId,
              });
              const localizedDesc = t(`plugin.${pluginId}.description`, {
                defaultValue: plugin.description ?? "",
              });

              return (
                <div
                  key={pluginId}
                  className="space-y-3 py-4 first:pt-1 last:pb-1"
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="space-y-1 min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium">
                          {localizedName}
                        </span>
                        {plugin.version && (
                          <Badge
                            variant="outline"
                            className="font-mono text-[11px]"
                          >
                            v{plugin.version}
                          </Badge>
                        )}
                        {pluginLinks.length > 0 && (
                          <Badge variant="success">
                            {t("page.webmail.connected_apps.bound_count", {
                              count: pluginLinks.length,
                            })}
                          </Badge>
                        )}
                        {pluginDisabled && (
                          <Badge variant="secondary">
                            {t("page.webmail.connected_apps.plugin_disabled")}
                          </Badge>
                        )}
                      </div>
                      {localizedDesc && (
                        <p className="text-xs text-[var(--um-ink-muted)]">
                          {localizedDesc}
                        </p>
                      )}
                    </div>

                    <Button
                      type="button"
                      size="sm"
                      disabled={pluginDisabled || busyKey !== null}
                      onClick={() => void handleGenerateBindToken(pluginId)}
                    >
                      <Link2 className="h-3.5 w-3.5 mr-1.5" />
                      {bindBusy
                        ? t("state.loading")
                        : pluginLinks.length > 0
                          ? t("page.webmail.connected_apps.bind_new_account")
                          : t("page.webmail.connected_apps.generate_token")}
                    </Button>
                  </div>

                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--um-ink-muted)]">
                    <span>
                      {t("page.webmail.connected_apps.content_policy")}:{" "}
                      <span className="font-medium text-[var(--um-ink)]">
                        {formatContentPolicy(plugin.content_policy)}
                      </span>
                    </span>
                  </div>

                  {scopes.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-xs text-[var(--um-ink-muted)] mr-1">
                        {t("page.webmail.connected_apps.delegated_scopes")}:
                      </span>
                      {scopes.map((scope) => (
                        <Badge
                          key={scope}
                          variant="secondary"
                          className="font-mono text-[11px]"
                        >
                          {scope}
                        </Badge>
                      ))}
                    </div>
                  )}

                  {pluginLinks.length > 0 && (
                    <div className="space-y-2 pt-1">
                      {pluginLinks.map((link) => {
                        const unbindBusy = busyKey === `unbind:${link.id}`;
                        const linkScopes = link.delegated_scopes ?? [];
                        return (
                          <div
                            key={String(link.id)}
                            className="space-y-1.5 rounded-lg bg-[var(--um-surface-subtle)] px-3 py-2"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <div className="flex flex-wrap items-center gap-2 text-xs">
                                <Badge variant="success">
                                  {t("page.webmail.connected_apps.bound")}
                                </Badge>
                                {link.external_subject && (
                                  <span className="font-mono text-[var(--um-ink)]">
                                    {link.external_subject}
                                  </span>
                                )}
                                {link.created_at && (
                                  <span className="text-[var(--um-ink-muted)]">
                                    {t("page.webmail.connected_apps.linked_at")}
                                    : {formatH23DateTime(link.created_at)}
                                  </span>
                                )}
                              </div>
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                className="h-7 border-[var(--um-danger-border)] text-xs text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)]"
                                disabled={busyKey !== null}
                                onClick={() => void handleUnbind(link.id)}
                              >
                                <Unlink className="h-3.5 w-3.5 mr-1.5" />
                                {unbindBusy
                                  ? t("state.loading")
                                  : t("page.webmail.connected_apps.unbind")}
                              </Button>
                            </div>
                            {linkScopes.length > 0 &&
                              linkScopes.length !== scopes.length && (
                                <div className="flex flex-wrap gap-1">
                                  {linkScopes.map((scope) => (
                                    <Badge
                                      key={scope}
                                      variant="outline"
                                      className="font-mono text-[10px]"
                                    >
                                      {scope}
                                    </Badge>
                                  ))}
                                </div>
                              )}
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {bindToken && (
                    <div className="space-y-2 rounded-lg bg-[var(--um-surface-subtle)] p-3 text-xs">
                      <p className="text-[var(--um-ink-muted)]">
                        {bindToken.instructions ||
                          t("page.webmail.connected_apps.bind_instructions")}
                      </p>
                      {bindToken.deep_link && (
                        <a
                          href={bindToken.deep_link}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 font-medium text-[var(--um-ink)] underline underline-offset-4 break-all"
                        >
                          <ExternalLink className="h-3.5 w-3.5 shrink-0" />
                          {bindToken.deep_link}
                        </a>
                      )}
                      {copyValue && (
                        <div className="flex items-center gap-2">
                          <code className="flex-1 rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] px-2 py-1 font-mono text-xs select-all break-all">
                            {copyValue}
                          </code>
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => void handleCopyToken(copyValue)}
                          >
                            <Copy className="h-3.5 w-3.5 mr-1" />
                            {t("action.copy")}
                          </Button>
                        </div>
                      )}
                      {bindToken.expires_at && (
                        <p className="text-[11px] text-[var(--um-ink-muted)]">
                          {t("page.webmail.connected_apps.expires_at")}:{" "}
                          {formatH23DateTime(bindToken.expires_at)}
                        </p>
                      )}
                    </div>
                  )}
                </div>
              );
            })}

            {orphanLinks.length > 0 && (
              <div className="space-y-2.5 pt-4">
                <h4 className="text-xs font-medium text-[var(--um-ink-muted)] flex items-center gap-1.5">
                  <ShieldCheck className="h-3.5 w-3.5" />
                  {t("page.webmail.connected_apps.other_bound_title")}
                </h4>
                <div className="space-y-2">
                  {orphanLinks.map((link) => {
                    const unbindBusy = busyKey === `unbind:${link.id}`;
                    const displayName = t(`plugin.${link.plugin_id}.name`, {
                      defaultValue: link.plugin_name || link.plugin_id,
                    });
                    return (
                      <div
                        key={String(link.id)}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--um-surface-subtle)] px-3 py-2 text-xs"
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-medium">{displayName}</span>
                          <Badge variant="success">
                            {t("page.webmail.connected_apps.bound")}
                          </Badge>
                          {link.external_subject && (
                            <span className="font-mono text-[var(--um-ink-muted)]">
                              {link.external_subject}
                            </span>
                          )}
                        </div>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          className="h-7 border-[var(--um-danger-border)] text-xs text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)]"
                          disabled={busyKey !== null}
                          onClick={() => void handleUnbind(link.id)}
                        >
                          <Unlink className="h-3.5 w-3.5 mr-1.5" />
                          {unbindBusy
                            ? t("state.loading")
                            : t("page.webmail.connected_apps.unbind")}
                        </Button>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
