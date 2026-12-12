import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link2, Plus, RefreshCw } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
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
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { listPlugins } from "./api";
import {
  approveCapabilityBinding,
  listCapabilityBindings,
  revokeCapabilityBinding,
  type CapabilityBindingsResponse,
} from "./app-platform-api";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import { getPluginId, type ExtendedPluginRecord } from "./types";

type RowStatus = "approved" | "revoked" | "unbound" | "provider_missing";

interface BindingRow {
  key: string;
  caller: string;
  provider: string;
  capability: string;
  status: RowStatus;
  bindingId?: number;
}

/** 能力 ID 形如 cap:<app_id>.<name>@N；只有其所有者应用能提供它。 */
function ownsCapability(capability: string, providerId: string): boolean {
  return capability.startsWith(`cap:${providerId}.`);
}

function declaredProvides(p: ExtendedPluginRecord): string[] {
  return (p.manifest?.provides ?? []).filter((c) => c.startsWith("cap:"));
}

function declaredRequires(p: ExtendedPluginRecord): string[] {
  return p.manifest?.requires ?? [];
}

/** 把绑定列表与依赖声明合成本应用相关的行：已批准 / 已撤销 / 待批准 / 缺提供方。 */
export function buildBindingRows(
  pluginId: string,
  data: CapabilityBindingsResponse,
): BindingRow[] {
  const rows: BindingRow[] = [];
  const seen = new Set<string>();
  const push = (row: BindingRow) => {
    if (seen.has(row.key)) return;
    seen.add(row.key);
    rows.push(row);
  };
  for (const b of data.bindings) {
    if (b.caller_plugin_id !== pluginId && b.provider_plugin_id !== pluginId) {
      continue;
    }
    push({
      key: `${b.caller_plugin_id}|${b.provider_plugin_id}|${b.capability}`,
      caller: b.caller_plugin_id,
      provider: b.provider_plugin_id,
      capability: b.capability,
      status: b.status === "approved" ? "approved" : "revoked",
      bindingId: b.id,
    });
  }
  for (const r of data.requirements) {
    if (r.status === "approved") continue;
    const provider = r.provider_plugin_id ?? "";
    if (r.caller_plugin_id !== pluginId && provider !== pluginId) continue;
    push({
      key: `${r.caller_plugin_id}|${provider}|${r.capability}`,
      caller: r.caller_plugin_id,
      provider,
      capability: r.capability,
      status: r.status === "unbound" ? "unbound" : "provider_missing",
    });
  }
  return rows;
}

const STATUS_VARIANT: Record<
  RowStatus,
  "success" | "secondary" | "warning" | "destructive"
> = {
  approved: "success",
  revoked: "secondary",
  unbound: "warning",
  provider_missing: "destructive",
};

/**
 * 能力绑定（EX-14）：管理员批准「调用方 → 提供方 + 能力」后，调用方才能经 core:broker@1 调用该能力。
 * 列表对有 plugins:read 的管理员可见；批准 / 撤销仅超级管理员，且需 Step-Up。
 */
export function PluginCapabilityBindingsPanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const canManage = usePluginSuperAdmin();
  const errorMessage = useApiErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const { withStepUp, stepUpDialog } = useStepUpRetry();

  const pid = getPluginId(plugin);
  const provides = declaredProvides(plugin);
  const requires = declaredRequires(plugin);

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [data, setData] = useState<CapabilityBindingsResponse>({
    bindings: [],
    requirements: [],
  });
  const [installed, setInstalled] = useState<ExtendedPluginRecord[]>([]);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<BindingRow | null>(null);

  const [addOpen, setAddOpen] = useState(false);
  const [addCaller, setAddCaller] = useState("");
  const [addCapability, setAddCapability] = useState("");
  const [addProvider, setAddProvider] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [bindings, pluginList] = await Promise.all([
        listCapabilityBindings(),
        listPlugins().catch(() => ({
          plugins: [] as ExtendedPluginRecord[],
          devMode: false,
        })),
      ]);
      setData(bindings);
      setInstalled(pluginList.plugins);
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const rows = useMemo(() => buildBindingRows(pid, data), [pid, data]);

  const callers = useMemo(
    () => installed.filter((p) => declaredRequires(p).length > 0),
    [installed],
  );
  const capabilityOptions = useMemo(() => {
    const c = installed.find((p) => getPluginId(p) === addCaller);
    return c ? declaredRequires(c) : [];
  }, [installed, addCaller]);
  const providerOptions = useMemo(
    () =>
      installed.filter(
        (p) =>
          getPluginId(p) !== addCaller &&
          addCapability !== "" &&
          declaredProvides(p).includes(addCapability) &&
          ownsCapability(addCapability, getPluginId(p)),
      ),
    [installed, addCaller, addCapability],
  );

  const openAdd = () => {
    const defaultCaller = requires.length > 0 ? pid : "";
    setAddCaller(defaultCaller);
    setAddCapability("");
    setAddProvider("");
    setAddOpen(true);
  };

  const statusLabel = (s: RowStatus): string => {
    switch (s) {
      case "approved":
        return t("page.plugins.capability_bindings.status_approved");
      case "revoked":
        return t("page.plugins.capability_bindings.status_revoked");
      case "unbound":
        return t("page.plugins.capability_bindings.status_unbound");
      default:
        return t("page.plugins.capability_bindings.status_provider_missing");
    }
  };

  const approve = async (
    caller: string,
    provider: string,
    capability: string,
    key: string,
    reopenOnFailure: boolean,
  ) => {
    setBusyKey(key);
    try {
      await withStepUp((token) =>
        approveCapabilityBinding(
          {
            caller_plugin_id: caller,
            provider_plugin_id: provider,
            capability,
          },
          token,
        ),
      );
      toast.success(t("page.plugins.capability_bindings.approved_toast"));
      await load();
    } catch (err: unknown) {
      if (reopenOnFailure) setAddOpen(true);
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setBusyKey(null);
    }
  };

  const handleAdd = async () => {
    if (!addCaller || !addCapability || !addProvider) return;
    // 先关对话框：Step-Up 对话框不能叠在它上面；失败时带着草稿重新打开。
    setAddOpen(false);
    await approve(
      addCaller,
      addProvider,
      addCapability,
      `add|${addCaller}|${addProvider}|${addCapability}`,
      true,
    );
  };

  const handleRevoke = async () => {
    const target = revokeTarget;
    if (!target || target.bindingId === undefined) return;
    const bindingId = target.bindingId;
    setRevokeTarget(null);
    setBusyKey(target.key);
    try {
      await withStepUp((token) => revokeCapabilityBinding(bindingId, token));
      toast.success(t("page.plugins.capability_bindings.revoked_toast"));
      await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setBusyKey(null);
    }
  };

  const idBadges = (list: string[]) =>
    list.length === 0 ? (
      <span className="text-xs text-muted-foreground">{t("common.none")}</span>
    ) : (
      <div className="flex flex-wrap gap-1.5">
        {list.map((c) => (
          <Badge key={c} variant="secondary" className="font-mono text-[11px]">
            {c}
          </Badge>
        ))}
      </div>
    );

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="capability-bindings-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Link2 className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.capability_bindings.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.capability_bindings.desc")}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={loading}
            onClick={() => void load()}
          >
            <RefreshCw className="mr-1 h-3.5 w-3.5" />
            {t("action.refresh")}
          </Button>
          {canManage && (
            <Button
              type="button"
              size="sm"
              disabled={loading || !!loadError}
              onClick={openAdd}
              data-testid="capability-binding-add-btn"
            >
              <Plus className="mr-1.5 h-3.5 w-3.5" />
              {t("page.plugins.capability_bindings.add")}
            </Button>
          )}
        </div>
      </div>

      <div className="grid gap-3 text-xs sm:grid-cols-2">
        <div className="space-y-1.5">
          <div className="text-muted-foreground">
            {t("page.plugins.capability_bindings.provides")}
          </div>
          {idBadges(provides)}
        </div>
        <div className="space-y-1.5">
          <div className="text-muted-foreground">
            {t("page.plugins.capability_bindings.requires")}
          </div>
          {idBadges(requires)}
        </div>
      </div>

      {loading ? (
        <div className="space-y-2" data-testid="capability-bindings-loading">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-full" />
        </div>
      ) : loadError ? (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.capability_bindings.load_error")}
          message={loadError}
          action={
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void load()}
            >
              <RefreshCw className="mr-1 h-3.5 w-3.5" />
              {t("action.retry")}
            </Button>
          }
        />
      ) : rows.length === 0 ? (
        <p
          className="rounded-md border border-dashed border-border p-4 text-center text-xs text-muted-foreground"
          data-testid="capability-bindings-empty"
        >
          {t("page.plugins.capability_bindings.empty")}
        </p>
      ) : (
        <div className="overflow-hidden rounded-md border border-border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  {t("page.plugins.capability_bindings.col_caller")}
                </TableHead>
                <TableHead>
                  {t("page.plugins.capability_bindings.col_provider")}
                </TableHead>
                <TableHead>
                  {t("page.plugins.capability_bindings.col_capability")}
                </TableHead>
                <TableHead>
                  {t("page.plugins.capability_bindings.col_status")}
                </TableHead>
                {canManage && (
                  <TableHead className="text-right">
                    {t("page.open_platform.plugins.actions")}
                  </TableHead>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((row) => (
                <TableRow
                  key={row.key}
                  data-testid={`capability-binding-row-${row.key}`}
                >
                  <TableCell className="font-mono text-xs">
                    {row.caller}
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {row.provider || "-"}
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {row.capability}
                  </TableCell>
                  <TableCell>
                    <Badge variant={STATUS_VARIANT[row.status]}>
                      {statusLabel(row.status)}
                    </Badge>
                  </TableCell>
                  {canManage && (
                    <TableCell className="text-right">
                      {row.status === "approved" ? (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busyKey === row.key}
                          onClick={() => setRevokeTarget(row)}
                          data-testid={`capability-binding-revoke-${row.bindingId}`}
                        >
                          {t("page.plugins.capability_bindings.revoke")}
                        </Button>
                      ) : row.status === "provider_missing" ? null : (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busyKey === row.key}
                          onClick={() =>
                            void approve(
                              row.caller,
                              row.provider,
                              row.capability,
                              row.key,
                              false,
                            )
                          }
                          data-testid={`capability-binding-approve-${row.key}`}
                        >
                          {t("page.plugins.capability_bindings.approve")}
                        </Button>
                      )}
                    </TableCell>
                  )}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      {!canManage && (
        <p className="text-xs text-muted-foreground">
          {t("error.SUPER_ADMIN_REQUIRED")}
        </p>
      )}

      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {t("page.plugins.capability_bindings.add_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.plugins.capability_bindings.add_desc")}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 text-xs">
            <div className="space-y-1.5">
              <div className="font-medium">
                {t("page.plugins.capability_bindings.col_caller")}
              </div>
              <Select
                name="binding-caller"
                value={addCaller}
                onValueChange={(v) => {
                  setAddCaller(v);
                  setAddCapability("");
                  setAddProvider("");
                }}
              >
                <SelectTrigger data-testid="capability-binding-caller">
                  <SelectValue
                    placeholder={t(
                      "page.plugins.capability_bindings.pick_caller",
                    )}
                  />
                </SelectTrigger>
                <SelectContent>
                  {callers.map((p) => (
                    <SelectItem key={getPluginId(p)} value={getPluginId(p)}>
                      {getPluginId(p)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <div className="font-medium">
                {t("page.plugins.capability_bindings.col_capability")}
              </div>
              <Select
                name="binding-capability"
                value={addCapability}
                disabled={!addCaller}
                onValueChange={(v) => {
                  setAddCapability(v);
                  setAddProvider("");
                }}
              >
                <SelectTrigger data-testid="capability-binding-capability">
                  <SelectValue
                    placeholder={t(
                      "page.plugins.capability_bindings.pick_capability",
                    )}
                  />
                </SelectTrigger>
                <SelectContent>
                  {capabilityOptions.map((c) => (
                    <SelectItem key={c} value={c}>
                      {c}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <div className="font-medium">
                {t("page.plugins.capability_bindings.col_provider")}
              </div>
              <Select
                name="binding-provider"
                value={addProvider}
                disabled={!addCapability}
                onValueChange={setAddProvider}
              >
                <SelectTrigger data-testid="capability-binding-provider">
                  <SelectValue
                    placeholder={t(
                      "page.plugins.capability_bindings.pick_provider",
                    )}
                  />
                </SelectTrigger>
                <SelectContent>
                  {providerOptions.map((p) => (
                    <SelectItem key={getPluginId(p)} value={getPluginId(p)}>
                      {getPluginId(p)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {addCapability !== "" && providerOptions.length === 0 && (
                <p className="text-muted-foreground">
                  {t("page.plugins.capability_bindings.no_provider")}
                </p>
              )}
            </div>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setAddOpen(false)}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              disabled={!addCaller || !addCapability || !addProvider}
              onClick={() => void handleAdd()}
              data-testid="capability-binding-add-confirm"
            >
              {t("page.plugins.capability_bindings.approve")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={revokeTarget !== null}
        onOpenChange={(open) => {
          if (!open) setRevokeTarget(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.plugins.capability_bindings.revoke_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.plugins.capability_bindings.revoke_desc", {
                caller: revokeTarget?.caller ?? "",
                provider: revokeTarget?.provider ?? "",
                capability: revokeTarget?.capability ?? "",
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setRevokeTarget(null)}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={() => void handleRevoke()}
              data-testid="capability-binding-revoke-confirm"
            >
              {t("page.plugins.capability_bindings.revoke")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {stepUpDialog}
    </section>
  );
}
