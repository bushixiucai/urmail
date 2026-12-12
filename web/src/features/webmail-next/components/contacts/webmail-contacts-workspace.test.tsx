import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WebmailContactsWorkspace } from "./webmail-contacts-workspace";
import { WebmailRecipientChips } from "../webmail-recipient-chips";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as peopleApi from "@/features/webmail/mailbox-people-api";
import { ApiRequestError } from "@/lib/api/client";

const i18n = vi.hoisted(() => ({ t: vi.fn() }));

// Keys are returned verbatim. The spy lets a test check the values a message
// was given without depending on the catalogue wording.
i18n.t.mockImplementation((k: string) => k);
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: i18n.t }),
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    listCorporateContacts: vi.fn(),
    searchCorporateContacts: vi.fn(),
  };
});

vi.mock("@/features/webmail/mailbox-people-api", async (importOriginal) => {
  const actual = await importOriginal<typeof peopleApi>();
  return {
    ...actual,
    peopleContacts: vi.fn(),
    savePeopleContact: vi.fn(),
    deletePeopleContact: vi.fn(),
    bulkPeopleContacts: vi.fn(),
    peopleGroups: vi.fn(),
    createPeopleGroup: vi.fn(),
    renamePeopleGroup: vi.fn(),
    deletePeopleGroup: vi.fn(),
    recentRecipients: vi.fn(),
    deleteRecentRecipient: vi.fn(),
    contactDuplicates: vi.fn(),
    mergeContacts: vi.fn(),
    downloadPeopleFile: vi.fn(),
    previewPeopleImport: vi.fn(),
    commitPeopleImport: vi.fn(),
  };
});

const baseContacts: peopleApi.PeopleContact[] = [
  {
    id: 1,
    addressbook_id: 10,
    version: 2,
    display_name: "Alice Zhang",
    given_name: "Alice",
    family_name: "Zhang",
    organization: "Acme Corp",
    department: "Platform",
    job_title: "Staff Engineer",
    emails: [
      { address: "alice@acme.test", label: "work" },
      { address: "alice.personal@home.test", label: "home" },
    ],
    phones: [{ number: "+15550101", label: "mobile" }],
    addresses: [
      {
        street: "100 Main St",
        city: "San Francisco",
        region: "CA",
        postal_code: "94105",
        country: "US",
        label: "work",
      },
    ],
    birthday: "1990-05-10",
    note: "VIP contact",
    group_ids: [101],
  },
  {
    id: 2,
    addressbook_id: 10,
    version: 1,
    display_name: "Bob Lee",
    given_name: "Bob",
    family_name: "Lee",
    emails: [{ address: "bob@acme.test", label: "work" }],
    phones: [],
    note: "",
    group_ids: [],
  },
];

const baseGroups: peopleApi.PeopleGroup[] = [
  { id: 101, addressbook_id: 10, name: "Engineering", count: 1 },
];

function renderWorkspace(
  props: Partial<React.ComponentProps<typeof WebmailContactsWorkspace>> = {},
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const onBackToMail = props.onBackToMail ?? vi.fn();
  const onComposeTo = props.onComposeTo ?? vi.fn();
  const result = render(
    <QueryClientProvider client={client}>
      <WebmailContactsWorkspace
        onBackToMail={onBackToMail}
        onComposeTo={onComposeTo}
        onComposeMany={props.onComposeMany}
        onViewCorrespondence={props.onViewCorrespondence}
      />
    </QueryClientProvider>,
  );
  return { ...result, client, onBackToMail, onComposeTo };
}

describe("WebmailContactsWorkspace", () => {
  beforeEach(() => {
    vi.mocked(mailboxApi.listCorporateContacts).mockResolvedValue({
      enabled: false,
      contacts: [],
    });
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [],
    });
    vi.mocked(peopleApi.peopleContacts).mockResolvedValue({
      contacts: baseContacts,
      next_cursor: 0,
    });
    vi.mocked(peopleApi.peopleGroups).mockResolvedValue({
      groups: baseGroups,
    });
    vi.mocked(peopleApi.recentRecipients).mockResolvedValue({
      recipients: [
        {
          id: 501,
          email: "carol@partner.test",
          display_name: "Carol Partner",
          use_count: 4,
          last_used_at: "2026-12-01T10:00:00Z",
          created_at: "2026-11-01T10:00:00Z",
        },
      ],
    });
    vi.mocked(peopleApi.contactDuplicates).mockResolvedValue({
      groups: [],
    });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders 3-pane layout, hides corporate directory when disabled, and displays contact details", async () => {
    const onComposeTo = vi.fn();
    const onViewCorrespondence = vi.fn();
    renderWorkspace({ onComposeTo, onViewCorrespondence });

    await waitFor(() => {
      expect(screen.getByTestId("contact-row-1")).toBeTruthy();
      expect(screen.getByTestId("contact-row-2")).toBeTruthy();
    });

    expect(screen.queryByTestId("sidebar-view-corporate")).toBeNull();
    expect(screen.getByTestId("contacts-az-rail")).toBeTruthy();

    fireEvent.click(screen.getByTestId("contact-row-1"));

    await waitFor(() => {
      expect(screen.getByText("VIP contact")).toBeTruthy();
      expect(screen.getByText("alice.personal@home.test")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("btn-detail-compose"));
    expect(onComposeTo).toHaveBeenCalledWith("alice@acme.test");

    fireEvent.click(screen.getByTestId("btn-detail-correspondence"));
    expect(onViewCorrespondence).toHaveBeenCalledWith("alice@acme.test");
  });

  it("performs debounced server-side search and supports creating/editing/deleting contacts", async () => {
    vi.mocked(peopleApi.savePeopleContact).mockResolvedValue({
      ...baseContacts[0],
      id: 3,
      version: 1,
      display_name: "Dana White",
      emails: [{ address: "dana@acme.test", label: "work" }],
    });
    vi.mocked(peopleApi.deletePeopleContact).mockResolvedValue({});

    renderWorkspace();

    await waitFor(() => {
      expect(screen.getByTestId("contact-row-1")).toBeTruthy();
    });

    // Server-side debounced search
    const search = screen.getByTestId("contacts-search-input");
    fireEvent.change(search, { target: { value: "alice" } });

    await waitFor(
      () => {
        expect(peopleApi.peopleContacts).toHaveBeenCalledWith(
          0,
          expect.any(AbortSignal),
          { q: "alice", group_id: undefined },
        );
      },
      { timeout: 1500 },
    );

    // Create new contact
    fireEvent.click(screen.getByTestId("btn-new-contact"));
    fireEvent.change(screen.getByTestId("input-contact-display-name"), {
      target: { value: "Dana White" },
    });
    fireEvent.change(screen.getByTestId("input-contact-email-0"), {
      target: { value: "dana@acme.test" },
    });
    fireEvent.submit(screen.getByTestId("contact-edit-form"));

    await waitFor(() => {
      expect(peopleApi.savePeopleContact).toHaveBeenCalledWith(
        expect.objectContaining({
          display_name: "Dana White",
          emails: [{ address: "dana@acme.test", label: "work" }],
        }),
        undefined,
      );
    });

    // Delete contact with confirmation
    fireEvent.click(screen.getByTestId("contact-row-2"));
    fireEvent.click(screen.getByTestId("btn-detail-delete"));
    fireEvent.click(screen.getByTestId("btn-confirm-delete-contact"));

    await waitFor(() => {
      expect(peopleApi.deletePeopleContact).toHaveBeenCalledWith(
        baseContacts[1],
      );
    });
  });

  it("supports multi-select bulk compose, group assignment, and confirmed bulk delete", async () => {
    const onComposeMany = vi.fn();
    vi.mocked(peopleApi.bulkPeopleContacts).mockResolvedValue({
      ok: true,
      affected: 2,
    });

    renderWorkspace({ onComposeMany });

    await waitFor(() => {
      expect(screen.getByTestId("contacts-select-all")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("contacts-select-all"));
    expect(screen.getByTestId("contacts-bulk-bar")).toBeTruthy();

    fireEvent.click(screen.getByTestId("btn-bulk-compose"));
    expect(onComposeMany).toHaveBeenCalledWith([
      "alice@acme.test",
      "bob@acme.test",
    ]);

    fireEvent.change(screen.getByTestId("bulk-group-select"), {
      target: { value: "101" },
    });
    fireEvent.click(screen.getByTestId("btn-bulk-add-group"));

    await waitFor(() => {
      expect(peopleApi.bulkPeopleContacts).toHaveBeenCalledWith({
        action: "add_group",
        contact_ids: [1, 2],
        group_id: 101,
      });
    });

    fireEvent.click(screen.getByTestId("contact-checkbox-1"));
    fireEvent.click(screen.getByTestId("btn-bulk-delete"));
    fireEvent.click(screen.getByTestId("btn-confirm-bulk-delete"));

    await waitFor(() => {
      expect(peopleApi.bulkPeopleContacts).toHaveBeenCalledWith({
        action: "delete",
        contact_ids: [1],
        versions: { "1": 2 },
      });
    });
  });

  it("asks the member to confirm a bulk delete that syncs to an external address book", async () => {
    vi.mocked(peopleApi.bulkPeopleContacts)
      .mockRejectedValueOnce(
        new ApiRequestError(428, {
          error: {
            code: "SYNC_CONFIRM_REQUIRED",
            message: "error.SYNC_CONFIRM_REQUIRED",
            params: { source: "Work CardDAV" },
          },
        }),
      )
      .mockResolvedValueOnce({ ok: true, affected: 1, held_for_review: true });

    renderWorkspace();

    await waitFor(() => {
      expect(screen.getByTestId("contact-checkbox-1")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("contact-checkbox-1"));
    fireEvent.click(screen.getByTestId("btn-bulk-delete"));
    fireEvent.click(screen.getByTestId("btn-confirm-bulk-delete"));

    // First attempt carries no batch confirmation.
    await waitFor(() => {
      expect(peopleApi.bulkPeopleContacts).toHaveBeenCalledWith({
        action: "delete",
        contact_ids: [1],
        versions: { "1": 2 },
      });
    });

    // The gate's answer becomes a confirmation dialog that names the source.
    await waitFor(() => {
      expect(screen.getByText("people.batch_confirm_title")).toBeTruthy();
    });
    expect(i18n.t).toHaveBeenCalledWith(
      "people.batch_confirm_desc",
      expect.objectContaining({ source: "Work CardDAV" }),
    );

    fireEvent.click(screen.getByText("people.batch_confirm_action"));

    // The retry carries the member's confirmation, and a held batch is announced.
    await waitFor(() => {
      expect(peopleApi.bulkPeopleContacts).toHaveBeenLastCalledWith(
        { action: "delete", contact_ids: [1], versions: { "1": 2 } },
        { batchConfirmed: true },
      );
    });
    await waitFor(() => {
      expect(screen.getByText("people.batch_held_for_review")).toBeTruthy();
    });
  });

  it("manages groups, recent recipients, duplicates merge, corporate directory, and import/export", async () => {
    vi.mocked(mailboxApi.listCorporateContacts).mockResolvedValue({
      enabled: true,
      contacts: [
        {
          id: 901,
          display_name: "Eve Director",
          organization: "Acme Corp",
          department: "Ops",
          job_title: "VP Ops",
          emails: [{ address: "eve@acme.test", primary: true }],
          phones: [],
        },
      ],
    });
    vi.mocked(peopleApi.contactDuplicates).mockResolvedValue({
      groups: [
        {
          reason: "email",
          key: "alice@acme.test",
          contacts: [
            baseContacts[0],
            { ...baseContacts[0], id: 9, version: 1 },
          ],
        },
      ],
    });
    vi.mocked(peopleApi.createPeopleGroup).mockResolvedValue({
      id: 102,
      addressbook_id: 10,
      name: "Vendors",
      count: 0,
    });
    vi.mocked(peopleApi.renamePeopleGroup).mockResolvedValue({
      id: 101,
      addressbook_id: 10,
      name: "Platform Eng",
      count: 1,
    });
    vi.mocked(peopleApi.deletePeopleGroup).mockResolvedValue({});
    vi.mocked(peopleApi.deleteRecentRecipient).mockResolvedValue({
      deleted: true,
    });
    vi.mocked(peopleApi.mergeContacts).mockResolvedValue({
      contact: baseContacts[0],
      merged_count: 1,
    });
    vi.mocked(peopleApi.savePeopleContact).mockResolvedValue({
      ...baseContacts[0],
      id: 77,
    });
    vi.mocked(peopleApi.previewPeopleImport).mockResolvedValue({
      digest: "d1",
      valid: 1,
      added: 1,
      skipped: 0,
      errors: [],
      committed: false,
    });
    vi.mocked(peopleApi.commitPeopleImport).mockResolvedValue({
      digest: "d1",
      valid: 1,
      added: 1,
      skipped: 0,
      errors: [],
      committed: true,
    });

    const { client } = renderWorkspace();
    const invalidateSpy = vi.spyOn(client, "invalidateQueries");

    // Corporate Directory shown when enabled === true
    await waitFor(() => {
      expect(screen.getByTestId("sidebar-view-corporate")).toBeTruthy();
      expect(screen.getByTestId("duplicates-count-badge")).toBeTruthy();
    });

    // Create, rename, delete group
    fireEvent.click(screen.getByTestId("btn-toggle-create-group"));
    fireEvent.change(screen.getByTestId("input-new-group-name"), {
      target: { value: "Vendors" },
    });
    fireEvent.submit(screen.getByTestId("create-group-form"));
    await waitFor(() => {
      expect(peopleApi.createPeopleGroup).toHaveBeenCalledWith("Vendors");
    });

    fireEvent.click(screen.getByTestId("btn-rename-group-101"));
    fireEvent.change(screen.getByTestId("input-rename-group-101"), {
      target: { value: "Platform Eng" },
    });
    fireEvent.click(screen.getByTestId("btn-save-rename-group-101"));
    await waitFor(() => {
      expect(peopleApi.renamePeopleGroup).toHaveBeenCalledWith(
        101,
        "Platform Eng",
      );
    });

    fireEvent.click(screen.getByTestId("btn-delete-group-101"));
    fireEvent.click(screen.getByTestId("btn-confirm-delete-group-101"));
    await waitFor(() => {
      expect(peopleApi.deletePeopleGroup).toHaveBeenCalledWith(101);
    });

    // Recent Recipients -> Add to Contacts prefills form + Remove
    fireEvent.click(screen.getByTestId("sidebar-view-recent"));
    await waitFor(() => {
      expect(screen.getByTestId("recent-detail-501")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("btn-recent-add-501"));
    expect(
      (screen.getByTestId("input-contact-display-name") as HTMLInputElement)
        .value,
    ).toBe("Carol Partner");
    fireEvent.click(screen.getByTestId("btn-cancel-contact-edit"));
    fireEvent.click(screen.getByTestId("btn-recent-remove-501"));
    await waitFor(() => {
      expect(peopleApi.deleteRecentRecipient).toHaveBeenCalledWith(501);
    });

    // Duplicates merge
    fireEvent.click(screen.getByTestId("sidebar-view-duplicates"));
    await waitFor(() => {
      expect(screen.getByTestId("btn-merge-duplicates")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("btn-merge-duplicates"));
    await waitFor(() => {
      expect(peopleApi.mergeContacts).toHaveBeenCalledWith({
        primary_id: 1,
        secondary_ids: [9],
      });
    });

    // Corporate directory -> Save copy to personal contacts
    fireEvent.click(screen.getByTestId("sidebar-view-corporate"));
    await waitFor(() => {
      expect(screen.getByTestId("corp-row-901")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("corp-row-901"));
    fireEvent.click(screen.getByTestId("btn-corp-save-copy"));
    await waitFor(() => {
      expect(peopleApi.savePeopleContact).toHaveBeenCalledWith(
        expect.objectContaining({
          display_name: "Eve Director",
          emails: [{ address: "eve@acme.test", label: "work" }],
        }),
      );
    });

    // Export .vcf & .csv
    fireEvent.click(screen.getByTestId("btn-contacts-export-vcf"));
    expect(peopleApi.downloadPeopleFile).toHaveBeenCalledWith(
      "/contacts/export.vcf",
      "contacts.vcf",
    );
    fireEvent.click(screen.getByTestId("btn-contacts-export-csv"));
    expect(peopleApi.downloadPeopleFile).toHaveBeenCalledWith(
      "/contacts/export.csv",
      "contacts.csv",
    );

    // Import dialog preview -> commit -> invalidation
    fireEvent.click(screen.getByTestId("btn-contacts-import"));
    const file = new File(["BEGIN:VCARD"], "contacts.vcf");
    Object.defineProperty(file, "text", { value: async () => "BEGIN:VCARD" });
    fireEvent.change(screen.getByTestId("contacts-import-file"), {
      target: { files: [file] },
    });
    await waitFor(() => {
      expect(
        (screen.getByTestId("contacts-import-preview-btn") as HTMLButtonElement)
          .disabled,
      ).toBe(false);
    });
    fireEvent.click(screen.getByTestId("contacts-import-preview-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("contacts-import-preview")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("contacts-import-confirm-checkbox"));
    fireEvent.click(screen.getByTestId("contacts-import-commit-btn"));
    await waitFor(() => {
      expect(peopleApi.commitPeopleImport).toHaveBeenCalled();
      expect(invalidateSpy).toHaveBeenCalledWith({
        queryKey: ["people-contacts"],
      });
      expect(invalidateSpy).toHaveBeenCalledWith({
        queryKey: ["people-groups"],
      });
      expect(invalidateSpy).toHaveBeenCalledWith({
        queryKey: ["contact-duplicates"],
      });
    });
  });

  it("buckets CJK names by pinyin initial, translates labels, guards unsaved edits, and supports keyboard nav + CardDAV", async () => {
    vi.mocked(peopleApi.peopleContacts).mockResolvedValue({
      contacts: [
        ...baseContacts,
        {
          id: 3,
          addressbook_id: 10,
          version: 1,
          display_name: "张伟",
          given_name: "伟",
          family_name: "张",
          emails: [{ address: "zhangwei@acme.test", label: "work" }],
          phones: [{ number: "+8613800138000", label: "mobile" }],
          note: "",
        },
      ],
      next_cursor: 0,
    });

    renderWorkspace();

    await waitFor(() => {
      expect(screen.getByTestId("contact-letter-Z")).toBeTruthy();
      expect(screen.getByTestId("contacts-carddav-card")).toBeTruthy();
    });

    // Keyboard '/' focuses search
    fireEvent.keyDown(window, { key: "/" });
    expect(document.activeElement).toBe(
      screen.getByTestId("contacts-search-input"),
    );
    (document.activeElement as HTMLElement)?.blur();

    // Keyboard 'j' selects first contact, 'e' opens edit form
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => {
      expect(screen.getByTestId("btn-detail-edit")).toBeTruthy();
      expect(
        screen.getAllByText("webmail_next.contacts_label_work").length,
      ).toBeGreaterThan(0);
    });

    fireEvent.keyDown(window, { key: "e" });
    await waitFor(() => {
      expect(screen.getByTestId("contact-edit-form")).toBeTruthy();
      expect(screen.getByText("webmail_next.contacts_emails")).toBeTruthy();
      expect(screen.getByText("webmail_next.contacts_phones")).toBeTruthy();
    });

    // Dirty edit triggers ConfirmDialog when switching contacts
    fireEvent.change(screen.getByTestId("input-contact-display-name"), {
      target: { value: "Alice Modified" },
    });
    fireEvent.click(screen.getByTestId("contact-row-2"));
    await waitFor(() => {
      expect(
        screen.getByText("webmail_next.contacts_unsaved_title"),
      ).toBeTruthy();
    });
    fireEvent.click(screen.getByText("webmail_next.contacts_unsaved_discard"));
    await waitFor(() => {
      expect(screen.getByTestId("contacts-detail-pane").textContent).toContain(
        "bob@acme.test",
      );
    });
  });

  it("supports duplicate merge field overrides, preview, dismiss, and import 1MB validation", async () => {
    vi.mocked(peopleApi.contactDuplicates).mockResolvedValue({
      groups: [
        {
          reason: "email",
          key: "alice@acme.test",
          contacts: [
            baseContacts[0],
            {
              ...baseContacts[0],
              id: 9,
              version: 1,
              display_name: "Alice Z. Alt",
              organization: "Beta Inc",
            },
          ],
        },
      ],
    });
    vi.mocked(peopleApi.mergeContacts).mockResolvedValue({
      contact: baseContacts[0],
      merged_count: 1,
    });

    renderWorkspace();

    await waitFor(() => {
      expect(screen.getByTestId("duplicates-count-badge")).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId("sidebar-view-duplicates"));
    await waitFor(() => {
      expect(screen.getByTestId("duplicate-merge-preview")).toBeTruthy();
    });

    // Pick field override from secondary contact 9
    fireEvent.click(screen.getByTestId("merge-field-organization-9"));
    fireEvent.click(screen.getByTestId("btn-merge-duplicates"));
    await waitFor(() => {
      expect(peopleApi.mergeContacts).toHaveBeenCalledWith({
        primary_id: 1,
        secondary_ids: [9],
        field_overrides: { organization: "Beta Inc" },
      });
    });

    // Dismiss duplicate cluster
    fireEvent.click(screen.getByTestId("btn-dismiss-duplicate"));
    await waitFor(() => {
      expect(screen.queryByTestId("duplicate-merge-preview")).toBeNull();
    });

    // Import 1MB limit check
    fireEvent.click(screen.getByTestId("btn-contacts-import"));
    const bigFile = new File(["x"], "huge.vcf");
    Object.defineProperty(bigFile, "size", { value: 1024 * 1024 + 10 });
    fireEvent.change(screen.getByTestId("contacts-import-file"), {
      target: { files: [bigFile] },
    });
    await waitFor(() => {
      expect(screen.getByTestId("contacts-import-error")).toBeTruthy();
    });
  });
});

describe("WebmailRecipientChips enhancements", () => {
  afterEach(() => {
    cleanup();
  });

  it("commits uncommitted text on blur, flags invalid emails, and splits pasted lists", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <WebmailRecipientChips label="To" recipients={[]} onChange={onChange} />,
    );

    const input = screen.getByTestId("recipient-input");
    fireEvent.change(input, { target: { value: "not-an-email" } });
    fireEvent.blur(input);
    expect(onChange).toHaveBeenCalledWith(["not-an-email"]);

    rerender(
      <WebmailRecipientChips
        label="To"
        recipients={["not-an-email"]}
        onChange={onChange}
      />,
    );
    expect(
      screen
        .getByTestId("recipient-pill-not-an-email")
        .getAttribute("data-invalid"),
    ).toBe("true");

    fireEvent.paste(input, {
      clipboardData: {
        getData: () => 'a@x.com, "Bob" <b@y.com>; c@z.com',
      },
    });
    expect(onChange).toHaveBeenLastCalledWith([
      "not-an-email",
      "a@x.com",
      '"Bob" <b@y.com>',
      "c@z.com",
    ]);
  });
});
