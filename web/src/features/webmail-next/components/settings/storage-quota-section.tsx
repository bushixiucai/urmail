import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { getMailboxQuota } from "@/features/webmail/mailbox-api";
import {
  HardDrive,
  AlertTriangle,
  AlertOctagon,
  CheckCircle2,
  Paperclip,
  RefreshCw,
} from "lucide-react";

function formatBytes(bytes: number, unlimitedLabel: string): string {
  if (bytes < 0) return unlimitedLabel;
  if (bytes === 0) return "0 B";
  const k = 1024;
  const sizes = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + " " + sizes[i];
}

export interface StorageQuotaSectionProps {
  hideHeader?: boolean;
}

export function StorageQuotaSection({
  hideHeader = false,
}: StorageQuotaSectionProps = {}) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [quota, setQuota] = useState<{
    used_bytes: number;
    quota_bytes: number;
    max_message_bytes?: number;
  } | null>(null);
  const [error, setError] = useState<string | null>(null);

  const fetchQuota = async () => {
    try {
      setLoading(true);
      setError(null);
      const data = await getMailboxQuota();
      setQuota(data);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.quota.err_fetch", "Failed to load quota info."),
      );
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchQuota();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const used = quota?.used_bytes || 0;
  const total = quota?.quota_bytes || 1;
  const isUnlimited = total <= 0;
  const percent = isUnlimited
    ? 0
    : Math.min(100, Math.round((used / total) * 100));

  const isAlert = percent >= 95;
  const isWarning = percent >= 80 && percent < 95;
  const unlimitedLabel = t("workspace.home.widget_storage_unlimited");
  const totalAttachmentLimitText = t(
    "settings.quota.limit_total_attachment",
    "Total attachments per message limit: 10 MB",
  );
  const effectiveTotalLimitText =
    quota?.max_message_bytes && quota.max_message_bytes > 0
      ? totalAttachmentLimitText.replace(
          /10\s*MB/i,
          formatBytes(quota.max_message_bytes, unlimitedLabel),
        )
      : totalAttachmentLimitText;

  return (
    <div className="space-y-6" data-testid="storage-quota-section">
      {!hideHeader ? (
        <div className="border-b border-[var(--um-border)] pb-4 flex items-center justify-between">
          <div>
            <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
              <HardDrive className="w-5 h-5 text-[var(--um-ink-secondary)]" />
              <span>{t("settings.quota.title", "Storage & Quota")}</span>
            </h3>
            <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
              {t(
                "settings.quota.subtitle",
                "Monitor your mailbox capacity, message storage, and attachment limits.",
              )}
            </p>
          </div>
          <Button
            type="button"
            size="icon"
            variant="ghost"
            onClick={fetchQuota}
            disabled={loading}
            className="h-7 w-7 p-1.5 text-[var(--um-ink-secondary)] hover:bg-[var(--um-surface-muted)] hover:text-[var(--um-ink)]"
            title={t("common.refresh", "Refresh")}
          >
            <RefreshCw className={`w-4 h-4 ${loading ? "animate-spin" : ""}`} />
          </Button>
        </div>
      ) : (
        <div className="flex justify-end">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={fetchQuota}
            disabled={loading}
            className="h-8 gap-1.5 rounded-lg text-xs"
            title={t("common.refresh", "Refresh")}
          >
            <RefreshCw
              className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`}
            />
            <span>{t("common.refresh", "Refresh")}</span>
          </Button>
        </div>
      )}

      {error ? (
        <div className="p-3 bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border)] rounded-lg text-[var(--um-danger-text)] text-xs">
          {error}
        </div>
      ) : loading ? (
        <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
          {t("common.loading", "Loading storage statistics...")}
        </div>
      ) : (
        <div className="space-y-6">
          {/* Main Progress Bar Card */}
          <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 space-y-4">
            <div className="flex justify-between items-baseline">
              <span className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                {t("settings.quota.used_label", "Used Storage")}
              </span>
              <div className="text-right">
                <span className="text-lg font-semibold tracking-[-0.02em] tabular-nums text-[var(--um-ink)]">
                  {percent}%
                </span>
                <span className="text-xs text-[var(--um-ink-secondary)] ml-2">
                  ({formatBytes(used, unlimitedLabel)} /{" "}
                  {isUnlimited
                    ? unlimitedLabel
                    : formatBytes(total, unlimitedLabel)}
                  )
                </span>
              </div>
            </div>

            {/* Dual layer progress bar */}
            <div className="w-full h-1 bg-[var(--um-surface-muted)] rounded-full overflow-hidden">
              <div
                data-testid="quota-progress-bar"
                className={`h-full rounded-full transition-all duration-500 ${
                  isAlert
                    ? "bg-[var(--um-color-danger)]"
                    : isWarning
                      ? "bg-[var(--um-color-warning)]"
                      : "bg-[var(--um-ink)]"
                }`}
                style={{ width: `${percent}%` }}
              />
            </div>

            {/* Warning or Status Callout */}
            {isAlert ? (
              <div
                data-testid="quota-alert-callout"
                className="p-3 bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border-strong)] rounded-lg flex items-start gap-2 text-[var(--um-danger-text)] text-xs"
              >
                <AlertOctagon className="w-4 h-4 shrink-0 mt-0.5 text-[var(--um-danger-strong)]" />
                <div>
                  <span className="font-semibold">
                    {t(
                      "settings.quota.alert_heading",
                      "Critical Space Shortage",
                    )}
                  </span>
                  <p className="mt-0.5 text-xs text-[var(--um-danger-text)]">
                    {t(
                      "settings.quota.alert_desc",
                      "Mailbox storage is critically low, which may lead to inbound message rejection. Please delete unnecessary messages or large attachments.",
                    )}
                  </p>
                </div>
              </div>
            ) : isWarning ? (
              <div
                data-testid="quota-warning-callout"
                className="p-3 bg-[var(--um-warning-fill-soft)] border border-[var(--um-warning-border)] rounded-lg flex items-start gap-2 text-[var(--um-warning-text)] text-xs"
              >
                <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5 text-[var(--um-color-warning)]" />
                <div>
                  <span className="font-semibold">
                    {t(
                      "settings.quota.warning_heading",
                      "Approaching Storage Limit",
                    )}
                  </span>
                  <p className="mt-0.5 text-xs text-[var(--um-warning-text-strong)]">
                    {t(
                      "settings.quota.warning_desc",
                      "Your mailbox is running out of space. Consider archiving or deleting older messages with large attachments.",
                    )}
                  </p>
                </div>
              </div>
            ) : (
              <div className="flex items-center gap-2 text-xs text-[var(--um-success-text-strong)]">
                <CheckCircle2 className="w-4 h-4 text-[var(--um-success-text)]" />
                <span>
                  {t("settings.quota.healthy", "Storage space is healthy.")}
                </span>
              </div>
            )}
          </div>

          {/* Attachment and Send Limits Note */}
          <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 space-y-2">
            <h4 className="flex items-center gap-1.5 text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
              <Paperclip className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
              <span>
                {t(
                  "settings.quota.attachment_limits_title",
                  "Mailbox Delivery Specifications",
                )}
              </span>
            </h4>
            <ul className="text-xs text-[var(--um-ink-secondary)] space-y-1 list-disc list-inside">
              <li>{effectiveTotalLimitText}</li>
              <li>
                {t(
                  "settings.quota.limit_single_attachment",
                  "Single attachment file limit: 5 MB",
                )}
              </li>
              <li>
                {t(
                  "settings.quota.limit_auto_compress",
                  "Lossless compression prompt will be provided when uploading large images to ensure deliverability",
                )}
              </li>
            </ul>
          </div>
        </div>
      )}
    </div>
  );
}
