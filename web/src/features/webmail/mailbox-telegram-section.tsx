import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Copy, ExternalLink, RefreshCw, Send, Unlink } from "lucide-react";
import { ApiRequestError, getCSRFToken, request } from "@/lib/api/client";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { getMailboxToken, hasMailboxSession } from "./mailbox-api";

export interface MailboxTelegramBinding {
  plugin_enabled?: boolean;
  enabled?: boolean;
  tenant_content_policy?: string;
  bot_username?: string;
  bound: boolean;
  telegram_username?: string;
  notify_enabled: boolean;
  is_default: boolean;
  auto_summary_on_match: boolean;
  filters?: {
    senders: string[];
    folders: string[];
  };
}

interface MailboxTelegramBindTokenResponse {
  token: string;
  deep_link: string;
  bot_username?: string;
  expires_at: string;
}

async function mailboxTelegramRequest<T>(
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

function splitCsv(raw: string): string[] {
  return raw
    .split(",")
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function MailboxTelegramSection() {
  const { t } = useTranslation();
  const [binding, setBinding] = useState<MailboxTelegramBinding | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [bindToken, setBindToken] =
    useState<MailboxTelegramBindTokenResponse | null>(null);
  const [sendersInput, setSendersInput] = useState("");
  const [foldersInput, setFoldersInput] = useState("");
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

  const loadBinding = useCallback(async () => {
    if (!hasMailboxSession()) return;
    setLoading(true);
    setError(null);
    try {
      const data = await mailboxTelegramRequest<MailboxTelegramBinding>(
        "/api/v1/mailbox/telegram/binding",
      );
      setBinding({
        ...data,
        plugin_enabled: Boolean(data.plugin_enabled ?? data.enabled),
      });
      setSendersInput((data.filters?.senders ?? []).join(", "));
      setFoldersInput((data.filters?.folders ?? []).join(", "));
      if (data.bound) setBindToken(null);
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.telegram.load_failed"));
    } finally {
      setLoading(false);
    }
  }, [formatErr]);

  useEffect(() => {
    void loadBinding();
  }, [loadBinding]);

  const handleBindStart = async () => {
    setBusy(true);
    setError(null);
    try {
      const res =
        await mailboxTelegramRequest<MailboxTelegramBindTokenResponse>(
          "/api/v1/mailbox/telegram/bind-token",
          { method: "POST", body: {} },
        );
      setBindToken(res);
      if (res.deep_link) {
        window.open(res.deep_link, "_blank", "noopener,noreferrer");
      }
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.telegram.bind_failed"));
    } finally {
      setBusy(false);
    }
  };

  const patchBinding = async (patch: Record<string, unknown>) => {
    if (!binding) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await mailboxTelegramRequest<MailboxTelegramBinding>(
        "/api/v1/mailbox/telegram/binding",
        { method: "PATCH", body: patch },
      );
      setBinding({
        ...updated,
        plugin_enabled: Boolean(
          updated.plugin_enabled ?? updated.enabled ?? binding.plugin_enabled,
        ),
      });
      setSendersInput((updated.filters?.senders ?? []).join(", "));
      setFoldersInput((updated.filters?.folders ?? []).join(", "));
      toast.success(t("page.webmail.telegram.saved"));
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.telegram.save_failed"));
    } finally {
      setBusy(false);
    }
  };

  const handleSaveFilters = (e: FormEvent) => {
    e.preventDefault();
    void patchBinding({
      filters: {
        senders: splitCsv(sendersInput),
        folders: splitCsv(foldersInput),
      },
    });
  };

  const handleUnbind = async () => {
    setBusy(true);
    setError(null);
    try {
      await mailboxTelegramRequest("/api/v1/mailbox/telegram/binding", {
        method: "DELETE",
      });
      setBindToken(null);
      await loadBinding();
    } catch (err: unknown) {
      setError(formatErr(err, "page.webmail.telegram.unbind_failed"));
    } finally {
      setBusy(false);
    }
  };

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(cmd);
      toast.success(t("page.webmail.telegram.command_copied"));
    } catch {
      toast.error(t("common.copy_failed", { defaultValue: "Copy failed" }));
    }
  };

  if (loading && !binding) {
    return (
      <p className="text-xs text-muted-foreground">{t("state.loading")}</p>
    );
  }

  if (!binding) {
    return error ? (
      <p className="text-xs text-destructive">{error}</p>
    ) : (
      <p className="text-xs text-muted-foreground">
        {t("page.webmail.telegram.plugin_disabled")}
      </p>
    );
  }

  if (!binding.plugin_enabled) {
    return (
      <p className="text-xs text-muted-foreground">
        {t("page.webmail.telegram.plugin_disabled")}
      </p>
    );
  }

  const summaryDisabled = binding.tenant_content_policy === "notify_only";

  return (
    <div className="rounded-lg border bg-card p-4 space-y-4">
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}

      {!binding.bound ? (
        <div className="space-y-3">
          <p className="text-sm text-muted-foreground">
            {t("page.webmail.telegram.unbound_desc")}
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              disabled={busy}
              onClick={() => void handleBindStart()}
            >
              <Send className="h-3.5 w-3.5 mr-1.5" />
              {t("page.webmail.telegram.bind_button")}
            </Button>
            {bindToken && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void loadBinding()}
              >
                <RefreshCw className="h-3.5 w-3.5 mr-1.5" />
                {t("page.webmail.telegram.refresh_status")}
              </Button>
            )}
          </div>

          {bindToken && (
            <div className="rounded-md border bg-muted/40 p-3 space-y-2 text-xs">
              <p className="text-muted-foreground">
                {t("page.webmail.telegram.bind_instructions")}
              </p>
              <a
                href={bindToken.deep_link}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
              >
                <ExternalLink className="h-3.5 w-3.5" />
                {bindToken.deep_link}
              </a>
              <div className="flex items-center gap-2">
                <code className="flex-1 rounded bg-background border px-2 py-1 font-mono text-xs select-all">
                  /bind {bindToken.token}
                </code>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    void handleCopyCommand(`/bind ${bindToken.token}`)
                  }
                >
                  <Copy className="h-3.5 w-3.5 mr-1" />
                  {t("action.copy")}
                </Button>
              </div>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-sm">
              <Badge variant="success">
                {t("page.webmail.telegram.bound")}
              </Badge>
              {binding.telegram_username && (
                <span className="font-mono text-xs text-muted-foreground">
                  @{binding.telegram_username}
                </span>
              )}
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="text-destructive"
              disabled={busy}
              onClick={() => void handleUnbind()}
            >
              <Unlink className="h-3.5 w-3.5 mr-1.5" />
              {t("page.webmail.telegram.unbind")}
            </Button>
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between gap-3 rounded-md border p-2.5">
              <div className="space-y-0.5">
                <div className="text-sm font-medium">
                  {t("page.webmail.telegram.notify_enabled")}
                </div>
                <div className="text-xs text-muted-foreground">
                  {t("page.webmail.telegram.notify_enabled_desc")}
                </div>
              </div>
              <Switch
                checked={binding.notify_enabled}
                disabled={busy}
                onCheckedChange={(checked) =>
                  void patchBinding({ notify_enabled: checked })
                }
                aria-label={t("page.webmail.telegram.notify_enabled")}
              />
            </div>

            <div className="flex items-center justify-between gap-3 rounded-md border p-2.5">
              <div className="space-y-0.5">
                <div className="text-sm font-medium">
                  {t("page.webmail.telegram.is_default")}
                </div>
                <div className="text-xs text-muted-foreground">
                  {t("page.webmail.telegram.is_default_desc")}
                </div>
              </div>
              <Switch
                checked={binding.is_default}
                disabled={busy}
                onCheckedChange={(checked) =>
                  void patchBinding({ is_default: checked })
                }
                aria-label={t("page.webmail.telegram.is_default")}
              />
            </div>

            <div className="flex items-center justify-between gap-3 rounded-md border p-2.5">
              <div className="space-y-0.5">
                <div className="text-sm font-medium">
                  {t("page.webmail.telegram.auto_summary")}
                </div>
                <div className="text-xs text-muted-foreground">
                  {summaryDisabled
                    ? t("page.webmail.telegram.auto_summary_policy_disabled")
                    : t("page.webmail.telegram.auto_summary_desc")}
                </div>
              </div>
              <Switch
                checked={
                  summaryDisabled ? false : binding.auto_summary_on_match
                }
                disabled={busy || summaryDisabled}
                onCheckedChange={(checked) =>
                  void patchBinding({ auto_summary_on_match: checked })
                }
                aria-label={t("page.webmail.telegram.auto_summary")}
              />
            </div>
          </div>

          <form
            onSubmit={handleSaveFilters}
            className="space-y-3 border-t pt-3"
          >
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="text-xs font-medium">
                  {t("page.webmail.telegram.filter_senders")}
                </span>
                <Input
                  value={sendersInput}
                  onChange={(e) => setSendersInput(e.target.value)}
                  placeholder="boss@company.com, @alerts.example.com"
                  className="h-9 text-xs"
                />
              </label>
              <label className="space-y-1">
                <span className="text-xs font-medium">
                  {t("page.webmail.telegram.filter_folders")}
                </span>
                <Input
                  value={foldersInput}
                  onChange={(e) => setFoldersInput(e.target.value)}
                  placeholder="INBOX, VIP"
                  className="h-9 text-xs"
                />
              </label>
            </div>
            <div className="flex justify-end">
              <Button type="submit" size="sm" variant="outline" disabled={busy}>
                {t("page.webmail.telegram.save_filters")}
              </Button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
