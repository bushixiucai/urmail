import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { useState, useEffect, useRef, FormEvent } from "react";
import { monitoringTarget } from "@/features/dashboard/monitoring-target";
import { usePublicStatus } from "./public-status";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Mail, Lock, AlertCircle, ArrowRight, Info, Send } from "lucide-react";
import { useAuth, User, TenantInfo, AdminAccess } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { ApiRequestError, request } from "@/lib/api/client";
import "@/features/webmail-next/theme-vellum.css";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

interface LoginResponse {
  token: string;
  csrf_token: string;
  user: User;
  tenants: TenantInfo[];
  is_admin: boolean;
  admin?: AdminAccess | null;
  current_tenant_id?: number | null;
  mfa_required?: boolean;
  mfa_token?: string;
  telegram_push_available?: boolean;
}

interface PushChallengeStartResponse {
  challenge_id: string;
  expires_at: string;
}

type PushPollResponse =
  | { status: "pending" | "denied" | "expired" }
  | ({ status: "approved" } & LoginResponse);

export function LoginPage() {
  const navigate = useNavigate();
  const publicStatus = usePublicStatus();
  const brand = usePublicBrand();
  const { t } = useTranslation();
  const { login } = useAuth();
  const { setLocale } = useI18nLocale();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [remember, setRemember] = useState(true);
  const [error, setError] = useState<string | null>(null);
  // slice-1 platform gate (QA qa-def-console-gate): /auth/login answers 503
  // FEATURE_UNAVAILABLE before credential checks when the console door is
  // intentionally closed — a status notice, not a credential failure.
  const [consoleGateNotice, setConsoleGateNotice] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  // Second MFA login leg: set once the first leg returns mfa_required.
  const [mfaToken, setMfaToken] = useState<string | null>(null);
  const [mfaCode, setMfaCode] = useState("");
  const [telegramPushAvailable, setTelegramPushAvailable] = useState(false);
  const [pushChallengeId, setPushChallengeId] = useState<string | null>(null);
  const [pushSecondsLeft, setPushSecondsLeft] = useState(0);
  const [pushStarting, setPushStarting] = useState(false);
  const finishLoginRef = useRef<(data: LoginResponse) => void>(() => {});

  const [params] = useSearchParams();
  const finishLogin = (data: LoginResponse) => {
    login(
      data.token,
      data.csrf_token,
      data.user,
      data.tenants,
      data.is_admin,
      data.current_tenant_id,
      remember,
      data.admin ?? null,
    );
    setLocale(data.user.locale || "zh-CN");
    if (params.has("returnTo")) {
      navigate(monitoringTarget(params.get("returnTo")), {
        replace: true,
        state: { dashboardLogin: true },
      });
    } else {
      navigate("/console");
    }
  };
  finishLoginRef.current = finishLogin;

  useEffect(() => {
    if (!pushChallengeId) return;
    let cancelled = false;

    const countdownId = window.setInterval(() => {
      setPushSecondsLeft((prev) => (prev > 0 ? prev - 1 : 0));
    }, 1000);

    const pollId = window.setInterval(() => {
      void (async () => {
        try {
          const res = await request<PushPollResponse>(
            `/api/v1/auth/mfa/push/${encodeURIComponent(pushChallengeId)}`,
            { cache: "no-store" },
          );
          if (cancelled) return;
          if (res.status === "approved") {
            setPushChallengeId(null);
            setPushSecondsLeft(0);
            finishLoginRef.current(res);
          } else if (res.status === "denied") {
            setPushChallengeId(null);
            setPushSecondsLeft(0);
            setError(t("login.telegram_push_denied"));
          } else if (res.status === "expired") {
            setPushChallengeId(null);
            setPushSecondsLeft(0);
            setError(t("login.telegram_push_expired"));
          }
        } catch {
          // Ignore transient poll errors; next tick or countdown will resolve.
        }
      })();
    }, 1500);

    return () => {
      cancelled = true;
      window.clearInterval(countdownId);
      window.clearInterval(pollId);
    };
  }, [pushChallengeId, t]);

  const handleStartTelegramPush = async () => {
    if (!mfaToken) return;
    setError(null);
    setPushStarting(true);
    try {
      const res = await request<PushChallengeStartResponse>(
        "/api/v1/auth/mfa/push/start",
        {
          method: "POST",
          body: { mfa_token: mfaToken },
        },
      );
      setPushChallengeId(res.challenge_id);
      setPushSecondsLeft(60);
    } catch (err: unknown) {
      if (err instanceof ApiRequestError) {
        setError(
          t(`error.${err.code}`, {
            defaultValue: t("login.telegram_push_failed"),
          }),
        );
      } else {
        setError(t("login.telegram_push_failed"));
      }
    } finally {
      setPushStarting(false);
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setConsoleGateNotice(false);
    setIsLoading(true);

    try {
      const data = await request<LoginResponse>("/api/v1/auth/login", {
        method: "POST",
        body: { email, password },
      });

      if (data.mfa_required && data.mfa_token) {
        setMfaToken(data.mfa_token);
        setTelegramPushAvailable(Boolean(data.telegram_push_available));
        setPushChallengeId(null);
        setPushSecondsLeft(0);
        return;
      }

      finishLogin(data);
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        err.code === "FEATURE_UNAVAILABLE"
      ) {
        // Console door closed by the slice-1 gate (fail-closed by design).
        setConsoleGateNotice(true);
      } else if (err instanceof ApiRequestError) {
        setError(
          t(`error.${err.code}`, { defaultValue: t("error.LOGIN_FAILED") }),
        );
      } else {
        setError(t("error.LOGIN_FAILED"));
      }
    } finally {
      setIsLoading(false);
    }
  };

  const handleMfaVerify = async (e: FormEvent) => {
    e.preventDefault();
    if (!mfaToken) return;
    setError(null);
    setIsLoading(true);

    try {
      const data = await request<LoginResponse>("/api/v1/auth/mfa/verify", {
        method: "POST",
        body: { mfa_token: mfaToken, code: mfaCode },
      });
      finishLogin(data);
    } catch (err: unknown) {
      if (err instanceof ApiRequestError) {
        setError(
          t("error." + err.code, {
            defaultValue: t("auth.mfa_invalid_code"),
          }),
        );
      } else {
        setError(t("auth.mfa_invalid_code"));
      }
    } finally {
      setIsLoading(false);
    }
  };

  return (
    <div className="vellum-shell min-h-screen bg-background flex items-center justify-center p-4">
      <BrandAppearance brand={brand} />
      <Card className="w-full max-w-md shadow-lg border-muted">
        <CardHeader className="space-y-1 text-center">
          {safeBrandURL(brand?.logo_url) ? (
            <img
              src={safeBrandURL(brand?.logo_url)}
              alt={brand?.name ?? ""}
              className="mx-auto mb-2 h-12 max-w-full object-contain"
            />
          ) : (
            <div className="h-12 w-12 rounded-xl bg-primary text-primary-foreground mx-auto flex items-center justify-center font-bold text-xl mb-2">
              {brand?.name?.charAt(0) ?? "U"}
            </div>
          )}
          <CardTitle className="text-2xl font-bold">
            {brand?.name ?? "urMail"}
          </CardTitle>
          <CardDescription>{t("login.subtitle")}</CardDescription>
        </CardHeader>
        <CardContent>
          {publicStatus.quarantined && (
            <p
              role="alert"
              className="mb-3 border border-destructive/30 rounded-md p-3 bg-destructive/10 text-destructive text-sm"
            >
              {t("restore.quarantine_banner")}
            </p>
          )}
          {consoleGateNotice && (
            <div
              role="alert"
              data-testid="console-gate-notice"
              className="mb-4 rounded-md border border-border bg-muted/60 px-3 py-2.5 text-sm"
            >
              <p className="flex items-start gap-2">
                <Info className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                <span>{t("login.console_gate_notice")}</span>
              </p>
              <p className="mt-2">
                <Link
                  to="/webmail/login"
                  className="inline-flex items-center justify-center gap-1.5 font-medium text-primary hover:underline"
                >
                  <Mail className="h-4 w-4" />
                  {t("login.switch_to_webmail")}
                </Link>
              </p>
            </div>
          )}
          {mfaToken ? (
            <form onSubmit={handleMfaVerify} className="space-y-4">
              {error && (
                <div className="p-3 text-sm bg-destructive/10 text-destructive rounded-md flex items-center gap-2">
                  <AlertCircle className="h-4 w-4 shrink-0" />
                  <span>{error}</span>
                </div>
              )}
              <div className="space-y-2">
                <label
                  className="text-sm font-medium leading-none"
                  htmlFor="mfa_code"
                >
                  {t("login.mfa_code_label")}
                </label>
                <Input
                  id="mfa_code"
                  autoComplete="one-time-code"
                  placeholder="123456"
                  value={mfaCode}
                  onChange={(e) => setMfaCode(e.target.value)}
                  required
                  autoFocus
                />
                <p className="text-xs text-muted-foreground">
                  {t("login.mfa_code_hint")}
                </p>
              </div>
              {telegramPushAvailable && (
                <div className="rounded-md border bg-muted/30 p-3 space-y-2">
                  <Button
                    type="button"
                    variant="outline"
                    className="w-full"
                    disabled={
                      isLoading || pushStarting || Boolean(pushChallengeId)
                    }
                    onClick={() => void handleStartTelegramPush()}
                  >
                    <Send className="h-4 w-4 mr-2" />
                    {pushChallengeId
                      ? t("login.telegram_push_waiting", {
                          seconds: pushSecondsLeft,
                        })
                      : t("login.telegram_push_button")}
                  </Button>
                </div>
              )}
              <div className="flex gap-2">
                <Button
                  type="button"
                  variant="outline"
                  className="flex-1"
                  disabled={isLoading}
                  onClick={() => {
                    setMfaToken(null);
                    setMfaCode("");
                    setTelegramPushAvailable(false);
                    setPushChallengeId(null);
                    setPushSecondsLeft(0);
                    setError(null);
                  }}
                >
                  {t("action.back", { defaultValue: "返回" })}
                </Button>
                <Button type="submit" className="flex-1" disabled={isLoading}>
                  {isLoading ? t("state.loading") : t("login.mfa_verify")}
                </Button>
              </div>
            </form>
          ) : (
            <form onSubmit={handleSubmit} className="space-y-4">
              {error && (
                <div className="p-3 text-sm bg-destructive/10 text-destructive rounded-md flex items-center gap-2">
                  <AlertCircle className="h-4 w-4 shrink-0" />
                  <span>{error}</span>
                </div>
              )}

              <div className="space-y-2">
                <label
                  className="text-sm font-medium leading-none"
                  htmlFor="email"
                >
                  {t("login.email_label")}
                </label>
                <div className="relative">
                  <Mail className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="email"
                    type="email"
                    placeholder="admin@example.com"
                    className="pl-9"
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <label
                    className="text-sm font-medium leading-none"
                    htmlFor="password"
                  >
                    {t("login.password_label")}
                  </label>
                </div>
                <div className="relative">
                  <Lock className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="password"
                    type="password"
                    placeholder="••••••••"
                    className="pl-9"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="flex items-center space-x-2">
                <input
                  id="remember"
                  type="checkbox"
                  checked={remember}
                  onChange={(e) => setRemember(e.target.checked)}
                  className="h-4 w-4 rounded border-input text-primary accent-[var(--primary)] focus:ring-ring"
                />
                <label
                  htmlFor="remember"
                  className="text-sm font-medium leading-none cursor-pointer text-muted-foreground select-none"
                >
                  {t("login.remember_me", { defaultValue: "记住登录状态" })}
                </label>
              </div>

              <Button type="submit" className="w-full" disabled={isLoading}>
                {isLoading ? t("login.signing_in") : t("login.submit")}
                {!isLoading && <ArrowRight className="h-4 w-4 ml-2" />}
              </Button>
              <p className="text-xs text-muted-foreground text-center">
                {t("login.password_reset_admin_hint", {
                  defaultValue: "忘记密码？请联系租户或平台管理员协助重置。",
                })}
              </p>
            </form>
          )}

          <div className="mt-4 pt-4 border-t space-y-2 text-center text-sm">
            <Link
              to="/webmail/login"
              className="inline-flex items-center justify-center gap-1.5 font-medium text-primary hover:underline"
            >
              <Mail className="h-4 w-4" />
              {t("login.switch_to_webmail", { defaultValue: "员工邮箱登录" })}
            </Link>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
