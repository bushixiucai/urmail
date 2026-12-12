import { useState } from "react";
import { useTranslation } from "react-i18next";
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
import { safeText } from "./sync-labels";

/** 与 `SYNC_CONSENT_ITEMS` 一一对应：同意的是哪一版说明由「版本 + id 列表」的摘要记录。 */
const CONSENT_ITEM_KEYS = [
  "workspace.sync.consent.item_scope",
  "workspace.sync.consent.item_delete_default",
  "workspace.sync.consent.item_undo_10m",
  "workspace.sync.consent.item_trash_30d",
  "workspace.sync.consent.item_notify_attendees",
] as const;

/**
 * 开启「允许回写」的同意对话框（成员逐来源同意，第四层授权；管理员不能代为开启）。
 * 必须勾选「我已阅读并同意」才能确认；默认不聚焦确认按钮。
 */
export function SyncConsentDialog({
  open,
  sourceName,
  contacts,
  busy,
  error,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  sourceName: string;
  contacts: boolean;
  busy: boolean;
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const [agreed, setAgreed] = useState(false);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !busy) {
          setAgreed(false);
          onCancel();
        }
      }}
    >
      <DialogContent className="max-w-lg" data-testid="sync-consent-dialog">
        <DialogHeader>
          <DialogTitle>
            {t("workspace.sync.consent.title", {
              name: safeText(sourceName, 80),
            })}
          </DialogTitle>
          <DialogDescription>
            {t("workspace.sync.consent.description")}
          </DialogDescription>
        </DialogHeader>
        <ul className="list-disc space-y-1.5 pl-5 text-[13px] text-[var(--um-ink)]">
          {CONSENT_ITEM_KEYS.filter(
            (key) =>
              !contacts ||
              key !== "workspace.sync.consent.item_notify_attendees",
          ).map((key) => (
            <li key={key}>{t(key)}</li>
          ))}
        </ul>
        <label className="flex items-start gap-2 text-[13px] font-medium text-[var(--um-ink)]">
          <Checkbox
            className="mt-0.5"
            checked={agreed}
            onCheckedChange={(value) => setAgreed(value === true)}
            data-testid="sync-consent-agree"
          />
          <span>{t("workspace.sync.consent.agree")}</span>
        </label>
        {error && (
          <p
            role="alert"
            className="rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] px-3 py-2 text-xs text-[var(--um-danger-text)]"
          >
            {error}
          </p>
        )}
        <DialogFooter className="gap-2 sm:gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={() => {
              setAgreed(false);
              onCancel();
            }}
          >
            {t("workspace.sync.consent.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!agreed || busy}
            onClick={() => {
              onConfirm();
            }}
            data-testid="sync-consent-confirm"
          >
            {t("workspace.sync.consent.confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
