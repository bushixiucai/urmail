import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, CheckCircle2, Upload, X } from "lucide-react";
import {
  commitPeopleImport,
  previewPeopleImport,
  type MetadataImportResult,
} from "@/features/webmail/mailbox-people-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";

interface ContactsImportDialogProps {
  isOpen: boolean;
  onClose: () => void;
  onCommitted: () => Promise<void> | void;
}

export function ContactsImportDialog({
  isOpen,
  onClose,
  onCommitted,
}: ContactsImportDialogProps) {
  const { t } = useTranslation();
  const previewApiError = useApiErrorMessage("settings.import.err_preview");
  const commitApiError = useApiErrorMessage("settings.import.err_commit");
  const [format, setFormat] = useState<"vcf" | "csv">("vcf");
  const [mode, setMode] = useState<"skip" | "keep_both">("skip");
  const [content, setContent] = useState("");
  const [preview, setPreview] = useState<MetadataImportResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<MetadataImportResult | null>(null);

  if (!isOpen) return null;

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setPreview(null);
    setDone(null);
    setError(null);
    try {
      const text = await file.text();
      setContent(text);
      if (file.name.toLowerCase().endsWith(".csv")) setFormat("csv");
      else setFormat("vcf");
    } catch {
      setContent("");
      setError(t("settings.import.err_preview"));
    }
  };

  const handlePreview = async () => {
    if (!content.trim() || busy) return;
    setBusy(true);
    setError(null);
    setDone(null);
    try {
      const res = await previewPeopleImport({
        kind: "contacts",
        format,
        content,
        mode,
      });
      setPreview(res);
    } catch (err: unknown) {
      setError(previewApiError(err));
    } finally {
      setBusy(false);
    }
  };

  const handleCommit = async () => {
    if (!preview?.digest || !preview.valid || preview.committed || busy) return;
    setBusy(true);
    setError(null);
    try {
      const key = `contacts-import-${format}-${preview.digest}`;
      const res = await commitPeopleImport(
        {
          kind: "contacts",
          format,
          content,
          mode,
          digest: preview.digest,
        },
        key,
      );
      setPreview(res);
      setDone(res);
      await onCommitted();
    } catch (err: unknown) {
      setError(commitApiError(err));
    } finally {
      setBusy(false);
    }
  };

  const resetAndClose = () => {
    setContent("");
    setPreview(null);
    setDone(null);
    setError(null);
    onClose();
  };

  return (
    <div
      data-testid="contacts-import-dialog"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
      role="dialog"
      aria-modal="true"
      aria-label={t("webmail_next.contacts_import_btn")}
    >
      <div className="w-full max-w-md rounded-xl border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl overflow-hidden">
        <div className="px-5 py-3.5 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between">
          <div className="flex items-center gap-2 text-sm font-semibold text-[var(--vellum-ink)]">
            <Upload className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
            <span>{t("webmail_next.contacts_import_btn")}</span>
          </div>
          <button
            type="button"
            onClick={resetAndClose}
            aria-label={t("action.close")}
            className="p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 space-y-4 text-xs">
          <p className="text-[var(--vellum-ink-secondary)] leading-relaxed">
            {t("people.import_help")}
          </p>

          {error && (
            <div className="p-2.5 rounded-lg border border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill-soft)] text-[var(--vellum-danger-text)] flex items-center gap-2">
              <AlertCircle className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {done && (
            <div
              data-testid="contacts-import-done"
              className="p-2.5 rounded-lg border border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)] flex items-center gap-2"
            >
              <CheckCircle2 className="w-4 h-4 shrink-0" />
              <span>
                {t("people.import_counts", {
                  added: done.added,
                  skipped: done.skipped,
                  failed: done.errors?.length ?? 0,
                })}
              </span>
            </div>
          )}

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block font-medium text-[var(--vellum-ink-emphasis)] mb-1">
                {t("settings.import.format")}
              </label>
              <select
                data-testid="contacts-import-format"
                disabled={busy}
                value={format}
                onChange={(e) => {
                  setFormat(e.target.value as "vcf" | "csv");
                  setPreview(null);
                  setDone(null);
                }}
                className="w-full h-8 px-2 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
              >
                <option value="vcf">vCard (.vcf)</option>
                <option value="csv">CSV (.csv)</option>
              </select>
            </div>
            <div>
              <label className="block font-medium text-[var(--vellum-ink-emphasis)] mb-1">
                {t("settings.import.duplicate_mode")}
              </label>
              <select
                data-testid="contacts-import-mode"
                disabled={busy}
                value={mode}
                onChange={(e) => {
                  setMode(e.target.value as "skip" | "keep_both");
                  setPreview(null);
                  setDone(null);
                }}
                className="w-full h-8 px-2 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
              >
                <option value="skip">{t("people.skip_duplicates")}</option>
                <option value="keep_both">{t("people.keep_both")}</option>
              </select>
            </div>
          </div>

          <div>
            <label className="block font-medium text-[var(--vellum-ink-emphasis)] mb-1">
              {t("people.import_file")}
            </label>
            <input
              data-testid="contacts-import-file"
              type="file"
              disabled={busy}
              accept=".vcf,.csv,text/vcard,text/csv"
              onChange={handleFileChange}
              className="block w-full text-xs text-[var(--vellum-ink-secondary)]"
            />
          </div>

          {preview && (
            <div
              data-testid="contacts-import-preview"
              className="p-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-ground)] space-y-1 tabular-nums"
            >
              <div className="font-medium text-[var(--vellum-ink)]">
                {t("people.import_preview", {
                  count: preview.valid,
                  failed: preview.errors?.length ?? 0,
                })}
              </div>
              <div className="text-[var(--vellum-ink-secondary)]">
                {t("settings.import.preview_summary", {
                  valid: preview.valid,
                  added: preview.added,
                  skipped: preview.skipped,
                })}
              </div>
            </div>
          )}
        </div>

        <div className="px-5 py-3 border-t border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={resetAndClose}
            className="px-3 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
          >
            {t("action.close")}
          </button>
          <button
            type="button"
            data-testid="contacts-import-preview-btn"
            disabled={busy || !content.trim()}
            onClick={() => void handlePreview()}
            className="px-3 py-1.5 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] disabled:opacity-50"
          >
            {t("people.preview_import")}
          </button>
          <button
            type="button"
            data-testid="contacts-import-commit-btn"
            disabled={
              busy || !preview?.valid || !preview.digest || preview.committed
            }
            onClick={() => void handleCommit()}
            className="px-3 py-1.5 rounded-md bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] text-[var(--vellum-cta-foreground)] text-xs font-semibold disabled:opacity-50"
          >
            {t("people.commit_import")}
          </button>
        </div>
      </div>
    </div>
  );
}
