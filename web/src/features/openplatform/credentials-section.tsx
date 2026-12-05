import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  CheckCircle2,
  KeyRound,
  Plus,
  RefreshCw,
  Shield,
  Trash2,
} from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23DateTime } from "@/lib/format-h23";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { ConfirmDialog, NoticeDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ScopeSelector } from "./scope-selector";
import { OneTimeSecretDialog } from "./secret-dialog";
import type {
  ApiKeyRecord,
  OAuthClientRecord,
  OAuthSettings,
  TenantSummary,
} from "./types";

function parseCommaValues(raw: string): string[] {
  return raw
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

function credentialStatus(
  revokedAt?: string | null,
  expiresAt?: string | null,
): "revoked" | "expired" | "active" {
  if (revokedAt) return "revoked";
  if (expiresAt && new Date(expiresAt).getTime() <= Date.now()) {
    return "expired";
  }
  return "active";
}

function statusBadgeVariant(status: "revoked" | "expired" | "active") {
  if (status === "active") return "success" as const;
  if (status === "revoked") return "destructive" as const;
  return "secondary" as const;
}

interface CredentialsSectionProps {
  mode: "platform" | "tenant";
}

export function CredentialsSection({ mode }: CredentialsSectionProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [apiKeys, setApiKeys] = useState<ApiKeyRecord[]>([]);
  const [tenants, setTenants] = useState<TenantSummary[]>([]);
  const [selectedTenantId, setSelectedTenantId] = useState<string>("all");
  const [loadingKeys, setLoadingKeys] = useState(true);
  const [keysError, setKeysError] = useState<string | null>(null);

  // OAuth 2.1 policy & clients
  const [oauthSettings, setOauthSettings] = useState<OAuthSettings | null>(
    null,
  );
  const [oauthClients, setOauthClients] = useState<OAuthClientRecord[]>([]);
  const [loadingOAuth, setLoadingOAuth] = useState(true);

  // Create API key dialog state
  const [createKeyOpen, setCreateKeyOpen] = useState(false);
  const [keyName, setKeyName] = useState("");
  const [keyScopeLevel, setKeyScopeLevel] = useState<"tenant" | "platform">(
    mode === "platform" ? "platform" : "tenant",
  );
  const [keyTenantId, setKeyTenantId] = useState<string>("");
  const [keyScopes, setKeyScopes] = useState<string[]>([
    "domains:read",
    "mailboxes:read",
  ]);
  const [keyIpAllowlist, setKeyIpAllowlist] = useState("");
  const [keyExpiresDays, setKeyExpiresDays] = useState("90");
  const [creatingKey, setCreatingKey] = useState(false);

  const [revealedSecret, setRevealedSecret] = useState<{
    title: string;
    description: string;
    secret: string;
  } | null>(null);

  const [revokeTarget, setRevokeTarget] = useState<{
    kind: "api-key" | "oauth-client";
    id: string | number;
    name: string;
  } | null>(null);

  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const loadApiKeys = useCallback(async () => {
    setLoadingKeys(true);
    setKeysError(null);
    try {
      const qs =
        mode === "platform" && selectedTenantId !== "all"
          ? `?tenant_id=${encodeURIComponent(selectedTenantId)}`
          : "";
      const res = await request<
        { api_keys?: ApiKeyRecord[]; items?: ApiKeyRecord[] } | ApiKeyRecord[]
      >(`/api/open/v1/api-keys${qs}`, { cache: "no-store" });
      setApiKeys(Array.isArray(res) ? res : (res.api_keys ?? res.items ?? []));
    } catch (err: unknown) {
      setKeysError(errorMessage(err));
    } finally {
      setLoadingKeys(false);
    }
  }, [errorMessage, mode, selectedTenantId]);

  const loadOAuth = useCallback(async () => {
    setLoadingOAuth(true);
    try {
      if (mode === "platform") {
        const [cfgRes, clientsRes] = await Promise.all([
          request<OAuthSettings>("/api/open/v1/oauth/settings", {
            cache: "no-store",
          }),
          request<{ clients?: OAuthClientRecord[] }>(
            "/api/open/v1/oauth/clients",
            { cache: "no-store" },
          ),
        ]);
        setOauthSettings(cfgRes);
        setOauthClients(clientsRes.clients ?? []);
      } else {
        const clientsRes = await request<{ clients?: OAuthClientRecord[] }>(
          "/api/open/v1/oauth/clients",
          { cache: "no-store" },
        );
        setOauthClients(clientsRes.clients ?? []);
      }
    } catch {
      setOauthClients([]);
    } finally {
      setLoadingOAuth(false);
    }
  }, [mode]);

  useEffect(() => {
    void loadApiKeys();
  }, [loadApiKeys]);

  useEffect(() => {
    void loadOAuth();
    if (mode === "platform") {
      request<{ items?: TenantSummary[] }>("/api/open/v1/tenants?limit=100", {
        cache: "no-store",
      })
        .then((res) => {
          const list = res.items ?? [];
          setTenants(list);
          if (list.length > 0 && !keyTenantId) {
            setKeyTenantId(String(list[0].id));
          }
        })
        .catch(() => {});
    }
  }, [loadOAuth, mode, keyTenantId]);

  const handleCreateApiKey = async (e: FormEvent) => {
    e.preventDefault();
    if (!keyName.trim()) return;
    setCreatingKey(true);
    try {
      const expiresDays = Number(keyExpiresDays);
      const effectiveScopeLevel = mode === "platform" ? keyScopeLevel : "tenant";
      const parsedTenantId = Number(keyTenantId);
      const body = {
        name: keyName.trim(),
        scope_level: effectiveScopeLevel,
        ...(mode === "platform" &&
        effectiveScopeLevel === "tenant" &&
        Number.isFinite(parsedTenantId) &&
        parsedTenantId > 0
          ? { tenant_id: parsedTenantId }
          : {}),
        scopes: keyScopes,
        ip_allowlist: parseCommaValues(keyIpAllowlist),
        ...(Number.isFinite(expiresDays) && expiresDays > 0
          ? { expires_in_days: expiresDays }
          : {}),
      };
      const res = await request<{
        plaintext?: string;
        token?: string;
        secret?: string;
      }>("/api/open/v1/api-keys", {
        method: "POST",
        body,
      });
      setCreateKeyOpen(false);
      setKeyName("");
      setKeyIpAllowlist("");
      const plaintext = res.plaintext ?? res.token ?? res.secret;
      if (plaintext) {
        setRevealedSecret({
          title: t("page.open_platform.api_keys.created_title"),
          description: t("page.open_platform.api_keys.created_desc"),
          secret: plaintext,
        });
      }
      await loadApiKeys();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setCreatingKey(false);
    }
  };

  const handleRevoke = async () => {
    if (!revokeTarget) return;
    try {
      if (revokeTarget.kind === "api-key") {
        await request(`/api/open/v1/api-keys/${revokeTarget.id}`, {
          method: "DELETE",
        });
        setRevokeTarget(null);
        await loadApiKeys();
      } else {
        await request(
          `/api/open/v1/oauth/clients/${encodeURIComponent(String(revokeTarget.id))}`,
          { method: "DELETE" },
        );
        setRevokeTarget(null);
        await loadOAuth();
      }
    } catch (err: unknown) {
      setRevokeTarget(null);
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleToggleOAuthSetting = async (
    field: "dynamic_registration_enabled" | "require_operator_approval",
    nextVal: boolean,
  ) => {
    if (!oauthSettings) return;
    try {
      const updated = await request<OAuthSettings>(
        "/api/open/v1/oauth/settings",
        {
          method: "PATCH",
          body: {
            dynamic_registration_enabled:
              field === "dynamic_registration_enabled"
                ? nextVal
                : oauthSettings.dynamic_registration_enabled,
            require_operator_approval:
              field === "require_operator_approval"
                ? nextVal
                : oauthSettings.require_operator_approval,
          },
        },
      );
      setOauthSettings(updated);
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleApproveClient = async (
    client: OAuthClientRecord,
    approved: boolean,
  ) => {
    try {
      await request(
        `/api/open/v1/oauth/clients/${encodeURIComponent(client.client_id)}`,
        {
          method: "PATCH",
          body: { approved },
        },
      );
      await loadOAuth();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  return (
    <div className="space-y-6">
      {/* API Keys (urk_) */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyRound className="h-4 w-4 text-primary" />
              {t("page.open_platform.api_keys.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.api_keys.desc")}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {mode === "platform" && tenants.length > 0 && (
              <Select
                value={selectedTenantId}
                onValueChange={setSelectedTenantId}
              >
                <SelectTrigger className="h-8 w-44 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("page.open_platform.common.all_tenants")}
                  </SelectItem>
                  {tenants.map((tn) => (
                    <SelectItem key={tn.id} value={String(tn.id)}>
                      {tn.name} (#{tn.id})
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void loadApiKeys()}
              disabled={loadingKeys}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loadingKeys ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
            <Button
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => setCreateKeyOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              {t("page.open_platform.api_keys.create")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loadingKeys ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : keysError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {keysError}
            </div>
          ) : apiKeys.length === 0 ? (
            <EmptyState
              icon={<KeyRound className="h-6 w-6" />}
              title={t("page.open_platform.api_keys.empty_title")}
              description={t("page.open_platform.api_keys.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.common.prefix")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.api_keys.scope_level")}
                  </TableHead>
                  <TableHead>{t("page.open_platform.common.scopes")}</TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.common.created_at")}
                  </TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {apiKeys.map((item) => {
                  const status = credentialStatus(
                    item.revoked_at,
                    item.expires_at,
                  );
                  return (
                    <TableRow key={item.id}>
                      <TableCell className="font-medium">
                        <div>{item.name}</div>
                        {item.tenant_id ? (
                          <div className="text-[11px] font-mono text-muted-foreground">
                            tenant #{item.tenant_id}
                          </div>
                        ) : null}
                      </TableCell>
                      <TableCell>
                        <code className="font-mono text-xs bg-muted px-1.5 py-0.5 rounded">
                          urk_{item.prefix}...
                        </code>
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline">{item.scope_level}</Badge>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap gap-1 max-w-xs">
                          {(item.scopes ?? []).map((sc) => (
                            <Badge
                              key={sc}
                              variant="secondary"
                              className="font-mono text-[11px]"
                            >
                              {sc}
                            </Badge>
                          ))}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge variant={statusBadgeVariant(status)}>
                          {t(`page.open_platform.status.${status}`)}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-xs text-muted-foreground">
                        {formatH23DateTime(item.created_at)}
                      </TableCell>
                      <TableCell className="text-right">
                        <Button
                          variant="ghost"
                          size="sm"
                          className="h-8 text-xs text-destructive hover:text-destructive"
                          disabled={status === "revoked"}
                          onClick={() =>
                            setRevokeTarget({
                              kind: "api-key",
                              id: item.id,
                              name: item.name,
                            })
                          }
                        >
                          <Trash2 className="h-3.5 w-3.5 mr-1" />
                          {t("page.open_platform.common.revoke")}
                        </Button>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* OAuth 2.1 Policy & Clients */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Shield className="h-4 w-4 text-primary" />
              {t("page.open_platform.oauth.clients_title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.oauth.clients_desc")}
            </CardDescription>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="h-8 gap-1.5 text-xs"
            onClick={() => void loadOAuth()}
            disabled={loadingOAuth}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loadingOAuth ? "animate-spin" : ""}`}
            />
            {t("action.refresh")}
          </Button>
        </CardHeader>
        <CardContent className="space-y-4">
          {mode === "platform" && oauthSettings && (
            <div className="grid gap-3 sm:grid-cols-2 rounded-md border bg-muted/20 p-3">
              <div className="flex items-center justify-between gap-2">
                <div>
                  <div className="text-xs font-medium">
                    {t("page.open_platform.oauth.dynamic_reg_label")}
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    {t("page.open_platform.oauth.dynamic_reg_desc")}
                  </p>
                </div>
                <Switch
                  checked={oauthSettings.dynamic_registration_enabled}
                  onCheckedChange={(v) =>
                    void handleToggleOAuthSetting(
                      "dynamic_registration_enabled",
                      v,
                    )
                  }
                />
              </div>
              <div className="flex items-center justify-between gap-2">
                <div>
                  <div className="text-xs font-medium">
                    {t("page.open_platform.oauth.require_approval_label")}
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    {t("page.open_platform.oauth.require_approval_desc")}
                  </p>
                </div>
                <Switch
                  checked={oauthSettings.require_operator_approval}
                  onCheckedChange={(v) =>
                    void handleToggleOAuthSetting(
                      "require_operator_approval",
                      v,
                    )
                  }
                />
              </div>
            </div>
          )}

          {loadingOAuth ? (
            <Skeleton className="h-20 w-full" />
          ) : oauthClients.length === 0 ? (
            <EmptyState
              icon={<Shield className="h-6 w-6" />}
              title={t("page.open_platform.oauth.clients_empty_title")}
              description={t("page.open_platform.oauth.clients_empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.common.scopes")}</TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.common.created_at")}
                  </TableHead>
                  {mode === "platform" && (
                    <TableHead className="text-right">
                      {t("page.open_platform.common.actions")}
                    </TableHead>
                  )}
                </TableRow>
              </TableHeader>
              <TableBody>
                {oauthClients.map((cl) => (
                  <TableRow key={cl.client_id}>
                    <TableCell>
                      <div className="font-medium">{cl.name}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">
                        {cl.client_id}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1 max-w-xs">
                        {(cl.allowed_scopes ?? []).map((sc) => (
                          <Badge
                            key={sc}
                            variant="secondary"
                            className="font-mono text-[11px]"
                          >
                            {sc}
                          </Badge>
                        ))}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1">
                        {cl.revoked_at ? (
                          <Badge variant="destructive">
                            {t("page.open_platform.status.revoked")}
                          </Badge>
                        ) : cl.approved ? (
                          <Badge variant="success">
                            {t("page.open_platform.oauth.approved")}
                          </Badge>
                        ) : (
                          <Badge variant="outline">
                            {t("page.open_platform.plugins.pending_approval")}
                          </Badge>
                        )}
                      </div>
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {formatH23DateTime(cl.created_at)}
                    </TableCell>
                    {mode === "platform" && (
                      <TableCell className="text-right space-x-1">
                        {!cl.approved && !cl.revoked_at && (
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-7 text-xs gap-1"
                            onClick={() => void handleApproveClient(cl, true)}
                          >
                            <CheckCircle2 className="h-3.5 w-3.5" />
                            {t("page.open_platform.oauth.approve")}
                          </Button>
                        )}
                        <Button
                          variant="ghost"
                          size="sm"
                          className="h-7 text-xs text-destructive hover:text-destructive"
                          disabled={Boolean(cl.revoked_at)}
                          onClick={() =>
                            setRevokeTarget({
                              kind: "oauth-client",
                              id: cl.client_id,
                              name: cl.name,
                            })
                          }
                        >
                          <Trash2 className="h-3.5 w-3.5 mr-1" />
                          {t("page.open_platform.common.revoke")}
                        </Button>
                      </TableCell>
                    )}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* Create API Key Dialog */}
      <Dialog open={createKeyOpen} onOpenChange={setCreateKeyOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.api_keys.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.api_keys.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(e) => void handleCreateApiKey(e)}
            className="space-y-4"
          >
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.name")}
              </label>
              <Input
                value={keyName}
                onChange={(e) => setKeyName(e.target.value)}
                placeholder={t("page.open_platform.api_keys.name_placeholder")}
                required
              />
            </div>

            {mode === "platform" && (
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <label className="text-xs font-medium">
                    {t("page.open_platform.api_keys.scope_level")}
                  </label>
                  <Select
                    value={keyScopeLevel}
                    onValueChange={(v) =>
                      setKeyScopeLevel(v === "platform" ? "platform" : "tenant")
                    }
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="tenant">
                        {t("page.open_platform.api_keys.level_tenant")}
                      </SelectItem>
                      <SelectItem value="platform">
                        {t("page.open_platform.api_keys.level_platform")}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                {keyScopeLevel === "tenant" && (
                  <div className="space-y-1.5">
                    <label className="text-xs font-medium">
                      {t("page.open_platform.overview.tenant_id")}
                    </label>
                    {tenants.length > 0 ? (
                      <Select value={keyTenantId} onValueChange={setKeyTenantId}>
                        <SelectTrigger>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {tenants.map((tn) => (
                            <SelectItem key={tn.id} value={String(tn.id)}>
                              {tn.name} (#{tn.id})
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    ) : (
                      <Input
                        type="number"
                        min={1}
                        value={keyTenantId}
                        onChange={(e) => setKeyTenantId(e.target.value)}
                        placeholder="1"
                        required
                      />
                    )}
                  </div>
                )}
              </div>
            )}

            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.scopes")}
              </label>
              <ScopeSelector
                kind="api_key"
                scopeLevel={mode === "platform" ? keyScopeLevel : "tenant"}
                selected={keyScopes}
                onChange={setKeyScopes}
              />
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.api_keys.ip_allowlist")}
                </label>
                <Input
                  value={keyIpAllowlist}
                  onChange={(e) => setKeyIpAllowlist(e.target.value)}
                  placeholder="10.0.0.0/8"
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.common.expires_days")}
                </label>
                <Input
                  type="number"
                  min={1}
                  value={keyExpiresDays}
                  onChange={(e) => setKeyExpiresDays(e.target.value)}
                  placeholder="90"
                />
              </div>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setCreateKeyOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={creatingKey || !keyName.trim() || keyScopes.length === 0}
              >
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <OneTimeSecretDialog
        open={Boolean(revealedSecret)}
        onOpenChange={(open) => {
          if (!open) setRevealedSecret(null);
        }}
        title={revealedSecret?.title ?? ""}
        description={revealedSecret?.description ?? ""}
        secret={revealedSecret?.secret ?? ""}
      />

      <ConfirmDialog
        open={Boolean(revokeTarget)}
        onOpenChange={(open) => {
          if (!open) setRevokeTarget(null);
        }}
        title={t("page.open_platform.common.revoke_confirm_title")}
        description={t("page.open_platform.common.revoke_confirm_desc", {
          name: revokeTarget?.name ?? "",
        })}
        confirmLabel={t("page.open_platform.common.revoke")}
        destructive
        onConfirm={handleRevoke}
      />

      <NoticeDialog
        open={Boolean(notice)}
        onOpenChange={(open) => {
          if (!open) setNotice(null);
        }}
        message={notice?.message ?? ""}
        variant={notice?.variant ?? "info"}
      />
    </div>
  );
}
