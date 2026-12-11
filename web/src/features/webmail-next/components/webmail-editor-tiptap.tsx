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
  snippets?: MailboxSnippet[];
  editorApiRef?: React.MutableRefObject<WebmailEditorApi | null>;
}

export function WebmailEditorTiptap({
  content,
  isPlainText,
  onChange,
  onTogglePlainText,
  snippets = [],
  editorApiRef,
}: WebmailEditorTiptapProps) {
  const { t } = useTranslation();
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
          "prose prose-sm max-w-none focus:outline-none min-h-[220px] px-4 py-3 text-[15px] leading-[1.7] text-[var(--um-ink)] prose-a:text-[var(--um-ink)] prose-a:underline prose-a:underline-offset-2 prose-blockquote:border-[var(--um-border-strong)] prose-blockquote:text-[var(--um-ink-secondary)] prose-code:text-[var(--um-ink)]",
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

  if (isPlainText) {
    return (
      <div
        ref={containerRef}
        className="flex-1 flex flex-col min-h-[260px] bg-[var(--um-surface)] relative"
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
          className="flex-1 w-full px-4 py-3 text-[15px] leading-[1.7] text-[var(--um-ink)] placeholder:text-[var(--um-ink-muted)] bg-transparent outline-none resize-none font-mono"
        />
        <div className="h-9 px-3 border-t border-[var(--um-border)] bg-[var(--um-surface)] flex items-center justify-between text-xs text-[var(--um-ink-secondary)]">
          <span className="text-xs">
            {t("webmail_next.editor_plaintext_mode", "Plain Text Mode")}
          </span>
          <button
            type="button"
            onClick={onTogglePlainText}
            className="text-xs text-[var(--um-ink)] underline-offset-4 hover:underline"
          >
            {t("webmail_next.editor_switch_richtext", "Switch to Rich Text")}
          </button>
        </div>
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      className="flex-1 flex flex-col min-h-[260px] bg-[var(--um-surface)] overflow-hidden relative"
    >
      <div className="flex-1 overflow-y-auto">
        <EditorContent editor={editor} data-testid="tiptap-editor" />
      </div>

      {/* Modern Bottom Toolbar */}
      <div className="min-h-10 px-2 py-1 gap-y-1 flex-wrap border-t border-[var(--um-border)] bg-[var(--um-surface)] flex items-center justify-between text-[var(--um-ink-muted)] text-xs shrink-0 select-none relative">
        <div className="flex flex-wrap items-center gap-0.5">
          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleBold().run()}
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("bold")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("italic")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("underline")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("strike")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
              className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
                editor?.isActive("link")
                  ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
                className="absolute bottom-8 left-0 z-40 w-64 rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-[var(--elev-dock)] p-2 space-y-2"
              >
                <input
                  type="url"
                  data-testid="editor-link-input"
                  value={linkUrl}
                  onChange={(e) => setLinkUrl(e.target.value)}
                  placeholder="https://"
                  className="w-full h-8 px-2 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                />
                <div className="flex items-center justify-end gap-1.5">
                  {editor?.isActive("link") && (
                    <button
                      type="button"
                      onClick={() => {
                        editor.chain().focus().unsetLink().run();
                        setLinkPopoverOpen(false);
                      }}
                      className="px-2 py-1 rounded-md text-xs text-[var(--um-danger-text)] hover:bg-[var(--um-surface-muted)]"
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
                    className="px-2.5 py-1 rounded-md bg-[var(--um-cta)] text-[var(--um-cta-foreground)] text-xs font-medium hover:bg-[var(--um-cta-hover)]"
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
              className="p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
              title={t("webmail_next.editor_text_color", "Text color")}
              aria-label={t("webmail_next.editor_text_color", "Text color")}
            >
              <Palette className="w-3.5 h-3.5" />
            </button>
            {colorPopoverOpen && (
              <div
                data-testid="editor-color-popover"
                className="absolute bottom-8 left-0 z-40 flex items-center gap-1.5 rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-[var(--elev-dock)] p-2"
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
                    className="w-4 h-4 rounded-full border border-[var(--um-border-strong)]"
                    style={{
                      backgroundColor: preset.value || "var(--um-ink)",
                    }}
                    aria-label={t(preset.labelKey, preset.id)}
                    title={t(preset.labelKey, preset.id)}
                  />
                ))}
              </div>
            )}
          </div>

          <div className="w-[1px] h-4 bg-[var(--um-border)] mx-1" />

          <button
            type="button"
            onClick={() => editor?.chain().focus().toggleBulletList().run()}
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("bulletList")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("orderedList")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("blockquote")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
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
            className={`p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
              editor?.isActive("codeBlock")
                ? "bg-[var(--um-nav-active)] text-[var(--um-ink)]"
                : ""
            }`}
            title={t("webmail_next.editor_code_block", "Code Block")}
            aria-label={t("webmail_next.editor_code_block", "Code Block")}
          >
            <Code className="w-3.5 h-3.5" />
          </button>

          <div className="w-[1px] h-4 bg-[var(--um-border)] mx-1" />

          <button
            type="button"
            data-testid="editor-undo-button"
            onClick={() => editor?.chain().focus().undo().run()}
            disabled={!editor?.can().undo()}
            className="p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] disabled:opacity-40"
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
            className="p-1.5 rounded-md hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] disabled:opacity-40"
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
            className="flex items-center gap-1 text-xs hover:text-[var(--um-ink)] px-1.5 py-1 rounded-md hover:bg-[var(--um-row-hover)]"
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
    </div>
  );
}
