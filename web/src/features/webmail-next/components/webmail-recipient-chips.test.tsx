import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { describe, it, expect, vi, afterEach } from "vitest";
import { WebmailRecipientChips } from "./webmail-recipient-chips";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import * as peopleApi from "@/features/webmail/mailbox-people-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    searchCorporateContacts: vi.fn(),
  };
});

vi.mock("@/features/webmail/mailbox-people-api", async (importOriginal) => {
  const actual = await importOriginal<typeof peopleApi>();
  return {
    ...actual,
    peopleContacts: vi.fn(),
    recentRecipients: vi.fn(),
    peopleGroups: vi.fn(),
    peopleGroupMembers: vi.fn(),
  };
});

describe("WebmailRecipientChips", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("shows corporate directory autocomplete suggestions and adds recipient on click", async () => {
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [
        {
          id: 10,
          display_name: "Alex Example",
          department: "Engineering",
          job_title: "Frontend Lead",
          emails: [{ address: "alex@example.test", primary: true }],
          phones: [],
        },
      ],
    });

    const onChange = vi.fn();
    render(
      <WebmailRecipientChips label="To" recipients={[]} onChange={onChange} />,
    );

    const input = screen.getByTestId("recipient-input");
    fireEvent.change(input, { target: { value: "tig" } });

    await waitFor(() => {
      expect(
        screen.getByTestId("corporate-autocomplete-dropdown"),
      ).toBeTruthy();
      expect(screen.getByText("Alex Example")).toBeTruthy();
      expect(screen.getByText("alex@example.test")).toBeTruthy();
    });

    const suggestionItem = screen.getByTestId("corporate-suggestion-0");
    fireEvent.click(suggestionItem);

    expect(onChange).toHaveBeenCalledWith(["alex@example.test"]);
  });

  it("selects corporate contact with keyboard navigation ArrowDown and Enter", async () => {
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [
        {
          id: 20,
          display_name: "Alice Developer",
          department: "QA",
          emails: [{ address: "alice@example.test", primary: true }],
          phones: [],
        },
      ],
    });

    const onChange = vi.fn();
    render(
      <WebmailRecipientChips label="To" recipients={[]} onChange={onChange} />,
    );

    const input = screen.getByTestId("recipient-input");
    fireEvent.change(input, { target: { value: "ali" } });

    await waitFor(() => {
      expect(
        screen.getByTestId("corporate-autocomplete-dropdown"),
      ).toBeTruthy();
    });

    // Press ArrowDown to highlight and Enter to select
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "Enter" });

    expect(onChange).toHaveBeenCalledWith(["alice@example.test"]);
  });

  it("includes multi-email personal contacts, recent recipients, contact groups, and dedupes case-insensitively", async () => {
    vi.mocked(peopleApi.peopleContacts).mockResolvedValue({
      contacts: [
        {
          id: 1,
          addressbook_id: 1,
          version: 1,
          display_name: "Sam Multi",
          given_name: "Sam",
          family_name: "Multi",
          emails: [
            { address: "sam@work.test", label: "work" },
            { address: "sam@home.test", label: "home" },
          ],
          phones: [],
          note: "",
        },
      ],
      next_cursor: 0,
    });
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [
        {
          id: 2,
          display_name: "Sam Corp",
          emails: [{ address: "SAM@WORK.TEST" }],
          phones: [],
        },
      ],
    });
    vi.mocked(peopleApi.recentRecipients).mockResolvedValue({
      recipients: [
        {
          id: 9,
          email: "sam.recent@partner.test",
          display_name: "Sam Recent",
          use_count: 3,
          last_used_at: "2026-12-01T00:00:00Z",
          created_at: "2026-11-01T00:00:00Z",
        },
      ],
    });
    vi.mocked(peopleApi.peopleGroups).mockResolvedValue({
      groups: [{ id: 55, addressbook_id: 1, name: "Sam Team", count: 2 }],
    });
    vi.mocked(peopleApi.peopleGroupMembers).mockResolvedValue({
      contacts: [
        {
          id: 10,
          addressbook_id: 1,
          version: 1,
          display_name: "Member One",
          given_name: "Member",
          family_name: "One",
          emails: [{ address: "one@team.test" }],
          phones: [],
          note: "",
        },
        {
          id: 11,
          addressbook_id: 1,
          version: 1,
          display_name: "Existing",
          given_name: "Existing",
          family_name: "User",
          emails: [{ address: "EXISTING@TEAM.TEST" }],
          phones: [],
          note: "",
        },
      ],
    });

    const onChange = vi.fn();
    render(
      <WebmailRecipientChips
        label="To"
        recipients={["existing@team.test"]}
        onChange={onChange}
      />,
    );

    const input = screen.getByTestId("recipient-input");
    fireEvent.change(input, { target: { value: "sam" } });

    await waitFor(() => {
      expect(screen.getByText("sam@work.test (work)")).toBeTruthy();
      expect(screen.getByText("sam@home.test (home)")).toBeTruthy();
      expect(screen.getByText("sam.recent@partner.test")).toBeTruthy();
      expect(screen.getByText("Sam Team")).toBeTruthy();
      expect(
        screen.getByText("webmail_next.contacts_chip_recent"),
      ).toBeTruthy();
      expect(screen.getByText("webmail_next.contacts_chip_group")).toBeTruthy();
    });

    // Deduped case-insensitively: SAM@WORK.TEST from corporate should not appear twice
    expect(screen.queryAllByText(/sam@work\.test/i)).toHaveLength(1);

    // Clicking the group fetches members and inserts unique non-existing emails
    fireEvent.click(screen.getByText("Sam Team"));

    await waitFor(() => {
      expect(peopleApi.peopleGroupMembers).toHaveBeenCalledWith(55);
      expect(onChange).toHaveBeenCalledWith([
        "existing@team.test",
        "one@team.test",
      ]);
    });
  });

  it("closes open dropdown on Escape without bubbling to parent modal/dock handlers", async () => {
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [
        {
          id: 30,
          display_name: "Esc Target",
          emails: [{ address: "esc@example.test", primary: true }],
          phones: [],
        },
      ],
    });

    const parentKeyDown = vi.fn();
    const windowKeyDown = vi.fn();
    window.addEventListener("keydown", windowKeyDown);

    try {
      render(
        <div onKeyDown={parentKeyDown}>
          <WebmailRecipientChips
            label="To"
            recipients={[]}
            onChange={vi.fn()}
          />
        </div>,
      );

      const input = screen.getByTestId("recipient-input");
      fireEvent.change(input, { target: { value: "esc" } });

      await waitFor(() => {
        expect(
          screen.getByTestId("corporate-autocomplete-dropdown"),
        ).toBeTruthy();
      });

      fireEvent.keyDown(input, { key: "Escape" });

      expect(
        screen.queryByTestId("corporate-autocomplete-dropdown"),
      ).toBeNull();
      expect(parentKeyDown).not.toHaveBeenCalled();
      expect(windowKeyDown).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener("keydown", windowKeyDown);
    }
  });

  it("allows spaces in multi-word queries without prematurely committing a chip", async () => {
    vi.mocked(peopleApi.peopleContacts).mockResolvedValue({
      contacts: [
        {
          id: 40,
          addressbook_id: 1,
          version: 1,
          display_name: "Alice Smith",
          given_name: "Alice",
          family_name: "Smith",
          emails: [{ address: "alice.smith@example.test", label: "work" }],
          phones: [],
          note: "",
        },
      ],
      next_cursor: 0,
    });
    vi.mocked(mailboxApi.searchCorporateContacts).mockResolvedValue({
      contacts: [],
    });

    const onChange = vi.fn();
    render(
      <WebmailRecipientChips label="To" recipients={[]} onChange={onChange} />,
    );

    const input = screen.getByTestId("recipient-input") as HTMLInputElement;
    fireEvent.keyDown(input, { key: " " });
    fireEvent.change(input, { target: { value: "Alice Smith" } });

    expect(onChange).not.toHaveBeenCalled();
    expect(input.value).toBe("Alice Smith");

    await waitFor(() => {
      expect(peopleApi.peopleContacts).toHaveBeenCalledWith(
        0,
        expect.any(AbortSignal),
        { q: "Alice Smith" },
      );
      expect(screen.getByText("alice.smith@example.test")).toBeTruthy();
    });
  });
});
