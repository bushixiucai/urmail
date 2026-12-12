import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  KeyRound,
  Pencil,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { InlineAlert } from "@/components/console";
import { request } from "@/lib/api/client";
import { formatH23DateTime } from "@/lib/format-h23";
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
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  deleteServiceGrant,
  getServiceGrant,
  isHighRiskOrgScope,
  isOrgScope,
  putServiceGrant,
  SERVICE_GRANT_RANGE_KINDS,
  type ServiceGrant,
  type ServiceGrantRangeKind,
} from "./app-platform-api";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import { getPluginId, type ExtendedPluginRecord } from "./types";

interface OrgOption {
  id: number;
  label: string;
}

interface Draft {
  range: ServiceGrantRangeKind;
  domainIds: number[];
  departmentIds: number[];
  groupIds: number[];
  scopes: string[];
}

const EMPTY_DRAFT: Draft = {
  range: "all",
  domainIds: [],
  departmentIds: [],
  groupIds: [],
  scopes: [],
};

function toggle<T>(list: T[], item: T): T[] {
  return list.includes(item) ? list.filter((x) => x !== item) : [...list, item];
}

function draftFromGrant(grant: ServiceGrant | null): Draft {
  if (!grant) return EMPTY_DRAFT;
  return {
    range: grant.range_kind,
    domainIds: grant.domain_ids ?? [],
    departmentIds: grant.department_ids ?? [],
    groupIds: grant.group_ids ?? [],
    scopes: grant.allowed_scopes ?? [],
  };
}

/** 范围种类对应的 i18n key（字面量，便于 i18ncheck 静态发现）。 */
function useRangeLabel() {
  const { t } = useTranslation();
  return (kind: string): string => {
    switch (kind) {
      case "all":
        return t("page.plugins.service_grant.range_all");
      case "domains":
        return t("page.plugins.service_grant.range_domains");
      case "departments":
        return t("page.plugins.service_grant.range_departments");
      case "groups":
        return t("page.plugins.service_grant.range_groups");
      default:
        return kind;
    }
  };
}

/**
 * 应用服务主体授权（EX-31，M1-B 后端）：管理员为应用批准「范围 + 组织级 scope」。
 * 仅超级管理员可见 / 可操作；写入与撤销走 Step-Up。授权随时可撤销，立即对后续访问生效。
 */
export function PluginServiceGrantPanel({
  plugin,
}: {
  plugin: ExtendedPluginRecord;
}) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = useApiErrorMessage();
  const lifecycleErrorMessage = usePluginLifecycleErrorMessage();
  const errorRef = useRef(errorMessage);
  errorRef.current = errorMessage;
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const rangeLabel = useRangeLabel();

  const pid = getPluginId(plugin);
  const approvedOrgScopes = useMemo(
    () => (plugin.approved_scopes ?? []).filter(isOrgScope),
    [plugin.approved_scopes],
  );

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [grant, setGrant] = useState<ServiceGrant | null>(null);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<Draft>(EMPTY_DRAFT);
  const [saving, setSaving] = useState(false);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [revoking, setRevoking] = useState(false);
  const [domains, setDomains] = useState<OrgOption[]>([]);
  const [departments, setDepartments] = useState<OrgOption[]>([]);
  const [groups, setGroups] = useState<OrgOption[]>([]);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      setGrant(await getServiceGrant(pid));
    } catch (err: unknown) {
      setLoadError(errorRef.current(err));
    } finally {
      setLoading(false);
    }
  }, [pid]);

  useEffect(() => {
    if (!isSuperAdmin) return;
    void load();
  }, [isSuperAdmin, load]);

  // 范围选项只在打开编辑器或展示已有授权时才有意义；失败时退化为 #id，不阻塞授权管理。
  useEffect(() => {
    if (!isSuperAdmin) return;
    let cancelled = false;
    void Promise.allSettled([
      request<{
        domains?: Array<{ id: number; fqdn?: string; name?: string }>;
      }>("/api/v1/domains?page_size=100", { cache: "no-store" }),
      request<{ departments?: Array<{ id: number; name?: string }> }>(
        "/api/v1/org/departments",
        { cache: "no-store" },
      ),
      request<{ groups?: Array<{ id: number; name?: string }> }>(
        "/api/v1/org/groups",
        { cache: "no-store" },
      ),
    ]).then(([d, dep, g]) => {
      if (cancelled) return;
      if (d.status === "fulfilled") {
        setDomains(
          (d.value?.domains ?? []).map((x) => ({
            id: x.id,
            label: x.fqdn?.trim() || x.name?.trim() || `#${x.id}`,
          })),
        );
      }
      if (dep.status === "fulfilled") {
        setDepartments(
          (dep.value?.departments ?? []).map((x) => ({
            id: x.id,
            label: x.name?.trim() || `#${x.id}`,
          })),
        );
      }
      if (g.status === "fulfilled") {
        setGroups(
          (g.value?.groups ?? []).map((x) => ({
            id: x.id,
            label: x.name?.trim() || `#${x.id}`,
          })),
        );
      }
    });
    return () => {
      cancelled = true;
    };
  }, [isSuperAdmin]);

  if (!isSuperAdmin) return null;

  const labelFor = (options: OrgOption[], id: number) =>
    options.find((o) => o.id === id)?.label ?? `#${id}`;

  const rangeTargets = (g: ServiceGrant): string[] => {
    switch (g.range_kind) {
      case "domains":
        return g.domain_ids.map((id) => labelFor(domains, id));
      case "departments":
        return g.department_ids.map((id) => labelFor(departments, id));
      case "groups":
        return g.group_ids.map((id) => labelFor(groups, id));
      default:
        return [];
    }
  };

  const startEdit = () => {
    setDraft(draftFromGrant(grant));
    setEditing(true);
  };

  const highRiskSelected = draft.scopes.filter(isHighRiskOrgScope);
  const targetIds =
    draft.range === "domains"
      ? draft.domainIds
      : draft.range === "departments"
        ? draft.departmentIds
        : draft.range === "groups"
          ? draft.groupIds
          : [];
  const draftValid =
    draft.scopes.length > 0 && (draft.range === "all" || targetIds.length > 0);

  const handleSave = async () => {
    if (!draftValid) return;
    setSaving(true);
    try {
      const saved = await withStepUp((token) =>
        putServiceGrant(
          pid,
          {
            range_kind: draft.range,
            domain_ids: draft.range === "domains" ? draft.domainIds : [],
            department_ids:
              draft.range === "departments" ? draft.departmentIds : [],
            group_ids: draft.range === "groups" ? draft.groupIds : [],
            allowed_scopes: draft.scopes,
          },
          token,
        ),
      );
      toast.success(t("page.plugins.service_grant.saved"));
      setEditing(false);
      if (saved) setGrant(saved);
      else await load();
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const handleRevoke = async () => {
    // 先关确认框：Step-Up 对话框不能叠在它上面。
    setRevokeOpen(false);
    setRevoking(true);
    try {
      await withStepUp((token) => deleteServiceGrant(pid, token));
      toast.success(t("page.plugins.service_grant.revoked"));
      setGrant(null);
      setEditing(false);
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(lifecycleErrorMessage(err));
    } finally {
      setRevoking(false);
    }
  };

  const scopeBadge = (scope: string) => (
    <Badge
      key={scope}
      variant={isHighRiskOrgScope(scope) ? "warning" : "secondary"}
      className="font-mono text-[11px]"
      data-testid={`service-grant-scope-${scope}`}
    >
      {isHighRiskOrgScope(scope) && <AlertTriangle className="h-3 w-3" />}
      {scope}
    </Badge>
  );

  const renderTargets = (
    kind: "domains" | "departments" | "groups",
    options: OrgOption[],
    selected: number[],
    onToggle: (id: number) => void,
  ) => {
    const merged = [...options];
    for (const id of selected) {
      if (!merged.some((o) => o.id === id)) {
        merged.push({ id, label: `#${id}` });
      }
    }
    return (
      <div
        className="grid max-h-48 gap-1.5 overflow-y-auto rounded-md border border-border p-3 sm:grid-cols-2"
        data-testid={`service-grant-targets-${kind}`}
      >
        {merged.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            {t("page.plugins.service_grant.targets_empty")}
          </p>
        ) : (
          merged.map((o) => (
            <label
              key={o.id}
              className="flex cursor-pointer items-center gap-2 text-xs"
            >
              <Checkbox
                checked={selected.includes(o.id)}
                onCheckedChange={() => onToggle(o.id)}
                data-testid={`service-grant-target-${kind}-${o.id}`}
              />
              <span className="truncate">{o.label}</span>
            </label>
          ))
        )}
      </div>
    );
  };

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="service-grant-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <KeyRound className="h-4 w-4 text-muted-foreground" />
            {t("page.plugins.service_grant.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("page.plugins.service_grant.desc")}
          </p>
        </div>
        {!loading && !loadError && !editing && (
          <div className="flex items-center gap-2">
            {grant && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => setRevokeOpen(true)}
                data-testid="service-grant-revoke-btn"
              >
                <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                {t("page.plugins.service_grant.revoke")}
              </Button>
            )}
            <Button
              type="button"
              size="sm"
              disabled={approvedOrgScopes.length === 0 && !grant}
              onClick={startEdit}
              data-testid="service-grant-edit-btn"
            >
              <Pencil className="mr-1.5 h-3.5 w-3.5" />
              {grant
                ? t("page.plugins.service_grant.edit")
                : t("page.plugins.service_grant.create")}
            </Button>
          </div>
        )}
      </div>

      {loading ? (
        <div className="space-y-2" data-testid="service-grant-loading">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-2/3" />
        </div>
      ) : loadError ? (
        <InlineAlert
          variant="destructive"
          title={t("page.plugins.service_grant.load_error")}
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
      ) : (
        <>
          {approvedOrgScopes.length === 0 && !grant && (
            <InlineAlert
              variant="info"
              message={t("page.plugins.service_grant.no_approved_scopes")}
            />
          )}

          {!editing && !grant && approvedOrgScopes.length > 0 && (
            <p
              className="text-xs text-muted-foreground"
              data-testid="service-grant-empty"
            >
              {t("page.plugins.service_grant.none")}
            </p>
          )}

          {!editing && grant && (
            <dl
              className="grid grid-cols-1 gap-x-6 gap-y-3 text-xs sm:grid-cols-2"
              data-testid="service-grant-current"
            >
              <div>
                <dt className="text-muted-foreground">
                  {t("page.plugins.service_grant.range")}
                </dt>
                <dd className="mt-1 space-y-1">
                  <div className="font-medium">
                    {rangeLabel(grant.range_kind)}
                  </div>
                  {rangeTargets(grant).length > 0 && (
                    <div className="flex flex-wrap gap-1">
                      {rangeTargets(grant).map((label) => (
                        <Badge
                          key={label}
                          variant="outline"
                          className="text-[11px]"
                        >
                          {label}
                        </Badge>
                      ))}
                    </div>
                  )}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">
                  {t("page.plugins.service_grant.approved_at")}
                </dt>
                <dd className="mt-1">
                  {grant.approved_at
                    ? formatH23DateTime(grant.approved_at)
                    : "-"}
                </dd>
              </div>
              <div className="sm:col-span-2">
                <dt className="text-muted-foreground">
                  {t("page.plugins.service_grant.scopes")}
                </dt>
                <dd className="mt-1 flex flex-wrap gap-1.5">
                  {grant.allowed_scopes.map(scopeBadge)}
                </dd>
              </div>
              {grant.allowed_scopes.some(isHighRiskOrgScope) && (
                <div className="sm:col-span-2">
                  <InlineAlert
                    variant="warning"
                    message={t("page.plugins.service_grant.high_risk_active")}
                  />
                </div>
              )}
            </dl>
          )}

          {editing && (
            <div className="space-y-4" data-testid="service-grant-editor">
              <fieldset className="space-y-2">
                <legend className="text-xs font-medium">
                  {t("page.plugins.service_grant.range")}
                </legend>
                <div className="flex flex-wrap gap-4">
                  {SERVICE_GRANT_RANGE_KINDS.map((kind) => (
                    <label
                      key={kind}
                      className="inline-flex cursor-pointer items-center gap-2 text-xs"
                    >
                      <input
                        type="radio"
                        name={`service-grant-range-${pid}`}
                        checked={draft.range === kind}
                        onChange={() =>
                          setDraft((d) => ({ ...d, range: kind }))
                        }
                        data-testid={`service-grant-range-${kind}`}
                      />
                      {rangeLabel(kind)}
                    </label>
                  ))}
                </div>
                {draft.range === "domains" &&
                  renderTargets("domains", domains, draft.domainIds, (id) =>
                    setDraft((d) => ({
                      ...d,
                      domainIds: toggle(d.domainIds, id),
                    })),
                  )}
                {draft.range === "departments" &&
                  renderTargets(
                    "departments",
                    departments,
                    draft.departmentIds,
                    (id) =>
                      setDraft((d) => ({
                        ...d,
                        departmentIds: toggle(d.departmentIds, id),
                      })),
                  )}
                {draft.range === "groups" &&
                  renderTargets("groups", groups, draft.groupIds, (id) =>
                    setDraft((d) => ({
                      ...d,
                      groupIds: toggle(d.groupIds, id),
                    })),
                  )}
              </fieldset>

              <fieldset className="space-y-2">
                <legend className="text-xs font-medium">
                  {t("page.plugins.service_grant.scopes")}
                </legend>
                <p className="text-xs text-muted-foreground">
                  {t("page.plugins.service_grant.scopes_hint")}
                </p>
                <div className="grid gap-1.5 sm:grid-cols-2">
                  {Array.from(
                    new Set([...approvedOrgScopes, ...draft.scopes]),
                  ).map((scope) => {
                    const approved = approvedOrgScopes.includes(scope);
                    return (
                      <label
                        key={scope}
                        className="flex cursor-pointer items-center gap-2 rounded-md border border-border px-2.5 py-1.5 text-xs"
                      >
                        <Checkbox
                          checked={draft.scopes.includes(scope)}
                          disabled={!approved && !draft.scopes.includes(scope)}
                          onCheckedChange={() =>
                            setDraft((d) => ({
                              ...d,
                              scopes: toggle(d.scopes, scope),
                            }))
                          }
                          data-testid={`service-grant-scope-option-${scope}`}
                        />
                        <span className="min-w-0 flex-1 truncate font-mono">
                          {scope}
                        </span>
                        {isHighRiskOrgScope(scope) && (
                          <Badge variant="warning" className="text-[10px]">
                            {t("page.plugins.service_grant.high_risk")}
                          </Badge>
                        )}
                        {!approved && (
                          <Badge variant="outline" className="text-[10px]">
                            {t("page.plugins.service_grant.not_approved")}
                          </Badge>
                        )}
                      </label>
                    );
                  })}
                </div>
              </fieldset>

              {highRiskSelected.length > 0 && (
                <InlineAlert
                  variant="warning"
                  title={t("page.plugins.service_grant.high_risk_title")}
                  message={
                    draft.range === "all"
                      ? t("page.plugins.service_grant.high_risk_all", {
                          scopes: highRiskSelected.join(", "),
                        })
                      : t("page.plugins.service_grant.high_risk_scoped", {
                          scopes: highRiskSelected.join(", "),
                        })
                  }
                />
              )}

              <div className="flex justify-end gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={saving}
                  onClick={() => setEditing(false)}
                >
                  {t("action.cancel")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={saving || !draftValid}
                  onClick={() => void handleSave()}
                  data-testid="service-grant-save-btn"
                >
                  {saving ? t("common.saving") : t("action.save")}
                </Button>
              </div>
            </div>
          )}
        </>
      )}

      <Dialog open={revokeOpen} onOpenChange={setRevokeOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("page.plugins.service_grant.revoke_title")}
            </DialogTitle>
            <DialogDescription>
              {t("page.plugins.service_grant.revoke_desc")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={revoking}
              onClick={() => setRevokeOpen(false)}
            >
              {t("action.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={revoking}
              onClick={() => void handleRevoke()}
              data-testid="service-grant-revoke-confirm"
            >
              {t("page.plugins.service_grant.revoke_confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {stepUpDialog}
    </section>
  );
}
