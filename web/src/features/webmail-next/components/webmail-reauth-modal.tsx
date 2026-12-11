import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Lock, Loader2, X } from "lucide-react";
import { ApiRequestError } from "@/lib/api/client";
import {
  createMailboxSession,
  getMailboxAddress,
  setMailboxSession,
  getExpiredMailboxSession,
} from "@/features/webmail/mailbox-api";

interface WebmailReauthModalProps {
  open: boolean;
  address?: string;
  onDismiss: () => void;
}

export function WebmailReauthModal({
  open,
  address: addressProp,
  onDismiss,
}: WebmailReauthModalProps) {
  const { t } = useTranslation();
  const [addressInput, setAddressInput] = useState(
    () => addressProp || getMailboxAddress() || "",
  );
  const address = addressProp || addressInput || getMailboxAddress() || "";
  const [password, setPassword] = useState("");
  const [mfaStep, setMfaStep] = useState(false);
  const [mfaCode, setMfaCode] = useState("");
  const [useRecoveryCode, setUseRecoveryCode] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!address || !password) return;
    const expectedSession = getExpiredMailboxSession();
    setBusy(true);
    setError(null);
    try {
      const mfa = mfaStep
        ? useRecoveryCode
          ? { recoveryCode: mfaCode.trim() }
          : { totpCode: mfaCode.trim() }
        : undefined;
      const remember = expectedSession?.remembered ?? false;
      const res = await createMailboxSession(address, password, remember, mfa);
      if (getExpiredMailboxSession() !== expectedSession) return;
      setMailboxSession(res, remember);
      setPassword("");
      setMfaStep(false);
      setMfaCode("");
    } catch (err) {
      if (getExpiredMailboxSession() !== expectedSession) return;
      if (
        err instanceof ApiRequestError &&
        err.code === "MAILBOX_MFA_REQUIRED"
      ) {
        setMfaStep(true);
        setMfaCode("");
        return;
      }
      setError(
        err instanceof ApiRequestError
          ? t(`error.${err.code}`, {
              defaultValue: t(
                "webmail_next.reauth_failed",
                "Failed to unlock mailbox session",
              ),
            })
          : err instanceof Error
            ? err.message
            : t(
                "webmail_next.reauth_failed",
                "Failed to unlock mailbox session",
              ),
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      data-testid="webmail-reauth-modal"
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-50 bg-black/40 flex items-center justify-center p-4"
    >
      <div className="w-full max-w-sm rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] p-5 space-y-4 shadow-[var(--elev-dock)]">
        <div className="flex items-start justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-semibold text-[var(--um-ink)]">
            <Lock className="w-4 h-4 text-[var(--um-ink-muted)]" />
            <span>
              {t("webmail_next.reauth_title", "Unlock Mailbox Session")}
            </span>
          </div>
          <button
            type="button"
            onClick={onDismiss}
            className="p-1 rounded-md text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
            aria-label={t("common.close", "Close")}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <p className="text-xs text-[var(--um-ink-secondary)] leading-relaxed">
          {t(
            "webmail_next.reauth_desc",
            "Your mailbox credential vault expired. Re-enter your password to continue without losing open drafts.",
          )}
        </p>

        <form onSubmit={handleSubmit} className="space-y-3">
          <div>
            {addressProp ? (
              <div className="text-xs text-[var(--um-ink-secondary)] mb-1">
                {address}
              </div>
            ) : (
              <input
                type="email"
                value={addressInput}
                onChange={(e) => setAddressInput(e.target.value)}
                placeholder="you@domain.com"
                className="w-full h-9 px-3 mb-2 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
              />
            )}
            <input
              type="password"
              autoFocus={!mfaStep}
              disabled={mfaStep}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder={t("webmail_next.reauth_password_ph", "Password")}
              className="w-full h-9 px-3 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
            />
            {mfaStep && (
              <div className="mt-2 space-y-1.5">
                <div className="flex items-center justify-between text-xs">
                  <span className="text-[var(--um-ink-secondary)]">
                    {useRecoveryCode
                      ? t("webmail_next.reauth_recovery_ph", "Recovery code")
                      : t("webmail_next.reauth_totp_ph", "Authenticator code")}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setUseRecoveryCode((v) => !v);
                      setMfaCode("");
                    }}
                    className="underline text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                  >
                    {useRecoveryCode
                      ? t("webmail_next.reauth_use_totp", "Use TOTP")
                      : t("webmail_next.reauth_use_recovery", "Use recovery")}
                  </button>
                </div>
                <input
                  type="text"
                  autoFocus
                  value={mfaCode}
                  onChange={(e) => setMfaCode(e.target.value)}
                  placeholder={useRecoveryCode ? "xxxxxx-xxxxxx" : "123456"}
                  className="w-full h-9 px-3 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] tabular-nums focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                />
              </div>
            )}
          </div>
          {error && (
            <div className="text-xs text-[var(--um-danger-text)] bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border)] rounded-lg px-2.5 py-1.5">
              {error}
            </div>
          )}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onDismiss}
              className="h-8 px-3 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
            >
              {t("common.cancel", "Cancel")}
            </button>
            <button
              type="submit"
              disabled={busy || !password}
              className="h-8 px-4 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] text-xs font-medium hover:bg-[var(--um-cta-hover)] disabled:opacity-50 flex items-center gap-1.5"
            >
              {busy && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              <span>{t("webmail_next.reauth_submit", "Unlock")}</span>
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
