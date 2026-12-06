import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { ShieldAlert, ShieldCheck, Globe, Lock } from "lucide-react";
import { useAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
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

export interface OAuthAuthorizeResult {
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

export function ConsoleOAuthAuthorizePage() {
  const { t } = useTranslation();
  const { user, domainScope, allowedDomainIds } = useAuth();
  const errorMessage = useApiErrorMessage();
  const [searchParams] = useSearchParams();

  const clientId = searchParams.get("client_id")?.trim() ?? "";
  const clientName = searchParams.get("client_name")?.trim() || clientId;
  const redirectUri = searchParams.get("redirect_uri")?.trim() ?? "";
  const state = searchParams.get("state")?.trim() ?? "";
  const codeChallenge = searchParams.get("code_challenge")?.trim() ?? "";
  const codeChallengeMethod =
    searchParams.get("code_challenge_method")?.trim() || "S256";
  const trustedParam = searchParams.get("trusted")?.trim() ?? "";
  const isVerified = trustedParam === "true" || trustedParam === "1";
  const requestedDomainScope =
    searchParams.get("domain_scope")?.trim() || domainScope;

  const requestedScopes = useMemo(() => {
    const raw = searchParams.get("scope") ?? "";
    const parts = raw
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    return Array.from(new Set(parts));
  }, [searchParams]);

  const [selectedScopes, setSelectedScopes] = useState<Record<string, boolean>>(
    () => Object.fromEntries(requestedScopes.map((s) => [s, true])),
  );
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<OAuthAuthorizeResult | null>(null);
  const [denied, setDenied] = useState(false);

  const activeScopes = requestedScopes.filter((s) => selectedScopes[s]);

  const handleToggleScope = (scope: string, checked: boolean) => {
    setSelectedScopes((prev) => ({ ...prev, [scope]: checked }));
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
    setSubmitting(true);
    setError(null);
    try {
      const res = await request<OAuthAuthorizeResult>(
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
    <div className="mx-auto flex min-h-[70vh] max-w-lg items-center justify-center p-4">
      <Card className="w-full">
        <CardHeader>
          <div className="flex items-center justify-between gap-2">
            <CardTitle className="flex items-center gap-2 text-lg">
              <Lock className="h-5 w-5 text-primary" />
              {t("oauth.console_title", {
                defaultValue: "管理员 OAuth 应用授权",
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
            {t("oauth.console_desc", {
              defaultValue: "第三方应用请求代表当前管理员账号访问控制面 API。",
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
            {clientId && (
              <div className="flex items-center justify-between">
                <span className="text-muted-foreground">Client ID</span>
                <span className="font-mono text-xs">{clientId}</span>
              </div>
            )}
            {user?.email && (
              <div className="flex items-center justify-between">
                <span className="text-muted-foreground">
                  {t("oauth.admin_account", { defaultValue: "授权管理员" })}
                </span>
                <span className="text-xs font-medium">{user.email}</span>
              </div>
            )}
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">
                {t("oauth.domain_scope", { defaultValue: "域名隔离范围" })}
              </span>
              <span
                className="inline-flex items-center gap-1 text-xs font-medium"
                data-testid="oauth-domain-scope"
              >
                <Globe className="h-3.5 w-3.5" />
                {requestedDomainScope === "selected"
                  ? t("oauth.domain_scope_selected", {
                      count: allowedDomainIds.length,
                      defaultValue: `指定域名 (${allowedDomainIds.length})`,
                    })
                  : t("oauth.domain_scope_all", {
                      defaultValue: "全部域名 (all)",
                    })}
              </span>
            </div>
          </div>

          <div className="space-y-2">
            <div className="text-sm font-medium">
              {t("oauth.rbac_scopes", {
                defaultValue: "请求的管理员 RBAC 权限 Scope",
              })}
            </div>
            {requestedScopes.length === 0 ? (
              <p className="text-xs text-muted-foreground">
                {t("oauth.no_scopes", { defaultValue: "未请求额外权限" })}
              </p>
            ) : (
              <div className="space-y-2 rounded-md border border-border p-3">
                {requestedScopes.map((scope) => (
                  <label
                    key={scope}
                    className="flex items-center gap-2.5 text-sm cursor-pointer"
                  >
                    <Checkbox
                      checked={Boolean(selectedScopes[scope])}
                      onCheckedChange={(checked) =>
                        handleToggleScope(scope, Boolean(checked))
                      }
                    />
                    <span className="font-mono text-xs">{scope}</span>
                  </label>
                ))}
              </div>
            )}
          </div>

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
            disabled={submitting || denied || !clientId}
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
