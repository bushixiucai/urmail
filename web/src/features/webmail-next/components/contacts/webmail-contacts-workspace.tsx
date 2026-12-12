import { useContext, useEffect, useMemo, useRef, useState } from "react";
import {
  ContactsAppDataProvider,
  type AddressBookSourceItem,
} from "@urmail/sdk";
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
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  isSourceWritable,
  useDAVSources,
} from "@/features/workspace/dav-sources";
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
  peopleGroupMembers,
  peopleGroups,
  recentRecipients,
  renamePeopleGroup,
  savePeopleContact,
  type ContactDraft,
  type DuplicateContactGroup,
  type PeopleContact,
  type RecentRecipient,
} from "@/features/webmail/mailbox-people-api";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  blankContactDraft,
  contactToDraft,
  downloadVcfFile,
  draftFromCorporate,
  draftFromRecent,
  invalidateContactsCaches,
  isDraftDirty,
  sanitizeDraftForSave,
  sortContacts,
  type ContactsSortBy,
  type ContactsViewMode,
} from "./contact-utils";
import { ContactsDetailPane } from "./contacts-detail-pane";
import { ContactsImportDialog } from "./contacts-import-dialog";
import { ContactsListPane } from "./contacts-list-pane";
import { ContactsSidebar } from "./contacts-sidebar";

const DISMISSED_DUP_KEY = "urmail:dismissed_duplicates";

function duplicateClusterKey(g: DuplicateContactGroup): string {
  const ids = (g.contacts ?? [])
    .map((c) => c.id)
    .sort((a, b) => a - b)
    .join(",");
  return `${g.reason}:${g.key}:${ids}`;
}

function readDismissedDuplicates(): Set<string> {
  try {
    const raw = window.localStorage.getItem(DISMISSED_DUP_KEY);
    if (!raw) return new Set();
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? new Set(parsed.map(String)) : new Set();
  } catch {
    return new Set();
  }
}

export interface WebmailContactsWorkspaceProps {
  initialContactId?: number;
  onBackToMail: () => void;
  onComposeTo: (address: string) => void;
  onComposeMany?: (addresses: string[]) => void;
  onViewCorrespondence?: (email: string) => void;
  hideBackToMail?: boolean;
  embedded?: boolean;
}

function ContactsWorkspaceInner({
  onBackToMail,
  onComposeTo,
  onComposeMany,
  onViewCorrespondence,
  initialContactId,
  hideBackToMail = false,
  embedded = false,
}: WebmailContactsWorkspaceProps) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();
  const queryClient = useQueryClient();
  const { data: sourceData } = useDAVSources();
  const readOnlyBooks = useMemo(
    () =>
      new Set(
        sourceData?.sources
          // M5：服务端声明「当前可写」的来源集合可编辑，其余保持只读镜像。
          .filter(
            (source) => source.kind === "contacts" && !isSourceWritable(source),
          )
          .map((source) => source.collection_id),
      ),
    [sourceData],
  );

  const [view, setView] = useState<ContactsViewMode>("all");
  const [selectedGroupId, setSelectedGroupId] = useState<number | null>(null);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");

  const [selectedContactId, setSelectedContactId] = useState<number | null>(
    null,
  );
  useEffect(() => {
    if (initialContactId) {
      setView("all");
      setSelectedContactId(initialContactId);
    }
  }, [initialContactId]);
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
  const [initialDraft, setInitialDraft] =
    useState<ContactDraft>(blankContactDraft);
  const [pendingNavAction, setPendingNavAction] = useState<(() => void) | null>(
    null,
  );

  const [sortBy, setSortBy] = useState<ContactsSortBy>("name");
  const [dismissedDuplicates, setDismissedDuplicates] = useState<Set<string>>(
    readDismissedDuplicates,
  );
  const searchInputRef = useRef<HTMLInputElement | null>(null);

  const [checkedIds, setCheckedIds] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const [mobileShowDetail, setMobileShowDetail] = useState(false);
  const [allCountSnapshot, setAllCountSnapshot] = useState<number>(0);
  const [allCountHasMoreSnapshot, setAllCountHasMoreSnapshot] =
    useState<boolean>(false);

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
    enabled: !embedded,
    retry: false,
    staleTime: 60_000,
  });
  const corpEnabled = !embedded && Boolean(corpInitQuery.data?.enabled);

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
    if (
      initialContactId &&
      !contacts.some((contact) => contact.id === initialContactId) &&
      contactsQuery.hasNextPage &&
      !contactsQuery.isFetchingNextPage &&
      !contactsQuery.isError
    ) {
      void contactsQuery.fetchNextPage();
    }
  }, [initialContactId, contacts, contactsQuery]);

  const sortedContacts = useMemo(
    () => sortContacts(contacts, sortBy),
    [contacts, sortBy],
  );

  const apiTotal = (
    contactsQuery.data?.pages[0] as { total?: number } | undefined
  )?.total;

  useEffect(() => {
    if (view === "all" && !debouncedSearch && contactsQuery.isSuccess) {
      setAllCountSnapshot(
        typeof apiTotal === "number" ? apiTotal : contacts.length,
      );
      setAllCountHasMoreSnapshot(
        typeof apiTotal === "number"
          ? false
          : Boolean(contactsQuery.hasNextPage),
      );
    }
  }, [
    view,
    debouncedSearch,
    contactsQuery.isSuccess,
    contacts.length,
    apiTotal,
    contactsQuery.hasNextPage,
  ]);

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

  const duplicateGroups = useMemo(
    () =>
      (duplicatesQuery.data?.groups ?? []).filter(
        (g) => !dismissedDuplicates.has(duplicateClusterKey(g)),
      ),
    [duplicatesQuery.data, dismissedDuplicates],
  );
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

  const isDirty = editing && isDraftDirty(draft, initialDraft);

  const guardNavigation = (action: () => void) => {
    if (isDirty) {
      setPendingNavAction(() => action);
      return;
    }
    action();
  };

  const handleSelectView = (
    nextView: ContactsViewMode,
    groupId: number | null = null,
  ) => {
    guardNavigation(() => {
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
    });
  };

  const handleNewContact = () => {
    guardNavigation(() => {
      setEditing(true);
      setEditingContact(null);
      const base = blankContactDraft();
      if (view === "group" && selectedGroupId) {
        base.group_ids = [selectedGroupId];
      }
      setDraft(base);
      setInitialDraft(base);
      setMobileShowDetail(true);
      setError(null);
      setNotice(null);
    });
  };

  const handleStartEdit = (contact: PeopleContact) => {
    if (readOnlyBooks.has(contact.addressbook_id)) return;
    const nextDraft = contactToDraft(contact);
    setEditing(true);
    setEditingContact(contact);
    setDraft(nextDraft);
    setInitialDraft(nextDraft);
    setMobileShowDetail(true);
    setError(null);
    setNotice(null);
  };

  // Keyboard navigation: j / k (next/prev), e (edit), / (focus search)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (importOpen || pendingNavAction) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName;
      if (
        tag === "INPUT" ||
        tag === "TEXTAREA" ||
        tag === "SELECT" ||
        target?.isContentEditable
      ) {
        return;
      }

      if (e.key === "/" && view !== "duplicates") {
        e.preventDefault();
        searchInputRef.current?.focus();
        return;
      }

      if (view !== "all" && view !== "group") return;

      if (e.key === "j" && sortedContacts.length > 0 && !editing) {
        e.preventDefault();
        const idx = sortedContacts.findIndex((c) => c.id === selectedContactId);
        const nextIdx =
          idx < 0 ? 0 : Math.min(idx + 1, sortedContacts.length - 1);
        setSelectedContactId(sortedContacts[nextIdx].id);
        return;
      }

      if (e.key === "k" && sortedContacts.length > 0 && !editing) {
        e.preventDefault();
        const idx = sortedContacts.findIndex((c) => c.id === selectedContactId);
        const prevIdx = idx <= 0 ? 0 : idx - 1;
        setSelectedContactId(sortedContacts[prevIdx].id);
        return;
      }

      if (e.key === "e" && !editing && selectedContact) {
        e.preventDefault();
        handleStartEdit(selectedContact);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    importOpen,
    pendingNavAction,
    view,
    sortedContacts,
    selectedContactId,
    selectedContact,
    editing,
  ]);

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
    if (readOnlyBooks.has(contact.addressbook_id)) return;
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

  const hasReadOnlySelection = contacts.some(
    (contact) =>
      checkedIds.has(contact.id) && readOnlyBooks.has(contact.addressbook_id),
  );

  const handleBulkAddGroup = async (groupId: number) => {
    if (hasReadOnlySelection) {
      setError(t("workspace.dav.read_only"));
      return;
    }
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
    if (hasReadOnlySelection) {
      setError(t("workspace.dav.read_only"));
      return;
    }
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

  const [batchDeleteConfirmSource, setBatchDeleteConfirmSource] = useState<
    string | null
  >(null);

  const handleBulkDelete = async (batchConfirmed = false) => {
    if (hasReadOnlySelection) {
      setError(t("workspace.dav.read_only"));
      return;
    }
    const selectedContacts = contacts.filter((c) => checkedIds.has(c.id));
    if (selectedContacts.length === 0) return;
    const versions: Record<string, number> = {};
    for (const c of selectedContacts) {
      versions[String(c.id)] = c.version;
    }
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const body = {
        action: "delete" as const,
        contact_ids: selectedContacts.map((c) => c.id),
        versions,
      };
      const res = batchConfirmed
        ? await bulkPeopleContacts(body, { batchConfirmed: true })
        : await bulkPeopleContacts(body);
      if (selectedContactId && checkedIds.has(selectedContactId)) {
        setSelectedContactId(null);
        setMobileShowDetail(false);
      }
      setCheckedIds(new Set());
      await invalidateContactsCaches(queryClient);
      if (res?.held_for_review) {
        setNotice(t("people.batch_held_for_review"));
      }
    } catch (err: unknown) {
      const apiErr = err as {
        code?: string;
        params?: { source?: string };
      };
      if (!batchConfirmed && apiErr?.code === "SYNC_CONFIRM_REQUIRED") {
        setBatchDeleteConfirmSource(apiErr.params?.source || "external source");
      } else {
        setError(errorMessage(err));
      }
    } finally {
      setBusy(false);
    }
  };

  const handleExport = async (path: string, filename: string) => {
    setError(null);
    try {
      await downloadPeopleFile(path, filename);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const handleBulkExportVcf = () => {
    const selectedContacts = contacts.filter((c) => checkedIds.has(c.id));
    if (selectedContacts.length === 0) return;
    downloadVcfFile(selectedContacts, "selected-contacts.vcf");
  };

  const handleExportGroupVcf = async (group: { id: number; name: string }) => {
    setError(null);
    try {
      const res = await peopleGroupMembers(group.id);
      const list = res?.contacts ?? [];
      const safeName =
        group.name.trim().replace(/[^a-zA-Z0-9._-]+/g, "_") || "group";
      downloadVcfFile(list, `${safeName}.vcf`);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const handleDismissDuplicate = (group: DuplicateContactGroup) => {
    const key = duplicateClusterKey(group);
    setDismissedDuplicates((prev) => {
      const next = new Set(prev);
      next.add(key);
      try {
        window.localStorage.setItem(
          DISMISSED_DUP_KEY,
          JSON.stringify(Array.from(next)),
        );
      } catch {
        // ignore storage quota errors
      }
      return next;
    });
    setSelectedDuplicateIndex(0);
  };

  const liveAllCount =
    view === "all" && !debouncedSearch
      ? typeof apiTotal === "number"
        ? apiTotal
        : contacts.length
      : allCountSnapshot;
  const liveAllHasMore =
    view === "all" && !debouncedSearch
      ? typeof apiTotal === "number"
        ? false
        : Boolean(contactsQuery.hasNextPage)
      : allCountHasMoreSnapshot;

  const currentGroupCount =
    view === "group" && selectedGroupId
      ? groups.find((g) => g.id === selectedGroupId)?.count
      : undefined;
  const listTotalLabel =
    view === "all" && !debouncedSearch
      ? `${liveAllCount}${liveAllHasMore ? "+" : ""}`
      : view === "group" &&
          !debouncedSearch &&
          typeof currentGroupCount === "number"
        ? String(currentGroupCount)
        : undefined;

  const listLoading =
    view === "all" || view === "group"
      ? contactsQuery.isLoading
      : view === "recent"
        ? recentQuery.isLoading
        : view === "duplicates"
          ? duplicatesQuery.isLoading
          : corpSearchQuery.isLoading;

  const addressBooks = useMemo(() => {
    const base: AddressBookSourceItem[] = [
      { id: "all", name: t("people.all_contacts"), count: liveAllCount },
      ...groups.map((g) => ({
        id: `group:${g.id}`,
        name: g.name,
      })),
    ];
    return base;
  }, [t, liveAllCount, groups, view, corpEnabled]);

  const activeAddressBookId =
    view === "group" && selectedGroupId !== null
      ? `group:${selectedGroupId}`
      : view;

  return (
    <ContactsAppDataProvider
      addressBooks={{
        addressBooks,
        activeAddressBookId,
        isLoading: groupsQuery.isLoading,
      }}
      contactDetail={{
        contact: selectedContact
          ? {
              id: selectedContact.id,
              display_name: selectedContact.display_name,
              emails: (selectedContact.emails ?? [])
                .map((e) => e.address)
                .filter(Boolean),
              phones: (selectedContact.phones ?? [])
                .map((p) => p.number)
                .filter(Boolean),
              organization: selectedContact.organization,
              notes: selectedContact.note,
            }
          : selectedCorp
            ? {
                id: selectedCorp.id,
                display_name:
                  selectedCorp.display_name ||
                  selectedCorp.emails?.[0]?.address ||
                  "",
                emails: (selectedCorp.emails ?? [])
                  .map((e) => e.address)
                  .filter(Boolean),
                organization: selectedCorp.department,
              }
            : null,
        isLoading: listLoading,
        composeTo: onComposeTo,
      }}
    >
      <section
        data-testid="webmail-contacts-workspace"
        className="flex-1 h-full flex flex-col overflow-hidden bg-[var(--um-ground)]"
      >
        {/* Mobile & Tablet Header Bar (< lg) */}
        {!embedded && (
          <header className="lg:hidden h-11 px-3 border-b border-[var(--um-border)] bg-[var(--um-ground)] flex items-center justify-between gap-2 shrink-0">
            <Button
              type="button"
              size="icon"
              variant="ghost"
              data-testid="btn-mobile-contacts-sidebar"
              onClick={() => setMobileSidebarOpen(true)}
              aria-label={t("webmail_next.toggle_navigation")}
              className="h-8 w-8 p-1.5 text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
            >
              <Menu className="w-4 h-4" />
            </Button>
            <div className="flex items-center gap-1.5 text-xs font-semibold text-[var(--um-ink)]">
              <BookUser className="w-4 h-4 text-[var(--um-ink-secondary)]" />
              <span>{t("contacts.title")}</span>
            </div>
            <Button
              type="button"
              size="sm"
              onClick={handleNewContact}
              className="h-8 rounded-lg px-3 py-1 bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium"
            >
              {t("webmail_next.contacts_add")}
            </Button>
          </header>
        )}

        {/* Status Notice / Error Strip */}
        {(error || notice) && (
          <div className="px-4 py-2 border-b border-[var(--um-border)] bg-[var(--um-surface)] shrink-0">
            {error ? (
              <div
                role="alert"
                className="text-xs text-[var(--um-danger-text)] flex items-center justify-between gap-2"
              >
                <span className="flex items-center gap-1.5">
                  <AlertCircle className="w-3.5 h-3.5 shrink-0" />
                  <span>{error}</span>
                </span>
                <Button
                  type="button"
                  variant="link"
                  size="sm"
                  onClick={() => setError(null)}
                  className="h-auto p-0 text-xs text-current underline"
                >
                  {t("action.close")}
                </Button>
              </div>
            ) : (
              <div
                role="status"
                data-testid="contacts-status-notice"
                className="text-xs text-[var(--um-success-text)] flex items-center justify-between gap-2"
              >
                <span className="flex items-center gap-1.5">
                  <CheckCircle2 className="w-3.5 h-3.5 shrink-0" />
                  <span>{notice}</span>
                </span>
                <Button
                  type="button"
                  variant="link"
                  size="sm"
                  onClick={() => setNotice(null)}
                  className="h-auto p-0 text-xs text-current underline"
                >
                  {t("action.close")}
                </Button>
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
              className="fixed inset-0 z-40 bg-black/40 lg:hidden"
            />
          )}

          <ContactsSidebar
            view={view}
            selectedGroupId={selectedGroupId}
            allCount={liveAllCount}
            allCountHasMore={liveAllHasMore}
            recentCount={allRecent.length}
            duplicateCount={duplicateGroups.length}
            corpEnabled={corpEnabled}
            groups={groups}
            busy={busy}
            onBackToMail={() => guardNavigation(onBackToMail)}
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
            onExportGroupVcf={(group) => void handleExportGroupVcf(group)}
            onExportVcf={() =>
              void handleExport("/contacts/export.vcf", "contacts.vcf")
            }
            onExportCsv={() =>
              void handleExport("/contacts/export.csv", "contacts.csv")
            }
            onOpenImport={() => setImportOpen(true)}
            mobileOpen={mobileSidebarOpen}
            onCloseMobile={() => setMobileSidebarOpen(false)}
            hideBackToMail={hideBackToMail}
            embedded={embedded}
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
              searchInputRef={searchInputRef}
              sortBy={sortBy}
              onSortByChange={setSortBy}
              totalCountLabel={listTotalLabel}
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
                guardNavigation(() => {
                  setEditing(false);
                  setEditingContact(null);
                  setSelectedContactId(c.id);
                  setMobileShowDetail(true);
                });
              }}
              onSelectCorp={(c) => {
                guardNavigation(() => {
                  setEditing(false);
                  setSelectedCorp(c);
                  setMobileShowDetail(true);
                });
              }}
              onSelectRecent={(r) => {
                guardNavigation(() => {
                  setEditing(false);
                  setSelectedRecent(r);
                  setMobileShowDetail(true);
                });
              }}
              onSelectDuplicate={(idx) => {
                guardNavigation(() => {
                  setEditing(false);
                  setSelectedDuplicateIndex(idx);
                  setMobileShowDetail(true);
                });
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
              onBulkExportVcf={handleBulkExportVcf}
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
                guardNavigation(() => {
                  setEditing(false);
                  setEditingContact(null);
                  if (
                    !selectedContact &&
                    view !== "recent" &&
                    view !== "duplicates"
                  ) {
                    setMobileShowDetail(false);
                  }
                });
              }}
              selectedContact={selectedContact}
              readOnly={Boolean(
                selectedContact &&
                readOnlyBooks.has(selectedContact.addressbook_id),
              )}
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
                const nextDraft = draftFromRecent(recent);
                setEditing(true);
                setEditingContact(null);
                setDraft(nextDraft);
                setInitialDraft(nextDraft);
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
                  const res = await mergeContacts(body);
                  setSelectedDuplicateIndex(0);
                  if (res?.held_for_review) {
                    setNotice(t("people.batch_held_for_review"));
                  }
                }, t("webmail_next.contacts_merged"));
              }}
              onDismissDuplicate={handleDismissDuplicate}
              onExportSingleVcf={(c) => {
                const safeName =
                  c.display_name?.trim().replace(/[^a-zA-Z0-9._-]+/g, "_") ||
                  `contact-${c.id}`;
                downloadVcfFile([c], `${safeName}.vcf`);
              }}
              onBackMobile={() => setMobileShowDetail(false)}
            />
          </div>
        </div>

        <ContactsImportDialog
          isOpen={importOpen}
          groups={groups}
          onClose={() => setImportOpen(false)}
          onCommitted={async (targetGroupId, result) => {
            if (targetGroupId && targetGroupId > 0 && result?.names?.length) {
              try {
                const nameSet = new Set(
                  result.names.map((n) => n.trim().toLowerCase()),
                );
                const latest = await peopleContacts(0);
                const matchedIds = (latest?.contacts ?? [])
                  .filter((c) =>
                    nameSet.has((c.display_name || "").trim().toLowerCase()),
                  )
                  .map((c) => c.id);
                if (matchedIds.length > 0) {
                  await bulkPeopleContacts({
                    action: "add_group",
                    contact_ids: matchedIds,
                    group_id: targetGroupId,
                  });
                }
              } catch {
                // Best-effort group assignment after import
              }
            }
            await invalidateContactsCaches(queryClient);
            setNotice(t("people.import_complete"));
          }}
        />

        <ConfirmDialog
          open={batchDeleteConfirmSource !== null}
          onOpenChange={(open) => {
            if (!open) setBatchDeleteConfirmSource(null);
          }}
          title={t("people.batch_confirm_title")}
          description={t("people.batch_confirm_desc", {
            source: batchDeleteConfirmSource ?? "",
          })}
          confirmLabel={t("people.batch_confirm_action")}
          destructive
          onConfirm={() => {
            setBatchDeleteConfirmSource(null);
            void handleBulkDelete(true);
          }}
        />

        <ConfirmDialog
          open={pendingNavAction !== null}
          onOpenChange={(open) => {
            if (!open) setPendingNavAction(null);
          }}
          title={t("webmail_next.contacts_unsaved_title")}
          description={t("webmail_next.contacts_unsaved_desc")}
          confirmLabel={t("webmail_next.contacts_unsaved_discard")}
          destructive
          onConfirm={() => {
            const action = pendingNavAction;
            setPendingNavAction(null);
            setEditing(false);
            setEditingContact(null);
            action?.();
          }}
        />
      </section>
    </ContactsAppDataProvider>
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
