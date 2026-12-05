import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { KeyRound, Plus, RefreshCw, Shield, Trash2 } from "lucide-react";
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
import { ScopeSelector } from "./scope-selector";
import { OneTimeSecretDialog } from "./secret-dialog";
import type {
  MailboxSummary,
  OAuthAuthorizationSummary,
  PatRecord,
} from "./types";

function getMailboxBearerToken(): string | null {
  if (typeof window === "undefined") return null;
  try {
    return (
      window.localStorage.getItem("urmail.mailbox-token") ??
      window.sessionStorage.getItem("urmail.mailbox-token")
    );
  } catch {
    return null;
  }
}

async function personalApiRequest<T>(
  authMode: "panel" | "mailbox",
  path: string,
  options: { method?: string; body?: unknown } = {},
): Promise<T> {
  if (authMode === "panel") {
    return request<T>(path, {
      method: (options.method as "GET" | "POST" | "DELETE") ?? "GET",
      body: options.body,
      cache: "no-store",
    });
  }
  const mbTok = getMailboxBearerToken();
  if (!mbTok) {
    return request<T>(path, {
      method: (options.method as "GET" | "POST" | "DELETE") ?? "GET",
      body: options.body,
      cache: "no-store",
    });
  }
  const res = await fetch(path, {
    method: options.method ?? "GET",
    headers: {
      Authorization: `Bearer ${mbTok}`,
      ...(options.body !== undefined
        ? { "Content-Type": "application/json" }
        : {}),
    },
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    cache: "no-store",
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || `HTTP ${res.status}`);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

function patStatus(
  revokedAt?: string | null,
  expiresAt?: string | null,
): "revoked" | "expired" | "active" {
  if (revokedAt) return "revoked";
  if (expiresAt && new Date(expiresAt).getTime() <= Date.now()) {
    return "expired";
  }
  return "active";
}

interface PersonalTokensSectionProps {
  authMode?: "panel" | "mailbox";
}

export function PersonalTokensSection({
  authMode = "panel",
}: PersonalTokensSectionProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [pats, setPats] = useState<PatRecord[]>([]);
  const [auths, setAuths] = useState<OAuthAuthorizationSummary[]>([]);
  const [mailboxes, setMailboxes] = useState<MailboxSummary[]>([]);
  const [loadingPats, setLoadingPats] = useState(true);
  const [loadingAuths, setLoadingAuths] = useState(true);
  const [patsError, setPatsError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [patName, setPatName] = useState("");
  const [patMailboxId, setPatMailboxId] = useState("");
  const [patScopes, setPatScopes] = useState<string[]>([
    "mail:read",
    "mail:send",
  ]);
  const [patExpiresDays, setPatExpiresDays] = useState("30");
  const [creating, setCreating] = useState(false);

  const [revealedSecret, setRevealedSecret] = useState<string | null>(null);
  const [revokePatTarget, setRevokePatTarget] = useState<PatRecord | null>(
    null,
  );
  const [revokeOAuthTarget, setRevokeOAuthTarget] =
    useState<OAuthAuthorizationSummary | null>(null);
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const loadPats = useCallback(async () => {
    setLoadingPats(true);
    setPatsError(null);
    try {
      const res = await personalApiRequest<
        { pats?: PatRecord[]; items?: PatRecord[] } | PatRecord[]
      >(authMode, "/api/open/v1/pats");
      setPats(Array.isArray(res) ? res : (res.pats ?? res.items ?? []));
    } catch (err: unknown) {
      setPatsError(errorMessage(err));
    } finally {
      setLoadingPats(false);
    }
  }, [authMode, errorMessage]);

  const loadAuths = useCallback(async () => {
    setLoadingAuths(true);
    try {
      const res = await personalApiRequest<{
        authorizations?: OAuthAuthorizationSummary[];
      }>(authMode, "/api/open/v1/oauth/authorizations");
      setAuths(res.authorizations ?? []);
    } catch {
      setAuths([]);
    } finally {
      setLoadingAuths(false);
    }
  }, [authMode]);

  useEffect(() => {
    void loadPats();
    void loadAuths();
    if (authMode === "panel") {
      request<{ items?: MailboxSummary[] }>("/api/open/v1/mailboxes?limit=100", {
        cache: "no-store",
      })
        .then((res) => {
          const items = res.items ?? [];
          setMailboxes(items);
          if (items.length > 0) {
            setPatMailboxId(String(items[0].id));
          }
        })
        .catch(() => {});
    }
  }, [authMode, loadPats, loadAuths]);

  const handleCreatePat = async (e: FormEvent) => {
    e.preventDefault();
    if (!patName.trim()) return;
    setCreating(true);
    try {
      const expiresDays = Number(patExpiresDays);
      const mailboxIdNum = Number(patMailboxId);
      const body = {
        name: patName.trim(),
        ...(authMode === "panel" && Number.isFinite(mailboxIdNum) && mailboxIdNum > 0
          ? { mailbox_id: mailboxIdNum }
          : {}),
        scopes: patScopes,
        ...(Number.isFinite(expiresDays) && expiresDays > 0
          ? { expires_in_days: expiresDays }
          : {}),
      };
      const res = await personalApiRequest<{
        token?: string;
        plaintext?: string;
      }>(authMode, "/api/open/v1/pats", {
        method: "POST",
        body,
      });
      setCreateOpen(false);
      setPatName("");
      const tok = res.token ?? res.plaintext;
      if (tok) setRevealedSecret(tok);
      await loadPats();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setCreating(false);
    }
  };

  const handleRevokePat = async () => {
    if (!revokePatTarget) return;
    try {
      await personalApiRequest(
        authMode,
        `/api/open/v1/pats/${revokePatTarget.id}`,
        { method: "DELETE" },
      );
      setRevokePatTarget(null);
      await loadPats();
    } catch (err: unknown) {
      setRevokePatTarget(null);
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleRevokeOAuth = async () => {
    if (!revokeOAuthTarget) return;
    try {
      await personalApiRequest(
        authMode,
        `/api/open/v1/oauth/authorizations/${encodeURIComponent(revokeOAuthTarget.client_id)}`,
        { method: "DELETE" },
      );
      setRevokeOAuthTarget(null);
      await loadAuths();
    } catch (err: unknown) {
      setRevokeOAuthTarget(null);
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  return (
    <div className="space-y-6">
      {/* Personal Access Tokens */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyRound className="h-4 w-4 text-primary" />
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
              onClick={() => setCreateOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              {t("page.open_platform.pats.create")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loadingPats ? (
            <Skeleton className="h-24 w-full" />
          ) : patsError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {patsError}
            </div>
          ) : pats.length === 0 ? (
            <EmptyState
              icon={<KeyRound className="h-6 w-6" />}
              title={t("page.open_platform.pats.empty_title")}
              description={t("page.open_platform.pats.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.common.prefix")}</TableHead>
                  <TableHead>{t("page.open_platform.common.scopes")}</TableHead>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead>{t("page.open_platform.common.created_at")}</TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {pats.map((item) => {
                  const status = patStatus(item.revoked_at, item.expires_at);
                  return (
                    <TableRow key={item.id}>
                      <TableCell className="font-medium">{item.name}</TableCell>
                      <TableCell>
                        <code className="font-mono text-xs bg-muted px-1.5 py-0.5 rounded">
                          urp_{item.prefix}...
                        </code>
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
                        <Badge
                          variant={
                            status === "active"
                              ? "success"
                              : status === "revoked"
                                ? "destructive"
                                : "secondary"
                          }
                        >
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
                          onClick={() => setRevokePatTarget(item)}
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

      {/* Authorized OAuth Applications */}
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Shield className="h-4 w-4 text-primary" />
              {t("page.open_platform.oauth.personal_title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.oauth.personal_desc")}
            </CardDescription>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="h-8 gap-1.5 text-xs"
            onClick={() => void loadAuths()}
            disabled={loadingAuths}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loadingAuths ? "animate-spin" : ""}`}
            />
            {t("action.refresh")}
          </Button>
        </CardHeader>
        <CardContent>
          {loadingAuths ? (
            <Skeleton className="h-20 w-full" />
          ) : auths.length === 0 ? (
            <EmptyState
              icon={<Shield className="h-6 w-6" />}
              title={t("page.open_platform.oauth.personal_empty_title")}
              description={t("page.open_platform.oauth.personal_empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.common.scopes")}</TableHead>
                  <TableHead>{t("page.open_platform.common.created_at")}</TableHead>
                  <TableHead className="text-right">
                    {t("page.open_platform.common.actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {auths.map((auth) => (
                  <TableRow key={auth.client_id}>
                    <TableCell>
                      <div className="font-medium">{auth.client_name}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">
                        {auth.client_id}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1">
                        {(auth.scopes ?? []).map((sc) => (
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
                    <TableCell className="text-xs text-muted-foreground">
                      {formatH23DateTime(auth.authorized_at)}
                    </TableCell>
                    <TableCell className="text-right">
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-8 text-xs text-destructive hover:text-destructive"
                        onClick={() => setRevokeOAuthTarget(auth)}
                      >
                        <Trash2 className="h-3.5 w-3.5 mr-1" />
                        {t("page.open_platform.common.revoke")}
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* Create PAT Dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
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

            {authMode === "panel" && mailboxes.length > 0 && (
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.pats.mailbox_select")}
                </label>
                <Select value={patMailboxId} onValueChange={setPatMailboxId}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {mailboxes.map((mb) => (
                      <SelectItem key={mb.id} value={String(mb.id)}>
                        {mb.address} (#{mb.id})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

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

            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.common.scopes")}
              </label>
              <ScopeSelector
                kind="pat"
                selected={patScopes}
                onChange={setPatScopes}
              />
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setCreateOpen(false)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit" disabled={creating || !patName.trim()}>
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
        title={t("page.open_platform.pats.created_title")}
        description={t("page.open_platform.pats.created_desc")}
        secret={revealedSecret ?? ""}
      />

      <ConfirmDialog
        open={Boolean(revokePatTarget)}
        onOpenChange={(open) => {
          if (!open) setRevokePatTarget(null);
        }}
        title={t("page.open_platform.common.revoke_confirm_title")}
        description={t("page.open_platform.common.revoke_confirm_desc", {
          name: revokePatTarget?.name ?? "",
        })}
        confirmLabel={t("page.open_platform.common.revoke")}
        destructive
        onConfirm={handleRevokePat}
      />

      <ConfirmDialog
        open={Boolean(revokeOAuthTarget)}
        onOpenChange={(open) => {
          if (!open) setRevokeOAuthTarget(null);
        }}
        title={t("page.open_platform.common.revoke_confirm_title")}
        description={t("page.open_platform.common.revoke_confirm_desc", {
          name: revokeOAuthTarget?.client_name ?? "",
        })}
        confirmLabel={t("page.open_platform.common.revoke")}
        destructive
        onConfirm={handleRevokeOAuth}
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
