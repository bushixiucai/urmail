import { useTranslation } from "react-i18next";
import { Info } from "lucide-react";
import { isSourceWritable, useDAVSources } from "../dav-sources";
import { safeText } from "./sync-labels";

/**
 * 编辑可写来源中的日程时，对话框顶部的提示：「保存后将同步到 <来源>」。
 * 仅提示；是否会通知参会人、是否需要确认由服务端在保存时决定。
 */
export function SyncEditNotice({ calendarId }: { calendarId: number }) {
  const { t } = useTranslation();
  const { data } = useDAVSources();
  const source = data?.sources.find(
    (s) =>
      s.kind === "calendar" &&
      s.collection_id === calendarId &&
      isSourceWritable(s),
  );
  if (!source) return null;
  return (
    <p
      role="note"
      data-testid="sync-edit-notice"
      className="flex items-start gap-2 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface-muted)] px-3 py-2 text-xs text-[var(--um-ink-secondary)]"
    >
      <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span>
        {t("workspace.sync.edit_notice", { name: safeText(source.name, 80) })}
      </span>
    </p>
  );
}
