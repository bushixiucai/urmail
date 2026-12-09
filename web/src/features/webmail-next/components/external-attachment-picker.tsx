import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Cloud, FileText, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  useAttachmentSources,
  type ExternalAttachmentFile,
} from "@/features/workspace/capabilities/attachment-source-client";

export function ExternalAttachmentPicker({
  onAttach,
}: {
  onAttach: (file: {
    filename: string;
    contentType: string;
    contentBase64: string;
  }) => void;
}) {
  const { t } = useTranslation();
  const attachmentSources = useAttachmentSources();
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  const [files, setFiles] = useState<ExternalAttachmentFile[]>([]);

  if (!attachmentSources.available) return null;

  const handleOpen = async () => {
    setOpen(true);
    setLoading(true);
    try {
      const list = await attachmentSources.listFiles();
      setFiles(list);
    } finally {
      setLoading(false);
    }
  };

  const handlePick = async (file: ExternalAttachmentFile) => {
    setDownloadingId(file.id);
    try {
      const res = await attachmentSources.downloadFileBase64(
        file.source_id,
        file.id,
      );
      onAttach({
        filename: res.filename || file.name,
        contentType:
          res.content_type || file.mime_type || "application/octet-stream",
        contentBase64: res.content_base64,
      });
      setOpen(false);
    } finally {
      setDownloadingId(null);
    }
  };

  return (
    <>
      <Button
        type="button"
        variant="ghost"
        size="sm"
        data-testid="external-attachment-picker-btn"
        onClick={() => void handleOpen()}
        className="h-8 gap-1.5 text-xs"
      >
        <Cloud className="h-3.5 w-3.5" />
        <span>
          {t("webmail_next.attach_from_plugin", {
            defaultValue: "Cloud Files",
          })}
        </span>
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("webmail_next.attach_from_plugin", {
                defaultValue: "Attach from Connected Storage",
              })}
            </DialogTitle>
          </DialogHeader>
          {loading ? (
            <div className="flex items-center justify-center py-8">
              <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
            </div>
          ) : files.length === 0 ? (
            <p className="text-xs text-muted-foreground py-6 text-center">
              {t("webmail_next.no_external_files", {
                defaultValue: "No files available.",
              })}
            </p>
          ) : (
            <div className="space-y-1.5 max-h-72 overflow-y-auto">
              {files.map((f) => (
                <button
                  key={`${f.source_id}:${f.id}`}
                  type="button"
                  disabled={downloadingId === f.id}
                  onClick={() => void handlePick(f)}
                  className="w-full flex items-center gap-2.5 rounded-md border border-border px-3 py-2 text-left text-xs hover:bg-muted transition-colors"
                >
                  <FileText className="h-4 w-4 shrink-0 text-muted-foreground" />
                  <span className="flex-1 truncate font-medium">{f.name}</span>
                  {downloadingId === f.id && (
                    <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />
                  )}
                </button>
              ))}
            </div>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
