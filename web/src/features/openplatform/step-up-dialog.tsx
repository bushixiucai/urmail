import { FormEvent, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AlertTriangle, ShieldCheck } from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

interface StepUpDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title?: string;
  description?: string;
  onVerified: (stepUpToken: string, authMethod: string) => void;
}

export function StepUpDialog({
  open,
  onOpenChange,
  title,
  description,
  onVerified,
}: StepUpDialogProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [loadingStatus, setLoadingStatus] = useState(false);
  const [mfaEnabled, setMfaEnabled] = useState<boolean>(true);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setCode("");
    setPassword("");
    setError(null);
    setLoadingStatus(true);
    request<{ mfa_enabled?: boolean }>("/api/v1/auth/mfa/status", {
      cache: "no-store",
    })
      .then((res) => {
        setMfaEnabled(Boolean(res.mfa_enabled));
      })
      .catch(() => {
        setMfaEnabled(false);
      })
      .finally(() => {
        setLoadingStatus(false);
      });
  }, [open]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      const res = await request<{
        step_up_token: string;
        auth_method: string;
      }>("/api/v1/auth/step-up", {
        method: "POST",
        body: mfaEnabled ? { code: code.trim() } : { password },
      });
      onOpenChange(false);
      onVerified(res.step_up_token, res.auth_method);
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="h-5 w-5 text-primary" />
            <span>
              {title ?? t("page.open_platform.step_up.title")}
            </span>
          </DialogTitle>
          <DialogDescription>
            {description ?? t("page.open_platform.step_up.desc")}
          </DialogDescription>
        </DialogHeader>

        {loadingStatus ? (
          <div className="py-4 text-xs text-muted-foreground">
            {t("state.loading")}
          </div>
        ) : (
          <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4">
            {!mfaEnabled && (
              <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-900 dark:text-amber-200 space-y-1.5">
                <div className="flex items-center gap-1.5 font-semibold">
                  <AlertTriangle className="h-4 w-4 shrink-0 text-amber-600" />
                  <span>
                    {t("page.open_platform.step_up.mfa_not_enabled_title")}
                  </span>
                </div>
                <p>{t("page.open_platform.step_up.mfa_not_enabled_desc")}</p>
                <Link
                  to="/settings/mfa"
                  className="inline-block underline font-medium"
                >
                  {t("page.open_platform.step_up.go_bind_mfa")}
                </Link>
              </div>
            )}

            {mfaEnabled ? (
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.step_up.totp_label")}
                </label>
                <Input
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  placeholder="123456"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  required
                />
              </div>
            ) : (
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.step_up.password_label")}
                </label>
                <Input
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  autoComplete="current-password"
                  required
                />
              </div>
            )}

            {error && (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 p-2.5 text-xs text-destructive">
                {error}
              </div>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={
                  submitting ||
                  (mfaEnabled ? !code.trim() : password.length === 0)
                }
              >
                {t("page.open_platform.step_up.confirm")}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
