import { useEffect, useState, useCallback, FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Share2, Plus, Trash2, Search } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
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

interface AliasItem {
  id: number;
  domain_id: number;
  domain_fqdn: string;
  local_part: string;
  target: string;
  kind: string;
  active: boolean;
  sender_logins?: string[];
}

interface DomainItem {
  id: number;
  fqdn: string;
}

const PAGE_SIZE = 10;

export function AliasListPage() {
  const { t } = useTranslation();
  const auth = useOptionalAuth();
  const canWrite = auth ? auth.hasPermission("aliases:write") : true;
  const errorMessage = useApiErrorMessage();
  const [aliases, setAliases] = useState<AliasItem[]>([]);
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Filters & pagination
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [page, setPage] = useState(1);

  const [selectedDomainId, setSelectedDomainId] = useState<number | null>(null);
  const [localPart, setLocalPart] = useState("");
  const [target, setTarget] = useState("");
  const [senderLoginsInput, setSenderLoginsInput] = useState("");
  const [isCatchall, setIsCatchall] = useState(false);
  const [isAdding, setIsAdding] = useState(false);
  const [editing, setEditing] = useState<AliasItem | null>(null);
  const [editTarget, setEditTarget] = useState("");
  const [editSenderLoginsInput, setEditSenderLoginsInput] = useState("");

  const parseSenderLogins = (raw: string): string[] => {
    const seen = new Set<string>();
    return raw
      .split(/[\s,;]+/)
      .map((s) => s.trim().toLowerCase())
      .filter((s) => {
        if (!s || seen.has(s)) return false;
        seen.add(s);
        return true;
      });
  };
  const [deleteTarget, setDeleteTarget] = useState<AliasItem | null>(null);
  const [notice, setNotice] = useState<{
    variant: "error" | "info";
    message: string;
  } | null>(null);

  const fetchData = useCallback(() => {
    setLoading(true);
    setLoadError(null);
    Promise.all([
      request<{ aliases: AliasItem[] }>("/api/v1/aliases"),
      request<{ domains: DomainItem[] }>("/api/v1/domains"),
    ])
      .then(([aRes, dRes]) => {
        setAliases(aRes.aliases || []);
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

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!selectedDomainId || !target.trim()) return;
    if (!isCatchall && !localPart.trim()) return;

    setIsAdding(true);
    try {
      await request("/api/v1/aliases", {
        method: "POST",
        body: {
          domain_id: selectedDomainId,
          local_part: isCatchall ? "" : localPart.trim(),
          target: target.trim(),
          kind: isCatchall ? "catchall" : "alias",
          sender_logins: isCatchall ? [] : parseSenderLogins(senderLoginsInput),
        },
      });

      setLocalPart("");
      setTarget("");
      setSenderLoginsInput("");
      setIsCatchall(false);
      fetchData();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.aliases.create_failed")}: ${errorMessage(err)}`,
      });
    } finally {
      setIsAdding(false);
    }
  };

  const handleDelete = async (alias: AliasItem) => {
    setDeleteTarget(null);
    try {
      await request(`/api/v1/aliases/${alias.id}`, { method: "DELETE" });
      fetchData();
    } catch (err: unknown) {
      setNotice({
        variant: "error",
        message: `${t("page.aliases.delete_failed")}: ${errorMessage(err)}`,
      });
    }
  };

  const saveAlias = async (e: FormEvent) => {
    e.preventDefault();
    if (!editing || isAdding) return;
    setIsAdding(true);
    try {
      await request(`/api/v1/aliases/${editing.id}`, {
        method: "PATCH",
        body: {
          target: editTarget,
          active: editing.active,
          kind: editing.kind,
          local_part: editing.local_part,
          sender_logins:
            editing.kind === "catchall"
              ? []
              : parseSenderLogins(editSenderLoginsInput),
        },
      });
      setEditing(null);
      fetchData();
    } catch (err: unknown) {
      setNotice({ variant: "error", message: errorMessage(err) });
    } finally {
      setIsAdding(false);
    }
  };

  const filtered = aliases.filter((a) => {
    if (statusFilter === "active" && !a.active) return false;
    if (statusFilter === "disabled" && a.active) return false;
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      const source = `${a.local_part}@${a.domain_fqdn}`.toLowerCase();
      if (!source.includes(q) && !a.target.toLowerCase().includes(q)) {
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
          {t("page.aliases.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("page.aliases.subtitle")}
        </p>
      </div>

      {/* Create Alias Card */}
      {canWrite && (
        <Card>
        <CardHeader>
          <CardTitle className="text-base">
            {t("page.aliases.create_title")}
          </CardTitle>
          <CardDescription>{t("page.aliases.create_desc")}</CardDescription>
        </CardHeader>
        <CardContent>
          <form
            onSubmit={handleCreate}
            className="grid gap-3 sm:grid-cols-4 items-end"
          >
            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.aliases.field_domain")}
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
              <div className="flex items-center justify-between">
                <label className="text-xs font-medium text-muted-foreground">
                  {t("page.aliases.field_local_part")}
                </label>
                <label className="text-[10px] text-muted-foreground flex items-center gap-1 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={isCatchall}
                    onChange={(e) => {
                      setIsCatchall(e.target.checked);
                      if (e.target.checked) setSenderLoginsInput("");
                    }}
                  />
                  {t("page.aliases.catchall")}
                </label>
              </div>
              <Input
                placeholder={
                  isCatchall
                    ? t("page.aliases.catchall_placeholder")
                    : "contact"
                }
                value={isCatchall ? "" : localPart}
                onChange={(e) => setLocalPart(e.target.value)}
                disabled={isCatchall || domains.length === 0}
                required={!isCatchall}
              />
            </div>

            <div>
              <label className="text-xs font-medium text-muted-foreground">
                {t("page.aliases.field_target")}
              </label>
              <Input
                type="text"
                placeholder="target@example.com, other@example.com"
                value={target}
                onChange={(e) => setTarget(e.target.value)}
                required
                disabled={domains.length === 0}
              />
            </div>

            <Button type="submit" disabled={isAdding || domains.length === 0}>
              <Plus className="h-4 w-4 mr-1" />
              {isAdding ? t("page.aliases.adding") : t("page.aliases.add")}
            </Button>

            <div className="sm:col-span-4">
              <label
                htmlFor="alias-create-senders"
                className="text-xs font-medium text-muted-foreground"
              >
                {t("page.aliases.field_sender_logins")}
              </label>
              <Input
                placeholder="alice@example.com, bob@example.com"
                id="alias-create-senders"
                value={senderLoginsInput}
                onChange={(e) => setSenderLoginsInput(e.target.value)}
                disabled={isCatchall || domains.length === 0}
              />
            </div>
          </form>
        </CardContent>
      </Card>
      )}

      {/* Aliases List Table */}
      <Card>
        <CardHeader className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-base">
              {t("page.aliases.list_title")}
            </CardTitle>
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5" />
                <Input
                  placeholder={t("action.search", {
                    defaultValue: "搜索别名或目标...",
                  })}
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setPage(1);
                  }}
                  className="h-8 pl-8 w-44 text-xs"
                />
              </div>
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
              icon={<Share2 className="h-6 w-6" />}
              title={t("page.aliases.empty")}
            />
          ) : (
            <div className="border rounded-md divide-y">
              {pageItems.map((a) => (
                <div
                  key={a.id}
                  className="p-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <Share2 className="h-5 w-5 text-muted-foreground shrink-0" />
                    <div className="min-w-0">
                      <div className="font-medium flex flex-wrap items-center gap-2 break-all">
                        <span>
                          {a.local_part
                            ? `${a.local_part}@${a.domain_fqdn}`
                            : `@${a.domain_fqdn} (Catchall)`}
                        </span>
                        <span className="text-xs text-muted-foreground">→</span>
                        <span className="text-sm font-semibold text-primary">
                          {a.target}
                        </span>
                      </div>
                      {!!a.sender_logins?.length && (
                        <p className="text-xs text-muted-foreground break-all mt-1">
                          {t("page.aliases.sender_logins", {
                            logins: a.sender_logins.join(", "),
                          })}
                        </p>
                      )}
                      <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-2 mt-1">
                        <Badge variant={a.active ? "success" : "secondary"}>
                          {a.active ? t("status.active") : t("status.disabled")}
                        </Badge>
                        <Badge variant="outline">
                          {t(`alias.kind.${a.kind}`, { defaultValue: a.kind })}
                        </Badge>
                      </div>
                    </div>
                  </div>

                  {canWrite && (
                    <div className="flex gap-2 shrink-0">
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => {
                          setEditing(a);
                          setEditTarget(a.target);
                          setEditSenderLoginsInput(
                            (a.sender_logins || []).join(", "),
                          );
                        }}
                      >
                        {t("action.edit")}
                      </Button>
                      <Button
                        aria-label={t("action.delete")}
                        size="sm"
                        variant="ghost"
                        className="text-destructive hover:bg-destructive/10"
                        onClick={() => setDeleteTarget(a)}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </div>
                  )}
                </div>
              ))}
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

      {/* Edit Alias Dialog */}
      <Dialog
        open={editing !== null}
        onOpenChange={(open) => !open && setEditing(null)}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t("page.aliases.edit_title")}</DialogTitle>
          </DialogHeader>
          {editing && (
            <form onSubmit={saveAlias} className="space-y-4">
              {!!editing.sender_logins?.length &&
                editTarget.trim().toLowerCase() !== editing.target && (
                  <p role="status" className="text-xs text-muted-foreground">
                    {t("page.aliases.sender_grants_revoked_on_edit")}
                  </p>
                )}
              <div className="grid gap-1.5">
                <label
                  htmlFor="alias-edit-target"
                  className="text-xs font-medium"
                >
                  {t("page.aliases.field_target")}
                </label>
                <Input
                  id="alias-edit-target"
                  type="text"
                  value={editTarget}
                  onChange={(e) => {
                    const next = e.target.value;
                    if (
                      next.trim().toLowerCase() !==
                      editTarget.trim().toLowerCase()
                    ) {
                      setEditSenderLoginsInput("");
                    }
                    setEditTarget(next);
                  }}
                  required
                />
              </div>
              <div className="grid gap-1.5">
                <label
                  htmlFor="alias-edit-senders"
                  className="text-xs font-medium"
                >
                  {t("page.aliases.field_sender_logins")}
                </label>
                <Input
                  id="alias-edit-senders"
                  placeholder="alice@example.com, bob@example.com"
                  disabled={editing.kind === "catchall"}
                  value={editSenderLoginsInput}
                  onChange={(e) => setEditSenderLoginsInput(e.target.value)}
                />
              </div>
              <div className="flex items-center gap-2">
                <Checkbox
                  id="alias-edit-active"
                  checked={editing.active}
                  onCheckedChange={(checked) =>
                    setEditing({ ...editing, active: checked === true })
                  }
                />
                <label
                  htmlFor="alias-edit-active"
                  className="text-sm cursor-pointer"
                >
                  {t("state.active")}
                </label>
              </div>
              <DialogFooter className="gap-2">
                <Button
                  variant="outline"
                  type="button"
                  onClick={() => setEditing(null)}
                >
                  {t("action.cancel")}
                </Button>
                <Button type="submit" disabled={isAdding}>
                  {t("action.save")}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t("page.aliases.delete_confirm_title")}
        description={t("page.aliases.delete_confirm")}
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
