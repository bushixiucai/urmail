import React, { useState, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import {
  SlidersHorizontal,
  Search,
  RotateCcw,
  X,
  Paperclip,
  Calendar,
  Folder,
  Tag,
} from "lucide-react";
import type {
  MailboxFolder,
  MailboxLabel,
} from "@/features/webmail/mailbox-api";
import {
  getFolderDisplayName,
  isHiddenInternalFolder,
} from "../../lib/folder-names";
import { resolveSpecialFolder } from "../../lib/special-folders";
import { useDismissable } from "../../hooks/use-dismissable";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";

export interface AdvancedSearchParams {
  from?: string;
  to?: string;
  subject?: string;
  body?: string;
  undated?: boolean;
  isUnread?: boolean;
  isFlagged?: boolean;
  label?: string;
  hasAttachment?: boolean;
  filenameExt?: string;
  folder?: string;
  allFolders?: boolean;
  dateRange?: "all" | "7d" | "30d" | "1y" | "custom";
  dateFrom?: string;
  dateTo?: string;
}

interface WebmailAdvancedSearchPopoverProps {
  isOpen: boolean;
  onClose: () => void;
  /** Trigger button in the header; receives focus back on Escape. */
  triggerRef?: React.RefObject<HTMLButtonElement | null>;
  folders: MailboxFolder[];
  labels?: MailboxLabel[];
  onApplySearch: (params: AdvancedSearchParams) => void;
  initialParams?: AdvancedSearchParams;
  defaultFolder?: string;
}

const EMPTY_PARAMS: AdvancedSearchParams = {};

export function WebmailAdvancedSearchPopover({
  isOpen,
  onClose,
  triggerRef,
  folders,
  labels = [],
  onApplySearch,
  initialParams = EMPTY_PARAMS,
  defaultFolder = "",
}: WebmailAdvancedSearchPopoverProps) {
  const { t } = useTranslation();
  const popoverRef = useRef<HTMLDivElement>(null);

  const [from, setFrom] = useState(initialParams.from || "");
  const [to, setTo] = useState(initialParams.to || "");
  const [subject, setSubject] = useState(initialParams.subject || "");
  const [body, setBody] = useState(initialParams.body || "");
  const [undated, setUndated] = useState(Boolean(initialParams.undated));
  const [isUnread, setIsUnread] = useState(Boolean(initialParams.isUnread));
  const [isFlagged, setIsFlagged] = useState(Boolean(initialParams.isFlagged));
  const [label, setLabel] = useState(initialParams.label || "");
  const [hasAttachment, setHasAttachment] = useState(
    initialParams.hasAttachment || false,
  );
  const [filenameExt, setFilenameExt] = useState(
    initialParams.filenameExt || "",
  );
  const initialFolder =
    initialParams.folder ?? (initialParams.allFolders ? "" : defaultFolder);
  const [folder, setFolder] = useState(initialFolder);
  const [dateRange, setDateRange] = useState<
    "all" | "7d" | "30d" | "1y" | "custom"
  >(initialParams.dateRange || "all");
  const [dateFrom, setDateFrom] = useState(initialParams.dateFrom || "");
  const [dateTo, setDateTo] = useState(initialParams.dateTo || "");

  const prevInitialParamsRef = useRef(initialParams);

  useEffect(() => {
    if (
      initialParams !== EMPTY_PARAMS &&
      initialParams !== prevInitialParamsRef.current
    ) {
      prevInitialParamsRef.current = initialParams;
      setUndated(Boolean(initialParams.undated));
      setIsUnread(Boolean(initialParams.isUnread));
      setIsFlagged(Boolean(initialParams.isFlagged));
      setLabel(initialParams.label || "");
      setFrom(initialParams.from || "");
      setTo(initialParams.to || "");
      setSubject(initialParams.subject || "");
      setBody(initialParams.body || "");
      setHasAttachment(initialParams.hasAttachment || false);
      setFilenameExt(initialParams.filenameExt || "");
      setFolder(initialFolder);
      setDateRange(initialParams.dateRange || "all");
      setDateFrom(initialParams.dateFrom || "");
      setDateTo(initialParams.dateTo || "");
    }
  }, [initialParams, initialFolder]);

  // Click outside or Escape to close (B3-1)
  useDismissable(isOpen, popoverRef, onClose, triggerRef);

  if (!isOpen) return null;

  const handleReset = () => {
    setUndated(false);
    setIsUnread(false);
    setIsFlagged(false);
    setLabel("");
    setFrom("");
    setTo("");
    setSubject("");
    setBody("");
    setHasAttachment(false);
    setFilenameExt("");
    setFolder(defaultFolder);
    setDateRange("all");
    setDateFrom("");
    setDateTo("");
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    onApplySearch({
      from: from.trim() || undefined,
      to: to.trim() || undefined,
      subject: subject.trim() || undefined,
      body: body.trim() || undefined,
      hasAttachment: hasAttachment || undefined,
      undated: undated || undefined,
      isUnread: isUnread || undefined,
      isFlagged: isFlagged || undefined,
      label: label || undefined,
      filenameExt: filenameExt.trim() || undefined,
      folder: folder || undefined,
      allFolders: !folder || undefined,
      dateRange: dateRange !== "all" ? dateRange : undefined,
      dateFrom: dateRange === "custom" && dateFrom ? dateFrom : undefined,
      dateTo: dateRange === "custom" && dateTo ? dateTo : undefined,
    });
    onClose();
  };

  return (
    <div
      ref={popoverRef}
      data-testid="advanced-search-popover"
      /* DEF-6: Escape must close the popover even if some other window
         listener swallows the event before the global hook sees it —
         handle it at the root too (inputs bubble up here). */
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onClose();
          triggerRef?.current?.focus();
        }
      }}
      className="absolute right-0 top-full mt-2 w-[min(420px,calc(100vw-2rem))] max-md:fixed max-md:inset-x-4 max-md:top-14 max-md:max-h-[75dvh] max-md:overflow-y-auto bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-xl shadow-2xl z-40 p-5 space-y-4 select-none text-xs"
    >
      <div className="flex items-center justify-between border-b border-[var(--vellum-border)] pb-2">
        <div className="flex items-center gap-2 font-bold text-[var(--vellum-ink)] text-xs">
          <SlidersHorizontal className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
          <span>
            {t("search.advanced_filter_title", "Advanced Mail Filters")}
          </span>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          onClick={onClose}
          className="h-6 w-6 p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-surface-muted)]"
        >
          <X className="w-4 h-4" />
        </Button>
      </div>

      <form onSubmit={handleSubmit} className="space-y-3">
        {/* From */}
        <div className="flex items-center gap-2 min-w-0">
          <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0">
            {t("search.from", "From:")}
          </label>
          <Input
            data-testid="search-input-from"
            type="text"
            value={from}
            onChange={(e) => setFrom(e.target.value)}
            placeholder="sender@domain.com"
            className="flex-1 min-w-0 h-8 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus-visible:ring-0 shadow-none"
          />
        </div>

        {/* To */}
        <div className="flex items-center gap-2 min-w-0">
          <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0">
            {t("search.to", "To:")}
          </label>
          <Input
            data-testid="search-input-to"
            type="text"
            value={to}
            onChange={(e) => setTo(e.target.value)}
            placeholder="recipient@domain.com"
            className="flex-1 min-w-0 h-8 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus-visible:ring-0 shadow-none"
          />
        </div>

        {/* Subject */}
        <div className="flex items-center gap-2 min-w-0">
          <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0">
            {t("search.subject", "Subject:")}
          </label>
          <Input
            data-testid="search-input-subject"
            type="text"
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            placeholder={t("search.subject_placeholder", "Keywords in subject")}
            className="flex-1 min-w-0 h-8 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus-visible:ring-0 shadow-none"
          />
        </div>

        {/* Body content */}
        <div className="flex items-center gap-2 min-w-0">
          <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0">
            {t("search.body", "Has words:")}
          </label>
          <Input
            data-testid="search-input-body"
            type="text"
            value={body}
            onChange={(e) => setBody(e.target.value)}
            placeholder={t("search.body_placeholder", "Keywords in body")}
            className="flex-1 min-w-0 h-8 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus-visible:ring-0 shadow-none"
          />
        </div>

        {/* Folder scope */}
        <div className="flex items-center gap-2 min-w-0">
          <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0 flex items-center gap-1">
            <Folder className="w-3 h-3 shrink-0" />
            <span>{t("search.folder", "Folder:")}</span>
          </label>
          {(() => {
            const trashFolder = resolveSpecialFolder(
              folders,
              "\\Trash",
              "Trash",
            );
            const visibleFolders = folders.filter(
              (f) => !isHiddenInternalFolder(f, trashFolder),
            );
            return (
              <select
                data-testid="search-select-folder"
                value={folder}
                onChange={(e) => setFolder(e.target.value)}
                className="flex-1 min-w-0 w-full max-w-full truncate h-8 px-2 rounded border border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus:outline-none"
              >
                <option value="">
                  {t("search.all_folders", "All Mailboxes (Cross-Folder)")}
                </option>
                {defaultFolder &&
                  !visibleFolders.some((f) => f.name_enc === defaultFolder) && (
                    <option value={defaultFolder}>
                      {getFolderDisplayName(defaultFolder, folders, t)}
                    </option>
                  )}
                {visibleFolders.map((f) => (
                  <option key={f.name_enc} value={f.name_enc}>
                    {getFolderDisplayName(f.name_enc, folders, t)}
                  </option>
                ))}
              </select>
            );
          })()}
        </div>

        {/* Attachments filter */}
        <div className="pt-1 border-t border-[var(--vellum-row-hover)] space-y-2">
          <div className="flex items-center justify-between">
            <label className="flex items-center gap-2 cursor-pointer font-medium text-[var(--vellum-ink)]">
              <Checkbox
                data-testid="search-checkbox-attachments"
                checked={hasAttachment}
                onCheckedChange={(checked) =>
                  setHasAttachment(checked === true)
                }
              />
              <span className="flex items-center gap-1">
                <Paperclip className="w-3.5 h-3.5 text-[var(--vellum-ink-secondary)]" />
                {t("search.has_attachments", "Has attachment")}
              </span>
            </label>
            <Input
              data-testid="search-input-filename-ext"
              type="text"
              value={filenameExt}
              onChange={(e) => setFilenameExt(e.target.value)}
              placeholder={t("webmail_next.search.ext_ph")}
              className="w-32 h-7 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus-visible:ring-0 shadow-none"
            />
          </div>
        </div>

        {/* Date Range */}
        <div className="pt-1 border-t border-[var(--vellum-row-hover)] space-y-2">
          <div className="flex items-center gap-2 min-w-0">
            <label className="w-24 whitespace-nowrap text-[var(--vellum-ink-secondary)] font-medium shrink-0 flex items-center gap-1">
              <Calendar className="w-3 h-3 shrink-0" />
              <span>{t("search.date", "Arrival date:")}</span>
            </label>
            <select
              data-testid="search-select-daterange"
              value={dateRange}
              onChange={(e) =>
                setDateRange(
                  e.target.value as "all" | "7d" | "30d" | "1y" | "custom",
                )
              }
              className="flex-1 min-w-0 w-full max-w-full truncate h-8 px-2 rounded border border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus:outline-none"
            >
              <option value="all">{t("search.date_all", "Any time")}</option>
              <option value="7d">{t("search.date_7d", "Past 7 days")}</option>
              <option value="30d">
                {t("search.date_30d", "Past 30 days")}
              </option>
              <option value="1y">{t("search.date_1y", "Past year")}</option>
              <option value="custom">
                {t("search.date_custom", "Custom range...")}
              </option>
            </select>
          </div>

          {dateRange === "custom" && (
            <div className="grid grid-cols-2 gap-2 pl-[104px]">
              <Input
                data-testid="search-input-date-from"
                type="date"
                value={dateFrom}
                aria-label={t("search.arrival_from")}
                max={dateTo || undefined}
                onChange={(e) => setDateFrom(e.target.value)}
                className="h-7 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] shadow-none"
              />
              <Input
                data-testid="search-input-date-to"
                type="date"
                value={dateTo}
                aria-label={t("search.arrival_to")}
                min={dateFrom || undefined}
                onChange={(e) => setDateTo(e.target.value)}
                className="h-7 px-2 text-xs rounded border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] shadow-none"
              />
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-4 pt-1 border-t border-[var(--vellum-row-hover)]">
          <label className="flex items-center gap-2 cursor-pointer">
            <Checkbox
              data-testid="search-checkbox-unread"
              checked={isUnread}
              onCheckedChange={(checked) => setIsUnread(checked === true)}
            />
            {t("search.is_unread", "Unread only")}
          </label>
          <label className="flex items-center gap-2 cursor-pointer">
            <Checkbox
              data-testid="search-checkbox-flagged"
              checked={isFlagged}
              onCheckedChange={(checked) => setIsFlagged(checked === true)}
            />
            {t("search.is_flagged", "Starred only")}
          </label>
          <label className="flex items-center gap-2 cursor-pointer">
            <Checkbox
              data-testid="search-undated"
              checked={undated}
              onCheckedChange={(checked) => setUndated(checked === true)}
            />
            {t("webmail_next.date_missing")}
          </label>
        </div>

        {labels.length > 0 && (
          <div className="flex items-center gap-2">
            <label className="w-16 text-[var(--vellum-ink-secondary)] font-medium shrink-0 flex items-center gap-1">
              <Tag className="w-3 h-3" />
              <span>{t("webmail_next.labels_title", "Labels")}</span>
            </label>
            <select
              data-testid="search-select-label"
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              className="flex-1 h-8 px-2 rounded border border-[var(--vellum-ink-disabled)] bg-[var(--vellum-surface-muted)] focus:bg-[var(--vellum-surface)] focus:border-[var(--brand-primary,var(--brand-primary))] focus:outline-none"
            >
              <option value="">{t("search.all_labels", "Any label")}</option>
              {labels.map((lbl) => (
                <option key={lbl.id} value={lbl.keyword}>
                  {lbl.name}
                </option>
              ))}
            </select>
          </div>
        )}
        {/* Buttons */}
        <div className="pt-3 border-t border-[var(--vellum-border)] flex items-center justify-between">
          <Button
            data-testid="btn-reset-filters"
            type="button"
            variant="ghost"
            size="sm"
            onClick={handleReset}
            className="h-auto flex items-center gap-1 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] text-xs font-normal px-2 py-1 rounded"
          >
            <RotateCcw className="w-3 h-3" />
            <span>{t("common.reset", "Reset")}</span>
          </Button>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onClose}
              className="h-auto px-3 py-1.5 text-xs font-normal text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] rounded border-[var(--vellum-border)]"
            >
              {t("common.cancel", "Cancel")}
            </Button>
            <Button
              data-testid="btn-submit-advanced-search"
              type="submit"
              size="sm"
              className="h-auto px-4 py-1.5 bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] font-semibold text-xs rounded-md shadow-xs hover:bg-[var(--vellum-cta)] hover:brightness-105 flex items-center gap-1.5"
            >
              <Search className="w-3.5 h-3.5" />
              <span>{t("search.submit_search", "Search")}</span>
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}
