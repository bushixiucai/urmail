import {
  render,
  screen,
  fireEvent,
  cleanup,
  waitFor,
  within,
  act,
} from "@testing-library/react";
import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { WebmailNextWorkbench } from "./webmail-next-workbench";
import { WebmailNextEntry } from "./webmail-next-entry";
import { BrowserRouter, MemoryRouter } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import { REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT } from "./components/settings/remote-images-section";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (k: string) => k,
    i18n: { language: "en", resolvedLanguage: "en" },
  }),
}));

vi.mock("@/app/theme-provider", () => ({
  useThemeMode: () => ({
    mode: "light",
    resolvedTheme: "light",
    setMode: vi.fn(),
  }),
  ThemeProvider: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock("@/components/account-menu", () => ({
  AccountMenu: () => null,
}));

vi.mock("@/features/webmail/mailbox-api", async (importOriginal) => {
  const actual = await importOriginal<typeof mailboxApi>();
  return {
    ...actual,
    listFolders: vi.fn(),
    listMessages: vi.fn(),
    getMessage: vi.fn(),
    getMailboxSettings: vi.fn(),
    getMailboxRules: vi.fn(),
    getMailboxQuota: vi.fn(),
    prepareMailboxSelection: vi.fn(),
    applyMailboxSelection: vi.fn(),
    moveMessages: vi.fn(),
    mailboxTransfer: vi.fn(),
    fetchAttachmentAsOutgoing: vi.fn(),
    saveDraft: vi.fn(),
    deleteMessages: vi.fn(),
    createMailboxFolder: vi.fn(),
    flagMessages: vi.fn(),
    listScheduledSends: vi.fn(),
    crossFolderSearch: vi.fn(),
  };
});

vi.mock("./lib/thread-members-api", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("./lib/thread-members-api")>();
  return { ...actual, fetchThreadMembers: vi.fn() };
});

import { fetchThreadMembers } from "./lib/thread-members-api";

const createTestQueryClient = () =>
  new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });

describe("WebmailNextWorkbench Layout", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [{ name: "Inbox", name_enc: "INBOX", delimiter: "/" }],
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 101,
          subject: "Message 1",
          from: [{ name: "Sender 1", email: "sender1@example.com" }],
          date: "2026-11-06T10:00:00Z",
          flags: ["\\Seen"],
          size: 1024,
        },
        {
          uid: 102,
          subject: "Message 2",
          from: [{ name: "Sender 2", email: "sender2@example.com" }],
          date: "2026-11-06T11:00:00Z",
          flags: ["\\Seen"],
          size: 2048,
        },
      ],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.mailboxTransfer).mockImplementation(
      async (_folder, action, body) => ({
        name_enc: action === "trash" ? "Trash" : body.to,
        uid_validity: 11,
        results: body.uids.map((uid) => ({
          uid,
          status: "success",
          destination_uid: uid + 752,
        })),
      }),
    );
    vi.mocked(mailboxApi.moveMessages).mockResolvedValue({
      moved: 1,
      to: "Trash",
    });
    vi.mocked(mailboxApi.deleteMessages).mockResolvedValue({
      deleted: 1,
      expunged: false,
    });
    vi.mocked(mailboxApi.createMailboxFolder).mockImplementation(
      async (name) => ({
        folder: { name, name_enc: name, delimiter: "/" },
      }),
    );
    vi.mocked(mailboxApi.flagMessages).mockResolvedValue({ updated: 1 });
    vi.mocked(mailboxApi.listScheduledSends).mockResolvedValue({ items: [] });
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [],
      total: 0,
      q: "",
    });
    vi.mocked(mailboxApi.getMessage).mockImplementation((_folder, uid, opts) =>
      Promise.resolve({
        uid,
        subject: `Message ${uid}`,
        from: [{ name: "Sender", email: "sender@example.com" }],
        to: [{ name: "Recipient", email: "me@example.com" }],
        date: "2026-11-06T10:00:00Z",
        flags: ["\\Seen"],
        size: 1024,
        html: opts?.loadImages
          ? "<p>Hello <img src='https://tracker.com/pixel.png'/></p>"
          : "<p>Hello</p>",
        notes: opts?.loadImages ? [] : ["remote_images_blocked"],
        attachments: [],
      }),
    );
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: false },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });
    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      version: "v1",
      state: "active",
      rules: {
        rules: [],
        vacation: { enabled: false, subject: "", message: "", days: 1 },
      },
    });
    // Undo refetches thread members; a thrown/undefined page would surface as
    // an unhandled rejection in infinite-query (and fail CI), so always answer.
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 101,
      total: 0,
      unread_count: 0,
      scope: "server",
      messages: [],
      has_more_older: false,
    } as never);
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("keeps the reader empty on entry, selection and folder changes, including a late detail failure", async () => {
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
        { name: "Notes", name_enc: "Notes", delimiter: "/" },
      ],
    });
    let fail!: (err: Error) => void;
    vi.mocked(mailboxApi.getMessage).mockImplementation(
      () =>
        new Promise((_, reject) => {
          fail = reject;
        }),
    );
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const first = await screen.findByTestId("mail-row-101");
    expect(screen.getByText("webmail_next.empty_reading_title")).toBeTruthy();
    fireEvent.contextMenu(first);
    fireEvent.keyDown(window, { key: "Escape" });
    expect(mailboxApi.getMessage).not.toHaveBeenCalled();
    fireEvent.click(first);
    await waitFor(() => expect(mailboxApi.getMessage).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByTestId("nav-folder-Notes"));
    await act(async () => fail(new Error("unavailable")));
    await screen.findByTestId("mail-row-101");
    expect(screen.getByText("webmail_next.empty_reading_title")).toBeTruthy();
    expect(screen.queryByTestId("reading-load-error")).toBeNull();
    expect(mailboxApi.getMessage).toHaveBeenCalledTimes(1);
    expect(mailboxApi.flagMessages).not.toHaveBeenCalled();
  });

  it("refreshes read flags, the folder badge, and the tab title after marking unread", async () => {
    const inbox = {
      name: "Inbox",
      name_enc: "INBOX",
      delimiter: "/",
      unseen: 0,
    };
    const row = {
      uid: 101,
      uid_validity: 7,
      subject: "Message 1",
      from: [{ email: "sender@example.com" }],
      date: "2026-11-06T10:00:00Z",
      flags: ["\\Seen"],
      size: 100,
    };
    const page = {
      messages: [row],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    };
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({ folders: [inbox] });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue(page);
    vi.mocked(mailboxApi.flagMessages).mockImplementationOnce(async () => {
      vi.mocked(mailboxApi.listFolders).mockResolvedValue({
        folders: [{ ...inbox, unseen: 1 }],
      });
      vi.mocked(mailboxApi.listMessages).mockResolvedValue({
        ...page,
        messages: [{ ...row, flags: [] }],
      });
      return { updated: 1 };
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/webmail/inbox"]}>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const message = await screen.findByTestId("mail-row-101");
    fireEvent.click(within(message).getByLabelText("webmail_next.mark_unread"));
    expect((await screen.findByTestId("inbox-unread-badge")).textContent).toBe(
      "1",
    );
    expect(document.title).toMatch(/^\(1\)/);
    expect(
      within(message).getByLabelText("webmail_next.mark_read"),
    ).toBeTruthy();
  });

  it("renders header, navigation rail, list, and reading pane", () => {
    const { container } = render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByTestId("webmail-header")).toBeTruthy();
    expect(screen.getByTestId("webmail-navigation-rail")).toBeTruthy();
    expect(screen.getByTestId("webmail-message-list")).toBeTruthy();
    expect(screen.getByTestId("webmail-reading-pane")).toBeTruthy();
    // The root must not disable text selection: message bodies are copyable.
    const root = container.querySelector(".um-workspace-root");
    expect(root?.className).not.toContain("select-none");
  });

  it("toggles rail collapse to mini mode", () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const rail = screen.getByTestId("webmail-navigation-rail");
    expect(rail.getAttribute("data-collapsed")).toBe("false");

    const toggleBtn = screen.getByTestId("rail-toggle-button");
    fireEvent.click(toggleBtn);
    expect(rail.getAttribute("data-collapsed")).toBe("true");
  });

  it("sets density from a checked menu instead of cycling an enum", () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const densityBtn = screen.getByTestId("webmail-density-toggle");
    expect(densityBtn.textContent).toMatch(/compact/i);
    fireEvent.click(densityBtn);
    const comfortable = screen.getByTestId("webmail-density-comfortable");
    expect(comfortable.getAttribute("aria-checked")).toBe("false");
    fireEvent.click(comfortable);
    expect(document.documentElement.className).toContain("density-comfortable");
    fireEvent.click(densityBtn);
    expect(
      screen
        .getByTestId("webmail-density-comfortable")
        .getAttribute("aria-checked"),
    ).toBe("true");
    fireEvent.click(screen.getByTestId("webmail-density-list_only"));
    expect(document.documentElement.className).toContain("density-list_only");
  });

  it("requests message with loadImages: false by default when global setting is off", async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Message 1")).toBeTruthy();
    });

    // Click on message 101 in list
    fireEvent.click(screen.getByText("Message 1"));

    await waitFor(() => {
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        101,
        expect.objectContaining({
          loadImages: false,
        }),
      );
      // Banner must be visible because loadImages is false
      expect(screen.getByTestId("remote-images-banner")).toBeTruthy();
    });
  });

  it("requests message with loadImages: true when global allow_all_remote_images is true", async () => {
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValueOnce({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: true },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Message 1")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("Message 1"));

    await waitFor(() => {
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        101,
        expect.objectContaining({
          loadImages: true,
        }),
      );
      // Banner must be hidden because global images are allowed
      expect(screen.queryByTestId("remote-images-banner")).toBeNull();
    });
  });

  it("switches to loadImages: true on manual consent and preserves consent when global setting is disabled", async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Message 1")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("Message 1"));

    await waitFor(() => {
      expect(screen.getByTestId("remote-images-banner")).toBeTruthy();
    });

    // Click show images button (manual grant)
    const showBtn = screen.getByTestId("show-images-button");
    fireEvent.click(showBtn);

    await waitFor(() => {
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        101,
        expect.objectContaining({
          loadImages: true,
        }),
      );
    });

    // Simulate global preference change event toggling to false
    window.dispatchEvent(
      new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
        detail: { allowAll: false },
      }),
    );

    // Manual consent for message 101 should NOT be revoked by global toggle
    await waitFor(() => {
      expect(screen.queryByTestId("remote-images-banner")).toBeNull();
    });
  });

  it("never prefetches remote images for unselected messages", async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Message 1")).toBeTruthy();
      expect(screen.getByText("Message 2")).toBeTruthy();
    });

    // Click on message 101
    fireEvent.click(screen.getByText("Message 1"));

    await waitFor(() => {
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        101,
        expect.anything(),
      );
    });

    // Verify Message 102 was NEVER fetched with getMessage (no prefetch)
    const calls = vi.mocked(mailboxApi.getMessage).mock.calls;
    const fetchedUids = calls.map((c) => c[1]);
    expect(fetchedUids).not.toContain(102);
  });

  it("drops an already loaded remote body as soon as global allow is turned off, without waiting for settings refetch", async () => {
    const allow = (value: boolean): mailboxApi.MailboxSettingsView => ({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: value },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });
    let settingsCalls = 0;
    vi.mocked(mailboxApi.getMailboxSettings).mockImplementation(
      () =>
        new Promise((resolve) => {
          settingsCalls += 1;
          if (settingsCalls === 1) {
            resolve(allow(true));
            return;
          }
          // Verification GET stays pending. Authorization must not wait for it.
        }),
    );

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));

    await waitFor(() => {
      const frame = screen.getByTestId("mail-html-frame");
      expect(frame.getAttribute("srcDoc")).toContain(
        "https://tracker.com/pixel.png",
      );
    });

    const callsBefore = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    window.dispatchEvent(
      new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
        detail: { allowAll: false },
      }),
    );

    await waitFor(() => {
      const frame = screen.getByTestId("mail-html-frame");
      const srcDoc = frame.getAttribute("srcDoc") ?? "";
      expect(srcDoc).not.toContain("https://tracker.com/pixel.png");
      expect(srcDoc).toContain("Hello");
      const later = vi
        .mocked(mailboxApi.getMessage)
        .mock.calls.slice(callsBefore);
      expect(later.some((call) => call[2]?.loadImages === true)).toBe(false);
      expect(
        later.some((call) => call[1] === 101 && call[2]?.loadImages === false),
      ).toBe(true);
    });
  });

  it("does not reopen global images when the confirmation GET still returns true", async () => {
    const allow = (value: boolean): mailboxApi.MailboxSettingsView => ({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: value },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });
    let releaseConfirmation:
      ((value: mailboxApi.MailboxSettingsView) => void) | undefined;
    let settingsCalls = 0;
    vi.mocked(mailboxApi.getMailboxSettings).mockImplementation(
      () =>
        new Promise((resolve) => {
          settingsCalls += 1;
          if (settingsCalls === 1) {
            resolve(allow(true));
            return;
          }
          releaseConfirmation = resolve;
        }),
    );

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));

    await waitFor(() => {
      expect(
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc"),
      ).toContain("https://tracker.com/pixel.png");
    });

    const callsBefore = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    window.dispatchEvent(
      new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
        detail: { allowAll: false },
      }),
    );

    await waitFor(() => {
      expect(releaseConfirmation).toBeTypeOf("function");
      expect(
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc") ?? "",
      ).not.toContain("https://tracker.com/pixel.png");
    });

    await act(async () => {
      releaseConfirmation?.(allow(true));
    });

    await waitFor(() => {
      const srcDoc =
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc") ?? "";
      expect(srcDoc).not.toContain("https://tracker.com/pixel.png");
      const later = vi
        .mocked(mailboxApi.getMessage)
        .mock.calls.slice(callsBefore);
      expect(later.some((call) => call[2]?.loadImages === true)).toBe(false);
    });
  });

  it("does not let an older settings GET undo a newer confirmed allow value", async () => {
    const allow = (value: boolean): mailboxApi.MailboxSettingsView => ({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: value },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });
    const pending: Array<(value: mailboxApi.MailboxSettingsView) => void> = [];
    let settingsCalls = 0;
    vi.mocked(mailboxApi.getMailboxSettings).mockImplementation(
      () =>
        new Promise((resolve) => {
          settingsCalls += 1;
          if (settingsCalls === 1) {
            resolve(allow(true));
            return;
          }
          pending.push(resolve);
        }),
    );

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));

    await waitFor(() => {
      expect(
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc"),
      ).toContain("https://tracker.com/pixel.png");
    });

    window.dispatchEvent(
      new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
        detail: { allowAll: false },
      }),
    );
    window.dispatchEvent(
      new CustomEvent(REMOTE_IMAGES_PREFERENCE_CHANGED_EVENT, {
        detail: { allowAll: true },
      }),
    );

    await waitFor(() => {
      expect(pending.length).toBeGreaterThanOrEqual(2);
      expect(
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc"),
      ).toContain("https://tracker.com/pixel.png");
    });

    const callsAtGrant = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    await act(async () => {
      pending[0]?.(allow(false));
    });

    await waitFor(() => {
      const srcDoc =
        screen.getByTestId("mail-html-frame").getAttribute("srcDoc") ?? "";
      expect(srcDoc).toContain("https://tracker.com/pixel.png");
      const later = vi
        .mocked(mailboxApi.getMessage)
        .mock.calls.slice(callsAtGrant);
      expect(later.some((call) => call[2]?.loadImages === false)).toBe(false);
    });
  });

  it("moves the cursor with j and opens only with o", async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => {
      expect(screen.getByText("Message 1")).toBeTruthy();
    });
    fireEvent.keyDown(window, { key: "j" });
    expect(screen.getByTestId("mail-row-101").getAttribute("data-cursor")).toBe(
      "true",
    );
    const opened = vi
      .mocked(mailboxApi.getMessage)
      .mock.calls.map((call) => call[1]);
    expect(opened).not.toContain(101);
    fireEvent.keyDown(window, { key: "o" });
    await waitFor(() => {
      expect(
        vi.mocked(mailboxApi.getMessage).mock.calls.map((call) => call[1]),
      ).toContain(101);
    });
  });

  it("archives with e and moves to Trash with # without deleting", async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));
    fireEvent.keyDown(window, { key: "e" });
    await waitFor(() => {
      expect(mailboxApi.createMailboxFolder).toHaveBeenCalledWith("Archive");
      expect(mailboxApi.moveMessages).toHaveBeenCalledWith(
        "INBOX",
        expect.objectContaining({ to: "Archive", uid_validity: 7 }),
      );
    });
    expect(mailboxApi.deleteMessages).not.toHaveBeenCalled();
    const notice = screen.getByTestId("webmail-move-notice");
    expect(notice.querySelector("button")).toBeNull();

    fireEvent.keyDown(window, { key: "#" });
    await waitFor(() => {
      expect(mailboxApi.mailboxTransfer).toHaveBeenCalledWith(
        "INBOX",
        "trash",
        expect.objectContaining({ uids: [102], uid_validity: 7 }),
      );
    });
    expect(mailboxApi.deleteMessages).not.toHaveBeenCalled();
  });

  it("archiving a checked message leaves an independently opened message visible", async () => {
    const folderRef = { uid: 102, folder_enc: "INBOX", uid_validity: 7 };
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
        { name: "Archive", name_enc: "Archive", delimiter: "/" },
      ],
    });
    vi.mocked(mailboxApi.prepareMailboxSelection).mockResolvedValue({
      token: "selection",
      count: 1,
      trash_count: 0,
      contains_probe: false,
    });
    vi.mocked(mailboxApi.applyMailboxSelection).mockResolvedValue({
      token: "after",
      applied: 1,
      failed: 0,
      remaining: 0,
      uncertain: 0,
      results: [{ ...folderRef, status: "success" }],
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));
    await waitFor(() =>
      expect(
        screen.getByTestId("mail-row-101").getAttribute("data-active"),
      ).toBe("true"),
    );
    fireEvent.click(screen.getByTestId("mail-check-102"));
    fireEvent.click(screen.getByTestId("bulk-archive"));
    await waitFor(() =>
      expect(mailboxApi.applyMailboxSelection).toHaveBeenCalledWith(
        "selection",
        "move",
        { to: "Archive", folder: undefined },
      ),
    );
    expect(mailboxApi.prepareMailboxSelection).toHaveBeenCalledWith({
      refs: [folderRef],
    });
    expect(screen.getByTestId("mail-row-101").getAttribute("data-active")).toBe(
      "true",
    );
  });

  it("hides the quota bar when quota is unavailable and shows a real total", async () => {
    const view = render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    expect(screen.queryByTestId("webmail-quota-bar")).toBeNull();
    expect(screen.queryByText("1.2 GB / 5.0 GB")).toBeNull();
    expect(screen.queryByTestId("nav-folder-Starred")).toBeNull();
    view.unmount();

    vi.mocked(mailboxApi.getMailboxQuota).mockResolvedValue({
      used_bytes: 100,
      quota_bytes: 1000,
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => {
      expect(screen.getByTestId("webmail-quota-bar").textContent).toContain(
        "10%",
      );
    });
    expect(screen.getByTestId("webmail-quota-bar").textContent).not.toContain(
      "1.2 GB",
    );
  });

  it("loads scheduled mail from listScheduledSends", async () => {
    vi.mocked(mailboxApi.listScheduledSends).mockResolvedValueOnce({
      items: [
        {
          id: 1,
          draft_folder: "Drafts",
          draft_uid: 9,
          draft_uidvalidity: 1,
          send_at: "2026-11-07T10:00:00Z",
          status: "pending",
          attempts: 0,
          created_at: "2026-11-06T00:00:00Z",
          updated_at: "2026-11-06T00:00:00Z",
        },
      ],
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    fireEvent.click(screen.getByTestId("nav-folder-scheduled"));
    await waitFor(() => {
      expect(mailboxApi.listScheduledSends).toHaveBeenCalled();
    });
    const folders = vi
      .mocked(mailboxApi.listMessages)
      .mock.calls.map((call) => call[0]);
    expect(folders).not.toContain("Scheduled");
    expect(await screen.findByText("2026-11-07T10:00:00Z")).toBeTruthy();
    expect(screen.queryByText("webmail_next.scheduled_empty")).toBeNull();
  });

  it("distinguishes scheduled loading, failure and successful empty retry", async () => {
    let rejectRequest!: (reason: Error) => void;
    vi.mocked(mailboxApi.listScheduledSends).mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectRequest = reject;
        }),
    );
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await screen.findByText("Message 1");
    fireEvent.click(screen.getByTestId("nav-folder-scheduled"));
    expect(await screen.findByText("state.loading")).toBeTruthy();
    expect(screen.queryByText("webmail_next.scheduled_empty")).toBeNull();
    await act(async () => rejectRequest(new Error("unavailable")));
    expect(
      await screen.findByText("page.webmail.scheduled_list_failed"),
    ).toBeTruthy();
    expect(screen.queryByText("webmail_next.scheduled_empty")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "action.retry" }));
    expect(
      await screen.findByText("webmail_next.scheduled_empty"),
    ).toBeTruthy();
    expect(screen.queryByText("page.webmail.scheduled_list_failed")).toBeNull();
  });

  it("searches on enter, shows the search state immediately, and opens the source folder", async () => {
    vi.mocked(mailboxApi.crossFolderSearch).mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(
            () =>
              resolve({
                messages: [
                  {
                    uid: 501,
                    subject: "Found note",
                    from: [{ name: "Ann", email: "ann@example.test" }],
                    date: "2026-11-06T12:00:00Z",
                    flags: ["\\Seen"],
                    size: 10,
                    folder: "Archive",
                    folder_enc: "ARCHIVE",
                  },
                ],
                total: 1,
                q: "hello",
              }),
            400,
          );
        }),
    );
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    const input = screen.getByTestId("webmail-search-input");
    fireEvent.change(input, { target: { value: "hello" } });
    expect(mailboxApi.crossFolderSearch).not.toHaveBeenCalled();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByTestId("webmail-search-status")).toBeTruthy();
    expect(mailboxApi.crossFolderSearch).not.toHaveBeenCalled();
    await waitFor(() => {
      expect(mailboxApi.crossFolderSearch).toHaveBeenCalledWith(
        "hello",
        { limit: 100, includeSubfolders: true },
        expect.anything(),
      );
    });
    await waitFor(() => expect(screen.getByText("Found note")).toBeTruthy());
    expect(screen.getByTestId("mail-folder-501").textContent).toBe("Archive");
    fireEvent.click(screen.getByTestId("mail-row-501"));
    await waitFor(() => {
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "ARCHIVE",
        501,
        expect.anything(),
      );
    });
  });

  it.each(
    [
      {
        action: "reply",
        subject: "Re: Inbox original",
        recipient: "ann@example.test",
        sentUid: 148,
      },
      {
        action: "forward",
        subject: "Fwd: Inbox original",
        recipient: null,
        sentUid: 148,
      },
      {
        action: "reply",
        subject: "Re: Inbox original",
        recipient: "ann@example.test",
        sentUid: 149,
      },
      {
        action: "forward",
        subject: "Fwd: Inbox original",
        recipient: null,
        sentUid: 149,
      },
    ].flatMap((testCase) =>
      [false, true].map((inboxFirst) => ({ ...testCase, inboxFirst })),
    ),
  )(
    "uses the INBOX search row for context-menu $action when Sent UID is $sentUid and inboxFirst is $inboxFirst",
    async ({ action, subject, recipient, sentUid, inboxFirst }) => {
      const common = {
        uid: 148,
        uid_validity: 7,
        date: "2026-11-06T10:00:00Z",
        flags: ["\\Seen"],
        size: 10,
      };
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: (inboxFirst ? [1, 0] : [0, 1]).map(
          (index) =>
            [
              {
                ...common,
                uid: sentUid,
                subject: "Sent different",
                from: [{ name: "Me", email: "me@example.test" }],
                folder: "Sent",
                folder_enc: "Sent",
              },
              {
                ...common,
                subject: "Inbox original",
                from: [{ name: "Ann", email: "ann@example.test" }],
                folder: "INBOX",
                folder_enc: "INBOX",
              },
            ][index],
        ),
        total: 2,
        q: "collision",
      });
      vi.mocked(mailboxApi.getMessage).mockImplementation(
        async (folder, uid) => ({
          ...common,
          uid,
          folder_enc: folder,
          subject: folder === "INBOX" ? "Inbox original" : "Sent different",
          from: [
            {
              name: "<author-name>Ann</author-name>",
              email: "original@example.test",
            },
          ],
          reply_to: [{ email: "ann@example.test" }],
          text: "<literal-body>Hello & goodbye</literal-body>",
          notes: [],
          attachments: [
            {
              part_id: "2",
              filename: "message.txt",
              content_type: "text/plain",
              size: 3,
            },
          ],
        }),
      );
      vi.mocked(mailboxApi.fetchAttachmentAsOutgoing).mockResolvedValue({
        filename: "message.txt",
        content_type: "text/plain",
        content_base64: "YWJj",
      });
      render(
        <QueryClientProvider client={queryClient}>
          <MemoryRouter>
            <WebmailNextWorkbench />
          </MemoryRouter>
        </QueryClientProvider>,
      );
      const input = screen.getByTestId("webmail-search-input");
      fireEvent.change(input, { target: { value: "collision" } });
      fireEvent.keyDown(input, { key: "Enter" });
      await screen.findByText("Sent different");
      const inboxRow = (await screen.findByText("Inbox original")).closest(
        '[data-testid="mail-row-148"]',
      );
      expect(inboxRow).toBeTruthy();
      const rows = screen.getAllByTestId("mail-row-148");
      expect(rows).toHaveLength(sentUid === 148 ? 2 : 1);
      expect(inboxFirst ? rows[0] : rows.at(-1)).toBe(inboxRow);
      fireEvent.contextMenu(inboxRow!, { clientX: 100, clientY: 100 });
      fireEvent.click(screen.getByTestId(`ctx-${action}`));
      const subjectInput = (await screen.findByTestId(
        "compose-subject-input",
      )) as HTMLInputElement;
      expect(subjectInput.value).toBe(subject);
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.objectContaining({ uidValidity: 7 }),
      );
      const editor = screen.getByTestId("tiptap-editor");
      expect(editor.textContent).toContain("<author-name>Ann</author-name>");
      expect(editor.textContent).toContain(
        "<literal-body>Hello & goodbye</literal-body>",
      );
      expect(editor.querySelector("literal-body,author-name")).toBeNull();
      if (action === "forward") {
        expect(mailboxApi.fetchAttachmentAsOutgoing).toHaveBeenCalledWith(
          "INBOX",
          148,
          "2",
          "message.txt",
          "text/plain",
          7,
          expect.anything(),
        );
        expect(screen.getByText("message.txt")).toBeTruthy();
      }
      if (recipient) {
        expect(screen.getByTestId(`recipient-pill-${recipient}`)).toBeTruthy();
      } else {
        expect(screen.queryByTestId(/^recipient-pill-/)).toBeNull();
        expect(
          (screen.getByTestId("compose-to-input") as HTMLInputElement).value,
        ).toBe("");
      }
      expect(screen.queryByTestId("recipient-pill-me@example.test")).toBeNull();
    },
  );

  it("shows a reading skeleton as soon as a message is opened", async () => {
    const detail: mailboxApi.MessageDetail = {
      uid: 101,
      subject: "Message 101",
      from: [{ name: "Sender", email: "sender@example.com" }],
      to: [{ name: "Recipient", email: "me@example.com" }],
      date: "2026-11-06T10:00:00Z",
      flags: ["\\Seen"],
      size: 1024,
      html: "<p>Hello</p>",
      notes: ["remote_images_blocked"],
      attachments: [],
    };
    let settled: mailboxApi.MessageDetail | null = null;
    const waiters: Array<(value: mailboxApi.MessageDetail) => void> = [];
    vi.mocked(mailboxApi.getMessage).mockImplementation(
      () =>
        new Promise((resolve) => {
          if (settled) resolve(settled);
          else waiters.push(resolve);
        }),
    );
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));
    await waitFor(() => {
      expect(screen.getByTestId("reading-skeleton")).toBeTruthy();
    });
    settled = detail;
    await act(async () => {
      waiters.splice(0).forEach((resolve) => resolve(detail));
    });
    await waitFor(() => {
      expect(screen.queryByTestId("reading-skeleton")).toBeNull();
    });
  });

  it("undoes a move only when destination_uids align with the request", async () => {
    vi.mocked(mailboxApi.moveMessages).mockResolvedValue({
      moved: 1,
      to: "Archive",
      destination_uids: [880],
      destination_uid_validity: 11,
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));
    fireEvent.keyDown(window, { key: "e" });
    await waitFor(() => {
      expect(screen.getByTestId("webmail-move-undo")).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId("webmail-move-undo"));
    await waitFor(() => {
      expect(mailboxApi.moveMessages).toHaveBeenLastCalledWith("Archive", {
        uids: [880],
        to: "INBOX",
        uid_validity: 11,
      });
    });
  });

  it("omits undo when destination_uids are missing or a different length", async () => {
    vi.mocked(mailboxApi.moveMessages).mockResolvedValue({
      moved: 1,
      to: "Archive",
      destination_uids: [880, 881],
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByTestId("mail-row-101"));
    fireEvent.keyDown(window, { key: "e" });
    await waitFor(
      () => {
        expect(screen.getByTestId("webmail-move-notice")).toBeTruthy();
      },
      { timeout: 5000 },
    );
    expect(screen.queryByTestId("webmail-move-undo")).toBeNull();
  });

  it("renders decoded folder name in header when initialized with b64 encoded folder", async () => {
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        {
          name: "INBOX",
          name_enc: "b64.SU5CT1g",
          delimiter: "/",
          flags: ["\\Inbox"],
        },
        { name: "工作", name_enc: "b64.5bel5L2c", delimiter: "/", flags: [] },
      ],
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench initialFolder="b64.SU5CT1g" />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    expect(screen.getByTestId("folder-name-header").textContent).toBe(
      "webmail_next.inbox",
    );
  });

  it("renders decoded Chinese folder name in header when initialized with custom b64 folder", async () => {
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        {
          name: "INBOX",
          name_enc: "b64.SU5CT1g",
          delimiter: "/",
          flags: ["\\Inbox"],
        },
        { name: "工作", name_enc: "b64.5bel5L2c", delimiter: "/", flags: [] },
      ],
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench initialFolder="b64.5bel5L2c" />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    expect(screen.getByTestId("folder-name-header").textContent).toBe("工作");
  });
});

describe("same-uid cross-box interactions (#122 release gate)", () => {
  let queryClient: QueryClient;

  const INBOX_148 = {
    uid: 148,
    subject: "cross-box sample",
    from: [{ name: "Ann", email: "ann@x" }],
    date: "2026-11-06T10:00:00Z",
    flags: [],
    size: 1,
    thread_id: 148,
    thread_count: 2,
    folder: "INBOX",
    folder_enc: "INBOX",
    uid_validity: 7,
  };
  const SENT_148 = {
    uid: 148,
    subject: "Re: cross-box sample",
    from: [{ name: "Me", email: "me@x" }],
    date: "2026-11-06T11:00:00Z",
    flags: [],
    size: 1,
    thread_id: 148,
    thread_count: 2,
    folder: "Sent",
    folder_enc: "Sent",
    uid_validity: 9,
  };

  const renderWorkbench = () =>
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

  beforeEach(() => {
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/", flags: [] },
        {
          name: "Sent",
          name_enc: "Sent",
          delimiter: "/",
          flags: ["\\Sent"],
        },
        {
          name: "Trash",
          name_enc: "Trash",
          delimiter: "/",
          flags: ["\\Trash"],
        },
      ] as never,
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [INBOX_148],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 148,
      total: 2,
      unread_count: 0,
      scope: "server",
      messages: [INBOX_148, SENT_148] as never,
      has_more_older: false,
      oldest: "INBOX:148",
    });
    vi.mocked(mailboxApi.getMessage).mockImplementation(((
      _folder: string,
      uid: number,
    ) =>
      Promise.resolve({
        uid,
        subject: `detail ${uid}`,
        from: [{ name: "S", email: "s@x" }],
        to: [],
        date: "2026-11-06T10:00:00Z",
        flags: [],
        size: 1,
        html: "<p>body</p>",
        notes: [],
        attachments: [],
      })) as never);
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("q"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      display_name: "User",
      signature_text: "",
      signature_html: "",
    } as never);
    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      rules: [],
    } as never);
    vi.mocked(mailboxApi.listScheduledSends).mockResolvedValue({ items: [] });
    vi.mocked(mailboxApi.moveMessages).mockReset();
    vi.mocked(mailboxApi.mailboxTransfer).mockImplementation(
      async (_folder, action, body) => ({
        name_enc: action === "trash" ? "Trash" : body.to,
        uid_validity: 11,
        results: body.uids.map((uid) => ({
          uid,
          status: "success",
          destination_uid: uid + 752,
        })),
      }),
    );
    vi.mocked(mailboxApi.moveMessages).mockResolvedValue({
      moved: 1,
      to: "Trash",
    });
  });

  it("QA mixed unknown rows remain standalone and pointer menu refuses unique and collision", async () => {
    const unknown = {
      ...INBOX_148,
      folder: undefined,
      folder_enc: undefined,
      subject: "Unknown collision",
    };
    const unique = { ...unknown, uid: 201, subject: "Unknown unique" };
    const known = { ...SENT_148, subject: "Known collision" };
    vi.mocked(fetchThreadMembers).mockRejectedValue(new Error("offline"));
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown, unique, known],
      total: 3,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await waitFor(() =>
      expect(screen.getAllByTestId("mail-row-148")).toHaveLength(2),
    );
    expect(screen.getByTestId("mail-row-201").textContent).not.toContain("(3)");
    const row = screen
      .getAllByTestId("mail-row-148")
      .find((r) => r.textContent?.includes("Unknown collision"))!;
    expect(row.textContent).not.toContain("(2)");
    fireEvent.contextMenu(row);
    expect(screen.queryByTestId("webmail-row-context-menu")).toBeNull();
    fireEvent.contextMenu(screen.getByTestId("mail-row-201"));
    expect(screen.queryByTestId("webmail-row-context-menu")).toBeNull();
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 50));
    });
    expect(screen.queryByTestId("thread-stack")).toBeNull();
  });

  it("QA mixed unknown unique row must refuse keyboard context writes", async () => {
    const unknown = {
      ...INBOX_148,
      uid: 201,
      folder: undefined,
      folder_enc: undefined,
      subject: "Unknown unique",
      thread_id: undefined,
      thread_count: undefined,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    fireEvent.click(row);
    fireEvent.keyDown(window, { key: "ContextMenu" });
    expect(screen.queryByTestId("webmail-row-context-menu")).toBeNull();
  });

  it.each(["keyboard", "star", "read", "delete", "checkbox", "all"])(
    "QA unknown %s action stays zero-write",
    async (action) => {
      // QA observed on d2600 that quick actions/selection DID write for an
      // unknown-provenance row; the unified rule now must keep every entry
      // inert. Same fixtures as QA's probes, assertions flipped to the
      // required behavior (zero writes / no selection / no menu).
      const unknown = {
        ...INBOX_148,
        uid: 201,
        folder: undefined,
        folder_enc: undefined,
        subject: "Unknown unique",
        thread_id: undefined,
        thread_count: undefined,
        flags: ["\\Seen"],
      };
      vi.mocked(mailboxApi.flagMessages)
        .mockReset()
        .mockResolvedValue({ updated: 1 } as never);
      vi.mocked(mailboxApi.moveMessages)
        .mockReset()
        .mockResolvedValue({ moved: 1, to: "Trash" } as never);
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: [unknown],
        total: 1,
        q: "qa",
      } as never);
      renderWorkbench();
      const search = screen.getByTestId("webmail-search-input");
      fireEvent.change(search, { target: { value: "qa" } });
      fireEvent.keyDown(search, { key: "Enter" });
      const row = await screen.findByTestId("mail-row-201");
      if (action === "keyboard") {
        fireEvent.click(row);
        fireEvent.keyDown(window, { key: "ContextMenu" });
        expect(screen.queryByTestId("webmail-row-context-menu")).toBeNull();
      } else if (action === "checkbox" || action === "all") {
        fireEvent.click(
          screen.getByTestId(
            action === "all" ? "select-all-button" : "mail-check-201",
          ),
        );
        expect(
          screen.getByTestId("mail-check-201").getAttribute("aria-pressed"),
        ).toBe("false");
      } else {
        const label =
          action === "star"
            ? "webmail_next.not_starred"
            : action === "read"
              ? "webmail_next.mark_unread"
              : "webmail_next.delete";
        fireEvent.click(
          row.querySelector(`[aria-label="${label}"]`) as HTMLElement,
        );
        // Zero-write for unknown provenance, via either side-effect path.
        await act(async () => {
          await new Promise((r) => setTimeout(r, 30));
        });
        expect(vi.mocked(mailboxApi.flagMessages).mock.calls.length).toBe(0);
        expect(vi.mocked(mailboxApi.moveMessages).mock.calls.length).toBe(0);
      }
    },
  );

  it("QA legacy in-folder search groups and accepts menu", async () => {
    const legacy = { ...INBOX_148, folder: undefined, folder_enc: undefined };
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [legacy, { ...legacy, uid: 149 }],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    await screen.findByTestId("mail-row-148");
    fireEvent.click(screen.getByTestId("btn-open-advanced-search"));
    // The popover is a lazy chunk: wait for it instead of reading it sync.
    fireEvent.change(await screen.findByTestId("search-select-folder"), {
      target: { value: "INBOX" },
    });
    fireEvent.change(screen.getByTestId("search-input-subject"), {
      target: { value: "sample" },
    });
    fireEvent.click(screen.getByTestId("btn-submit-advanced-search"));
    await waitFor(() =>
      expect(
        vi
          .mocked(mailboxApi.listMessages)
          .mock.calls.some((c) => JSON.stringify(c).includes("sample")),
      ).toBe(true),
    );
    const row = await screen.findByTestId("mail-row-148");
    expect(row.textContent).toContain("(2)");
    fireEvent.contextMenu(row);
    expect(screen.getByTestId("webmail-row-context-menu")).toBeTruthy();
  });

  it("QA legacy single folder rows group and allow context menu", async () => {
    const legacy = { ...INBOX_148, folder: undefined, folder_enc: undefined };
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [legacy, { ...legacy, uid: 149 }],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    expect(row.textContent).toContain("(2)");
    fireEvent.contextMenu(row);
    expect(screen.getByTestId("webmail-row-context-menu")).toBeTruthy();
  });

  it("opens the INBOX copy from a list click (no hint prefers browsing folder)", async () => {
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    fireEvent.click(row);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
  });

  it("expanding the Sent card reads the Sent copy", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    expect(headers).toHaveLength(2);
    fireEvent.click(headers[1]); // newest = Sent
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
  });

  it("anchors on the Sent copy even while the INBOX same-uid row is still listed", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]); // expand Sent
    await waitFor(() => {
      const calls = vi.mocked(fetchThreadMembers).mock.calls;
      const last = calls[calls.length - 1];
      expect(last?.[0]).toBe("Sent");
      expect(last?.[1]).toBe(148);
    });
  });

  it("never fires the members API for an unverified list row", async () => {
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 300,
          subject: "unverified bounce",
          from: [{ name: "M", email: "m@x" }],
          date: "2026-11-06T10:00:00Z",
          flags: [],
          size: 1,
          thread_verification: "unverified",
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-300");
    fireEvent.click(row);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        300,
        expect.anything(),
      ),
    );
    expect(fetchThreadMembers).not.toHaveBeenCalled();
  });

  it("keeps the verified anchor when a refresh removes the explicitly opened row", async () => {
    // The user opens the verified INBOX 148 row (thread_id set)
    // → stackOrigin(INBOX,148) is recorded. A later refresh that removes
    // every list row must NOT deactivate the members query (QA sequence ①,
    // persistence variant): the anchor is the verified thread origin.
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await waitFor(() =>
      expect(fetchThreadMembers).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    const callsAtSteady = vi.mocked(fetchThreadMembers).mock.calls.length;
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [],
      total: 0,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    fireEvent.click(screen.getByTestId("webmail-refresh-btn"));
    await waitFor(() =>
      expect(
        vi.mocked(mailboxApi.listMessages).mock.calls.length,
      ).toBeGreaterThanOrEqual(2),
    );
    // The anchor must never switch boxes: the last members target stays
    // (INBOX,148) even after the row is gone. Framework may legitimately
    // re-run the same-key query (bounded), so assert on the TARGET only.
    await new Promise((r) => setTimeout(r, 50));
    const calls = vi.mocked(fetchThreadMembers).mock.calls;
    expect(calls.length).toBeLessThan(callsAtSteady + 3); // bounded churn
    const last = calls[calls.length - 1];
    expect(last?.[0]).toBe("INBOX");
    expect(last?.[1]).toBe(148);
  });

  it("refuses stale menu writes when the row vanishes and a same-uid copy remains", async () => {
    // Open the menu on the INBOX copy, then a BACKGROUND refresh (mock
    // swap + invalidate) replaces it with the Sent copy only. Archive,
    // Delete and Read must all become no-ops — never another box's mail.
    vi.mocked(mailboxApi.moveMessages).mockClear();
    vi.mocked(mailboxApi.flagMessages).mockClear();
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    fireEvent.contextMenu(row);
    await screen.findByTestId("ctx-archive");
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [SENT_148],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["webmail"] });
    });
    await waitFor(() =>
      expect(screen.getByTestId("mail-row-148").textContent).toContain(
        "Re: cross-box sample",
      ),
    );
    expect(screen.queryByTestId("ctx-archive")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("menu archive writes for the existing row (positive control)", async () => {
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByTestId("ctx-archive"));
    await waitFor(() =>
      expect(mailboxApi.moveMessages).toHaveBeenCalledWith(
        "INBOX",
        expect.objectContaining({ uids: [148], to: "Archive" }),
      ),
    );
  });

  it("refuses stale menu delete/read after the row vanishes", async () => {
    vi.mocked(mailboxApi.moveMessages).mockClear();
    vi.mocked(mailboxApi.flagMessages).mockClear();
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    fireEvent.contextMenu(row);
    await screen.findByTestId("ctx-delete");
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [SENT_148],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["webmail"] });
    });
    await waitFor(() =>
      expect(screen.getByTestId("mail-row-148").textContent).toContain(
        "Re: cross-box sample",
      ),
    );
    expect(screen.queryByTestId("ctx-delete")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("fallback never builds a stack from another box's rows (strict reading identity)", async () => {
    // Members API fails; the loaded list holds INBOX 148 and Sent 148. The
    // user reads the SENT copy — the §8 fallback must NOT assemble an
    // INBOX row group for it (selected identity is readingFolder+uid).
    vi.mocked(fetchThreadMembers).mockRejectedValue(new Error("members down"));
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [INBOX_148, SENT_148],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const rows = await screen.findAllByTestId("mail-row-148");
    expect(rows).toHaveLength(2);
    // Pick the Sent copy by its subject (render order is data order).
    const sentRow = rows.find((r) =>
      r.textContent?.includes("Re: cross-box sample"),
    );
    expect(sentRow).toBeTruthy();
    fireEvent.click(sentRow as HTMLElement);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
    // No fallback stack / thread cards for the foreign selection.
    expect(screen.queryByTestId("thread-stack")).toBeNull();
    expect(screen.queryAllByTestId(/^thread-card-\d+$/)).toHaveLength(0);
  });

  it("strict fallback also holds with the reversed layout ordering (Sent first)", async () => {
    // Same-uid pair rendered SENT first; the user reads INBOX. The §8
    // fallback must select by (readingFolder,uid) — never the first row.
    vi.mocked(fetchThreadMembers).mockRejectedValue(new Error("members down"));
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [SENT_148, INBOX_148],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const rows = await screen.findAllByTestId("mail-row-148");
    expect(rows).toHaveLength(2);
    expect(mailboxApi.getMessage).not.toHaveBeenCalled();
    const inboxRow = screen
      .getAllByTestId("mail-row-148")
      .find(
        (r) =>
          r.textContent?.includes("cross-box sample") &&
          !r.textContent?.includes("Re: cross-box sample"),
      );
    fireEvent.click(inboxRow as HTMLElement);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    expect(mailboxApi.getMessage).not.toHaveBeenCalledWith(
      "Sent",
      148,
      expect.anything(),
    );
    expect(screen.queryByTestId("thread-stack")).toBeNull();
  });

  it("switching the reading box keeps the fallback on the new box only", async () => {
    vi.mocked(fetchThreadMembers).mockRejectedValue(new Error("members down"));
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [INBOX_148, SENT_148],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const rows = await screen.findAllByTestId("mail-row-148");
    // Read Sent first, then switch to the INBOX copy.
    const sentRow = rows.find((r) =>
      r.textContent?.includes("Re: cross-box sample"),
    );
    fireEvent.click(sentRow as HTMLElement);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
    expect(screen.queryByTestId("thread-stack")).toBeNull();
    const inboxRow = screen
      .getAllByTestId("mail-row-148")
      .find(
        (r) =>
          r.textContent?.includes("cross-box sample") &&
          !r.textContent?.includes("Re: cross-box sample"),
      );
    fireEvent.click(inboxRow as HTMLElement);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    // No cross-box fallback stack in either reading state.
    expect(screen.queryByTestId("thread-stack")).toBeNull();
  });

  it("ends the stale stack when the refreshed row loses its thread_id", async () => {
    // Verified INBOX 148 row explicitly opened with a live stack; a refresh
    // then returns the SAME row WITHOUT thread_id (unverified). The gate
    // closes AND the cached members must stop feeding the UI — the stale
    // stack cards disappear (Backend/QA stale-cache probe).
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await waitFor(() =>
      expect(fetchThreadMembers).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    await waitFor(() =>
      expect(screen.getAllByTestId(/^thread-card-\d+$/).length).toBeGreaterThan(
        1,
      ),
    );
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          ...INBOX_148,
          thread_id: undefined,
          thread_count: undefined,
          thread_verification: "unverified",
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    fireEvent.click(screen.getByTestId("webmail-refresh-btn"));
    await waitFor(() =>
      expect(
        vi.mocked(mailboxApi.listMessages).mock.calls.length,
      ).toBeGreaterThanOrEqual(2),
    );
    // Cached members must not keep a dead stack on screen.
    await waitFor(() =>
      expect(screen.queryByTestId("thread-stack")).toBeNull(),
    );
    expect(screen.queryByTestId(/^thread-card-\d+$/)).toBeNull();
  });

  it("shortcut writes refuse an unknown-provenance selection", async () => {
    // Unknown row selected (single detail), then a keyboard archive must
    // not fall back to the browsing folder (unified resolver, Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    search.blur();
    fireEvent.keyDown(window, { key: "e" });
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("unknown-provenance rows cannot enter folder-scoped bulk writes", async () => {
    // Cross-folder unknown rows (no folder identity) are excluded from the
    // selectable set: checkbox/select-all never select them, the bulk bar
    // never appears, and bulk archive fires zero requests (QA/UIUX).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await screen.findByTestId("mail-row-201");
    // Unknown rows cannot be selected: checkbox and select-all are inert,
    // so the bulk bar/archive never render (zero-write, Backend audit).
    fireEvent.click(screen.getByTestId("mail-check-201"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    fireEvent.click(screen.getByTestId("select-all-button"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    expect(screen.queryByTestId("bulk-archive")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("bulk archive drops unknown-provenance rows (zero-write)", async () => {
    // Unknown rows (cross-folder, no folder identity) can never enter the
    // folder-scoped selection; bulk archive therefore sends nothing.
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await screen.findByTestId("mail-row-201");
    // Unknown row cannot be selected: no bulk bar appears.
    fireEvent.click(screen.getByTestId("mail-check-201"));
    expect(screen.queryByTestId("webmail-bulk-bar")).toBeNull();
    // And a forced select-all must not select the unknown row either.
    fireEvent.click(screen.getByTestId("select-all-button"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("bulk archive drops unknown-provenance rows (zero-write)", async () => {
    // Unknown rows (cross-folder, no folder identity) can never enter the
    // folder-scoped selection; bulk archive therefore sends nothing.
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await screen.findByTestId("mail-row-201");
    // Unknown row cannot be selected: no bulk bar appears.
    fireEvent.click(screen.getByTestId("mail-check-201"));
    expect(screen.queryByTestId("webmail-bulk-bar")).toBeNull();
    // And a forced select-all must not select the unknown row either.
    fireEvent.click(screen.getByTestId("select-all-button"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("bulk archive drops unknown-provenance rows (zero-write)", async () => {
    // Unknown rows (cross-folder, no folder identity) can never enter the
    // folder-scoped selection; bulk archive therefore sends nothing.
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await screen.findByTestId("mail-row-201");
    // Unknown row cannot be selected: no bulk bar appears.
    fireEvent.click(screen.getByTestId("mail-check-201"));
    expect(screen.queryByTestId("webmail-bulk-bar")).toBeNull();
    // And a forced select-all must not select the unknown row either.
    fireEvent.click(screen.getByTestId("select-all-button"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("bulk archive drops unknown-provenance rows (zero-write)", async () => {
    // Unknown rows (cross-folder, no folder identity) can never enter the
    // folder-scoped selection; bulk archive therefore sends nothing.
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.moveMessages).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await screen.findByTestId("mail-row-201");
    // Unknown row cannot be selected: no bulk bar appears.
    fireEvent.click(screen.getByTestId("mail-check-201"));
    expect(screen.queryByTestId("webmail-bulk-bar")).toBeNull();
    // And a forced select-all must not select the unknown row either.
    fireEvent.click(screen.getByTestId("select-all-button"));
    expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
    expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
  });

  it("refuses to fetch details for an unknown-provenance row (fail-closed open)", async () => {
    // Cross-folder row with NO folder identity: opening it must not fetch
    // a wrong same-uid message from the browsing box (Backend audit).
    const unknown = {
      uid: 201,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-201");
    const callsAtClick = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.click(row);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    // Fail-closed open: no detail fetch for the unknown row (mount-time
    // auto-open of legit rows is excluded from the comparison).
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtClick,
    );
  });

  it("Enter on an unknown-provenance cursor row is refused (j/Enter sequence)", async () => {
    // QA exact sequence: cross-folder search → j lands on the folderless
    // unknown row → Enter must NOT fetch a guessed same-uid detail.
    const unknown = {
      uid: 202,
      subject: "Unknown unique",
      from: [{ name: "S", email: "s@x" }],
      date: "2026-11-06T10:00:00Z",
      flags: [],
      size: 1,
    };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [unknown],
      total: 1,
      q: "qa",
    } as never);
    vi.mocked(mailboxApi.getMessage).mockClear();
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "qa" } });
    fireEvent.keyDown(search, { key: "Enter" });
    const row = await screen.findByTestId("mail-row-202");
    fireEvent.click(row);
    const callsAtOpen = vi.mocked(mailboxApi.getMessage).mock.calls.length;
    fireEvent.keyDown(window, { key: "Enter" });
    await act(async () => {
      await new Promise((r) => setTimeout(r, 30));
    });
    expect(vi.mocked(mailboxApi.getMessage).mock.calls.length).toBe(
      callsAtOpen,
    );
  });

  it("safely ends the query instead of substituting a foreign same-uid row", async () => {
    // Unverified INBOX row (no thread_id) opened from the list; refresh
    // removes it while a verified Sent 148 row remains. No stackOrigin and
    // no bare-uid substitution are allowed → the members query must not
    // keep firing against the Sent copy.
    const unverifiedInbox = {
      ...INBOX_148,
      thread_id: undefined,
      thread_count: undefined,
      thread_verification: "unverified",
    };
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [unverifiedInbox, SENT_148],
      total: 2,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const rows = await screen.findAllByTestId("mail-row-148");
    fireEvent.click(rows[0]); // unverified INBOX copy renders first (order preserved)
    await waitFor(() => expect(fetchThreadMembers).not.toHaveBeenCalled());
    const callsBefore = vi.mocked(fetchThreadMembers).mock.calls.length;
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [SENT_148],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    fireEvent.click(screen.getByTestId("webmail-refresh-btn"));
    // Give any erroneous query a chance to fire.
    await waitFor(() => expect(mailboxApi.listMessages).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 50));
    // No substitution: the members query stays ended (count unchanged) and
    // the last target never switches to another box's copy.
    expect(vi.mocked(fetchThreadMembers).mock.calls.length).toBe(callsBefore);
    const calls = vi.mocked(fetchThreadMembers).mock.calls;
    const lastCall = calls[calls.length - 1];
    if (lastCall) {
      expect(lastCall[0]).not.toBe("Sent");
      expect(lastCall[1]).not.toBe(148);
    }
  });

  it("never fires members for an unverified row that carries a folder_enc", async () => {
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 301,
          subject: "unverified with folder_enc",
          from: [{ name: "M", email: "m@x" }],
          date: "2026-11-06T10:00:00Z",
          flags: [],
          size: 1,
          folder: "INBOX",
          folder_enc: "b64.SU5CT1g",
          thread_verification: "unverified",
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-301");
    fireEvent.click(row);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "b64.SU5CT1g",
        301,
        expect.anything(),
      ),
    );
    expect(fetchThreadMembers).not.toHaveBeenCalled();
  });

  it("highlight follows the folder being read, not the browsing folder", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]); // read Sent copy
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
    // The INBOX list row shares the uid but is a different mail.
    expect(screen.getByTestId("mail-row-148").getAttribute("data-active")).toBe(
      "false",
    );
    fireEvent.click(screen.getByTestId("mail-row-148"));
    await waitFor(() =>
      expect(
        screen.getByTestId("mail-row-148").getAttribute("data-active"),
      ).toBe("true"),
    );
  });

  it("keeps the Sent anchor after the list refresh removes its row", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]); // open Sent copy (row 148 INBOX still listed)
    await waitFor(() => {
      const calls = vi.mocked(fetchThreadMembers).mock.calls;
      expect(calls[calls.length - 1]?.[0]).toBe("Sent");
    });
    // Refresh removes every list row.
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [],
      total: 0,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    } as never);
    fireEvent.click(screen.getByTestId("webmail-refresh-btn"));
    await waitFor(() => {
      const calls = vi.mocked(fetchThreadMembers).mock.calls;
      const last = calls[calls.length - 1];
      expect(last?.[0]).toBe("Sent");
      expect(last?.[1]).toBe(148);
    });
    // Stack context did not collapse.
    expect(screen.getAllByTestId(/^thread-card-\d+$/).length).toBeGreaterThan(
      1,
    );
  });

  it(
    "mixed cross-folder search keeps both same-uid rows and routes Reply/Forward correctly",
    { timeout: 45000, retry: 2 },
    async () => {
      // QA repro: Sent 148 listed BEFORE INBOX 148 — bare-uid dedupe used to
      // erase the INBOX row entirely.
      vi.mocked(mailboxApi.listFolders).mockResolvedValue({
        folders: [
          { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
          { name: "Sent", name_enc: "Sent", delimiter: "/" },
          { name: "Trash", name_enc: "Trash", delimiter: "/" },
        ] as never,
      });
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: [SENT_148, INBOX_148],
        total: 2,
        q: "",
      });
      vi.mocked(mailboxApi.getMessage).mockImplementation(async (folder) => ({
        ...(folder === "Sent" ? SENT_148 : INBOX_148),
        text: "Complete message",
        attachments: [],
        notes: [],
      }));
      vi.mocked(mailboxApi.saveDraft).mockResolvedValue({
        saved: true,
        uid: 999,
        uid_validity: 11,
        folder: "Drafts",
        name_enc: "Drafts",
      });
      renderWorkbench();
      // Trigger cross-folder search.
      const search = screen.getByTestId("webmail-search-input");
      fireEvent.change(search, { target: { value: "cross-box" } });
      fireEvent.keyDown(search, { key: "Enter" });
      // Threaded search view groups the two copies into one conversation row
      // ("Ann (2)") — the composite dedupe must NOT have erased the INBOX
      // row from the group (sender summary contains both copies' data).
      const row = await screen.findByTestId("mail-row-148");
      expect(row.textContent).toContain("(2)");
      // Right-click the group row while reading INBOX (contextRow resolves
      // by folder+uid) → Reply targets ann@x with the INBOX subject.
      fireEvent.contextMenu(row);
      const reply = await screen.findByTestId("ctx-reply");
      fireEvent.click(reply);
      const dock = await screen.findByTestId(
        "webmail-compose-dock",
        {},
        {
          timeout: 5000,
        },
      );
      expect(dock.textContent).toContain("ann@x");
      expect(dock.textContent).toContain("Re: cross-box sample");
      // Close, then Forward the same row: subject prefixed correctly.
      fireEvent.click(
        await screen.findByTestId(
          "compose-close-button",
          {},
          { timeout: 5000 },
        ),
      );
      await waitFor(() =>
        expect(screen.queryByTestId("webmail-compose-dock")).toBeNull(),
      );
      // Re-query the row AFTER the refresh re-render: the old node reference
      // is detached and events on it never reach the list handlers.
      const freshRow = await waitFor(() => {
        const inboxRow = screen
          .getAllByTestId("mail-row-148")
          .find((item) => item.dataset.folderEnc === "INBOX");
        expect(inboxRow).toBeDefined();
        return inboxRow!;
      });
      fireEvent.contextMenu(freshRow);
      fireEvent.click(
        await screen.findByTestId("ctx-forward", {}, { timeout: 5000 }),
      );
      const dock2 = await screen.findByTestId(
        "webmail-compose-dock",
        {},
        {
          timeout: 5000,
        },
      );
      expect(dock2.textContent).toContain("Fwd: cross-box sample");
    },
  );

  it.each(["reply", "forward"])(
    "targets INBOX context %s while Sent same UID is open",
    async (action) => {
      const inbox = {
        ...INBOX_148,
        subject: "Inbox unique subject",
        from: [{ name: "Ann", email: "ann@example.test" }],
        thread_id: undefined,
        thread_count: undefined,
      };
      const sent = {
        ...SENT_148,
        subject: "Sent unique subject",
        from: [{ name: "Me", email: "me@example.test" }],
        thread_id: undefined,
        thread_count: undefined,
      };
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: [sent, inbox],
        total: 2,
        q: "collision",
      });
      vi.mocked(mailboxApi.getMessage).mockImplementation(async (folder) => ({
        ...(folder === "Sent" ? sent : inbox),
        text: "Body from full detail",
        reply_to: [{ email: "replies@example.test" }],
        attachments: [],
        notes: [],
      }));
      renderWorkbench();
      fireEvent.click(await screen.findByTestId("mail-row-148"));
      const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
      fireEvent.click(headers[1]);
      await waitFor(() =>
        expect(fetchThreadMembers).toHaveBeenLastCalledWith(
          "Sent",
          148,
          expect.anything(),
        ),
      );
      const search = screen.getByTestId("webmail-search-input");
      fireEvent.change(search, { target: { value: "collision" } });
      fireEvent.keyDown(search, { key: "Enter" });
      await waitFor(() =>
        expect(screen.getAllByTestId("mail-row-148")).toHaveLength(2),
      );
      const inboxRow = screen
        .getAllByTestId("mail-row-148")
        .find((row) => row.textContent?.includes("Inbox unique subject"));
      expect(inboxRow).toBeTruthy();
      fireEvent.contextMenu(inboxRow!);
      fireEvent.click(screen.getByTestId(`ctx-${action}`));
      await screen.findByTestId("compose-subject-input");
      expect(
        (screen.getByTestId("compose-subject-input") as HTMLInputElement).value,
      ).toBe(
        action === "reply"
          ? "Re: Inbox unique subject"
          : "Fwd: Inbox unique subject",
      );
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.objectContaining({ uidValidity: 7 }),
      );
      expect(screen.getByTestId("tiptap-editor").textContent).toContain(
        "Body from full detail",
      );
      if (action === "reply")
        expect(
          screen.getByTestId("recipient-pill-replies@example.test"),
        ).toBeTruthy();
      else expect(screen.queryByTestId(/^recipient-pill-/)).toBeNull();
      expect(screen.queryByTestId("recipient-pill-me@example.test")).toBeNull();
    },
  );

  it("navigates to UID 201 with folder-scoped cursor assumption", async () => {
    const inbox = {
      ...INBOX_148,
      thread_id: undefined,
      thread_count: undefined,
    };
    const sent = { ...SENT_148, thread_id: undefined, thread_count: undefined };
    const third = { ...inbox, uid: 201, subject: "Third distinct" };
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [sent, inbox, third],
      total: 3,
      q: "collision",
    });
    renderWorkbench();
    const search = screen.getByTestId("webmail-search-input");
    fireEvent.change(search, { target: { value: "collision" } });
    fireEvent.keyDown(search, { key: "Enter" });
    await waitFor(() =>
      expect(screen.getAllByTestId("mail-row-148")).toHaveLength(2),
    );
    await screen.findByTestId("mail-row-201");
    fireEvent.click(screen.getAllByTestId("mail-row-148")[0]);
    search.blur();
    fireEvent.keyDown(window, { key: "j" });
    expect(
      screen
        .getAllByTestId("mail-row-148")
        .map((row) => row.getAttribute("data-cursor")),
    ).toEqual(["false", "true"]);
    fireEvent.keyDown(window, { key: "j" });
    expect(screen.getByTestId("mail-row-201").getAttribute("data-cursor")).toBe(
      "true",
    );
  });

  it("keeps the members query anchored when a stack member is not in the list", async () => {
    // Thread carries a Sent member (uid 200) that has NO list row.
    const MEMBER_200 = {
      ...SENT_148,
      uid: 200,
      subject: "Sent-only member",
      thread_id: undefined,
    };
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 148,
      total: 3,
      unread_count: 0,
      scope: "server",
      messages: [INBOX_148, SENT_148, MEMBER_200] as never,
      has_more_older: false,
      oldest: "INBOX:148",
    });
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers200 = await screen.findAllByTestId(/^thread-card-header-200$/);
    fireEvent.click(headers200[0]);
    await waitFor(() =>
      expect(fetchThreadMembers).toHaveBeenLastCalledWith(
        "Sent",
        200,
        expect.anything(),
      ),
    );
    // The stack must still render all three cards (context not lost).
    await waitFor(() =>
      expect(screen.getAllByTestId(/^thread-card-\d+$/)).toHaveLength(3),
    );
  });

  it("ignores a slow context reply after starting a different compose", async () => {
    let resolveDetail!: (message: mailboxApi.MessageDetail) => void;
    vi.mocked(mailboxApi.getMessage).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDetail = resolve;
        }),
    );
    renderWorkbench();
    const row = await screen.findByTestId("mail-row-148");
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByTestId("ctx-reply"));
    await waitFor(() => expect(mailboxApi.getMessage).toHaveBeenCalled());
    fireEvent.click(screen.getByTestId("webmail-compose-button"));
    fireEvent.change(await screen.findByTestId("compose-subject-input"), {
      target: { value: "Current draft" },
    });
    await act(async () => {
      resolveDetail({
        ...INBOX_148,
        text: "Old body",
        notes: [],
        attachments: [],
      });
    });
    expect(
      (screen.getByTestId("compose-subject-input") as HTMLInputElement).value,
    ).toBe("Current draft");
    expect(screen.queryByTestId("recipient-pill-ann@x")).toBeNull();
  });

  it("ignores an old draft response after opening mail in another folder", async () => {
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "INBOX", name_enc: "INBOX", delimiter: "/" },
        {
          name: "Drafts",
          name_enc: "Drafts",
          delimiter: "/",
          flags: ["\\Drafts"],
        },
      ],
    });
    vi.mocked(mailboxApi.listMessages).mockImplementation(async (folder) => ({
      messages: [
        { ...INBOX_148, folder, folder_enc: folder, thread_id: undefined },
      ],
      total: 1,
      limit: 50,
      offset: 0,
      uid_validity: 7,
    }));
    let releaseDraft!: () => void;
    const delayed = new Promise<void>((resolve) => {
      releaseDraft = resolve;
    });
    vi.mocked(mailboxApi.getMessage).mockImplementation(async (folder) => {
      if (folder === "Drafts") await delayed;
      return {
        ...INBOX_148,
        folder,
        folder_enc: folder,
        text: "Body",
        attachments: [],
        notes: [],
      };
    });
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("nav-folder-drafts"));
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Drafts",
        148,
        expect.anything(),
      ),
    );
    fireEvent.click(screen.getByTestId("nav-folder-inbox"));
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    await act(async () => {
      releaseDraft();
      await delayed;
    });
    expect(screen.queryByTestId("webmail-compose-dock")).toBeNull();
  });

  it("returns to the list after Trash and restores to the original folder on undo", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const button = await screen.findByTestId("thread-card-delete-148");
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [],
      total: 0,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    fireEvent.click(button);
    const undo = await screen.findByTestId("webmail-move-undo");
    expect(
      await screen.findByText("webmail_next.empty_reading_title"),
    ).toBeTruthy();
    expect(mailboxApi.getMessage).not.toHaveBeenCalledWith(
      "Sent",
      148,
      expect.anything(),
    );
    fireEvent.click(undo);
    await waitFor(() =>
      expect(mailboxApi.mailboxTransfer).toHaveBeenCalledWith(
        "Trash",
        "restore",
        {
          uids: [900],
          to: "INBOX",
          uid_validity: 11,
        },
      ),
    );
  });

  it("keeps remote-image grants box-scoped for the same uid", async () => {
    vi.mocked(mailboxApi.getMessage).mockImplementation(((
      folder: string,
      uid: number,
      opts?: { loadImages?: boolean },
    ) =>
      Promise.resolve({
        uid,
        subject: `detail ${uid}`,
        from: [{ name: "S", email: "s@x" }],
        to: [],
        date: "2026-11-06T10:00:00Z",
        flags: [],
        size: 1,
        html: "<p>with <img src='https://tracker.com/p.png'/></p>",
        notes: opts?.loadImages ? [] : ["remote_images_blocked"],
        attachments: [],
        folder,
      })) as never);
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await screen.findByTestId("mail-row-148");
    // Grant images on the INBOX copy.
    await waitFor(() =>
      expect(screen.getByTestId("show-images-button")).toBeTruthy(),
    );
    fireEvent.click(screen.getByTestId("show-images-button"));
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.objectContaining({ loadImages: true }),
      ),
    );
    // Switch to the Sent copy: the grant must NOT carry over.
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]);
    await waitFor(() => {
      const sentCalls = vi
        .mocked(mailboxApi.getMessage)
        .mock.calls.filter(([folder]) => folder === "Sent");
      expect(sentCalls.length).toBeGreaterThan(0);
      for (const [, , opts] of sentCalls) {
        expect(
          (opts as { loadImages?: boolean } | undefined)?.loadImages,
        ).not.toBe(true);
      }
    });
  });

  it("a list click while the Sent copy is expanded still opens the INBOX copy", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]); // expand Sent
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
    // Query cache may serve the INBOX detail without a network call, so
    // assert the identity state the click produces instead: the INBOX card
    // becomes the expanded one again (Sent card collapses).
    fireEvent.click(screen.getByTestId("mail-row-148"));
    await waitFor(() => {
      const h = screen.getAllByTestId(/^thread-card-header-148$/);
      expect(h[0].getAttribute("aria-expanded")).toBe("true");
      expect(h[1].getAttribute("aria-expanded")).toBe("false");
    });
  });

  it("does not fall back to another box's copy when the browsing folder has no member", async () => {
    // Thread payload only carries the Sent copy; the INBOX row exists in
    // the list. A hint-less list click must stay on the INBOX row identity
    // instead of guessing the Sent member.
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 148,
      total: 1,
      unread_count: 0,
      scope: "folder",
      messages: [SENT_148] as never,
      has_more_older: false,
      oldest: "Sent:148",
    });
    renderWorkbench();
    await screen.findByTestId("mail-row-148");
    fireEvent.click(screen.getByTestId("mail-row-148"));
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    expect(mailboxApi.getMessage).not.toHaveBeenCalledWith(
      "Sent",
      148,
      expect.anything(),
    );
  });

  it("does not open the INBOX sibling when the same-numbered Sent copy is trashed", async () => {
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]);
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "Sent",
        148,
        expect.anything(),
      ),
    );
    vi.mocked(mailboxApi.getMessage).mockClear();
    fireEvent.click(await screen.findByTestId("thread-card-delete-148"));
    await waitFor(() =>
      expect(mailboxApi.mailboxTransfer).toHaveBeenCalledWith("Sent", "trash", {
        uids: [148],
        uid_validity: 9,
      }),
    );
    expect(
      await screen.findByText("webmail_next.empty_reading_title"),
    ).toBeTruthy();
    expect(mailboxApi.getMessage).not.toHaveBeenCalledWith(
      "INBOX",
      148,
      expect.anything(),
    );
  });

  it("omits undo when the destination UIDVALIDITY is missing", async () => {
    vi.mocked(mailboxApi.mailboxTransfer).mockResolvedValueOnce({
      name_enc: "Trash",
      results: [{ uid: 148, status: "success", destination_uid: 900 }],
    });
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    fireEvent.click(await screen.findByTestId("thread-card-delete-148"));
    await screen.findByTestId("webmail-move-notice");
    expect(screen.queryByTestId("webmail-move-undo")).toBeNull();
  });

  it("expunges only the confirmed Trash member when INBOX has the same UID", async () => {
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 148,
      total: 2,
      unread_count: 0,
      scope: "server",
      messages: [
        INBOX_148,
        { ...SENT_148, folder: "Trash", folder_enc: "Trash" },
      ],
      has_more_older: false,
    } as never);
    vi.mocked(mailboxApi.deleteMessages).mockResolvedValueOnce({
      deleted: 1,
      expunged: true,
    });
    renderWorkbench();
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    const headers = await screen.findAllByTestId(/^thread-card-header-148$/);
    fireEvent.click(headers[1]);
    fireEvent.click(await screen.findByTestId("thread-card-delete-148"));
    expect(mailboxApi.deleteMessages).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByTestId("permanent-delete-confirm"));
    await waitFor(() =>
      expect(mailboxApi.deleteMessages).toHaveBeenCalledWith("Trash", {
        uids: [148],
        uid_validity: 9,
        expunge: true,
      }),
    );
  });

  it("shows reading error state on getMessage 502 and recovers on retry", async () => {
    vi.mocked(mailboxApi.getMessage).mockRejectedValueOnce(
      new Error("502 Bad Gateway"),
    );
    const client = createTestQueryClient();
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const row = await screen.findByTestId("mail-row-148");
    fireEvent.click(row);

    const errorAlert = await screen.findByTestId("reading-load-error");
    expect(errorAlert).toBeTruthy();
    expect(screen.queryByText("webmail_next.empty_reading_title")).toBeNull();

    fireEvent.click(screen.getByTestId("reading-retry-button"));

    await waitFor(() => {
      expect(screen.queryByTestId("reading-load-error")).toBeNull();
      expect(screen.getByTestId("mail-html-frame")).toBeTruthy();
    });
  });
});

describe("search recovery and folder URL sync (W2 review batch)", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
        {
          name: "Sent",
          name_enc: "b64.U2VudA",
          delimiter: "/",
        },
      ],
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 101,
          subject: "Message 1",
          from: [{ name: "Sender 1", email: "sender1@example.com" }],
          date: "2026-11-06T10:00:00Z",
          flags: ["\\Seen"],
          size: 1024,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      preferences: {},
    } as never);
    vi.mocked(mailboxApi.getMailboxRules).mockRejectedValue(
      new Error("rules unavailable"),
    );
    vi.mocked(fetchThreadMembers).mockResolvedValue({ members: [] } as never);
  });

  afterEach(() => {
    cleanup();
    window.history.replaceState(null, "", "/");
  });

  const renderWorkbench = () =>
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/webmail/inbox"]}>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

  const startFailedSearch = async () => {
    vi.mocked(mailboxApi.crossFolderSearch).mockRejectedValue(
      Object.assign(new Error("503"), { status: 503 }),
    );
    const input = screen.getByTestId("webmail-search-input");
    fireEvent.change(input, { target: { value: "hello" } });
    fireEvent.keyDown(input, { key: "Enter" });
    // Search-status banner shows while the query is in flight; it settles
    // to idle once the 503 exhausts retries (pre-existing behavior).
    expect(screen.getByTestId("webmail-search-status")).toBeTruthy();
    await waitFor(() =>
      expect(screen.getByTestId("list-load-error")).toBeTruthy(),
    );
  };

  it("abandons a failed search when a sidebar folder is clicked", async () => {
    renderWorkbench();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    await startFailedSearch();
    fireEvent.click(screen.getByTestId("nav-folder-sent"));
    await waitFor(() =>
      expect(screen.queryByTestId("list-load-error")).toBeNull(),
    );
    expect(screen.queryByTestId("webmail-search-status")).toBeNull();
    const input = screen.getByTestId(
      "webmail-search-input",
    ) as HTMLInputElement;
    expect(input.value).toBe("");
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
  });

  it("abandons a failed search when the query is cleared", async () => {
    renderWorkbench();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    await startFailedSearch();
    fireEvent.change(screen.getByTestId("webmail-search-input"), {
      target: { value: "" },
    });
    await waitFor(() =>
      expect(screen.queryByTestId("list-load-error")).toBeNull(),
    );
    expect(screen.queryByTestId("webmail-search-status")).toBeNull();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
  });

  it("abandons a stuck search via the cancel-search exit", async () => {
    renderWorkbench();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    // Install fake timers only after the real-timer initial load so the
    // pending-search window is fully controllable.
    vi.useFakeTimers();
    try {
      vi.mocked(mailboxApi.crossFolderSearch).mockImplementation(
        () => new Promise(() => {}),
      );
      const input = screen.getByTestId("webmail-search-input");
      fireEvent.change(input, { target: { value: "hello" } });
      fireEvent.keyDown(input, { key: "Enter" });
      expect(screen.getByTestId("webmail-search-status")).toBeTruthy();
      // The cancel exit appears once the search is marked slow (3s).
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3_100);
      });
      fireEvent.click(screen.getByTestId("webmail-search-cancel"));
      expect(screen.queryByTestId("webmail-search-status")).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0);
      });
      const plainInput = screen.getByTestId(
        "webmail-search-input",
      ) as HTMLInputElement;
      expect(plainInput.value).toBe("");
      expect(vi.mocked(mailboxApi.listMessages).mock.calls.at(-1)?.[0]).toBe(
        "INBOX",
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("syncs folder switches to the URL and restores them on back", async () => {
    window.history.replaceState(null, "", "/webmail/inbox");
    render(
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <WebmailNextWorkbench />
        </BrowserRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    fireEvent.click(screen.getByTestId("nav-folder-sent"));
    await waitFor(() =>
      expect(window.location.search).toContain(
        `folder=${encodeURIComponent("b64.U2VudA")}`,
      ),
    );
    window.history.back();
    await waitFor(() => {
      expect(window.location.search).not.toContain("folder=");
      expect(
        screen.getByTestId("nav-folder-inbox").getAttribute("aria-current"),
      ).toBe("page");
    });
  });
});

describe("rules probe gating (REVIEW-UIUX-018)", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [{ name: "Inbox", name_enc: "INBOX", delimiter: "/" }],
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 101,
          subject: "Message 1",
          from: [{ name: "Sender 1", email: "sender1@example.com" }],
          date: "2026-11-06T10:00:00Z",
          flags: ["\\Seen"],
          size: 1024,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      preferences: {},
    } as never);
    vi.mocked(fetchThreadMembers).mockResolvedValue({ members: [] } as never);
    vi.mocked(mailboxApi.getMailboxRules).mockClear();
  });

  afterEach(() => {
    cleanup();
    mailboxApi.clearMailboxSession();
  });

  const renderWorkbench = () =>
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/webmail/inbox"]}>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

  it("does not probe /rules without a mailbox session", async () => {
    mailboxApi.clearMailboxSession();
    renderWorkbench();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(mailboxApi.getMailboxRules).not.toHaveBeenCalled();
  });

  it("fires /rules exactly once under a gated 503", async () => {
    mailboxApi.setMailboxSession({
      token: "rules-token",
      address: "alice@example.test",
      expires_at: new Date(Date.now() + 3_600_000).toISOString(),
    });
    vi.mocked(mailboxApi.getMailboxRules).mockRejectedValue(
      Object.assign(new Error("503"), { status: 503 }),
    );
    renderWorkbench();
    await waitFor(() => expect(screen.getByText("Message 1")).toBeTruthy());
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(mailboxApi.getMailboxRules).toHaveBeenCalledTimes(1);
  });
});

describe("instant read mark & optimistic unread update", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    window.localStorage.clear();
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/", unseen: 3 },
      ],
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [
        {
          uid: 501,
          uid_validity: 7,
          subject: "Instant Read Mail",
          from: [{ name: "Sender", email: "sender@example.com" }],
          date: "2026-12-04T07:00:00Z",
          flags: [],
          size: 512,
          conversation_id: "conv-501",
          conversation_unread: 1,
          conversation_count: 1,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    vi.mocked(mailboxApi.getMessage).mockResolvedValue({
      uid: 501,
      uid_validity: 7,
      subject: "Instant Read Mail",
      from: [{ name: "Sender", email: "sender@example.com" }],
      to: [{ name: "Me", email: "me@example.com" }],
      date: "2026-12-04T07:00:00Z",
      flags: [],
      size: 512,
      text: "Quick body",
      attachments: [],
    } as never);
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      preferences: {},
    } as never);
    vi.mocked(fetchThreadMembers).mockResolvedValue({
      thread_id: 501,
      conversation_id: "conv-501",
      total: 1,
      unread_count: 1,
      scope: "indexed",
      messages: [],
      has_more_older: false,
    } as never);
  });

  afterEach(() => {
    cleanup();
    window.localStorage.clear();
  });

  it("defaults to instant read mark and optimistically clears list & folder unread counts before POST /flags settles", async () => {
    let resolveFlags!: () => void;
    vi.mocked(mailboxApi.flagMessages).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveFlags = () => resolve({ updated: 1 } as never);
        }),
    );

    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/webmail/inbox"]}>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() =>
      expect(screen.getByText("Instant Read Mail")).toBeTruthy(),
    );
    expect(screen.getByText("3")).toBeTruthy();

    fireEvent.click(screen.getByText("Instant Read Mail"));

    await waitFor(() =>
      expect(mailboxApi.flagMessages).toHaveBeenCalledWith("INBOX", {
        uids: [501],
        uid_validity: 7,
        add: ["\\Seen"],
        remove: [],
      }),
    );

    // Optimistic updates happened synchronously before flagMessages resolves
    expect(screen.getByText("2")).toBeTruthy();
    const listCache = queryClient.getQueriesData<{
      pages: { messages: { uid: number; conversation_unread?: number }[] }[];
    }>({ queryKey: ["webmail", "messages"] });
    const cachedRow = listCache[0]?.[1]?.pages[0]?.messages.find(
      (m) => m.uid === 501,
    );
    expect(cachedRow?.conversation_unread).toBe(0);

    resolveFlags();
  });
});

describe("WebmailNextWorkbench QA origin & refresh lifecycle", () => {
  const qaInbox = {
    uid: 148,
    subject: "Inbox origin",
    from: [{ name: "Sender", email: "s@x" }],
    date: "2026-11-06T10:00:00Z",
    flags: [],
    size: 1,
    folder: "INBOX",
    folder_enc: "INBOX",
    thread_id: 148,
    thread_count: 2,
  };
  const {
    folder: _qaFolder,
    folder_enc: _qaFolderEnc,
    ...qaInboxRow
  } = qaInbox;
  const qaInboxMember = { ...qaInbox, uid: 149, subject: "Inbox member" };
  const qaSentStackMember = {
    ...qaInbox,
    uid: 149,
    subject: "Sent stack member",
    folder: "Sent",
    folder_enc: "Sent",
    thread_id: undefined,
  };
  const qaSent = {
    ...qaInbox,
    subject: "Sent same uid",
    from: [{ name: "Other sender", email: "other@x" }],
    folder: "Sent",
    folder_enc: "Sent",
    thread_id: 777,
  };
  const qaSentMember = { ...qaSent, uid: 888, subject: "Sent member" };
  const qaUnverified = {
    ...qaInbox,
    subject: "Unverified INBOX refresh",
    thread_id: undefined,
    thread_count: undefined,
    thread_verification: "unverified",
  };
  const qaPage = (messages: unknown[]) => ({
    messages,
    total: messages.length,
    limit: 50,
    offset: 0,
    uid_validity: 7,
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    window.localStorage.clear();
  });

  function setupQaWorkbench(opts?: { sentStackMember?: boolean }) {
    localStorage.setItem("urmail.webmail.read_mark_delay", "manual");
    vi.stubGlobal("innerWidth", 1440);
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [
        { name: "Inbox", name_enc: "INBOX", delimiter: "/" },
        { name: "Sent", name_enc: "Sent", delimiter: "/" },
        {
          name: "Archive",
          name_enc: "Archive",
          delimiter: "/",
          special_use: "\\Archive",
        },
        {
          name: "Trash",
          name_enc: "Trash",
          delimiter: "/",
          special_use: "\\Trash",
        },
        { name: "Projects", name_enc: "Projects", delimiter: "/" },
      ] as never,
    });
    vi.mocked(mailboxApi.moveMessages).mockResolvedValue({} as never);
    vi.mocked(mailboxApi.flagMessages).mockResolvedValue({} as never);
    vi.mocked(mailboxApi.createMailboxFolder).mockResolvedValue({} as never);
    vi.mocked(mailboxApi.listMessages).mockResolvedValue(
      qaPage([opts?.sentStackMember ? qaInbox : qaInboxRow]) as never,
    );
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [qaInbox],
      total: 1,
      q: "origin",
    });
    vi.mocked(mailboxApi.getMessage).mockImplementation(((
      folder: string,
      uid: number,
    ) =>
      Promise.resolve({
        ...(folder === "Sent" ? qaSent : qaInbox),
        uid,
        to: [],
        html: `<p>${folder} body ${uid}</p>`,
        text: `${folder} body ${uid}`,
        notes: [],
        attachments: [],
      })) as never);
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      display_name: "User",
      signature_text: "",
      signature_html: "",
    } as never);
    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      rules: [],
    } as never);
    vi.mocked(mailboxApi.listScheduledSends).mockResolvedValue({ items: [] });
    vi.mocked(fetchThreadMembers).mockImplementation(((
      folder: string,
      uid: number,
    ) =>
      Promise.resolve({
        thread_id: uid,
        total: 2,
        unread_count: 0,
        scope: "server",
        messages: opts?.sentStackMember
          ? [qaInbox, qaSentStackMember]
          : folder === "Sent"
            ? [qaSent, qaSentMember]
            : [qaInbox, qaInboxMember],
        has_more_older: false,
      })) as never);
    const client = createTestQueryClient();
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <WebmailNextWorkbench />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    return client;
  }

  async function selectInitialQaMessage(client?: QueryClient) {
    fireEvent.click(await screen.findByTestId("mail-row-148"));
    await waitFor(() =>
      expect(fetchThreadMembers).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    await screen.findByTestId("thread-card-149");
    await waitFor(() =>
      expect(mailboxApi.getMessage).toHaveBeenCalledWith(
        "INBOX",
        148,
        expect.anything(),
      ),
    );
    await waitFor(() =>
      expect(
        document.querySelector("iframe")?.getAttribute("srcdoc"),
      ).toContain("INBOX body 148"),
    );
    if (client) {
      await waitFor(() => expect(client.isFetching()).toBe(0));
    }
  }

  async function refreshQaList(
    client: QueryClient,
    rows: unknown[],
    marker: string,
  ) {
    const before = vi.mocked(mailboxApi.listMessages).mock.calls.length;
    vi.mocked(mailboxApi.listMessages).mockResolvedValue(qaPage(rows) as never);
    fireEvent.click(screen.getByTestId("webmail-refresh-btn"));
    await waitFor(() => {
      expect(
        vi.mocked(mailboxApi.listMessages).mock.calls.length,
      ).toBeGreaterThan(before);
      expect(screen.getAllByText(marker).length).toBeGreaterThan(0);
    });
    await waitFor(() => expect(client.isFetching()).toBe(0));
  }

  async function invalidateQaAll(client: QueryClient) {
    await act(async () => {
      await client.invalidateQueries();
    });
    await waitFor(() => expect(client.isFetching()).toBe(0));
  }

  it.each(["members query", "old thread cards", "original folder body"])(
    "verified to explicit unverified refresh preserves %s",
    async (check) => {
      const client = setupQaWorkbench({ sentStackMember: true });
      await selectInitialQaMessage(client);
      await refreshQaList(
        client,
        [qaUnverified, qaSent],
        "Unverified INBOX refresh",
      );
      const count = vi.mocked(fetchThreadMembers).mock.calls.length;
      await invalidateQaAll(client);
      if (check === "members query") {
        expect(fetchThreadMembers).toHaveBeenCalledTimes(count);
      }
      if (check === "old thread cards") {
        expect(screen.queryByTestId("thread-card-149")).toBeNull();
      }
      if (check === "original folder body") {
        expect(
          document.querySelector("iframe")?.getAttribute("srcdoc"),
        ).toContain("INBOX body 148");
        expect(
          vi
            .mocked(mailboxApi.getMessage)
            .mock.calls.every(
              ([folder, uid]) => uid !== 148 || folder === "INBOX",
            ),
        ).toBe(true);
      }
    },
  );

  it("ends safely when an unverified origin is removed and foreign same UID remains", async () => {
    const client = setupQaWorkbench({ sentStackMember: true });
    await selectInitialQaMessage(client);
    await refreshQaList(
      client,
      [qaUnverified, qaSent],
      "Unverified INBOX refresh",
    );
    await refreshQaList(client, [qaSent], "Sent same uid");
    const count = vi.mocked(fetchThreadMembers).mock.calls.length;
    await invalidateQaAll(client);
    expect(fetchThreadMembers).toHaveBeenCalledTimes(count);
    expect(
      vi
        .mocked(fetchThreadMembers)
        .mock.calls.every(([folder, uid]) => folder !== "Sent" || uid !== 148),
    ).toBe(true);
    expect(
      Array.from(document.querySelectorAll("iframe")).some((f) =>
        (f.getAttribute("srcdoc") ?? "").includes("Sent body 148"),
      ),
    ).toBe(false);
  });

  it("keeps a legal stack member without a list row anchored after invalidation", async () => {
    const client = setupQaWorkbench({ sentStackMember: true });
    await selectInitialQaMessage(client);
    fireEvent.click(screen.getByTestId("thread-card-header-149"));
    await waitFor(() =>
      expect(fetchThreadMembers).toHaveBeenLastCalledWith(
        "Sent",
        149,
        expect.anything(),
      ),
    );
    await waitFor(() =>
      expect(
        Array.from(document.querySelectorAll("iframe")).some((f) =>
          (f.getAttribute("srcdoc") ?? "").includes("Sent body 149"),
        ),
      ).toBe(true),
    );
    const count = vi.mocked(fetchThreadMembers).mock.calls.length;
    await invalidateQaAll(client);
    expect(vi.mocked(fetchThreadMembers).mock.calls.length).toBeGreaterThan(
      count,
    );
    expect(fetchThreadMembers).toHaveBeenLastCalledWith(
      "Sent",
      149,
      expect.anything(),
    );
    expect(screen.getByTestId("thread-card-149")).toBeTruthy();
  });

  it("refuses stale context reply after INBOX disappears and Sent with the same UID remains", async () => {
    const client = setupQaWorkbench();
    await selectInitialQaMessage();
    const input = screen.getByTestId("webmail-search-input");
    fireEvent.change(input, { target: { value: "origin" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() =>
      expect(mailboxApi.crossFolderSearch).toHaveBeenCalled(),
    );
    fireEvent.contextMenu(await screen.findByTestId("mail-row-148"));
    expect(screen.getByTestId("ctx-reply")).toBeTruthy();
    expect(screen.queryByTestId("webmail-compose-dock")).toBeNull();
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [qaSent],
      total: 1,
      q: "origin",
    });
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["webmail"] });
    });
    await screen.findByText("Sent same uid");
    expect(screen.getByTestId("mail-row-148").textContent).toContain(
      "Sent same uid",
    );
    expect(screen.queryByTestId("ctx-reply")).toBeNull();
    expect(screen.queryByTestId("webmail-compose-dock")).toBeNull();
    expect(screen.queryByTestId("compose-subject-input")).toBeNull();
  });

  it.each(["archive", "delete", "toggle-read", "move"])(
    "stale INBOX %s",
    async (action) => {
      const client = setupQaWorkbench();
      await selectInitialQaMessage();
      const { thread_id: _i, thread_count: _ic, ...searchInbox } = qaInbox;
      const { thread_id: _s, thread_count: _sc, ...searchSent } = qaSent;
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: [searchInbox, searchSent],
        total: 2,
        q: "origin",
      });
      const input = screen.getByTestId("webmail-search-input");
      fireEvent.change(input, { target: { value: "origin" } });
      fireEvent.keyDown(input, { key: "Enter" });
      await waitFor(() =>
        expect(screen.getAllByTestId("mail-row-148")).toHaveLength(2),
      );
      const row = screen
        .getAllByTestId("mail-row-148")
        .find((r) => r.textContent?.includes("Inbox origin"));
      expect(row).toBeTruthy();
      fireEvent.contextMenu(row!);
      expect(screen.getByTestId("ctx-archive")).toBeTruthy();
      vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
        messages: [searchSent],
        total: 1,
        q: "origin",
      });
      await act(async () => {
        await client.invalidateQueries({ queryKey: ["webmail"] });
      });
      await waitFor(() => {
        expect(screen.getAllByTestId("mail-row-148")).toHaveLength(1);
        expect(screen.getByTestId("mail-row-148").textContent).toContain(
          "Sent same uid",
        );
      });
      expect(screen.queryByTestId(`ctx-${action}`)).toBeNull();
      expect(mailboxApi.moveMessages).not.toHaveBeenCalled();
      expect(mailboxApi.flagMessages).not.toHaveBeenCalled();
      expect(mailboxApi.createMailboxFolder).not.toHaveBeenCalled();
    },
  );

  it("probes disabled gate fallback with compatibility search thread metadata", async () => {
    const client = setupQaWorkbench();
    await selectInitialQaMessage();
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [qaInbox, qaSent, qaSentMember],
      total: 3,
      q: "origin",
    });
    const input = screen.getByTestId("webmail-search-input");
    fireEvent.change(input, { target: { value: "origin" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() =>
      expect(screen.getAllByTestId("mail-row-148")).toHaveLength(2),
    );
    vi.mocked(mailboxApi.crossFolderSearch).mockResolvedValue({
      messages: [qaSent, qaSentMember],
      total: 2,
      q: "origin",
    });
    vi.mocked(fetchThreadMembers).mockClear();
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["webmail", "messages"] });
    });
    await waitFor(() =>
      expect(screen.getAllByTestId("mail-row-148")).toHaveLength(1),
    );
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(fetchThreadMembers).not.toHaveBeenCalled();
    expect(screen.queryByTestId("thread-card-149")).toBeNull();
    expect(screen.queryByTestId("thread-card-888")).toBeNull();
    expect(
      screen.queryByTestId("thread-card-148")?.textContent ?? "",
    ).not.toContain("Sent same uid");
  });

  it("positive control: valid INBOX move to Projects calls the API", async () => {
    setupQaWorkbench();
    await selectInitialQaMessage();
    fireEvent.contextMenu(screen.getByTestId("mail-row-148"));
    fireEvent.click(screen.getByTestId("ctx-move"));
    expect(screen.getByTestId("ctx-move-submenu")).toBeTruthy();
    fireEvent.click(screen.getByTestId("ctx-move-Projects"));
    await waitFor(() =>
      expect(mailboxApi.moveMessages).toHaveBeenCalledTimes(1),
    );
    expect(mailboxApi.moveMessages).toHaveBeenCalledWith(
      "INBOX",
      expect.objectContaining({ uids: [148], to: "Projects", uid_validity: 7 }),
    );
  });
});

describe("WebmailNextEntry theme bootstrap options", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = createTestQueryClient();
    vi.mocked(mailboxApi.listFolders).mockResolvedValue({
      folders: [{ name: "Inbox", name_enc: "INBOX", delimiter: "/" }],
    });
    vi.mocked(mailboxApi.listMessages).mockResolvedValue({
      messages: [],
      total: 0,
      limit: 100,
      offset: 0,
      uid_validity: 7,
    });
    vi.mocked(mailboxApi.getMailboxQuota).mockRejectedValue(new Error("quota"));
    vi.mocked(mailboxApi.getMailboxSettings).mockResolvedValue({
      display_name: "User",
      signature_text: "",
      signature_html: "",
      preferences: { allow_all_remote_images: false },
      version: 1,
      updated_at: "2026-11-06T00:00:00Z",
      address: "me@example.com",
    });
    vi.mocked(mailboxApi.getMailboxRules).mockResolvedValue({
      version: "v1",
      state: "active",
      rules: {
        rules: [],
        vacation: { enabled: false, subject: "", message: "", days: 1 },
      },
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    document.getElementById("urmail-theme-tokens")?.remove();
    cleanup();
  });

  it("mounts data-layout-*, data-radius, and data-font-stack from bootstrap options and applies identity primary color fallback", async () => {
    const fetchMock = vi
      .fn()
      .mockImplementation(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/v1/mailbox/theme/bootstrap")) {
          return {
            ok: true,
            json: async () => ({
              options: {
                radius: "rounded",
                font_stack: "serif",
                layout: {
                  sidebar: "floating",
                  list_row: "card",
                  reading_pane: "card",
                  topbar: "merged",
                  compose: "modal",
                },
              },
              identity: {
                primary_color_light: "#e11d48",
                primary_color_dark: "#fb7185",
                site_name: "Acme Mail",
              },
            }),
          };
        }
        return {
          ok: false,
          status: 404,
          json: async () => ({}),
        };
      });
    vi.stubGlobal("fetch", fetchMock);

    const { container } = render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/webmail"]}>
          <WebmailNextEntry />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const root = container.querySelector(".um-workspace-root");
    expect(root).not.toBeNull();

    await waitFor(() => {
      expect(root?.getAttribute("data-radius")).toBe("rounded");
      expect(root?.getAttribute("data-font-stack")).toBe("serif");
      expect(root?.getAttribute("data-layout-sidebar")).toBe("floating");
      expect(root?.getAttribute("data-layout-list-row")).toBe("card");
      expect(root?.getAttribute("data-layout-reading-pane")).toBe("card");
      expect(root?.getAttribute("data-layout-topbar")).toBe("merged");
      expect(root?.getAttribute("data-layout-compose")).toBe("modal");
    });

    const styleEl = document.getElementById("urmail-theme-tokens");
    expect(styleEl?.textContent).toContain("--brand-primary: #e11d48;");
    expect(styleEl?.textContent).toContain("--brand-primary: #fb7185;");
  });
});
