import { useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw, Repeat2 } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "@/features/plugins/plugin-lifecycle";
import {
  getSyncPolicy,
  putSyncPolicy,
  SYNC_POLICY_BOUNDS,
  type SyncPolicy,
  type SyncPolicyNumberField,
} from "./sync-policy-api";
import { SyncLinksTable } from "./sync-policy-links";

export const SYNC_POLICY_QUERY_KEY = ["console", "workspace-sync", "policy"];

interface FieldDef {
  name: SyncPolicyNumberField;
  labelKey: string;
  hintKey?: string;
}

interface GroupDef {
  id: string;
  titleKey: string;
  descKey: string;
  fields: FieldDef[];
}

/** 数值字段按主题分组；标签键以字面量出现（i18ncheck 据此判定「在用」）。 */
const GROUPS: GroupDef[] = [
  {
    id: "link",
    titleKey: "console.sync.policy.group.link",
    descKey: "console.sync.policy.group.link_desc",
    fields: [
      {
        name: "max_items_per_link",
        labelKey: "console.sync.policy.field.max_items_per_link",
      },
      {
        name: "max_pending_per_link",
        labelKey: "console.sync.policy.field.max_pending_per_link",
      },
      {
        name: "poll_interval_seconds",
        labelKey: "console.sync.policy.field.poll_interval_seconds",
      },
    ],
  },
  {
    id: "delete",
    titleKey: "console.sync.policy.group.delete",
    descKey: "console.sync.policy.group.delete_desc",
    fields: [
      {
        name: "mass_delete_percent",
        labelKey: "console.sync.policy.field.mass_delete_percent",
      },
      {
        name: "mass_delete_floor",
        labelKey: "console.sync.policy.field.mass_delete_floor",
      },
      {
        name: "daily_delete_cap",
        labelKey: "console.sync.policy.field.daily_delete_cap",
      },
      {
        name: "delete_grace_seconds",
        labelKey: "console.sync.policy.field.delete_grace_seconds",
      },
    ],
  },
  {
    id: "notify",
    titleKey: "console.sync.policy.group.notify",
    descKey: "console.sync.policy.group.notify_desc",
    fields: [
      {
        name: "notify_grace_seconds",
        labelKey: "console.sync.policy.field.notify_grace_seconds",
      },
      {
        name: "notify_daily_recipients_mailbox",
        labelKey: "console.sync.policy.field.notify_daily_recipients_mailbox",
      },
      {
        name: "notify_daily_recipients_tenant",
        labelKey: "console.sync.policy.field.notify_daily_recipients_tenant",
      },
      {
        name: "notify_cold_recipients_daily",
        labelKey: "console.sync.policy.field.notify_cold_recipients_daily",
      },
      {
        name: "notify_burst_recipients_10m",
        labelKey: "console.sync.policy.field.notify_burst_recipients_10m",
      },
      {
        name: "notify_breaker_recipients_1h",
        labelKey: "console.sync.policy.field.notify_breaker_recipients_1h",
      },
      {
        name: "notify_batch_max_events",
        labelKey: "console.sync.policy.field.notify_batch_max_events",
      },
    ],
  },
];

function parseHosts(text: string): string[] {
  const seen = new Set<string>();
  for (const line of text.split(/[\n,]/)) {
    const host = line.trim().toLowerCase();
    if (host) seen.add(host);
  }
  return [...seen];
}

function sameHosts(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((h, i) => h === b[i]);
}

/**
 * 租户级「可写来源同步」策略（设计 §10 第 2 层 + §15.2 外发限额）。
 * 实例级总开关（URMAIL_SYNC_WRITABLE_ENABLED）只能由运维通过环境变量设置，这里只读展示其效果；
 * 保存走 Step-Up，仅超级管理员可见；所有阈值的硬上限由数据库 CHECK 兜底。
 */
export function SyncPolicyPanel() {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = usePluginLifecycleErrorMessage();
  const queryClient = useQueryClient();
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const formId = useId();

  const query = useQuery({
    queryKey: SYNC_POLICY_QUERY_KEY,
    queryFn: getSyncPolicy,
    enabled: isSuperAdmin,
    refetchOnWindowFocus: false,
  });
  const policy = query.data;

  const [draft, setDraft] = useState<Partial<SyncPolicy>>({});
  const [hostsText, setHostsText] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const value = <K extends keyof SyncPolicy>(key: K): SyncPolicy[K] =>
    (draft[key] ?? policy?.[key]) as SyncPolicy[K];

  const hostsList = useMemo(
    () => (hostsText === null ? null : parseHosts(hostsText)),
    [hostsText],
  );

  /** 只发送与服务端不同的字段（局部更新）。 */
  const patch = useMemo<Partial<SyncPolicy>>(() => {
    if (!policy) return {};
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(draft)) {
      if (v !== undefined && v !== policy[k as keyof SyncPolicy]) out[k] = v;
    }
    if (hostsList && !sameHosts(hostsList, policy.direct_dav_hosts ?? [])) {
      out.direct_dav_hosts = hostsList;
    }
    return out as Partial<SyncPolicy>;
  }, [draft, hostsList, policy]);

  const outOfBounds = useMemo(() => {
    const bad: SyncPolicyNumberField[] = [];
    for (const [k, v] of Object.entries(patch)) {
      const b = SYNC_POLICY_BOUNDS[k as SyncPolicyNumberField];
      if (b && (typeof v !== "number" || v < b.min || v > b.max)) {
        bad.push(k as SyncPolicyNumberField);
      }
    }
    return bad;
  }, [patch]);

  if (!isSuperAdmin) return null;

  const dirty = Object.keys(patch).length > 0;

  const save = async () => {
    if (!dirty || outOfBounds.length > 0) return;
    setSaving(true);
    try {
      const saved = await withStepUp((token) => putSyncPolicy(patch, token), {
        proactive: false,
      });
      queryClient.setQueryData(SYNC_POLICY_QUERY_KEY, saved);
      setDraft({});
      setHostsText(null);
      toast.success(t("console.sync.policy.saved"));
    } catch (err: unknown) {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const numberInput = (f: FieldDef) => {
    const bounds = SYNC_POLICY_BOUNDS[f.name];
    const current = value(f.name) as number;
    const invalid = outOfBounds.includes(f.name);
    const inputId = `${formId}-${f.name}`;
    return (
      <div key={f.name} className="grid gap-1">
        <label htmlFor={inputId} className="text-xs font-medium">
          {t(f.labelKey)}
        </label>
        <Input
          id={inputId}
          type="number"
          inputMode="numeric"
          min={bounds.min}
          max={bounds.max}
          step={1}
          value={Number.isFinite(current) ? current : ""}
          aria-invalid={invalid || undefined}
          aria-describedby={`${inputId}-range`}
          data-testid={`sync-policy-${f.name}`}
          onChange={(e) => {
            const n = e.target.value === "" ? NaN : Number(e.target.value);
            setDraft((d) => ({ ...d, [f.name]: n }));
          }}
          className="font-mono text-xs"
        />
        <span
          id={`${inputId}-range`}
          className={
            invalid
              ? "text-[11px] text-[var(--um-danger-text)]"
              : "text-[11px] text-muted-foreground"
          }
        >
          {t("console.sync.policy.range", {
            min: bounds.min,
            max: bounds.max,
          })}
        </span>
      </div>
    );
  };

  return (
    <section
      className="space-y-5 rounded-lg border border-border bg-card p-5"
      data-testid="sync-policy-panel"
      aria-labelledby={`${formId}-title`}
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h2
            id={`${formId}-title`}
            className="flex items-center gap-2 text-base font-semibold"
          >
            <Repeat2 className="h-4 w-4 text-primary" aria-hidden="true" />
            {t("console.sync.policy.title")}
          </h2>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("console.sync.policy.desc")}
          </p>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
          {t("action.refresh")}
        </Button>
      </div>

      {query.isLoading ? (
        <div className="space-y-2" data-testid="sync-policy-loading">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-2/3" />
        </div>
      ) : query.isError || !policy ? (
        <InlineAlert
          variant="destructive"
          title={t("console.sync.policy.load_error")}
          message={errorMessage(query.error)}
        />
      ) : (
        <>
          <InlineAlert
            variant="info"
            message={t("console.sync.policy.instance_note")}
          />

          <div className="grid gap-4 sm:grid-cols-2">
            <label className="flex items-start gap-3 rounded-md border border-border p-3">
              <Switch
                checked={Boolean(value("writable_enabled"))}
                onCheckedChange={(v) =>
                  setDraft((d) => ({ ...d, writable_enabled: v }))
                }
                aria-label={t("console.sync.policy.writable_enabled")}
                data-testid="sync-policy-writable_enabled"
              />
              <span className="grid gap-0.5 text-xs">
                <span className="font-medium">
                  {t("console.sync.policy.writable_enabled")}
                </span>
                <span className="text-muted-foreground">
                  {t("console.sync.policy.writable_enabled_desc")}
                </span>
              </span>
            </label>
            <label className="flex items-start gap-3 rounded-md border border-border p-3">
              <Switch
                checked={Boolean(value("scheduling_edit_enabled"))}
                onCheckedChange={(v) =>
                  setDraft((d) => ({ ...d, scheduling_edit_enabled: v }))
                }
                aria-label={t("console.sync.policy.scheduling_edit_enabled")}
                data-testid="sync-policy-scheduling_edit_enabled"
              />
              <span className="grid gap-0.5 text-xs">
                <span className="font-medium">
                  {t("console.sync.policy.scheduling_edit_enabled")}
                </span>
                <span className="text-muted-foreground">
                  {t("console.sync.policy.scheduling_edit_enabled_desc")}
                </span>
              </span>
            </label>
          </div>

          <fieldset className="space-y-2">
            <legend className="text-xs font-semibold">
              {t("console.sync.policy.direct_dav")}
            </legend>
            <p className="text-xs text-muted-foreground">
              {t("console.sync.policy.direct_dav_desc")}
            </p>
            <div className="flex flex-wrap gap-4">
              {(["off", "allowlist"] as const).map((mode) => (
                <label
                  key={mode}
                  className="inline-flex cursor-pointer items-center gap-2 text-xs"
                >
                  <input
                    type="radio"
                    name={`${formId}-direct-dav`}
                    checked={value("direct_dav_writable") === mode}
                    onChange={() =>
                      setDraft((d) => ({ ...d, direct_dav_writable: mode }))
                    }
                    data-testid={`sync-policy-direct-${mode}`}
                  />
                  {mode === "off"
                    ? t("console.sync.policy.direct_dav_off")
                    : t("console.sync.policy.direct_dav_allowlist")}
                </label>
              ))}
            </div>
            {value("direct_dav_writable") === "allowlist" && (
              <div className="grid gap-1">
                <label
                  htmlFor={`${formId}-hosts`}
                  className="text-xs font-medium"
                >
                  {t("console.sync.policy.direct_dav_hosts")}
                </label>
                <Textarea
                  id={`${formId}-hosts`}
                  rows={4}
                  spellCheck={false}
                  value={
                    hostsText ?? (policy.direct_dav_hosts ?? []).join("\n")
                  }
                  onChange={(e) => setHostsText(e.target.value)}
                  placeholder="dav.example.com"
                  className="font-mono text-xs"
                  data-testid="sync-policy-direct-hosts"
                />
                <span className="text-[11px] text-muted-foreground">
                  {t("console.sync.policy.direct_dav_hosts_hint")}
                </span>
              </div>
            )}
          </fieldset>

          {GROUPS.map((group) => (
            <fieldset key={group.id} className="space-y-2">
              <legend className="text-xs font-semibold">
                {t(group.titleKey)}
              </legend>
              <p className="text-xs text-muted-foreground">
                {t(group.descKey)}
              </p>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                {group.fields.map(numberInput)}
              </div>
            </fieldset>
          ))}

          <div className="flex flex-wrap items-center gap-3">
            <Button
              type="button"
              size="sm"
              disabled={!dirty || outOfBounds.length > 0 || saving}
              onClick={() => void save()}
              data-testid="sync-policy-save"
            >
              {t("console.sync.policy.save")}
            </Button>
            {dirty && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={saving}
                onClick={() => {
                  setDraft({});
                  setHostsText(null);
                }}
              >
                {t("action.reset")}
              </Button>
            )}
            <span className="text-[11px] text-muted-foreground">
              {t("console.sync.policy.stepup_note")}
            </span>
          </div>
        </>
      )}

      <SyncLinksTable />
      {stepUpDialog}
    </section>
  );
}
