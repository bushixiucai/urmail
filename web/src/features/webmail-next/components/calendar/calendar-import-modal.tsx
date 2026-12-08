import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Upload } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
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
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  commitPeopleImport,
  previewPeopleImport,
  type MailboxCalendar,
  type MetadataImportInput,
  type MetadataImportResult,
} from "@/features/webmail/mailbox-people-api";

interface CalendarImportModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onImported: () => Promise<void> | void;
  calendars?: MailboxCalendar[];
  defaultCalendarId?: number;
}

export function CalendarImportModal({
  open,
  onOpenChange,
  onImported,
  calendars = [],
  defaultCalendarId,
}: CalendarImportModalProps) {
  const { t } = useTranslation();
  const apiError = useApiErrorMessage();
  const [mode, setMode] = useState<"skip" | "keep_both">("skip");
  const [targetCalendarId, setTargetCalendarId] = useState<string>(() =>
    String(defaultCalendarId || calendars[0]?.id || ""),
  );
  const [file, setFile] = useState<File>();
  const [input, setInput] = useState<MetadataImportInput>();
  const [preview, setPreview] = useState<MetadataImportResult>();
  const [result, setResult] = useState<MetadataImportResult>();
  const [confirmed, setConfirmed] = useState(false);
  const [idempotencyKey, setIdempotencyKey] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const requestRef = useRef<AbortController | null>(null);

  const resetPreview = useCallback(() => {
    setPreview(undefined);
    setInput(undefined);
    setResult(undefined);
    setConfirmed(false);
    setError("");
    setNotice("");
  }, []);

  useEffect(() => {
    setFile(undefined);
    setIdempotencyKey("");
    setTargetCalendarId(String(defaultCalendarId || calendars[0]?.id || ""));
    resetPreview();
  }, [open, resetPreview, defaultCalendarId, calendars]);

  const inspect = async () => {
    if (!file || busy) return;
    setBusy(true);
    resetPreview();
    requestRef.current = new AbortController();
    try {
      if (file.size > 1 << 20) throw new Error("IMPORT_SIZE");
      let content: string;
      try {
        content = new TextDecoder("utf-8", { fatal: true }).decode(
          await file.arrayBuffer(),
        );
      } catch {
        throw new Error("IMPORT_ENCODING");
      }
      const extension = file.name.split(".").pop()?.toLowerCase();
      if (extension !== "ics" && extension !== "csv") {
        throw new Error("IMPORT_FORMAT");
      }
      const calId = Number(targetCalendarId);
      const source: MetadataImportInput & { calendar_id?: number } = {
        kind: "calendar",
        format: extension,
        mode,
        content,
        ...(calId > 0 ? { calendar_id: calId } : {}),
      };
      const inspected = await previewPeopleImport(
        source,
        requestRef.current.signal,
      );
      setInput({ ...source, digest: inspected.digest });
      setPreview(inspected);
      const storageKey = `urmail.metadata-import.${inspected.digest}`;
      const prior = sessionStorage.getItem(storageKey);
      const nextKey = prior || crypto.randomUUID();
      sessionStorage.setItem(storageKey, nextKey);
      setIdempotencyKey(nextKey);
    } catch (e) {
      setError(
        e instanceof Error && e.message === "IMPORT_ENCODING"
          ? t("people.import_encoding")
          : e instanceof Error && e.message === "IMPORT_SIZE"
            ? t("people.import_size")
            : e instanceof Error && e.message === "IMPORT_FORMAT"
              ? t("people.import_format")
              : apiError(e),
      );
    } finally {
      setBusy(false);
      requestRef.current = null;
    }
  };

  const commit = async () => {
    if (!input || !preview || !confirmed || busy) return;
    setBusy(true);
    setError("");
    setNotice("");
    requestRef.current = new AbortController();
    try {
      const imported = await commitPeopleImport(
        input,
        idempotencyKey,
        requestRef.current.signal,
      );
      setResult(imported);
      setPreview(undefined);
      sessionStorage.removeItem(`urmail.metadata-import.${input.digest}`);
      setNotice(t("people.import_complete"));
      await onImported();
    } catch (e) {
      setError(
        requestRef.current?.signal.aborted
          ? t("people.import_cancel_pending")
          : apiError(e),
      );
    } finally {
      setBusy(false);
      requestRef.current = null;
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        data-testid="calendar-import-modal"
        className="sm:max-w-lg border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
      >
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Upload className="h-4 w-4 text-[var(--vellum-ai-accent-strong)]" />
            <span>{t("webmail_next.calendar_import_btn")}</span>
          </DialogTitle>
        </DialogHeader>

        <div className="space-y-4 text-sm">
          <p className="text-xs text-[var(--vellum-ink-secondary)]">
            {t("people.import_help")}
          </p>

          <div className="grid gap-3 sm:grid-cols-2">
            {calendars.length > 0 && (
              <div className="grid gap-1 text-xs font-medium sm:col-span-2">
                <span>{t("webmail_next.calendar_belong")}</span>
                <Select
                  value={targetCalendarId}
                  disabled={busy}
                  onValueChange={(val) => {
                    setTargetCalendarId(val);
                    resetPreview();
                  }}
                >
                  <SelectTrigger
                    aria-label={t("webmail_next.calendar_belong")}
                    data-testid="import-calendar-select"
                    className="h-9 border-[var(--vellum-border)] bg-[var(--vellum-surface)] text-xs"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent className="border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]">
                    {calendars.map((cal) => (
                      <SelectItem key={cal.id} value={String(cal.id)}>
                        {cal.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            <div className="grid gap-1 text-xs font-medium">
              <span>{t("people.duplicates")}</span>
              <Select
                disabled={busy}
                value={mode}
                onValueChange={(val) => {
                  setMode(val as "skip" | "keep_both");
                  resetPreview();
                }}
              >
                <SelectTrigger
                  aria-label={t("people.duplicates")}
                  className="h-9 border-[var(--vellum-border)] bg-[var(--vellum-surface)] px-2.5 text-xs"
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

            <label className="grid gap-1 text-xs font-medium">
              {t("people.import_file")}
              <Input
                type="file"
                accept=".ics,.csv"
                disabled={busy}
                onChange={(e) => {
                  setFile(e.target.files?.[0]);
                  resetPreview();
                }}
                className="border-[var(--vellum-border)] bg-[var(--vellum-surface)] text-xs"
              />
            </label>
          </div>

          <div className="flex items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy || !file}
              onClick={() => void inspect()}
              className="border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
            >
              {t("people.preview_import")}
            </Button>
            {busy && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => requestRef.current?.abort()}
              >
                {t("people.request_cancel")}
              </Button>
            )}
          </div>

          {busy && (
            <p
              role="status"
              className="text-xs text-[var(--vellum-ink-secondary)]"
            >
              {t("people.import_working")}
            </p>
          )}

          {error && (
            <p
              role="alert"
              className="text-xs text-[var(--vellum-danger-text)]"
            >
              {error}
            </p>
          )}

          {notice && (
            <p
              role="status"
              className="text-xs font-medium text-[var(--vellum-success-text)]"
            >
              {notice}
            </p>
          )}

          {preview && (
            <div className="space-y-3 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] p-3">
              <p className="text-xs font-semibold">
                {t("people.import_preview", {
                  count: preview.valid,
                  failed: preview.errors.length,
                })}
              </p>
              {(preview.names?.length ?? 0) > 0 && (
                <ul className="max-h-36 list-disc list-inside overflow-y-auto text-xs text-[var(--vellum-ink-secondary)]">
                  {preview.names!.slice(0, 100).map((name, idx) => (
                    <li key={idx} className="truncate">
                      {name}
                    </li>
                  ))}
                </ul>
              )}
              {(preview.names?.length ?? 0) > 100 && (
                <p className="text-xs text-[var(--vellum-ink-secondary)]">
                  {t("people.preview_first")}
                </p>
              )}
              {preview.errors.length > 0 && (
                <ul className="text-xs text-[var(--vellum-danger-text)]">
                  {preview.errors.map((err) => (
                    <li key={err.index}>
                      {t("people.import_row_error", { index: err.index })}
                    </li>
                  ))}
                </ul>
              )}
              <label className="flex items-start gap-2 text-xs cursor-pointer">
                <Checkbox
                  checked={confirmed}
                  disabled={busy}
                  onCheckedChange={(checked) => setConfirmed(checked === true)}
                />
                <span>
                  {t(
                    mode === "skip"
                      ? "people.confirm_import_skip"
                      : "people.confirm_import_keep",
                  )}
                </span>
              </label>
              <Button
                type="button"
                size="sm"
                disabled={!confirmed || busy || preview.valid === 0}
                onClick={() => void commit()}
                className="bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] hover:bg-[var(--vellum-cta-hover)]"
              >
                {t("people.commit_import")}
              </Button>
            </div>
          )}

          {result && (
            <p role="status" className="text-xs text-[var(--vellum-ink)]">
              {t("people.import_counts", {
                added: result.added,
                skipped: result.skipped,
                failed: result.errors.length,
              })}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            className="border-[var(--vellum-border)] bg-[var(--vellum-surface-muted)] hover:bg-[var(--vellum-row-hover)]"
          >
            {t("action.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
