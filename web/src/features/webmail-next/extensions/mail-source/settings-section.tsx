import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  CheckCircle2,
  ExternalLink,
  Loader2,
  MailPlus,
  Pencil,
  RefreshCw,
  ShieldAlert,
  Trash2,
  Zap,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatH23DateTime } from "@/lib/format-h23";
import { WEBMAIL_EXTENSIONS_REFRESH_EVENT } from "@/features/webmail-next/extensions/registry";
import {
  createMailSourceAccount,
  deleteMailSourceAccount,
  getMailSourceStatus,
  listMailSourceAccounts,
  resolveMailSourceAuthStatus,
  startMailSourceOAuth,
  syncMailSourceAccount,
  testMailSourceAccount,
  updateMailSourceAccount,
  type MailSourceAccountInput,
  type MailSourceApiAccount,
  type MailSourceStatus,
} from "./api";
import { MAIL_SOURCE_SERVER_PRESETS, type MailSourceTlsMode } from "./presets";

interface MailSourceAccountsSectionProps {
  status?: MailSourceStatus;
  accounts?: MailSourceApiAccount[];
  onAccountsChanged?: () => Promise<void> | void;
}

interface FormState {
  presetId: string;
  email: string;
  displayName: string;
  username: string;
  password: string;
  imapHost: string;
  imapPort: string;
  imapTlsMode: MailSourceTlsMode;
  smtpHost: string;
  smtpPort: string;
  smtpTlsMode: MailSourceTlsMode;
}

function emptyForm(presetId = "qq"): FormState {
  const preset =
    MAIL_SOURCE_SERVER_PRESETS.find((p) => p.id === presetId) ??
    MAIL_SOURCE_SERVER_PRESETS[MAIL_SOURCE_SERVER_PRESETS.length - 1];
  return {
    presetId: preset.id,
    email: "",
    displayName: "",
    username: "",
    password: "",
    imapHost: preset.imapHost,
    imapPort: String(preset.imapPort),
    imapTlsMode: preset.imapTlsMode,
    smtpHost: preset.smtpHost,
    smtpPort: String(preset.smtpPort),
    smtpTlsMode: preset.smtpTlsMode,
  };
}

function formatSyncTime(unix?: number): string {
  if (!unix || unix <= 0) return "";
  return formatH23DateTime(new Date(unix * 1000)) ?? "";
}

function notifyExtensionsChanged() {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(WEBMAIL_EXTENSIONS_REFRESH_EVENT));
  }
}

export function MailSourceAccountsSection({
  status: propStatus,
  accounts: propAccounts,
  onAccountsChanged,
}: MailSourceAccountsSectionProps) {
  const { t } = useTranslation();
  const [localStatus, setLocalStatus] = useState<MailSourceStatus>(
    propStatus ?? { enabled: false, allow_user_binding: false },
  );
  const [localAccounts, setLocalAccounts] = useState<MailSourceApiAccount[]>(
    propAccounts ?? [],
  );
  const [loading, setLoading] = useState<boolean>(
    propStatus === undefined || propAccounts === undefined,
  );
  const [showForm, setShowForm] = useState(false);
  const [editingAccount, setEditingAccount] =
    useState<MailSourceApiAccount | null>(null);
  const [form, setForm] = useState<FormState>(() => emptyForm("qq"));
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [oauthStarting, setOauthStarting] = useState<string | null>(null);
  const [syncingId, setSyncingId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<{
    ok: boolean;
    message: string;
  } | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [listMessage, setListMessage] = useState<{
    ok: boolean;
    message: string;
  } | null>(null);

  const status = propStatus ?? localStatus;
  const accounts = propAccounts ?? localAccounts;

  const reload = useCallback(async () => {
    notifyExtensionsChanged();
    if (onAccountsChanged) {
      await onAccountsChanged();
      if (propStatus !== undefined && propAccounts !== undefined) {
        return;
      }
    }
    setLoading(true);
    try {
      const nextStatus = await getMailSourceStatus();
      setLocalStatus(nextStatus);
      if (nextStatus.enabled) {
        const list = await listMailSourceAccounts();
        setLocalAccounts(list);
      } else {
        setLocalAccounts([]);
      }
    } catch (err) {
      setListMessage({
        ok: false,
        message: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoading(false);
    }
  }, [onAccountsChanged, propAccounts, propStatus]);

  useEffect(() => {
    if (propStatus === undefined || propAccounts === undefined) {
      void reload();
    }
  }, [propStatus, propAccounts, reload]);

  const applyPreset = (presetId: string) => {
    const preset = MAIL_SOURCE_SERVER_PRESETS.find((p) => p.id === presetId);
    if (!preset) return;
    setForm((prev) => ({
      ...prev,
      presetId: preset.id,
      imapHost: preset.imapHost,
      imapPort: String(preset.imapPort),
      imapTlsMode: preset.imapTlsMode,
      smtpHost: preset.smtpHost,
      smtpPort: String(preset.smtpPort),
      smtpTlsMode: preset.smtpTlsMode,
    }));
    setTestResult(null);
    setFormError(null);
  };

  const openAddForm = () => {
    setEditingAccount(null);
    setForm(emptyForm("qq"));
    setTestResult(null);
    setFormError(null);
    setShowForm(true);
  };

  const openEditForm = (account: MailSourceApiAccount) => {
    setEditingAccount(account);
    const matchingPreset = MAIL_SOURCE_SERVER_PRESETS.find(
      (p) =>
        p.imapHost &&
        p.imapHost.toLowerCase() === (account.imap_host ?? "").toLowerCase(),
    );
    setForm({
      presetId: matchingPreset?.id ?? "custom",
      email: account.email,
      displayName: account.display_name ?? "",
      username: account.username ?? account.email,
      password: "",
      imapHost: account.imap_host ?? "",
      imapPort: String(account.imap_port ?? 993),
      imapTlsMode: (account.imap_tls_mode as MailSourceTlsMode) || "tls",
      smtpHost: account.smtp_host ?? "",
      smtpPort: String(account.smtp_port ?? 465),
      smtpTlsMode: (account.smtp_tls_mode as MailSourceTlsMode) || "tls",
    });
    setTestResult(null);
    setFormError(null);
    setShowForm(true);
  };

  const buildPayload = (): MailSourceAccountInput => ({
    provider: editingAccount?.provider ?? "generic_imap_smtp",
    email: form.email.trim(),
    display_name: form.displayName.trim() || undefined,
    username: form.username.trim() || form.email.trim() || undefined,
    ...(form.password ? { password: form.password } : {}),
    imap_host: form.imapHost.trim() || undefined,
    imap_port: Number(form.imapPort) || 993,
    imap_tls_mode: form.imapTlsMode,
    smtp_host: form.smtpHost.trim() || undefined,
    smtp_port: Number(form.smtpPort) || 465,
    smtp_tls_mode: form.smtpTlsMode,
  });

  const handleTestConnection = async () => {
    setFormError(null);
    setTestResult(null);
    if (!form.email.trim() || !form.imapHost.trim() || !form.smtpHost.trim()) {
      setFormError(
        t(
          "webmail_next.external_mail.validation_required",
          "Please fill in email, IMAP host, and SMTP host.",
        ),
      );
      return;
    }
    setTesting(true);
    try {
      const res = await testMailSourceAccount(buildPayload());
      if (res.ok) {
        setTestResult({
          ok: true,
          message:
            res.message ||
            t(
              "webmail_next.external_mail.test_success",
              "Connection verified (IMAP & SMTP ready).",
            ),
        });
      } else {
        setTestResult({
          ok: false,
          message:
            res.error ||
            res.message ||
            t(
              "webmail_next.external_mail.test_failed",
              "Connection test failed.",
            ),
        });
      }
    } catch (err) {
      setTestResult({
        ok: false,
        message: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTesting(false);
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setFormError(null);
    if (!form.email.trim()) {
      setFormError(
        t(
          "webmail_next.external_mail.validation_email",
          "Email address is required.",
        ),
      );
      return;
    }
    if (!editingAccount && !form.password) {
      setFormError(
        t(
          "webmail_next.external_mail.validation_password",
          "Password or authorization code is required.",
        ),
      );
      return;
    }
    setSaving(true);
    try {
      const payload = buildPayload();
      if (editingAccount) {
        await updateMailSourceAccount(editingAccount.id, payload);
        setListMessage({
          ok: true,
          message: t(
            "webmail_next.external_mail.updated",
            "External account updated.",
          ),
        });
      } else {
        await createMailSourceAccount(payload);
        setListMessage({
          ok: true,
          message: t(
            "webmail_next.external_mail.created",
            "External account linked.",
          ),
        });
      }
      setShowForm(false);
      setEditingAccount(null);
      await reload();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleStartOAuth = async (provider: "gmail" | "msgraph") => {
    setOauthStarting(provider);
    setListMessage(null);
    try {
      const res = await startMailSourceOAuth(provider);
      if (res.auth_url && typeof window !== "undefined") {
        window.location.assign(res.auth_url);
      }
    } catch (err) {
      setListMessage({
        ok: false,
        message: err instanceof Error ? err.message : String(err),
      });
      setOauthStarting(null);
    }
  };

  const handleSync = async (accountId: string) => {
    setListMessage(null);
    setSyncingId(accountId);
    try {
      const res = await syncMailSourceAccount(accountId);
      setListMessage({
        ok: res.ok !== false,
        message:
          res.error ??
          t("webmail_next.external_mail.sync_done", "Sync completed."),
      });
      await reload();
    } catch (err) {
      setListMessage({
        ok: false,
        message: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSyncingId(null);
    }
  };

  const handleDelete = async (accountId: string) => {
    setDeletingId(accountId);
    setListMessage(null);
    try {
      await deleteMailSourceAccount(accountId);
      setConfirmDeleteId(null);
      setListMessage({
        ok: true,
        message: t(
          "webmail_next.external_mail.disconnected",
          "External account disconnected.",
        ),
      });
      await reload();
    } catch (err) {
      setListMessage({
        ok: false,
        message: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setDeletingId(null);
    }
  };

  const selectedPreset = MAIL_SOURCE_SERVER_PRESETS.find(
    (p) => p.id === form.presetId,
  );

  return (
    <section
      data-testid="settings-external-accounts-section"
      className="space-y-5"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-[var(--vellum-ink)]">
            {t("webmail_next.external_mail.title", "External Mail Accounts")}
          </h2>
          <p className="text-xs text-[var(--vellum-ink-secondary)] mt-1">
            {t(
              "webmail_next.external_mail.description",
              "Connect external mailboxes via OAuth or IMAP/SMTP to read and send from one unified inbox.",
            )}
          </p>
        </div>
        {!showForm && (
          <Button
            type="button"
            size="sm"
            data-testid="btn-add-external-account"
            onClick={openAddForm}
            className="h-8 gap-1.5 bg-[var(--vellum-cta)] px-3 text-xs font-medium text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
          >
            <MailPlus className="w-3.5 h-3.5" />
            <span>
              {t(
                "webmail_next.external_mail.add_account",
                "Add External Account",
              )}
            </span>
          </Button>
        )}
      </div>

      {(status.google_oauth_enabled || status.msgraph_oauth_enabled) && (
        <div className="rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-ground)]/60 p-3 space-y-2">
          <div className="text-xs font-medium text-[var(--vellum-ink)]">
            {t("webmail_next.external_mail.oauth_title", "Quick OAuth Connect")}
          </div>
          <div className="flex flex-wrap gap-2">
            {status.google_oauth_enabled && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-oauth-gmail"
                disabled={oauthStarting !== null}
                onClick={() => void handleStartOAuth("gmail")}
                className="h-8 gap-1.5 border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] px-3 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                {oauthStarting === "gmail" ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : (
                  <ExternalLink className="w-3.5 h-3.5" />
                )}
                <span>
                  {t(
                    "webmail_next.external_mail.connect_gmail",
                    "Connect Gmail (OAuth)",
                  )}
                </span>
              </Button>
            )}
            {status.msgraph_oauth_enabled && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-oauth-msgraph"
                disabled={oauthStarting !== null}
                onClick={() => void handleStartOAuth("msgraph")}
                className="h-8 gap-1.5 border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] px-3 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
              >
                {oauthStarting === "msgraph" ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : (
                  <ExternalLink className="w-3.5 h-3.5" />
                )}
                <span>
                  {t(
                    "webmail_next.external_mail.connect_outlook",
                    "Connect Microsoft / Outlook (OAuth)",
                  )}
                </span>
              </Button>
            )}
          </div>
        </div>
      )}

      {listMessage && (
        <div
          data-testid="external-accounts-feedback"
          className={`flex items-center gap-2 rounded-md border px-3 py-2 text-xs ${
            listMessage.ok
              ? "border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]"
              : "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]"
          }`}
        >
          {listMessage.ok ? (
            <CheckCircle2 className="w-4 h-4 shrink-0" />
          ) : (
            <AlertCircle className="w-4 h-4 shrink-0" />
          )}
          <span className="break-all">{listMessage.message}</span>
        </div>
      )}

      {showForm && (
        <form
          data-testid="external-account-form"
          onSubmit={handleSubmit}
          className="rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-ground)]/40 p-4 space-y-3"
        >
          <div className="flex items-center justify-between">
            <h3 className="text-xs font-semibold text-[var(--vellum-ink)]">
              {editingAccount
                ? t(
                    "webmail_next.external_mail.edit_account",
                    "Edit External Account",
                  )
                : t(
                    "webmail_next.external_mail.new_imap_account",
                    "Bind IMAP / SMTP Account",
                  )}
            </h3>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                setShowForm(false);
                setEditingAccount(null);
              }}
              className="h-auto p-0 text-xs font-normal text-[var(--vellum-ink-secondary)] hover:bg-transparent hover:text-[var(--vellum-ink)]"
            >
              {t("webmail_next.cancel", "Cancel")}
            </Button>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.preset", "Mail Provider Preset")}
              </span>
              <select
                data-testid="external-preset-select"
                value={form.presetId}
                onChange={(e) => applyPreset(e.target.value)}
                className="h-8 rounded-md border border-input bg-background px-2.5 text-xs text-foreground"
              >
                {MAIL_SOURCE_SERVER_PRESETS.map((preset) => (
                  <option key={preset.id} value={preset.id}>
                    {t(preset.labelKey, preset.fallbackLabel)}
                  </option>
                ))}
              </select>
            </label>

            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.email", "Email Address")}
              </span>
              <Input
                data-testid="external-email-input"
                type="email"
                value={form.email}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, email: e.target.value }))
                }
                placeholder="name@example.com"
                className="h-8 bg-background px-2.5 text-xs text-foreground"
                required
              />
            </label>

            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t(
                  "webmail_next.external_mail.display_name",
                  "Display Name (optional)",
                )}
              </span>
              <Input
                data-testid="external-display-name-input"
                type="text"
                value={form.displayName}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, displayName: e.target.value }))
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>

            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t(
                  "webmail_next.external_mail.password",
                  "Password / Auth Code",
                )}
              </span>
              <Input
                data-testid="external-password-input"
                type="password"
                value={form.password}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, password: e.target.value }))
                }
                placeholder={
                  editingAccount
                    ? t(
                        "webmail_next.external_mail.password_keep_hint",
                        "Leave blank to keep existing",
                      )
                    : ""
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>
          </div>

          {selectedPreset?.helpKey && (
            <p className="text-[11px] text-[var(--vellum-ink-secondary)]">
              {t(selectedPreset.helpKey)}
            </p>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.imap_host", "IMAP Host")}
              </span>
              <Input
                data-testid="external-imap-host-input"
                type="text"
                value={form.imapHost}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, imapHost: e.target.value }))
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.imap_port", "IMAP Port")}
              </span>
              <Input
                data-testid="external-imap-port-input"
                type="number"
                value={form.imapPort}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, imapPort: e.target.value }))
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.imap_tls", "IMAP Security")}
              </span>
              <select
                data-testid="external-imap-tls-select"
                value={form.imapTlsMode}
                onChange={(e) =>
                  setForm((prev) => ({
                    ...prev,
                    imapTlsMode: e.target.value as MailSourceTlsMode,
                  }))
                }
                className="h-8 rounded-md border border-input bg-background px-2.5 text-xs text-foreground"
              >
                <option value="tls">SSL/TLS</option>
                <option value="starttls">STARTTLS</option>
                <option value="none">{t("common.none")}</option>
              </select>
            </label>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.smtp_host", "SMTP Host")}
              </span>
              <Input
                data-testid="external-smtp-host-input"
                type="text"
                value={form.smtpHost}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, smtpHost: e.target.value }))
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.smtp_port", "SMTP Port")}
              </span>
              <Input
                data-testid="external-smtp-port-input"
                type="number"
                value={form.smtpPort}
                onChange={(e) =>
                  setForm((prev) => ({ ...prev, smtpPort: e.target.value }))
                }
                className="h-8 bg-background px-2.5 text-xs text-foreground"
              />
            </label>
            <label className="grid gap-1 text-xs text-[var(--vellum-ink-secondary)]">
              <span>
                {t("webmail_next.external_mail.smtp_tls", "SMTP Security")}
              </span>
              <select
                data-testid="external-smtp-tls-select"
                value={form.smtpTlsMode}
                onChange={(e) =>
                  setForm((prev) => ({
                    ...prev,
                    smtpTlsMode: e.target.value as MailSourceTlsMode,
                  }))
                }
                className="h-8 rounded-md border border-input bg-background px-2.5 text-xs text-foreground"
              >
                <option value="tls">SSL/TLS</option>
                <option value="starttls">STARTTLS</option>
                <option value="none">{t("common.none")}</option>
              </select>
            </label>
          </div>

          {testResult && (
            <div
              data-testid="external-test-result"
              className={`flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs ${
                testResult.ok
                  ? "border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]"
                  : "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]"
              }`}
            >
              {testResult.ok ? (
                <CheckCircle2 className="w-3.5 h-3.5 shrink-0" />
              ) : (
                <AlertCircle className="w-3.5 h-3.5 shrink-0" />
              )}
              <span>{testResult.message}</span>
            </div>
          )}

          {formError && (
            <div
              data-testid="external-form-error"
              className="flex items-center gap-2 rounded-md border border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] px-2.5 py-1.5 text-xs text-[var(--vellum-danger-text)]"
            >
              <AlertCircle className="w-3.5 h-3.5 shrink-0" />
              <span>{formError}</span>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
            <Button
              type="button"
              size="sm"
              variant="outline"
              data-testid="btn-test-external-connection"
              disabled={testing || saving}
              onClick={() => void handleTestConnection()}
              className="h-8 gap-1.5 border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] px-3 text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
            >
              {testing ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Zap className="w-3.5 h-3.5" />
              )}
              <span>
                {t(
                  "webmail_next.external_mail.test_connection",
                  "Test Connection",
                )}
              </span>
            </Button>
            <Button
              type="submit"
              size="sm"
              data-testid="btn-save-external-account"
              disabled={saving || testing}
              className="h-8 gap-1.5 bg-[var(--vellum-cta)] px-3 text-xs font-medium text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
            >
              {saving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              <span>
                {editingAccount
                  ? t("webmail_next.save", "Save")
                  : t(
                      "webmail_next.external_mail.bind_account",
                      "Link Account",
                    )}
              </span>
            </Button>
          </div>
        </form>
      )}

      {loading ? (
        <div className="py-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
          {t("webmail_next.loading", "Loading...")}
        </div>
      ) : accounts.length === 0 ? (
        <div
          data-testid="external-accounts-empty"
          className="rounded-lg border border-dashed border-[var(--vellum-border)] p-6 text-center text-xs text-[var(--vellum-ink-secondary)]"
        >
          {t(
            "webmail_next.external_mail.empty",
            "No external mailboxes linked yet.",
          )}
        </div>
      ) : (
        <div data-testid="external-accounts-list" className="space-y-2.5">
          {accounts.map((acct) => {
            const authStatus = resolveMailSourceAuthStatus(acct);
            const isSyncing = syncingId === acct.id;
            const lastSyncText = formatSyncTime(acct.last_sync_unix);
            const isOAuthAccount =
              acct.provider === "gmail" || acct.provider === "msgraph";

            return (
              <div
                key={acct.id}
                data-testid={`external-account-row-${acct.id}`}
                className="rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-xs font-semibold text-[var(--vellum-ink)] truncate">
                      {acct.display_name
                        ? `${acct.display_name} <${acct.email}>`
                        : acct.email}
                    </span>
                    <span className="rounded bg-[var(--vellum-ground)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--vellum-ink-secondary)] border border-[var(--vellum-border)]">
                      {acct.provider === "gmail"
                        ? "Gmail"
                        : acct.provider === "msgraph"
                          ? "Microsoft"
                          : acct.imap_host || "IMAP/SMTP"}
                    </span>
                    {authStatus === "ok" && (
                      <span
                        data-testid={`external-status-badge-${acct.id}`}
                        className="inline-flex items-center gap-1 rounded-full bg-[var(--vellum-success-fill)] px-2 py-0.5 text-[10px] font-medium text-[var(--vellum-success-text)] border border-[var(--vellum-success-border)]"
                      >
                        <CheckCircle2 className="w-3 h-3" />
                        {t("webmail_next.external_mail.status_ok", "Healthy")}
                      </span>
                    )}
                    {authStatus === "reauth_required" && (
                      <span
                        data-testid={`external-status-badge-${acct.id}`}
                        className="inline-flex items-center gap-1 rounded-full bg-[var(--vellum-warning-fill)] px-2 py-0.5 text-[10px] font-medium text-[var(--vellum-warning-text)] border border-[var(--vellum-warning-border)]"
                      >
                        <ShieldAlert className="w-3 h-3" />
                        {t(
                          "webmail_next.external_mail.status_reauth",
                          "Re-auth Required",
                        )}
                      </span>
                    )}
                    {authStatus === "error" && (
                      <span
                        data-testid={`external-status-badge-${acct.id}`}
                        className="inline-flex items-center gap-1 rounded-full bg-[var(--vellum-danger-fill)] px-2 py-0.5 text-[10px] font-medium text-[var(--vellum-danger-text)] border border-[var(--vellum-danger-border)]"
                      >
                        <AlertCircle className="w-3 h-3" />
                        {t(
                          "webmail_next.external_mail.status_error",
                          "Sync Error",
                        )}
                      </span>
                    )}
                  </div>
                  <div className="text-[11px] text-[var(--vellum-ink-secondary)] space-y-0.5">
                    {lastSyncText && (
                      <div>
                        {t(
                          "webmail_next.external_mail.last_sync",
                          "Last synced: {{time}}",
                          { time: lastSyncText },
                        )}
                      </div>
                    )}
                    {acct.last_error && (
                      <div className="text-[var(--vellum-danger-text)] break-all">
                        {acct.last_error}
                      </div>
                    )}
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid={`btn-sync-external-${acct.id}`}
                    disabled={isSyncing}
                    onClick={() => void handleSync(acct.id)}
                    className="h-auto gap-1 border-[var(--vellum-border)] px-2 py-1 text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                  >
                    <RefreshCw
                      className={`w-3.5 h-3.5 ${isSyncing ? "animate-spin" : ""}`}
                    />
                    <span>
                      {t("webmail_next.external_mail.sync_now", "Sync")}
                    </span>
                  </Button>

                  {isOAuthAccount ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid={`btn-reauth-external-${acct.id}`}
                      onClick={() =>
                        void handleStartOAuth(
                          acct.provider as "gmail" | "msgraph",
                        )
                      }
                      className="h-auto gap-1 border-[var(--vellum-border)] px-2 py-1 text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                    >
                      <ExternalLink className="w-3.5 h-3.5" />
                      <span>
                        {t("webmail_next.external_mail.reauth", "Re-auth")}
                      </span>
                    </Button>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid={`btn-edit-external-${acct.id}`}
                      onClick={() => openEditForm(acct)}
                      className="h-auto gap-1 border-[var(--vellum-border)] px-2 py-1 text-xs font-normal text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                    >
                      <Pencil className="w-3.5 h-3.5" />
                      <span>
                        {t("webmail_next.external_mail.edit", "Edit")}
                      </span>
                    </Button>
                  )}

                  {confirmDeleteId === acct.id ? (
                    <div className="inline-flex items-center gap-1">
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        data-testid={`btn-confirm-disconnect-${acct.id}`}
                        disabled={deletingId === acct.id}
                        onClick={() => void handleDelete(acct.id)}
                        className="h-auto px-2 py-1 text-xs font-medium"
                      >
                        {t("webmail_next.external_mail.confirm", "Confirm")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => setConfirmDeleteId(null)}
                        className="h-auto border-[var(--vellum-border)] px-2 py-1 text-xs font-normal text-[var(--vellum-ink-secondary)]"
                      >
                        {t("webmail_next.cancel", "Cancel")}
                      </Button>
                    </div>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid={`btn-disconnect-external-${acct.id}`}
                      onClick={() => setConfirmDeleteId(acct.id)}
                      className="h-auto gap-1 border-[var(--vellum-border)] px-2 py-1 text-xs font-normal text-[var(--vellum-danger-text)] hover:bg-[var(--vellum-danger-fill)] hover:text-[var(--vellum-danger-text)]"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                      <span>
                        {t(
                          "webmail_next.external_mail.disconnect",
                          "Disconnect",
                        )}
                      </span>
                    </Button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
