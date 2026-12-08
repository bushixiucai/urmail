import { useState, useRef, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { useEditor, EditorContent } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import Link from "@tiptap/extension-link";
import {
  Bold,
  Italic,
  Underline as UnderlineIcon,
  Strikethrough,
  Link as LinkIcon,
  Palette,
  List,
  ListOrdered,
  Quote,
  Code,
  FileCode,
  Undo2,
  Redo2,
} from "lucide-react";
import { FontColorMark } from "@/features/webmail/font-color-mark";
import type { MailboxSnippet } from "@/features/webmail/mailbox-api";
import { useDismissable } from "../hooks/use-dismissable";
import { WebmailSelectionPolish } from "./ai/webmail-selection-polish";
import { useMailboxAICapabilities } from "../hooks/use-mailbox-ai-capabilities";

export interface WebmailEditorApi {
  insertContent: (text: string) => void;
}

const TEXT_COLOR_PRESETS = [
  { id: "default", value: "", labelKey: "webmail_next.editor_color_default" },
  {
    id: "ink",
    value: "rgb(24, 24, 27)",
    labelKey: "webmail_next.editor_color_ink",
  },
  {
    id: "red",
    value: "rgb(220, 38, 38)",
    labelKey: "webmail_next.editor_color_red",
  },
  {
    id: "amber",
    value: "rgb(217, 119, 6)",
    labelKey: "webmail_next.editor_color_amber",
  },
  {
    id: "green",
    value: "rgb(22, 163, 74)",
    labelKey: "webmail_next.editor_color_green",
  },
  {
    id: "blue",
    value: "rgb(37, 99, 235)",
    labelKey: "webmail_next.editor_color_blue",
  },
  {
    id: "purple",
    value: "rgb(147, 51, 234)",
    labelKey: "webmail_next.editor_color_purple",
  },
];

interface WebmailEditorTiptapProps {
  content: string;
  isPlainText: boolean;
  onChange: (html: string, text: string) => void;
  onTogglePlainText: () => void;
  onOpenAISettings?: () => void;
  snippets?: MailboxSnippet[];
  editorApiRef?: React.MutableRefObject<WebmailEditorApi | null>;
}

export function WebmailEditorTiptap({
  content,
  isPlainText,
  onChange,
  onTogglePlainText,
  onOpenAISettings,
  snippets = [],
  editorApiRef,
}: WebmailEditorTiptapProps) {
  const { t } = useTranslation();
  const aiCaps = useMailboxAICapabilities();
  const containerRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const snippetsRef = useRef(snippets);
  snippetsRef.current = snippets;

  const [linkPopoverOpen, setLinkPopoverOpen] = useState(false);
  const [linkUrl, setLinkUrl] = useState("https://");
  const linkPopoverRef = useRef<HTMLDivElement>(null);
  const linkButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    linkPopoverOpen,
    linkPopoverRef,
    () => setLinkPopoverOpen(false),
    linkButtonRef,
  );

  const [colorPopoverOpen, setColorPopoverOpen] = useState(false);
  const colorPopoverRef = useRef<HTMLDivElement>(null);
  const colorButtonRef = useRef<HTMLButtonElement>(null);
  useDismissable(
    colorPopoverOpen,
    colorPopoverRef,
    () => setColorPopoverOpen(false),
    colorButtonRef,
  );

  const [polishSelection, setPolishSelection] = useState<{
    text: string;
    position: { top: number; left: number };
  } | null>(null);

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        heading: { levels: [1, 2, 3] },
        link: false,
      }),
      Link.configure({
        openOnClick: false,
      }),
      FontColorMark,
    ],
    content,
    onUpdate: ({ editor }) => {
      onChange(editor.getHTML(), editor.getText());
    },
    editorProps: {
      attributes: {
        class:
          "prose prose-sm max-w-none focus:outline-none min-h-[220px] p-3 text-sm text-[var(--vellum-ink)]",
      },
      handleKeyDown: (view, event) => {
        if (event.key !== " " && event.key !== "Enter") return false;
        const activeSnippets = snippetsRef.current;
        if (!activeSnippets.length) return false;
        const { state } = view;
        const { from, empty } = state.selection;
        if (!empty) return false;
        const $from = state.selection.$from;
        const textBefore = $from.parent.textBetween(
          0,
          $from.parentOffset,
          undefined,
          "\ufffc",
        );
        const match = textBefore.match(/(?:^|\s)(\/[^\s/]+)$/);
        if (!match) return false;
        const token = match[1];
        const shortcut = token.slice(1);
        const found = activeSnippets.find((s) => s.shortcut === shortcut);
        if (!found) return false;
        const replaceFrom = from - token.length;
        const tr = state.tr.insertText(
          event.key === " " ? `${found.content} ` : found.content,
          replaceFrom,
          from,
        );
        view.dispatch(tr);
        if (event.key === " ") {
          event.preventDefault();
          return true;
        }
        return false;
      },
    },
  });

  useEffect(() => {
    if (!editorApiRef) return;
    editorApiRef.current = {
      insertContent: (text: string) => {
        if (!isPlainText && editor && !editor.isDestroyed) {
          editor.chain().focus().insertContent(text).run();
          return;
        }
        const textarea = textareaRef.current;
        if (textarea) {
          const start = textarea.selectionStart ?? content.length;
          const end = textarea.selectionEnd ?? content.length;
          const updated = content.slice(0, start) + text + content.slice(end);
          onChange(updated, updated);
          return;
        }
        const appended = `${content}${content ? "\n" : ""}${text}`;
        onChange(appended, appended);
      },
    };
    return () => {
      if (editorApiRef) editorApiRef.current = null;
    };
  }, [editor, editorApiRef, isPlainText, content, onChange]);

  // Keep editor content in sync when updated from parent (rollback or AI draft)
  useEffect(() => {
    if (editor && !editor.isDestroyed) {
      const currentHtml = editor.getHTML();
      const currentText = editor.getText();
      if (content !== currentHtml && content !== currentText) {
        editor.commands.setContent(content, { emitUpdate: false });
      }
    }
  }, [content, editor]);

  // Track text selection for in-situ polish micro-capsule (selection >= 5 characters)
  useEffect(() => {
    const handleSelectionChange = () => {
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed) {
        setPolishSelection(null);
        return;
      }
      const text = sel.toString().trim();
      if (text.length < 5) {
        setPolishSelection(null);
        return;
      }
      const container = containerRef.current;
      if (
        !container ||
        !sel.anchorNode ||
        !container.contains(sel.anchorNode)
      ) {
        setPolishSelection(null);
        return;
      }

      try {
        const range = sel.getRangeAt(0);
        const rect = range.getBoundingClientRect();
        if (rect.width === 0 && rect.height === 0) return;
        const top = Math.max(10, rect.top - 36);
        const left = rect.left + rect.width / 2;
        setPolishSelection({ text, position: { top, left } });
      } catch {
        // Selection range out of scope
      }
    };

    document.addEventListener("selectionchange", handleSelectionChange);
    return () => {
      document.removeEventListener("selectionchange", handleSelectionChange);
    };
  }, []);

  const handleReplaceSelection = (revisedText: string) => {
    if (!isPlainText && editor && !editor.isDestroyed) {
      editor.chain().focus().insertContent(revisedText).run();
      setPolishSelection(null);
      return;
    }

    const textarea = textareaRef.current;
    if (textarea) {
      const start = textarea.selectionStart;
      const end = textarea.selectionEnd;
      const updated =
        content.slice(0, start) + revisedText + content.slice(end);
      onChange(updated, updated);
      setPolishSelection(null);
    }
  };

  // Plain-text snapshot of the draft: the polish request needs the whole draft
  // body as context, and the assist endpoint rejects an empty body.
  const draftPlainText = isPlainText ? content : editor?.getText() || content;

  if (isPlainText) {
    return (
      <div
        ref={containerRef}
        className="flex-1 flex flex-col min-h-[260px] bg-[var(--vellum-surface)] relative"
      >
        <textarea
          ref={textareaRef}
          data-testid="plaintext-editor"
          value={content}
          onChange={(e) => onChange(e.target.value, e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== " " && e.key !== "Enter") return;
            if (!snippets.length) return;
            const el = e.currentTarget;
            const pos = el.selectionStart ?? content.length;
            const before = content.slice(0, pos);
            const match = before.match(/(?:^|\s)(\/[^\s/]+)$/);
            if (!match) return;
            const token = match[1];
            const found = snippets.find((s) => s.shortcut === token.slice(1));
            if (!found) return;
            e.preventDefault();
            const insertion =
              e.key === " " ? `${found.content} ` : `${found.content}\n`;
            const updated =
              content.slice(0, pos - token.length) +
              insertion +
              content.slice(pos);
            onChange(updated, updated);
          }}
          placeholder={t(
            "webmail_next.editor_plaintext_placeholder",
            "Compose email in plain text...",
          )}
          className="flex-1 w-full p-3 text-sm text-[var(--vellum-ink)] outline-none resize-none font-mono"
        />
        <div className="h-9 px-3 border-t border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between text-xs text-[var(--vellum-ink-secondary)]">
          <span className="text-xs">
            {t("webmail_next.editor_plaintext_mode", "Plain Text Mode")}
          </span>
          <button
            type="button"
            onClick={onTogglePlainText}
            className="text-xs text-[var(--vellum-ink)] hover:underline"
          >
            {t("webmail_next.editor_switch_richtext", "Switch to Rich Text")}
          </button>
        </div>

        {aiCaps.canWriteAssist && polishSelection && (
          <WebmailSelectionPolish
            selectedText={polishSelection.text}
            draftBody={draftPlainText}
            position={polishSelection.position}
            onReplace={handleReplaceSelection}
            onClose={() => setPolishSelection(null)}
            onOpenAISettings={onOpenAISettings}
          />
        )}
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      className="flex-1 flex flex-col min-h-[260px] bg-[var(--vellum-surface)] overflow-hidden relative"
    >
      <div className="flex-1 overflow-y-auto">
        <EditorContent editor={editor} data-testid="tiptap-editor" />
      </div>

      {/* Modern Bottom Toolbar */}
      <div className="h-9 px-2 border-t border-[var(--vellum-border)] bg-[var(--vellum-ground)] flex items-center justify-between text-[var(--vellum-ink-secondary)] text-xs shrink-0 select-none relative">
        <div className="flex items-center gap-0.5">
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleBold().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("bold")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_bold", "Bold (Ctrl+B)")}
            aria-label={t("webmail_next.editor_bold", "Bold (Ctrl+B)")}
          >
            <Bold className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleItalic().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("italic")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_italic", "Italic (Ctrl+I)")}
            aria-label={t("webmail_next.editor_italic", "Italic (Ctrl+I)")}
          >
            <Italic className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            data-testid="editor-underline-button"
            onClick={() => editor?.chain().focus().toggleUnderline().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("underline")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_underline", "Underline (Ctrl+U)")}
            aria-label={t(
              "webmail_next.editor_underline",
              "Underline (Ctrl+U)",
            )}
          >
            <UnderlineIcon className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleStrike().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("strike")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_strikethrough", "Strikethrough")}
            aria-label={t("webmail_next.editor_strikethrough", "Strikethrough")}
          >
            <Strikethrough className="w-3.5 h-3.5" />
          </button>

          <div className="relative" ref={linkPopoverRef}>
            <button
              ref={linkButtonRef}
              type="button"
              data-testid="editor-link-button"
              onClick={() => {
                const prev = editor?.getAttributes("link").href;
                setLinkUrl(
                  typeof prev === "string" && prev ? prev : "https://",
                );
                setLinkPopoverOpen((o) => !o);
                setColorPopoverOpen(false);
              }}
              className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
                editor?.isActive("link")
                  ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                  : ""
              }`}
              title={t("webmail_next.editor_link", "Insert link")}
              aria-label={t("webmail_next.editor_link", "Insert link")}
            >
              <LinkIcon className="w-3.5 h-3.5" />
            </button>
            {linkPopoverOpen && (
              <div
                data-testid="editor-link-popover"
                className="absolute bottom-8 left-0 z-40 w-64 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl p-2 space-y-2"
              >
                <input
                  type="url"
                  data-testid="editor-link-input"
                  value={linkUrl}
                  onChange={(e) => setLinkUrl(e.target.value)}
                  placeholder="https://"
                  className="w-full h-7 px-2 rounded border border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-xs text-[var(--vellum-ink)] focus:outline-none focus:border-[var(--brand-primary)]"
                />
                <div className="flex items-center justify-end gap-1.5">
                  {editor?.isActive("link") && (
                    <button
                      type="button"
                      onClick={() => {
                        editor.chain().focus().unsetLink().run();
                        setLinkPopoverOpen(false);
                      }}
                      className="px-2 py-1 rounded text-xs text-[var(--vellum-danger-text)] hover:bg-[var(--vellum-surface-muted)]"
                    >
                      {t("webmail_next.editor_unlink", "Unlink")}
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="editor-link-apply"
                    onClick={() => {
                      const trimmed = linkUrl.trim();
                      if (!trimmed) {
                        editor?.chain().focus().unsetLink().run();
                      } else {
                        editor
                          ?.chain()
                          .focus()
                          .extendMarkRange("link")
                          .setLink({ href: trimmed })
                          .run();
                      }
                      setLinkPopoverOpen(false);
                    }}
                    className="px-2.5 py-1 rounded bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] text-xs font-medium"
                  >
                    {t("action.confirm")}
                  </button>
                </div>
              </div>
            )}
          </div>

          <div className="relative" ref={colorPopoverRef}>
            <button
              ref={colorButtonRef}
              type="button"
              data-testid="editor-color-button"
              onClick={() => {
                setColorPopoverOpen((o) => !o);
                setLinkPopoverOpen(false);
              }}
              className="p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)]"
              title={t("webmail_next.editor_text_color", "Text color")}
              aria-label={t("webmail_next.editor_text_color", "Text color")}
            >
              <Palette className="w-3.5 h-3.5" />
            </button>
            {colorPopoverOpen && (
              <div
                data-testid="editor-color-popover"
                className="absolute bottom-8 left-0 z-40 flex items-center gap-1.5 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] shadow-xl p-2"
              >
                {TEXT_COLOR_PRESETS.map((preset) => (
                  <button
                    key={preset.id}
                    type="button"
                    onClick={() => {
                      if (!preset.value) {
                        editor?.chain().focus().unsetMark("textColor").run();
                      } else {
                        editor
                          ?.chain()
                          .focus()
                          .setMark("textColor", { color: preset.value })
                          .run();
                      }
                      setColorPopoverOpen(false);
                    }}
                    className="w-4 h-4 rounded-full border border-[var(--vellum-border-strong)]"
                    style={{
                      backgroundColor: preset.value || "var(--vellum-ink)",
                    }}
                    aria-label={t(preset.labelKey, preset.id)}
                    title={t(preset.labelKey, preset.id)}
                  />
                ))}
              </div>
            )}
          </div>

          <div className="w-[1px] h-4 bg-[var(--vellum-border)] mx-1" />

          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleBulletList().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("bulletList")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_bullet_list", "Bullet List")}
            aria-label={t("webmail_next.editor_bullet_list", "Bullet List")}
          >
            <List className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleOrderedList().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("orderedList")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_ordered_list", "Numbered List")}
            aria-label={t("webmail_next.editor_ordered_list", "Numbered List")}
          >
            <ListOrdered className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleBlockquote().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("blockquote")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_quote", "Quote")}
            aria-label={t("webmail_next.editor_quote", "Quote")}
          >
            <Quote className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleCodeBlock().run()}
            className={`p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] ${
              editor?.isActive("codeBlock")
                ? "bg-[var(--vellum-border)] text-[var(--vellum-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_code_block", "Code Block")}
            aria-label={t("webmail_next.editor_code_block", "Code Block")}
          >
            <Code className="w-3.5 h-3.5" />
          </button>

          <div className="w-[1px] h-4 bg-[var(--vellum-border)] mx-1" />

          <button
            type="button"
            data-testid="editor-undo-button"
            onClick={() => editor?.chain().focus().undo().run()}
            disabled={!editor?.can().undo()}
            className="p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] disabled:opacity-40"
            title={t("webmail_next.editor_undo", "Undo")}
            aria-label={t("webmail_next.editor_undo", "Undo")}
          >
            <Undo2 className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            data-testid="editor-redo-button"
            onClick={() => editor?.chain().focus().redo().run()}
            disabled={!editor?.can().redo()}
            className="p-1 rounded hover:bg-[var(--vellum-border)] hover:text-[var(--vellum-ink)] disabled:opacity-40"
            title={t("webmail_next.editor_redo", "Redo")}
            aria-label={t("webmail_next.editor_redo", "Redo")}
          >
            <Redo2 className="w-3.5 h-3.5" />
          </button>
        </div>

        <div>
          <button
            type="button"
            onClick={onTogglePlainText}
            className="flex items-center gap-1 text-xs hover:text-[var(--vellum-ink)] px-1.5 py-0.5 rounded hover:bg-[var(--vellum-border)]"
            title={t(
              "webmail_next.editor_switch_plaintext",
              "Switch to Plain Text Mode",
            )}
          >
            <FileCode className="w-3.5 h-3.5" />
            <span>
              {t("webmail_next.editor_plaintext_short", "Plain Text")}
            </span>
          </button>
        </div>
      </div>

      {aiCaps.canWriteAssist && polishSelection && (
        <WebmailSelectionPolish
          selectedText={polishSelection.text}
          draftBody={draftPlainText}
          position={polishSelection.position}
          onReplace={handleReplaceSelection}
          onClose={() => setPolishSelection(null)}
          onOpenAISettings={onOpenAISettings}
        />
      )}
    </div>
  );
}
