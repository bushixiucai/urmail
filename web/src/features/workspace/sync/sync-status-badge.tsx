import { useTranslation } from "react-i18next";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import type { DAVSource } from "../dav-sources";
import { SYNC_STATE_KEYS } from "./sync-labels";
import type { SyncState } from "./sync-types";

type Variant = NonNullable<BadgeProps["variant"]>;

const STATE_VARIANT: Record<SyncState | "readonly", Variant> = {
  initial_sync: "secondary",
  active: "success",
  degraded: "warning",
  needs_attention: "destructive",
  paused: "outline",
  suspended: "warning",
  readonly: "outline",
};

/** 链路的展示状态：只读镜像（direction=pull）或服务端给出的同步状态。 */
export function sourceDisplayState(source: DAVSource): SyncState | "readonly" {
  const sync = source.sync;
  if (!sync || sync.direction === "pull") return "readonly";
  return sync.state;
}

/** 同步状态角标（设置页来源卡片、日历 / 通讯录来源角标共用）。 */
export function SyncStatusBadge({
  source,
  showCounts = false,
}: {
  source: DAVSource;
  showCounts?: boolean;
}) {
  const { t } = useTranslation();
  const state = sourceDisplayState(source);
  const counts = source.sync?.counts;
  return (
    <span
      className="inline-flex flex-wrap items-center gap-1.5"
      data-testid={`sync-badge-${source.id}`}
    >
      <Badge variant={STATE_VARIANT[state]} data-state={state}>
        {t(SYNC_STATE_KEYS[state])}
      </Badge>
      {showCounts && state !== "readonly" && (counts?.pending ?? 0) > 0 && (
        <Badge variant="secondary">
          {t("workspace.sync.counts.pending", { count: counts?.pending ?? 0 })}
        </Badge>
      )}
      {showCounts && state !== "readonly" && (counts?.failed ?? 0) > 0 && (
        <Badge variant="destructive">
          {t("workspace.sync.counts.failed", { count: counts?.failed ?? 0 })}
        </Badge>
      )}
    </span>
  );
}
