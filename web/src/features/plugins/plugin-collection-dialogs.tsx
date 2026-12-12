import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { InlineAlert } from "@/components/console";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { CollectionAdminInfo } from "./app-platform-api";

const MIB = 1024 * 1024;
/** 与后端 plugin_collections_admin.go 的覆盖上限一致。 */
export const MAX_QUOTA_RECORDS = 1_000_000_000;
export const MAX_QUOTA_BYTES = 2 ** 40;

export function formatBytes(bytes: number): string {
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(1)} GiB`;
  if (bytes >= MIB) return `${Math.round(bytes / MIB)} MiB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KiB`;
  return `${bytes} B`;
}

function mibText(bytes: number): string {
  const v = bytes / MIB;
  return Number.isInteger(v) ? String(v) : v.toFixed(2).replace(/\.?0+$/, "");
}

/** 解析配额表单：records 必须为非负整数，MiB 为非负数；0 表示恢复声明值。 */
export function parseQuotaInput(
  records: string,
  mib: string,
): { max_records: number; max_bytes: number } | null {
  const r = records.trim();
  const m = mib.trim();
  if (!/^\d+$/.test(r) || !/^\d+(\.\d+)?$/.test(m)) return null;
  const maxRecords = Number(r);
  const maxBytes = Math.round(Number(m) * MIB);
  if (
    !Number.isSafeInteger(maxRecords) ||
    maxRecords > MAX_QUOTA_RECORDS ||
    maxBytes > MAX_QUOTA_BYTES
  ) {
    return null;
  }
  return { max_records: maxRecords, max_bytes: maxBytes };
}

/** 覆盖配额对话框：两项都必填，0 = 恢复清单声明值。 */
export function CollectionQuotaDialog({
  info,
  busy,
  onCancel,
  onSubmit,
}: {
  /** 为空时对话框关闭。 */
  info: CollectionAdminInfo | null;
  busy: boolean;
  onCancel: () => void;
  onSubmit: (
    collection: string,
    quota: { max_records: number; max_bytes: number },
  ) => void;
}) {
  const { t } = useTranslation();
  const [records, setRecords] = useState("");
  const [mib, setMib] = useState("");
  const [invalid, setInvalid] = useState(false);

  useEffect(() => {
    if (!info) return;
    setRecords(String(info.max_records));
    setMib(mibText(info.max_bytes));
    setInvalid(false);
  }, [info]);

  const submit = () => {
    if (!info) return;
    const parsed = parseQuotaInput(records, mib);
    if (!parsed) {
      setInvalid(true);
      return;
    }
    setInvalid(false);
    onSubmit(info.name, parsed);
  };

  return (
    <Dialog open={info !== null} onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="max-w-md" data-testid="collection-quota-dialog">
        <DialogHeader>
          <DialogTitle>
            {t("page.plugins.collections.quota_dialog_title", {
              name: info?.name ?? "",
            })}
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.collections.quota_dialog_desc")}
          </DialogDescription>
        </DialogHeader>
        {info && (
          <div className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="collection-quota-records">
                {t("page.plugins.collections.quota_records_label")}
              </Label>
              <Input
                id="collection-quota-records"
                inputMode="numeric"
                value={records}
                onChange={(e) => setRecords(e.target.value)}
                data-testid="collection-quota-records"
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="collection-quota-mib">
                {t("page.plugins.collections.quota_bytes_label")}
              </Label>
              <Input
                id="collection-quota-mib"
                inputMode="decimal"
                value={mib}
                onChange={(e) => setMib(e.target.value)}
                data-testid="collection-quota-mib"
              />
            </div>
            <p className="text-xs text-muted-foreground">
              {t("page.plugins.collections.quota_declared", {
                records: info.declared_max_records,
                bytes: formatBytes(info.declared_max_bytes),
              })}
            </p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => {
                setRecords("0");
                setMib("0");
                setInvalid(false);
              }}
              data-testid="collection-quota-reset"
            >
              {t("page.plugins.collections.quota_reset")}
            </Button>
            {invalid && (
              <InlineAlert
                variant="destructive"
                title={t("page.plugins.collections.quota_invalid_title")}
                message={t("error.COLLECTION_QUOTA_INVALID")}
              />
            )}
          </div>
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={onCancel}
          >
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            disabled={busy}
            onClick={submit}
            data-testid="collection-quota-submit"
          >
            {t("action.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** 清除目标：`collection` 为空表示整个应用的集合数据。 */
export interface PurgeTarget {
  collection: string | null;
}

/** 清除对话框：必须手输应用 ID 二次确认；明确说明不可恢复。 */
export function CollectionPurgeDialog({
  target,
  appId,
  appEnabled,
  busy,
  onCancel,
  onConfirm,
}: {
  /** 为空时对话框关闭。 */
  target: PurgeTarget | null;
  appId: string;
  appEnabled: boolean;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (target: PurgeTarget) => void;
}) {
  const { t } = useTranslation();
  const [typed, setTyped] = useState("");

  useEffect(() => {
    if (target) setTyped("");
  }, [target]);

  const matches = typed.trim() === appId;
  return (
    <Dialog open={target !== null} onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="max-w-md" data-testid="collection-purge-dialog">
        <DialogHeader>
          <DialogTitle>
            {target?.collection
              ? t("page.plugins.collections.purge_dialog_title_one", {
                  name: target.collection,
                })
              : t("page.plugins.collections.purge_dialog_title_all")}
          </DialogTitle>
          <DialogDescription>
            {t("page.plugins.collections.purge_dialog_desc")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          <InlineAlert
            variant="warning"
            title={t("page.plugins.collections.purge_irreversible_title")}
            message={t("page.plugins.collections.purge_irreversible")}
          />
          {appEnabled && (
            <InlineAlert
              variant="info"
              title={t("page.plugins.collections.purge_enabled_title")}
              message={t("error.COLLECTION_APP_ENABLED")}
            />
          )}
          <div className="space-y-1.5">
            <Label htmlFor="collection-purge-confirm">
              {t("page.plugins.collections.purge_type_label", { id: appId })}
            </Label>
            <Input
              id="collection-purge-confirm"
              autoComplete="off"
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              placeholder={appId}
              data-testid="collection-purge-confirm-input"
            />
          </div>
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={onCancel}
          >
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={busy || !matches}
            onClick={() => target && onConfirm(target)}
            data-testid="collection-purge-confirm-btn"
          >
            {t("page.plugins.collections.purge_confirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
