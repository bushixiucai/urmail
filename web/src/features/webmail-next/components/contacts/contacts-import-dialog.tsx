import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, CheckCircle2, Upload } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  commitPeopleImport,
  previewPeopleImport,
  type MetadataImportResult,
  type PeopleGroup,
} from "@/features/webmail/mailbox-people-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";

const MAX_IMPORT_BYTES = 1024 * 1024; // 1 MB

interface ContactsImportDialogProps {
  isOpen: boolean;
  groups?: PeopleGroup[];
  onClose: () => void;
  onCommitted: (
    targetGroupId?: number | null,
    result?: MetadataImportResult,
  ) => Promise<void> | void;
}

export function ContactsImportDialog({
  isOpen,
  groups = [],
  onClose,
  onCommitted,
}: ContactsImportDialogProps) {
  const { t } = useTranslation();
  const previewApiError = useApiErrorMessage("settings.import.err_preview");
  const commitApiError = useApiErrorMessage("settings.import.err_commit");
  const [format, setFormat] = useState<"vcf" | "csv">("vcf");
  const [mode, setMode] = useState<"skip" | "keep_both">("skip");
  const [targetGroupId, setTargetGroupId] = useState<string>("none");
  const [content, setContent] = useState("");
  const [preview, setPreview] = useState<MetadataImportResult | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<MetadataImportResult | null>(null);

  const resetState = () => {
    setContent("");
    setPreview(null);
    setConfirmed(false);
    setDone(null);
    setError(null);
    setTargetGroupId("none");
  };

  const resetAndClose = () => {
    resetState();
    onClose();
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setPreview(null);
    setConfirmed(false);
    setDone(null);
    setError(null);

    if (file.size > MAX_IMPORT_BYTES) {
      setContent("");
      setError(t("webmail_next.contacts_import_too_large"));
      return;
    }

    try {
      let text: string;
      if (typeof file.arrayBuffer === "function") {
        const buf = await file.arrayBuffer();
        if (buf.byteLength > 0) {
          text = new TextDecoder("utf-8", { fatal: true }).decode(buf);
        } else {
          text = await file.text();
        }
      } else {
        text = await file.text();
      }
      if (text.includes("\uFFFD")) {
        setContent("");
        setError(t("webmail_next.contacts_import_invalid_utf8"));
        return;
      }
      setContent(text);
      if (file.name.toLowerCase().endsWith(".csv")) setFormat("csv");
      else setFormat("vcf");
    } catch (err: unknown) {
      setContent("");
      if (err instanceof TypeError) {
        setError(t("webmail_next.contacts_import_invalid_utf8"));
      } else {
        setError(t("settings.import.err_preview"));
      }
    }
  };

  const handlePreview = async () => {
    if (!content.trim() || busy) return;
    setBusy(true);
    setError(null);
    setDone(null);
    setConfirmed(false);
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
    if (
      !preview?.digest ||
      !preview.valid ||
      preview.committed ||
      !confirmed ||
      busy
    ) {
      return;
    }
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
      const parsedGroupId =
        targetGroupId !== "none" ? Number(targetGroupId) : null;
      await onCommitted(
        parsedGroupId && parsedGroupId > 0 ? parsedGroupId : null,
        res,
      );
    } catch (err: unknown) {
      setError(commitApiError(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={isOpen}
      onOpenChange={(open) => {
        if (!open) resetAndClose();
      }}
    >
      <DialogContent
        data-testid="contacts-import-dialog"
        className="max-w-md rounded-xl border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)] shadow-[var(--um-shadow-card)] p-0 overflow-hidden gap-0"
      >
        <DialogHeader className="px-5 py-4 border-b border-[var(--um-border)] bg-[var(--um-surface)] text-left">
          <DialogTitle className="flex items-center gap-2 text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
            <Upload className="w-4 h-4 text-[var(--um-ink-muted)]" />
            <span>{t("webmail_next.contacts_import_btn")}</span>
          </DialogTitle>
          <DialogDescription className="text-xs text-[var(--um-ink-secondary)] leading-relaxed pt-1">
            {t("people.import_help")}
          </DialogDescription>
        </DialogHeader>

        <div className="p-5 space-y-4 text-xs max-h-[70vh] overflow-y-auto">
          {error && (
            <div
              role="alert"
              data-testid="contacts-import-error"
              className="p-2.5 rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] text-[var(--um-danger-text)] flex items-center gap-2"
            >
              <AlertCircle className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {done && (
            <div
              data-testid="contacts-import-done"
              className="p-2.5 rounded-lg border border-[var(--um-success-border)] bg-[var(--um-success-fill)] text-[var(--um-success-text)] flex items-center gap-2"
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
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("settings.import.format")}
              </label>
              <Select
                disabled={busy}
                value={format}
                onValueChange={(val) => {
                  setFormat(val as "vcf" | "csv");
                  setPreview(null);
                  setConfirmed(false);
                  setDone(null);
                }}
              >
                <SelectTrigger
                  data-testid="contacts-import-format"
                  className="h-8 rounded-lg text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] shadow-none"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="vcf">vCard (.vcf)</SelectItem>
                  <SelectItem value="csv">CSV (.csv)</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("settings.import.duplicate_mode")}
              </label>
              <Select
                disabled={busy}
                value={mode}
                onValueChange={(val) => {
                  setMode(val as "skip" | "keep_both");
                  setPreview(null);
                  setConfirmed(false);
                  setDone(null);
                }}
              >
                <SelectTrigger
                  data-testid="contacts-import-mode"
                  className="h-8 rounded-lg text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] shadow-none"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="skip">
                    {t("people.skip_duplicates")}
                  </SelectItem>
                  <SelectItem value="keep_both">
                    {t("people.keep_both")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          {groups.length > 0 && (
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_import_target_group")}
              </label>
              <Select
                value={targetGroupId}
                onValueChange={setTargetGroupId}
                disabled={busy}
              >
                <SelectTrigger
                  data-testid="contacts-import-group-select"
                  className="h-8 rounded-lg text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] shadow-none"
                >
                  <SelectValue
                    placeholder={t("webmail_next.contacts_import_no_group")}
                  />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">
                    {t("webmail_next.contacts_import_no_group")}
                  </SelectItem>
                  {groups.map((g) => (
                    <SelectItem key={g.id} value={String(g.id)}>
                      {g.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          <div>
            <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
              {t("people.import_file")}
            </label>
            <Input
              data-testid="contacts-import-file"
              type="file"
              disabled={busy}
              accept=".vcf,.csv,text/vcard,text/csv"
              onChange={handleFileChange}
              className="h-auto rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] py-1.5 text-xs text-[var(--um-ink-secondary)] shadow-none"
            />
            <p className="mt-1 text-[11px] text-[var(--um-ink-muted)]">
              {t("webmail_next.contacts_import_file_hint")}
            </p>
          </div>

          {preview && (
            <div
              data-testid="contacts-import-preview"
              className="p-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] space-y-2 tabular-nums"
            >
              <div className="font-medium text-[var(--um-ink)]">
                {t("people.import_preview", {
                  count: preview.valid,
                  failed: preview.errors?.length ?? 0,
                })}
              </div>
              <div className="text-[var(--um-ink-secondary)]">
                {t("settings.import.preview_summary", {
                  valid: preview.valid,
                  added: preview.added,
                  skipped: preview.skipped,
                })}
              </div>

              {preview.names && preview.names.length > 0 && (
                <div className="pt-1 border-t border-[var(--um-border)] space-y-1">
                  <div className="text-[11px] font-medium text-[var(--um-ink-secondary)]">
                    {t("webmail_next.contacts_import_preview_names")}
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {preview.names.slice(0, 8).map((name, i) => (
                      <span
                        key={i}
                        className="px-1.5 py-0.5 rounded-md bg-[var(--um-surface-muted)] text-[11px] text-[var(--um-ink)]"
                      >
                        {name}
                      </span>
                    ))}
                    {preview.names.length > 8 && (
                      <span className="text-[11px] text-[var(--um-ink-muted)]">
                        +{preview.names.length - 8}
                      </span>
                    )}
                  </div>
                </div>
              )}

              {preview.errors && preview.errors.length > 0 && (
                <div
                  data-testid="contacts-import-row-errors"
                  className="pt-1 border-t border-[var(--um-border)] space-y-1"
                >
                  <div className="text-[11px] font-medium text-[var(--um-danger-text)]">
                    {t("webmail_next.contacts_import_row_errors")}
                  </div>
                  <ul className="max-h-24 overflow-y-auto space-y-0.5 text-[11px] text-[var(--um-danger-text)]">
                    {preview.errors.map((rowErr, idx) => (
                      <li key={idx}>
                        #{rowErr.index + 1}: {t(rowErr.key)}
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              {!preview.committed && preview.valid > 0 && (
                <label className="pt-2 border-t border-[var(--um-border)] flex items-center gap-2 cursor-pointer text-[var(--um-ink)]">
                  <Checkbox
                    data-testid="contacts-import-confirm-checkbox"
                    checked={confirmed}
                    onCheckedChange={(v) => setConfirmed(v === true)}
                  />
                  <span>{t("webmail_next.contacts_import_confirm_check")}</span>
                </label>
              )}
            </div>
          )}
        </div>

        <DialogFooter className="px-5 py-3 border-t border-[var(--um-border)] bg-[var(--um-surface)] flex-row items-center justify-end gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-testid="contacts-import-cancel-btn"
            onClick={resetAndClose}
            className="h-8 rounded-lg px-3 text-xs text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
          >
            {t("action.cancel")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="contacts-import-preview-btn"
            disabled={busy || !content.trim()}
            onClick={() => void handlePreview()}
            className="h-8 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-xs font-medium text-[var(--um-ink)] shadow-none hover:bg-[var(--um-surface-muted)]"
          >
            {t("people.preview_import")}
          </Button>
          <Button
            type="button"
            size="sm"
            data-testid="contacts-import-commit-btn"
            disabled={
              busy ||
              !preview?.valid ||
              !preview.digest ||
              preview.committed ||
              !confirmed
            }
            onClick={() => void handleCommit()}
            className="h-8 rounded-lg bg-primary hover:bg-primary/90 px-3 text-primary-foreground text-xs font-medium"
          >
            {t("people.commit_import")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
