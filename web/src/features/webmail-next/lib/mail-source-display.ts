import type { MailSourceFolder } from "../extensions/types";

export type MailSourceFolderGroup = "system" | "user" | "category";

export type MailSourceFolderIcon =
  | "inbox"
  | "star"
  | "important"
  | "drafts"
  | "sent"
  | "archive"
  | "spam"
  | "trash"
  | "category"
  | "folder";

export interface ClassifiedMailSourceFolder {
  folder: MailSourceFolder;
  displayName: string;
  group: MailSourceFolderGroup;
  icon: MailSourceFolderIcon;
  order: number;
}

export interface OrganizedMailSourceFolders {
  system: ClassifiedMailSourceFolder[];
  user: ClassifiedMailSourceFolder[];
  categories: ClassifiedMailSourceFolder[];
}

export interface AccountAccent {
  dotClass: string;
  pillClass: string;
}

const ACCOUNT_ACCENTS: AccountAccent[] = [
  {
    dotClass: "bg-emerald-500",
    pillClass:
      "bg-emerald-500/10 text-emerald-700 border-emerald-500/20 dark:text-emerald-300",
  },
  {
    dotClass: "bg-sky-500",
    pillClass: "bg-sky-500/10 text-sky-700 border-sky-500/20 dark:text-sky-300",
  },
  {
    dotClass: "bg-violet-500",
    pillClass:
      "bg-violet-500/10 text-violet-700 border-violet-500/20 dark:text-violet-300",
  },
  {
    dotClass: "bg-amber-500",
    pillClass:
      "bg-amber-500/10 text-amber-700 border-amber-500/20 dark:text-amber-300",
  },
  {
    dotClass: "bg-rose-500",
    pillClass:
      "bg-rose-500/10 text-rose-700 border-rose-500/20 dark:text-rose-300",
  },
  {
    dotClass: "bg-teal-500",
    pillClass:
      "bg-teal-500/10 text-teal-700 border-teal-500/20 dark:text-teal-300",
  },
];

const NATIVE_ACCENT: AccountAccent = {
  dotClass: "bg-[var(--vellum-ink-secondary)]",
  pillClass:
    "bg-[var(--vellum-ground)] text-[var(--vellum-ink-secondary)] border-[var(--vellum-border)]",
};

const HIDDEN_FOLDER_IDS = new Set([
  "CHAT",
  "UNREAD",
  "YELLOW_STAR",
  "ORANGE_STAR",
  "RED_STAR",
  "PURPLE_STAR",
  "BLUE_STAR",
  "GREEN_STAR",
  "RED_BANG",
  "ORANGE_GUILLEMET",
  "YELLOW_BANG",
  "GREEN_CHECK",
  "BLUE_INFO",
  "PURPLE_QUESTION",
]);

const NAMED_ENTITIES: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: " ",
};

/**
 * Decodes HTML entities (e.g. `&#39;`, `&amp;`, `&quot;`) into plain text
 * without ever interpreting markup.
 */
export function decodeHtmlEntities(text?: string | null): string {
  if (!text) return "";
  return text.replace(
    /&(#x[0-9a-fA-F]+|#[0-9]+|[a-zA-Z]+);/g,
    (full, entity: string) => {
      if (entity.startsWith("#x") || entity.startsWith("#X")) {
        const code = Number.parseInt(entity.slice(2), 16);
        return Number.isFinite(code) && code > 0 && code <= 0x10ffff
          ? String.fromCodePoint(code)
          : full;
      }
      if (entity.startsWith("#")) {
        const code = Number.parseInt(entity.slice(1), 10);
        return Number.isFinite(code) && code > 0 && code <= 0x10ffff
          ? String.fromCodePoint(code)
          : full;
      }
      const mapped = NAMED_ENTITIES[entity.toLowerCase()];
      return mapped ?? full;
    },
  );
}

/**
 * Returns deterministic subtle accent classes for an account identifier or email.
 */
export function getAccountAccent(key: string): AccountAccent {
  if (!key || key === "native") return NATIVE_ACCENT;
  let hash = 0;
  for (let i = 0; i < key.length; i++) {
    hash = (hash * 31 + key.charCodeAt(i)) >>> 0;
  }
  return ACCOUNT_ACCENTS[hash % ACCOUNT_ACCENTS.length] ?? NATIVE_ACCENT;
}

/**
 * Compacts an external account label for inline list badges while keeping full
 * address available in tooltips.
 */
export function getCompactAccountLabel(label: string): string {
  const trimmed = label.trim();
  if (!trimmed) return "";
  const at = trimmed.indexOf("@");
  if (at > 0) {
    const local = trimmed.slice(0, at);
    return local.length > 16 ? `${local.slice(0, 15)}…` : local;
  }
  return trimmed.length > 16 ? `${trimmed.slice(0, 15)}…` : trimmed;
}

export function isHiddenMailSourceFolder(folder: MailSourceFolder): boolean {
  return HIDDEN_FOLDER_IDS.has(folder.id.trim().toUpperCase());
}

type TranslateFn = (key: string, fallback: string) => string;

export function classifyMailSourceFolder(
  folder: MailSourceFolder,
  t: TranslateFn,
): ClassifiedMailSourceFolder {
  const su = (folder.specialUse ?? "").trim().toLowerCase();
  const idUpper = folder.id.trim().toUpperCase();
  const nameUpper = folder.name.trim().toUpperCase();

  if (su === "\\inbox" || idUpper === "INBOX" || nameUpper === "INBOX") {
    return {
      folder,
      displayName: t("webmail_next.folder_inbox", "Inbox"),
      group: "system",
      icon: "inbox",
      order: 1,
    };
  }
  if (su === "\\flagged" || idUpper === "STARRED" || nameUpper === "STARRED") {
    return {
      folder,
      displayName: t("webmail_next.external_mail.folder_starred", "Starred"),
      group: "system",
      icon: "star",
      order: 2,
    };
  }
  if (
    su === "\\important" ||
    idUpper === "IMPORTANT" ||
    nameUpper === "IMPORTANT"
  ) {
    return {
      folder,
      displayName: t(
        "webmail_next.external_mail.folder_important",
        "Important",
      ),
      group: "system",
      icon: "important",
      order: 3,
    };
  }
  if (
    su === "\\drafts" ||
    idUpper === "DRAFT" ||
    idUpper === "DRAFTS" ||
    nameUpper === "DRAFTS"
  ) {
    return {
      folder,
      displayName: t("webmail_next.folder_drafts", "Drafts"),
      group: "system",
      icon: "drafts",
      order: 4,
    };
  }
  if (
    su === "\\sent" ||
    idUpper === "SENT" ||
    idUpper === "SENT MESSAGES" ||
    nameUpper === "SENT" ||
    nameUpper === "SENT ITEMS" ||
    nameUpper === "SENT MAIL" ||
    nameUpper === "SENT MESSAGES"
  ) {
    return {
      folder,
      displayName: t("webmail_next.folder_sent", "Sent"),
      group: "system",
      icon: "sent",
      order: 5,
    };
  }
  if (su === "\\archive" || idUpper === "ARCHIVE" || nameUpper === "ARCHIVE") {
    return {
      folder,
      displayName: t("webmail_next.folder_archive", "Archive"),
      group: "system",
      icon: "archive",
      order: 6,
    };
  }
  if (
    su === "\\junk" ||
    idUpper === "SPAM" ||
    idUpper === "JUNK" ||
    idUpper === "JUNK MESSAGES" ||
    nameUpper === "SPAM" ||
    nameUpper === "JUNK EMAIL" ||
    nameUpper === "JUNK MESSAGES"
  ) {
    return {
      folder,
      displayName: t("webmail_next.folder_spam", "Spam"),
      group: "system",
      icon: "spam",
      order: 7,
    };
  }
  if (
    su === "\\trash" ||
    idUpper === "TRASH" ||
    idUpper === "DELETED MESSAGES" ||
    nameUpper === "TRASH" ||
    nameUpper === "DELETED ITEMS" ||
    nameUpper === "DELETED MESSAGES"
  ) {
    return {
      folder,
      displayName: t("webmail_next.folder_trash", "Trash"),
      group: "system",
      icon: "trash",
      order: 8,
    };
  }

  if (
    su.startsWith("\\category") ||
    idUpper.startsWith("CATEGORY_") ||
    nameUpper.startsWith("CATEGORY_")
  ) {
    const key = idUpper.startsWith("CATEGORY_") ? idUpper : nameUpper;
    const categoryNames: Record<string, [string, string, number]> = {
      CATEGORY_PERSONAL: [
        "webmail_next.external_mail.category_personal",
        "Primary",
        10,
      ],
      CATEGORY_SOCIAL: [
        "webmail_next.external_mail.category_social",
        "Social",
        11,
      ],
      CATEGORY_PROMOTIONS: [
        "webmail_next.external_mail.category_promotions",
        "Promotions",
        12,
      ],
      CATEGORY_UPDATES: [
        "webmail_next.external_mail.category_updates",
        "Updates",
        13,
      ],
      CATEGORY_FORUMS: [
        "webmail_next.external_mail.category_forums",
        "Forums",
        14,
      ],
    };
    const meta = categoryNames[key];
    return {
      folder,
      displayName: meta
        ? t(meta[0], meta[1])
        : folder.name.replace(/^CATEGORY_/i, ""),
      group: "category",
      icon: "category",
      order: meta ? meta[2] : 20,
    };
  }

  return {
    folder,
    displayName: folder.name,
    group: "user",
    icon: "folder",
    order: 100,
  };
}

export function organizeMailSourceFolders(
  folders: MailSourceFolder[],
  t: TranslateFn,
): OrganizedMailSourceFolders {
  const system: ClassifiedMailSourceFolder[] = [];
  const user: ClassifiedMailSourceFolder[] = [];
  const categories: ClassifiedMailSourceFolder[] = [];

  for (const folder of folders) {
    if (isHiddenMailSourceFolder(folder)) continue;
    const classified = classifyMailSourceFolder(folder, t);
    if (classified.group === "system") {
      system.push(classified);
    } else if (classified.group === "category") {
      categories.push(classified);
    } else {
      user.push(classified);
    }
  }

  system.sort((a, b) => a.order - b.order);
  categories.sort((a, b) => a.order - b.order);
  user.sort((a, b) =>
    a.displayName.localeCompare(b.displayName, undefined, {
      sensitivity: "base",
    }),
  );

  return { system, user, categories };
}
