import { FormEvent, useCallback, useEffect, useState } from "react";
import { Link, Navigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { QRCodeSVG } from "qrcode.react";
import {
  AlertCircle,
  ArrowRight,
  CheckCircle2,
  Globe,
  KeyRound,
  Lock,
  Mail,
  ShieldCheck,
  Sparkles,
} from "lucide-react";
import { ApiRequestError, request } from "@/lib/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

interface SetupStatusResponse {
  initialized: boolean;
}

interface SetupBootstrapResponse {
  initialized?: boolean;
  domain?: string;
  email?: string;
  totp_secret?: string;
  mfa_secret?: string;
  secret?: string;
  otpauth_url?: string;
}

export function SetupPage() {
  const { t } = useTranslation();
  const [statusLoading, setStatusLoading] = useState(true);
  const [initialized, setInitialized] = useState(false);
  const [statusError, setStatusError] = useState<string | null>(null);

  const [setupToken, setSetupToken] = useState("");
  const [domain, setDomain] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [brandName, setBrandName] = useState("");

  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [result, setResult] = useState<SetupBootstrapResponse | null>(null);

  const checkStatus = useCallback(async () => {
    setStatusLoading(true);
    setStatusError(null);
    try {
      const data = await request<SetupStatusResponse>("/api/v1/setup/status", {
        cache: "no-store",
      });
      if (data.initialized) {
        setInitialized(true);
      }
    } catch (err: unknown) {
      if (err instanceof ApiRequestError) {
        setStatusError(
          t(`error.${err.code}`, {
            defaultValue: t("setup.bootstrap.status_error"),
          }),
        );
      } else {
        setStatusError(t("setup.bootstrap.status_error"));
      }
    } finally {
      setStatusLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    void checkStatus();
  }, [checkStatus]);

  if (initialized) {
    return <Navigate to="/login" replace />;
  }

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSubmitError(null);
    setSubmitting(true);
    try {
      const data = await request<SetupBootstrapResponse>(
        "/api/v1/setup/bootstrap",
        {
          method: "POST",
          headers: {
            "X-Setup-Token": setupToken.trim(),
          },
          body: {
            domain: domain.trim(),
            email: email.trim(),
            password,
            brand_name: brandName.trim(),
          },
        },
      );
      setResult(data);
    } catch (err: unknown) {
      if (err instanceof ApiRequestError) {
        setSubmitError(
          t(`error.${err.code}`, {
            defaultValue: t("setup.bootstrap.failed"),
          }),
        );
      } else {
        setSubmitError(t("setup.bootstrap.failed"));
      }
    } finally {
      setSubmitting(false);
    }
  };

  const mfaSecret =
    result?.totp_secret || result?.mfa_secret || result?.secret || "";

  return (
    <main className="min-h-screen bg-background text-foreground flex items-center justify-center p-4">
      <Card className="w-full max-w-lg border-border shadow-lg">
        <CardHeader className="space-y-1.5 text-center">
          <div className="mx-auto mb-2 flex h-12 w-12 items-center justify-center rounded-xl bg-primary text-primary-foreground">
            <ShieldCheck className="h-6 w-6" />
          </div>
          <CardTitle className="text-2xl font-bold">
            {result
              ? t("setup.bootstrap.complete_title")
              : t("setup.bootstrap.title")}
          </CardTitle>
          <CardDescription>
            {result
              ? t("setup.bootstrap.complete_desc")
              : t("setup.bootstrap.subtitle")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          {statusLoading ? (
            <div className="py-8 text-center text-sm text-muted-foreground">
              {t("state.loading")}
            </div>
          ) : statusError ? (
            <div className="space-y-4">
              <div
                role="alert"
                className="flex items-center gap-2 rounded-md bg-destructive/10 p-3 text-sm text-destructive"
              >
                <AlertCircle className="h-4 w-4 shrink-0" />
                <span>{statusError}</span>
              </div>
              <Button
                type="button"
                variant="outline"
                className="w-full"
                onClick={() => void checkStatus()}
              >
                {t("action.retry")}
              </Button>
            </div>
          ) : result ? (
            <div className="space-y-5" data-testid="setup-complete-panel">
              <div className="flex items-start gap-3 rounded-lg border border-border bg-muted/40 p-4">
                <CheckCircle2 className="mt-0.5 h-5 w-5 shrink-0 text-primary" />
                <p className="text-sm text-foreground">
                  {t("setup.bootstrap.mfa_instructions")}
                </p>
              </div>

              {result.otpauth_url && (
                <div className="flex justify-center rounded-lg border border-border bg-card p-4">
                  <QRCodeSVG value={result.otpauth_url} size={160} />
                </div>
              )}

              {mfaSecret && (
                <div className="space-y-1.5">
                  <p className="text-xs font-medium text-muted-foreground">
                    {t("setup.bootstrap.mfa_secret_label")}
                  </p>
                  <code
                    data-testid="setup-totp-secret"
                    className="block w-full break-all rounded-md border border-border bg-muted px-3 py-2 text-center font-mono text-sm tracking-wider text-foreground"
                  >
                    {mfaSecret}
                  </code>
                </div>
              )}

              <Button asChild className="w-full">
                <Link to="/login">
                  {t("setup.bootstrap.go_to_login")}
                  <ArrowRight className="ml-2 h-4 w-4" />
                </Link>
              </Button>
            </div>
          ) : (
            <form onSubmit={handleSubmit} className="space-y-4">
              {submitError && (
                <div
                  role="alert"
                  className="flex items-center gap-2 rounded-md bg-destructive/10 p-3 text-sm text-destructive"
                >
                  <AlertCircle className="h-4 w-4 shrink-0" />
                  <span>{submitError}</span>
                </div>
              )}

              <div className="space-y-2">
                <label
                  htmlFor="setup_token"
                  className="text-sm font-medium leading-none"
                >
                  {t("setup.bootstrap.token_label")}
                </label>
                <div className="relative">
                  <KeyRound className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="setup_token"
                    type="password"
                    className="pl-9"
                    placeholder={t("setup.bootstrap.token_placeholder")}
                    value={setupToken}
                    onChange={(e) => setSetupToken(e.target.value)}
                    required
                  />
                </div>
                <p className="text-xs text-muted-foreground">
                  {t("setup.bootstrap.token_hint")}
                </p>
              </div>

              <div className="space-y-2">
                <label
                  htmlFor="setup_brand"
                  className="text-sm font-medium leading-none"
                >
                  {t("setup.bootstrap.brand_label")}
                </label>
                <div className="relative">
                  <Sparkles className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="setup_brand"
                    type="text"
                    className="pl-9"
                    placeholder={t("setup.bootstrap.brand_placeholder")}
                    value={brandName}
                    onChange={(e) => setBrandName(e.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="space-y-2">
                <label
                  htmlFor="setup_domain"
                  className="text-sm font-medium leading-none"
                >
                  {t("setup.bootstrap.domain_label")}
                </label>
                <div className="relative">
                  <Globe className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="setup_domain"
                    type="text"
                    className="pl-9"
                    placeholder={t("setup.bootstrap.domain_placeholder")}
                    value={domain}
                    onChange={(e) => setDomain(e.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="space-y-2">
                <label
                  htmlFor="setup_email"
                  className="text-sm font-medium leading-none"
                >
                  {t("setup.bootstrap.email_label")}
                </label>
                <div className="relative">
                  <Mail className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="setup_email"
                    type="email"
                    className="pl-9"
                    placeholder={t("setup.bootstrap.email_placeholder")}
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="space-y-2">
                <label
                  htmlFor="setup_password"
                  className="text-sm font-medium leading-none"
                >
                  {t("setup.bootstrap.password_label")}
                </label>
                <div className="relative">
                  <Lock className="absolute left-3 top-3 h-4 w-4 text-muted-foreground" />
                  <Input
                    id="setup_password"
                    type="password"
                    className="pl-9"
                    placeholder={t("setup.bootstrap.password_placeholder")}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    required
                  />
                </div>
              </div>

              <Button type="submit" className="w-full" disabled={submitting}>
                {submitting
                  ? t("setup.bootstrap.submitting")
                  : t("setup.bootstrap.submit")}
                {!submitting && <ArrowRight className="ml-2 h-4 w-4" />}
              </Button>
            </form>
          )}
        </CardContent>
      </Card>
    </main>
  );
}
