import React from "react";
import { useTranslation } from "react-i18next";
import { X, Paperclip, Calendar, User, Folder, FileText } from "lucide-react";
import { getFolderDisplayName } from "../../lib/folder-names";
import type { MailboxFolder } from "@/features/webmail/mailbox-api";
import type { AdvancedSearchParams } from "./webmail-advanced-search-popover";
import { Button } from "@/components/ui/button";

interface WebmailSearchFilterChipsProps {
  params: AdvancedSearchParams;
  folders?: MailboxFolder[];
  onRemoveParam: (key: keyof AdvancedSearchParams) => void;
  onClearAll: () => void;
}

export function WebmailSearchFilterChips({
  params,
  folders = [],
  onRemoveParam,
  onClearAll,
}: WebmailSearchFilterChipsProps) {
  const { t } = useTranslation();

  const chips: {
    key: keyof AdvancedSearchParams;
    label: string;
    icon?: React.ReactNode;
  }[] = [];

  if (params.from) {
    chips.push({
      key: "from",
      label: t("search.chip_from", { value: params.from }),
      icon: <User className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />,
    });
  }

  if (params.to) {
    chips.push({
      key: "to",
      label: t("search.chip_to", { value: params.to }),
      icon: <User className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />,
    });
  }

  if (params.subject) {
    chips.push({
      key: "subject",
      label: t("search.chip_subject", { value: params.subject }),
      icon: <FileText className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />,
    });
  }

  if (params.body)
    chips.push({
      key: "body",
      label: t("search.chip_body", { value: params.body }),
    });
  if (params.undated)
    chips.push({ key: "undated", label: t("webmail_next.date_missing") });
  if (params.isUnread)
    chips.push({
      key: "isUnread",
      label: t("search.is_unread", "Unread only"),
    });
  if (params.isFlagged)
    chips.push({
      key: "isFlagged",
      label: t("search.is_flagged", "Starred only"),
    });
  if (params.label)
    chips.push({
      key: "label",
      label: `${t("webmail_next.labels_title", "Labels")}: ${params.label}`,
    });

  if (params.hasAttachment || params.filenameExt) {
    chips.push({
      key: "hasAttachment",
      label: params.filenameExt
        ? `${t("search.chip_attachment", "Attachment")}: *${params.filenameExt}`
        : t("search.chip_has_attachment", "Has attachment"),
      icon: (
        <Paperclip className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />
      ),
    });
  }

  if (params.folder) {
    chips.push({
      key: "folder",
      label: t("search.chip_folder", {
        value: getFolderDisplayName(params.folder, folders, t),
      }),
      icon: <Folder className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />,
    });
  }

  if (params.dateRange && params.dateRange !== "all") {
    let dateLabel = t(`search.date_${params.dateRange}`);
    if (params.dateRange === "custom") {
      dateLabel = `${params.dateFrom || "…"} – ${params.dateTo || "…"}`;
    }
    chips.push({
      key: "dateRange",
      label: `${t("search.date")} ${dateLabel}`,
      icon: <Calendar className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />,
    });
  }

  if (chips.length === 0) return null;

  return (
    <div
      data-testid="search-filter-chips-bar"
      className="px-4 py-2 bg-[var(--vellum-surface-muted)]/80 border-b border-[var(--vellum-border)] flex flex-wrap items-center gap-1.5 text-xs z-10 shrink-0 select-none"
    >
      <span className="text-xs text-[var(--vellum-ink-secondary)] font-semibold mr-1">
        {t("search.active_filters", "Filters:")}
      </span>

      {chips.map((chip) => (
        <div
          key={chip.key}
          data-testid={`filter-chip-${chip.key}`}
          className="flex items-center gap-1 px-2 py-0.5 bg-[var(--vellum-surface)] border border-[var(--vellum-border)] text-[var(--vellum-ink)] rounded-full outline outline-1 outline-[var(--brand-primary)] text-xs font-medium shadow-2xs"
        >
          {chip.icon}
          <span className="truncate max-w-[200px]">{chip.label}</span>
          <Button
            data-testid={`btn-remove-chip-${chip.key}`}
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => onRemoveParam(chip.key)}
            className="h-4 w-4 p-0.5 rounded-full hover:bg-[var(--vellum-border-subtle)] text-[var(--vellum-ink-secondary)]"
            aria-label={t("search.remove_chip", { value: chip.label })}
          >
            <X className="w-3 h-3" />
          </Button>
        </div>
      ))}

      <Button
        data-testid="btn-clear-all-chips"
        type="button"
        variant="link"
        onClick={onClearAll}
        className="h-auto p-0 text-xs text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)] underline ml-2 cursor-pointer"
      >
        {t("search.clear_all", "Clear all")}
      </Button>
    </div>
  );
}
