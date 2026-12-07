import { FormEvent, useEffect, useState } from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AlertCircle, Building2, Lock, Mail } from "lucide-react";
import { ApiRequestError } from "@/lib/api/client";
import {
  BrandAppearance,
  usePublicBrand,
} from "@/components/brand/public-brand";
import "@/features/webmail-next/theme-vellum.css";
import { applySkinTokensToDocument } from "@/features/webmail-next/theme-tokens";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  createMailboxSession,
  hasMailboxSession,
  setMailboxSession,
} from "./mailbox-api";
import { useMailboxNative } from "./use-mailbox-native";
import { WebmailHelpPage } from "./webmail-help-page";

export function MailboxLoginPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const { native, loaded } = useMailboxNative();
  const brand = usePublicBrand();
  const domainParam = searchParams.get("domain");

  useEffect(() => {
    if (typeof fetch !== "function" || typeof document === "undefined") {
      return;
    }
    let cancelled = false;
    const controller =
      typeof AbortController === "function" ? new AbortController() : null;
    let cleanupTokens: (() => void) | null = null;
    const url = domainParam
      ? `/api/v1/themes/public/login-skin?domain=${encodeURIComponent(domainParam)}`
      : "/api/v1/themes/public/login-skin";

    void fetch(url, {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json" },
      signal: controller?.signal,
    })
      .then(async (res) => {
        if (!res || !res.ok || cancelled) return;
        const data = (await res.json()) as {
          skin?: { theme_type?: string } | null;
          tokens?: unknown;
        } | null;
        if (cancelled || !data || typeof data !== "object") return;
        if (data.skin?.theme_type !== "skin") return;
        cleanupTokens?.();
        cleanupTokens = applySkinTokensToDocument(
          data.tokens,
          "urmail-login-skin-tokens",
        );
      })
      .catch(() => {
        // Ignore 404 / network / abort errors gracefully.
      });

    return () => {
      cancelled = true;
      controller?.abort();
      cleanupTokens?.();
      cleanupTokens = null;
    };
  }, [domainParam]);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [remember, setRemember] = useState(false);
  const [mfaStep, setMfaStep] = useState(false);
  const [mfaCode, setMfaCode] = useState("");
  const [useRecoveryCode, setUseRecoveryCode] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Session-expiry recovery (REVIEW-FE-008): honour ?next= so re-login
  // returns the user to the exact webmail route they were on. Only in-app
  // webmail routes are accepted — never an off-origin or login-loop target.
  const nextParam = searchParams.get("next");
  const baseNext =
    nextParam &&
    nextParam.startsWith("/webmail/") &&
    !nextParam.startsWith("/webmail/login")
      ? nextParam
      : "/webmail/inbox";
  // O1 (#174) brand-link login closed loop: the success hop (and the
  // session-present <Navigate> below) must keep the brand the user opened
  // the link with — merge the current ?brand= into the in-app target while
  // preserving any query parameters the target already carries. The path
  // segment is untouched (same /webmail/ whitelist as REVIEW-FE-008), so
  // this cannot create an off-origin or login-loop redirect; with no brand
  // in play the landing stays exactly the pre-O1 default.
  const brandParam = searchParams.get("brand");
  const [basePath, baseQuery] = baseNext.split("?");
  const mergedQuery = new URLSearchParams(baseQuery ?? "");
  if (brandParam) mergedQuery.set("brand", brandParam);
  const mergedSearch = mergedQuery.toString();
  const next = mergedSearch ? `${basePath}?${mergedSearch}` : basePath;

  if (!loaded) {
    return (
      <>
        <BrandAppearance brand={brand} />
        <div className="min-h-screen flex items-center justify-center text-sm text-muted-foreground">
          {t("state.loading")}
        </div>
      </>
    );
  }

  if (!native) {
    return (
      <main className="mx-auto max-w-lg px-4 py-10">
        <WebmailHelpPage />
      </main>
    );
  }

  if (hasMailboxSession()) {
    return <Navigate to={next} replace />;
  }

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const mfa = mfaStep
        ? useRecoveryCode
          ? { recoveryCode: mfaCode.trim() }
          : { totpCode: mfaCode.trim() }
        : undefined;
      const session = await createMailboxSession(
        email.trim(),
        password,
        remember,
        mfa,
      );
      setMailboxSession(session, remember);
      navigate(next, { replace: true });
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        err.code === "MAILBOX_MFA_REQUIRED"
      ) {
        setMfaStep(true);
        setMfaCode("");
        return;
      }
      if (err instanceof ApiRequestError) {
        setError(
          t(`error.${err.code}`, {
            defaultValue: t("page.webmail.login_failed"),
          }),
        );
      } else {
        setError(t("page.webmail.login_failed"));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="vellum-shell min-h-screen flex items-center justify-center bg-background px-4 py-10">
      <BrandAppearance brand={brand} />
      <Card className="w-full max-w-md">
        <CardHeader className="space-y-1 text-center">
          {/* Deterministic default brand mark (REVIEW pm-brand-batch1-1 ⑥):
              always renders the neutral ink glyph when no tenant logo is
              loaded on this surface — no fetch-dependent fallback. */}
          <div
            aria-hidden
            className="mx-auto mb-2 flex h-12 w-12 items-center justify-center rounded-xl bg-primary font-bold text-xl text-primary-foreground select-none"
          >
            u
          </div>
          <CardTitle>{t("page.webmail.login_title")}</CardTitle>
          <CardDescription>
            {t("page.webmail.independent_identity")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={onSubmit}>
            {error && (
              <p
                role="alert"
                className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm text-destructive"
              >
                <AlertCircle className="h-4 w-4 mt-0.5 shrink-0" />
                {error}
              </p>
            )}
            <div className="space-y-2">
              <label htmlFor="mailbox-email" className="text-sm font-medium">
                {t("page.webmail.field_email")}
              </label>
              <div className="relative">
                <Mail className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  id="mailbox-email"
                  type="email"
                  autoComplete="username"
                  required
                  className="pl-9"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                />
              </div>
            </div>
            <div className="space-y-2">
              <label htmlFor="mailbox-password" className="text-sm font-medium">
                {t("page.webmail.field_password")}
              </label>
              <div className="relative">
                <Lock className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  id="mailbox-password"
                  type="password"
                  autoComplete="current-password"
                  required
                  disabled={mfaStep}
                  className="pl-9"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
              </div>
            </div>
            {mfaStep && (
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <label
                    htmlFor="mailbox-mfa-code"
                    className="text-sm font-medium"
                  >
                    {useRecoveryCode
                      ? t("page.webmail.field_recovery_code", "Recovery code")
                      : t("page.webmail.field_totp_code", "Authenticator code")}
                  </label>
                  <button
                    type="button"
                    onClick={() => {
                      setUseRecoveryCode((v) => !v);
                      setMfaCode("");
                    }}
                    className="text-xs underline text-muted-foreground hover:text-foreground"
                  >
                    {useRecoveryCode
                      ? t("page.webmail.use_totp", "Use authenticator app")
                      : t("page.webmail.use_recovery", "Use a recovery code")}
                  </button>
                </div>
                <Input
                  id="mailbox-mfa-code"
                  data-testid="input-mailbox-mfa-code"
                  type="text"
                  autoFocus
                  required
                  value={mfaCode}
                  onChange={(e) => setMfaCode(e.target.value)}
                  placeholder={useRecoveryCode ? "xxxxxx-xxxxxx" : "123456"}
                  className="tabular-nums"
                />
              </div>
            )}

            <div className="flex items-center space-x-2">
              <input
                id="mailbox-remember"
                type="checkbox"
                checked={remember}
                onChange={(e) => setRemember(e.target.checked)}
                className="h-4 w-4 rounded border-input text-primary accent-[var(--primary)] focus:ring-ring"
              />
              <label
                htmlFor="mailbox-remember"
                className="text-sm font-medium leading-none cursor-pointer text-muted-foreground select-none"
              >
                {t("login.remember_me", { defaultValue: "记住登录状态" })}
              </label>
            </div>

            <Button type="submit" className="w-full" disabled={busy}>
              {busy ? t("state.loading") : t("page.webmail.login_submit")}
            </Button>
            <div className="pt-2 border-t space-y-2 text-center text-sm">
              <a
                href="/console/login"
                className="inline-flex items-center justify-center gap-1.5 font-medium text-primary hover:underline"
              >
                <Building2 className="h-4 w-4" />
                {t("page.webmail.switch_to_admin", {
                  defaultValue: "企业管理后台登录",
                })}
              </a>
              <p className="text-center text-xs text-muted-foreground">
                <Link to="/webmail/help" className="underline">
                  {t("page.webmail.help_title")}
                </Link>
              </p>
            </div>
          </form>
        </CardContent>
      </Card>
    </main>
  );
}
