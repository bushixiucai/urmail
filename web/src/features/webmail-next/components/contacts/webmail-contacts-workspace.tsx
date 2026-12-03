import { useContext, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  QueryClient,
  QueryClientContext,
  QueryClientProvider,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { AlertCircle, BookUser, CheckCircle2, Menu } from "lucide-react";
import {
  listCorporateContacts,
  searchCorporateContacts,
  type CorporateContact,
} from "@/features/webmail/mailbox-api";
import {
  bulkPeopleContacts,
  contactDuplicates,
  createPeopleGroup,
  deletePeopleContact,
  deletePeopleGroup,
  deleteRecentRecipient,
  downloadPeopleFile,
  mergeContacts,
  peopleContacts,
  peopleGroups,
  recentRecipients,
  renamePeopleGroup,
  savePeopleContact,
  type ContactDraft,
  type PeopleContact,
  type RecentRecipient,
} from "@/features/webmail/mailbox-people-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  blankContactDraft,
  contactToDraft,
  draftFromCorporate,
  draftFromRecent,
  invalidateContactsCaches,
  sanitizeDraftForSave,
  type ContactsViewMode,
} from "./contact-utils";
import { ContactsDetailPane } from "./contacts-detail-pane";
import { ContactsImportDialog } from "./contacts-import-dialog";
import { ContactsListPane } from "./contacts-list-pane";
import { ContactsSidebar } from "./contacts-sidebar";

export interface WebmailContactsWorkspaceProps {
  onBackToMail: () => void;
  onComposeTo: (address: string) => void;
  onComposeMany?: (addresses: string[]) => void;
  onViewCorrespondence?: (email: string) => void;
}

function ContactsWorkspaceInner({
  onBackToMail,
  onComposeTo,
  onComposeMany,
  onViewCorrespondence,
}: WebmailContactsWorkspaceProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const queryClient = useQueryClient();

  const [view, setView] = useState<ContactsViewMode>("all");
  const [selectedGroupId, setSelectedGroupId] = useState<number | null>(null);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");

  const [selectedContactId, setSelectedContactId] = useState<number | null>(
    null,
  );
  const [selectedCorp, setSelectedCorp] = useState<CorporateContact | null>(
    null,
  );
  const [selectedRecent, setSelectedRecent] = useState<RecentRecipient | null>(
    null,
  );
  const [selectedDuplicateIndex, setSelectedDuplicateIndex] = useState<
    number | null
  >(null);

  const [editing, setEditing] = useState(false);
  const [editingContact, setEditingContact] = useState<PeopleContact | null>(
    null,
  );
  const [draft, setDraft] = useState<ContactDraft>(blankContactDraft);

  const [checkedIds, setCheckedIds] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const [mobileShowDetail, setMobileShowDetail] = useState(false);
  const [allCountSnapshot, setAllCountSnapshot] = useState<number>(0);

  // 250ms debounce for server-side search
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  // Corporate directory capability check on mount — fail silently if disabled/unavailable
  const corpInitQuery = useQuery({
    queryKey: ["corporate-directory"],
    queryFn: ({ signal }) => listCorporateContacts(signal),
    retry: false,
    staleTime: 60_000,
  });
  const corpEnabled = Boolean(corpInitQuery.data?.enabled);

  const corpSearchQuery = useQuery({
    queryKey: ["corporate-directory-search", debouncedSearch],
    queryFn: ({ signal }) =>
      debouncedSearch
        ? searchCorporateContacts(debouncedSearch, signal)
        : listCorporateContacts(signal),
    enabled: view === "corporate" && corpEnabled,
    retry: false,
  });

  const groupsQuery = useQuery({
    queryKey: ["people-groups"],
    queryFn: () => peopleGroups(),
  });

  const recentQuery = useQuery({
    queryKey: ["recent-recipients"],
    queryFn: ({ signal }) => recentRecipients(50, signal),
  });

  const duplicatesQuery = useQuery({
    queryKey: ["contact-duplicates"],
    queryFn: ({ signal }) => contactDuplicates(signal),
  });

  const contactsQuery = useInfiniteQuery({
    queryKey: [
      "people-contacts",
      view === "group" ? selectedGroupId : 0,
      debouncedSearch,
    ],
    queryFn: ({ pageParam, signal }) =>
      peopleContacts(pageParam, signal, {
        q: debouncedSearch || undefined,
        group_id:
          view === "group" && selectedGroupId ? selectedGroupId : undefined,
      }),
    initialPageParam: 0,
    getNextPageParam: (last) =>
      last.next_cursor && last.next_cursor > 0 ? last.next_cursor : undefined,
    enabled: view === "all" || view === "group",
  });

  const contacts = useMemo(
    () => contactsQuery.data?.pages.flatMap((p) => p.contacts || []) ?? [],
    [contactsQuery.data],
  );

  useEffect(() => {
    if (view === "all" && !debouncedSearch && contactsQuery.isSuccess) {
      setAllCountSnapshot(contacts.length);
    }
  }, [view, debouncedSearch, contactsQuery.isSuccess, contacts.length]);

  const groups = groupsQuery.data?.groups ?? [];
  const allRecent = useMemo(
    () => recentQuery.data?.recipients ?? [],
    [recentQuery.data],
  );
  const filteredRecent = useMemo(() => {
    const q = searchInput.trim().toLowerCase();
    if (!q) return allRecent;
    return allRecent.filter(
      (r) =>
        r.email.toLowerCase().includes(q) ||
        (r.display_name || "").toLowerCase().includes(q),
    );
  }, [allRecent, searchInput]);

  const duplicateGroups = duplicatesQuery.data?.groups ?? [];
  const corpContacts = useMemo(() => {
    if (view !== "corporate") return [];
    return corpSearchQuery.data?.contacts ?? corpInitQuery.data?.contacts ?? [];
  }, [view, corpSearchQuery.data, corpInitQuery.data]);

  const selectedContact = useMemo(
    () => contacts.find((c) => c.id === selectedContactId) ?? null,
    [contacts, selectedContactId],
  );

  const runMutation = async (
    action: () => Promise<unknown>,
    successMsg?: string,
  ) => {
    if (busy) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await action();
      await invalidateContactsCaches(queryClient);
      if (successMsg) setNotice(successMsg);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const handleSelectView = (
    nextView: ContactsViewMode,
    groupId: number | null = null,
  ) => {
    setView(nextView);
    setSelectedGroupId(groupId);
    setEditing(false);
    setEditingContact(null);
    setCheckedIds(new Set());
    setSelectedContactId(null);
    setSelectedCorp(null);
    setSelectedRecent(null);
    setSelectedDuplicateIndex(nextView === "duplicates" ? 0 : null);
    setMobileShowDetail(nextView === "recent" || nextView === "duplicates");
    setError(null);
    setNotice(null);
  };

  const handleNewContact = () => {
    setEditing(true);
    setEditingContact(null);
    const base = blankContactDraft();
    if (view === "group" && selectedGroupId) {
      base.group_ids = [selectedGroupId];
    }
    setDraft(base);
    setMobileShowDetail(true);
    setError(null);
    setNotice(null);
  };

  const handleStartEdit = (contact: PeopleContact) => {
    setEditing(true);
    setEditingContact(contact);
    setDraft(contactToDraft(contact));
    setMobileShowDetail(true);
    setError(null);
    setNotice(null);
  };

  const handleSubmitDraft = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = sanitizeDraftForSave(draft);
    await runMutation(async () => {
      const saved = await savePeopleContact(
        cleaned,
        editingContact ?? undefined,
      );
      setEditing(false);
      setEditingContact(null);
      if (view !== "all" && view !== "group") {
        setView("all");
        setSelectedGroupId(null);
      }
      if (saved?.id) {
        setSelectedContactId(saved.id);
      }
    }, t("webmail_next.contacts_saved_edit"));
  };

  const handleDeleteContact = async (contact: PeopleContact) => {
    await runMutation(async () => {
      await deletePeopleContact(contact);
      if (selectedContactId === contact.id) {
        setSelectedContactId(null);
        setMobileShowDetail(false);
      }
      setCheckedIds((prev) => {
        const next = new Set(prev);
        next.delete(contact.id);
        return next;
      });
    });
  };

  const handleBulkCompose = () => {
    const selectedContacts = contacts.filter((c) => checkedIds.has(c.id));
    const addrs = Array.from(
      new Set(
        selectedContacts
          .map((c) => c.emails?.[0]?.address?.trim())
          .filter((addr): addr is string => Boolean(addr)),
      ),
    );
    if (addrs.length === 0) return;
    if (onComposeMany) {
      onComposeMany(addrs);
    } else {
      onComposeTo(addrs[0]);
    }
  };

  const handleBulkAddGroup = async (groupId: number) => {
    const contactIds = Array.from(checkedIds);
    if (contactIds.length === 0) return;
    await runMutation(async () => {
      await bulkPeopleContacts({
        action: "add_group",
        contact_ids: contactIds,
        group_id: groupId,
      });
      setCheckedIds(new Set());
    }, t("people.saved"));
  };

  const handleBulkRemoveGroup = async (groupId: number) => {
    const contactIds = Array.from(checkedIds);
    if (contactIds.length === 0) return;
    await runMutation(async () => {
      await bulkPeopleContacts({
        action: "remove_group",
        contact_ids: contactIds,
        group_id: groupId,
      });
      setCheckedIds(new Set());
    }, t("people.saved"));
  };

  const handleBulkDelete = async () => {
    const selectedContacts = contacts.filter((c) => checkedIds.has(c.id));
    if (selectedContacts.length === 0) return;
    const versions: Record<string, number> = {};
    for (const c of selectedContacts) {
      versions[String(c.id)] = c.version;
    }
    await runMutation(async () => {
      await bulkPeopleContacts({
        action: "delete",
        contact_ids: selectedContacts.map((c) => c.id),
        versions,
      });
      if (selectedContactId && checkedIds.has(selectedContactId)) {
        setSelectedContactId(null);
        setMobileShowDetail(false);
      }
      setCheckedIds(new Set());
    });
  };

  const handleExport = async (path: string, filename: string) => {
    setError(null);
    try {
      await downloadPeopleFile(path, filename);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const listLoading =
    view === "all" || view === "group"
      ? contactsQuery.isLoading
      : view === "recent"
        ? recentQuery.isLoading
        : view === "duplicates"
          ? duplicatesQuery.isLoading
          : corpSearchQuery.isLoading;

  return (
    <section
      data-testid="webmail-contacts-workspace"
      className="flex-1 h-full flex flex-col overflow-hidden bg-[var(--vellum-ground)]"
    >
      {/* Mobile Header Bar (< md) */}
      <header className="md:hidden h-11 px-3 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between gap-2 shrink-0">
        <button
          type="button"
          data-testid="btn-mobile-contacts-sidebar"
          onClick={() => setMobileSidebarOpen(true)}
          aria-label={t("webmail_next.toggle_navigation")}
          className="p-1.5 rounded text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
        >
          <Menu className="w-4 h-4" />
        </button>
        <div className="flex items-center gap-1.5 text-xs font-semibold text-[var(--vellum-ink)]">
          <BookUser className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
          <span>{t("contacts.title")}</span>
        </div>
        <button
          type="button"
          onClick={handleNewContact}
          className="px-2.5 py-1 rounded bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] text-xs font-semibold"
        >
          {t("webmail_next.contacts_add")}
        </button>
      </header>

      {/* Status Notice / Error Strip */}
      {(error || notice) && (
        <div className="px-4 py-2 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] shrink-0">
          {error ? (
            <div
              role="alert"
              className="text-xs text-[var(--vellum-danger-text)] flex items-center justify-between gap-2"
            >
              <span className="flex items-center gap-1.5">
                <AlertCircle className="w-3.5 h-3.5 shrink-0" />
                <span>{error}</span>
              </span>
              <button
                type="button"
                onClick={() => setError(null)}
                className="underline"
              >
                {t("action.close")}
              </button>
            </div>
          ) : (
            <div
              role="status"
              data-testid="contacts-status-notice"
              className="text-xs text-[var(--vellum-success-text)] flex items-center justify-between gap-2"
            >
              <span className="flex items-center gap-1.5">
                <CheckCircle2 className="w-3.5 h-3.5 shrink-0" />
                <span>{notice}</span>
              </span>
              <button
                type="button"
                onClick={() => setNotice(null)}
                className="underline"
              >
                {t("action.close")}
              </button>
            </div>
          )}
        </div>
      )}

      {/* 3-Pane Body */}
      <div className="flex-1 flex min-h-0 overflow-hidden relative">
        {mobileSidebarOpen && (
          <button
            type="button"
            aria-label={t("action.close")}
            onClick={() => setMobileSidebarOpen(false)}
            className="fixed inset-0 z-30 bg-black/30 md:hidden"
          />
        )}

        <ContactsSidebar
          view={view}
          selectedGroupId={selectedGroupId}
          allCount={
            view === "all" && !debouncedSearch
              ? contacts.length
              : allCountSnapshot
          }
          recentCount={allRecent.length}
          duplicateCount={duplicateGroups.length}
          corpEnabled={corpEnabled}
          groups={groups}
          busy={busy}
          onBackToMail={onBackToMail}
          onNewContact={handleNewContact}
          onSelectView={handleSelectView}
          onCreateGroup={async (name) => {
            await runMutation(() => createPeopleGroup(name));
          }}
          onRenameGroup={async (id, name) => {
            await runMutation(
              () => renamePeopleGroup(id, name),
              t("webmail_next.contacts_group_renamed"),
            );
          }}
          onDeleteGroup={async (id) => {
            await runMutation(async () => {
              await deletePeopleGroup(id);
              if (view === "group" && selectedGroupId === id) {
                setView("all");
                setSelectedGroupId(null);
              }
            });
          }}
          onExportVcf={() =>
            void handleExport("/contacts/export.vcf", "contacts.vcf")
          }
          onExportCsv={() =>
            void handleExport("/contacts/export.csv", "contacts.csv")
          }
          onOpenImport={() => setImportOpen(true)}
          mobileOpen={mobileSidebarOpen}
          onCloseMobile={() => setMobileSidebarOpen(false)}
        />

        <div
          className={`${
            mobileShowDetail ? "hidden md:flex" : "flex"
          } w-full md:w-auto min-h-0`}
        >
          <ContactsListPane
            view={view}
            selectedGroupId={selectedGroupId}
            searchInput={searchInput}
            onSearchInputChange={setSearchInput}
            loading={listLoading}
            contacts={contacts}
            hasMoreContacts={Boolean(contactsQuery.hasNextPage)}
            onLoadMoreContacts={() => void contactsQuery.fetchNextPage()}
            recentRecipients={filteredRecent}
            duplicateGroups={duplicateGroups}
            corpContacts={corpContacts}
            groups={groups}
            selectedContactId={selectedContactId}
            selectedCorpId={selectedCorp?.id ?? null}
            selectedRecentId={selectedRecent?.id ?? null}
            selectedDuplicateIndex={selectedDuplicateIndex}
            onSelectContact={(c) => {
              setEditing(false);
              setEditingContact(null);
              setSelectedContactId(c.id);
              setMobileShowDetail(true);
            }}
            onSelectCorp={(c) => {
              setEditing(false);
              setSelectedCorp(c);
              setMobileShowDetail(true);
            }}
            onSelectRecent={(r) => {
              setEditing(false);
              setSelectedRecent(r);
              setMobileShowDetail(true);
            }}
            onSelectDuplicate={(idx) => {
              setEditing(false);
              setSelectedDuplicateIndex(idx);
              setMobileShowDetail(true);
            }}
            checkedIds={checkedIds}
            onToggleChecked={(id) =>
              setCheckedIds((prev) => {
                const next = new Set(prev);
                if (next.has(id)) next.delete(id);
                else next.add(id);
                return next;
              })
            }
            onToggleSelectAll={() => {
              const allSelected =
                contacts.length > 0 &&
                contacts.every((c) => checkedIds.has(c.id));
              if (allSelected) {
                setCheckedIds(new Set());
              } else {
                setCheckedIds(new Set(contacts.map((c) => c.id)));
              }
            }}
            onClearChecked={() => setCheckedIds(new Set())}
            onBulkCompose={handleBulkCompose}
            onBulkAddGroup={handleBulkAddGroup}
            onBulkRemoveGroup={handleBulkRemoveGroup}
            onBulkDelete={handleBulkDelete}
            busy={busy}
          />
        </div>

        <div
          className={`${
            mobileShowDetail ? "flex" : "hidden md:flex"
          } flex-1 min-w-0 min-h-0`}
        >
          <ContactsDetailPane
            view={view}
            editing={editing}
            editingContact={editingContact}
            draft={draft}
            onChangeDraft={setDraft}
            onSubmitDraft={handleSubmitDraft}
            onCancelEdit={() => {
              setEditing(false);
              setEditingContact(null);
              if (
                !selectedContact &&
                view !== "recent" &&
                view !== "duplicates"
              ) {
                setMobileShowDetail(false);
              }
            }}
            selectedContact={selectedContact}
            selectedCorp={selectedCorp}
            selectedRecent={selectedRecent}
            recentRecipients={filteredRecent}
            duplicateGroups={duplicateGroups}
            selectedDuplicateIndex={selectedDuplicateIndex}
            groups={groups}
            busy={busy}
            onStartEdit={handleStartEdit}
            onDeleteContact={handleDeleteContact}
            onComposeTo={onComposeTo}
            onViewCorrespondence={onViewCorrespondence}
            onSelectGroupFilter={(gid) => handleSelectView("group", gid)}
            onAddRecentToContacts={(recent) => {
              setEditing(true);
              setEditingContact(null);
              setDraft(draftFromRecent(recent));
              setMobileShowDetail(true);
            }}
            onRemoveRecent={async (id) => {
              await runMutation(async () => {
                await deleteRecentRecipient(id);
                if (selectedRecent?.id === id) setSelectedRecent(null);
              });
            }}
            onSaveCopyFromCorporate={async (corp) => {
              await runMutation(async () => {
                await savePeopleContact(
                  sanitizeDraftForSave(draftFromCorporate(corp)),
                );
              }, t("webmail_next.contacts_saved_edit"));
            }}
            onMergeDuplicates={async (body) => {
              await runMutation(async () => {
                await mergeContacts(body);
                setSelectedDuplicateIndex(0);
              }, t("webmail_next.contacts_merged"));
            }}
            onBackMobile={() => setMobileShowDetail(false)}
          />
        </div>
      </div>

      <ContactsImportDialog
        isOpen={importOpen}
        onClose={() => setImportOpen(false)}
        onCommitted={async () => {
          await invalidateContactsCaches(queryClient);
          setNotice(t("people.import_complete"));
        }}
      />
    </section>
  );
}

export function WebmailContactsWorkspace(props: WebmailContactsWorkspaceProps) {
  const existingClient = useContext(QueryClientContext);
  const fallbackClientRef = useRef<QueryClient | null>(null);
  if (!existingClient && !fallbackClientRef.current) {
    fallbackClientRef.current = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  }

  if (existingClient) {
    return <ContactsWorkspaceInner {...props} />;
  }

  return (
    <QueryClientProvider client={fallbackClientRef.current!}>
      <ContactsWorkspaceInner {...props} />
    </QueryClientProvider>
  );
}
