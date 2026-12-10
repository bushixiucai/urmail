import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import {
  useState,
  useEffect,
  useRef,
  FormEvent,
  type CSSProperties,
} from "react";
import { monitoringTarget } from "@/features/dashboard/monitoring-target";
import { usePublicStatus } from "./public-status";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Mail,
  Lock,
  AlertCircle,
  ArrowRight,
  Info,
  Send,
  ShieldAlert,
} from "lucide-react";
import { useAuth, User, TenantInfo, AdminAccess } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { ApiRequestError, clearAuth, request } from "@/lib/api/client";
import {
  clearMailboxSession,
  hasMailboxSession,
  setMailboxSession,
} from "@/features/webmail/mailbox-api";
import { purgeClientSessionCaches } from "@/lib/query-client";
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
  token?: string;
  admin_token?: string;
  csrf_token?: string;
  mailbox_token?: string;
  address?: string;
  expires_at?: string;
  user: User;
  tenants?: TenantInfo[];
  is_admin: boolean;
  admin?: AdminAccess | null;
  current_tenant_id?: number | null;
  mfa_required?: boolean;
  mfa_challenge_required?: boolean;
  mfa_setup_required?: boolean;
  mfa_token?: string;
  push_approval_available?: boolean;
  needs_mailbox_binding?: boolean;
}

interface PushChallengeStartResponse {
  challenge_id: string;
  expires_at: string;
}

type PushPollResponse =
  | { status: "pending" | "denied" | "expired" }
  | ({ status: "approved" } & LoginResponse);

interface PublicLoginBackground {
  type?: "solid" | "gradient" | "image" | "none";
  value?: string;
  color?: string;
  gradient?: string;
  image_url?: string;
}

interface PublicLoginIdentity {
  site_name?: string;
  logo_url?: string;
  primary_color_light?: string;
  primary_color_dark?: string;
}

interface LoginSkinResponse {
  login_background?: PublicLoginBackground | string | null;
  login_tagline?: Record<string, string> | string | null;
  primary_color?: string | null;
  identity?: PublicLoginIdentity | null;
}

function resolveLoginTagline(
  raw: LoginSkinResponse["login_tagline"],
  language?: string,
): string | null {
  if (typeof raw === "string") {
    return raw.trim() || null;
  }
  if (raw && typeof raw === "object" && !Array.isArray(raw)) {
    const candidates = [language, "zh-CN", "en"].filter((k): k is string =>
      Boolean(k),
    );
    for (const key of candidates) {
      const val = raw[key];
      if (typeof val === "string" && val.trim()) {
        return val.trim();
      }
    }
    for (const val of Object.values(raw)) {
      if (typeof val === "string" && val.trim()) {
        return val.trim();
      }
    }
  }
  return null;
}

const SAFE_HEX_COLOR_RE = /^#[0-9a-fA-F]{3,8}$/;
const UNSAFE_CSS_VALUE_RE = /[{};<>]|(?:url|expression|@import)\s*\(/i;

function isSafeCssColorOrGradient(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > 256) return false;
  return !UNSAFE_CSS_VALUE_RE.test(trimmed);
}

function isSafeSameOriginImageUrl(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const trimmed = value.trim();
  return (
    trimmed.startsWith("/") &&
    !trimmed.startsWith("//") &&
    !/[\r\n"'()<>\\]/.test(trimmed)
  );
}

function isSafeNext(next: string | null): next is string {
  if (!next || next.startsWith("//")) return false;
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(next)) return false;
  return (
    next === "/console" ||
    next.startsWith("/console/") ||
    next === "/workspace" ||
    next.startsWith("/workspace/") ||
    next === "/webmail/oauth/authorize" ||
    next.startsWith("/webmail/oauth/authorize?") ||
    next.startsWith("/webmail/oauth/authorize/")
  );
}

/**
 * Unified /login page for both regular members and administrators.
 * W-15: Never loads external theme CSS/JS; renders only core built-in site
 * identity (name, logo, favicon, primary color, tagline).
 */
export function LoginPage() {
  const navigate = useNavigate();
  const publicStatus = usePublicStatus();
  const brand = usePublicBrand();
  const { t, i18n } = useTranslation();
  const { login } = useAuth();
  const { setLocale } = useI18nLocale();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [remember, setRemember] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [consoleGateNotice, setConsoleGateNotice] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [mfaToken, setMfaToken] = useState<string | null>(null);
  const [mfaCode, setMfaCode] = useState("");
  const [mfaSetupPrompt, setMfaSetupPrompt] = useState(false);
  const [pushApprovalAvailable, setPushApprovalAvailable] = useState(false);
  const [pushChallengeId, setPushChallengeId] = useState<string | null>(null);
  const [pushSecondsLeft, setPushSecondsLeft] = useState(0);
  const [pushStarting, setPushStarting] = useState(false);
  const [loginSkin, setLoginSkin] = useState<LoginSkinResponse | null>(null);
  const finishLoginRef = useRef<(data: LoginResponse) => void>(() => {});

  const [params] = useSearchParams();
  const isSafeMode = params.get("safe_mode") === "1";

  useEffect(() => {
    if (typeof document === "undefined") return;
    document
      .querySelectorAll('link[data-urmail-ext-css="1"]')
      .forEach((el) => el.remove());
    if (isSafeMode) {
      document.getElementById("urmail-theme-tokens")?.remove();
      document.documentElement.removeAttribute("data-urmail-skin");
      document
        .querySelectorAll('link[data-urmail-theme-css="1"]')
        .forEach((el) => el.remove());
    }
  }, [isSafeMode]);

  useEffect(() => {
    if (isSafeMode || typeof fetch !== "function") return;
    let cancelled = false;
    void fetch("/api/v1/themes/public/login-skin", {
      method: "GET",
      credentials: "include",
    })
      .then(async (res) => {
        if (!res || !res.ok || cancelled) return;
        const data = (await res.json()) as LoginSkinResponse | null;
        if (!cancelled && data && typeof data === "object") {
          setLoginSkin(data);
        }
      })
      .catch(() => {
        // Gracefully ignore 404/network errors on public login skin
      });
    return () => {
      cancelled = true;
    };
  }, [isSafeMode]);

  useEffect(() => {
    if (typeof document !== "undefined") {
      const name = isSafeMode
        ? "urMail"
        : loginSkin?.identity?.site_name?.trim() ||
          brand?.name?.trim() ||
          t("workspace.context.brand_default");
      if (name) {
        document.title = name;
      }
    }
  }, [brand?.name, isSafeMode, loginSkin?.identity?.site_name, t]);

  const persistSession = (data: LoginResponse) => {
    clearMailboxSession({ silent: true });
    clearAuth({ keepMailbox: false });
    purgeClientSessionCaches();

    const tenants = data.tenants ?? [];
    const isAdminUser = Boolean(
      data.is_admin || data.admin?.is_super_admin || data.admin_token,
    );
    const isLegacyAdminLogin =
      !data.mailbox_token && !data.address && Boolean(data.token);
    if (isAdminUser || isLegacyAdminLogin) {
      const adminToken = data.admin_token || data.token || "";
      login(
        adminToken,
        data.csrf_token ?? "",
        data.user,
        tenants,
        Boolean(data.is_admin || data.admin?.is_super_admin),
        data.current_tenant_id,
        remember,
        data.admin ?? null,
      );
    }

    const isLegacyMailboxLogin = !isAdminUser && Boolean(data.token);
    if (
      Boolean(data.mailbox_token) ||
      Boolean(data.address) ||
      isLegacyMailboxLogin
    ) {
      const mbToken =
        data.mailbox_token || (isAdminUser ? "" : data.token) || "";
      const mbAddress = data.address || data.user?.email;
      if (mbAddress && (mbToken || Boolean(data.address))) {
        setMailboxSession(
          {
            token: mbToken,
            address: mbAddress,
            expires_at: data.expires_at ?? "",
          },
          remember,
        );
      }
    }
    setLocale(data.user?.locale || "zh-CN");
  };

  const finishLogin = async (data: LoginResponse) => {
    persistSession(data);

    if (data.mfa_setup_required) {
      setMfaSetupPrompt(true);
      return;
    }

    if (params.has("returnTo")) {
      navigate(monitoringTarget(params.get("returnTo")), {
        replace: true,
        state: { dashboardLogin: true },
      });
      return;
    }

    const isAdminUser = Boolean(
      data.is_admin || data.admin?.is_super_admin || data.admin_token,
    );
    const nextParam = params.get("next");
    if (isSafeNext(nextParam)) {
      if (nextParam === "/console" || nextParam.startsWith("/console/")) {
        if (isAdminUser) {
          navigate(nextParam, { replace: true });
          return;
        }
      } else {
        navigate(nextParam, { replace: true });
        return;
      }
    }

    if (isAdminUser) {
      if (!hasMailboxSession()) {
        navigate("/console", { replace: true });
        return;
      }
      try {
        const res = await request<{
          domains?: Array<{ id: number; lifecycle_state?: string }>;
        }>("/api/v1/domains?page_size=5", { cache: "no-store" });
        if (Array.isArray(res.domains)) {
          const pending = res.domains.filter((d) =>
            ["pending_dns", "configuring", "attention"].includes(
              d.lifecycle_state ?? "",
            ),
          );
          if (res.domains.length === 0) {
            navigate("/console", { replace: true });
            return;
          }
          if (pending.length === 1) {
            navigate(`/console/domains/${pending[0].id}`, { replace: true });
            return;
          }
          if (pending.length > 1) {
            navigate("/console/domains", { replace: true });
            return;
          }
        }
      } catch {
        // Fall through to /workspace on transient check failure
      }
    }

    navigate("/workspace", { replace: true });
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
            setError(t("login.push_approval_denied"));
          } else if (res.status === "expired") {
            setPushChallengeId(null);
            setPushSecondsLeft(0);
            setError(t("login.push_approval_expired"));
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

  const handleStartPushApproval = async () => {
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
            defaultValue: t("login.push_approval_failed"),
          }),
        );
      } else {
        setError(t("login.push_approval_failed"));
      }
    } finally {
      setPushStarting(false);
    }
  };

  const authenticate = async (): Promise<LoginResponse> => {
    try {
      return await request<LoginResponse>("/api/v1/auth/unified-login", {
        method: "POST",
        body: { email, password },
      });
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        (err.status === 404 || err.status === 405 || err.status === 501)
      ) {
        return await request<LoginResponse>("/api/v1/auth/login", {
          method: "POST",
          body: { email, password },
        });
      }
      throw err;
    }
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setConsoleGateNotice(false);
    setIsLoading(true);

    try {
      const data = await authenticate();

      if (
        (data.mfa_required || data.mfa_challenge_required) &&
        data.mfa_token
      ) {
        setMfaToken(data.mfa_token);
        setPushApprovalAvailable(Boolean(data.push_approval_available));
        setPushChallengeId(null);
        setPushSecondsLeft(0);
        return;
      }

      await finishLogin(data);
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        err.code === "FEATURE_UNAVAILABLE"
      ) {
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
      await finishLogin(data);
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

  const shellStyle: CSSProperties = {};
  if (!isSafeMode) {
    const bg = loginSkin?.login_background;
    if (typeof bg === "string") {
      if (isSafeCssColorOrGradient(bg)) {
        shellStyle.background = bg.trim();
      }
    } else if (bg && typeof bg === "object") {
      if (bg.type === "solid") {
        const val = bg.value ?? bg.color;
        if (isSafeCssColorOrGradient(val)) {
          shellStyle.backgroundColor = val.trim();
        }
      } else if (bg.type === "gradient") {
        const val = bg.value ?? bg.gradient;
        if (isSafeCssColorOrGradient(val)) {
          shellStyle.backgroundImage = val.trim();
        }
      } else if (bg.type === "image") {
        const val = bg.value ?? bg.image_url;
        if (isSafeSameOriginImageUrl(val)) {
          shellStyle.backgroundImage = `url("${val.trim()}")`;
          shellStyle.backgroundSize = "cover";
          shellStyle.backgroundPosition = "center";
        }
      }
    }
    const isDarkMode =
      typeof document !== "undefined" &&
      document.documentElement.classList.contains("dark");
    const rawPrimary = isDarkMode
      ? loginSkin?.identity?.primary_color_dark ||
        loginSkin?.identity?.primary_color_light ||
        loginSkin?.primary_color
      : loginSkin?.identity?.primary_color_light ||
        loginSkin?.identity?.primary_color_dark ||
        loginSkin?.primary_color;
    const skinPrimary = typeof rawPrimary === "string" ? rawPrimary.trim() : "";
    if (skinPrimary && SAFE_HEX_COLOR_RE.test(skinPrimary)) {
      (shellStyle as Record<string, string>)["--brand-primary"] = skinPrimary;
      (shellStyle as Record<string, string>)["--primary"] = skinPrimary;
    }
  }
  const loginTagline = isSafeMode
    ? t("login.subtitle")
    : resolveLoginTagline(loginSkin?.login_tagline, i18n?.language) ||
      t("login.subtitle");
  const effectiveSiteName = isSafeMode
    ? "urMail"
    : loginSkin?.identity?.site_name?.trim() || brand?.name?.trim() || "urMail";
  const effectiveLogoUrl = isSafeMode
    ? null
    : safeBrandURL(loginSkin?.identity?.logo_url) ||
      safeBrandURL(brand?.logo_url);

  return (
    <div
      style={shellStyle}
      data-safe-mode={isSafeMode ? "1" : undefined}
      data-um-login-shell={isSafeMode ? undefined : ""}
      className={`${isSafeMode ? "" : "um-shell "}min-h-screen bg-background text-foreground flex items-center justify-center p-4`}
    >
      {!isSafeMode && <BrandAppearance brand={brand} />}
      <Card className="w-full max-w-md shadow-lg border-border">
        <CardHeader className="space-y-1 text-center">
          {effectiveLogoUrl ? (
            <img
              src={effectiveLogoUrl}
              alt={effectiveSiteName}
              className="mx-auto mb-2 h-12 max-w-full object-contain"
            />
          ) : (
            <div className="h-12 w-12 rounded-xl bg-primary text-primary-foreground mx-auto flex items-center justify-center font-bold text-xl mb-2">
              {effectiveSiteName.charAt(0) || "U"}
            </div>
          )}
          <CardTitle className="text-2xl font-bold">
            {effectiveSiteName}
          </CardTitle>
          <CardDescription>{loginTagline}</CardDescription>
        </CardHeader>
        <CardContent>
          {isSafeMode && (
            <div
              role="status"
              data-testid="login-safe-mode-banner"
              className="mb-3 rounded-md border border-border bg-muted/60 px-3 py-2 text-xs text-muted-foreground flex items-start gap-2"
            >
              <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>{t("login.safe_mode_notice")}</span>
            </div>
          )}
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
                  to="/workspace"
                  className="inline-flex items-center justify-center gap-1.5 font-medium text-primary hover:underline"
                >
                  <Mail className="h-4 w-4" />
                  {t("login.switch_to_webmail")}
                </Link>
              </p>
            </div>
          )}
          {mfaSetupPrompt ? (
            <div className="space-y-4" data-testid="mfa-setup-prompt">
              <div className="rounded-lg border border-border bg-muted/40 p-4 space-y-2">
                <div className="flex items-center gap-2 font-medium text-sm">
                  <ShieldAlert className="h-4 w-4 text-primary shrink-0" />
                  <span>{t("login.mfa_setup_title")}</span>
                </div>
                <p className="text-xs text-muted-foreground leading-relaxed">
                  {t("login.mfa_setup_desc")}
                </p>
              </div>
              <div className="flex flex-col gap-2">
                <Button
                  type="button"
                  className="w-full"
                  onClick={() => navigate("/workspace", { replace: true })}
                >
                  {t("login.mfa_setup_workspace_cta")}
                  <ArrowRight className="h-4 w-4 ml-2" />
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  className="w-full"
                  onClick={() =>
                    navigate("/console/account", { replace: true })
                  }
                >
                  {t("login.mfa_setup_console_cta")}
                </Button>
              </div>
            </div>
          ) : mfaToken ? (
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
              {pushApprovalAvailable && (
                <div className="rounded-md border border-border bg-muted/30 p-3 space-y-2">
                  <Button
                    type="button"
                    variant="outline"
                    className="w-full"
                    disabled={
                      isLoading || pushStarting || Boolean(pushChallengeId)
                    }
                    onClick={() => void handleStartPushApproval()}
                  >
                    <Send className="h-4 w-4 mr-2" />
                    {pushChallengeId
                      ? t("login.push_approval_waiting", {
                          seconds: pushSecondsLeft,
                        })
                      : t("login.push_approval_button")}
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
                    setPushApprovalAvailable(false);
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
                  {t("login.remember_me")}
                </label>
              </div>

              <Button type="submit" className="w-full" disabled={isLoading}>
                {isLoading ? t("login.signing_in") : t("login.submit")}
                {!isLoading && <ArrowRight className="h-4 w-4 ml-2" />}
              </Button>
              <p className="text-xs text-muted-foreground text-center">
                {t("login.password_reset_admin_hint")}
              </p>
            </form>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
