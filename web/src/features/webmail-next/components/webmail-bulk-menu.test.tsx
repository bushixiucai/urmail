import { readFileSync } from "node:fs";
import path from "node:path";
import { createInstance } from "i18next";
import { I18nextProvider } from "react-i18next";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { getFolderDisplayName } from "../lib/folder-names";
import { WebmailMessageList, type SelectionApi } from "./webmail-message-list";
import { WebmailNavigationRail } from "./webmail-navigation-rail";

afterEach(cleanup);
const folders = [
  "INBOX",
  "Spam",
  "Drafts",
  "Sent",
  "Archive",
  "Trash",
  "Later",
  "Notes",
].map((name) => ({
  name,
  name_enc: name === "Spam" ? "b64.U3BhbQ" : name,
  delimiter: "/",
  flags: name === "Spam" ? ["\\Junk"] : [],
}));
const handlers = {
  onOpen: vi.fn(),
  onReply: vi.fn(),
  onForward: vi.fn(),
  onArchive: vi.fn(),
  onDelete: vi.fn(),
  onToggleRead: vi.fn(),
  onMoveTo: vi.fn(),
};
const messages = ["INBOX", "Trash"].map((folder_enc, i) => ({
  uid: 7,
  uid_validity: 10 + i,
  folder_enc,
  flags: [],
  from: [],
  size: 1,
  date: "",
  subject: folder_enc,
}));

for (const locale of ["zh-CN", "en"])
  test(`${locale}: folder and message menus share the translated system names and preserve exact target keys`, async () => {
    const catalogue = JSON.parse(
      readFileSync(
        path.resolve(
          __dirname,
          "../../../../../internal/i18n/locales",
          locale + ".json",
        ),
        "utf8",
      ),
    );
    const i18n = createInstance();
    await i18n.init({
      lng: locale,
      resources: { [locale]: { translation: catalogue } },
    });
    const menuFolders = folders.map((folder) => ({
      ...folder,
      displayName: getFolderDisplayName(
        folder.name_enc,
        folders,
        i18n.t.bind(i18n),
      ),
    }));
    const onBatch = vi.fn().mockResolvedValue(undefined);
    const folderAction = vi.fn();
    const translations =
      locale === "zh-CN"
        ? [
            "收件箱",
            "垃圾邮件",
            "草稿箱",
            "已发送",
            "归档",
            "已删除",
            "Later",
            "Notes",
          ]
        : [
            "Inbox",
            "Junk",
            "Drafts",
            "Sent",
            "Archive",
            "Trash",
            "Later",
            "Notes",
          ];
    render(
      <I18nextProvider i18n={i18n}>
        <WebmailNavigationRail
          isCollapsed={false}
          activeFolder="INBOX"
          folders={folders}
          onSelectFolder={vi.fn()}
          onCompose={vi.fn()}
          onFolderAction={folderAction}
        />
        <WebmailMessageList
          folderName="Inbox"
          activeFolderEnc="INBOX"
          isCrossFolder
          messages={messages}
          activeUid={null}
          onSelectMessage={vi.fn()}
          density="compact"
          order="asc"
          sort="date"
          onSortChange={vi.fn()}
          onBatch={onBatch}
          contextHandlers={handlers}
          contextFolders={menuFolders}
          moveFolders={menuFolders}
          trashEnc="Trash"
          viewportHeight={300}
        />
      </I18nextProvider>,
    );
    fireEvent.contextMenu(screen.getByTestId("nav-folder-trash"));
    expect(screen.queryByTestId("folder-menu-delete")).toBeNull();
    fireEvent.click(screen.getByTestId("folder-menu-empty"));
    expect(folderAction).toHaveBeenCalledWith(
      "expunge",
      expect.objectContaining({ nameEnc: "Trash" }),
    );
    fireEvent.contextMenu(screen.getAllByTestId("mail-row-7")[1]);
    expect(screen.getByTestId("ctx-move").textContent).toBe(
      i18n.t("webmail_next.restore_to"),
    );
    fireEvent.click(screen.getByTestId("ctx-move"));
    const submenu = screen.getByTestId("ctx-move-submenu");
    for (const name of translations.filter((name) => name !== translations[5]))
      expect(within(submenu).getByText(name)).toBeTruthy();
    fireEvent.click(within(submenu).getByText(translations[1]));
    expect(onBatch).toHaveBeenCalledWith(
      "move",
      expect.objectContaining({
        refs: [{ uid: 7, uid_validity: 11, folder_enc: "Trash" }],
      }),
      "b64.U3BhbQ",
      translations[1],
      undefined,
      undefined,
    );
    fireEvent.click(screen.getByTestId("select-all-button"));
    fireEvent.click(screen.getByTestId("bulk-move"));
    const move = screen.getByTestId("bulk-move-menu");
    for (const name of translations)
      expect(within(move).getByText(name)).toBeTruthy();
    fireEvent.click(within(move).getByText("Notes"));
    expect(onBatch).toHaveBeenLastCalledWith(
      "move",
      expect.objectContaining({
        refs: [
          { uid: 7, uid_validity: 10, folder_enc: "INBOX" },
          { uid: 7, uid_validity: 11, folder_enc: "Trash" },
        ],
      }),
      "Notes",
      "Notes",
      expect.any(Function),
      undefined,
    );
    fireEvent.contextMenu(screen.getAllByTestId("mail-row-7")[0]);
    expect(screen.queryByTestId("ctx-open")).toBeNull();
    expect(
      within(screen.getByTestId("webmail-row-context-menu")).getByText(
        i18n.t("webmail_next.selected_matching", { count: 2 }),
      ),
    ).toBeTruthy();
  });

test("all matching messages use the frozen selection instead of the loaded UIDs", async () => {
  const frozen = {
    token: "fixture",
    count: 1008,
    trash_count: 0,
    contains_probe: false,
  };
  const prepare = vi.fn().mockResolvedValue(frozen);
  const batch = vi.fn().mockResolvedValue(undefined);
  render(
    <WebmailMessageList
      activeFolderEnc="INBOX"
      folderName="Inbox"
      totalCount={1008}
      messages={[messages[0]]}
      activeUid={null}
      onSelectMessage={vi.fn()}
      onSelectMatching={prepare}
      onBatch={batch}
      density="compact"
      order="desc"
      sort="date"
      onSortChange={vi.fn()}
      viewportHeight={300}
    />,
  );
  fireEvent.click(screen.getByTestId("select-all-button"));
  fireEvent.click(screen.getByTestId("select-matching"));
  await waitFor(() =>
    expect(screen.queryByTestId("select-matching")).toBeNull(),
  );
  fireEvent.click(screen.getByTestId("bulk-read"));
  expect(batch).toHaveBeenCalledWith(
    "read",
    { snapshot: frozen, refs: undefined, label: "Inbox" },
    undefined,
    undefined,
    expect.any(Function),
    expect.any(Function),
  );
});

test("encoded bulk results prune only the matching UID generation in the default inbox", () => {
  const binding = { current: null as SelectionApi | null };
  render(
    <WebmailMessageList
      folderName="Inbox"
      activeFolderEnc="INBOX"
      uidValidity={9}
      messages={[
        { ...messages[0], folder_enc: undefined, uid_validity: undefined },
      ]}
      activeUid={null}
      onSelectMessage={vi.fn()}
      onBatch={vi.fn()}
      onBindSelection={(api) => {
        binding.current = api;
      }}
      density="compact"
      order="desc"
      sort="date"
      onSortChange={vi.fn()}
      viewportHeight={300}
    />,
  );
  act(() => binding.current?.toggle(7, false, false, "b64.SU5CT1g"));
  expect(screen.getByTestId("bulk-selected-label")).toBeTruthy();
  act(() =>
    binding.current?.remove([
      { uid: 7, uid_validity: 8, folder_enc: "b64.SU5CT1g" },
    ]),
  );
  expect(screen.getByTestId("bulk-selected-label")).toBeTruthy();
  act(() =>
    binding.current?.remove([
      { uid: 7, uid_validity: 9, folder_enc: "b64.SU5CT1g" },
    ]),
  );
  expect(screen.queryByTestId("bulk-selected-label")).toBeNull();
});
