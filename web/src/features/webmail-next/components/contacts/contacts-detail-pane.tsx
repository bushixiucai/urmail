import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  Building2,
  Cake,
  Clock,
  Copy,
  Download,
  Edit3,
  EyeOff,
  History,
  ImagePlus,
  Mail,
  MapPin,
  Merge,
  Phone,
  Plus,
  Shield,
  Trash2,
  UserPlus,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import type { CorporateContact } from "@/features/webmail/mailbox-api";
import type {
  ContactDraft,
  DuplicateContactGroup,
  PeopleContact,
  PeopleGroup,
  RecentRecipient,
} from "@/features/webmail/mailbox-people-api";
import { avatarInitial } from "../../lib/avatar-initial";
import { formatH23Date } from "@/lib/format-h23";
import {
  getContactTitle,
  resizeImageToAvatarDataUrl,
  type ContactsViewMode,
} from "./contact-utils";

interface ContactsDetailPaneProps {
  view: ContactsViewMode;
  editing: boolean;
  editingContact: PeopleContact | null;
  draft: ContactDraft;
  onChangeDraft: (updater: (prev: ContactDraft) => ContactDraft) => void;
  onSubmitDraft: (e: React.FormEvent) => Promise<void>;
  onCancelEdit: () => void;
  selectedContact: PeopleContact | null;
  readOnly?: boolean;
  selectedCorp: CorporateContact | null;
  selectedRecent: RecentRecipient | null;
  recentRecipients: RecentRecipient[];
  duplicateGroups: DuplicateContactGroup[];
  selectedDuplicateIndex: number | null;
  groups: PeopleGroup[];
  busy: boolean;
  onStartEdit: (contact: PeopleContact) => void;
  onDeleteContact: (contact: PeopleContact) => Promise<void>;
  onComposeTo: (address: string) => void;
  onViewCorrespondence?: (email: string) => void;
  onSelectGroupFilter: (groupId: number) => void;
  onAddRecentToContacts: (recent: RecentRecipient) => void;
  onRemoveRecent: (id: number) => Promise<void>;
  onSaveCopyFromCorporate: (corp: CorporateContact) => Promise<void>;
  onMergeDuplicates: (body: {
    primary_id: number;
    secondary_ids: number[];
    field_overrides?: Partial<ContactDraft>;
  }) => Promise<void>;
  onDismissDuplicate?: (group: DuplicateContactGroup) => void;
  onExportSingleVcf?: (contact: PeopleContact) => void;
  onBackMobile?: () => void;
}

export function ContactsDetailPane({
  view,
  editing,
  editingContact,
  draft,
  onChangeDraft,
  onSubmitDraft,
  onCancelEdit,
  selectedContact,
  readOnly = false,
  selectedCorp,
  selectedRecent,
  recentRecipients,
  duplicateGroups,
  selectedDuplicateIndex,
  groups,
  busy,
  onStartEdit,
  onDeleteContact,
  onComposeTo,
  onViewCorrespondence,
  onSelectGroupFilter,
  onAddRecentToContacts,
  onRemoveRecent,
  onSaveCopyFromCorporate,
  onMergeDuplicates,
  onDismissDuplicate,
  onExportSingleVcf,
  onBackMobile,
}: ContactsDetailPaneProps) {
  const { t } = useTranslation();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [avatarError, setAvatarError] = useState<string | null>(null);
  const [primaryMergeId, setPrimaryMergeId] = useState<number | null>(null);
  const [secondaryMergeIds, setSecondaryMergeIds] = useState<Set<number>>(
    new Set(),
  );
  const [fieldSourceOverrides, setFieldSourceOverrides] = useState<
    Partial<
      Record<
        | "display_name"
        | "given_name"
        | "family_name"
        | "organization"
        | "department"
        | "job_title"
        | "birthday"
        | "note",
        number
      >
    >
  >({});

  const formatFieldLabel = (label?: string): string => {
    const normalized = label?.trim().toLowerCase();
    if (normalized === "work") return t("webmail_next.contacts_label_work");
    if (normalized === "home") return t("webmail_next.contacts_label_home");
    if (normalized === "mobile") return t("webmail_next.contacts_label_mobile");
    if (normalized === "other") return t("webmail_next.contacts_label_other");
    return label || "";
  };

  const copyText = (value: string) => {
    void navigator.clipboard?.writeText(value);
    toast.success(t("webmail_next.contacts_copied"));
  };

  useEffect(() => {
    setConfirmDelete(false);
    setAvatarError(null);
  }, [selectedContact?.id, editing, editingContact?.id, view]);

  const activeDuplicateCluster = useMemo(() => {
    if (view !== "duplicates" || duplicateGroups.length === 0) return null;
    const idx =
      selectedDuplicateIndex != null && duplicateGroups[selectedDuplicateIndex]
        ? selectedDuplicateIndex
        : 0;
    return duplicateGroups[idx];
  }, [view, duplicateGroups, selectedDuplicateIndex]);

  useEffect(() => {
    if (
      !activeDuplicateCluster ||
      (activeDuplicateCluster.contacts ?? []).length === 0
    ) {
      setPrimaryMergeId(null);
      setSecondaryMergeIds(new Set());
      setFieldSourceOverrides({});
      return;
    }
    const clusterContacts = activeDuplicateCluster.contacts ?? [];
    const firstId = clusterContacts[0].id;
    setPrimaryMergeId(firstId);
    setSecondaryMergeIds(new Set(clusterContacts.slice(1).map((c) => c.id)));
    setFieldSourceOverrides({});
  }, [activeDuplicateCluster]);

  const handleAvatarFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const input = e.currentTarget;
    const file = input.files?.[0];
    if (!file) return;
    setAvatarError(null);
    try {
      const dataUrl = await resizeImageToAvatarDataUrl(file);
      onChangeDraft((prev) => ({ ...prev, photo: dataUrl }));
    } catch {
      setAvatarError(t("state.error"));
    } finally {
      input.value = "";
    }
  };

  const renderMobileBack = () =>
    onBackMobile ? (
      <Button
        type="button"
        variant="ghost"
        size="sm"
        onClick={onBackMobile}
        className="md:hidden mb-3 h-auto p-0 gap-1.5 text-xs font-normal text-[var(--um-ink-secondary)] hover:bg-transparent hover:text-[var(--um-ink)]"
      >
        <ArrowLeft className="w-3.5 h-3.5" />
        <span>{t("webmail_next.back_to_list")}</span>
      </Button>
    ) : null;

  // 1. Edit / Create Personal Contact Form
  if (editing) {
    return (
      <section
        data-testid="contacts-edit-pane"
        className="flex-1 h-full overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6"
      >
        {renderMobileBack()}
        <form
          data-testid="contact-edit-form"
          onSubmit={(e) => void onSubmitDraft(e)}
          className="max-w-2xl mx-auto space-y-5 text-xs rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 sm:p-6"
        >
          <div className="flex items-center justify-between border-b border-[var(--um-border)] pb-3">
            <h2 className="text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
              {editingContact
                ? t("people.edit_contact")
                : t("webmail_next.contacts_add")}
            </h2>
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="btn-cancel-contact-edit"
                onClick={onCancelEdit}
                className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] text-xs text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)]"
              >
                {t("action.cancel")}
              </Button>
              <Button
                type="submit"
                size="sm"
                data-testid="btn-save-contact"
                disabled={busy}
                className="h-8 px-3.5 rounded-lg shadow-none bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium"
              >
                {t("action.save")}
              </Button>
            </div>
          </div>

          {/* Avatar Upload */}
          <div className="flex items-center gap-4">
            {draft.photo ? (
              <img
                src={draft.photo}
                alt={draft.display_name || t("webmail_next.contacts_photo")}
                data-testid="contact-avatar-preview"
                className="w-16 h-16 rounded-full object-cover border border-[var(--um-border)] shrink-0"
              />
            ) : (
              <div className="w-16 h-16 rounded-full bg-[var(--um-ink)] text-[var(--um-ground)] font-semibold text-lg flex items-center justify-center shrink-0">
                {avatarInitial(draft.display_name, draft.emails?.[0]?.address)}
              </div>
            )}
            <div className="space-y-1.5">
              <div className="font-medium text-[var(--um-ink-emphasis)]">
                {t("webmail_next.contacts_photo")}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <label className="px-2.5 py-1 rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] hover:bg-[var(--um-surface-muted)] cursor-pointer inline-flex items-center gap-1.5 text-[var(--um-ink)]">
                  <ImagePlus className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_photo_upload")}</span>
                  <input
                    data-testid="input-contact-photo"
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif"
                    onChange={(e) => void handleAvatarFile(e)}
                    className="sr-only"
                  />
                </label>
                {draft.photo && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid="btn-clear-contact-photo"
                    onClick={() =>
                      onChangeDraft((prev) => ({ ...prev, photo: "" }))
                    }
                    className="h-auto px-2.5 py-1 border-[var(--um-border)] text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)]"
                  >
                    {t("webmail_next.contacts_photo_clear")}
                  </Button>
                )}
              </div>
              {avatarError && (
                <p className="text-[11px] text-[var(--um-danger-text)]">
                  {avatarError}
                </p>
              )}
            </div>
          </div>

          {/* Core Identity */}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="sm:col-span-2">
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_display_name")}
              </label>
              <Input
                data-testid="input-contact-display-name"
                type="text"
                value={draft.display_name}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    display_name: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("people.given_name")}
              </label>
              <Input
                data-testid="input-contact-given-name"
                type="text"
                value={draft.given_name}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    given_name: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("people.family_name")}
              </label>
              <Input
                data-testid="input-contact-family-name"
                type="text"
                value={draft.family_name}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    family_name: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_org")}
              </label>
              <Input
                data-testid="input-contact-org"
                type="text"
                value={draft.organization || ""}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    organization: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_dept")}
              </label>
              <Input
                data-testid="input-contact-dept"
                type="text"
                value={draft.department || ""}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    department: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_job_title")}
              </label>
              <Input
                data-testid="input-contact-job-title"
                type="text"
                value={draft.job_title || ""}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    job_title: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
            <div>
              <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
                {t("webmail_next.contacts_birthday")}
              </label>
              <Input
                data-testid="input-contact-birthday"
                type="date"
                value={draft.birthday || ""}
                onChange={(e) =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    birthday: e.target.value,
                  }))
                }
                className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
              />
            </div>
          </div>

          {/* Dynamic Multi-Row Emails */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="font-semibold text-[var(--um-ink)]">
                {t("webmail_next.contacts_emails")}
              </span>
              <Button
                type="button"
                variant="link"
                size="sm"
                data-testid="btn-add-email-row"
                onClick={() =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    emails: [...prev.emails, { address: "", label: "work" }],
                  }))
                }
                className="h-auto p-0 gap-1 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] underline-offset-4 hover:underline"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{t("webmail_next.contacts_add_email")}</span>
              </Button>
            </div>
            {draft.emails.map((item, idx) => (
              <div key={idx} className="flex items-center gap-2">
                <Select
                  value={item.label || "work"}
                  onValueChange={(val) =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      emails: prev.emails.map((em, i) =>
                        i === idx ? { ...em, label: val } : em,
                      ),
                    }))
                  }
                >
                  <SelectTrigger className="h-8 w-24 shrink-0 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="work">
                      {t("webmail_next.contacts_label_work")}
                    </SelectItem>
                    <SelectItem value="home">
                      {t("webmail_next.contacts_label_home")}
                    </SelectItem>
                    <SelectItem value="other">
                      {t("webmail_next.contacts_label_other")}
                    </SelectItem>
                  </SelectContent>
                </Select>
                <Input
                  data-testid={`input-contact-email-${idx}`}
                  type="email"
                  value={item.address}
                  placeholder={t("contacts.email_placeholder")}
                  onChange={(e) =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      emails: prev.emails.map((em, i) =>
                        i === idx ? { ...em, address: e.target.value } : em,
                      ),
                    }))
                  }
                  className="flex-1 h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                />
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={t("action.delete")}
                  onClick={() =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      emails: prev.emails.filter((_, i) => i !== idx),
                    }))
                  }
                  className="h-7 w-7 p-1.5 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)]"
                >
                  <X className="w-3.5 h-3.5" />
                </Button>
              </div>
            ))}
          </div>

          {/* Dynamic Multi-Row Phones */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="font-semibold text-[var(--um-ink)]">
                {t("webmail_next.contacts_phones")}
              </span>
              <Button
                type="button"
                variant="link"
                size="sm"
                data-testid="btn-add-phone-row"
                onClick={() =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    phones: [...prev.phones, { number: "", label: "mobile" }],
                  }))
                }
                className="h-auto p-0 gap-1 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] underline-offset-4 hover:underline"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{t("webmail_next.contacts_add_phone")}</span>
              </Button>
            </div>
            {draft.phones.map((item, idx) => (
              <div key={idx} className="flex items-center gap-2">
                <Select
                  value={item.label || "mobile"}
                  onValueChange={(val) =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      phones: prev.phones.map((ph, i) =>
                        i === idx ? { ...ph, label: val } : ph,
                      ),
                    }))
                  }
                >
                  <SelectTrigger className="h-8 w-24 shrink-0 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="mobile">
                      {t("webmail_next.contacts_label_mobile")}
                    </SelectItem>
                    <SelectItem value="work">
                      {t("webmail_next.contacts_label_work")}
                    </SelectItem>
                    <SelectItem value="home">
                      {t("webmail_next.contacts_label_home")}
                    </SelectItem>
                    <SelectItem value="other">
                      {t("webmail_next.contacts_label_other")}
                    </SelectItem>
                  </SelectContent>
                </Select>
                <Input
                  data-testid={`input-contact-phone-${idx}`}
                  type="tel"
                  value={item.number}
                  onChange={(e) =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      phones: prev.phones.map((ph, i) =>
                        i === idx ? { ...ph, number: e.target.value } : ph,
                      ),
                    }))
                  }
                  className="flex-1 h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                />
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={t("action.delete")}
                  onClick={() =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      phones: prev.phones.filter((_, i) => i !== idx),
                    }))
                  }
                  className="h-7 w-7 p-1.5 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)]"
                >
                  <X className="w-3.5 h-3.5" />
                </Button>
              </div>
            ))}
          </div>

          {/* Dynamic Multi-Row Addresses */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="font-semibold text-[var(--um-ink)]">
                {t("webmail_next.contacts_addresses")}
              </span>
              <Button
                type="button"
                variant="link"
                size="sm"
                data-testid="btn-add-address-row"
                onClick={() =>
                  onChangeDraft((prev) => ({
                    ...prev,
                    addresses: [
                      ...(prev.addresses || []),
                      {
                        street: "",
                        city: "",
                        region: "",
                        postal_code: "",
                        country: "",
                        label: "work",
                      },
                    ],
                  }))
                }
                className="h-auto p-0 gap-1 text-xs font-normal text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] underline-offset-4 hover:underline"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{t("webmail_next.contacts_add_address")}</span>
              </Button>
            </div>
            {(draft.addresses || []).map((addr, idx) => (
              <div
                key={idx}
                className="p-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] space-y-2"
              >
                <div className="flex items-center justify-between gap-2">
                  <Select
                    value={addr.label || "work"}
                    onValueChange={(val) =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).map((a, i) =>
                          i === idx ? { ...a, label: val } : a,
                        ),
                      }))
                    }
                  >
                    <SelectTrigger className="h-7 w-24 px-2 text-xs border-[var(--um-border-strong)] bg-[var(--um-surface)] text-[var(--um-ink)]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="work">
                        {t("webmail_next.contacts_label_work")}
                      </SelectItem>
                      <SelectItem value="home">
                        {t("webmail_next.contacts_label_home")}
                      </SelectItem>
                      <SelectItem value="other">
                        {t("webmail_next.contacts_label_other")}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    aria-label={t("action.delete")}
                    onClick={() =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).filter(
                          (_, i) => i !== idx,
                        ),
                      }))
                    }
                    className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)]"
                  >
                    <X className="w-3.5 h-3.5" />
                  </Button>
                </div>
                <Input
                  type="text"
                  placeholder={t("webmail_next.contacts_street")}
                  value={addr.street || ""}
                  onChange={(e) =>
                    onChangeDraft((prev) => ({
                      ...prev,
                      addresses: (prev.addresses || []).map((a, i) =>
                        i === idx ? { ...a, street: e.target.value } : a,
                      ),
                    }))
                  }
                  className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                />
                <div className="grid grid-cols-2 gap-2">
                  <Input
                    type="text"
                    placeholder={t("webmail_next.contacts_city")}
                    value={addr.city || ""}
                    onChange={(e) =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).map((a, i) =>
                          i === idx ? { ...a, city: e.target.value } : a,
                        ),
                      }))
                    }
                    className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                  />
                  <Input
                    type="text"
                    placeholder={t("webmail_next.contacts_region")}
                    value={addr.region || ""}
                    onChange={(e) =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).map((a, i) =>
                          i === idx ? { ...a, region: e.target.value } : a,
                        ),
                      }))
                    }
                    className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                  />
                  <Input
                    type="text"
                    placeholder={t("webmail_next.contacts_postal_code")}
                    value={addr.postal_code || ""}
                    onChange={(e) =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).map((a, i) =>
                          i === idx ? { ...a, postal_code: e.target.value } : a,
                        ),
                      }))
                    }
                    className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                  />
                  <Input
                    type="text"
                    placeholder={t("webmail_next.contacts_country")}
                    value={addr.country || ""}
                    onChange={(e) =>
                      onChangeDraft((prev) => ({
                        ...prev,
                        addresses: (prev.addresses || []).map((a, i) =>
                          i === idx ? { ...a, country: e.target.value } : a,
                        ),
                      }))
                    }
                    className="h-8 px-2.5 text-xs border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
                  />
                </div>
              </div>
            ))}
          </div>

          {/* Group Memberships */}
          {groups.length > 0 && (
            <div className="space-y-2">
              <div className="font-semibold text-[var(--um-ink)]">
                {t("webmail_next.contacts_groups")}
              </div>
              <div className="flex flex-wrap gap-2">
                {groups.map((g) => {
                  const checked = (draft.group_ids || []).includes(g.id);
                  return (
                    <label
                      key={g.id}
                      className={`px-2.5 py-1 rounded-full border text-xs cursor-pointer flex items-center gap-1.5 ${
                        checked
                          ? "border-[var(--um-ink)] bg-[var(--um-nav-active)] text-[var(--um-ink)] font-medium"
                          : "border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink-secondary)]"
                      }`}
                    >
                      <Checkbox
                        checked={checked}
                        onCheckedChange={(nextChecked) => {
                          const on = nextChecked === true;
                          onChangeDraft((prev) => {
                            const current = prev.group_ids || [];
                            return {
                              ...prev,
                              group_ids: on
                                ? [...current, g.id]
                                : current.filter((id) => id !== g.id),
                            };
                          });
                        }}
                        className="h-3.5 w-3.5"
                      />
                      <span>{g.name}</span>
                    </label>
                  );
                })}
              </div>
            </div>
          )}

          {/* Note */}
          <div>
            <label className="block font-medium text-[var(--um-ink-secondary)] mb-1">
              {t("people.note")}
            </label>
            <textarea
              data-testid="input-contact-note"
              rows={3}
              value={draft.note}
              onChange={(e) =>
                onChangeDraft((prev) => ({ ...prev, note: e.target.value }))
              }
              className="w-full p-2.5 rounded-md border border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[var(--um-ink)] rounded-lg shadow-none"
            />
          </div>
        </form>
      </section>
    );
  }

  // 2. Duplicates Merge View
  if (view === "duplicates") {
    if (!activeDuplicateCluster) {
      return (
        <section
          data-testid="contacts-detail-pane"
          className="flex-1 h-full flex flex-col items-center justify-center p-6 text-center bg-[var(--um-ground)] text-xs text-[var(--um-ink-secondary)]"
        >
          {renderMobileBack()}
          <Merge className="w-8 h-8 mb-2 opacity-40" />
          <p>{t("webmail_next.contacts_duplicates_empty")}</p>
        </section>
      );
    }

    const reasonKey =
      activeDuplicateCluster.reason === "email"
        ? "webmail_next.contacts_dup_reason_email"
        : activeDuplicateCluster.reason === "phone"
          ? "webmail_next.contacts_dup_reason_phone"
          : "webmail_next.contacts_dup_reason_name";

    const secondaryIdsList = Array.from(secondaryMergeIds).filter(
      (id) => id !== primaryMergeId,
    );

    const clusterContacts = activeDuplicateCluster.contacts ?? [];
    const includedContacts = clusterContacts.filter(
      (c) => c.id === primaryMergeId || secondaryMergeIds.has(c.id),
    );
    const primaryContact =
      clusterContacts.find((c) => c.id === primaryMergeId) ??
      clusterContacts[0];

    const mergeFields: {
      key: keyof typeof fieldSourceOverrides;
      label: string;
    }[] = [
      { key: "display_name", label: t("webmail_next.contacts_display_name") },
      { key: "organization", label: t("webmail_next.contacts_org") },
      { key: "department", label: t("webmail_next.contacts_dept") },
      { key: "job_title", label: t("webmail_next.contacts_job_title") },
      { key: "birthday", label: t("webmail_next.contacts_birthday") },
      { key: "note", label: t("people.note") },
    ];

    const getFieldVal = (
      c: PeopleContact,
      key: keyof typeof fieldSourceOverrides,
    ): string => (c[key] || "").trim();

    const resolveMergedField = (
      key: keyof typeof fieldSourceOverrides,
    ): string => {
      const overrideId = fieldSourceOverrides[key];
      if (overrideId != null) {
        const chosen = includedContacts.find((c) => c.id === overrideId);
        if (chosen) return getFieldVal(chosen, key);
      }
      if (primaryContact) {
        const primaryVal = getFieldVal(primaryContact, key);
        if (primaryVal) return primaryVal;
      }
      for (const c of includedContacts) {
        const v = getFieldVal(c, key);
        if (v) return v;
      }
      return "";
    };

    const mergedEmails = Array.from(
      new Map(
        includedContacts
          .flatMap((c) => c.emails || [])
          .filter((e) => e.address?.trim())
          .map((e) => [e.address.trim().toLowerCase(), e]),
      ).values(),
    );

    const mergedPhones = Array.from(
      new Map(
        includedContacts
          .flatMap((c) => c.phones || [])
          .filter((p) => p.number?.trim())
          .map((p) => [p.number.trim(), p]),
      ).values(),
    );

    const buildFieldOverrides = (): Partial<ContactDraft> | undefined => {
      const overrides: Partial<ContactDraft> = {};
      for (const [k, sourceId] of Object.entries(fieldSourceOverrides)) {
        const fieldKey = k as keyof typeof fieldSourceOverrides;
        if (sourceId == null || sourceId === primaryMergeId) continue;
        const chosen = includedContacts.find((c) => c.id === sourceId);
        if (chosen) {
          overrides[fieldKey] = getFieldVal(chosen, fieldKey);
        }
      }
      return Object.keys(overrides).length > 0 ? overrides : undefined;
    };

    return (
      <section
        data-testid="contacts-duplicates-pane"
        className="flex-1 h-full overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6 space-y-5 text-xs"
      >
        {renderMobileBack()}
        <div className="max-w-3xl mx-auto space-y-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 sm:p-6">
          <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--um-border)] pb-3">
            <div>
              <h2 className="text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                {t("webmail_next.contacts_merge")}
              </h2>
              <p className="text-xs text-[var(--um-ink-secondary)] mt-0.5">
                {t("webmail_next.contacts_duplicates_desc", {
                  reason: t(reasonKey),
                  key: activeDuplicateCluster.key,
                })}
              </p>
            </div>
            <div className="flex items-center gap-2">
              {onDismissDuplicate && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="btn-dismiss-duplicate"
                  disabled={busy}
                  onClick={() => onDismissDuplicate(activeDuplicateCluster)}
                  className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] hover:bg-[var(--um-row-hover)] text-xs text-[var(--um-ink-secondary)] gap-1.5"
                >
                  <EyeOff className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_duplicate_dismiss")}</span>
                </Button>
              )}
              <Button
                type="button"
                size="sm"
                data-testid="btn-merge-duplicates"
                disabled={
                  busy || !primaryMergeId || secondaryIdsList.length === 0
                }
                onClick={() => {
                  if (!primaryMergeId || secondaryIdsList.length === 0) return;
                  const fieldOverrides = buildFieldOverrides();
                  void onMergeDuplicates({
                    primary_id: primaryMergeId,
                    secondary_ids: secondaryIdsList,
                    ...(fieldOverrides
                      ? { field_overrides: fieldOverrides }
                      : {}),
                  });
                }}
                className="h-8 px-3.5 rounded-lg shadow-none rounded-lg shadow-none bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium gap-1.5"
              >
                <Merge className="w-3.5 h-3.5" />
                <span>{t("webmail_next.contacts_merge")}</span>
              </Button>
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            {(activeDuplicateCluster.contacts ?? []).map((c) => {
              const isPrimary = primaryMergeId === c.id;
              const isIncludedSecondary =
                !isPrimary && secondaryMergeIds.has(c.id);
              const title = getContactTitle(c, t("contacts.unnamed"));
              return (
                <div
                  key={c.id}
                  data-testid={`duplicate-card-${c.id}`}
                  className={`p-4 rounded-xl border space-y-2.5 ${
                    isPrimary
                      ? "border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
                      : "border-[var(--um-border)] bg-[var(--um-surface-subtle)]"
                  }`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="font-semibold text-sm text-[var(--um-ink)] truncate">
                        {title}
                      </div>
                      {(c.organization || c.job_title) && (
                        <div className="text-[11px] text-[var(--um-ink-secondary)] truncate">
                          {[c.organization, c.job_title]
                            .filter(Boolean)
                            .join(" · ")}
                        </div>
                      )}
                    </div>
                  </div>

                  <div className="space-y-1 text-[11px] text-[var(--um-ink-secondary)]">
                    {(c.emails || []).map((e, i) => (
                      <div key={i} className="truncate font-mono">
                        {e.address}
                      </div>
                    ))}
                    {(c.phones || []).map((p, i) => (
                      <div key={i} className="truncate font-mono">
                        {p.number}
                      </div>
                    ))}
                    {c.note && (
                      <div className="line-clamp-2 text-[var(--um-ink-muted)]">
                        {c.note}
                      </div>
                    )}
                  </div>

                  <div className="pt-2 border-t border-[var(--um-border)] flex items-center justify-between gap-2">
                    <label className="inline-flex items-center gap-1.5 cursor-pointer font-medium text-[var(--um-ink)]">
                      <input
                        type="radio"
                        name="duplicate-primary"
                        data-testid={`radio-merge-primary-${c.id}`}
                        checked={isPrimary}
                        onChange={() => {
                          setPrimaryMergeId(c.id);
                          setSecondaryMergeIds((prev) => {
                            const next = new Set(prev);
                            next.delete(c.id);
                            for (const other of activeDuplicateCluster.contacts) {
                              if (other.id !== c.id) next.add(other.id);
                            }
                            return next;
                          });
                        }}
                      />
                      <span>{t("webmail_next.contacts_merge_primary")}</span>
                    </label>
                    {!isPrimary && (
                      <label className="inline-flex items-center gap-1.5 cursor-pointer text-[var(--um-ink-secondary)]">
                        <Checkbox
                          checked={isIncludedSecondary}
                          onCheckedChange={(checked) => {
                            const on = checked === true;
                            setSecondaryMergeIds((prev) => {
                              const next = new Set(prev);
                              if (on) next.add(c.id);
                              else next.delete(c.id);
                              return next;
                            });
                          }}
                        />
                        <span>{t("webmail_next.contacts_merge")}</span>
                      </label>
                    )}
                  </div>
                </div>
              );
            })}
          </div>

          {/* Per-field Conflict Resolution & Merged Preview */}
          {includedContacts.length >= 2 && (
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-3 pt-2">
              <div
                data-testid="duplicate-field-picker"
                className="p-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface-subtle)] space-y-3"
              >
                <div className="font-semibold text-[var(--um-ink)]">
                  {t("webmail_next.contacts_merge_fields")}
                </div>
                {mergeFields.map(({ key, label }) => {
                  const options = includedContacts
                    .map((c) => ({
                      id: c.id,
                      value: getFieldVal(c, key),
                    }))
                    .filter((o) => o.value.length > 0);
                  const uniqueValues = new Set(options.map((o) => o.value));
                  if (uniqueValues.size <= 1) return null;
                  const activeSourceId =
                    fieldSourceOverrides[key] ??
                    (primaryContact && getFieldVal(primaryContact, key)
                      ? primaryContact.id
                      : options[0]?.id);
                  return (
                    <div key={key} className="space-y-1">
                      <div className="text-[11px] font-medium text-[var(--um-ink-secondary)]">
                        {label}
                      </div>
                      <div className="space-y-1">
                        {options.map((opt) => (
                          <label
                            key={opt.id}
                            className="flex items-center gap-2 cursor-pointer text-[11px] text-[var(--um-ink)]"
                          >
                            <input
                              type="radio"
                              name={`merge-field-${key}`}
                              data-testid={`merge-field-${key}-${opt.id}`}
                              checked={activeSourceId === opt.id}
                              onChange={() =>
                                setFieldSourceOverrides((prev) => ({
                                  ...prev,
                                  [key]: opt.id,
                                }))
                              }
                            />
                            <span className="truncate">{opt.value}</span>
                          </label>
                        ))}
                      </div>
                    </div>
                  );
                })}
              </div>

              <div
                data-testid="duplicate-merge-preview"
                className="p-4 rounded-xl border border-[var(--um-border-strong)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] space-y-2.5"
              >
                <div className="font-semibold text-[var(--um-ink)]">
                  {t("webmail_next.contacts_merge_preview")}
                </div>
                <div className="text-sm font-semibold text-[var(--um-ink)]">
                  {resolveMergedField("display_name") || t("contacts.unnamed")}
                </div>
                {(resolveMergedField("organization") ||
                  resolveMergedField("department") ||
                  resolveMergedField("job_title")) && (
                  <div className="text-[11px] text-[var(--um-ink-secondary)]">
                    {[
                      resolveMergedField("organization"),
                      resolveMergedField("department"),
                      resolveMergedField("job_title"),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </div>
                )}
                {mergedEmails.length > 0 && (
                  <div className="space-y-0.5 text-[11px] font-mono text-[var(--um-ink-secondary)]">
                    {mergedEmails.map((em, i) => (
                      <div key={i} className="truncate">
                        {em.address}
                      </div>
                    ))}
                  </div>
                )}
                {mergedPhones.length > 0 && (
                  <div className="space-y-0.5 text-[11px] font-mono text-[var(--um-ink-secondary)]">
                    {mergedPhones.map((ph, i) => (
                      <div key={i} className="truncate">
                        {ph.number}
                      </div>
                    ))}
                  </div>
                )}
                {resolveMergedField("note") && (
                  <div className="text-[11px] text-[var(--um-ink-muted)] line-clamp-2">
                    {resolveMergedField("note")}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      </section>
    );
  }

  // 3. Recent Recipients View
  if (view === "recent") {
    const items = selectedRecent ? [selectedRecent] : recentRecipients;
    return (
      <section
        data-testid="contacts-recent-pane"
        className="flex-1 h-full overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6 text-xs"
      >
        {renderMobileBack()}
        <div className="max-w-2xl mx-auto space-y-3 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 sm:p-6">
          <h2 className="text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)] border-b border-[var(--um-border)] pb-3">
            {t("webmail_next.contacts_recent")}
          </h2>
          {items.length === 0 ? (
            <p className="py-8 text-center text-[var(--um-ink-secondary)]">
              {t("webmail_next.contacts_recent_empty")}
            </p>
          ) : (
            <div>
              {items.map((r) => (
                <div
                  key={r.id}
                  data-testid={`recent-detail-${r.id}`}
                  className="py-3 border-b border-[var(--um-border)] last:border-b-0 flex flex-col sm:flex-row sm:items-center justify-between gap-3"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <div className="w-10 h-10 rounded-full bg-[var(--um-ink)] text-[var(--um-ground)] font-semibold text-sm flex items-center justify-center shrink-0">
                      {avatarInitial(r.display_name, r.email)}
                    </div>
                    <div className="min-w-0">
                      <div className="text-sm font-semibold text-[var(--um-ink)] truncate">
                        {r.display_name || r.email}
                      </div>
                      <div className="text-xs text-[var(--um-ink-secondary)] truncate font-mono">
                        {r.email}
                      </div>
                      <div className="text-[11px] text-[var(--um-ink-muted)] flex items-center gap-2 mt-0.5 tabular-nums">
                        <span className="inline-flex items-center gap-1">
                          <Clock className="w-3 h-3" />
                          {formatH23Date(r.last_used_at)}
                        </span>
                        <span>· ×{r.use_count}</span>
                      </div>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                    <Button
                      type="button"
                      size="sm"
                      data-testid={`btn-recent-add-${r.id}`}
                      onClick={() => onAddRecentToContacts(r)}
                      className="h-auto px-2.5 py-1.5 rounded-lg shadow-none bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium gap-1"
                    >
                      <UserPlus className="w-3.5 h-3.5" />
                      <span>{t("webmail_next.add_contact")}</span>
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid={`btn-recent-compose-${r.id}`}
                      onClick={() => onComposeTo(r.email)}
                      className="h-auto px-2.5 py-1.5 border-[var(--um-border-strong)] bg-[var(--um-surface)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1"
                    >
                      <Mail className="w-3.5 h-3.5" />
                      <span>{t("webmail_next.contacts_compose")}</span>
                    </Button>
                    <Button
                      type="button"
                      size="icon"
                      variant="outline"
                      data-testid={`btn-recent-remove-${r.id}`}
                      disabled={busy}
                      onClick={() => void onRemoveRecent(r.id)}
                      title={t("webmail_next.contacts_recent_remove")}
                      aria-label={t("webmail_next.contacts_recent_remove")}
                      className="h-7 w-7 p-1.5 border-[var(--um-border)] text-[var(--um-ink-secondary)] hover:text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)]"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </section>
    );
  }

  // 4. Corporate Directory Contact Read-Only View
  if (view === "corporate" && selectedCorp) {
    const primaryEmail = selectedCorp.emails?.[0]?.address || "";
    return (
      <section
        data-testid="contacts-detail-pane"
        className="flex-1 h-full overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6 text-xs"
      >
        {renderMobileBack()}
        <div className="max-w-2xl mx-auto space-y-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 sm:p-6">
          <div className="p-2.5 rounded-lg border border-[var(--um-border)] bg-[var(--um-ground)] text-[var(--um-ink-secondary)] flex items-center gap-2">
            <Shield className="w-4 h-4 shrink-0" />
            <span>{t("webmail_next.contacts_dir_readonly")}</span>
          </div>

          <div className="flex flex-col gap-4 pb-4">
            <div className="flex items-center gap-3.5 min-w-0">
              <div className="w-14 h-14 rounded-full bg-[var(--um-ink)] text-[var(--um-ground)] font-semibold text-lg flex items-center justify-center shrink-0">
                {avatarInitial(selectedCorp.display_name, primaryEmail)}
              </div>
              <div className="min-w-0">
                <h2 className="text-[20px] font-semibold leading-tight tracking-[-0.02em] text-[var(--um-ink)] truncate">
                  {selectedCorp.display_name || primaryEmail}
                </h2>
                {(selectedCorp.organization ||
                  selectedCorp.department ||
                  selectedCorp.job_title) && (
                  <p className="text-xs text-[var(--um-ink-secondary)] truncate">
                    {[
                      selectedCorp.organization,
                      selectedCorp.department,
                      selectedCorp.job_title,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </p>
                )}
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {primaryEmail && (
                <Button
                  type="button"
                  size="sm"
                  data-testid="btn-corp-compose"
                  onClick={() => onComposeTo(primaryEmail)}
                  className="h-8 px-3 rounded-lg shadow-none rounded-lg shadow-none bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium gap-1.5"
                >
                  <Mail className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_compose")}</span>
                </Button>
              )}
              {primaryEmail && onViewCorrespondence && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-corp-correspondence"
                  onClick={() => onViewCorrespondence(primaryEmail)}
                  className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1.5"
                >
                  <History className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_view_correspondence")}</span>
                </Button>
              )}
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-corp-save-copy"
                disabled={busy}
                onClick={() => void onSaveCopyFromCorporate(selectedCorp)}
                className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-ground)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1.5"
              >
                <UserPlus className="w-3.5 h-3.5" />
                <span>{t("contacts.save_btn")}</span>
              </Button>
            </div>
          </div>

          <div className="border-t border-[var(--um-border)]">
            {(selectedCorp.emails || []).map((em, idx) => (
              <div
                key={idx}
                className="flex items-center justify-between gap-2 py-2.5 border-b border-[var(--um-border)] last:border-b-0"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <Mail className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0" />
                  <button
                    type="button"
                    onClick={() => onComposeTo(em.address)}
                    className="text-[var(--um-ink)] underline-offset-4 hover:underline truncate"
                  >
                    {em.address}
                  </button>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                  {em.type && (
                    <span className="text-[11px] text-[var(--um-ink-muted)]">
                      {formatFieldLabel(em.type)}
                    </span>
                  )}
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    onClick={() => copyText(em.address)}
                    aria-label={t("action.copy")}
                    title={t("action.copy")}
                    className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                  >
                    <Copy className="w-3.5 h-3.5" />
                  </Button>
                </div>
              </div>
            ))}
            {(selectedCorp.phones || []).map((ph, idx) => (
              <div
                key={idx}
                className="flex items-center justify-between gap-2 py-2.5 border-b border-[var(--um-border)] last:border-b-0"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <Phone className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0" />
                  <a
                    href={`tel:${ph.number}`}
                    className="text-[var(--um-ink)] underline-offset-4 hover:underline truncate"
                  >
                    {ph.number}
                  </a>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                  {ph.type && (
                    <span className="text-[11px] text-[var(--um-ink-muted)]">
                      {formatFieldLabel(ph.type)}
                    </span>
                  )}
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    onClick={() => copyText(ph.number)}
                    aria-label={t("action.copy")}
                    title={t("action.copy")}
                    className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                  >
                    <Copy className="w-3.5 h-3.5" />
                  </Button>
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>
    );
  }

  // 5. Personal Contact Read-Only Detail View
  if (selectedContact) {
    const title = getContactTitle(selectedContact, t("contacts.unnamed"));
    const primaryEmail = selectedContact.emails?.[0]?.address || "";
    const orgLine = [
      selectedContact.organization,
      selectedContact.department,
      selectedContact.job_title,
    ]
      .filter(Boolean)
      .join(" · ");
    const contactGroups = groups.filter((g) =>
      selectedContact.group_ids?.includes(g.id),
    );

    return (
      <section
        data-testid="contacts-detail-pane"
        className="flex-1 h-full overflow-y-auto bg-[var(--um-ground)] p-3 sm:p-6 text-xs"
      >
        {renderMobileBack()}
        <div className="max-w-2xl mx-auto space-y-4 rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)] p-5 sm:p-6">
          {/* Header */}
          <div className="flex flex-col gap-4 pb-4">
            <div className="flex items-center gap-4 min-w-0">
              {selectedContact.photo ? (
                <img
                  src={selectedContact.photo}
                  alt={title}
                  className="w-16 h-16 rounded-full object-cover border border-[var(--um-border)] shrink-0"
                />
              ) : (
                <div className="w-16 h-16 rounded-full bg-[var(--um-ink)] text-[var(--um-ground)] font-semibold text-xl flex items-center justify-center shrink-0">
                  {avatarInitial(selectedContact.display_name, primaryEmail)}
                </div>
              )}
              <div className="min-w-0 space-y-1">
                <h2 className="text-[20px] font-semibold leading-tight tracking-[-0.02em] text-[var(--um-ink)] truncate">
                  {title}
                </h2>
                {readOnly && (
                  <p className="text-xs text-[var(--um-ink-muted)]">
                    {t("workspace.dav.read_only")}
                  </p>
                )}
                {orgLine && (
                  <p className="text-xs text-[var(--um-ink-secondary)] flex items-center gap-1.5 truncate">
                    <Building2 className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">{orgLine}</span>
                  </p>
                )}
                {contactGroups.length > 0 && (
                  <div className="flex flex-wrap gap-1.5 pt-1">
                    {contactGroups.map((g) => (
                      <Button
                        key={g.id}
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => onSelectGroupFilter(g.id)}
                        className="h-auto px-2 py-0.5 rounded-md text-[11px] font-normal bg-[var(--um-surface-muted)] border-transparent shadow-none text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
                      >
                        {g.name}
                      </Button>
                    ))}
                  </div>
                )}
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-1.5 shrink-0">
              {primaryEmail && (
                <Button
                  type="button"
                  size="sm"
                  data-testid="btn-detail-compose"
                  onClick={() => onComposeTo(primaryEmail)}
                  className="h-8 px-3 rounded-lg shadow-none rounded-lg shadow-none bg-primary hover:bg-primary/90 text-primary-foreground text-xs font-medium gap-1.5"
                >
                  <Mail className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_compose")}</span>
                </Button>
              )}
              {primaryEmail && onViewCorrespondence && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-detail-correspondence"
                  onClick={() => onViewCorrespondence(primaryEmail)}
                  className="h-8 px-3 border-[var(--um-border-strong)] bg-[var(--um-surface)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1.5"
                >
                  <History className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_view_correspondence")}</span>
                </Button>
              )}
              {onExportSingleVcf && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="btn-detail-export-vcf"
                  onClick={() => onExportSingleVcf(selectedContact)}
                  className="h-8 px-2.5 border-[var(--um-border-strong)] bg-[var(--um-surface)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1"
                >
                  <Download className="w-3.5 h-3.5" />
                  <span>{t("webmail_next.contacts_export_vcf_short")}</span>
                </Button>
              )}
              {!readOnly && (
                <WorkspaceUIActions
                  point="contacts.actions"
                  context={{
                    contact_id: String(selectedContact.id),
                    email: primaryEmail,
                    display_name: selectedContact.display_name,
                  }}
                  buttonClassName="h-8 rounded-lg px-2.5 text-xs font-medium"
                />
              )}
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-detail-edit"
                hidden={readOnly}
                onClick={() => onStartEdit(selectedContact)}
                className="h-8 px-2.5 border-[var(--um-border-strong)] bg-[var(--um-surface)] rounded-lg shadow-none hover:bg-[var(--um-surface-muted)] text-xs font-medium text-[var(--um-ink)] gap-1"
              >
                <Edit3 className="w-3.5 h-3.5" />
                <span>{t("action.edit")}</span>
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="btn-detail-delete"
                hidden={readOnly}
                onClick={() => setConfirmDelete(true)}
                className="h-8 px-2.5 border-[var(--um-danger-border)] text-xs font-normal text-[var(--um-danger-text)] hover:bg-[var(--um-danger-fill-soft)] hover:text-[var(--um-danger-text)] gap-1"
              >
                <Trash2 className="w-3.5 h-3.5" />
                <span>{t("action.delete")}</span>
              </Button>
            </div>
          </div>

          {!readOnly && confirmDelete && (
            <div
              data-testid="confirm-delete-contact-box"
              className="p-3 rounded-lg border border-[var(--um-danger-border)] bg-[var(--um-danger-fill-soft)] space-y-2"
            >
              <div className="font-semibold text-[var(--um-danger-text)]">
                {t("people.delete_contact")}
              </div>
              <p className="text-[var(--um-danger-text)]">
                {t("people.delete_contact_help")}
              </p>
              <div className="flex justify-end gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => setConfirmDelete(false)}
                  className="h-auto px-2.5 py-1 text-xs font-normal text-[var(--um-ink-secondary)] hover:bg-[var(--um-surface)]"
                >
                  {t("action.cancel")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="destructive"
                  data-testid="btn-confirm-delete-contact"
                  disabled={busy}
                  onClick={async () => {
                    await onDeleteContact(selectedContact);
                    setConfirmDelete(false);
                  }}
                  className="h-auto px-2.5 py-1 text-xs font-semibold"
                >
                  {t("action.confirm")}
                </Button>
              </div>
            </div>
          )}

          <WorkspaceUIActions
            point="contacts.card"
            display="panel"
            context={{
              contact_id: String(selectedContact.id),
              email: primaryEmail,
              display_name: selectedContact.display_name,
            }}
          />

          {/* Emails */}
          {(selectedContact.emails?.length ?? 0) > 0 && (
            <div className="border-t border-[var(--um-border)]">
              {selectedContact.emails.map((em, idx) => (
                <div
                  key={idx}
                  className="flex items-center justify-between gap-2 py-2.5 border-b border-[var(--um-border)] last:border-b-0"
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <Mail className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0" />
                    <a
                      href={`mailto:${em.address}`}
                      onClick={(e) => {
                        e.preventDefault();
                        onComposeTo(em.address);
                      }}
                      className="text-[var(--um-ink)] underline-offset-4 hover:underline truncate"
                    >
                      {em.address}
                    </a>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    {em.label && (
                      <span className="text-[11px] text-[var(--um-ink-muted)]">
                        {formatFieldLabel(em.label)}
                      </span>
                    )}
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      data-testid={`btn-copy-email-${idx}`}
                      onClick={() => copyText(em.address)}
                      aria-label={t("action.copy")}
                      title={t("action.copy")}
                      className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                    >
                      <Copy className="w-3.5 h-3.5" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}

          {/* Phones */}
          {(selectedContact.phones?.length ?? 0) > 0 && (
            <div className="border-t border-[var(--um-border)]">
              {selectedContact.phones.map((ph, idx) => (
                <div
                  key={idx}
                  className="flex items-center justify-between gap-2 py-2.5 border-b border-[var(--um-border)] last:border-b-0"
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <Phone className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0" />
                    <a
                      href={`tel:${ph.number}`}
                      className="text-[var(--um-ink)] underline-offset-4 hover:underline truncate"
                    >
                      {ph.number}
                    </a>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    {ph.label && (
                      <span className="text-[11px] text-[var(--um-ink-muted)]">
                        {formatFieldLabel(ph.label)}
                      </span>
                    )}
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      data-testid={`btn-copy-phone-${idx}`}
                      onClick={() => copyText(ph.number)}
                      aria-label={t("action.copy")}
                      title={t("action.copy")}
                      className="h-6 w-6 p-1 text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)] hover:bg-[var(--um-row-hover)]"
                    >
                      <Copy className="w-3.5 h-3.5" />
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}

          {/* Addresses */}
          {(selectedContact.addresses?.length ?? 0) > 0 && (
            <div className="border-t border-[var(--um-border)]">
              {(selectedContact.addresses || []).map((addr, idx) => {
                const formatted = [
                  addr.street,
                  addr.city,
                  addr.region,
                  addr.postal_code,
                  addr.country,
                ]
                  .filter(Boolean)
                  .join(", ");
                if (!formatted) return null;
                return (
                  <div
                    key={idx}
                    className="flex items-start justify-between gap-2 py-2.5 border-b border-[var(--um-border)] last:border-b-0"
                  >
                    <div className="flex items-start gap-2 min-w-0">
                      <MapPin className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0 mt-0.5" />
                      <span className="text-[var(--um-ink)] break-words">
                        {formatted}
                      </span>
                    </div>
                    {addr.label && (
                      <span className="text-[11px] text-[var(--um-ink-muted)] shrink-0">
                        {formatFieldLabel(addr.label)}
                      </span>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {/* Birthday */}
          {selectedContact.birthday && (
            <div className="flex items-center gap-2 py-2.5 border-t border-[var(--um-border)]">
              <Cake className="w-3.5 h-3.5 text-[var(--um-ink-secondary)] shrink-0" />
              <span className="text-[var(--um-ink-secondary)]">
                {t("webmail_next.contacts_birthday")}:
              </span>
              <span className="text-[var(--um-ink)] tabular-nums">
                {selectedContact.birthday}
              </span>
            </div>
          )}

          {/* Note */}
          {selectedContact.note && (
            <div className="pt-3 border-t border-[var(--um-border)] space-y-1">
              <div className="font-semibold text-[var(--um-ink-secondary)]">
                {t("people.note")}
              </div>
              <p className="text-[var(--um-ink)] whitespace-pre-wrap leading-relaxed">
                {selectedContact.note}
              </p>
            </div>
          )}
        </div>
      </section>
    );
  }

  // 6. Empty State
  return (
    <section
      data-testid="contacts-detail-pane"
      className="flex-1 h-full flex flex-col items-center justify-center p-6 text-center bg-[var(--um-ground)] text-xs text-[var(--um-ink-secondary)]"
    >
      {renderMobileBack()}
      <p data-testid="contacts-empty-detail">
        {t("webmail_next.contacts_select_prompt")}
      </p>
    </section>
  );
}
