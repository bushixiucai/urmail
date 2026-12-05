import { FormEvent, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Download,
  History,
  Plus,
  RefreshCw,
  Shield,
  Trash2,
} from "lucide-react";
import { getSessionToken, request } from "@/lib/api/client";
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
import type { LdapSyncRun, SsoProvider } from "./types";

export function SsoSection() {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [providers, setProviders] = useState<SsoProvider[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  // Create provider modal
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [protocol, setProtocol] = useState<"oidc" | "saml" | "ldap">("oidc");
  const [configJson, setConfigJson] = useState(
    '{\n  "issuer": "https://idp.example.com",\n  "client_id": "",\n  "client_secret": ""\n}',
  );
  const [creating, setCreating] = useState(false);

  // LDAP sync history modal
  const [runsProvider, setRunsProvider] = useState<SsoProvider | null>(null);
  const [syncRuns, setSyncRuns] = useState<LdapSyncRun[]>([]);
  const [loadingRuns, setLoadingRuns] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<SsoProvider | null>(null);
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const loadProviders = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await request<
        { providers?: SsoProvider[]; items?: SsoProvider[] } | SsoProvider[]
      >("/api/open/v1/sso/providers", { cache: "no-store" });
      setProviders(
        Array.isArray(res) ? res : (res.providers ?? res.items ?? []),
      );
    } catch (err: unknown) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [errorMessage]);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  const handleProtocolChange = (next: "oidc" | "saml" | "ldap") => {
    setProtocol(next);
    if (next === "oidc") {
      setConfigJson(
        '{\n  "issuer": "https://idp.example.com",\n  "client_id": "",\n  "client_secret": ""\n}',
      );
    } else if (next === "saml") {
      setConfigJson(
        '{\n  "idp_entity_id": "https://idp.example.com/metadata",\n  "sso_url": "https://idp.example.com/sso",\n  "certificate_pem": ""\n}',
      );
    } else {
      setConfigJson(
        '{\n  "url": "ldaps://ldap.example.com:636",\n  "bind_dn": "cn=readonly,dc=example,dc=com",\n  "bind_password": "",\n  "base_dn": "ou=people,dc=example,dc=com"\n}',
      );
    }
  };

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    let parsedCfg: Record<string, unknown>;
    try {
      parsedCfg = JSON.parse(configJson) as Record<string, unknown>;
    } catch {
      setNotice({
        variant: "error",
        message: t("page.open_platform.plugins.invalid_json_object"),
      });
      return;
    }
    setCreating(true);
    try {
      await request("/api/open/v1/sso/providers", {
        method: "POST",
        body: {
          name: name.trim(),
          protocol,
          enabled: true,
          config: parsedCfg,
        },
      });
      setCreateOpen(false);
      setName("");
      await loadProviders();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setCreating(false);
    }
  };

  const handleToggleEnabled = async (provider: SsoProvider) => {
    try {
      await request(`/api/open/v1/sso/providers/${provider.id}`, {
        method: "PATCH",
        body: { enabled: !provider.enabled },
      });
      await loadProviders();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await request(`/api/open/v1/sso/providers/${deleteTarget.id}`, {
        method: "DELETE",
      });
      setDeleteTarget(null);
      await loadProviders();
    } catch (err: unknown) {
      setDeleteTarget(null);
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleDownloadSamlMetadata = async (providerId: number) => {
    try {
      const headers: Record<string, string> = {};
      const token = getSessionToken();
      if (token) headers.Authorization = `Bearer ${token}`;
      const res = await fetch(
        `/api/open/v1/sso/saml/metadata?provider_id=${providerId}`,
        { headers, credentials: "same-origin" },
      );
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}`);
      }
      const xml = await res.text();
      const blob = new Blob([xml], { type: "application/samlmetadata+xml" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `sp-metadata-${providerId}.xml`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleSyncLdap = async (provider: SsoProvider) => {
    try {
      await request(`/api/open/v1/sso/providers/${provider.id}/sync`, {
        method: "POST",
      });
      setNotice({
        variant: "info",
        message: t("page.open_platform.sso.sync_completed", {
          name: provider.name,
        }),
      });
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleViewSyncRuns = async (provider: SsoProvider) => {
    setRunsProvider(provider);
    setLoadingRuns(true);
    try {
      const res = await request<{ runs?: LdapSyncRun[] }>(
        `/api/open/v1/sso/providers/${provider.id}/sync-runs`,
        { cache: "no-store" },
      );
      setSyncRuns(res.runs ?? []);
    } catch {
      setSyncRuns([]);
    } finally {
      setLoadingRuns(false);
    }
  };

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Shield className="h-4 w-4 text-primary" />
              {t("page.open_platform.sso.title")}
            </CardTitle>
            <CardDescription>
              {t("page.open_platform.sso.desc")}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => void loadProviders()}
              disabled={loading}
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              />
              {t("action.refresh")}
            </Button>
            <Button
              size="sm"
              className="h-8 gap-1.5 text-xs"
              onClick={() => setCreateOpen(true)}
            >
              <Plus className="h-3.5 w-3.5" />
              {t("page.open_platform.sso.create")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {loading ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : error ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">
              {error}
            </div>
          ) : providers.length === 0 ? (
            <EmptyState
              icon={<Shield className="h-6 w-6" />}
              title={t("page.open_platform.sso.empty_title")}
              description={t("page.open_platform.sso.empty_desc")}
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>ID</TableHead>
                  <TableHead>{t("page.open_platform.common.name")}</TableHead>
                  <TableHead>{t("page.open_platform.sso.protocol")}</TableHead>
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
                {providers.map((provider) => (
                  <TableRow key={provider.id}>
                    <TableCell className="font-mono text-xs">
                      #{provider.id}
                    </TableCell>
                    <TableCell className="font-medium">
                      {provider.name}
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline" className="uppercase font-mono">
                        {provider.protocol}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center gap-2">
                        <Switch
                          checked={provider.enabled}
                          onCheckedChange={() => void handleToggleEnabled(provider)}
                          aria-label={provider.name}
                        />
                        <Badge
                          variant={provider.enabled ? "success" : "secondary"}
                        >
                          {provider.enabled
                            ? t("status.active")
                            : t("status.disabled")}
                        </Badge>
                      </div>
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {formatH23DateTime(provider.created_at)}
                    </TableCell>
                    <TableCell className="text-right space-x-1">
                      {provider.protocol === "saml" && (
                        <Button
                          variant="outline"
                          size="sm"
                          className="h-7 text-xs gap-1"
                          onClick={() =>
                            void handleDownloadSamlMetadata(provider.id)
                          }
                        >
                          <Download className="h-3.5 w-3.5" />
                          {t("page.open_platform.sso.saml_metadata")}
                        </Button>
                      )}
                      {provider.protocol === "ldap" && (
                        <>
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-7 text-xs gap-1"
                            onClick={() => void handleSyncLdap(provider)}
                          >
                            <RefreshCw className="h-3 w-3" />
                            {t("page.open_platform.sso.sync_now")}
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 text-xs gap-1"
                            onClick={() => void handleViewSyncRuns(provider)}
                          >
                            <History className="h-3 w-3" />
                            {t("page.open_platform.sso.sync_runs")}
                          </Button>
                        </>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-7 text-xs text-destructive hover:text-destructive"
                        onClick={() => setDeleteTarget(provider)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {/* Create SSO/LDAP Provider Dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("page.open_platform.sso.create")}</DialogTitle>
            <DialogDescription>
              {t("page.open_platform.sso.create_desc")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleCreate(e)} className="space-y-4">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.common.name")}
                </label>
                <Input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Corporate IdP"
                  required
                />
              </div>
              <div className="space-y-1.5">
                <label className="text-xs font-medium">
                  {t("page.open_platform.sso.protocol")}
                </label>
                <Select
                  value={protocol}
                  onValueChange={(v) =>
                    handleProtocolChange(v as "oidc" | "saml" | "ldap")
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="oidc">OIDC</SelectItem>
                    <SelectItem value="saml">SAML 2.0</SelectItem>
                    <SelectItem value="ldap">LDAP / AD</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-medium">
                {t("page.open_platform.sso.config_json")}
              </label>
              <textarea
                rows={7}
                value={configJson}
                onChange={(e) => setConfigJson(e.target.value)}
                className="w-full rounded-md border bg-background p-2.5 font-mono text-xs"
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
              <Button type="submit" disabled={creating || !name.trim()}>
                {t("action.create")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* LDAP Sync Runs Dialog */}
      <Dialog
        open={Boolean(runsProvider)}
        onOpenChange={(open) => {
          if (!open) setRunsProvider(null);
        }}
      >
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.open_platform.sso.sync_runs")} — {runsProvider?.name}
            </DialogTitle>
          </DialogHeader>
          {loadingRuns ? (
            <Skeleton className="h-20 w-full" />
          ) : syncRuns.length === 0 ? (
            <p className="text-xs text-muted-foreground py-4">
              {t("page.open_platform.sso.no_sync_runs")}
            </p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("page.open_platform.common.status")}</TableHead>
                  <TableHead>+</TableHead>
                  <TableHead>~</TableHead>
                  <TableHead>-</TableHead>
                  <TableHead>
                    {t("page.open_platform.common.created_at")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {syncRuns.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell>
                      <Badge
                        variant={
                          r.status === "succeeded" ? "success" : "destructive"
                        }
                      >
                        {r.status}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {r.users_created}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {r.users_updated}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {r.users_disabled}
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {formatH23DateTime(r.started_at)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        title={t("page.open_platform.sso.delete_confirm_title")}
        description={t("page.open_platform.sso.delete_confirm_desc", {
          name: deleteTarget?.name ?? "",
        })}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={handleDelete}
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
