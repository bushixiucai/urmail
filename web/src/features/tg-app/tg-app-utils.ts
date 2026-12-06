import type { TFunction } from "i18next";
import { formatH23DateTime } from "@/lib/format-h23";
import type { TgFolder } from "./tg-app-api";

export const TG_SAFE_TOP =
  "max(var(--tg-safe-top, 0px), env(safe-area-inset-top, 0px))";

export const TG_SAFE_BOTTOM =
  "max(var(--tg-safe-bottom, 0px), env(safe-area-inset-bottom, 0px))";

export interface SenderVisual {
  name: string;
  email: string;
  initial: string;
  avatarBg: string;
}

const AVATAR_COLORS = [
  "#2563eb",
  "#0891b2",
  "#059669",
  "#d97706",
  "#dc2626",
  "#7c3aed",
  "#db2777",
  "#4f46e5",
];

export function parseSenderVisual(rawFrom: string): SenderVisual {
  const trimmed = (rawFrom || "").trim();
  if (!trimmed) {
    return { name: "?", email: "", initial: "?", avatarBg: AVATAR_COLORS[0] };
  }
  const match = trimmed.match(/^(?:"?([^"<]+)"?\s*)?<([^>]+)>$/);
  const name = (match?.[1] ?? "").trim();
  const email = (match?.[2] ?? trimmed).trim();
  const display = name || email;
  const firstChar = Array.from(display)[0] ?? "?";
  let hash = 0;
  for (let i = 0; i < email.length; i += 1) {
    hash = (hash * 31 + email.charCodeAt(i)) | 0;
  }
  const avatarBg = AVATAR_COLORS[Math.abs(hash) % AVATAR_COLORS.length];
  return {
    name: display,
    email,
    initial: firstChar.toUpperCase(),
    avatarBg,
  };
}

export function formatRelativeMailTime(
  iso: string | undefined,
  t: TFunction,
): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const now = new Date();
  const startOfToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
  ).getTime();
  const startOfMsgDay = new Date(
    d.getFullYear(),
    d.getMonth(),
    d.getDate(),
  ).getTime();
  const diffDays = Math.round((startOfToday - startOfMsgDay) / 86_400_000);
  const pad2 = (n: number) => String(n).padStart(2, "0");

  if (diffDays === 0) {
    return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  }
  if (diffDays === 1) {
    return t("tg_app.time_yesterday", { defaultValue: "昨天" });
  }
  if (d.getFullYear() === now.getFullYear()) {
    return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  }
  return `${d.getFullYear()}/${pad2(d.getMonth() + 1)}/${pad2(d.getDate())}`;
}

export function formatMailDetailDate(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return formatH23DateTime(d);
}

export function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 1024)
    return `${Math.max(0, Math.round(bytes || 0))} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function getFolderUnread(folder: TgFolder): number {
  if (typeof folder.unseen === "number") return folder.unseen;
  if (typeof folder.unread === "number") return folder.unread;
  return 0;
}

type StandardFolderKey =
  "inbox" | "sent" | "drafts" | "archive" | "junk" | "trash" | null;

function detectStandardFolder(folder: TgFolder): StandardFolderKey {
  const flags = (folder.flags ?? []).map((f) => f.toLowerCase().trim());
  if (flags.includes("\\sent")) return "sent";
  if (flags.includes("\\drafts")) return "drafts";
  if (flags.includes("\\archive")) return "archive";
  if (flags.includes("\\junk")) return "junk";
  if (flags.includes("\\trash")) return "trash";

  const lower = folder.name.toLowerCase().trim();
  if (lower === "inbox") return "inbox";
  if (lower === "sent" || lower === "sent messages" || lower === "sent items")
    return "sent";
  if (lower === "drafts" || lower === "draft") return "drafts";
  if (lower === "archive" || lower === "archived") return "archive";
  if (lower === "junk" || lower === "spam" || lower === "junk e-mail")
    return "junk";
  if (
    lower === "trash" ||
    lower === "deleted items" ||
    lower === "deleted messages"
  )
    return "trash";
  return null;
}

const FOLDER_ORDER: Record<Exclude<StandardFolderKey, null>, number> = {
  inbox: 0,
  sent: 1,
  drafts: 2,
  archive: 3,
  junk: 4,
  trash: 5,
};

export function sortFoldersForMobile(folders: TgFolder[]): TgFolder[] {
  return [...folders].sort((a, b) => {
    const ka = detectStandardFolder(a);
    const kb = detectStandardFolder(b);
    const oa = ka ? FOLDER_ORDER[ka] : 100;
    const ob = kb ? FOLDER_ORDER[kb] : 100;
    if (oa !== ob) return oa - ob;
    return a.name.localeCompare(b.name);
  });
}

function findFolderMeta(folderName: string, folders?: TgFolder[]): TgFolder {
  const lower = folderName.toLowerCase().trim();
  const match = folders?.find((f) => f.name.toLowerCase().trim() === lower);
  return match ?? { name: folderName };
}

export function isSentOrDraftsFolder(
  folderName: string,
  folders?: TgFolder[],
): boolean {
  const kind = detectStandardFolder(findFolderMeta(folderName, folders));
  return kind === "sent" || kind === "drafts";
}

export function isDraftsFolder(
  folderName: string,
  folders?: TgFolder[],
): boolean {
  return detectStandardFolder(findFolderMeta(folderName, folders)) === "drafts";
}

export function isArchiveFolder(
  folderName: string,
  folders?: TgFolder[],
): boolean {
  return (
    detectStandardFolder(findFolderMeta(folderName, folders)) === "archive"
  );
}

export function isSpamFolder(
  folderName: string,
  folders?: TgFolder[],
): boolean {
  return detectStandardFolder(findFolderMeta(folderName, folders)) === "junk";
}

export function localizeFolderName(
  folder: TgFolder | string,
  t: TFunction,
): string {
  const f: TgFolder = typeof folder === "string" ? { name: folder } : folder;
  switch (detectStandardFolder(f)) {
    case "inbox":
      return t("tg_app.folder_inbox", { defaultValue: "收件箱" });
    case "sent":
      return t("tg_app.folder_sent", { defaultValue: "已发送" });
    case "drafts":
      return t("tg_app.folder_drafts", { defaultValue: "草稿" });
    case "archive":
      return t("tg_app.folder_archive", { defaultValue: "归档" });
    case "junk":
      return t("tg_app.folder_junk", { defaultValue: "垃圾邮件" });
    case "trash":
      return t("tg_app.folder_trash", { defaultValue: "已删除" });
    default:
      return f.name;
  }
}

export function buildSandboxedEmailSrcDoc(
  htmlFragment: string,
  opts: {
    dark: boolean;
    allowRemoteImages: boolean;
    bgColor?: string;
    textColor?: string;
    linkColor?: string;
  },
): string {
  const imgSrc = opts.allowRemoteImages ? "'self' https: http: data:" : "data:";
  const csp = [
    "default-src 'none'",
    `img-src ${imgSrc}`,
    "style-src 'unsafe-inline'",
    "font-src 'none'",
    "connect-src 'none'",
    "base-uri 'none'",
    "form-action 'none'",
    "frame-src 'none'",
    "media-src 'none'",
    "object-src 'none'",
    "script-src 'none'",
  ].join("; ");

  const bg = opts.bgColor || (opts.dark ? "#17212b" : "#ffffff");
  const fg = opts.textColor || (opts.dark ? "#e8eef5" : "#18181b");
  const link = opts.linkColor || (opts.dark ? "#6ab2f2" : "#2563eb");

  // Note: many marketing HTML emails specify explicit light backgrounds with dark text;
  // in dark mode we keep a gentle readable surface while letting transparent emails blend in.
  return `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1">
<meta http-equiv="Content-Security-Policy" content="${csp}">
<base target="_blank">
<style>
  :root { color-scheme: ${opts.dark ? "dark" : "light"}; }
  html, body {
    margin: 0;
    padding: 0;
    height: auto !important;
    min-height: 0 !important;
    overflow-y: visible !important;
    background: ${bg};
    color: ${fg};
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
    font-size: 15px;
    line-height: 1.6;
    word-wrap: break-word;
    overflow-wrap: anywhere;
    -webkit-text-size-adjust: 100%;
  }
  body {
    padding: 12px 14px 18px;
    box-sizing: border-box;
    max-width: 100vw;
  }
  .urmail-email-wrap {
    width: 100%;
    overflow-x: auto;
    overflow-y: visible;
  }
  a { color: ${link}; }
  img { max-width: 100% !important; height: auto !important; }
  table { max-width: 100% !important; border-collapse: collapse; }
  pre, code { white-space: pre-wrap; word-break: break-word; font-size: 13px; }
  blockquote {
    margin: 8px 0;
    padding: 4px 0 4px 12px;
    border-left: 3px solid rgba(128,128,128,0.4);
    opacity: 0.85;
  }
</style>
</head>
<body><div class="urmail-email-wrap">${htmlFragment}</div></body>
</html>`;
}
