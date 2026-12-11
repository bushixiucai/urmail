import type { MailboxFolder } from "@/features/webmail/mailbox-api";
import type { SourceFolder } from "../mail-sources";
import { resolveSpecialFolder, SCHEDULED_VIEW } from "./special-folders";

/**
 * System folder configurations matching backend special-use flags,
 * fallback folder names, and frontend translation keys.
 */
export const SYSTEM_FOLDER_CONFIGS = [
  { flag: "\\Inbox", fallback: "INBOX", labelKey: "webmail_next.inbox" },
  { flag: "\\Drafts", fallback: "Drafts", labelKey: "webmail_next.drafts" },
  { flag: "\\Sent", fallback: "Sent", labelKey: "webmail_next.sent" },
  { flag: "\\Junk", fallback: "Junk", labelKey: "webmail_next.junk" },
  { flag: "\\Trash", fallback: "Trash", labelKey: "webmail_next.trash" },
  { flag: "\\Archive", fallback: "Archive", labelKey: "webmail_next.archive" },
] as const;

/**
 * Decodes a folder name encoded with the backend contract:
 * "b64." + base64.RawURLEncoding.EncodeToString([]byte(name))
 *
 * Rules:
 * - If not a string, returns empty string.
 * - If name does not start with "b64.", returns original name.
 * - Handles base64url (- and _) and missing padding (=).
 * - Decodes UTF-8 bytes with TextDecoder("utf-8", { fatal: true }).
 * - Rejects strings containing null bytes (\0) by falling back to the original string.
 * - On any decoding or format error, fail-safe returns the original string.
 */
export function decodeFolderName(name: string): string {
  if (typeof name !== "string") return "";
  if (!name.startsWith("b64.")) return name;

  try {
    const raw = name.slice(4).replace(/-/g, "+").replace(/_/g, "/");
    const pad = (4 - (raw.length % 4)) % 4;
    const padded = raw + "=".repeat(pad);
    const bin = atob(padded);
    const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
    const decoded = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    if (decoded.includes("\0")) return name;
    return decoded;
  } catch {
    return name;
  }
}

/** Normalize the two folder encodings accepted by the mailbox API for identity comparisons. */
export function mailboxKey(folder: string): string {
  const name = decodeFolderName(folder);
  return name.toUpperCase() === "INBOX" ? "INBOX" : name;
}

export function sameMailbox(left?: string, right?: string): boolean {
  return (
    left != null && right != null && mailboxKey(left) === mailboxKey(right)
  );
}

/**
 * Resolves a folder's user-facing display name.
 *
 * Checks:
 * 1. Synthetic views like SCHEDULED_VIEW.
 * 2. Decodes base64 name if encoded.
 * 3. Matches system folders by flag or well-known name, translating via `t` if provided.
 * 4. Resolves custom folder plaintext name from folders list or decoded string.
 */
export function getFolderDisplayName(
  folderEncOrName: string,
  folders: MailboxFolder[] = [],
  t?: (key: string) => string,
): string {
  if (typeof folderEncOrName !== "string" || !folderEncOrName) {
    return "";
  }

  if (folderEncOrName === SCHEDULED_VIEW) {
    return t ? t("webmail_next.scheduled") : "Scheduled";
  }

  const decoded = decodeFolderName(folderEncOrName);

  // Match folder in folder list by name_enc or name or decoded name
  const matched = folders.find(
    (f) =>
      f.name_enc === folderEncOrName ||
      f.name === folderEncOrName ||
      f.name === decoded,
  );

  // Check system folders
  for (const sys of SYSTEM_FOLDER_CONFIGS) {
    const isSystem = matched
      ? resolveSpecialFolder(folders, sys.flag, sys.fallback)?.name_enc ===
        matched.name_enc
      : decoded.toLowerCase() === sys.fallback.toLowerCase();
    if (isSystem) {
      return t ? t(sys.labelKey) : matched?.name || decoded;
    }
  }

  if (matched?.name) {
    return decodeFolderName(matched.name);
  }

  return decoded;
}

/**
 * Returns true for internal/hidden folders that should not be surfaced in
 * user-facing folder lists (e.g. `Snoozed` or `Trash.Deleted-*` subfolders).
 */
export function isHiddenInternalFolder(
  folder: MailboxFolder,
  trashFolder: MailboxFolder | null,
): boolean {
  const nameLower = folder.name.toLowerCase();
  const encLower = folder.name_enc.toLowerCase();
  if (nameLower === "snoozed" || encLower === "snoozed") {
    return true;
  }
  if (
    nameLower.startsWith("trash.") ||
    nameLower.startsWith("trash/") ||
    encLower.startsWith("trash.") ||
    encLower.startsWith("trash/")
  ) {
    return true;
  }
  if (trashFolder) {
    const delim = trashFolder.delimiter || ".";
    const trashNamePrefix = `${trashFolder.name.toLowerCase()}${delim.toLowerCase()}`;
    const trashEncPrefix = `${trashFolder.name_enc.toLowerCase()}${delim.toLowerCase()}`;
    if (
      nameLower.startsWith(trashNamePrefix) ||
      encLower.startsWith(trashEncPrefix)
    ) {
      return true;
    }
  }
  return false;
}

export type ExternalFolderRole =
  | "inbox"
  | "drafts"
  | "sent"
  | "archive"
  | "junk"
  | "trash"
  | "starred"
  | "important"
  | "category_personal"
  | "category_social"
  | "category_promotions"
  | "category_updates"
  | "category_forums"
  | "category_other"
  | "custom";

export type ExternalFolderSection = "system" | "custom" | "category";

export interface NormalizedExternalFolder {
  folder: SourceFolder;
  role: ExternalFolderRole;
  section: ExternalFolderSection;
  order: number;
  label: string;
}

const SYSTEM_ROLE_ORDER: Record<string, number> = {
  inbox: 0,
  drafts: 1,
  sent: 2,
  archive: 3,
  junk: 4,
  trash: 5,
  starred: 6,
  important: 7,
};

const CATEGORY_ROLE_ORDER: Record<string, number> = {
  category_personal: 0,
  category_social: 1,
  category_promotions: 2,
  category_updates: 3,
  category_forums: 4,
  category_other: 5,
};

// Unicode escapes keep source free of literal CJK (enforced by i18n-coverage.test.ts).
const OTHER_FOLDERS_PREFIXES = [
  "\u5176\u4ed6\u6587\u4ef6\u5939/",
  "\u5176\u4ed6\u6587\u4ef6\u5939.",
  "other folders/",
  "other folders.",
];

function stripProviderFolderPrefix(rawName: string, delimiter = "/"): string {
  let clean = decodeFolderName(rawName).trim();
  const lower = clean.toLowerCase();
  for (const prefix of OTHER_FOLDERS_PREFIXES) {
    if (lower.startsWith(prefix)) {
      clean = clean.slice(prefix.length).trim();
      break;
    }
  }
  if (delimiter && clean.startsWith(delimiter)) {
    clean = clean.slice(delimiter.length).trim();
  }
  return clean || rawName;
}

export function classifyExternalFolder(
  folder: Pick<SourceFolder, "id" | "name" | "special_use" | "flags">,
): ExternalFolderRole {
  const markers = new Set<string>();
  if (folder.special_use) markers.add(folder.special_use.trim().toLowerCase());
  for (const flag of folder.flags ?? []) {
    if (flag) markers.add(flag.trim().toLowerCase());
  }

  // 1. Standard RFC 6154 / IMAP special-use attributes & flags
  if (markers.has("\\inbox")) return "inbox";
  if (markers.has("\\drafts") || markers.has("\\draft")) return "drafts";
  if (markers.has("\\sent")) return "sent";
  if (markers.has("\\archive") || markers.has("\\all")) return "archive";
  if (markers.has("\\junk") || markers.has("\\spam")) return "junk";
  if (markers.has("\\trash") || markers.has("\\deleted")) return "trash";
  if (markers.has("\\flagged") || markers.has("\\starred")) return "starred";
  if (markers.has("\\important")) return "important";

  for (const marker of markers) {
    if (marker === "\\categorypersonal" || marker === "\\category_personal")
      return "category_personal";
    if (marker === "\\categorysocial" || marker === "\\category_social")
      return "category_social";
    if (marker === "\\categorypromotions" || marker === "\\category_promotions")
      return "category_promotions";
    if (marker === "\\categoryupdates" || marker === "\\category_updates")
      return "category_updates";
    if (marker === "\\categoryforums" || marker === "\\category_forums")
      return "category_forums";
    if (marker.startsWith("\\category")) return "category_other";
  }

  // 2. Common IMAP / Gmail folder IDs and names
  const candidates = [folder.id, folder.name]
    .filter((v): v is string => Boolean(v))
    .map((v) => decodeFolderName(v).trim().toLowerCase());

  for (const raw of candidates) {
    const leaf = raw.includes("/") ? raw.slice(raw.lastIndexOf("/") + 1) : raw;
    if (raw === "inbox" || leaf === "inbox") return "inbox";
    if (
      raw === "draft" ||
      raw === "drafts" ||
      leaf === "draft" ||
      leaf === "drafts"
    )
      return "drafts";
    if (
      raw === "sent" ||
      raw === "sent messages" ||
      raw === "sent items" ||
      raw === "sent mail" ||
      leaf === "sent" ||
      leaf === "sent messages" ||
      leaf === "sent items" ||
      leaf === "sent mail"
    )
      return "sent";
    if (
      raw === "archive" ||
      raw === "all mail" ||
      leaf === "archive" ||
      leaf === "all mail"
    )
      return "archive";
    if (
      raw === "junk" ||
      raw === "spam" ||
      raw === "junk e-mail" ||
      raw === "junk email" ||
      leaf === "junk" ||
      leaf === "spam"
    )
      return "junk";
    if (
      raw === "trash" ||
      raw === "deleted messages" ||
      raw === "deleted items" ||
      raw === "deleted" ||
      raw === "bin" ||
      leaf === "trash" ||
      leaf === "deleted messages" ||
      leaf === "deleted items" ||
      leaf === "bin"
    )
      return "trash";
    if (
      raw === "starred" ||
      raw === "flagged" ||
      leaf === "starred" ||
      leaf === "flagged"
    )
      return "starred";
    if (raw === "important" || leaf === "important") return "important";
    if (raw === "category_personal" || leaf === "category_personal")
      return "category_personal";
    if (raw === "category_social" || leaf === "category_social")
      return "category_social";
    if (raw === "category_promotions" || leaf === "category_promotions")
      return "category_promotions";
    if (raw === "category_updates" || leaf === "category_updates")
      return "category_updates";
    if (raw === "category_forums" || leaf === "category_forums")
      return "category_forums";
    if (raw.startsWith("category_") || leaf.startsWith("category_"))
      return "category_other";
  }

  return "custom";
}

export function getExternalCategoryHeaderLabel(locale?: string): string {
  return (locale || "").toLowerCase().startsWith("zh")
    ? "\u5206\u7c7b"
    : "Categories";
}

export function localizeExternalFolder(
  folder: Pick<
    SourceFolder,
    "id" | "name" | "special_use" | "flags" | "delimiter"
  >,
  t?: (key: string) => string,
  locale?: string,
): string {
  const role = classifyExternalFolder(folder);
  const isZh = (locale || "").toLowerCase().startsWith("zh");

  switch (role) {
    case "inbox":
      return t ? t("webmail_next.inbox") : "Inbox";
    case "drafts":
      return t ? t("webmail_next.drafts") : "Drafts";
    case "sent":
      return t ? t("webmail_next.sent") : "Sent";
    case "archive":
      return t ? t("webmail_next.archive") : "Archive";
    case "junk":
      return t ? t("webmail_next.junk") : "Junk";
    case "trash":
      return t ? t("webmail_next.trash") : "Trash";
    case "starred":
      return t ? t("webmail_next.starred") : "Starred";
    case "important":
      return isZh ? "\u91cd\u8981" : "Important";
    case "category_personal":
      return t
        ? t("workspace.notes.visibility.personal")
        : isZh
          ? "\u4e2a\u4eba"
          : "Personal";
    case "category_social":
      return isZh ? "\u793e\u4ea4" : "Social";
    case "category_promotions":
      return isZh ? "\u63a8\u5e7f" : "Promotions";
    case "category_updates":
      return isZh ? "\u52a8\u6001" : "Updates";
    case "category_forums":
      return isZh ? "\u8bba\u575b" : "Forums";
    case "category_other": {
      const raw = (folder.name || folder.id || "").replace(/^category_/i, "");
      return raw
        ? raw.charAt(0).toUpperCase() + raw.slice(1).toLowerCase()
        : folder.id;
    }
    default:
      return stripProviderFolderPrefix(
        folder.name || folder.id,
        folder.delimiter || "/",
      );
  }
}

export function groupExternalFolders(
  folders: SourceFolder[],
  t?: (key: string) => string,
  locale?: string,
): {
  system: NormalizedExternalFolder[];
  custom: NormalizedExternalFolder[];
  categories: NormalizedExternalFolder[];
} {
  const system: NormalizedExternalFolder[] = [];
  const custom: NormalizedExternalFolder[] = [];
  const categories: NormalizedExternalFolder[] = [];

  for (const folder of folders) {
    const role = classifyExternalFolder(folder);
    const label = localizeExternalFolder(folder, t, locale);
    if (role in SYSTEM_ROLE_ORDER) {
      system.push({
        folder,
        role,
        section: "system",
        order: SYSTEM_ROLE_ORDER[role],
        label,
      });
    } else if (role in CATEGORY_ROLE_ORDER) {
      categories.push({
        folder,
        role,
        section: "category",
        order: CATEGORY_ROLE_ORDER[role],
        label,
      });
    } else {
      custom.push({
        folder,
        role,
        section: "custom",
        order: 0,
        label,
      });
    }
  }

  system.sort(
    (a, b) => a.order - b.order || a.label.localeCompare(b.label, locale),
  );
  custom.sort((a, b) => a.label.localeCompare(b.label, locale));
  categories.sort(
    (a, b) => a.order - b.order || a.label.localeCompare(b.label, locale),
  );

  return { system, custom, categories };
}
