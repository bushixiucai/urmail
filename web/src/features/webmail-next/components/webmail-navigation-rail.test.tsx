import { describe, expect, it, vi } from "vitest";
import {
  act,
  render,
  screen,
  fireEvent,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WebmailNavigationRail } from "./webmail-navigation-rail";
import { MAILBOX_DRAG_TYPE } from "./webmail-message-list";
import { sourceFolderKey, type SourceAccount } from "../mail-sources";
import * as mailboxApi from "@/features/webmail/mailbox-api";
import type { MailboxFolder } from "@/features/webmail/mailbox-api";

const folders: MailboxFolder[] = [
  { name: "INBOX", name_enc: "INBOX", delimiter: "/" },
  {
    name: "Archive",
    name_enc: "Archive",
    delimiter: "/",
    flags: ["\\Archive"],
  },
  { name: "Trash", name_enc: "Trash", delimiter: "/", flags: ["\\Trash"] },
  { name: "Projects", name_enc: "Projects", delimiter: "/" },
];

const baseProps = {
  isCollapsed: false,
  activeFolder: "INBOX",
  onSelectFolder: vi.fn(),
  folders,
  onCompose: vi.fn(),
};

function makeDragEvent(uids: number[]): unknown {
  return {
    dataTransfer: {
      types: [MAILBOX_DRAG_TYPE],
      getData: (type: string) =>
        type === MAILBOX_DRAG_TYPE ? JSON.stringify(uids) : "",
      dropEffect: "none",
    },
    preventDefault: vi.fn(),
  };
}

describe("webmail navigation rail (P1-2 / P1-7)", () => {
  it("renders the create-folder button at the bottom of the folder list", () => {
    render(<WebmailNavigationRail {...baseProps} onCreateFolder={vi.fn()} />);
    expect(screen.getByTestId("folder-create-button")).toBeTruthy();
  });

  it("creates a folder and switches to it", async () => {
    const onCreateFolder = vi
      .fn()
      .mockResolvedValue({ name: "Work", name_enc: "Work", delimiter: "/" });
    const onSelectFolder = vi.fn();
    render(
      <WebmailNavigationRail
        {...baseProps}
        onSelectFolder={onSelectFolder}
        onCreateFolder={onCreateFolder}
      />,
    );
    fireEvent.click(screen.getByTestId("folder-create-button"));
    const input = screen.getByTestId("folder-create-input");
    fireEvent.change(input, { target: { value: "Work" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(onCreateFolder).toHaveBeenCalledWith("Work"));
    await waitFor(() => expect(onSelectFolder).toHaveBeenCalledWith("Work"));
  });

  it("does not resubmit or take focus from the rename editor when a previous create fails", async () => {
    let finish!: (folder: MailboxFolder | null) => void;
    const onCreateFolder = vi.fn(
      () =>
        new Promise<MailboxFolder | null>((resolve) => {
          finish = resolve;
        }),
    );
    render(
      <WebmailNavigationRail
        {...baseProps}
        onCreateFolder={onCreateFolder}
        onRenameFolder={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByTestId("folder-create-button"));
    const create = screen.getByTestId("folder-create-input");
    fireEvent.change(create, { target: { value: "Work" } });
    fireEvent.keyDown(create, { key: "Enter" });
    fireEvent.contextMenu(screen.getByTestId("nav-folder-Projects"));
    fireEvent.click(screen.getByTestId("folder-menu-rename"));
    const rename = screen.getByTestId("folder-rename-input");
    expect(rename).toBe(document.activeElement);
    await act(async () => finish(null));
    expect(rename).toBe(document.activeElement);
    expect(onCreateFolder).toHaveBeenCalledTimes(1);
  });

  it("offers rename/delete only for custom folders via contextmenu", () => {
    render(
      <WebmailNavigationRail
        {...baseProps}
        onRenameFolder={vi.fn()}
        onDeleteFolder={vi.fn()}
      />,
    );
    // Custom folder: opens the folder menu.
    fireEvent.contextMenu(screen.getByTestId("nav-folder-Projects"));
    expect(screen.getByTestId("webmail-folder-context-menu")).toBeTruthy();
    // Rename and delete apply to the custom folder the menu was opened on.
    expect(screen.queryByTestId("folder-menu-rename")).toBeTruthy();
    expect(screen.queryByTestId("folder-menu-delete")).toBeTruthy();
  });

  it("shows the delete confirmation with the server contract and confirms", async () => {
    const onDeleteFolder = vi.fn().mockResolvedValue(true);
    render(
      <WebmailNavigationRail
        {...baseProps}
        onDeleteFolder={onDeleteFolder}
        deleteConfirmSlot={({ open, folderName, onCancel, onConfirm }) =>
          open ? (
            <div role="dialog" data-testid="folder-delete-dialog">
              <p>Delete {folderName}?</p>
              <button data-testid="folder-delete-cancel" onClick={onCancel} />
              <button data-testid="folder-delete-confirm" onClick={onConfirm} />
            </div>
          ) : null
        }
      />,
    );
    fireEvent.contextMenu(screen.getByTestId("nav-folder-Projects"));
    fireEvent.click(screen.getByTestId("folder-menu-delete"));
    expect(screen.getByTestId("folder-delete-dialog")).toBeTruthy();
    expect(screen.getByTestId("folder-delete-dialog").textContent).toContain(
      "Projects",
    );
    fireEvent.click(screen.getByTestId("folder-delete-confirm"));
    await waitFor(() =>
      expect(onDeleteFolder).toHaveBeenCalledWith("Projects"),
    );
  });

  it("highlights the hovered folder and moves dropped UIDs", async () => {
    const onDropUids = vi.fn().mockResolvedValue(true);
    render(<WebmailNavigationRail {...baseProps} onDropUids={onDropUids} />);
    const target = screen.getByTestId("nav-folder-archive");
    fireEvent.dragOver(target, makeDragEvent([3, 4, 5]) as never);
    expect(target.style.getPropertyValue("background-color")).toContain(
      "var(--um-nav-active)",
    );
    fireEvent.drop(target, makeDragEvent([3, 4, 5]) as never);
    await waitFor(() =>
      expect(onDropUids).toHaveBeenCalledWith("Archive", [3, 4, 5]),
    );
    expect(target.style.getPropertyValue("background-color")).toBe("");
  });

  it("clears the highlight and keeps rows when the move fails", async () => {
    const onDropUids = vi.fn().mockResolvedValue(false);
    render(<WebmailNavigationRail {...baseProps} onDropUids={onDropUids} />);
    const target = screen.getByTestId("nav-folder-archive");
    fireEvent.dragOver(target, makeDragEvent([3]) as never);
    fireEvent.drop(target, makeDragEvent([3]) as never);
    await waitFor(() => expect(onDropUids).toHaveBeenCalled());
    await waitFor(() =>
      expect(target.style.getPropertyValue("background-color")).toBe(""),
    );
  });

  it("hides internal Snoozed and Trash.* subfolders while keeping custom folders", () => {
    render(
      <WebmailNavigationRail
        {...baseProps}
        folders={[
          ...folders,
          { name: "Snoozed", name_enc: "Snoozed", delimiter: "." },
          { name: "Notes", name_enc: "Notes", delimiter: "." },
          {
            name: "Trash.Deleted-1254d86",
            name_enc: "Trash.Deleted-1254d86",
            delimiter: ".",
          },
        ]}
      />,
    );
    expect(screen.queryByTestId("nav-folder-Snoozed")).toBeNull();
    expect(screen.queryByTestId("nav-folder-Trash.Deleted-1254d86")).toBeNull();
    expect(screen.getByTestId("nav-folder-Projects")).toBeTruthy();
    expect(screen.getByTestId("nav-folder-Notes")).toBeTruthy();
  });

  it("renders collapsed rail with compose title and folder tooltips", () => {
    render(<WebmailNavigationRail {...baseProps} isCollapsed />);
    expect(
      screen.getByTestId("webmail-compose-button").getAttribute("title"),
    ).toBe("webmail_next.compose");
    expect(screen.getByTestId("nav-folder-inbox")).toBeTruthy();
    expect(screen.getByTestId("nav-folder-Projects")).toBeTruthy();
  });

  it("hides account switcher completely when no external accounts are bound", () => {
    render(
      <WebmailNavigationRail
        {...baseProps}
        mailboxAddress="me@example.test"
        sourceAccounts={[]}
      />,
    );
    expect(screen.queryByTestId("account-switcher")).toBeNull();
    expect(screen.queryByText("workspace.mail_sources.unified")).toBeNull();
  });

  it("renders compact account switcher without unified inbox and switches folders per account", async () => {
    const extAccount: SourceAccount = {
      source: { plugin_id: "sample-plugin", id: "mail", name: "Sample" },
      id: "ext-1",
      email: "work@other.test",
      displayName: "Work",
      unreadCount: 5,
    };
    const onSelectFolder = vi.fn();
    const onOpenAccountSettings = vi.fn();
    const requestSpy = vi
      .spyOn(mailboxApi, "mailboxRequest")
      .mockResolvedValue({
        folders: [
          { id: "INBOX", name: "INBOX", unseen: 5 },
          { id: "Sent", name: "Sent" },
          { id: "Receipts", name: "Receipts" },
        ],
      });

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const { rerender } = render(
      <QueryClientProvider client={queryClient}>
        <WebmailNavigationRail
          {...baseProps}
          inboxUnread={2}
          mailboxAddress="me@example.test"
          sourceAccounts={[extAccount]}
          onSelectFolder={onSelectFolder}
          onOpenAccountSettings={onOpenAccountSettings}
        />
      </QueryClientProvider>,
    );

    expect(screen.getByTestId("account-switcher")).toBeTruthy();
    expect(screen.queryByText("workspace.mail_sources.unified")).toBeNull();
    expect(screen.getByTestId("account-primary-unread").textContent).toBe("2");
    expect(screen.getByTestId("account-unread-ext-1").textContent).toBe("5");
    expect(screen.getByTestId("nav-folder-inbox")).toBeTruthy();

    fireEvent.click(screen.getByTestId("account-switcher-settings"));
    expect(onOpenAccountSettings).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId("account-switcher-ext-1"));
    const extInboxKey = sourceFolderKey(extAccount, "INBOX");
    expect(onSelectFolder).toHaveBeenCalledWith(extInboxKey);

    rerender(
      <QueryClientProvider client={queryClient}>
        <WebmailNavigationRail
          {...baseProps}
          activeFolder={extInboxKey}
          inboxUnread={2}
          mailboxAddress="me@example.test"
          sourceAccounts={[extAccount]}
          onSelectFolder={onSelectFolder}
          onOpenAccountSettings={onOpenAccountSettings}
        />
      </QueryClientProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("source-account-folder-list")).toBeTruthy(),
    );
    expect(screen.queryByTestId("nav-folder-inbox")).toBeNull();
    expect(screen.getByTestId("source-folder-INBOX")).toBeTruthy();
    expect(screen.getByTestId("source-folder-Receipts")).toBeTruthy();

    fireEvent.click(screen.getByTestId("source-folder-Receipts"));
    expect(onSelectFolder).toHaveBeenCalledWith(
      sourceFolderKey(extAccount, "Receipts"),
    );

    fireEvent.click(screen.getByTestId("account-switcher-primary"));
    expect(onSelectFolder).toHaveBeenCalledWith("INBOX");

    requestSpy.mockRestore();
  });

  it("collapses overflow accounts beyond 4 with an expand/collapse toggle", () => {
    const accounts: SourceAccount[] = [1, 2, 3, 4, 5].map((n) => ({
      source: { plugin_id: "sample-plugin", id: "mail", name: "Sample" },
      id: `ext-${n}`,
      email: `ext${n}@other.test`,
    }));
    render(
      <WebmailNavigationRail
        {...baseProps}
        mailboxAddress="me@example.test"
        sourceAccounts={accounts}
      />,
    );
    // Primary + first 3 external = 4 visible initially.
    expect(screen.getByTestId("account-switcher-primary")).toBeTruthy();
    expect(screen.getByTestId("account-switcher-ext-1")).toBeTruthy();
    expect(screen.getByTestId("account-switcher-ext-3")).toBeTruthy();
    expect(screen.queryByTestId("account-switcher-ext-4")).toBeNull();

    const toggle = screen.getByTestId("account-switcher-toggle");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(screen.getByTestId("account-switcher-ext-4")).toBeTruthy();
    expect(screen.getByTestId("account-switcher-ext-5")).toBeTruthy();
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
  });

  it("displays full account email consistently and groups external folders with collapsed categories", async () => {
    const extAccount: SourceAccount = {
      source: { plugin_id: "sample-plugin", id: "mail", name: "Sample" },
      id: "ext-gmail",
      email: "user@example.test",
      displayName: "ShortAlias",
    };
    const requestSpy = vi
      .spyOn(mailboxApi, "mailboxRequest")
      .mockResolvedValue({
        folders: [
          { id: "TRASH", name: "Deleted Messages", special_use: "\\Trash" },
          { id: "INBOX", name: "INBOX", special_use: "\\Inbox", unseen: 3 },
          { id: "tourmail", name: "tourmail" },
          { id: "CATEGORY_SOCIAL", name: "CATEGORY_SOCIAL" },
        ],
      });

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    render(
      <QueryClientProvider client={queryClient}>
        <WebmailNavigationRail
          {...baseProps}
          activeFolder={sourceFolderKey(extAccount, "INBOX")}
          mailboxAddress="me@example.test"
          sourceAccounts={[extAccount]}
        />
      </QueryClientProvider>,
    );

    // Account switcher always shows full email rather than short displayName
    expect(
      screen.getByTestId("account-switcher-ext-gmail").textContent,
    ).toContain("user@example.test");

    await waitFor(() =>
      expect(screen.getByTestId("source-folders-system")).toBeTruthy(),
    );
    const systemButtons = screen
      .getByTestId("source-folders-system")
      .querySelectorAll("button");
    expect(systemButtons[0].getAttribute("data-testid")).toBe(
      "source-folder-INBOX",
    );
    expect(systemButtons[1].getAttribute("data-testid")).toBe(
      "source-folder-TRASH",
    );

    expect(screen.getByTestId("source-folders-custom")).toBeTruthy();
    expect(screen.getByTestId("source-folder-tourmail")).toBeTruthy();

    // Categories collapsed by default
    const catToggle = screen.getByTestId("source-categories-toggle");
    expect(catToggle.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByTestId("source-folder-CATEGORY_SOCIAL")).toBeNull();

    fireEvent.click(catToggle);
    expect(catToggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("source-folder-CATEGORY_SOCIAL")).toBeTruthy();

    requestSpy.mockRestore();
  });
});
