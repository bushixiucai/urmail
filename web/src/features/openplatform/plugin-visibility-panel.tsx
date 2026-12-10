import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Eye, Save } from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { cn } from "@/lib/utils";

export type PluginVisibilityMode =
  "all" | "domains" | "departments" | "groups" | "custom";

export interface PluginVisibilityPolicy {
  plugin_id?: string;
  visibility_mode: PluginVisibilityMode;
  domain_ids?: number[];
  department_ids?: number[];
  group_ids?: number[];
  deny_all?: boolean;
  denied_domain_ids?: number[];
  denied_department_ids?: number[];
  denied_group_ids?: number[];
}

export interface PluginVisibilityPanelProps {
  policyEndpoint?: string;
  pluginId: string;
  builtin?: boolean;
  pluginName?: string;
  canWrite?: boolean;
  onSaved?: (policy: PluginVisibilityPolicy) => void;
  className?: string;
}

interface VisibilityOption {
  id: number;
  label: string;
}

const VISIBILITY_MODES: PluginVisibilityMode[] = [
  "all",
  "domains",
  "departments",
  "groups",
  "custom",
];

function normalizeVisibilityMode(raw: unknown): PluginVisibilityMode {
  if (
    raw === "all" ||
    raw === "domains" ||
    raw === "departments" ||
    raw === "groups" ||
    raw === "custom"
  ) {
    return raw;
  }
  return "all";
}

function normalizeIdArray(raw: unknown): number[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<number>();
  const out: number[] = [];
  for (const item of raw) {
    const num = typeof item === "number" ? item : Number(item);
    if (Number.isInteger(num) && num > 0 && !seen.has(num)) {
      seen.add(num);
      out.push(num);
    }
  }
  return out;
}

function toggleId(list: number[], id: number): number[] {
  return list.includes(id) ? list.filter((x) => x !== id) : [...list, id];
}

export function PluginVisibilityPanel({
  policyEndpoint,
  pluginId,
  pluginName,
  builtin = false,
  canWrite = true,
  onSaved,
  className,
}: PluginVisibilityPanelProps) {
  const { t } = useTranslation();
  const tRef = useRef(t);
  tRef.current = t;
  const formatError = useApiErrorMessage();
  const formatErrorRef = useRef(formatError);
  formatErrorRef.current = formatError;

  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [mode, setMode] = useState<PluginVisibilityMode>("all");
  const [domainIds, setDomainIds] = useState<number[]>([]);
  const [departmentIds, setDepartmentIds] = useState<number[]>([]);
  const [groupIds, setGroupIds] = useState<number[]>([]);

  const policyPath =
    policyEndpoint ??
    `/api/v1/${builtin ? "apps/builtin" : "plugins"}/${encodeURIComponent(pluginId)}/visibility`;
  const [denyAll, setDenyAll] = useState(false);
  const [deniedDomains, setDeniedDomains] = useState<number[]>([]);
  const [deniedDepartments, setDeniedDepartments] = useState<number[]>([]);
  const [deniedGroups, setDeniedGroups] = useState<number[]>([]);

  const [domainOptions, setDomainOptions] = useState<VisibilityOption[]>([]);
  const [departmentOptions, setDepartmentOptions] = useState<
    VisibilityOption[]
  >([]);
  const [groupOptions, setGroupOptions] = useState<VisibilityOption[]>([]);

  const loadPolicyAndOptions = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const [policyRes, domainsRes, deptsRes, groupsRes] =
        await Promise.allSettled([
          request<PluginVisibilityPolicy>(policyPath, { cache: "no-store" }),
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
        ]);

      if (policyRes.status === "rejected") {
        throw policyRes.reason;
      }

      const res = policyRes.value;
      setMode(normalizeVisibilityMode(res?.visibility_mode));
      setDomainIds(normalizeIdArray(res?.domain_ids));
      setDepartmentIds(normalizeIdArray(res?.department_ids));
      setGroupIds(normalizeIdArray(res?.group_ids));
      setDenyAll(Boolean(res?.deny_all));
      setDeniedDomains(normalizeIdArray(res?.denied_domain_ids));
      setDeniedDepartments(normalizeIdArray(res?.denied_department_ids));
      setDeniedGroups(normalizeIdArray(res?.denied_group_ids));

      if (domainsRes.status === "fulfilled") {
        const list = Array.isArray(domainsRes.value?.domains)
          ? domainsRes.value.domains
          : [];
        setDomainOptions(
          list
            .filter((d) => typeof d.id === "number" && d.id > 0)
            .map((d) => ({
              id: d.id,
              label: d.fqdn?.trim() || d.name?.trim() || `#${d.id}`,
            })),
        );
      }

      if (deptsRes.status === "fulfilled") {
        const list = Array.isArray(deptsRes.value?.departments)
          ? deptsRes.value.departments
          : [];
        setDepartmentOptions(
          list
            .filter((d) => typeof d.id === "number" && d.id > 0)
            .map((d) => ({
              id: d.id,
              label: d.name?.trim() || `#${d.id}`,
            })),
        );
      }

      if (groupsRes.status === "fulfilled") {
        const list = Array.isArray(groupsRes.value?.groups)
          ? groupsRes.value.groups
          : [];
        setGroupOptions(
          list
            .filter((g) => typeof g.id === "number" && g.id > 0)
            .map((g) => ({
              id: g.id,
              label: g.name?.trim() || `#${g.id}`,
            })),
        );
      }
    } catch (err) {
      setLoadError(
        formatErrorRef.current(err) ||
          tRef.current("page.open_platform.plugins.visibility_load_error"),
      );
    } finally {
      setLoading(false);
    }
  }, [policyPath]);

  useEffect(() => {
    void loadPolicyAndOptions();
  }, [loadPolicyAndOptions]);

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (!canWrite) return;
    setSaving(true);
    try {
      const nextDomainIds =
        mode === "domains" || mode === "custom" ? domainIds : [];
      const nextDepartmentIds =
        mode === "departments" || mode === "custom" ? departmentIds : [];
      const nextGroupIds =
        mode === "groups" || mode === "custom" ? groupIds : [];

      const denied = {
        ...(denyAll && { deny_all: true }),
        ...(deniedDomains.length > 0 && { denied_domain_ids: deniedDomains }),
        ...(deniedDepartments.length > 0 && {
          denied_department_ids: deniedDepartments,
        }),
        ...(deniedGroups.length > 0 && { denied_group_ids: deniedGroups }),
      };
      const saved = await request<PluginVisibilityPolicy>(policyPath, {
        method: "PUT",
        body: {
          visibility_mode: mode,
          domain_ids: nextDomainIds,
          department_ids: nextDepartmentIds,
          group_ids: nextGroupIds,
          ...denied,
        },
      });

      const resolvedPolicy: PluginVisibilityPolicy = {
        ...denied,
        plugin_id: saved?.plugin_id ?? pluginId,
        visibility_mode: normalizeVisibilityMode(
          saved?.visibility_mode ?? mode,
        ),
        domain_ids:
          saved?.domain_ids !== undefined
            ? normalizeIdArray(saved.domain_ids)
            : nextDomainIds,
        department_ids:
          saved?.department_ids !== undefined
            ? normalizeIdArray(saved.department_ids)
            : nextDepartmentIds,
        group_ids:
          saved?.group_ids !== undefined
            ? normalizeIdArray(saved.group_ids)
            : nextGroupIds,
      };
      setMode(resolvedPolicy.visibility_mode);
      setDomainIds(resolvedPolicy.domain_ids ?? []);
      setDepartmentIds(resolvedPolicy.department_ids ?? []);
      setGroupIds(resolvedPolicy.group_ids ?? []);
      toast.success(t("page.open_platform.plugins.visibility_saved"));
      onSaved?.(resolvedPolicy);
    } catch (err) {
      toast.error(
        formatErrorRef.current(err) ||
          t("page.open_platform.plugins.visibility_save_error"),
      );
    } finally {
      setSaving(false);
    }
  };

  const renderTargetSection = (
    kind:
      | "domains"
      | "departments"
      | "groups"
      | "denied_domains"
      | "denied_departments"
      | "denied_groups",
    title: string,
    options: VisibilityOption[],
    selectedIds: number[],
    onToggle: (id: number) => void,
  ) => {
    const mergedOptions: VisibilityOption[] = [...options];
    for (const id of selectedIds) {
      if (!mergedOptions.some((opt) => opt.id === id)) {
        mergedOptions.push({ id, label: `#${id}` });
      }
    }

    return (
      <div
        key={kind}
        className="space-y-2 rounded-md border border-border p-3"
        data-testid={`plugin-visibility-${kind}-section`}
      >
        <div className="flex items-center justify-between">
          <span className="text-xs font-medium text-foreground">{title}</span>
          <Badge variant="secondary" className="text-[11px]">
            {selectedIds.length}
          </Badge>
        </div>
        {mergedOptions.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            {t("page.open_platform.plugins.visibility_targets_empty")}
          </p>
        ) : (
          <div className="grid gap-2 sm:grid-cols-2">
            {mergedOptions.map((opt) => {
              const checked = selectedIds.includes(opt.id);
              return (
                <label
                  key={opt.id}
                  className="flex cursor-pointer items-center gap-2 rounded px-1.5 py-1 text-xs hover:bg-muted/50"
                >
                  <Checkbox
                    checked={checked}
                    disabled={!canWrite}
                    onCheckedChange={() => onToggle(opt.id)}
                    data-testid={`plugin-visibility-${kind}-option-${opt.id}`}
                  />
                  <span className="truncate">{opt.label}</span>
                </label>
              );
            })}
          </div>
        )}
      </div>
    );
  };

  return (
    <Card
      data-testid={`plugin-visibility-panel-${pluginId}`}
      className={cn("border-border", className)}
    >
      <CardHeader className="space-y-1">
        <CardTitle className="flex items-center gap-2 text-base">
          <Eye className="h-4 w-4 text-primary" />
          {t("page.open_platform.plugins.visibility_title")}
        </CardTitle>
        <CardDescription>
          {t("page.open_platform.plugins.visibility_desc", {
            name: pluginName || pluginId,
          })}
        </CardDescription>
      </CardHeader>

      {loading ? (
        <CardContent
          className="space-y-3"
          data-testid="plugin-visibility-loading"
        >
          <Skeleton className="h-9 w-64" />
          <Skeleton className="h-9 w-full" />
        </CardContent>
      ) : loadError ? (
        <CardContent className="space-y-3">
          <p className="text-sm text-destructive">{loadError}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadPolicyAndOptions()}
          >
            {t("page.open_platform.plugins.visibility_retry")}
          </Button>
        </CardContent>
      ) : (
        <form onSubmit={handleSubmit}>
          <CardContent className="space-y-4">
            <div className="space-y-1.5">
              <label
                htmlFor={`visibility-mode-${pluginId}`}
                className="text-xs font-medium text-foreground"
              >
                {t("page.open_platform.plugins.visibility_mode_label")}
              </label>
              <Select
                value={mode}
                disabled={!canWrite}
                onValueChange={(value) =>
                  setMode(normalizeVisibilityMode(value))
                }
              >
                <SelectTrigger
                  id={`visibility-mode-${pluginId}`}
                  data-testid="plugin-visibility-mode-select"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {VISIBILITY_MODES.map((item) => (
                    <SelectItem
                      key={item}
                      value={item}
                      data-testid={`plugin-visibility-mode-option-${item}`}
                    >
                      {t(`page.open_platform.plugins.visibility_mode.${item}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">
                {t(`page.open_platform.plugins.visibility_mode_hint.${mode}`)}
              </p>
            </div>

            {(mode === "domains" || mode === "custom") &&
              renderTargetSection(
                "domains",
                t("page.open_platform.plugins.visibility_mode.domains"),
                domainOptions,
                domainIds,
                (id) => setDomainIds((prev) => toggleId(prev, id)),
              )}

            {(mode === "departments" || mode === "custom") &&
              renderTargetSection(
                "departments",
                t("page.open_platform.plugins.visibility_mode.departments"),
                departmentOptions,
                departmentIds,
                (id) => setDepartmentIds((prev) => toggleId(prev, id)),
              )}

            {(mode === "groups" || mode === "custom") &&
              renderTargetSection(
                "groups",
                t("page.open_platform.plugins.visibility_mode.groups"),
                groupOptions,
                groupIds,
                (id) => setGroupIds((prev) => toggleId(prev, id)),
              )}
            <details className="space-y-3">
              <summary className="cursor-pointer text-sm font-medium">
                {t("workspace.apps.denied_audience")}
              </summary>
              <label className="flex items-center gap-2 text-sm">
                <Checkbox
                  checked={denyAll}
                  disabled={!canWrite}
                  onCheckedChange={(value) => setDenyAll(value === true)}
                />
                {t("workspace.apps.deny_all")}
              </label>
              {renderTargetSection(
                "denied_domains",
                t("page.open_platform.plugins.visibility_mode.domains"),
                domainOptions,
                deniedDomains,
                (id) => setDeniedDomains((ids) => toggleId(ids, id)),
              )}
              {renderTargetSection(
                "denied_departments",
                t("page.open_platform.plugins.visibility_mode.departments"),
                departmentOptions,
                deniedDepartments,
                (id) => setDeniedDepartments((ids) => toggleId(ids, id)),
              )}
              {renderTargetSection(
                "denied_groups",
                t("page.open_platform.plugins.visibility_mode.groups"),
                groupOptions,
                deniedGroups,
                (id) => setDeniedGroups((ids) => toggleId(ids, id)),
              )}
            </details>
          </CardContent>

          {canWrite && (
            <CardFooter className="justify-end border-t border-border pt-4">
              <Button
                type="submit"
                size="sm"
                disabled={saving}
                data-testid="plugin-visibility-save-btn"
              >
                <Save className="mr-1.5 h-4 w-4" />
                {saving
                  ? t("page.open_platform.plugins.visibility_saving")
                  : t("page.open_platform.plugins.visibility_save")}
              </Button>
            </CardFooter>
          )}
        </form>
      )}
    </Card>
  );
}
