import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Download,
  Eye,
  FileText,
  Image as ImageIcon,
  FileArchive,
  File,
  Loader2,
} from "lucide-react";
import {
  downloadAttachment,
  type AttachmentMeta,
} from "@/features/webmail/mailbox-api";
import {
  canPreviewAttachment,
  WebmailAttachmentPreviewModal,
} from "./webmail-attachment-preview-modal";

interface WebmailAttachmentCardProps {
  attachment: AttachmentMeta;
  folderEnc: string;
  uid: number;
  uidValidity?: number;
}

export function WebmailAttachmentCard({
  attachment,
  folderEnc,
  uid,
  uidValidity,
}: WebmailAttachmentCardProps) {
  const { t } = useTranslation();
  const [downloading, setDownloading] = useState(false);
  const [previewOpen, setPreviewOpen] = useState(false);
  const previewable = canPreviewAttachment(attachment.content_type);

  const getIcon = () => {
    const type = attachment.content_type.toLowerCase();
    if (type.startsWith("image/")) return ImageIcon;
    if (type.includes("pdf") || type.includes("text")) return FileText;
    if (
      type.includes("zip") ||
      type.includes("tar") ||
      type.includes("archive")
    )
      return FileArchive;
    return File;
  };

  const Icon = getIcon();

  const formatSize = (bytes: number) => {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  };

  const handleDownload = async () => {
    if (downloading) return;
    setDownloading(true);
    try {
      await downloadAttachment(
        folderEnc,
        uid,
        attachment.part_id,
        attachment.filename,
        uidValidity,
      );
    } finally {
      setDownloading(false);
    }
  };

  return (
    <>
      <div
        data-testid={`attachment-card-${attachment.part_id}`}
        className="inline-flex max-w-full items-center justify-between gap-3 rounded-[10px] border border-[var(--um-border)] bg-[var(--um-ground)] py-1.5 pl-2.5 pr-1.5 text-[12.5px] text-[var(--um-ink-secondary)] hover:border-[var(--um-border-strong)] transition-colors group"
      >
        <div className="flex items-center gap-2.5 min-w-0 pr-1">
          <div className="w-7 h-7 rounded-md bg-[var(--um-surface-muted)] flex items-center justify-center shrink-0 text-[var(--um-ink-secondary)]">
            <Icon className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div
              className="text-[12.5px] font-medium text-[var(--um-ink)] truncate max-w-[220px]"
              title={attachment.filename}
            >
              {attachment.filename}
            </div>
            <div className="text-[11px] text-[var(--um-ink-muted)] tabular-nums">
              {formatSize(attachment.size)}
            </div>
          </div>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {previewable && (
            <button
              data-testid={`preview-attachment-${attachment.part_id}`}
              type="button"
              onClick={() => setPreviewOpen(true)}
              className="p-1.5 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] rounded hover:bg-[var(--um-row-hover)] transition-colors"
              title={t("webmail_next.preview_attachment", "Preview")}
              aria-label={t("webmail_next.preview_attachment", "Preview")}
            >
              <Eye className="w-4 h-4" />
            </button>
          )}
          <button
            data-testid={`download-attachment-${attachment.part_id}`}
            type="button"
            disabled={downloading}
            onClick={() => void handleDownload()}
            className="p-1.5 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] rounded hover:bg-[var(--um-row-hover)] transition-colors disabled:opacity-50"
            title={t("common.download", "Download")}
            aria-label={t("common.download", "Download")}
          >
            {downloading ? (
              <Loader2 className="w-4 h-4 animate-spin" />
            ) : (
              <Download className="w-4 h-4" />
            )}
          </button>
        </div>
      </div>

      {previewOpen && (
        <WebmailAttachmentPreviewModal
          open={previewOpen}
          attachment={attachment}
          folderEnc={folderEnc}
          uid={uid}
          uidValidity={uidValidity}
          onClose={() => setPreviewOpen(false)}
        />
      )}
    </>
  );
}
