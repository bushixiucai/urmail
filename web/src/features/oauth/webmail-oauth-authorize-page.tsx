import { useMemo, useState } from "react";
import { Navigate, useLocation, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Mail, ShieldAlert, ShieldCheck } from "lucide-react";
import {
  getMailboxAddress,
  hasMailboxSession,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Checkbox,
} from "@urmail/ui";

/** Scopes that are never pre-selected on the consent screen. */
const HIGH_RISK_MAIL_SCOPES = new Set([
  "mail:send",
  "mail:delete",
  "apps:destructive",
]);

/**
 * Scopes that additionally need an explicit acknowledgement before the grant
 * can be approved. `apps:destructive` lets an MCP client ask third-party app
 * tools to delete or irreversibly change data (every single call still needs
 * an in-app approval, but the member must understand what they are enabling).
 */
const ACK_REQUIRED_SCOPES = new Set(["apps:destructive"]);

const SCOPE_DESCRIPTIONS: Record<
  string,
  { key: string; defaultValue: string }
> = {
  "apps:read": {
    key: "oauth.scope_apps_read",
    defaultValue: "调用你已启用应用的只读工具",
  },
  "apps:write": {
    key: "oauth.scope_apps_write",
    defaultValue: "调用你已启用应用中会创建或修改数据的工具",
  },
  "apps:destructive": {
    key: "oauth.scope_apps_destructive",
    defaultValue: "可请求应用执行破坏性工具调用（删除或不可逆修改数据）",
  },
};

export interface WebmailOAuthAuthorizeResult {
  code: string;
  expires_at: string;
}

function buildRedirectUrl(
  redirectUri: string,
  params: Record<string, string>,
): string | null {
  if (!redirectUri) return null;
  try {
    const url = new URL(redirectUri);
    if (url.protocol !== "https:" && url.protocol !== "http:") return null;
    for (const [k, v] of Object.entries(params)) {
      if (v) url.searchParams.set(k, v);
    }
    return url.toString();
  } catch {
    return null;
  }
}

export function WebmailOAuthAuthorizePage() {
  const { t } = useTranslation();
  const location = useLocation();
  const errorMessage = useApiErrorMessage();
  const [searchParams] = useSearchParams();

  const hasSession = hasMailboxSession();
  const mailboxAddress = getMailboxAddress();

  const clientId = searchParams.get("client_id")?.trim() ?? "";
  const clientName = searchParams.get("client_name")?.trim() || clientId;
  const redirectUri = searchParams.get("redirect_uri")?.trim() ?? "";
  const state = searchParams.get("state")?.trim() ?? "";
  const codeChallenge = searchParams.get("code_challenge")?.trim() ?? "";
  const codeChallengeMethod =
    searchParams.get("code_challenge_method")?.trim() || "S256";
  const trustedParam = searchParams.get("trusted")?.trim() ?? "";
  const isVerified = trustedParam === "true" || trustedParam === "1";

  const requestedScopes = useMemo(() => {
    const raw = searchParams.get("scope") ?? "";
    const parts = raw
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    return Array.from(new Set(parts));
  }, [searchParams]);

  // High-risk scopes (mail:send, mail:delete, apps:destructive) MUST be
  // unchecked by default.
  const [selectedScopes, setSelectedScopes] = useState<Record<string, boolean>>(
    () =>
      Object.fromEntries(
        requestedScopes.map((s) => [s, !HIGH_RISK_MAIL_SCOPES.has(s)]),
      ),
  );
  const [destructiveAck, setDestructiveAck] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<WebmailOAuthAuthorizeResult | null>(
    null,
  );
  const [denied, setDenied] = useState(false);

  if (!hasSession) {
    const next = encodeURIComponent(`${location.pathname}${location.search}`);
    return <Navigate to={`/webmail/login?next=${next}`} replace />;
  }

  const activeScopes = requestedScopes.filter((s) => selectedScopes[s]);
  const needsAck = activeScopes.some((s) => ACK_REQUIRED_SCOPES.has(s));
  // Un-ticking the scope also withdraws the acknowledgement (checked below on
  // approve, so a stale ack can never carry over to a re-selected scope).
  const ackSatisfied = !needsAck || destructiveAck;

  const handleToggleScope = (scope: string, checked: boolean) => {
    setSelectedScopes((prev) => ({ ...prev, [scope]: checked }));
    if (ACK_REQUIRED_SCOPES.has(scope)) setDestructiveAck(false);
  };

  const handleApprove = async () => {
    if (!clientId) {
      setError(
        t("oauth.missing_client_id", {
          defaultValue: "缺少 client_id 参数",
        }),
      );
      return;
    }
    if (!ackSatisfied) return;
    setSubmitting(true);
    setError(null);
    try {
      const res = await mailboxRequest<WebmailOAuthAuthorizeResult>(
        "/api/open/v1/oauth/authorize",
        {
          method: "POST",
          body: {
            client_id: clientId,
            redirect_uri: redirectUri,
            scopes: activeScopes,
            code_challenge: codeChallenge,
            code_challenge_method: codeChallengeMethod,
          },
        },
      );
      setResult(res);
      const target = buildRedirectUrl(redirectUri, {
        code: res.code,
        state,
      });
      if (target && typeof window !== "undefined") {
        window.location.assign(target);
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleDeny = () => {
    setDenied(true);
    const target = buildRedirectUrl(redirectUri, {
      error: "access_denied",
      state,
    });
    if (target && typeof window !== "undefined") {
      window.location.assign(target);
    }
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-lg items-center justify-center p-4">
      <Card className="w-full">
        <CardHeader>
          <div className="flex items-center justify-between gap-2">
            <CardTitle className="flex items-center gap-2 text-lg">
              <Mail className="h-5 w-5 text-primary" />
              {t("oauth.webmail_title", {
                defaultValue: "个人邮箱 OAuth 授权",
              })}
            </CardTitle>
            <Badge variant={isVerified ? "default" : "secondary"}>
              {isVerified ? (
                <span className="inline-flex items-center gap-1">
                  <ShieldCheck className="h-3.5 w-3.5" />
                  {t("oauth.trust_verified", { defaultValue: "已审核" })}
                </span>
              ) : (
                <span className="inline-flex items-center gap-1">
                  <ShieldAlert className="h-3.5 w-3.5" />
                  {t("oauth.trust_unverified", { defaultValue: "未审核" })}
                </span>
              )}
            </Badge>
          </div>
          <CardDescription>
            {t("oauth.webmail_desc", {
              defaultValue: "第三方应用请求访问您的个人邮箱数据。",
            })}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          <div className="rounded-md border border-border bg-muted/40 p-3 text-sm space-y-1">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">
                {t("oauth.app_name", { defaultValue: "应用名称" })}
              </span>
              <span className="font-medium" data-testid="oauth-app-name">
                {clientName || "-"}
              </span>
            </div>
            {mailboxAddress && (
              <div className="flex items-center justify-between">
                <span className="text-muted-foreground">
                  {t("oauth.mailbox_account", { defaultValue: "当前邮箱" })}
                </span>
                <span className="text-xs font-medium">{mailboxAddress}</span>
              </div>
            )}
          </div>

          <div className="space-y-2">
            <div className="text-sm font-medium">
              {t("oauth.mailbox_scopes", {
                defaultValue: "请求的邮箱权限 Scope",
              })}
            </div>
            {requestedScopes.length === 0 ? (
              <p className="text-xs text-muted-foreground">
                {t("oauth.no_scopes", { defaultValue: "未请求额外权限" })}
              </p>
            ) : (
              <div className="space-y-2 rounded-md border border-border p-3">
                {requestedScopes.map((scope) => {
                  const highRisk = HIGH_RISK_MAIL_SCOPES.has(scope);
                  const desc = SCOPE_DESCRIPTIONS[scope];
                  return (
                    <label
                      key={scope}
                      className="flex items-center justify-between gap-2.5 text-sm cursor-pointer"
                    >
                      <span className="flex items-center gap-2.5">
                        <Checkbox
                          checked={Boolean(selectedScopes[scope])}
                          aria-label={scope}
                          onCheckedChange={(checked) =>
                            handleToggleScope(scope, Boolean(checked))
                          }
                        />
                        <span className="flex flex-col">
                          <span className="font-mono text-xs">{scope}</span>
                          {desc && (
                            <span className="text-xs text-muted-foreground">
                              {t(desc.key, { defaultValue: desc.defaultValue })}
                            </span>
                          )}
                        </span>
                      </span>
                      {highRisk && (
                        <Badge
                          variant="destructive"
                          className="inline-flex items-center gap-1 text-[10px]"
                        >
                          <AlertTriangle className="h-3 w-3" />
                          {t("oauth.high_risk_scope", {
                            defaultValue: "高危权限",
                          })}
                        </Badge>
                      )}
                    </label>
                  );
                })}
              </div>
            )}
          </div>

          {needsAck && (
            <div
              role="alert"
              data-testid="oauth-destructive-warning"
              className="space-y-2 rounded-md border border-destructive bg-destructive/10 p-3 text-sm"
            >
              <div className="flex items-center gap-2 font-medium text-destructive">
                <AlertTriangle className="h-4 w-4" aria-hidden="true" />
                {t("oauth.destructive_warning_title", {
                  defaultValue: "高风险权限：应用的破坏性操作",
                })}
              </div>
              <p className="text-xs text-foreground">
                {t("oauth.destructive_warning_body", {
                  defaultValue:
                    "授予后，该应用可以请求你已启用的应用执行删除或不可逆修改数据的操作。每一次破坏性调用仍会先被拦下，等你在 urMail（工作台 > 应用 > 待确认调用）里逐条批准才会执行，但误批准无法撤销。请仅在信任该应用时继续。",
                })}
              </p>
              <label className="flex items-start gap-2 text-xs cursor-pointer">
                <Checkbox
                  checked={destructiveAck}
                  aria-label={t("oauth.destructive_ack", {
                    defaultValue: "我已了解风险，确认授予该权限",
                  })}
                  onCheckedChange={(checked) =>
                    setDestructiveAck(Boolean(checked))
                  }
                  data-testid="oauth-destructive-ack"
                />
                <span>
                  {t("oauth.destructive_ack", {
                    defaultValue: "我已了解风险，确认授予该权限",
                  })}
                </span>
              </label>
            </div>
          )}

          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          {denied && (
            <p className="text-sm text-muted-foreground">
              {t("oauth.denied_notice", { defaultValue: "已拒绝该授权请求。" })}
            </p>
          )}
          {result && (
            <p className="text-sm text-primary">
              {t("oauth.approved_notice", {
                defaultValue: "已批准授权，正在跳转回应用…",
              })}
            </p>
          )}
        </CardContent>

        <CardFooter className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            onClick={handleDeny}
            disabled={submitting || denied}
          >
            {t("oauth.deny", { defaultValue: "拒绝" })}
          </Button>
          <Button
            type="button"
            onClick={() => void handleApprove()}
            disabled={submitting || denied || !clientId || !ackSatisfied}
          >
            {submitting
              ? t("oauth.approving", { defaultValue: "授权中..." })
              : t("oauth.approve", { defaultValue: "批准授权" })}
          </Button>
        </CardFooter>
      </Card>
    </div>
  );
}
