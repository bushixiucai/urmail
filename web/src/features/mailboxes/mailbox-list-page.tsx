import { validNewPassword } from "@/lib/password-policy";
import { useEffect, useState, useCallback, FormEvent } from "react";
import { useTranslation } from "react-i18next";
import {
  Mail,
  Plus,
  Trash2,
  KeyRound,
  HardDrive,
  Power,
  Search,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { ConfirmDialog, NoticeDialog } from "@/components/ui/notice-dialog";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

interface MailboxItem {
  id: number;
  domain_id: number;
  local_part: string;
  address: string;
  display_name?: { String: string; Valid: boolean } | string;
  quota_bytes: number;
  status: string;
}

interface DomainItem {
  id: number;
  fqdn: string;
}

const MB_BYTES = 1024 * 1024;
const GB_BYTES = 1024 * 1024 * 1024;
const PAGE_SIZE = 10;

function formatQuotaBytes(bytes: number, t: (k: string) => string): string {
  if (bytes === -1) return t("page.mailboxes.unlimited");
  if (bytes === 0) return t("page.settings.inherit");
  if (bytes >= GB_BYTES) {
    const gb = bytes / GB_BYTES;
    return `${Number.isInteger(gb) ? gb : gb.toFixed(1)} GB`;
  }
  return `${Math.round(bytes / MB_BYTES)} MB`;
}

function resolveDisplayName(dn: MailboxItem["display_name"]): string {
  if (!dn) return "";
  if (typeof dn === "string") return dn;
  return dn.Valid ? dn.String : "";
}

export function MailboxListPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const canWrite = auth ? auth.hasPermission("mailboxes:write") : true;
  const errorMessage = useApiErrorMessage();
  const [mailboxes, setMailboxes] = useState<MailboxItem[]>([]);
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Filters & pagination
  const [search, setSearch] = useState("");
  const [domainFilter, setDomainFilter] = useState<string>("all");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);

  // Create form state
  const [selectedDomainId, setSelectedDomainId] = useState<number | null>(null);
  const [localPart, setLocalPart] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [isAdding, setIsAdding] = useState(false);

  // Password reset dialog state
  const [resetTarget, setResetTarget] = useState<MailboxItem | null>(null);
  const [newPassword, setNewPassword] = useState("");

  // Quota edit dialog state
  const [quotaTarget, setQuotaTarget] = useState<MailboxItem | null>(null);
  const [quotaUnlimited, setQuotaUnlimited] = useState(false);
  const [quotaAmount, setQuotaAmount] = useState("");
  const [quotaUnit, setQuotaUnit] = useState<"MB" | "GB">("GB");

  // Delete confirmation state
  const [deleteTarget, setDeleteTarget] = useState<MailboxItem | null>(null);

  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const fetchData = useCallback(() => {
    setLoading(true);
    setLoadError(null);
    Promise.all([
      request<{ mailboxes: MailboxItem[] }>("/api/v1/mailboxes"),
      request<{ domains: DomainItem[] }>("/api/v1/domains"),
    ])
      .then(([mRes, dRes]) => {
        setMailboxes(mRes.mailboxes || []);
        const dList = dRes.domains || [];
        setDomains(dList);
        setSelectedDomainId((prev) =>
          prev === null && dList.length > 0 ? dList[0].id : prev,
        );
      })
      .catch((err: unknown) => {
        setLoadError(errorMessage(err));
      })
      .finally(() => {
        setLoading(false);
      });
  }, [errorMessage]);

  useEffect(() => {
    fetchData();
  }, [fetchData]);

  const toggleStatus = async (m: MailboxItem) => {
    try {
      await request("/api/v1/mailboxes/" + m.id, {
        method: "PATCH",
        body: { status: m.status === "active" ? "disabled" : "active" },
      });
      fetchData();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const openQuotaDialog = (m: MailboxItem) => {
    setQuotaTarget(m);
    if (m.quota_bytes === -1) {
      setQuotaUnlimited(true);
      setQuotaAmount("");
      setQuotaUnit("GB");
    } else if (m.quota_bytes === 0) {
      setQuotaUnlimited(false);
      setQuotaAmount("0");
      setQuotaUnit("MB");
    } else if (m.quota_bytes >= GB_BYTES && m.quota_bytes % GB_BYTES === 0) {
      setQuotaUnlimited(false);
      setQuotaAmount(String(m.quota_bytes / GB_BYTES));
      setQuotaUnit("GB");
    } else {
      setQuotaUnlimited(false);
      setQuotaAmount(
        String(Math.round((m.quota_bytes / MB_BYTES) * 100) / 100),
      );
      setQuotaUnit("MB");
    }
  };

  const handleQuota = async (e: FormEvent) => {
    e.preventDefault();
    if (!quotaTarget) return;
    let bytes = 0;
    if (quotaUnlimited) {
      bytes = -1;
    } else {
      const value = Number(quotaAmount);
      if (!Number.isFinite(value) || value < 0) return;
      bytes =
        value === 0
          ? 0
          : Math.floor(value * (quotaUnit === "GB" ? GB_BYTES : MB_BYTES));
    }
    try {
      await request("/api/v1/mailboxes/" + quotaTarget.id + "/quota", {
        method: "POST",
        body: { quota_bytes: bytes },
      });
      setQuotaTarget(null);
      setQuotaAmount("");
      fetchData();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    }
  };

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!selectedDomainId || !localPart.trim() || !password) return;
    if (!validNewPassword(password)) {
      setNotice({
        variant: "error",
        message: t("error.PASSWORD_POLICY_INVALID"),
      });
      return;
    }
    setIsAdding(true);

    try {
      await request("/api/v1/mailboxes", {
        method: "POST",
        body: {
          domain_id: selectedDomainId,
          local_part: localPart.trim(),
          password: password,
          display_name: displayName.trim(),
        },
      });

      setLocalPart("");
      setPassword("");
      setDisplayName("");
      fetchData();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.mailboxes.create_failed")}: ${errorMessage(err)}`,
      });
    } finally {
      setIsAdding(false);
    }
  };

  const handleResetPassword = async (e: FormEvent) => {
    e.preventDefault();
    if (!resetTarget || !newPassword) return;
    if (!validNewPassword(newPassword)) {
      setNotice({
        variant: "error",
        message: t("error.PASSWORD_POLICY_INVALID"),
      });
      return;
    }

    try {
      await request(`/api/v1/mailboxes/${resetTarget.id}/password`, {
        method: "POST",
        body: { password: newPassword },
      });
      setResetTarget(null);
      setNewPassword("");
      setNotice({
        variant: "info",
        message: t("page.mailboxes.reset_success"),
      });
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.mailboxes.reset_failed")}: ${errorMessage(err)}`,
      });
    }
  };

  const handleDelete = async (mailbox: MailboxItem) => {
    setDeleteTarget(null);
    try {
      await request(`/api/v1/mailboxes/${mailbox.id}`, { method: "DELETE" });
      fetchData();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.mailboxes.delete_failed")}: ${errorMessage(err)}`,
      });
    }
  };

  const filtered = mailboxes.filter((m) => {
    if (domainFilter !== "all" && String(m.domain_id) !== domainFilter) {
      return false;
    }
    if (statusFilter !== "all" && m.status !== statusFilter) {
      return false;
    }
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      const dn = resolveDisplayName(m.display_name).toLowerCase();
      if (!m.address.toLowerCase().includes(q) && !dn.includes(q)) {
        return false;
      }
    }
    return true;
  });

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const pageItems = filtered.slice(
    (safePage - 1) * PAGE_SIZE,
    safePage * PAGE_SIZE,
  );

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {t("page.mailboxes.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("page.mailboxes.subtitle")}
        </p>
      </div>

      {/* Create Mailbox Card */}
      {canWrite && (
        <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("page.mailboxes.create_title")}
          </CardTitle>
          <CardDescription>
            {domains.length === 0
              ? t("page.mailboxes.create_desc_no_domain")
              : t("page.mailboxes.create_desc")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            onSubmit={handleCreate}
            className="grid gap-3 sm:grid-cols-5 items-end"
          >
            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_domain")}
              </label>
              <select
                className="w-full h-9 rounded-md border border-input bg-background px-3 py-1 text-sm shadow-sm"
                value={selectedDomainId ?? ""}
                onChange={(e) => setSelectedDomainId(Number(e.target.value))}
                disabled={domains.length === 0}
              >
                {domains.map((d) => (
                  <option key={d.id} value={d.id}>
                    @{d.fqdn}
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_local_part")}
              </label>
              <Input
                placeholder="alice"
                value={localPart}
                onChange={(e) => setLocalPart(e.target.value)}
                required
                disabled={domains.length === 0}
              />
            </div>

            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_display_name", {
                  defaultValue: "显示名称",
                })}
              </label>
              <Input
                placeholder="Alice"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                disabled={domains.length === 0}
              />
            </div>

            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.mailboxes.field_password")}
              </label>
              <Input
                type="password"
                minLength={12}
                maxLength={256}
                placeholder={t("page.mailboxes.password_hint")}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
                disabled={domains.length === 0}
              />
            </div>

            <Button type="submit" disabled={isAdding || domains.length === 0}>
              <Plus className="h-4 w-4 mr-1" />
              {isAdding
                ? t("page.mailboxes.creating")
                : t("page.mailboxes.create")}
            </Button>
          </form>
        </CardContent>
      </Card>
      )}

      {/* Mailbox List Table */}
      <Card>
        <CardHeader className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-base">
              {t("page.mailboxes.list_title")}
            </CardTitle>
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5" />
                <Input
                  placeholder={t("action.search", {
                    defaultValue: "搜索邮箱...",
                  })}
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setPage(1);
                  }}
                  className="h-8 pl-8 w-44 text-xs"
                />
              </div>
              {domains.length > 1 && (
                <Select
                  value={domainFilter}
                  onValueChange={(v) => {
                    setDomainFilter(v);
                    setPage(1);
                  }}
                >
                  <SelectTrigger className="h-8 w-36 text-xs">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="all">
                      {t("filter.all_domains", { defaultValue: "全部域名" })}
                    </SelectItem>
                    {domains.map((d) => (
                      <SelectItem key={d.id} value={String(d.id)}>
                        @{d.fqdn}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
              <Select
                value={statusFilter}
                onValueChange={(v) => {
                  setStatusFilter(v);
                  setPage(1);
                }}
              >
                <SelectTrigger className="h-8 w-28 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">
                    {t("filter.all_status", { defaultValue: "全部状态" })}
                  </SelectItem>
                  <SelectItem value="active">{t("status.active")}</SelectItem>
                  <SelectItem value="disabled">
                    {t("status.disabled")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {loadError && (
            <div
              role="alert"
              className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive flex items-center justify-between gap-2"
            >
              <span>{loadError}</span>
              <Button size="sm" variant="outline" onClick={fetchData}>
                {t("action.retry")}
              </Button>
            </div>
          )}

          {loading ? (
            <div className="space-y-2">
              <Skeleton className="h-16 w-full" />
              <Skeleton className="h-16 w-full" />
            </div>
          ) : pageItems.length === 0 ? (
            <EmptyState
              icon={<Mail className="h-6 w-6" />}
              title={t("page.mailboxes.empty")}
            />
          ) : (
            <div className="border rounded-md divide-y">
              {pageItems.map((m) => {
                const dn = resolveDisplayName(m.display_name);
                return (
                  <div
                    key={m.id}
                    className="p-4 flex flex-col items-start gap-3 lg:flex-row lg:items-center lg:justify-between"
                  >
                    <div className="flex min-w-0 max-w-full items-center gap-3">
                      <Mail className="h-5 w-5 text-muted-foreground shrink-0" />
                      <div className="min-w-0">
                        <div className="font-medium break-all">
                          {m.address}
                          {dn && (
                            <span className="ml-2 text-xs font-normal text-muted-foreground">
                              ({dn})
                            </span>
                          )}
                        </div>
                        <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-2 mt-1">
                          <Badge
                            variant={
                              m.status === "active" ? "success" : "secondary"
                            }
                          >
                            {t(`status.${m.status}`)}
                          </Badge>
                          <span>
                            {t("page.mailboxes.quota")}:{" "}
                            {formatQuotaBytes(m.quota_bytes, t)}
                          </span>
                        </div>
                      </div>
                    </div>

                    {canWrite && (
                      <div className="flex max-w-full flex-wrap items-center gap-2 lg:shrink-0">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setResetTarget(m);
                            setNewPassword("");
                          }}
                        >
                          <KeyRound className="h-3.5 w-3.5 mr-1" />
                          {t("page.mailboxes.change_password")}
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => openQuotaDialog(m)}
                        >
                          <HardDrive className="h-3.5 w-3.5 mr-1" />
                          {t("page.mailboxes.quota")}
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => void toggleStatus(m)}
                        >
                          <Power className="h-3.5 w-3.5 mr-1" />
                          {m.status === "active"
                            ? t("page.mailboxes.disable")
                            : t("page.mailboxes.enable")}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={t("action.delete")}
                          className="text-destructive hover:bg-destructive/10"
                          onClick={() => setDeleteTarget(m)}
                        >
                          <Trash2 className="h-4 w-4" />
                        </Button>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {totalPages > 1 && (
            <div className="flex items-center justify-between pt-2 text-xs text-muted-foreground">
              <span>
                {safePage} / {totalPages} ({filtered.length})
              </span>
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={safePage <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                >
                  {t("pagination.prev", { defaultValue: "上一页" })}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={safePage >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                >
                  {t("pagination.next", { defaultValue: "下一页" })}
                </Button>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Password Reset Dialog */}
      <Dialog
        open={resetTarget !== null}
        onOpenChange={(open) => !open && setResetTarget(null)}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <KeyRound className="h-4 w-4" />
              {t("page.mailboxes.change_password")}
            </DialogTitle>
            <DialogDescription>{resetTarget?.address}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleResetPassword} className="space-y-4">
            <Input
              type="password"
              minLength={12}
              maxLength={256}
              placeholder={t("page.mailboxes.new_password_placeholder")}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              required
              autoFocus
            />
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setResetTarget(null)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit">{t("page.mailboxes.confirm_reset")}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Quota Edit Dialog */}
      <Dialog
        open={quotaTarget !== null}
        onOpenChange={(open) => !open && setQuotaTarget(null)}
      >
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <HardDrive className="h-4 w-4" />
              {t("page.mailboxes.quota")}
            </DialogTitle>
            <DialogDescription>{quotaTarget?.address}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleQuota} className="space-y-4">
            <div className="flex items-center gap-2">
              <Checkbox
                id="quota-unlimited"
                checked={quotaUnlimited}
                onCheckedChange={(checked) =>
                  setQuotaUnlimited(checked === true)
                }
              />
              <label
                htmlFor="quota-unlimited"
                className="text-sm font-medium cursor-pointer"
              >
                {t("page.mailboxes.unlimited")}
              </label>
            </div>
            {!quotaUnlimited && (
              <div className="flex gap-2">
                <Input
                  type="number"
                  min="0"
                  step="any"
                  placeholder="0"
                  value={quotaAmount}
                  onChange={(e) => setQuotaAmount(e.target.value)}
                  required
                />
                <Select
                  value={quotaUnit}
                  onValueChange={(v: "MB" | "GB") => setQuotaUnit(v)}
                >
                  <SelectTrigger className="w-24">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="MB">MB</SelectItem>
                    <SelectItem value="GB">GB</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}
            <p className="text-xs text-muted-foreground">
              {t("page.mailboxes.quota_inherit_hint", {
                defaultValue: "输入 0 表示继承租户默认配额。",
              })}
            </p>
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setQuotaTarget(null)}
              >
                {t("action.cancel")}
              </Button>
              <Button type="submit">{t("page.mailboxes.confirm_quota")}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("page.mailboxes.delete_confirm_title")}
        description={t("page.mailboxes.delete_confirm")}
        confirmLabel={t("action.delete")}
        destructive
        onConfirm={() =>
          deleteTarget ? handleDelete(deleteTarget) : Promise.resolve()
        }
      />

      <NoticeDialog
        open={notice !== null}
        onOpenChange={(open) => !open && setNotice(null)}
        message={notice?.message ?? ""}
        variant={notice?.variant}
      />
    </div>
  );
}
