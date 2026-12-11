import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  listMailboxSnippets,
  createMailboxSnippet,
  updateMailboxSnippet,
  deleteMailboxSnippet,
  type MailboxSnippet,
} from "@/features/webmail/mailbox-api";
import {
  FileText,
  Plus,
  Trash2,
  Save,
  CheckCircle2,
  AlertCircle,
  Pencil,
} from "lucide-react";

export interface SnippetsSectionProps {
  hideHeader?: boolean;
}

export function SnippetsSection({
  hideHeader = false,
}: SnippetsSectionProps = {}) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);

  const [snippets, setSnippets] = useState<MailboxSnippet[]>([]);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [title, setTitle] = useState("");
  const [shortcut, setShortcut] = useState("");
  const [content, setContent] = useState("");

  const loadSnippets = async () => {
    try {
      setLoading(true);
      setError(null);
      const res = await listMailboxSnippets();
      setSnippets(res.snippets || []);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.snippets.err_fetch", "Failed to load snippets."),
      );
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadSnippets();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const resetForm = () => {
    setEditingId(null);
    setTitle("");
    setShortcut("");
    setContent("");
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title.trim() || !content.trim()) return;
    try {
      setSaving(true);
      setError(null);
      setSuccess(null);
      const body = {
        title: title.trim(),
        content: content.trim(),
        shortcut: shortcut.trim() || undefined,
      };
      if (editingId != null) {
        await updateMailboxSnippet(editingId, body);
      } else {
        await createMailboxSnippet(body);
      }
      resetForm();
      await loadSnippets();
      setSuccess(t("settings.snippets.saved", "Snippet saved."));
      setTimeout(() => setSuccess(null), 3000);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.snippets.err_save", "Failed to save snippet."),
      );
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: number) => {
    try {
      setError(null);
      await deleteMailboxSnippet(id);
      if (editingId === id) resetForm();
      await loadSnippets();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(
        msg || t("settings.snippets.err_delete", "Failed to delete snippet."),
      );
    }
  };

  return (
    <div className="space-y-6" data-testid="snippets-section">
      {!hideHeader && (
        <div className="border-b border-[var(--um-border)] pb-4">
          <h3 className="text-base font-semibold text-[var(--um-ink)] flex items-center gap-2">
            <FileText className="w-5 h-5 text-[var(--um-ink-secondary)]" />
            <span>{t("settings.snippets.title", "Reusable Snippets")}</span>
          </h3>
          <p className="text-xs text-[var(--um-ink-secondary)] mt-1">
            {t(
              "settings.snippets.subtitle",
              "Save common replies and templates to insert quickly in the composer.",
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

      <form
        onSubmit={handleSubmit}
        className="p-4 border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] rounded-xl space-y-3"
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
              {t("settings.snippets.field_title", "Title")}
            </label>
            <Input
              data-testid="input-snippet-title"
              type="text"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder={t(
                "settings.snippets.title_placeholder",
                "e.g. Support Follow-up",
              )}
              required
              className="h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
            />
          </div>
          <div>
            <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
              {t("settings.snippets.field_shortcut", "Shortcut (optional)")}
            </label>
            <Input
              data-testid="input-snippet-shortcut"
              type="text"
              value={shortcut}
              onChange={(e) => setShortcut(e.target.value)}
              placeholder="/followup"
              className="h-9 px-3 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg"
            />
          </div>
        </div>

        <div>
          <label className="block text-xs font-semibold text-[var(--um-ink-emphasis)] mb-1">
            {t("settings.snippets.field_content", "Template Body")}
          </label>
          <textarea
            data-testid="textarea-snippet-content"
            rows={4}
            value={content}
            onChange={(e) => setContent(e.target.value)}
            required
            placeholder={t(
              "settings.snippets.content_placeholder",
              "Write reusable message text...",
            )}
            className="w-full p-2.5 text-xs rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
          />
        </div>

        <div className="flex items-center justify-end gap-2">
          {editingId != null && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={resetForm}
              className="h-8 px-3 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
            >
              {t("common.cancel", "Cancel")}
            </Button>
          )}
          <Button
            data-testid="btn-save-snippet"
            type="submit"
            size="sm"
            disabled={saving}
            className="h-8 px-3 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)] text-xs font-semibold shadow-sm gap-1.5"
          >
            {editingId != null ? (
              <Save className="w-3.5 h-3.5" />
            ) : (
              <Plus className="w-3.5 h-3.5" />
            )}
            <span>
              {editingId != null
                ? t("settings.snippets.update_btn", "Update Snippet")
                : t("settings.snippets.create_btn", "Add Snippet")}
            </span>
          </Button>
        </div>
      </form>

      {loading ? (
        <div className="p-4 text-xs text-[var(--um-ink-secondary)]">
          {t("common.loading", "Loading...")}
        </div>
      ) : snippets.length === 0 ? (
        <div className="rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] px-6 py-10 text-center text-xs text-[var(--um-ink-muted)]">
          {t("settings.snippets.empty", "No snippets created yet.")}
        </div>
      ) : (
        <div className="divide-y divide-[var(--um-border)] overflow-hidden rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]">
          {snippets.map((item) => (
            <div
              key={item.id}
              data-testid={`snippet-item-${item.id}`}
              className="flex items-start justify-between gap-3 px-4 py-3.5"
            >
              <div className="space-y-1 min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <span className="text-xs font-semibold text-[var(--um-ink)]">
                    {item.title}
                  </span>
                  {item.shortcut && (
                    <code className="px-1.5 py-0.5 rounded-md bg-[var(--um-surface-muted)] text-[11px] text-[var(--um-ink-secondary)]">
                      {item.shortcut}
                    </code>
                  )}
                </div>
                <p className="text-xs text-[var(--um-ink-secondary)] whitespace-pre-wrap line-clamp-3">
                  {item.content}
                </p>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  onClick={() => {
                    setEditingId(item.id);
                    setTitle(item.title);
                    setShortcut(item.shortcut || "");
                    setContent(item.content);
                  }}
                  className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                  aria-label={t("action.edit", "Edit")}
                >
                  <Pencil className="w-3.5 h-3.5" />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  onClick={() => handleDelete(item.id)}
                  className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
                  aria-label={t("common.delete", "Delete")}
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
