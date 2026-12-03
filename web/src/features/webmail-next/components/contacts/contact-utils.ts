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

export const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ#".split("");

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
  const first = (label.charAt(0) || "#").toUpperCase();
  return /[A-Z]/.test(first) ? first : "#";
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
