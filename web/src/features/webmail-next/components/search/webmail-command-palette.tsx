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
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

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
      className="fixed inset-0 z-[80] bg-black/40 flex items-start justify-center pt-[14vh] px-3 sm:px-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-xl rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-[var(--elev-dock)] overflow-hidden">
        <div className="flex items-center gap-3 px-4 h-14 border-b border-[var(--um-border)]">
          <Search className="w-4 h-4 text-[var(--um-ink-muted)] shrink-0" />
          <Input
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
            className="flex-1 h-auto border-0 shadow-none px-0 py-0 bg-transparent text-base text-[var(--um-ink)] placeholder:text-[var(--um-ink-muted)] focus-visible:ring-0"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={onClose}
            className="h-7 w-7 p-1 text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
            aria-label={t("common.close", "Close")}
          >
            <X className="w-4 h-4" />
          </Button>
        </div>

        <div className="p-2 space-y-3 max-h-[min(24rem,60vh)] overflow-y-auto">
          {trimmedQuery && (
            <Button
              type="button"
              variant="ghost"
              data-active={activeIndex === 0 ? "true" : undefined}
              onClick={handleSubmit}
              className={`w-full h-auto justify-between px-2.5 py-2 rounded-lg text-[13px] font-normal text-[var(--um-ink)] ${
                activeIndex === 0
                  ? "bg-[var(--um-nav-active)] hover:bg-[var(--um-nav-active)]"
                  : "bg-transparent hover:bg-[var(--um-row-hover)]"
              }`}
            >
              <span>
                {t("webmail_next.cmd_search_for", "Search messages for")}:{" "}
                <strong>{trimmedQuery}</strong>
              </span>
              <CornerDownLeft className="w-3.5 h-3.5 text-[var(--um-ink-muted)]" />
            </Button>
          )}

          <div className="flex flex-wrap gap-1.5 px-1">
            {["from:", "has:attachment", "filename:pdf", "is:unread"].map(
              (tok) => (
                <Button
                  key={tok}
                  type="button"
                  variant="outline"
                  onClick={() =>
                    setQuery((q) => (q ? `${q.trim()} ${tok}` : tok))
                  }
                  className="h-auto px-2 py-0.5 rounded-full border-[var(--um-border-strong)] bg-transparent text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
                >
                  {tok}
                </Button>
              ),
            )}
            {labels.map((l) => (
              <Button
                key={l.id}
                type="button"
                variant="ghost"
                onClick={() => {
                  onApplySearch(`label:${l.keyword}`);
                  onClose();
                }}
                className={`h-auto px-2 py-0.5 rounded-full text-xs font-medium um-label-chip-${l.color_idx % 8}`}
              >
                {l.name}
              </Button>
            ))}
          </div>

          <div className="space-y-1">
            {quickActions.map((act, idx) => {
              const Icon = act.icon;
              const itemIdx = trimmedQuery ? idx + 1 : idx;
              const isActive = activeIndex === itemIdx;
              return (
                <Button
                  key={act.id}
                  type="button"
                  variant="ghost"
                  data-active={isActive ? "true" : undefined}
                  onClick={act.run}
                  className={`w-full h-auto justify-start gap-2.5 px-2.5 py-2 rounded-lg text-[13px] font-normal text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] ${
                    isActive
                      ? "bg-[var(--um-nav-active)] font-medium text-[var(--um-ink)] hover:bg-[var(--um-nav-active)]"
                      : ""
                  }`}
                >
                  <Icon className="w-4 h-4 text-[var(--um-ink-muted)]" />
                  <span>{act.label}</span>
                </Button>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
