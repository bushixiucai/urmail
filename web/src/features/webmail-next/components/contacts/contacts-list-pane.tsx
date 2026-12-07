import { useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  CheckSquare,
  Download,
  Mail,
  Search,
  Square,
  Trash2,
  Users,
  X,
} from "lucide-react";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { CorporateContact } from "@/features/webmail/mailbox-api";
import type {
  DuplicateContactGroup,
  PeopleContact,
  PeopleGroup,
  RecentRecipient,
} from "@/features/webmail/mailbox-people-api";
import { avatarInitial } from "../../lib/avatar-initial";
import {
  ALPHABET,
  getAlphabetBucket,
  getContactTitle,
  sortContacts,
  type ContactsSortBy,
  type ContactsViewMode,
} from "./contact-utils";

interface ContactsListPaneProps {
  view: ContactsViewMode;
  selectedGroupId: number | null;
  searchInput: string;
  onSearchInputChange: (val: string) => void;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  sortBy: ContactsSortBy;
  onSortByChange: (sort: ContactsSortBy) => void;
  totalCountLabel?: string;
  loading: boolean;
  contacts: PeopleContact[];
  hasMoreContacts: boolean;
  onLoadMoreContacts: () => void;
  recentRecipients: RecentRecipient[];
  duplicateGroups: DuplicateContactGroup[];
  corpContacts: CorporateContact[];
  groups: PeopleGroup[];
  selectedContactId: number | null;
  selectedCorpId: number | null;
  selectedRecentId: number | null;
  selectedDuplicateIndex: number | null;
  onSelectContact: (contact: PeopleContact) => void;
  onSelectCorp: (contact: CorporateContact) => void;
  onSelectRecent: (recent: RecentRecipient) => void;
  onSelectDuplicate: (index: number) => void;
  checkedIds: Set<number>;
  onToggleChecked: (id: number) => void;
  onToggleSelectAll: () => void;
  onClearChecked: () => void;
  onBulkCompose: () => void;
  onBulkExportVcf?: () => void;
  onBulkAddGroup: (groupId: number) => Promise<void>;
  onBulkRemoveGroup: (groupId: number) => Promise<void>;
  onBulkDelete: () => Promise<void>;
  busy: boolean;
}

export function ContactsListPane({
  view,
  selectedGroupId,
  searchInput,
  onSearchInputChange,
  searchInputRef,
  sortBy,
  onSortByChange,
  totalCountLabel,
  loading,
  contacts,
  hasMoreContacts,
  onLoadMoreContacts,
  recentRecipients,
  duplicateGroups,
  corpContacts,
  groups,
  selectedContactId,
  selectedCorpId,
  selectedRecentId,
  selectedDuplicateIndex,
  onSelectContact,
  onSelectCorp,
  onSelectRecent,
  onSelectDuplicate,
  checkedIds,
  onToggleChecked,
  onToggleSelectAll,
  onClearChecked,
  onBulkCompose,
  onBulkExportVcf,
  onBulkAddGroup,
  onBulkRemoveGroup,
  onBulkDelete,
  busy,
}: ContactsListPaneProps) {
  const { t } = useTranslation();
  const [confirmBulkDelete, setConfirmBulkDelete] = useState(false);
  const [bulkGroupTarget, setBulkGroupTarget] = useState<string>("");
  const sectionRefs = useRef<Record<string, HTMLDivElement | null>>({});

  const isPersonalList = view === "all" || view === "group";
  const showAlphabetRail =
    view === "all" &&
    !searchInput.trim() &&
    sortBy === "name" &&
    contacts.length > 0;

  const sortedContacts = useMemo(
    () => sortContacts(contacts, sortBy),
    [contacts, sortBy],
  );

  const groupedByLetter = useMemo(() => {
    const buckets: Record<string, PeopleContact[]> = {};
    for (const contact of sortedContacts) {
      const letter = getAlphabetBucket(contact);
      if (!buckets[letter]) buckets[letter] = [];
      buckets[letter].push(contact);
    }
    return buckets;
  }, [sortedContacts]);

  const orderedLetters = useMemo(() => {
    return ALPHABET.filter((l) => (groupedByLetter[l]?.length ?? 0) > 0);
  }, [groupedByLetter]);

  const allVisibleChecked =
    isPersonalList &&
    contacts.length > 0 &&
    contacts.every((c) => checkedIds.has(c.id));

  const renderContactRow = (contact: PeopleContact) => {
    const isActive = selectedContactId === contact.id;
    const isChecked = checkedIds.has(contact.id);
    const title = getContactTitle(contact, t("contacts.unnamed"));
    const primaryEmail = contact.emails?.[0]?.address || "";
    const orgSubtitle = [contact.organization, contact.job_title]
      .filter(Boolean)
      .join(" · ");
    const subtitle = primaryEmail || orgSubtitle;

    return (
      <div
        key={contact.id}
        data-testid={`contact-row-${contact.id}`}
        data-active={isActive ? "true" : undefined}
        className={`px-3 py-2 flex items-center gap-2.5 border-b border-[var(--vellum-border-subtle)] transition-colors cursor-pointer ${
          isActive
            ? "bg-[var(--vellum-row-selected)] border-l-2 border-l-[var(--vellum-ai-accent-strong)]"
            : "hover:bg-[var(--vellum-row-hover)]"
        }`}
        onClick={() => onSelectContact(contact)}
      >
        <button
          type="button"
          data-testid={`contact-checkbox-${contact.id}`}
          aria-label={t("webmail_next.contacts_select_contact")}
          aria-pressed={isChecked}
          onClick={(e) => {
            e.stopPropagation();
            onToggleChecked(contact.id);
          }}
          className="p-0.5 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] shrink-0"
        >
          {isChecked ? (
            <CheckSquare className="w-4 h-4 text-[var(--vellum-ai-accent-strong)]" />
          ) : (
            <Square className="w-4 h-4" />
          )}
        </button>

        {contact.photo ? (
          <img
            src={contact.photo}
            alt={title}
            className="w-8 h-8 rounded-full object-cover border border-[var(--vellum-border)] shrink-0"
          />
        ) : (
          <div className="w-8 h-8 rounded-full bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)] font-semibold text-xs flex items-center justify-center shrink-0">
            {avatarInitial(contact.display_name, primaryEmail)}
          </div>
        )}

        <div className="min-w-0 flex-1">
          <div className="text-xs font-semibold text-[var(--vellum-ink)] truncate">
            {title}
          </div>
          {subtitle && (
            <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
              {subtitle}
            </div>
          )}
        </div>
      </div>
    );
  };

  return (
    <section
      data-testid="contacts-list-pane"
      className="w-full md:w-[300px] shrink-0 h-full flex flex-col border-r border-[var(--vellum-border)] bg-[var(--vellum-surface)] overflow-hidden"
    >
      {/* Search header */}
      <div className="p-3 border-b border-[var(--vellum-border)] bg-[var(--vellum-ground)] space-y-2 shrink-0">
        {view !== "duplicates" && (
          <div className="relative">
            <Search className="w-3.5 h-3.5 absolute left-2.5 top-2.5 text-[var(--vellum-ink-secondary)] pointer-events-none" />
            <input
              ref={searchInputRef}
              data-testid="contacts-search-input"
              type="text"
              value={searchInput}
              onChange={(e) => onSearchInputChange(e.target.value)}
              placeholder={
                view === "corporate"
                  ? t("webmail_next.contacts_search_dir")
                  : t("webmail_next.contacts_search_placeholder")
              }
              className="w-full h-8 pl-8 pr-7 text-xs rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)] placeholder:text-[var(--vellum-ink-muted)] focus:outline-none focus:border-[var(--vellum-ink)]"
            />
            {searchInput && (
              <button
                type="button"
                aria-label={t("action.close")}
                onClick={() => onSearchInputChange("")}
                className="absolute right-2 top-2 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
        )}

        {isPersonalList && contacts.length > 0 && (
          <div className="flex items-center justify-between gap-2 text-xs">
            <div className="flex items-center gap-2 min-w-0">
              <button
                type="button"
                data-testid="contacts-select-all"
                onClick={onToggleSelectAll}
                className="flex items-center gap-1.5 text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] shrink-0"
              >
                {allVisibleChecked ? (
                  <CheckSquare className="w-3.5 h-3.5 text-[var(--vellum-ai-accent-strong)]" />
                ) : (
                  <Square className="w-3.5 h-3.5" />
                )}
                <span>{t("webmail_next.contacts_select_all")}</span>
              </button>
              {totalCountLabel && (
                <span
                  data-testid="contacts-list-total"
                  className="text-[11px] tabular-nums text-[var(--vellum-ink-muted)]"
                >
                  ({totalCountLabel})
                </span>
              )}
              {checkedIds.size > 0 && (
                <button
                  type="button"
                  onClick={() => {
                    onClearChecked();
                    setConfirmBulkDelete(false);
                  }}
                  className="text-[11px] text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                >
                  {t("webmail_next.deselect_all")}
                </button>
              )}
            </div>
            <Select
              value={sortBy}
              onValueChange={(v) => onSortByChange(v as ContactsSortBy)}
            >
              <SelectTrigger
                data-testid="contacts-sort-select"
                aria-label={t("webmail_next.contacts_sort_label")}
                className="h-6 w-auto min-w-[96px] px-2 text-[11px] border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="name">
                  {t("webmail_next.contacts_sort_name")}
                </SelectItem>
                <SelectItem value="company">
                  {t("webmail_next.contacts_sort_company")}
                </SelectItem>
                <SelectItem value="updated">
                  {t("webmail_next.contacts_sort_updated")}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        )}

        {/* Bulk action bar */}
        {isPersonalList && checkedIds.size > 0 && (
          <div
            data-testid="contacts-bulk-bar"
            className="p-2 rounded-lg border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] space-y-2 text-xs"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-[var(--vellum-ink)] tabular-nums">
                {t("webmail_next.contacts_selected_count", {
                  count: checkedIds.size,
                })}
              </span>
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  data-testid="btn-bulk-compose"
                  onClick={onBulkCompose}
                  className="px-2 py-1 rounded border border-[var(--vellum-border-strong)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1 text-[11px]"
                >
                  <Mail className="w-3 h-3" />
                  <span>{t("webmail_next.contacts_bulk_compose")}</span>
                </button>
                {onBulkExportVcf && (
                  <button
                    type="button"
                    data-testid="btn-bulk-export-vcf"
                    onClick={onBulkExportVcf}
                    className="px-2 py-1 rounded border border-[var(--vellum-border-strong)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1 text-[11px]"
                  >
                    <Download className="w-3 h-3" />
                    <span>{t("webmail_next.contacts_export_vcf_short")}</span>
                  </button>
                )}
                <button
                  type="button"
                  data-testid="btn-bulk-delete"
                  disabled={busy}
                  onClick={() => setConfirmBulkDelete(true)}
                  className="px-2 py-1 rounded border border-[var(--vellum-danger-border)] text-[var(--vellum-danger-text)] hover:bg-[var(--vellum-danger-fill-soft)] flex items-center gap-1 text-[11px]"
                >
                  <Trash2 className="w-3 h-3" />
                  <span>{t("webmail_next.contacts_bulk_delete")}</span>
                </button>
              </div>
            </div>

            {groups.length > 0 && (
              <div className="flex items-center gap-1.5">
                <select
                  data-testid="bulk-group-select"
                  value={bulkGroupTarget}
                  onChange={(e) => setBulkGroupTarget(e.target.value)}
                  aria-label={t("people.choose_group")}
                  className="flex-1 h-7 px-2 text-[11px] rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
                >
                  <option value="">{t("people.choose_group")}</option>
                  {groups.map((g) => (
                    <option key={g.id} value={String(g.id)}>
                      {g.name}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  data-testid="btn-bulk-add-group"
                  disabled={busy || !bulkGroupTarget}
                  onClick={() => {
                    const gid = Number(bulkGroupTarget);
                    if (gid > 0) void onBulkAddGroup(gid);
                  }}
                  className="px-2 h-7 rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] hover:bg-[var(--vellum-row-hover)] text-[11px] disabled:opacity-50"
                >
                  {t("people.add_to_group")}
                </button>
                {view === "group" && selectedGroupId && (
                  <button
                    type="button"
                    data-testid="btn-bulk-remove-group"
                    disabled={busy}
                    onClick={() => void onBulkRemoveGroup(selectedGroupId)}
                    className="px-2 h-7 rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)] hover:bg-[var(--vellum-row-hover)] text-[11px] disabled:opacity-50"
                  >
                    {t("people.remove_from_group")}
                  </button>
                )}
              </div>
            )}

            {confirmBulkDelete && (
              <div
                data-testid="bulk-delete-confirm-box"
                className="p-2 rounded border border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill-soft)] space-y-1.5"
              >
                <p className="text-[11px] text-[var(--vellum-danger-text)]">
                  {t("webmail_next.contacts_bulk_delete_confirm", {
                    count: checkedIds.size,
                  })}
                </p>
                <div className="flex justify-end gap-1.5">
                  <button
                    type="button"
                    onClick={() => setConfirmBulkDelete(false)}
                    className="px-2 py-0.5 rounded text-[11px] text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-surface)]"
                  >
                    {t("action.cancel")}
                  </button>
                  <button
                    type="button"
                    data-testid="btn-confirm-bulk-delete"
                    disabled={busy}
                    onClick={async () => {
                      await onBulkDelete();
                      setConfirmBulkDelete(false);
                    }}
                    className="px-2 py-0.5 rounded bg-destructive hover:bg-destructive/90 text-destructive-foreground text-[11px] font-semibold"
                  >
                    {t("action.confirm")}
                  </button>
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      {/* Scrollable list + optional A-Z jump strip */}
      <div className="flex-1 flex min-h-0 overflow-hidden">
        <div className="flex-1 overflow-y-auto">
          {loading ? (
            <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
              {t("common.loading")}
            </div>
          ) : isPersonalList ? (
            contacts.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
                {searchInput.trim()
                  ? t("webmail_next.contacts_no_results")
                  : t("people.contacts_empty")}
              </div>
            ) : showAlphabetRail ? (
              <div>
                {orderedLetters.map((letter) => (
                  <div
                    key={letter}
                    ref={(el) => {
                      sectionRefs.current[letter] = el;
                    }}
                    data-testid={`contact-letter-${letter}`}
                  >
                    <div className="sticky top-0 z-10 px-3 py-1 text-[11px] font-semibold bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] border-b border-[var(--vellum-border)]">
                      {letter}
                    </div>
                    {groupedByLetter[letter].map(renderContactRow)}
                  </div>
                ))}
              </div>
            ) : (
              <div>{sortedContacts.map(renderContactRow)}</div>
            )
          ) : view === "recent" ? (
            recentRecipients.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
                {t("webmail_next.contacts_recent_empty")}
              </div>
            ) : (
              <div>
                {recentRecipients.map((r) => {
                  const isActive = selectedRecentId === r.id;
                  return (
                    <button
                      key={r.id}
                      type="button"
                      data-testid={`recent-row-${r.id}`}
                      onClick={() => onSelectRecent(r)}
                      className={`w-full px-3 py-2.5 flex items-center gap-2.5 border-b border-[var(--vellum-border-subtle)] text-left transition-colors ${
                        isActive
                          ? "bg-[var(--vellum-row-selected)] border-l-2 border-l-[var(--vellum-ai-accent-strong)]"
                          : "hover:bg-[var(--vellum-row-hover)]"
                      }`}
                    >
                      <div className="w-8 h-8 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] font-semibold text-xs flex items-center justify-center shrink-0">
                        {avatarInitial(r.display_name, r.email)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="text-xs font-semibold text-[var(--vellum-ink)] truncate">
                          {r.display_name || r.email}
                        </div>
                        <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
                          {r.email}
                        </div>
                      </div>
                      <span className="text-[11px] tabular-nums text-[var(--vellum-ink-muted)] shrink-0">
                        ×{r.use_count}
                      </span>
                    </button>
                  );
                })}
              </div>
            )
          ) : view === "corporate" ? (
            corpContacts.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
                {t("webmail_next.contacts_dir_empty")}
              </div>
            ) : (
              <div>
                {corpContacts.map((c) => {
                  const isActive = selectedCorpId === c.id;
                  const primaryEmail = c.emails?.[0]?.address || "";
                  const sub = [c.department, c.job_title, primaryEmail]
                    .filter(Boolean)
                    .join(" · ");
                  return (
                    <button
                      key={c.id}
                      type="button"
                      data-testid={`corp-row-${c.id}`}
                      onClick={() => onSelectCorp(c)}
                      className={`w-full px-3 py-2.5 flex items-center gap-2.5 border-b border-[var(--vellum-border-subtle)] text-left transition-colors ${
                        isActive
                          ? "bg-[var(--vellum-row-selected)] border-l-2 border-l-[var(--vellum-ai-accent-strong)]"
                          : "hover:bg-[var(--vellum-row-hover)]"
                      }`}
                    >
                      <div className="w-8 h-8 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] font-semibold text-xs flex items-center justify-center shrink-0">
                        {avatarInitial(c.display_name, primaryEmail)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="text-xs font-semibold text-[var(--vellum-ink)] truncate">
                          {c.display_name || primaryEmail}
                        </div>
                        {sub && (
                          <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
                            {sub}
                          </div>
                        )}
                      </div>
                    </button>
                  );
                })}
              </div>
            )
          ) : duplicateGroups.length === 0 ? (
            <div className="p-6 text-center text-xs text-[var(--vellum-ink-secondary)]">
              {t("webmail_next.contacts_duplicates_empty")}
            </div>
          ) : (
            <div>
              {duplicateGroups.map((dup, idx) => {
                const isActive = selectedDuplicateIndex === idx;
                const reasonKey =
                  dup.reason === "email"
                    ? "webmail_next.contacts_dup_reason_email"
                    : dup.reason === "phone"
                      ? "webmail_next.contacts_dup_reason_phone"
                      : "webmail_next.contacts_dup_reason_name";
                return (
                  <button
                    key={`${dup.reason}-${dup.key}-${idx}`}
                    type="button"
                    data-testid={`duplicate-cluster-row-${idx}`}
                    onClick={() => onSelectDuplicate(idx)}
                    className={`w-full px-3 py-2.5 flex items-center gap-2.5 border-b border-[var(--vellum-border-subtle)] text-left transition-colors ${
                      isActive
                        ? "bg-[var(--vellum-row-selected)] border-l-2 border-l-[var(--vellum-ai-accent-strong)]"
                        : "hover:bg-[var(--vellum-row-hover)]"
                    }`}
                  >
                    <div className="w-8 h-8 rounded-full bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)] flex items-center justify-center shrink-0">
                      <Users className="w-4 h-4" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-xs font-semibold text-[var(--vellum-ink)] truncate">
                        {dup.key}
                      </div>
                      <div className="text-[11px] text-[var(--vellum-ink-secondary)] truncate">
                        {t("webmail_next.contacts_duplicates_desc", {
                          reason: t(reasonKey),
                          key: (dup.contacts ?? []).length,
                        })}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          )}

          {isPersonalList && hasMoreContacts && (
            <div className="p-3 text-center">
              <button
                type="button"
                data-testid="btn-contacts-load-more"
                onClick={onLoadMoreContacts}
                disabled={busy}
                className="px-3 py-1.5 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] disabled:opacity-50"
              >
                {t("people.load_more")}
              </button>
            </div>
          )}
        </div>

        {/* A-Z Quick Jump Strip */}
        {showAlphabetRail && (
          <div
            data-testid="contacts-az-rail"
            className="w-6 py-2 px-0.5 border-l border-[var(--vellum-border-subtle)] bg-[var(--vellum-ground)] flex flex-col items-center justify-between text-[10px] font-medium text-[var(--vellum-ink-muted)] select-none shrink-0 overflow-y-auto"
          >
            {ALPHABET.map((letter) => {
              const hasBucket = Boolean(groupedByLetter[letter]?.length);
              return (
                <button
                  key={letter}
                  type="button"
                  disabled={!hasBucket}
                  onClick={() => {
                    const el = sectionRefs.current[letter];
                    if (el && typeof el.scrollIntoView === "function") {
                      el.scrollIntoView({ block: "start" });
                    }
                  }}
                  className={`w-4 h-4 rounded flex items-center justify-center ${
                    hasBucket
                      ? "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
                      : "opacity-35 cursor-default"
                  }`}
                >
                  {letter}
                </button>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
