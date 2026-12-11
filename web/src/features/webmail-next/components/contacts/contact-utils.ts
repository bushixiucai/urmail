import { useContext } from "react";
import { QueryClientContext, type QueryClient } from "@tanstack/react-query";
import type { CorporateContact } from "@/features/webmail/mailbox-api";
import type {
  ContactAddress,
  ContactDraft,
  PeopleContact,
  RecentRecipient,
} from "@/features/webmail/mailbox-people-api";

export type ContactsViewMode =
  "all" | "recent" | "duplicates" | "corporate" | "group";

export type ContactsSortBy = "name" | "company" | "updated";

export const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ#".split("");

const PINYIN_LETTERS = "ABCDEFGHJKLMNOPQRSTWXYZ".split("");
const PINYIN_BOUNDARY = [
  0x963f, 0x82ad, 0x64e6, 0x642d, 0x86fe, 0x53d1, 0x5676, 0x54c8, 0x51fb,
  0x5580, 0x62c9, 0x5988, 0x62ff, 0x54e6, 0x556a, 0x671f, 0x7136, 0x6492,
  0x584c, 0x6316, 0x6614, 0x538b, 0x531d,
].map((code) => String.fromCharCode(code));

// String#localeCompare(locale, options) 每次调用都会重新构造 Collator，
// 排序 1000 个联系人时是主要开销；这里复用同一个实例。
let pinyinCollator: Intl.Collator | null = null;
let pinyinBaseCollator: Intl.Collator | null = null;
function getPinyinCollator(): Intl.Collator {
  return (pinyinCollator ??= new Intl.Collator("zh-CN-u-co-pinyin"));
}
function getPinyinBaseCollator(): Intl.Collator {
  return (pinyinBaseCollator ??= new Intl.Collator("zh-CN-u-co-pinyin", {
    sensitivity: "base",
  }));
}

const pinyinInitialCache = new Map<string, string>();

function getPinyinInitial(ch: string): string | null {
  if (!/[\u4e00-\u9fff]/.test(ch)) return null;
  const cached = pinyinInitialCache.get(ch);
  if (cached) return cached;
  const collator = getPinyinCollator();
  let initial = "A";
  for (let i = PINYIN_BOUNDARY.length - 1; i >= 0; i--) {
    if (collator.compare(ch, PINYIN_BOUNDARY[i]) >= 0) {
      initial = PINYIN_LETTERS[i];
      break;
    }
  }
  pinyinInitialCache.set(ch, initial);
  return initial;
}

export const MAX_AVATAR_BYTES = 48 * 1024;
export const MAX_AVATAR_DIM = 192;

export function useOptionalQueryClient(): QueryClient | null {
  return useContext(QueryClientContext) ?? null;
}

export async function invalidateContactsCaches(
  client: QueryClient | null,
): Promise<void> {
  if (!client) return;
  await Promise.all([
    client.invalidateQueries({ queryKey: ["people-contacts"] }),
    client.invalidateQueries({ queryKey: ["people-groups"] }),
    client.invalidateQueries({ queryKey: ["people-group"] }),
    client.invalidateQueries({ queryKey: ["contact-duplicates"] }),
    client.invalidateQueries({ queryKey: ["recent-recipients"] }),
  ]);
}

export function getContactTitle(
  c: { display_name?: string; emails?: { address?: string }[] },
  fallback: string,
): string {
  const name = c.display_name?.trim();
  if (name) return name;
  const email = c.emails?.[0]?.address?.trim();
  if (email) return email;
  return fallback;
}

export function getAlphabetBucket(c: PeopleContact): string {
  const label = c.display_name?.trim() || c.emails?.[0]?.address?.trim() || "#";
  const rawFirst = label.charAt(0) || "#";
  const upper = rawFirst.toUpperCase();
  if (/[A-Z]/.test(upper)) return upper;
  return getPinyinInitial(rawFirst) ?? "#";
}

// 工作台与列表窗格对同一份 contacts 各排一次序；单项缓存避免重复排序。
let lastSort: {
  contacts: PeopleContact[];
  sortBy: ContactsSortBy;
  result: PeopleContact[];
} | null = null;

export function sortContacts(
  contacts: PeopleContact[],
  sortBy: ContactsSortBy,
): PeopleContact[] {
  if (
    lastSort &&
    lastSort.contacts === contacts &&
    lastSort.sortBy === sortBy
  ) {
    return lastSort.result;
  }
  const result = sortContactsUncached(contacts, sortBy);
  lastSort = { contacts, sortBy, result };
  return result;
}

function sortContactsUncached(
  contacts: PeopleContact[],
  sortBy: ContactsSortBy,
): PeopleContact[] {
  if (sortBy === "updated") {
    return [...contacts].sort((a, b) => {
      const timeA = Date.parse(a.updated_at || a.created_at || "") || 0;
      const timeB = Date.parse(b.updated_at || b.created_at || "") || 0;
      if (timeB !== timeA) return timeB - timeA;
      return b.id - a.id;
    });
  }
  const collator = getPinyinBaseCollator();
  // 先算好排序键（trim / 标题只算一次），再排序。
  const keyed = contacts.map((contact) => ({
    contact,
    org: (contact.organization || "").trim(),
    title: getContactTitle(contact, ""),
  }));
  if (sortBy === "company") {
    keyed.sort((a, b) => {
      if (a.org && !b.org) return -1;
      if (!a.org && b.org) return 1;
      const orgCmp = collator.compare(a.org, b.org);
      if (orgCmp !== 0) return orgCmp;
      return collator.compare(a.title, b.title);
    });
  } else {
    keyed.sort((a, b) => collator.compare(a.title, b.title));
  }
  return keyed.map((entry) => entry.contact);
}

function escapeVCardValue(val: string): string {
  return val
    .replace(/\\/g, "\\\\")
    .replace(/\n/g, "\\n")
    .replace(/;/g, "\\;")
    .replace(/,/g, "\\,");
}

function vCardTypeParam(label?: string): string {
  const normalized = (label || "").trim().toLowerCase();
  if (normalized === "home") return "HOME";
  if (normalized === "mobile" || normalized === "cell") return "CELL";
  if (normalized === "work") return "WORK";
  return "OTHER";
}

export function contactsToVcf(contacts: PeopleContact[]): string {
  const lines: string[] = [];
  for (const c of contacts) {
    const fn =
      c.display_name?.trim() ||
      [c.given_name, c.family_name].filter(Boolean).join(" ").trim() ||
      c.emails?.[0]?.address?.trim() ||
      "Contact";
    lines.push("BEGIN:VCARD", "VERSION:3.0");
    lines.push(`UID:urmail-contact-${c.id}`);
    lines.push(`FN:${escapeVCardValue(fn)}`);
    lines.push(
      `N:${escapeVCardValue(c.family_name || "")};${escapeVCardValue(c.given_name || "")};;;`,
    );
    if (c.organization || c.department) {
      lines.push(
        `ORG:${escapeVCardValue(c.organization || "")}${c.department ? `;${escapeVCardValue(c.department)}` : ""}`,
      );
    }
    if (c.job_title) {
      lines.push(`TITLE:${escapeVCardValue(c.job_title)}`);
    }
    for (const em of c.emails || []) {
      const addr = em.address?.trim();
      if (!addr) continue;
      lines.push(`EMAIL;TYPE=${vCardTypeParam(em.label)}:${addr}`);
    }
    for (const ph of c.phones || []) {
      const num = ph.number?.trim();
      if (!num) continue;
      lines.push(`TEL;TYPE=${vCardTypeParam(ph.label)}:${num}`);
    }
    for (const addr of c.addresses || []) {
      const hasAny =
        addr.street ||
        addr.city ||
        addr.region ||
        addr.postal_code ||
        addr.country;
      if (!hasAny) continue;
      lines.push(
        `ADR;TYPE=${vCardTypeParam(addr.label)}:;;${escapeVCardValue(addr.street || "")};${escapeVCardValue(addr.city || "")};${escapeVCardValue(addr.region || "")};${escapeVCardValue(addr.postal_code || "")};${escapeVCardValue(addr.country || "")}`,
      );
    }
    if (c.birthday) {
      lines.push(`BDAY:${c.birthday}`);
    }
    if (c.note) {
      lines.push(`NOTE:${escapeVCardValue(c.note)}`);
    }
    lines.push("END:VCARD");
  }
  return lines.join("\r\n") + (lines.length > 0 ? "\r\n" : "");
}

export function downloadVcfFile(
  contacts: PeopleContact[],
  filename: string,
): void {
  const vcf = contactsToVcf(contacts);
  const blob = new Blob([vcf], { type: "text/vcard;charset=utf-8" });
  const objectUrl = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = objectUrl;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
}

export function isDraftDirty(a: ContactDraft, b: ContactDraft): boolean {
  return JSON.stringify(a) !== JSON.stringify(b);
}

export function blankContactDraft(): ContactDraft {
  return {
    display_name: "",
    given_name: "",
    family_name: "",
    emails: [{ address: "", label: "work" }],
    phones: [{ number: "", label: "mobile" }],
    note: "",
    organization: "",
    department: "",
    job_title: "",
    addresses: [],
    birthday: "",
    photo: "",
    group_ids: [],
  };
}

export function contactToDraft(c: PeopleContact): ContactDraft {
  return {
    display_name: c.display_name || "",
    given_name: c.given_name || "",
    family_name: c.family_name || "",
    emails:
      c.emails && c.emails.length > 0
        ? c.emails.map((e) => ({
            address: e.address,
            label: e.label || "work",
          }))
        : [{ address: "", label: "work" }],
    phones:
      c.phones && c.phones.length > 0
        ? c.phones.map((p) => ({
            number: p.number,
            label: p.label || "mobile",
          }))
        : [{ number: "", label: "mobile" }],
    note: c.note || "",
    organization: c.organization || "",
    department: c.department || "",
    job_title: c.job_title || "",
    addresses: (c.addresses || []).map((a) => ({
      street: a.street || "",
      city: a.city || "",
      region: a.region || "",
      postal_code: a.postal_code || "",
      country: a.country || "",
      label: a.label || "work",
    })),
    birthday: c.birthday || "",
    photo: c.photo || "",
    group_ids: c.group_ids ? [...c.group_ids] : [],
  };
}

export function draftFromRecent(r: RecentRecipient): ContactDraft {
  return {
    ...blankContactDraft(),
    display_name: r.display_name?.trim() || r.email,
    emails: [{ address: r.email, label: "work" }],
    phones: [],
  };
}

export function draftFromCorporate(c: CorporateContact): ContactDraft {
  return {
    ...blankContactDraft(),
    display_name: c.display_name || c.emails?.[0]?.address || "",
    given_name: c.given_name || "",
    family_name: c.family_name || "",
    organization: c.organization || "",
    department: c.department || "",
    job_title: c.job_title || "",
    emails: (c.emails || []).map((e) => ({
      address: e.address,
      label: e.type || "work",
    })),
    phones: (c.phones || []).map((p) => ({
      number: p.number,
      label: p.type || "work",
    })),
    note: c.note || "",
  };
}

export function sanitizeDraftForSave(draft: ContactDraft): ContactDraft {
  const emails = (draft.emails || [])
    .map((e) => ({
      address: e.address.trim(),
      label: e.label?.trim() || "work",
    }))
    .filter((e) => e.address.length > 0);

  const phones = (draft.phones || [])
    .map((p) => ({
      number: p.number.trim(),
      label: p.label?.trim() || "mobile",
    }))
    .filter((p) => p.number.length > 0);

  const addresses: ContactAddress[] = (draft.addresses || [])
    .map((a) => ({
      street: a.street?.trim() || "",
      city: a.city?.trim() || "",
      region: a.region?.trim() || "",
      postal_code: a.postal_code?.trim() || "",
      country: a.country?.trim() || "",
      label: a.label?.trim() || "work",
    }))
    .filter(
      (a) => a.street || a.city || a.region || a.postal_code || a.country,
    );

  const given = draft.given_name?.trim() || "";
  const family = draft.family_name?.trim() || "";
  const combined = [given, family].filter(Boolean).join(" ").trim();
  const displayName =
    draft.display_name?.trim() || combined || emails[0]?.address || "";

  return {
    display_name: displayName,
    given_name: given,
    family_name: family,
    emails,
    phones,
    note: draft.note?.trim() || "",
    organization: draft.organization?.trim() || "",
    department: draft.department?.trim() || "",
    job_title: draft.job_title?.trim() || "",
    addresses,
    birthday: draft.birthday?.trim() || "",
    photo: draft.photo || "",
    group_ids: draft.group_ids || [],
  };
}

function dataUrlByteSize(dataUrl: string): number {
  const commaIdx = dataUrl.indexOf(",");
  if (commaIdx === -1) return dataUrl.length;
  const base64 = dataUrl.slice(commaIdx + 1);
  return Math.ceil((base64.length * 3) / 4);
}

function loadImageFromFile(file: File): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(new Error("Failed to read image"));
    reader.onload = () => {
      const img = new Image();
      img.onload = () => resolve(img);
      img.onerror = () => reject(new Error("Invalid image"));
      img.src = String(reader.result || "");
    };
    reader.readAsDataURL(file);
  });
}

export async function resizeImageToAvatarDataUrl(file: File): Promise<string> {
  const img = await loadImageFromFile(file);
  const srcWidth = img.naturalWidth || img.width || MAX_AVATAR_DIM;
  const srcHeight = img.naturalHeight || img.height || MAX_AVATAR_DIM;

  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d");
  if (!ctx) {
    throw new Error("Canvas context unavailable");
  }

  const maxDims = [MAX_AVATAR_DIM, 128, 96];
  const formats = ["image/webp", "image/jpeg"];
  const qualities = [0.85, 0.7, 0.55, 0.4];

  for (const maxDim of maxDims) {
    const scale = Math.min(1, maxDim / Math.max(srcWidth, srcHeight));
    canvas.width = Math.max(1, Math.round(srcWidth * scale));
    canvas.height = Math.max(1, Math.round(srcHeight * scale));
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height);

    for (const mime of formats) {
      for (const quality of qualities) {
        const dataUrl = canvas.toDataURL(mime, quality);
        if (
          dataUrl.startsWith("data:image/") &&
          dataUrlByteSize(dataUrl) <= MAX_AVATAR_BYTES
        ) {
          return dataUrl;
        }
      }
    }
  }

  throw new Error("Image exceeds maximum avatar size");
}
