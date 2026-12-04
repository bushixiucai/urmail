import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { KeyRound, Plus, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { OneTimeSecretDialog } from "./secret-dialog";
import type { ApiKeyRecord, PatRecord } from "./types";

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

export function CredentialsSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [apiKeys, setApiKeys] = useState<ApiKeyRecord[]>([]);
  const [pats, setPats] = useState<PatRecord[]>([]);
  const [loadingKeys, setLoadingKeys] = useState(true);
  const [loadingPats, setLoadingPats] = useState(true);
  const [keysError, setKeysError] = useState<string | null>(null);
  const [patsError, setPatsError] = useState<string | null>(null);

  // Create API key dialog state
  const [createKeyOpen, setCreateKeyOpen] = useState(false);
  const [keyName, setKeyName] = useState("");
  const [keyScopeLevel, setKeyScopeLevel] = useState<"tenant" | "platform">(
    "tenant",
  );
  const [keyScopes, setKeyScopes] = useState("domains:read,mailboxes:read");
  const [keyIpAllowlist, setKeyIpAllowlist] = useState("");
  const [keyExpiresDays, setKeyExpiresDays] = useState("");
  const [creatingKey, setCreatingKey] = useState(false);

  // Create PAT dialog state
  const [createPatOpen, setCreatePatOpen] = useState(false);
  const [patName, setPatName] = useState("");
  const [patMailboxId, setPatMailboxId] = useState("");
  const [patScopes, setPatScopes] = useState("mail:read,mail:send");
  const [patExpiresDays, setPatExpiresDays] = useState("");
  const [creatingPat, setCreatingPat] = useState(false);

  // One-time secret modal state
  const [revealedSecret, setRevealedSecret] = useState<{
    title: string;
    description: string;
    secret: string;
  } | null>(null);

  // Revoke confirmation & notice state
  const [revokeTarget, setRevokeTarget] = useState<{
    kind: "api-key" | "pat";
    id: number;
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
      const res = await request<
        { api_keys?: ApiKeyRecord[]; items?: ApiKeyRecord[] } | ApiKeyRecord[]
      >("/api/open/v1/api-keys", { cache: "no-store" });
      const list = Array.isArray(res)
        ? res
        : (res.api_keys ?? res.items ?? []);
      setApiKeys(list);
    } catch (err: unknown) {
      setKeysError(errorMessage(err));
    } finally {
      setLoadingKeys(false);
    }
  }, [errorMessage]);

  const loadPats = useCallback(async () => {
    setLoadingPats(true);
    setPatsError(null);
    try {
      const res = await request<
        { pats?: PatRecord[]; items?: PatRecord[] } | PatRecord[]
      >("/api/open/v1/pats", { cache: "no-store" });
      const list = Array.isArray(res) ? res : (res.pats ?? res.items ?? []);
      setPats(list);
    } catch (err: unknown) {
      setPatsError(errorMessage(err));
    } finally {
      setLoadingPats(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    void loadApiKeys();
    void loadPats();
  }, [loadApiKeys, loadPats]);

  const handleCreateApiKey = async (e: FormEvent) => {
    e.preventDefault();
    if (!keyName.trim()) return;
    setCreatingKey(true);
    try {
      const expiresDays = Number(keyExpiresDays);
      const body = {
        name: keyName.trim(),
        scope_level: keyScopeLevel,
        scopes: parseCommaValues(keyScopes),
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
      setKeyExpiresDays("");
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

  const handleCreatePat = async (e: FormEvent) => {
    e.preventDefault();
    const mailboxId = Number(patMailboxId);
    if (!patName.trim() || !Number.isFinite(mailboxId) || mailboxId <= 0) {
      return;
    }
    setCreatingPat(true);
    try {
      const expiresDays = Number(patExpiresDays);
      const body = {
        name: patName.trim(),
        mailbox_id: mailboxId,
        scopes: parseCommaValues(patScopes),
        ...(Number.isFinite(expiresDays) && expiresDays > 0
          ? { expires_in_days: expiresDays }
          : {}),
      };
      const res = await request<{
        plaintext?: string;
        token?: string;
        secret?: string;
      }>("/api/open/v1/pats", {
        method: "POST",
        body,
      });
      setCreatePatOpen(false);
      setPatName("");
      setPatMailboxId("");
      setPatExpiresDays("");
      const plaintext = res.plaintext ?? res.token ?? res.secret;
      if (plaintext) {
        setRevealedSecret({
          title: t("page.open_platform.pats.created_title"),
          description: t("page.open_platform.pats.created_desc"),
          secret: plaintext,
        });
      }
      await loadPats();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setCreatingPat(false);
    }
  };

  const handleRevoke = async () => {
    if (!revokeTarget) return;
    const path =
      revokeTarget.kind === "api-key"
        ? `/api/open/v1/api-keys/${revokeTarget.id}`
        : `/api/open/v1/pats/${revokeTarget.id}`;
    try {
      await request(path, { method: "DELETE" });
      setRevokeTarget(null);
      if (revokeTarget.kind === "api-key") {
        await loadApiKeys();
      } else {
        await loadPats();
      }
    } catch (err: unknown) {
      setRevokeTarget(null);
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
          <div className="flex items-center gap-2">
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
                      <TableCell className="font-medium">{item.name}</TableCell>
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

      {/* Personal Access Tokens (urp_) */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlert className="h-4 w-4 text-primary" />
              {t("page.open_platform.pats.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.pats.desc")}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void loadPats()}
              disabled={loadingPats}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loadingPats ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
            <Button
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => setCreatePatOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              {t("page.open_platform.pats.create")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loadingPats ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : patsError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {patsError}
            </div>
          ) : pats.length === 0 ? (
            <EmptyState
              icon={<ShieldAlert className="h-6 w-6" />}
              title={t("page.open_platform.pats.empty_title")}
              description={t("page.open_platform.pats.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.common.prefix")}</TableHead>
                  <TableHead>
                    {t("page.open_platform.pats.mailbox_id")}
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
                {pats.map((item) => {
                  const status = credentialStatus(
                    item.revoked_at,
                    item.expires_at,
                  );
                  return (
                    <TableRow key={item.id}>
                      <TableCell className="font-medium">{item.name}</TableCell>
                      <TableCell>
                        <code className="font-mono text-xs bg-muted px-1.5 py-0.5 rounded">
                          urp_{item.prefix}...
                        </code>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        #{item.mailbox_id}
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
                              kind: "pat",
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

      {/* Create API Key Dialog */}
      <Dialog open={createKeyOpen} onOpenChange={setCreateKeyOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.api_keys.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.api_keys.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleCreateApiKey(e)} className="space-y-4">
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
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.scopes")}
              </label>
              <Input
                value={keyScopes}
                onChange={(e) => setKeyScopes(e.target.value)}
                placeholder="domains:read,mailboxes:read"
              />
              <p className="text-[11px] text-muted-foreground">
                {t("page.open_platform.common.comma_separated_hint")}
              </p>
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
              <Button type="submit" disabled={creatingKey || !keyName.trim()}>
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Create PAT Dialog */}
      <Dialog open={createPatOpen} onOpenChange={setCreatePatOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.pats.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.pats.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleCreatePat(e)} className="space-y-4">
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.name")}
              </label>
              <Input
                value={patName}
                onChange={(e) => setPatName(e.target.value)}
                placeholder={t("page.open_platform.pats.name_placeholder")}
                required
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.pats.mailbox_id")}
                </label>
                <Input
                  type="number"
                  min={1}
                  value={patMailboxId}
                  onChange={(e) => setPatMailboxId(e.target.value)}
                  placeholder="1"
                  required
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.common.expires_days")}
                </label>
                <Input
                  type="number"
                  min={1}
                  value={patExpiresDays}
                  onChange={(e) => setPatExpiresDays(e.target.value)}
                  placeholder="30"
                />
              </div>
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.scopes")}
              </label>
              <Input
                value={patScopes}
                onChange={(e) => setPatScopes(e.target.value)}
                placeholder="mail:read,mail:send"
              />
              <p className="text-[11px] text-muted-foreground">
                {t("page.open_platform.common.comma_separated_hint")}
              </p>
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setCreatePatOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                disabled={creatingPat || !patName.trim() || !patMailboxId}
              >
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* One-time secret reveal dialog */}
      <OneTimeSecretDialog
        open={Boolean(revealedSecret)}
        onOpenChange={(open) => {
          if (!open) setRevealedSecret(null);
        }}
        title={revealedSecret?.title ?? ""}
        description={revealedSecret?.description ?? ""}
        secret={revealedSecret?.secret ?? ""}
      />

      {/* Revoke confirmation dialog */}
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
