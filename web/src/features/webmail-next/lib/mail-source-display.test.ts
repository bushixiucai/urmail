import { describe, expect, it } from "vitest";
import {
  classifyMailSourceFolder,
  decodeHtmlEntities,
  getAccountAccent,
  getCompactAccountLabel,
  organizeMailSourceFolders,
} from "./mail-source-display";

const t = (_key: string, fallback: string) => fallback;

describe("mail-source-display helpers", () => {
  it("decodes numeric and named HTML entities safely", () => {
    expect(
      decodeHtmlEntities(
        "You&#39;re almost out &amp; &quot;ready&quot; &#x27;!",
      ),
    ).toBe(`You're almost out & "ready" '!`);
    expect(decodeHtmlEntities("")).toBe("");
    expect(decodeHtmlEntities(undefined)).toBe("");
  });

  it("compacts email labels to local-part and provides deterministic accents", () => {
    expect(getCompactAccountLabel("renkangtai@gmail.com")).toBe("renkangtai");
    expect(
      getCompactAccountLabel("very-long-mailbox-localpart@gmail.com"),
    ).toBe("very-long-mailb…");
    expect(getAccountAccent("native").dotClass).toContain("vellum");
    expect(getAccountAccent("a@gmail.com")).toEqual(
      getAccountAccent("a@gmail.com"),
    );
  });

  it("hides virtual Gmail labels, localizes system folders, and groups categories", () => {
    const organized = organizeMailSourceFolders(
      [
        { id: "CHAT", name: "CHAT", unreadCount: 0, totalCount: 0 },
        { id: "UNREAD", name: "UNREAD", unreadCount: 0, totalCount: 0 },
        { id: "Label_1", name: "tourmail", unreadCount: 0, totalCount: 0 },
        {
          id: "CATEGORY_PROMOTIONS",
          name: "CATEGORY_PROMOTIONS",
          unreadCount: 0,
          totalCount: 0,
        },
        { id: "TRASH", name: "TRASH", unreadCount: 0, totalCount: 0 },
        { id: "INBOX", name: "INBOX", unreadCount: 3, totalCount: 10 },
        { id: "IMPORTANT", name: "IMPORTANT", unreadCount: 0, totalCount: 0 },
      ],
      t,
    );

    expect(organized.system.map((f) => f.folder.id)).toEqual([
      "INBOX",
      "IMPORTANT",
      "TRASH",
    ]);
    expect(organized.system.map((f) => f.displayName)).toEqual([
      "Inbox",
      "Important",
      "Trash",
    ]);
    expect(organized.user.map((f) => f.displayName)).toEqual(["tourmail"]);
    expect(organized.categories.map((f) => f.displayName)).toEqual([
      "Promotions",
    ]);
    expect(
      classifyMailSourceFolder(
        { id: "SENT", name: "SENT", unreadCount: 0, totalCount: 0 },
        t,
      ).icon,
    ).toBe("sent");
    expect(
      classifyMailSourceFolder(
        {
          id: "Sent Messages",
          name: "Sent Messages",
          unreadCount: 0,
          totalCount: 0,
        },
        t,
      ),
    ).toMatchObject({ group: "system", icon: "sent", displayName: "Sent" });
    expect(
      classifyMailSourceFolder(
        {
          id: "Deleted Messages",
          name: "Deleted Messages",
          unreadCount: 0,
          totalCount: 0,
        },
        t,
      ),
    ).toMatchObject({ group: "system", icon: "trash", displayName: "Trash" });
  });
});
