import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { X, Download, Loader2 } from "lucide-react";
import {
  downloadAttachment,
  fetchAttachmentBlob,
  type AttachmentMeta,
} from "@/features/webmail/mailbox-api";

interface WebmailAttachmentPreviewModalProps {
  open: boolean;
  attachment: AttachmentMeta | null;
  folderEnc: string;
  uid: number;
  uidValidity?: number;
  onClose: () => void;
}

export function canPreviewAttachment(contentType: string): boolean {
  const ct = contentType.toLowerCase();
  return (
    ct.startsWith("image/") ||
    ct === "application/pdf" ||
    ct.startsWith("text/")
  );
}

export function WebmailAttachmentPreviewModal({
  open,
  attachment,
  folderEnc,
  uid,
  uidValidity,
  onClose,
}: WebmailAttachmentPreviewModalProps) {
  const { t } = useTranslation();
  const [objectUrl, setObjectUrl] = useState<string | null>(null);
  const [textContent, setTextContent] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open || !attachment) return;
    let active = true;
    let createdUrl: string | null = null;
    setLoading(true);
    setError(null);
    setObjectUrl(null);
    setTextContent(null);

    void (async () => {
      try {
        const blob = await fetchAttachmentBlob(
          folderEnc,
          uid,
          attachment.part_id,
          uidValidity,
        );
        if (!active) return;
        const ct = attachment.content_type.toLowerCase();
        if (ct.startsWith("text/")) {
          const text = await blob.text();
          if (active) setTextContent(text.slice(0, 200000));
        } else {
          createdUrl = URL.createObjectURL(blob);
          if (active) setObjectUrl(createdUrl);
        }
      } catch (err) {
        if (active) {
          setError(
            err instanceof Error
              ? err.message
              : t("webmail_next.preview_failed", "Failed to load preview"),
          );
        }
      } finally {
        if (active) setLoading(false);
      }
    })();

    return () => {
      active = false;
      if (createdUrl) URL.revokeObjectURL(createdUrl);
    };
  }, [open, attachment, folderEnc, uid, uidValidity, t]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  if (!open || !attachment) return null;
  const ct = attachment.content_type.toLowerCase();

  return (
    <div
      data-testid="attachment-preview-modal"
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-50 bg-black/40 flex items-center justify-center p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-4xl max-h-[88vh] rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] flex flex-col overflow-hidden shadow-[var(--elev-dock)]">
        <div className="h-12 px-4 border-b border-[var(--um-border)] flex items-center justify-between gap-3 shrink-0">
          <span className="text-[13px] font-semibold text-[var(--um-ink)] truncate">
            {attachment.filename}
          </span>
          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={() =>
                void downloadAttachment(
                  folderEnc,
                  uid,
                  attachment.part_id,
                  attachment.filename,
                  uidValidity,
                )
              }
              className="h-8 px-3 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] flex items-center gap-1.5"
            >
              <Download className="w-3.5 h-3.5" />
              <span>{t("common.download", "Download")}</span>
            </button>
            <button
              type="button"
              onClick={onClose}
              className="p-1.5 rounded-lg text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
              aria-label={t("common.close", "Close")}
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        </div>

        <div className="flex-1 overflow-auto p-4 flex items-center justify-center bg-[var(--um-ground)] min-h-[240px]">
          {loading && (
            <Loader2 className="w-6 h-6 animate-spin text-[var(--um-ink-secondary)]" />
          )}
          {error && (
            <div className="text-xs text-[var(--um-danger-text)]">{error}</div>
          )}
          {!loading && !error && ct.startsWith("image/") && objectUrl && (
            <img
              src={objectUrl}
              alt={attachment.filename}
              className="max-w-full max-h-[72vh] object-contain rounded-lg"
            />
          )}
          {!loading && !error && ct === "application/pdf" && objectUrl && (
            <iframe
              title={attachment.filename}
              src={objectUrl}
              className="w-full h-[72vh] rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)]"
            />
          )}
          {!loading &&
            !error &&
            ct.startsWith("text/") &&
            textContent != null && (
              <pre className="w-full max-h-[72vh] overflow-auto p-3 rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] text-xs text-[var(--um-ink)] whitespace-pre-wrap break-words font-mono">
                {textContent}
              </pre>
            )}
        </div>
      </div>
    </div>
  );
}
