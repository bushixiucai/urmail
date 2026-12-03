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
        className="flex items-center justify-between p-2 bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg shadow-sm hover:border-[var(--vellum-ink-disabled)] transition-all group"
      >
        <div className="flex items-center gap-2 min-w-0 pr-2">
          <div className="w-8 h-8 rounded bg-[var(--vellum-surface-muted)] flex items-center justify-center shrink-0 text-[var(--vellum-ink-secondary)]">
            <Icon className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div
              className="text-xs font-medium text-[var(--vellum-ink)] truncate"
              title={attachment.filename}
            >
              {attachment.filename}
            </div>
            <div className="text-xs text-[var(--vellum-ink-secondary)] tabular-nums">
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
              className="p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-[var(--vellum-row-hover)] transition-colors"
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
            className="p-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded hover:bg-[var(--vellum-row-hover)] transition-colors disabled:opacity-50"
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
