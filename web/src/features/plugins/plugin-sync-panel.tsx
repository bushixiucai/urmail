import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueryClient, useQuery } from "@tanstack/react-query";
import { AlertTriangle, PauseCircle, Repeat2 } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { toast } from "@/components/ui/toast";
import {
  isStepUpCancelled,
  useStepUpRetry,
} from "@/features/openplatform/use-step-up-retry";
import {
  listSyncLinks,
  pausePluginSync,
  type AdminSyncLink,
} from "@/features/system/sync-policy-api";
import { SyncDiagnosticsPanel } from "@/features/system/sync-diagnostics";
import {
  SYNC_LINKS_QUERY_KEY,
  SyncLinksTable,
} from "@/features/system/sync-policy-links";
import { safeText } from "@/features/workspace/sync/sync-labels";
import {
  usePluginLifecycleErrorMessage,
  usePluginSuperAdmin,
} from "./plugin-lifecycle";
import { getPluginId, type ExtendedPluginRecord } from "./types";

/** 可写来源契约 ID（providers.ext 下）与其写 scope（高风险）。 */
const SYNC_CONTRACTS = [
  {
    id: "source.calendar.sync@1",
    kind: "calendar",
    writeScope: "source.calendar:write",
  },
  {
    id: "source.contacts.sync@1",
    kind: "contacts",
    writeScope: "source.contacts:write",
  },
] as const;

interface SyncDecl {
  id: string;
  source_id: string;
  features?: string[];
  max_batch?: number;
  max_ops_per_minute?: number;
  item_max_bytes?: number;
}

/** 契约种类 → 标签（字面量 key，i18ncheck 据此判定「在用」）。 */
const CONTRACT_KIND_KEYS = {
  calendar: "console.sync.plugin.kind_calendar",
  contacts: "console.sync.plugin.kind_contacts",
} as const;

/** 声明特性 → 标签（封闭枚举；未知特性按文本回显）。 */
const FEATURE_KEYS: Record<string, string> = {
  changes: "console.sync.plugin.feature.changes",
  etag: "console.sync.plugin.feature.etag",
  delete: "console.sync.plugin.feature.delete",
  multiget: "console.sync.plugin.feature.multiget",
};

function readDecls(plugin: ExtendedPluginRecord, contract: string): SyncDecl[] {
  const ext = (
    plugin.manifest?.providers as { ext?: Record<string, unknown> } | undefined
  )?.ext;
  const raw = ext?.[contract];
  if (!Array.isArray(raw)) return [];
  return raw.filter(
    (d): d is SyncDecl =>
      typeof d === "object" &&
      d !== null &&
      typeof (d as SyncDecl).id === "string",
  );
}

function breakerOpen(link: AdminSyncLink): boolean {
  return (
    link.state_reason === "BREAKER_OPEN" ||
    link.state_reason === "NOTIFY_BREAKER"
  );
}

/**
 * 应用详情「集成」页的可写来源同步面板（设计 §11 / §17.2）：
 * - 展示清单里的 sync 契约声明（来源、特性、速率上限）；
 * - 写 scope（高风险）的批准状态：批准 / 撤销沿用「权限」页的重新批准流程，这里只展示结果；
 * - 该应用的链路状态：熔断、失败队列（死信）计数；
 * - 「暂停该应用的全部链路」（Step-Up，仅超级管理员）。
 */
export function PluginSyncPanel({ plugin }: { plugin: ExtendedPluginRecord }) {
  const { t } = useTranslation();
  const isSuperAdmin = usePluginSuperAdmin();
  const errorMessage = usePluginLifecycleErrorMessage();
  const queryClient = useQueryClient();
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  const [pauseOpen, setPauseOpen] = useState(false);
  const pid = getPluginId(plugin);

  const contracts = useMemo(
    () =>
      SYNC_CONTRACTS.map((c) => ({
        ...c,
        decls: readDecls(plugin, c.id),
      })).filter((c) => c.decls.length > 0),
    [plugin],
  );
  const declares = contracts.length > 0;

  const linksQuery = useQuery({
    queryKey: SYNC_LINKS_QUERY_KEY,
    queryFn: listSyncLinks,
    enabled: declares,
    refetchOnWindowFocus: false,
  });
  const links = (linksQuery.data ?? []).filter((l) => l.plugin_id === pid);
  const deadLetters = links.reduce((n, l) => n + (l.counts?.failed ?? 0), 0);
  const held = links.reduce((n, l) => n + (l.counts?.held ?? 0), 0);
  const breakers = links.filter(breakerOpen).length;

  const pause = useMutation({
    mutationFn: () => withStepUp((token) => pausePluginSync(pid, token)),
    onSuccess: (res) => {
      toast.success(t("console.sync.plugin.paused", { count: res.paused }));
      void queryClient.invalidateQueries({ queryKey: SYNC_LINKS_QUERY_KEY });
    },
    onError: (err) => {
      if (!isStepUpCancelled(err)) toast.error(errorMessage(err));
    },
  });

  if (!declares) return null;

  const approved = new Set(plugin.approved_scopes ?? []);

  return (
    <section
      className="space-y-4 rounded-lg border border-border bg-card p-5"
      data-testid="plugin-sync-panel"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            <Repeat2
              className="h-4 w-4 text-muted-foreground"
              aria-hidden="true"
            />
            {t("console.sync.plugin.title")}
          </h3>
          <p className="max-w-2xl text-xs text-muted-foreground">
            {t("console.sync.plugin.desc")}
          </p>
        </div>
        {isSuperAdmin && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={pause.isPending || links.length === 0}
            onClick={() => setPauseOpen(true)}
            data-testid="plugin-sync-pause"
          >
            <PauseCircle className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
            {t("console.sync.plugin.pause_all")}
          </Button>
        )}
      </div>

      {contracts.map((c) => {
        const writeApproved = approved.has(c.writeScope);
        return (
          <div
            key={c.id}
            className="space-y-2 rounded-md border border-border p-3"
            data-testid={`plugin-sync-contract-${c.kind}`}
          >
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="font-medium">
                {t(CONTRACT_KIND_KEYS[c.kind])}
              </span>
              <code className="font-mono text-[11px] text-muted-foreground">
                {c.id}
              </code>
              <Badge variant="warning" className="font-mono text-[11px]">
                <AlertTriangle className="h-3 w-3" aria-hidden="true" />
                {c.writeScope}
              </Badge>
              <Badge variant={writeApproved ? "success" : "outline"}>
                {writeApproved
                  ? t("console.sync.plugin.scope_approved")
                  : t("console.sync.plugin.scope_pending")}
              </Badge>
            </div>
            {!writeApproved && (
              <InlineAlert
                variant="warning"
                message={t("console.sync.plugin.scope_pending_hint")}
              />
            )}
            <ul className="space-y-1.5 text-xs">
              {c.decls.map((d) => (
                <li
                  key={d.id}
                  className="rounded border border-border/60 bg-muted/20 px-2.5 py-1.5"
                >
                  <div className="font-mono">
                    {safeText(d.id, 60)} → {safeText(d.source_id, 96)}
                  </div>
                  <div className="mt-1 flex flex-wrap gap-1.5 text-muted-foreground">
                    {(d.features ?? []).map((f) => (
                      <Badge
                        key={f}
                        variant="secondary"
                        className="text-[11px]"
                      >
                        {FEATURE_KEYS[f] ? t(FEATURE_KEYS[f]) : safeText(f, 24)}
                      </Badge>
                    ))}
                    {d.max_batch ? (
                      <span>
                        {t("console.sync.plugin.max_batch", { n: d.max_batch })}
                      </span>
                    ) : null}
                    {d.max_ops_per_minute ? (
                      <span>
                        {t("console.sync.plugin.max_ops", {
                          n: d.max_ops_per_minute,
                        })}
                      </span>
                    ) : null}
                    {d.item_max_bytes ? (
                      <span>
                        {t("console.sync.plugin.item_max_bytes", {
                          n: d.item_max_bytes,
                        })}
                      </span>
                    ) : null}
                  </div>
                </li>
              ))}
            </ul>
          </div>
        );
      })}

      <dl
        className="grid grid-cols-2 gap-4 text-xs sm:grid-cols-4"
        data-testid="plugin-sync-summary"
      >
        <div>
          <dt className="text-muted-foreground">
            {t("console.sync.plugin.links")}
          </dt>
          <dd className="mt-1 text-sm font-medium">{links.length}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">
            {t("console.sync.plugin.breakers")}
          </dt>
          <dd className="mt-1 text-sm font-medium">{breakers}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">
            {t("console.sync.plugin.dead_letters")}
          </dt>
          <dd className="mt-1 text-sm font-medium">{deadLetters}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">
            {t("console.sync.plugin.held")}
          </dt>
          <dd className="mt-1 text-sm font-medium">{held}</dd>
        </div>
      </dl>

      <SyncLinksTable pluginId={pid} />
      <SyncDiagnosticsPanel pluginId={pid} />

      <ConfirmDialog
        open={pauseOpen}
        onOpenChange={setPauseOpen}
        title={t("console.sync.plugin.pause_title")}
        description={t("console.sync.plugin.pause_confirm")}
        confirmLabel={t("console.sync.plugin.pause_all")}
        destructive
        onConfirm={() => {
          // 先关确认框：Step-Up 对话框不能叠在它上面。
          setPauseOpen(false);
          pause.mutate();
        }}
      />
      {stepUpDialog}
    </section>
  );
}
