import { useContext, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { QueryClientContext } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  previewPeopleImport,
  commitPeopleImport,
  peopleImportHistory,
  downloadPeopleFile,
  type MetadataImportResult,
} from "@/features/webmail/mailbox-people-api";
import {
  Upload,
  Download,
  CheckCircle2,
  AlertCircle,
  History,
} from "lucide-react";

type ImportFormat = "vcf" | "csv" | "ics";

export interface ImportMigrationSectionProps {
  hideHeader?: boolean;
}

export function ImportMigrationSection({
  hideHeader = false,
}: ImportMigrationSectionProps = {}) {
  const { t } = useTranslation();
  const queryClient = useContext(QueryClientContext) ?? null;
  const [format, setFormat] = useState<ImportFormat>("vcf");
  const [mode, setMode] = useState<"skip" | "keep_both">("skip");
  const [content, setContent] = useState("");
  const [preview, setPreview] = useState<MetadataImportResult | null>(null);
  const [history, setHistory] = useState<
    {
      id: number;
      kind: string;
      idempotency_key: string;
      result: MetadataImportResult;
    }[]
  >([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);

  const [historyFailed, setHistoryFailed] = useState(false);

  const loadHistory = async () => {
    try {
      const res = await peopleImportHistory();
      setHistory(res.imports || []);
      setHistoryFailed(false);
    } catch {
      setHistoryFailed(true);
    }
  };

  useEffect(() => {
    void loadHistory();
  }, []);

  const exportFile = async (url: string, filename: string) => {
    setError(null);
    try {
      await downloadPeopleFile(url, filename);
    } catch {
      setError(t("settings.import.err_export"));
    }
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setPreview(null);
    setBusy(true);
    try {
      const text = await file.text();
      setContent(text);
      setPreview(null);
      if (file.name.toLowerCase().endsWith(".ics")) setFormat("ics");
      else if (file.name.toLowerCase().endsWith(".csv")) setFormat("csv");
      else if (file.name.toLowerCase().endsWith(".vcf")) setFormat("vcf");
    } catch {
      setContent("");
      setError(t("settings.import.err_preview"));
    } finally {
      setBusy(false);
    }
  };

  const handlePreview = async () => {
    if (!content.trim()) return;
    try {
      setBusy(true);
      setError(null);
      setSuccess(null);
      const kind: "contacts" | "calendar" =
        format === "ics" ? "calendar" : "contacts";
      const res = await previewPeopleImport({ kind, format, content, mode });
      setPreview(res);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg || t("settings.import.err_preview", "Preview failed."));
    } finally {
      setBusy(false);
    }
  };

  const handleCommit = async () => {
    if (!preview?.digest || preview.committed || !preview.valid) return;
    try {
      setBusy(true);
      setError(null);
      const kind: "contacts" | "calendar" =
        format === "ics" ? "calendar" : "contacts";
      const key = `import-${format}-${preview.digest}`;
      const res = await commitPeopleImport(
        { kind, format, content, mode, digest: preview.digest },
        key,
      );
      setPreview(res);
      setSuccess(
        t(
          "settings.import.commit_success",
          "Imported {{added}} items ({{skipped}} skipped).",
          { added: res.added, skipped: res.skipped },
        ),
      );
      if (queryClient) {
        await Promise.all([
          queryClient.invalidateQueries({ queryKey: ["people-contacts"] }),
          queryClient.invalidateQueries({ queryKey: ["people-groups"] }),
          queryClient.invalidateQueries({ queryKey: ["people-events"] }),
          queryClient.invalidateQueries({ queryKey: ["people-calendars"] }),
          queryClient.invalidateQueries({ queryKey: ["contact-duplicates"] }),
        ]);
      }
      await loadHistory();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg || t("settings.import.err_commit", "Import failed."));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-6" data-testid="import-migration-section">
      {!hideHeader && (
        <div className="border-b border-[var(--um-border)] pb-4">
          <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
            <Upload className="w-5 h-5 text-[var(--um-ink-secondary)]" />
            <span>{t("settings.import.title", "Import & Export")}</span>
          </h3>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
            {t(
              "settings.import.subtitle",
              "Import contacts (vCard/CSV) and calendar events (ICS), or export your mailbox data.",
            )}
          </p>
        </div>
      )}

      {error && (
        <div className="p-3 bg-[var(--um-danger-fill-soft)] border border-[var(--um-danger-border)] rounded-lg text-[var(--um-danger-text)] text-xs flex items-center gap-2">
          <AlertCircle className="w-4 h-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {success && (
        <div className="p-3 bg-[var(--um-success-fill)] border border-[var(--um-success-border)] rounded-lg text-[var(--um-color-success)] text-xs flex items-center gap-2">
          <CheckCircle2 className="w-4 h-4 shrink-0 text-[var(--um-success-text)]" />
          <span>{success}</span>
        </div>
      )}

      {/* Quick Exports */}
      <div className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-3">
        <h4 className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
          {t("settings.import.export_title", "Export Mailbox Data")}
        </h4>
        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() =>
              void exportFile("/contacts/export.vcf", "contacts.vcf")
            }
            className="h-8 px-3 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs font-normal hover:bg-[var(--um-ground)] gap-1.5"
          >
            <Download className="w-3.5 h-3.5" />
            <span>
              {t("settings.import.export_vcf", "Export Contacts (.vcf)")}
            </span>
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              const now = new Date();
              const start = new Date(now.getFullYear() - 1, 0, 1).toISOString();
              const end = new Date(now.getFullYear() + 2, 11, 31).toISOString();
              void exportFile(
                `/calendars/export.ics?${new URLSearchParams({ from: start, to: end })}`,
                "calendar.ics",
              );
            }}
            className="h-8 px-3 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs font-normal hover:bg-[var(--um-ground)] gap-1.5"
          >
            <Download className="w-3.5 h-3.5" />
            <span>
              {t("settings.import.export_ics", "Export Calendar (.ics)")}
            </span>
          </Button>
        </div>
      </div>

      {/* Import Form */}
      <div className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-3">
        <h4 className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
          {t("settings.import.import_title", "Import Data")}
        </h4>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
              {t("settings.import.format", "Format")}
            </label>
            <select
              disabled={busy}
              value={format}
              onChange={(e) => {
                setFormat(e.target.value as ImportFormat);
                setPreview(null);
              }}
              className="w-full h-9 px-2.5 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
            >
              <option value="vcf">vCard (.vcf)</option>
              <option value="csv">
                {t("settings.import.format_csv", "CSV Contacts (.csv)")}
              </option>
              <option value="ics">iCalendar (.ics)</option>
            </select>
          </div>
          <div>
            <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
              {t("settings.import.duplicate_mode", "Duplicates")}
            </label>
            <select
              disabled={busy}
              value={mode}
              onChange={(e) => {
                setMode(e.target.value as "skip" | "keep_both");
                setPreview(null);
                setSuccess(null);
              }}
              className="w-full h-9 px-2.5 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
            >
              <option value="skip">
                {t("settings.import.mode_skip", "Skip duplicates")}
              </option>
              <option value="keep_both">
                {t("settings.import.mode_keep_both", "Keep both")}
              </option>
            </select>
          </div>
        </div>

        <Input
          disabled={busy}
          type="file"
          accept=".vcf,.csv,.ics,text/vcard,text/csv,text/calendar"
          onChange={handleFileChange}
          className="h-auto rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] py-1.5 text-xs text-[var(--um-ink-secondary)]"
        />

        {preview && (
          <div className="p-3 rounded-lg bg-[var(--um-ground)] text-xs space-y-1 tabular-nums">
            <div>
              {t(
                "settings.import.preview_summary",
                "Valid: {{valid}} • Added: {{added}} • Skipped: {{skipped}}",
                {
                  valid: preview.valid,
                  added: preview.added,
                  skipped: preview.skipped,
                },
              )}
            </div>
            {preview.errors.length > 0 && (
              <p role="status">
                {t("settings.import.invalid_items", {
                  count: preview.errors.length,
                  indices: preview.errors
                    .map((item) => item.index)
                    .slice(0, 12)
                    .join(", "),
                })}
              </p>
            )}
          </div>
        )}

        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy || !content.trim()}
            onClick={handlePreview}
            className="h-8 px-3 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs font-medium"
          >
            {t("settings.import.preview_btn", "Preview")}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={
              busy || !preview?.valid || !preview.digest || preview.committed
            }
            onClick={handleCommit}
            className="h-8 px-3 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold"
          >
            {t("settings.import.commit_btn", "Import Now")}
          </Button>
        </div>
      </div>

      {historyFailed && (
        <p role="status">
          {t("settings.import.err_history")}{" "}
          <Button
            type="button"
            variant="link"
            size="sm"
            onClick={() => void loadHistory()}
            className="h-auto p-0 text-xs"
          >
            {t("action.retry")}
          </Button>
        </p>
      )}
      {history.length > 0 && (
        <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-4 space-y-1">
          <h4 className="flex items-center gap-1.5 pb-2 text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
            <History className="w-3.5 h-3.5 text-[var(--um-ink-secondary)]" />
            <span>{t("settings.import.history_title", "Recent Imports")}</span>
          </h4>
          {history.slice(0, 5).map((item) => (
            <div
              key={item.id}
              className="flex items-center justify-between border-t border-[var(--um-border)] py-2.5 text-xs tabular-nums"
            >
              <span className="font-medium uppercase">{item.kind}</span>
              <span className="text-[var(--um-ink-secondary)]">
                +{item.result.added} / {item.result.skipped}{" "}
                {t("settings.import.skipped_label", "skipped")}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
