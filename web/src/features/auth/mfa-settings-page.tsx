import { validNewPassword } from "@/lib/password-policy";
import { useCallback, useEffect, useState, FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { QRCodeSVG } from "qrcode.react";
import {
  AlertCircle,
  CheckCircle2,
  Copy,
  Download,
  ExternalLink,
  Laptop,
  Send,
  ShieldCheck,
  KeyRound,
} from "lucide-react";
import { ApiRequestError, getApiErrorKey, request } from "@/lib/api/client";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

interface MFASetupResponse {
  secret: string;
  otpauth_url: string;
  mfa_enabled: boolean;
}

interface MFAEnableResponse {
  status: string;
  mfa_enabled: boolean;
  recovery_codes: string[];
}

interface MFADisableResponse {
  status: string;
  mfa_enabled: boolean;
}

interface WorkspaceAppSummary {
  id?: string;
  plugin_id?: string;
  enabled?: boolean;
  connected?: boolean;
  added_to_workspace?: boolean;
  provides?: string[];
  manifest?: { provides?: string[] };
}

function hasApprovalChannelCapability(app: WorkspaceAppSummary): boolean {
  const provides = app.provides ?? app.manifest?.provides ?? [];
  return provides.includes("approval.channel@1");
}

function extractWorkspaceApps(res: unknown): WorkspaceAppSummary[] {
  if (Array.isArray(res)) {
    return res as WorkspaceAppSummary[];
  }
  if (res && typeof res === "object") {
    const obj = res as {
      apps?: WorkspaceAppSummary[];
      plugins?: WorkspaceAppSummary[];
      items?: WorkspaceAppSummary[];
    };
    return obj.apps ?? obj.plugins ?? obj.items ?? [];
  }
  return [];
}

export type AccountSecuritySection = "password" | "mfa" | "sessions" | "all";

/**
 * MFA (TOTP), Telegram alerts, password change, and active session management.
 */
export function MfaSettingsPage({
  section = "all",
}: {
  section?: AccountSecuritySection;
} = {}) {
  const { t } = useTranslation();
  const [secret, setSecret] = useState<string | null>(null);
  const [otpauthUrl, setOtpauthUrl] = useState<string | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [code, setCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [isLoading, setIsLoading] = useState(false);
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [passwordStatus, setPasswordStatus] = useState<{
    type: "error" | "success";
    text: string;
  } | null>(null);
  const [sessions, setSessions] = useState<
    { id: string; user_agent: string; current: boolean }[]
  >([]);

  // Approval channel plugin state
  const [tgLoading, setTgLoading] = useState(false);
  const [tgPluginActive, setTgPluginActive] = useState(false);
  const [tgPluginConnected, setTgPluginConnected] = useState(false);
  const [tgPluginId, setTgPluginId] = useState<string>("");
  const showMfa = section === "all" || section === "mfa";

  const loadTelegramPluginStatus = useCallback(async () => {
    setTgLoading(true);
    try {
      try {
        const appsRes = await request<unknown>(
          "/api/v1/mailbox/workspace/apps",
          {
            cache: "no-store",
          },
        );
        const found = extractWorkspaceApps(appsRes).find((a) =>
          hasApprovalChannelCapability(a),
        );
        if (found && found.enabled !== false) {
          setTgPluginActive(true);
          setTgPluginId(found.plugin_id ?? found.id ?? "");
          setTgPluginConnected(
            Boolean(found.connected || found.added_to_workspace),
          );
          return;
        }
      } catch {
        // Fallback to open platform plugins endpoint for console-only sessions
      }
      try {
        const pluginsRes = await request<{
          plugins?: Array<{
            id?: string;
            plugin_id?: string;
            status?: string;
            enabled?: boolean;
            provides?: string[];
            manifest?: { provides?: string[] };
          }>;
        }>("/api/open/v1/plugins", { cache: "no-store" });
        const found = (pluginsRes.plugins ?? []).find((p) =>
          hasApprovalChannelCapability(p),
        );
        const isActive = Boolean(
          found &&
          (found.enabled === true ||
            found.status === "running" ||
            found.status === "active" ||
            found.status === "enabled"),
        );
        setTgPluginActive(isActive);
        setTgPluginId(found ? (found.id ?? found.plugin_id ?? "") : "");
        setTgPluginConnected(false);
      } catch {
        setTgPluginActive(false);
        setTgPluginId("");
        setTgPluginConnected(false);
      }
    } finally {
      setTgLoading(false);
    }
  }, []);

  const loadSessions = () => {
    request<{
      sessions: { id: string; user_agent: string; current: boolean }[];
    }>("/api/v1/auth/sessions")
      .then((data) => setSessions(data.sessions ?? []))
      .catch(() => {});
  };

  useEffect(() => {
    request<{ mfa_enabled: boolean; pending: boolean }>(
      "/api/v1/auth/mfa/status",
    )
      .then((data) => setEnabled(data.mfa_enabled))
      .catch(() => {});
    loadSessions();
    if (showMfa) {
      void loadTelegramPluginStatus();
    }
  }, [showMfa, loadTelegramPluginStatus]);

  const errorText = (err: unknown, fallback: string): string => {
    const { key } = getApiErrorKey(err, fallback);
    return t(key, { defaultValue: t(fallback) });
  };

  const handlePassword = async (e: FormEvent) => {
    e.preventDefault();
    setPasswordStatus(null);
    if (newPassword !== confirmPassword) {
      setPasswordStatus({
        type: "error",
        text: t("page.settings.password.mismatch", {
          defaultValue: "两次输入的新密码不一致。",
        }),
      });
      return;
    }
    if (!validNewPassword(newPassword)) {
      setPasswordStatus({
        type: "error",
        text: t("error.PASSWORD_POLICY_INVALID"),
      });
      return;
    }
    try {
      await request("/api/v1/auth/password", {
        method: "POST",
        body: { current_password: currentPassword, new_password: newPassword },
      });
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setPasswordStatus({
        type: "success",
        text: t("page.settings.password.changed"),
      });
      loadSessions();
    } catch (err: unknown) {
      setPasswordStatus({
        type: "error",
        text: errorText(err, "common.invalid_params"),
      });
    }
  };

  const revokeSession = async (id: string) => {
    try {
      await request("/api/v1/auth/sessions/" + id, { method: "DELETE" });
      loadSessions();
    } catch (err: unknown) {
      setPasswordStatus({
        type: "error",
        text: errorText(err, "common.invalid_params"),
      });
    }
  };

  const copyText = async (value: string, successLabel: string) => {
    try {
      await navigator.clipboard.writeText(value);
      toast.success(successLabel);
    } catch {
      toast.error(t("common.copy_failed", { defaultValue: "复制失败" }));
    }
  };

  const downloadRecoveryCodes = (codes: string[]) => {
    const blob = new Blob([codes.join("\n") + "\n"], {
      type: "text/plain;charset=utf-8",
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "urmail-recovery-codes.txt";
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  const handleSetup = async () => {
    setError(null);
    setNotice(null);
    setIsLoading(true);
    try {
      const data = await request<MFASetupResponse>("/api/v1/auth/mfa/setup", {
        method: "POST",
        body: {},
      });
      setSecret(data.secret);
      setOtpauthUrl(data.otpauth_url);
    } catch (err: unknown) {
      if (
        err instanceof ApiRequestError &&
        err.code === "MFA_ALREADY_ENABLED"
      ) {
        setEnabled(true);
      }
      setError(errorText(err, "auth.mfa_no_pending_setup"));
    } finally {
      setIsLoading(false);
    }
  };

  const handleEnable = async (e: FormEvent) => {
    e.preventDefault();
    if (!secret) return;
    setError(null);
    setNotice(null);
    setIsLoading(true);
    try {
      const data = await request<MFAEnableResponse>("/api/v1/auth/mfa/enable", {
        method: "POST",
        body: { code },
      });
      setEnabled(true);
      setSecret(null);
      setOtpauthUrl(null);
      setCode("");
      setRecoveryCodes(data.recovery_codes);
      setNotice(t("page.settings.mfa.enable_success"));
    } catch (err: unknown) {
      setError(errorText(err, "auth.mfa_invalid_code"));
    } finally {
      setIsLoading(false);
    }
  };

  const handleDisable = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setNotice(null);
    setIsLoading(true);
    try {
      await request<MFADisableResponse>("/api/v1/auth/mfa/disable", {
        method: "POST",
        body: { code },
      });
      setEnabled(false);
      setSecret(null);
      setOtpauthUrl(null);
      setRecoveryCodes(null);
      setCode("");
      setNotice(t("page.settings.mfa.disable_success"));
    } catch (err: unknown) {
      setError(errorText(err, "auth.mfa_invalid_code"));
    } finally {
      setIsLoading(false);
    }
  };

  const showPassword = section === "all" || section === "password";
  const showSessions = section === "all" || section === "sessions";

  return (
    <div className="max-w-3xl space-y-6">
      {showMfa && (
        <div className="space-y-4">
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-xl">
                <ShieldCheck className="h-5 w-5" />
                {t("page.settings.mfa.title")}
              </CardTitle>
              <CardDescription>{t("page.settings.mfa.desc")}</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="flex items-center gap-2 text-sm">
                <span>{t("page.settings.mfa.status_label")}:</span>
                <Badge variant={enabled ? "success" : "secondary"}>
                  {enabled
                    ? t("page.settings.mfa.status_enabled")
                    : t("page.settings.mfa.status_disabled")}
                </Badge>
              </div>

              {error && (
                <div className="p-3 text-sm bg-destructive/10 text-destructive rounded-md flex items-center gap-2">
                  <AlertCircle className="h-4 w-4 shrink-0" />
                  <span>{error}</span>
                </div>
              )}
              {notice && (
                <div className="p-3 text-sm bg-emerald-500/10 text-emerald-700 rounded-md flex items-center gap-2">
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                  <span>{notice}</span>
                </div>
              )}

              {recoveryCodes && (
                <div className="p-4 text-sm bg-muted rounded-md space-y-3 border">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <p className="font-medium">
                      {t("page.settings.mfa.recovery_title")}
                    </p>
                    <div className="flex gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          void copyText(
                            recoveryCodes.join("\n"),
                            t("page.settings.mfa.recovery_copied", {
                              defaultValue: "恢复码已复制",
                            }),
                          )
                        }
                      >
                        <Copy className="h-3.5 w-3.5 mr-1.5" />
                        {t("action.copy", { defaultValue: "复制" })}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => downloadRecoveryCodes(recoveryCodes)}
                      >
                        <Download className="h-3.5 w-3.5 mr-1.5" />
                        {t("action.download_txt", {
                          defaultValue: "下载 .txt",
                        })}
                      </Button>
                    </div>
                  </div>
                  <ul className="font-mono text-xs grid grid-cols-2 gap-y-1">
                    {recoveryCodes.map((c) => (
                      <li key={c}>{c}</li>
                    ))}
                  </ul>
                </div>
              )}

              {!enabled && !secret && (
                <Button onClick={handleSetup} disabled={isLoading}>
                  {t("page.settings.mfa.start_setup")}
                </Button>
              )}

              {!enabled && secret && (
                <div className="space-y-4">
                  <div className="flex flex-col sm:flex-row gap-4 items-start">
                    {otpauthUrl && (
                      <div className="p-3 bg-card border rounded-lg shrink-0">
                        <QRCodeSVG value={otpauthUrl} size={148} />
                      </div>
                    )}
                    <div className="space-y-2 flex-1 min-w-0">
                      <p className="text-sm font-medium">
                        {t("page.settings.mfa.secret_label")}
                      </p>
                      <div className="flex items-center gap-2">
                        <code className="block flex-1 p-2 bg-muted rounded font-mono text-sm break-all">
                          {secret}
                        </code>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            void copyText(
                              secret,
                              t("page.settings.mfa.secret_copied", {
                                defaultValue: "密钥已复制",
                              }),
                            )
                          }
                        >
                          <Copy className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>
                  </div>
                  <form onSubmit={handleEnable} className="space-y-2 max-w-xs">
                    <Input
                      value={code}
                      onChange={(e) => setCode(e.target.value)}
                      placeholder={t("page.settings.mfa.code_placeholder")}
                      autoComplete="one-time-code"
                      required
                    />
                    <Button type="submit" disabled={isLoading}>
                      {t("page.settings.mfa.enable")}
                    </Button>
                  </form>
                </div>
              )}

              {enabled && (
                <form onSubmit={handleDisable} className="space-y-2 max-w-xs">
                  <Input
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    placeholder={t("page.settings.mfa.code_placeholder")}
                    autoComplete="one-time-code"
                    required
                  />
                  <Button
                    type="submit"
                    variant="destructive"
                    disabled={isLoading}
                  >
                    {t("page.settings.mfa.disable")}
                  </Button>
                </form>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <Send className="h-4 w-4" />
                {t("page.settings.telegram.title")}
              </CardTitle>
              <CardDescription>
                {t("page.settings.telegram.desc")}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {tgLoading ? (
                <p className="text-sm text-muted-foreground">
                  {t("common.loading", { defaultValue: "加载中…" })}
                </p>
              ) : tgPluginActive ? (
                <div className="space-y-3">
                  <div className="flex flex-wrap items-center gap-2 text-sm">
                    <Badge variant="success">
                      {t("page.settings.telegram.plugin_active")}
                    </Badge>
                    {tgPluginConnected && (
                      <Badge variant="secondary">
                        {t("page.settings.telegram.bound")}
                      </Badge>
                    )}
                  </div>
                  <p className="text-sm text-muted-foreground">
                    {t("page.settings.telegram.workspace_managed")}
                  </p>
                  <div>
                    <Button asChild size="sm">
                      <a
                        href={
                          tgPluginId
                            ? `/workspace/apps/${encodeURIComponent(tgPluginId)}`
                            : "/workspace/apps"
                        }
                      >
                        <ExternalLink className="h-3.5 w-3.5 mr-1.5" />
                        {t("page.settings.telegram.open_workspace_app")}
                      </a>
                    </Button>
                  </div>
                </div>
              ) : (
                <p className="text-sm text-muted-foreground">
                  {t("page.settings.telegram.plugin_disabled")}
                </p>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {showPassword && (
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyRound className="h-4 w-4" />
              {t("page.settings.password.title")}
            </CardTitle>
            <CardDescription>
              {t("page.settings.password.subtitle")}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <form
              onSubmit={handlePassword}
              className="grid gap-2 sm:grid-cols-4"
            >
              <Input
                type="password"
                placeholder={t("page.settings.password.current")}
                value={currentPassword}
                onChange={(e) => setCurrentPassword(e.target.value)}
                required
              />
              <Input
                type="password"
                placeholder={t("page.settings.password.new")}
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                minLength={12}
                maxLength={256}
                required
              />
              <Input
                type="password"
                placeholder={t("page.settings.password.confirm", {
                  defaultValue: "确认新密码",
                })}
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                minLength={12}
                maxLength={256}
                required
              />
              <Button type="submit">
                {t("page.settings.password.submit")}
              </Button>
            </form>
            {passwordStatus && (
              <div
                role={passwordStatus.type === "error" ? "alert" : "status"}
                className={
                  passwordStatus.type === "error"
                    ? "p-3 text-sm bg-destructive/10 text-destructive rounded-md flex items-center gap-2"
                    : "p-3 text-sm bg-emerald-500/10 text-emerald-700 rounded-md flex items-center gap-2"
                }
              >
                {passwordStatus.type === "error" ? (
                  <AlertCircle className="h-4 w-4 shrink-0" />
                ) : (
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                )}
                <span>{passwordStatus.text}</span>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {showSessions && (
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <Laptop className="h-4 w-4" />
              {t("page.settings.password.sessions")}
            </CardTitle>
          </CardHeader>
          <CardContent>
            {sessions.length === 0 ? (
              <p className="text-sm text-muted-foreground">
                {t("page.settings.password.no_sessions")}
              </p>
            ) : (
              <div className="space-y-2">
                {sessions.map((session) => (
                  <div
                    key={session.id}
                    className="flex items-center justify-between gap-3 border rounded-md p-2.5 text-sm bg-card"
                  >
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="truncate font-mono text-xs">
                        {session.user_agent || session.id.slice(0, 12)}
                      </span>
                      {session.current && (
                        <Badge variant="secondary">
                          {t("page.settings.password.current_session")}
                        </Badge>
                      )}
                    </div>
                    {!session.current && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => revokeSession(session.id)}
                      >
                        {t("page.settings.password.revoke")}
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      )}
    </div>
  );
}
