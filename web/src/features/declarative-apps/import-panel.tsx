import { useMemo, useRef, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { Eye, FileUp, ShieldCheck } from "lucide-react";
import { InlineAlert } from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { toast } from "@/components/ui/toast";
import { isStepUpCancelled } from "@/features/openplatform/use-step-up-retry";
import { SuperAdminHint } from "@/features/plugins/plugin-lifecycle";
import {
  importDeclarativeApp,
  parseManifestDocument,
  previewDeclarativeApp,
  type DeclarativeManifestDocument,
} from "./api";
import { PermissionSummary } from "./permission-summary";
import {
  ReminderList,
  parseReminders,
  type DeclarativeReminderDecl,
} from "./reminder-list";
import { ViewPreviewDialog, type PreviewTarget } from "./view-preview-dialog";
import type { DeclarativeImportResult, DeclarativePreview } from "./types";

const MAX_DOCUMENT_BYTES = 256 * 1024;

// Literal keys (no template strings) so the i18n checker can see every use.
const ACTION_LABEL: Record<
  NonNullable<DeclarativePreview["action"]>,
  string
> = {
  install: "declarative_app.action.install",
  new_version: "declarative_app.action.new_version",
  unchanged: "declarative_app.action.unchanged",
  blocked: "declarative_app.action.blocked",
};

type WithStepUp = <T>(
  run: (token?: string) => Promise<T>,
  options?: { proactive?: boolean },
) => Promise<T>;

function parseViews(text: string): PreviewTarget["manifest"] | null {
  try {
    const parsed: unknown = JSON.parse(text);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return null;
    }
    const doc = parsed as PreviewTarget["manifest"];
    return {
      views: Array.isArray(doc.views) ? doc.views : [],
      collections: Array.isArray(doc.collections) ? doc.collections : [],
    };
  } catch {
    return null;
  }
}

function parseReminderDecls(text: string): DeclarativeReminderDecl[] {
  try {
    return parseReminders(JSON.parse(text));
  } catch {
    return [];
  }
}

/**
 * Import flow: pick or paste a document, run the server dry-run, review the
 * issue list and the permission / collection / event diff, then confirm. The
 * confirmation is bound to the digest the dry-run reported.
 */
export function ImportPanel({
  canImport,
  withStepUp,
  onImported,
  errorMessage,
}: {
  canImport: boolean;
  withStepUp: WithStepUp;
  onImported: (result: DeclarativeImportResult) => void;
  errorMessage: (err: unknown) => string;
}) {
  const { t } = useTranslation();
  const message = errorMessage;
  const fileInput = useRef<HTMLInputElement>(null);
  const [text, setText] = useState("");
  const [fileName, setFileName] = useState<string | null>(null);
  const [preview, setPreview] = useState<DeclarativePreview | null>(null);
  // The exact object that was previewed; the import sends this same object so
  // the digest the reviewer saw is the digest that gets imported.
  const [previewed, setPreviewed] =
    useState<DeclarativeManifestDocument | null>(null);
  const [busy, setBusy] = useState<"preview" | "import" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [previewTarget, setPreviewTarget] = useState<PreviewTarget | null>(
    null,
  );

  const reset = () => {
    setText("");
    setFileName(null);
    setPreview(null);
    setPreviewed(null);
    setError(null);
  };

  const onText = (value: string) => {
    setText(value);
    // A changed document invalidates the previous dry-run.
    setPreview(null);
    setPreviewed(null);
    setError(null);
  };

  const onFile = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > MAX_DOCUMENT_BYTES) {
      setError(t("declarative_app.import.too_large"));
      return;
    }
    setFileName(file.name);
    onText(await file.text());
  };

  const runPreview = async () => {
    const manifest = parseManifestDocument(text);
    if (!manifest) {
      setPreview(null);
      setPreviewed(null);
      setError(t("declarative_app.import.invalid_json"));
      return;
    }
    setBusy("preview");
    setError(null);
    try {
      setPreview(await previewDeclarativeApp(manifest));
      setPreviewed(manifest);
    } catch (err) {
      setPreview(null);
      setPreviewed(null);
      setError(message(err));
    } finally {
      setBusy(null);
    }
  };

  const runImport = async () => {
    if (!preview?.digest || !previewed) return;
    const digest = preview.digest;
    const manifest = previewed;
    setBusy("import");
    setError(null);
    try {
      const result = await withStepUp((token) =>
        importDeclarativeApp(manifest, digest, token),
      );
      toast.success(
        result.unchanged
          ? t("declarative_app.import.unchanged")
          : result.staged
            ? t("declarative_app.import.staged")
            : t("declarative_app.import.done"),
      );
      reset();
      onImported(result);
    } catch (err) {
      if (!isStepUpCancelled(err)) setError(message(err));
    } finally {
      setBusy(null);
    }
  };

  const blocked =
    !preview ||
    !previewed ||
    !preview.valid ||
    preview.action === "blocked" ||
    preview.action === "unchanged" ||
    preview.compatible === false;
  const localManifest = useMemo(
    () => (preview?.valid ? parseViews(text) : null),
    [preview, text],
  );

  const reminders = useMemo(
    () => (preview?.valid ? parseReminderDecls(text) : []),
    [preview, text],
  );

  return (
    <section
      className="space-y-3 rounded-lg border p-4"
      aria-labelledby="declarative-import-title"
      data-testid="declarative-import"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="declarative-import-title" className="text-sm font-semibold">
          {t("declarative_app.import.title")}
        </h2>
        <div className="flex items-center gap-2">
          <input
            ref={fileInput}
            type="file"
            accept="application/json,.json"
            className="sr-only"
            tabIndex={-1}
            aria-label={t("declarative_app.import.file")}
            data-testid="declarative-import-file"
            onChange={(e) => void onFile(e)}
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => fileInput.current?.click()}
          >
            <FileUp className="mr-1.5 h-4 w-4" aria-hidden="true" />
            {t("declarative_app.import.choose_file")}
          </Button>
        </div>
      </div>
      {!canImport && (
        <InlineAlert variant="info" message={t("declarative_app.read_only")} />
      )}
      {fileName && <p className="text-xs text-muted-foreground">{fileName}</p>}
      <Textarea
        value={text}
        onChange={(e) => onText(e.target.value)}
        rows={8}
        spellCheck={false}
        placeholder={t("declarative_app.import.placeholder")}
        aria-label={t("declarative_app.import.document")}
        className="font-mono text-xs"
        data-testid="declarative-import-text"
      />
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={!text.trim() || busy !== null}
          onClick={() => void runPreview()}
          data-testid="declarative-dry-run"
        >
          {busy === "preview"
            ? t("common.loading")
            : t("declarative_app.import.dry_run")}
        </Button>
        <SuperAdminHint allowed={canImport}>
          <Button
            type="button"
            size="sm"
            disabled={!canImport || blocked || busy !== null}
            onClick={() => void runImport()}
            data-testid="declarative-confirm-import"
          >
            <ShieldCheck className="mr-1.5 h-4 w-4" aria-hidden="true" />
            {busy === "import"
              ? t("common.submitting")
              : t("declarative_app.import.confirm")}
          </Button>
        </SuperAdminHint>
      </div>
      {error && <InlineAlert message={error} />}
      {preview && (
        <PreviewResult
          preview={preview}
          reminders={reminders}
          onPreviewViews={
            localManifest
              ? () =>
                  setPreviewTarget({
                    appId: preview.app_id ?? "preview",
                    name: preview.name || preview.app_id || "",
                    manifest: localManifest,
                  })
              : undefined
          }
        />
      )}
      <ViewPreviewDialog
        target={previewTarget}
        onClose={() => setPreviewTarget(null)}
      />
    </section>
  );
}

function PreviewResult({
  preview,
  reminders,
  onPreviewViews,
}: {
  preview: DeclarativePreview;
  reminders: DeclarativeReminderDecl[];
  onPreviewViews?: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="space-y-3 border-t pt-3"
      data-testid="declarative-dry-run-result"
    >
      {!preview.valid ? (
        <div role="alert" data-testid="declarative-issues">
          <p className="text-sm font-medium">
            {t("declarative_app.issues.title", {
              count: preview.issues.length,
            })}
          </p>
          <ul className="mt-1 space-y-0.5 font-mono text-xs">
            {preview.issues.map((issue, i) => (
              <li key={`${i}:${issue.code}:${issue.path}`}>
                <span className="font-semibold">{issue.code}</span>{" "}
                <span className="text-muted-foreground">{issue.path}</span>{" "}
                {issue.message}
              </li>
            ))}
          </ul>
        </div>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <span className="font-medium">
              {preview.name || preview.app_id}
            </span>
            <span className="font-mono text-xs">{preview.app_id}</span>
            <Badge variant="outline">v{preview.version}</Badge>
            {preview.unsigned && (
              <Badge variant="warning">
                {t("declarative_app.unsigned_badge")}
              </Badge>
            )}
            {preview.action && (
              <Badge variant="secondary">
                {t(ACTION_LABEL[preview.action])}
              </Badge>
            )}
          </div>
          {preview.digest && (
            <p className="break-all font-mono text-[11px] text-muted-foreground">
              {t("declarative_app.digest")}: {preview.digest}
            </p>
          )}
          {preview.compatible === false && (
            <InlineAlert
              variant="warning"
              message={t("declarative_app.import.incompatible")}
            />
          )}
          {preview.action === "blocked" && (
            <InlineAlert
              variant="warning"
              message={t("declarative_app.import.blocked", {
                reason: preview.conflict ?? "",
              })}
            />
          )}
          {preview.action === "unchanged" && (
            <InlineAlert
              variant="info"
              message={t("declarative_app.import.no_change")}
            />
          )}
          {preview.summary && (
            <p className="text-xs text-muted-foreground">
              {t("declarative_app.import.summary", {
                collections: preview.summary.collections,
                views: preview.summary.views,
                forms: preview.summary.forms,
                operations: preview.summary.operations,
              })}
              {preview.summary.reminders > 0 &&
                ` · ${t("declarative_app.import.summary_reminders", {
                  count: preview.summary.reminders,
                })}`}
            </p>
          )}
          <div>
            <h3 className="mb-1.5 text-xs font-semibold">
              {t("declarative_app.import.permissions")}
            </h3>
            <PermissionSummary
              permissions={preview.permissions}
              diff={preview.permission_diff}
            />
          </div>
          <ReminderList reminders={reminders} />
          {onPreviewViews && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={onPreviewViews}
            >
              <Eye className="mr-1.5 h-4 w-4" aria-hidden="true" />
              {t("declarative_app.import.preview_views")}
            </Button>
          )}
        </>
      )}
    </div>
  );
}
