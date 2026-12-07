import { FormEvent, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, CheckCircle2, Mail, ShieldCheck } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { getTelegramWebApp, hapticError, hapticSuccess } from "./telegram-sdk";
import {
  confirmMailboxBind,
  previewMailboxBind,
  TgBindPreviewResponse,
  TgMailboxBinding,
} from "./tg-app-api";

export interface TgBindViewProps {
  tgUsername: string;
  hasExistingBindings: boolean;
  initialBindToken?: string;
  onCancel?: () => void;
  onBound: (binding?: TgMailboxBinding) => void;
}

export function TgBindView({
  tgUsername,
  hasExistingBindings,
  initialBindToken,
  onCancel,
  onBound,
}: TgBindViewProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [totp, setTotp] = useState("");
  const [needsTotp, setNeedsTotp] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [preview, setPreview] = useState<TgBindPreviewResponse | null>(null);
  const [activeBindToken, setActiveBindToken] = useState<string>(
    initialBindToken ?? "",
  );

  // Auto-preview if opened via ?bind_token=...
  useEffect(() => {
    const tok = (initialBindToken ?? "").trim();
    if (!tok) return;
    let cancelled = false;
    setBusy(true);
    setError(null);
    void previewMailboxBind({ bind_token: tok })
      .then((res) => {
        if (!cancelled) {
          setActiveBindToken(tok);
          setPreview(res);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(errorMessage(err));
      })
      .finally(() => {
        if (!cancelled) setBusy(false);
      });
    return () => {
      cancelled = true;
    };
  }, [initialBindToken, errorMessage]);

  const submitPreview = async (e?: FormEvent) => {
    e?.preventDefault();
    if (busy || !email.trim() || !password) return;
    setBusy(true);
    setError(null);
    try {
      const prev = await previewMailboxBind({
        email: email.trim(),
        password,
        totp_code: needsTotp ? totp.trim() : undefined,
      });
      setPreview(prev);
      hapticSuccess();
    } catch (err: unknown) {
      hapticError();
      const msg = errorMessage(err);
      if (
        msg.includes("MFA") ||
        (err as { code?: string })?.code === "MAILBOX_MFA_REQUIRED"
      ) {
        setNeedsTotp(true);
      }
      setError(msg);
    } finally {
      setBusy(false);
    }
  };

  const handleConfirm = async () => {
    if (busy || !preview) return;
    setBusy(true);
    setError(null);
    try {
      const res = await confirmMailboxBind(
        preview.mode === "token"
          ? { bind_token: activeBindToken }
          : { confirm_token: preview.confirm_token },
      );
      hapticSuccess();
      setPreview(null);
      setEmail("");
      setPassword("");
      setTotp("");
      setNeedsTotp(false);
      onBound(res.binding);
    } catch (err: unknown) {
      hapticError();
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const confirmRef = useRef(handleConfirm);
  confirmRef.current = handleConfirm;

  // Sync native Telegram MainButton during the confirmation step.
  useEffect(() => {
    const wa = getTelegramWebApp();
    const mb = wa?.MainButton;
    if (!mb) return;
    if (!preview) {
      mb.hide();
      return;
    }
    const onClick = () => void confirmRef.current();
    mb.setText(t("tg_app.confirm_bind_btn", { defaultValue: "确认绑定" }));
    if (busy) {
      mb.showProgress?.(false);
      mb.disable?.();
    } else {
      mb.hideProgress?.();
      mb.enable?.();
    }
    mb.show();
    mb.onClick(onClick);
    return () => {
      mb.offClick(onClick);
      mb.hideProgress?.();
      mb.hide();
    };
  }, [preview, busy, t]);

  return (
    <div className="mx-auto flex min-h-screen max-w-md flex-col px-4 py-5 pb-[max(1.5rem,env(safe-area-inset-bottom))]">
      {hasExistingBindings && onCancel && (
        <button
          type="button"
          onClick={onCancel}
          className="mb-3 inline-flex w-fit items-center gap-1.5 rounded-lg px-2 py-1 text-sm font-medium text-[var(--tg-theme-link-color,hsl(var(--primary)))] active:opacity-70"
        >
          <ArrowLeft className="h-4 w-4" />
          {t("tg_app.back", { defaultValue: "返回" })}
        </button>
      )}

      <div className="mb-5 flex items-center gap-3">
        <div
          className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl text-white shadow-sm"
          style={{
            background: "var(--tg-theme-button-color, hsl(var(--primary)))",
          }}
        >
          <Mail className="h-5 w-5" />
        </div>
        <div className="min-w-0">
          <h1 className="text-lg font-semibold tracking-tight">urMail.cn</h1>
          <p className="truncate text-xs text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            {tgUsername
              ? t("tg_app.signed_in_as", {
                  username: tgUsername,
                  defaultValue: `Telegram @${tgUsername}`,
                })
              : t("tg_app.subtitle", { defaultValue: "Telegram 邮箱工作台" })}
          </p>
        </div>
      </div>

      {!preview ? (
        <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-4 shadow-sm">
          <h2 className="text-base font-semibold">
            {t("tg_app.bind_title", { defaultValue: "登录您的邮箱账号" })}
          </h2>
          <p className="mt-1 text-xs leading-relaxed text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            {t("tg_app.bind_desc", {
              defaultValue:
                "使用邮箱地址与密码验证身份，确认后将自动签发专用应用密码并绑定至当前 Telegram 会话。",
            })}
          </p>

          <form onSubmit={submitPreview} className="mt-4 space-y-3">
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.email_label", { defaultValue: "邮箱地址" })}
              </label>
              <Input
                type="email"
                inputMode="email"
                autoComplete="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="you@urmail.cn"
                required
                className="h-11 rounded-xl bg-[var(--tg-theme-bg-color,hsl(var(--background)))]"
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                {t("tg_app.password_label", { defaultValue: "邮箱密码" })}
              </label>
              <Input
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="••••••••"
                required
                className="h-11 rounded-xl bg-[var(--tg-theme-bg-color,hsl(var(--background)))]"
              />
            </div>

            {needsTotp && (
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
                  {t("tg_app.totp_label", {
                    defaultValue: "两步验证码 (TOTP)",
                  })}
                </label>
                <Input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  value={totp}
                  onChange={(e) => setTotp(e.target.value)}
                  placeholder="123456"
                  required
                  className="h-11 rounded-xl bg-[var(--tg-theme-bg-color,hsl(var(--background)))]"
                />
              </div>
            )}

            {error && (
              <div className="rounded-xl bg-destructive/10 px-3 py-2 text-xs text-destructive">
                {error}
              </div>
            )}

            <Button
              type="submit"
              disabled={busy}
              className="h-11 w-full rounded-xl font-medium"
              style={{
                backgroundColor:
                  "var(--tg-theme-button-color, hsl(var(--primary)))",
                color:
                  "var(--tg-theme-button-text-color, hsl(var(--primary-foreground)))",
              }}
            >
              {busy
                ? t("tg_app.verifying", { defaultValue: "验证中..." })
                : t("tg_app.preview_bind_btn", {
                    defaultValue: "下一步：预览并确认",
                  })}
            </Button>
          </form>

          <div className="mt-4 flex items-start gap-2 rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.5))] px-3 py-2.5 text-[11px] leading-relaxed text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
            <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
            <span>
              {t("tg_app.bind_security_note", {
                defaultValue:
                  "您的邮箱密码仅用于一次性鉴权，不会以明文保存；随时可在设置中一键解绑并吊销专用凭据。",
              })}
            </span>
          </div>
        </div>
      ) : (
        <div className="rounded-2xl border border-border/60 bg-[var(--tg-theme-section-bg-color,hsl(var(--card)))] p-4 shadow-sm">
          <div className="flex items-center gap-2 text-base font-semibold">
            <CheckCircle2 className="h-5 w-5 text-emerald-500" />
            <h2>
              {t("tg_app.confirm_title", { defaultValue: "确认绑定以下账号" })}
            </h2>
          </div>

          <div className="mt-3 rounded-xl bg-[var(--tg-theme-secondary-bg-color,hsl(var(--muted)/0.5))] p-3.5">
            <div className="text-[11px] text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {preview.kind === "panel"
                ? t("tg_app.confirm_panel_account", {
                    defaultValue: "管理员面板账号",
                  })
                : t("tg_app.confirm_mailbox", { defaultValue: "邮箱账号" })}
            </div>
            <div className="mt-0.5 break-all text-base font-semibold">
              {preview.mailbox_address || preview.email || preview.display_name}
            </div>
            <p className="mt-2 text-xs leading-relaxed text-[var(--tg-theme-hint-color,hsl(var(--muted-foreground)))]">
              {preview.kind === "panel"
                ? t("tg_app.confirm_panel_desc", {
                    defaultValue:
                      "确认后将启用登录审批推送与运维告警；控制面与邮箱身份严格隔离。",
                  })
                : t("tg_app.confirm_desc", {
                    defaultValue:
                      "确认后将接收新邮件推送，并可在 Telegram Mini App 中安全查看、回复与管理此邮箱。",
                  })}
            </p>
          </div>

          {error && (
            <div className="mt-3 rounded-xl bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {error}
            </div>
          )}

          <div className="mt-4 flex gap-2.5">
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              className="h-11 flex-1 rounded-xl"
              onClick={() => {
                setPreview(null);
                setError(null);
              }}
            >
              {t("tg_app.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              type="button"
              disabled={busy}
              className="h-11 flex-1 rounded-xl font-medium"
              style={{
                backgroundColor:
                  "var(--tg-theme-button-color, hsl(var(--primary)))",
                color:
                  "var(--tg-theme-button-text-color, hsl(var(--primary-foreground)))",
              }}
              onClick={handleConfirm}
            >
              {busy
                ? t("tg_app.binding", { defaultValue: "绑定中..." })
                : t("tg_app.confirm_bind_btn", { defaultValue: "确认绑定" })}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
