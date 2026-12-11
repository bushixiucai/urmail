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
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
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
        className={`mx-2 my-0.5 px-3 py-2 flex items-center gap-2.5 rounded-xl transition-colors cursor-pointer ${
          isActive
            ? "bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
            : "hover:bg-[var(--um-row-hover)]"
        }`}
        onClick={() => onSelectContact(contact)}
      >
        <Button
          type="button"
          size="icon"
          variant="ghost"
          data-testid={`contact-checkbox-${contact.id}`}
          aria-label={t("webmail_next.contacts_select_contact")}
          aria-pressed={isChecked}
          onClick={(e) => {
            e.stopPropagation();
            onToggleChecked(contact.id);
          }}
          className="h-5 w-5 p-0.5 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] shrink-0"
        >
          {isChecked ? (
            <CheckSquare className="w-4 h-4 text-[var(--um-ink)]" />
          ) : (
            <Square className="w-4 h-4" />
          )}
        </Button>

        {contact.photo ? (
          <img
            src={contact.photo}
            alt={title}
            className="w-8 h-8 rounded-full object-cover border border-[var(--um-border)] shrink-0"
          />
        ) : (
          <div
            className={`w-8 h-8 rounded-full font-semibold text-xs flex items-center justify-center shrink-0 ${
              isActive
                ? "bg-[var(--um-ink)] text-[var(--um-ground)]"
                : "bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)]"
            }`}
          >
            {avatarInitial(contact.display_name, primaryEmail)}
          </div>
        )}

        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-semibold text-[var(--um-ink)] truncate">
            {title}
          </div>
          {subtitle && (
            <div className="text-xs text-[var(--um-ink-muted)] truncate">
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
      className="w-full md:w-[320px] shrink-0 h-full flex flex-col border-r border-[var(--um-border)] bg-[var(--um-ground)] overflow-hidden"
    >
      {/* Search header */}
      <div className="p-3 border-b border-[var(--um-border)] bg-[var(--um-ground)] space-y-2.5 shrink-0">
        {view !== "duplicates" && (
          <div className="relative">
            <Search className="w-3.5 h-3.5 absolute left-2.5 top-[11px] text-[var(--um-ink-muted)] pointer-events-none" />
            <Input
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
              className="h-[34px] rounded-lg pl-8 pr-7 text-[13px] border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)]"
            />
            {searchInput && (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                aria-label={t("action.close")}
                onClick={() => onSearchInputChange("")}
                className="h-5 w-5 absolute right-1.5 top-[7px] text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
              >
                <X className="w-3.5 h-3.5" />
              </Button>
            )}
          </div>
        )}

        {isPersonalList && contacts.length > 0 && (
          <div className="flex items-center justify-between gap-2 text-xs">
            <div className="flex items-center gap-2 min-w-0">
              <Button
                type="button"
                size="sm"
                variant="ghost"
                data-testid="contacts-select-all"
                onClick={onToggleSelectAll}
                className="h-auto p-0 gap-1.5 text-xs font-normal text-[var(--um-ink-secondary)] hover:bg-transparent hover:text-[var(--um-ink)] shrink-0"
              >
                {allVisibleChecked ? (
                  <CheckSquare className="w-3.5 h-3.5 text-[var(--um-ink)]" />
                ) : (
                  <Square className="w-3.5 h-3.5" />
                )}
                <span>{t("webmail_next.contacts_select_all")}</span>
              </Button>
              {totalCountLabel && (
                <span
                  data-testid="contacts-list-total"
                  className="text-[11px] tabular-nums text-[var(--um-ink-muted)]"
                >
                  ({totalCountLabel})
                </span>
              )}
              {checkedIds.size > 0 && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    onClearChecked();
                    setConfirmBulkDelete(false);
                  }}
                  className="h-auto p-0 text-[11px] font-normal text-[var(--um-ink-secondary)] hover:bg-transparent hover:text-[var(--um-ink)]"
                >
                  {t("webmail_next.deselect_all")}
                </Button>
              )}
            </div>
            <Select
              value={sortBy}
              onValueChange={(v) => onSortByChange(v as ContactsSortBy)}
            >
              <SelectTrigger
                data-testid="contacts-sort-select"
                aria-label={t("webmail_next.contacts_sort_label")}
                className="h-7 w-auto min-w-[96px] rounded-full px-3 text-[11px] border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)] shadow-none"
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
            className="p-2.5 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] space-y-2 text-xs"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-[var(--um-ink)] tabular-nums">
                {t("webmail_next.contacts_selected_count", {
                  count: checkedIds.size,
                })}
              </span>
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-bulk-compose"
                  onClick={onBulkCompose}
                  className="h-auto rounded-lg px-2 py-1 border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-none hover:bg-[var(--um-surface-muted)] gap-1 text-[11px] font-normal"
                >
                  <Mail className="w-3 h-3" />
                  <span>{t("webmail_next.contacts_bulk_compose")}</span>
                </Button>
                {onBulkExportVcf && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid="btn-bulk-export-vcf"
                    onClick={onBulkExportVcf}
                    className="h-auto rounded-lg px-2 py-1 border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-none hover:bg-[var(--um-surface-muted)] gap-1 text-[11px] font-normal"
                  >
                    <Download className="w-3 h-3" />
                    <span>{t("webmail_next.contacts_export_vcf_short")}</span>
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-bulk-delete"
                  disabled={busy}
                  onClick={() => setConfirmBulkDelete(true)}
                  className="h-auto rounded-lg px-2 py-1 border-[var(--um-danger-border)] bg-[var(--um-surface)] shadow-none text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)] gap-1 text-[11px] font-normal"
                >
                  <Trash2 className="w-3 h-3" />
                  <span>{t("webmail_next.contacts_bulk_delete")}</span>
                </Button>
              </div>
            </div>

            {groups.length > 0 && (
              <div className="flex items-center gap-1.5">
                <select
                  data-testid="bulk-group-select"
                  value={bulkGroupTarget}
                  onChange={(e) => setBulkGroupTarget(e.target.value)}
                  aria-label={t("people.choose_group")}
                  className="flex-1 h-8 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-ground)] px-2.5 text-xs text-[var(--um-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                >
                  <option value="">{t("people.choose_group")}</option>
                  {groups.map((g) => (
                    <option key={g.id} value={String(g.id)}>
                      {g.name}
                    </option>
                  ))}
                </select>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-bulk-add-group"
                  disabled={busy || !bulkGroupTarget}
                  onClick={() => {
                    const gid = Number(bulkGroupTarget);
                    if (gid > 0) void onBulkAddGroup(gid);
                  }}
                  className="px-2 h-7 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-none hover:bg-[var(--um-surface-muted)] text-[11px] font-normal"
                >
                  {t("people.add_to_group")}
                </Button>
                {view === "group" && selectedGroupId && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid="btn-bulk-remove-group"
                    disabled={busy}
                    onClick={() => void onBulkRemoveGroup(selectedGroupId)}
                    className="px-2 h-7 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-none hover:bg-[var(--um-surface-muted)] text-[11px] font-normal"
                  >
                    {t("people.remove_from_group")}
                  </Button>
                )}
              </div>
            )}

            {confirmBulkDelete && (
              <div
                data-testid="bulk-delete-confirm-box"
                className="p-2 rounded border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] space-y-1.5"
              >
                <p className="text-[11px] text-[var(--um-danger-text)]">
                  {t("webmail_next.contacts_bulk_delete_confirm", {
                    count: checkedIds.size,
                  })}
                </p>
                <div className="flex justify-end gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setConfirmBulkDelete(false)}
                    className="h-auto px-2 py-0.5 text-[11px] font-normal text-[var(--um-ink-secondary)] hover:bg-[var(--um-surface)]"
                  >
                    {t("action.cancel")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="destructive"
                    data-testid="btn-confirm-bulk-delete"
                    disabled={busy}
                    onClick={async () => {
                      await onBulkDelete();
                      setConfirmBulkDelete(false);
                    }}
                    className="h-auto px-2 py-0.5 text-[11px] font-semibold"
                  >
                    {t("action.confirm")}
                  </Button>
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
            <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
              {t("common.loading")}
            </div>
          ) : isPersonalList ? (
            contacts.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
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
                    <div className="sticky top-0 z-20 isolate px-4 py-1 text-[11px] font-medium leading-4 tracking-[0.04em] bg-[var(--um-ground)] text-[var(--um-ink-muted)] shadow-[0_1px_0_0_var(--um-ground)]">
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
              <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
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
                      className={`mx-2 my-0.5 w-[calc(100%-1rem)] px-3 py-2.5 flex items-center gap-2.5 rounded-xl text-left transition-colors ${
                        isActive
                          ? "bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
                          : "hover:bg-[var(--um-row-hover)]"
                      }`}
                    >
                      <div className="w-8 h-8 rounded-full bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)] font-semibold text-xs flex items-center justify-center shrink-0">
                        {avatarInitial(r.display_name, r.email)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="text-[13px] font-semibold text-[var(--um-ink)] truncate">
                          {r.display_name || r.email}
                        </div>
                        <div className="text-xs text-[var(--um-ink-muted)] truncate">
                          {r.email}
                        </div>
                      </div>
                      <span className="text-[11px] tabular-nums text-[var(--um-ink-muted)] shrink-0">
                        ×{r.use_count}
                      </span>
                    </button>
                  );
                })}
              </div>
            )
          ) : view === "corporate" ? (
            corpContacts.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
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
                      className={`mx-2 my-0.5 w-[calc(100%-1rem)] px-3 py-2.5 flex items-center gap-2.5 rounded-xl text-left transition-colors ${
                        isActive
                          ? "bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
                          : "hover:bg-[var(--um-row-hover)]"
                      }`}
                    >
                      <div className="w-8 h-8 rounded-full bg-[var(--um-surface-muted)] text-[var(--um-ink-secondary)] font-semibold text-xs flex items-center justify-center shrink-0">
                        {avatarInitial(c.display_name, primaryEmail)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="text-[13px] font-semibold text-[var(--um-ink)] truncate">
                          {c.display_name || primaryEmail}
                        </div>
                        {sub && (
                          <div className="text-xs text-[var(--um-ink-muted)] truncate">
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
            <div className="p-6 text-center text-xs text-[var(--um-ink-secondary)]">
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
                    className={`mx-2 my-0.5 w-[calc(100%-1rem)] px-3 py-2.5 flex items-center gap-2.5 rounded-xl text-left transition-colors ${
                      isActive
                        ? "bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
                        : "hover:bg-[var(--um-row-hover)]"
                    }`}
                  >
                    <div className="w-8 h-8 rounded-full bg-[var(--um-warning-fill)] text-[var(--um-warning-text)] flex items-center justify-center shrink-0">
                      <Users className="w-4 h-4" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-[13px] font-semibold text-[var(--um-ink)] truncate">
                        {dup.key}
                      </div>
                      <div className="text-xs text-[var(--um-ink-muted)] truncate">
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
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-contacts-load-more"
                onClick={onLoadMoreContacts}
                disabled={busy}
                className="h-auto rounded-lg px-3 py-1.5 border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-none text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-muted)]"
              >
                {t("people.load_more")}
              </Button>
            </div>
          )}
        </div>

        {/* A-Z Quick Jump Strip */}
        {showAlphabetRail && (
          <div
            data-testid="contacts-az-rail"
            className="w-6 py-2 px-0.5 border-l border-[var(--um-border)] bg-[var(--um-ground)] flex flex-col items-center justify-between text-[10px] font-medium text-[var(--um-ink-muted)] select-none shrink-0 overflow-y-auto"
          >
            {ALPHABET.map((letter) => {
              const hasBucket = Boolean(groupedByLetter[letter]?.length);
              return (
                <Button
                  key={letter}
                  type="button"
                  size="icon"
                  variant="ghost"
                  disabled={!hasBucket}
                  onClick={() => {
                    const el = sectionRefs.current[letter];
                    if (el && typeof el.scrollIntoView === "function") {
                      el.scrollIntoView({ block: "start" });
                    }
                  }}
                  className={`w-4 h-4 p-0 text-[10px] font-medium rounded flex items-center justify-center ${
                    hasBucket
                      ? "text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                      : "opacity-35 cursor-default"
                  }`}
                >
                  {letter}
                </Button>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
