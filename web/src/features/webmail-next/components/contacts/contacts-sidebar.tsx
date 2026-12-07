import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  Building2,
  Check,
  Clock,
  Copy,
  CopyCheck,
  Download,
  FolderPlus,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  Upload,
  Users,
  X,
} from "lucide-react";
import { toast } from "@/components/ui/toast";
import type { PeopleGroup } from "@/features/webmail/mailbox-people-api";
import type { ContactsViewMode } from "./contact-utils";

interface ContactsSidebarProps {
  view: ContactsViewMode;
  selectedGroupId: number | null;
  allCount: number;
  allCountHasMore?: boolean;
  recentCount: number;
  duplicateCount: number;
  corpEnabled: boolean;
  groups: PeopleGroup[];
  busy: boolean;
  onBackToMail: () => void;
  onNewContact: () => void;
  onSelectView: (view: ContactsViewMode, groupId?: number | null) => void;
  onCreateGroup: (name: string) => Promise<void>;
  onRenameGroup: (id: number, name: string) => Promise<void>;
  onDeleteGroup: (id: number) => Promise<void>;
  onExportGroupVcf?: (group: PeopleGroup) => void;
  onExportVcf: () => void;
  onExportCsv: () => void;
  onOpenImport: () => void;
  mobileOpen?: boolean;
  onCloseMobile?: () => void;
  hideBackToMail?: boolean;
}

export function ContactsSidebar({
  view,
  selectedGroupId,
  allCount,
  allCountHasMore = false,
  recentCount,
  duplicateCount,
  corpEnabled,
  groups,
  busy,
  onBackToMail,
  onNewContact,
  onSelectView,
  onCreateGroup,
  onRenameGroup,
  onDeleteGroup,
  onExportGroupVcf,
  onExportVcf,
  onExportCsv,
  onOpenImport,
  mobileOpen = false,
  onCloseMobile,
  hideBackToMail = false,
}: ContactsSidebarProps) {
  const { t } = useTranslation();
  const [creatingGroup, setCreatingGroup] = useState(false);
  const [newGroupName, setNewGroupName] = useState("");
  const [renamingGroupId, setRenamingGroupId] = useState<number | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [confirmDeleteGroupId, setConfirmDeleteGroupId] = useState<
    number | null
  >(null);

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = newGroupName.trim();
    if (!trimmed || busy) return;
    await onCreateGroup(trimmed);
    setNewGroupName("");
    setCreatingGroup(false);
  };

  const handleRenameSubmit = async (e: React.FormEvent, id: number) => {
    e.preventDefault();
    const trimmed = renameValue.trim();
    if (!trimmed || busy) return;
    await onRenameGroup(id, trimmed);
    setRenamingGroupId(null);
    setRenameValue("");
  };

  const navItemClass = (active: boolean) =>
    `w-full px-2.5 py-1.5 rounded-md text-xs flex items-center justify-between gap-2 transition-colors text-left ${
      active
        ? "bg-[var(--vellum-row-selected)] font-semibold text-[var(--vellum-ink)]"
        : "text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)]"
    }`;

  return (
    <aside
      data-testid="contacts-sidebar"
      className={`${
        mobileOpen
          ? "fixed inset-y-0 left-0 z-40 flex shadow-xl"
          : "hidden md:flex"
      } w-[220px] shrink-0 flex-col border-r border-[var(--vellum-border)] bg-[var(--vellum-ground)] overflow-y-auto`}
    >
      <div className="p-3 space-y-2 border-b border-[var(--vellum-border)]">
        {(!hideBackToMail || (mobileOpen && onCloseMobile)) && (
          <div className="flex items-center justify-between gap-1">
            {!hideBackToMail && (
              <button
                type="button"
                data-testid="btn-contacts-back-to-mail"
                onClick={onBackToMail}
                className="px-2 py-1 rounded-md text-xs font-medium text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1.5"
              >
                <ArrowLeft className="w-3.5 h-3.5" />
                <span>{t("people.back_to_mail")}</span>
              </button>
            )}
            {mobileOpen && onCloseMobile && (
              <button
                type="button"
                onClick={onCloseMobile}
                aria-label={t("action.close")}
                className="md:hidden p-1 rounded text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] ml-auto"
              >
                <X className="w-4 h-4" />
              </button>
            )}
          </div>
        )}

        <button
          type="button"
          data-testid="btn-new-contact"
          onClick={() => {
            onNewContact();
            onCloseMobile?.();
          }}
          className="w-full h-8 px-3 rounded-md bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] text-[var(--vellum-cta-foreground)] text-xs font-semibold flex items-center justify-center gap-1.5 shadow-xs transition-colors"
        >
          <Plus className="w-3.5 h-3.5" />
          <span>{t("webmail_next.contacts_add")}</span>
        </button>
      </div>

      {/* Views */}
      <nav className="p-2 space-y-0.5" aria-label={t("contacts.title")}>
        <button
          type="button"
          data-testid="sidebar-view-all"
          onClick={() => {
            onSelectView("all", null);
            onCloseMobile?.();
          }}
          className={navItemClass(view === "all")}
        >
          <span className="flex items-center gap-2 min-w-0">
            <Users className="w-3.5 h-3.5 shrink-0" />
            <span className="truncate">{t("people.all_contacts")}</span>
          </span>
          <span
            data-testid="sidebar-all-count"
            className="text-[11px] tabular-nums text-[var(--vellum-ink-muted)]"
          >
            {allCount}
            {allCountHasMore ? "+" : ""}
          </span>
        </button>

        <button
          type="button"
          data-testid="sidebar-view-recent"
          onClick={() => {
            onSelectView("recent", null);
            onCloseMobile?.();
          }}
          className={navItemClass(view === "recent")}
        >
          <span className="flex items-center gap-2 min-w-0">
            <Clock className="w-3.5 h-3.5 shrink-0" />
            <span className="truncate">
              {t("webmail_next.contacts_recent")}
            </span>
          </span>
          <span className="text-[11px] tabular-nums text-[var(--vellum-ink-muted)]">
            {recentCount}
          </span>
        </button>

        <button
          type="button"
          data-testid="sidebar-view-duplicates"
          onClick={() => {
            onSelectView("duplicates", null);
            onCloseMobile?.();
          }}
          className={navItemClass(view === "duplicates")}
        >
          <span className="flex items-center gap-2 min-w-0">
            <CopyCheck className="w-3.5 h-3.5 shrink-0" />
            <span className="truncate">
              {t("webmail_next.contacts_duplicates")}
            </span>
          </span>
          {duplicateCount > 0 && (
            <span
              data-testid="duplicates-count-badge"
              className="px-1.5 py-0.5 rounded-full text-[10px] font-semibold tabular-nums bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)] border border-[var(--vellum-warning-border)]"
            >
              {duplicateCount}
            </span>
          )}
        </button>

        {corpEnabled && (
          <button
            type="button"
            data-testid="sidebar-view-corporate"
            onClick={() => {
              onSelectView("corporate", null);
              onCloseMobile?.();
            }}
            className={navItemClass(view === "corporate")}
          >
            <span className="flex items-center gap-2 min-w-0">
              <Building2 className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">
                {t("webmail_next.contacts_corporate")}
              </span>
            </span>
          </button>
        )}
      </nav>

      {/* Groups */}
      <div className="px-2 py-2 border-t border-[var(--vellum-border)] space-y-1.5">
        <div className="px-1 flex items-center justify-between">
          <span className="text-[11px] font-semibold uppercase tracking-wide text-[var(--vellum-ink-muted)]">
            {t("webmail_next.contacts_groups")}
          </span>
          <button
            type="button"
            data-testid="btn-toggle-create-group"
            onClick={() => setCreatingGroup((prev) => !prev)}
            title={t("people.create_group")}
            aria-label={t("people.create_group")}
            className="p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
          >
            <FolderPlus className="w-3.5 h-3.5" />
          </button>
        </div>

        {creatingGroup && (
          <form
            onSubmit={handleCreateSubmit}
            data-testid="create-group-form"
            className="px-1 space-y-1.5"
          >
            <input
              data-testid="input-new-group-name"
              type="text"
              value={newGroupName}
              onChange={(e) => setNewGroupName(e.target.value)}
              placeholder={t("people.group_name")}
              autoFocus
              className="w-full h-7 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)]"
            />
            <div className="flex items-center justify-end gap-1">
              <button
                type="button"
                onClick={() => {
                  setCreatingGroup(false);
                  setNewGroupName("");
                }}
                className="px-2 py-0.5 text-[11px] text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] rounded"
              >
                {t("action.cancel")}
              </button>
              <button
                type="submit"
                data-testid="btn-submit-create-group"
                disabled={busy || !newGroupName.trim()}
                className="px-2 py-0.5 text-[11px] font-semibold rounded bg-[var(--vellum-cta)] text-[var(--vellum-cta-foreground)] disabled:opacity-50"
              >
                {t("action.create")}
              </button>
            </div>
          </form>
        )}

        <div className="space-y-0.5">
          {groups.map((group) => {
            const isActive = view === "group" && selectedGroupId === group.id;
            const isRenaming = renamingGroupId === group.id;
            const isConfirmingDelete = confirmDeleteGroupId === group.id;

            if (isRenaming) {
              return (
                <form
                  key={group.id}
                  onSubmit={(e) => void handleRenameSubmit(e, group.id)}
                  className="px-1 py-1 flex items-center gap-1"
                >
                  <input
                    data-testid={`input-rename-group-${group.id}`}
                    type="text"
                    value={renameValue}
                    onChange={(e) => setRenameValue(e.target.value)}
                    aria-label={t("webmail_next.contacts_group_rename")}
                    autoFocus
                    className="flex-1 min-w-0 h-7 px-2 text-xs rounded border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-[var(--vellum-ink)]"
                  />
                  <button
                    type="submit"
                    data-testid={`btn-save-rename-group-${group.id}`}
                    aria-label={t("action.save")}
                    className="p-1 rounded text-[var(--vellum-success-text)] hover:bg-[var(--vellum-success-fill)]"
                  >
                    <Check className="w-3.5 h-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => setRenamingGroupId(null)}
                    aria-label={t("action.cancel")}
                    className="p-1 rounded text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                </form>
              );
            }

            if (isConfirmingDelete) {
              return (
                <div
                  key={group.id}
                  data-testid={`confirm-delete-group-${group.id}`}
                  className="mx-1 p-2 rounded-md border border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill-soft)] text-[11px] space-y-1.5"
                >
                  <div className="font-medium text-[var(--vellum-danger-text)] truncate">
                    {group.name}
                  </div>
                  <div className="flex items-center justify-end gap-1">
                    <button
                      type="button"
                      onClick={() => setConfirmDeleteGroupId(null)}
                      className="px-1.5 py-0.5 rounded text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-surface)]"
                    >
                      {t("action.cancel")}
                    </button>
                    <button
                      type="button"
                      data-testid={`btn-confirm-delete-group-${group.id}`}
                      disabled={busy}
                      onClick={async () => {
                        await onDeleteGroup(group.id);
                        setConfirmDeleteGroupId(null);
                      }}
                      className="px-1.5 py-0.5 rounded bg-[var(--vellum-danger-strong)] text-white font-semibold"
                    >
                      {t("action.delete")}
                    </button>
                  </div>
                </div>
              );
            }

            return (
              <div
                key={group.id}
                className={`group flex items-center gap-1 rounded-md pr-1 ${
                  isActive
                    ? "bg-[var(--vellum-row-selected)]"
                    : "hover:bg-[var(--vellum-row-hover)]"
                }`}
              >
                <button
                  type="button"
                  data-testid={`sidebar-group-${group.id}`}
                  onClick={() => {
                    onSelectView("group", group.id);
                    onCloseMobile?.();
                  }}
                  className={`flex-1 min-w-0 px-2.5 py-1.5 text-xs flex items-center justify-between gap-1 text-left ${
                    isActive
                      ? "font-semibold text-[var(--vellum-ink)]"
                      : "text-[var(--vellum-ink-secondary)] group-hover:text-[var(--vellum-ink)]"
                  }`}
                >
                  <span className="truncate">{group.name}</span>
                  <span className="text-[11px] tabular-nums text-[var(--vellum-ink-muted)] shrink-0">
                    {group.count ?? 0}
                  </span>
                </button>
                {onExportGroupVcf && (
                  <button
                    type="button"
                    data-testid={`btn-export-group-${group.id}`}
                    onClick={() => onExportGroupVcf(group)}
                    title={t("webmail_next.contacts_export_group_vcf")}
                    aria-label={t("webmail_next.contacts_export_group_vcf")}
                    className="opacity-100 md:opacity-0 md:group-hover:opacity-100 focus:opacity-100 p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                  >
                    <Download className="w-3 h-3" />
                  </button>
                )}
                <button
                  type="button"
                  data-testid={`btn-rename-group-${group.id}`}
                  onClick={() => {
                    setConfirmDeleteGroupId(null);
                    setRenamingGroupId(group.id);
                    setRenameValue(group.name);
                  }}
                  title={t("webmail_next.contacts_group_rename")}
                  aria-label={t("webmail_next.contacts_group_rename")}
                  className="opacity-100 md:opacity-0 md:group-hover:opacity-100 focus:opacity-100 p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                >
                  <Pencil className="w-3 h-3" />
                </button>
                <button
                  type="button"
                  data-testid={`btn-delete-group-${group.id}`}
                  onClick={() => {
                    setRenamingGroupId(null);
                    setConfirmDeleteGroupId(group.id);
                  }}
                  title={t("people.delete_group")}
                  aria-label={t("people.delete_group")}
                  className="opacity-100 md:opacity-0 md:group-hover:opacity-100 focus:opacity-100 p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-danger-strong)]"
                >
                  <Trash2 className="w-3 h-3" />
                </button>
              </div>
            );
          })}
        </div>
      </div>

      {/* Import & Export */}
      <div className="mt-auto p-2 border-t border-[var(--vellum-border)] space-y-1">
        <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--vellum-ink-muted)]">
          {t("webmail_next.contacts_import_export")}
        </div>
        <button
          type="button"
          data-testid="btn-contacts-import"
          onClick={onOpenImport}
          className="w-full px-2.5 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] flex items-center gap-2 text-left"
        >
          <Upload className="w-3.5 h-3.5 shrink-0" />
          <span className="truncate">
            {t("webmail_next.contacts_import_btn")}
          </span>
        </button>
        <button
          type="button"
          data-testid="btn-contacts-export-vcf"
          onClick={onExportVcf}
          className="w-full px-2.5 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] flex items-center gap-2 text-left"
        >
          <Download className="w-3.5 h-3.5 shrink-0" />
          <span className="truncate">{t("people.export_contacts")}</span>
        </button>
        <button
          type="button"
          data-testid="btn-contacts-export-csv"
          onClick={onExportCsv}
          className="w-full px-2.5 py-1.5 rounded-md text-xs text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)] hover:text-[var(--vellum-ink)] flex items-center gap-2 text-left"
        >
          <Download className="w-3.5 h-3.5 shrink-0" />
          <span className="truncate">
            {t("webmail_next.contacts_export_csv")}
          </span>
        </button>

        {/* CardDAV Sync URL Card */}
        <div
          data-testid="contacts-carddav-card"
          className="mt-2 p-2 rounded-lg border border-[var(--vellum-border)] bg-[var(--vellum-surface)] space-y-1.5"
        >
          <div className="flex items-center justify-between gap-1">
            <span className="inline-flex items-center gap-1 text-[11px] font-semibold text-[var(--vellum-ink)]">
              <RefreshCw className="w-3 h-3 text-[var(--vellum-ink-secondary)]" />
              <span>{t("webmail_next.contacts_carddav_title")}</span>
            </span>
            <button
              type="button"
              data-testid="btn-copy-carddav-url"
              onClick={() => {
                const origin =
                  typeof window !== "undefined" ? window.location.origin : "";
                const url = `${origin}/api/v1/carddav/`;
                void navigator.clipboard?.writeText(url);
                toast.success(t("webmail_next.contacts_carddav_copied"));
              }}
              aria-label={t("action.copy")}
              title={t("action.copy")}
              className="p-1 rounded text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)]"
            >
              <Copy className="w-3 h-3" />
            </button>
          </div>
          <div className="text-[10px] font-mono text-[var(--vellum-ink-secondary)] truncate select-all">
            {typeof window !== "undefined"
              ? `${window.location.origin}/api/v1/carddav/`
              : "/api/v1/carddav/"}
          </div>
        </div>
      </div>
    </aside>
  );
}
