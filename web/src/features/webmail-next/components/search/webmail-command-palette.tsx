import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Search,
  CornerDownLeft,
  Pencil,
  Inbox,
  Send,
  Clock,
  Moon,
  Sun,
  Settings,
  X,
} from "lucide-react";
import type { MailboxLabel } from "@/features/webmail/mailbox-api";

interface WebmailCommandPaletteProps {
  open: boolean;
  onClose: () => void;
  labels?: MailboxLabel[];
  isDark?: boolean;
  onApplySearch: (query: string) => void;
  onCompose: () => void;
  onNavigateFolder: (folder: string) => void;
  onToggleTheme: () => void;
  onOpenSettings: () => void;
  onOpenCitationMessage: (folderEnc: string, uid: number) => void;
}

export function WebmailCommandPalette({
  open,
  onClose,
  labels = [],
  isDark = false,
  onApplySearch,
  onCompose,
  onNavigateFolder,
  onToggleTheme,
  onOpenSettings,
  onOpenCitationMessage: _onOpenCitationMessage,
}: WebmailCommandPaletteProps) {
  const { t } = useTranslation();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(-1);
  const inputRef = useRef<HTMLInputElement>(null);

  useLayoutEffect(() => {
    if (!open) return;
    setActiveIndex(-1);
    inputRef.current?.focus();
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const dismiss = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onClose();
    };
    window.addEventListener("keydown", dismiss, true);
    return () => window.removeEventListener("keydown", dismiss, true);
  }, [open, onClose]);

  if (!open) return null;

  const quickActions = [
    {
      id: "compose",
      label: t("webmail_next.compose", "New Message"),
      icon: Pencil,
      run: () => {
        onCompose();
        onClose();
      },
    },
    {
      id: "inbox",
      label: t("webmail_next.inbox", "Inbox"),
      icon: Inbox,
      run: () => {
        onNavigateFolder("INBOX");
        onClose();
      },
    },
    {
      id: "sent",
      label: t("webmail_next.folder_sent", "Sent"),
      icon: Send,
      run: () => {
        onNavigateFolder("Sent");
        onClose();
      },
    },
    {
      id: "snoozed",
      label: t("webmail_next.folder_snoozed", "Snoozed"),
      icon: Clock,
      run: () => {
        onNavigateFolder("__SNOOZED__");
        onClose();
      },
    },
    {
      id: "theme",
      label: t("webmail_next.toggle_theme", "Toggle theme"),
      icon: isDark ? Sun : Moon,
      run: () => {
        onToggleTheme();
        onClose();
      },
    },
    {
      id: "settings",
      label: t("webmail_next.settings", "Settings"),
      icon: Settings,
      run: () => {
        onOpenSettings();
        onClose();
      },
    },
  ];

  const handleSubmit = () => {
    if (query.trim()) {
      onApplySearch(query.trim());
    }
    onClose();
  };

  const trimmedQuery = query.trim();
  const paletteItems = [
    ...(trimmedQuery ? [{ id: "search-query", run: handleSubmit }] : []),
    ...quickActions,
  ];

  return (
    <div
      data-testid="webmail-command-palette"
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-[80] bg-black/45 flex items-start justify-center pt-20 px-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-xl rounded-xl border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] shadow-2xl overflow-hidden">
        <div className="flex items-center gap-2 px-4 h-12 border-b border-[var(--vellum-border)]">
          <Search className="w-4 h-4 text-[var(--vellum-ink-secondary)] shrink-0" />
          <input
            ref={inputRef}
            data-testid="command-palette-input"
            type="text"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setActiveIndex(-1);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setActiveIndex((idx) =>
                  paletteItems.length === 0
                    ? -1
                    : (idx + 1) % paletteItems.length,
                );
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setActiveIndex((idx) =>
                  paletteItems.length === 0
                    ? -1
                    : idx <= 0
                      ? paletteItems.length - 1
                      : idx - 1,
                );
              } else if (e.key === "Enter") {
                e.preventDefault();
                if (activeIndex >= 0 && activeIndex < paletteItems.length) {
                  paletteItems[activeIndex].run();
                } else {
                  handleSubmit();
                }
              }
            }}
            placeholder={t(
              "webmail_next.cmd_search_placeholder",
              "Search mail or type a command...",
            )}
            className="flex-1 bg-transparent text-sm text-[var(--vellum-ink)] focus:outline-none"
          />
          <button
            type="button"
            onClick={onClose}
            className="p-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
            aria-label={t("common.close", "Close")}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-3 space-y-3 max-h-96 overflow-y-auto">
          {trimmedQuery && (
            <button
              type="button"
              data-active={activeIndex === 0 ? "true" : undefined}
              onClick={handleSubmit}
              className={`w-full flex items-center justify-between px-3 py-2 rounded-lg text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] ${
                activeIndex === 0
                  ? "bg-[var(--vellum-row-hover)] ring-1 ring-[var(--vellum-border-strong)]"
                  : "bg-[var(--vellum-surface-muted)]"
              }`}
            >
              <span>
                {t("webmail_next.cmd_search_for", "Search messages for")}:{" "}
                <strong>{trimmedQuery}</strong>
              </span>
              <CornerDownLeft className="w-3.5 h-3.5 text-[var(--vellum-ink-secondary)]" />
            </button>
          )}

          <div className="flex flex-wrap gap-1.5">
            {["from:", "has:attachment", "filename:pdf", "is:unread"].map(
              (tok) => (
                <button
                  key={tok}
                  type="button"
                  onClick={() =>
                    setQuery((q) => (q ? `${q.trim()} ${tok}` : tok))
                  }
                  className="px-2 py-0.5 rounded-full border border-[var(--vellum-border)] text-xs text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
                >
                  {tok}
                </button>
              ),
            )}
            {labels.map((l) => (
              <button
                key={l.id}
                type="button"
                onClick={() => {
                  onApplySearch(`label:${l.keyword}`);
                  onClose();
                }}
                className={`px-2 py-0.5 rounded-full text-xs font-medium vellum-label-chip-${l.color_idx % 8}`}
              >
                {l.name}
              </button>
            ))}
          </div>

          <div className="space-y-1">
            {quickActions.map((act, idx) => {
              const Icon = act.icon;
              const itemIdx = trimmedQuery ? idx + 1 : idx;
              const isActive = activeIndex === itemIdx;
              return (
                <button
                  key={act.id}
                  type="button"
                  data-active={isActive ? "true" : undefined}
                  onClick={act.run}
                  className={`w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-xs text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] ${
                    isActive
                      ? "bg-[var(--vellum-row-hover)] ring-1 ring-[var(--vellum-border-strong)]"
                      : ""
                  }`}
                >
                  <Icon className="w-3.5 h-3.5 text-[var(--vellum-ink-secondary)]" />
                  <span>{act.label}</span>
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
