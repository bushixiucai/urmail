import React, {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, User, Users, X } from "lucide-react";
import { avatarInitial } from "../lib/avatar-initial";
import {
  mailboxRequest,
  searchCorporateContacts,
  type CorporateContact,
} from "@/features/webmail/mailbox-api";
import {
  peopleContacts,
  peopleGroupMembers,
  peopleGroups,
  recentRecipients,
  type PeopleContact,
  type PeopleGroup,
  type RecentRecipient,
} from "@/features/webmail/mailbox-people-api";

export interface WebmailRecipientChipsProps {
  label: string;
  recipients: string[];
  onChange: (recipients: string[]) => void;
  placeholder?: string;
  testId?: string;
}

export interface WebmailRecipientChipsHandle {
  commitPending: () => string[];
}

const EMAIL_RE = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/;

export function isValidRecipientEmail(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  const angleMatch = trimmed.match(/<([^<>]+)>$/);
  const addr = (angleMatch ? angleMatch[1] : trimmed).trim();
  return EMAIL_RE.test(addr);
}

export function splitRecipientList(raw: string): string[] {
  const results: string[] = [];
  let current = "";
  let inQuotes = false;
  for (let i = 0; i < raw.length; i += 1) {
    const ch = raw[i];
    if (ch === '"') {
      inQuotes = !inQuotes;
      current += ch;
    } else if (
      !inQuotes &&
      (ch === "," || ch === ";" || ch === "\n" || ch === "\r")
    ) {
      const trimmed = current.trim();
      if (trimmed) results.push(trimmed);
      current = "";
    } else {
      current += ch;
    }
  }
  const tail = current.trim();
  if (tail) results.push(tail);
  return results;
}

type AutocompleteItem =
  | {
      kind: "email";
      source: "personal" | "corporate" | "recent";
      email: string;
      displayName: string;
      subtitle?: string;
      emailLabel?: string;
    }
  | {
      kind: "group";
      group: PeopleGroup;
    };

export const WebmailRecipientChips = forwardRef<
  WebmailRecipientChipsHandle,
  WebmailRecipientChipsProps
>(function WebmailRecipientChips(
  { label, recipients, onChange, placeholder, testId = "recipient-input" },
  ref,
) {
  const { t } = useTranslation();
  const [inputValue, setInputValue] = useState("");
  const [suggestions, setSuggestions] = useState<AutocompleteItem[]>([]);
  const [selectedIndex, setSelectedIndex] = useState<number>(-1);
  const [isDropdownOpen, setIsDropdownOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const recentCacheRef = useRef<RecentRecipient[] | null>(null);
  const groupsCacheRef = useRef<PeopleGroup[] | null>(null);
  const orgGroupsCacheRef = useRef<
    { id: number; name: string; alias_email?: string | null }[] | null
  >(null);

  useEffect(() => {
    const trimmed = inputValue.trim();
    if (trimmed.length < 1) {
      setSuggestions([]);
      setIsDropdownOpen(false);
      return;
    }

    const abort = new AbortController();
    setSuggestions([]);
    setIsDropdownOpen(false);
    setSelectedIndex(-1);

    const timer = setTimeout(async () => {
      try {
        const needle = trimmed.toLowerCase();

        const [
          personalRes,
          corpRes,
          recentList,
          groupList,
          orgMembersRes,
          orgGroupsList,
        ] = await Promise.all([
          Promise.resolve(
            peopleContacts(0, abort.signal, { q: trimmed }),
          ).catch(() => ({
            contacts: [] as PeopleContact[],
            next_cursor: 0,
          })),
          Promise.resolve(searchCorporateContacts(trimmed, abort.signal)).catch(
            () => ({ contacts: [] as CorporateContact[] }),
          ),
          recentCacheRef.current !== null
            ? Promise.resolve(recentCacheRef.current)
            : Promise.resolve(recentRecipients(50, abort.signal))
                .then((res) => {
                  const list = res?.recipients ?? [];
                  recentCacheRef.current = list;
                  return list;
                })
                .catch(() => [] as RecentRecipient[]),
          groupsCacheRef.current !== null
            ? Promise.resolve(groupsCacheRef.current)
            : Promise.resolve(peopleGroups())
                .then((res) => {
                  const list = res?.groups ?? [];
                  groupsCacheRef.current = list;
                  return list;
                })
                .catch(() => [] as PeopleGroup[]),
          Promise.resolve(
            mailboxRequest<{
              members?: {
                email?: string;
                address?: string;
                display_name?: string;
                title?: string;
                department_name?: string;
              }[];
            }>(
              `/api/v1/mailbox/directory/members?q=${encodeURIComponent(trimmed)}`,
              { signal: abort.signal },
            ),
          ).catch(() => ({ members: [] })),
          orgGroupsCacheRef.current !== null
            ? Promise.resolve(orgGroupsCacheRef.current)
            : Promise.resolve(
                mailboxRequest<{
                  groups?: {
                    id: number;
                    name: string;
                    alias_email?: string | null;
                  }[];
                }>("/api/v1/mailbox/directory/groups", {
                  signal: abort.signal,
                }),
              )
                .then((res) => {
                  const list = res?.groups ?? [];
                  orgGroupsCacheRef.current = list;
                  return list;
                })
                .catch(() => []),
        ]);

        if (abort.signal.aborted) return;

        const existingLower = new Set(recipients.map((r) => r.toLowerCase()));
        const seenEmails = new Set<string>();
        const merged: AutocompleteItem[] = [];

        const pushEmailItem = (
          item: Extract<AutocompleteItem, { kind: "email" }>,
        ) => {
          const lower = item.email.trim().toLowerCase();
          if (!lower || seenEmails.has(lower) || existingLower.has(lower)) {
            return;
          }
          seenEmails.add(lower);
          merged.push({ ...item, email: item.email.trim() });
        };

        // 1. Personal contacts (all matching emails, labeled if >1 email)
        for (const p of personalRes?.contacts || []) {
          const validEmails = (p.emails || []).filter((e) =>
            e?.address?.trim(),
          );
          if (validEmails.length === 0) continue;
          const multi = validEmails.length > 1;
          const nameMatches = (p.display_name || "")
            .toLowerCase()
            .includes(needle);
          const matchingEmails = validEmails.filter((e) =>
            e.address.toLowerCase().includes(needle),
          );
          const toInclude =
            nameMatches || matchingEmails.length === 0
              ? validEmails
              : matchingEmails;

          const subtitle = [p.department, p.job_title, p.organization]
            .filter(Boolean)
            .join(" · ");

          for (const em of toInclude) {
            pushEmailItem({
              kind: "email",
              source: "personal",
              email: em.address,
              displayName: p.display_name || em.address,
              subtitle: subtitle || undefined,
              emailLabel: multi && em.label ? em.label : undefined,
            });
          }
        }

        // 2. Corporate directory
        for (const c of corpRes?.contacts || []) {
          const validEmails = (c.emails || []).filter((e) =>
            e?.address?.trim(),
          );
          if (validEmails.length === 0) continue;
          const multi = validEmails.length > 1;
          const subtitle =
            c.department || c.job_title || c.organization || undefined;
          for (const em of validEmails) {
            pushEmailItem({
              kind: "email",
              source: "corporate",
              email: em.address,
              displayName: c.display_name || em.address,
              subtitle,
              emailLabel: multi && em.type ? em.type : undefined,
            });
          }
        }

        // 2b. W3 Org Directory colleagues & group aliases
        for (const m of orgMembersRes?.members || []) {
          const email = (m.email || m.address || "").trim();
          if (!email) continue;
          const subtitle = [m.department_name, m.title]
            .filter(Boolean)
            .join(" · ");
          pushEmailItem({
            kind: "email",
            source: "corporate",
            email,
            displayName: m.display_name || email,
            subtitle: subtitle || undefined,
          });
        }
        for (const og of orgGroupsList || []) {
          const alias = og.alias_email?.trim();
          if (!alias) continue;
          const matches =
            og.name.toLowerCase().includes(needle) ||
            alias.toLowerCase().includes(needle);
          if (!matches) continue;
          pushEmailItem({
            kind: "email",
            source: "corporate",
            email: alias,
            displayName: og.name,
            subtitle: alias,
          });
        }

        // 3. Recent recipients
        for (const r of recentList || []) {
          const email = r.email?.trim();
          if (!email) continue;
          const matches =
            email.toLowerCase().includes(needle) ||
            (r.display_name || "").toLowerCase().includes(needle);
          if (!matches) continue;
          pushEmailItem({
            kind: "email",
            source: "recent",
            email,
            displayName: r.display_name || email,
          });
        }

        // 4. Matching Contact Groups
        for (const g of groupList || []) {
          if ((g.name || "").toLowerCase().includes(needle)) {
            merged.push({ kind: "group", group: g });
          }
        }

        setSuggestions(merged);
        setIsDropdownOpen(merged.length > 0);
        setSelectedIndex(-1);
      } catch {
        if (abort.signal.aborted) return;
        setSuggestions([]);
        setIsDropdownOpen(false);
      }
    }, 200);

    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  }, [inputValue, recipients]);

  // Click outside to close dropdown
  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(e.target as Node)
      ) {
        setIsDropdownOpen(false);
      }
    };
    document.addEventListener("mousedown", handleClickOutside);
    return () => document.removeEventListener("mousedown", handleClickOutside);
  }, []);

  const addRecipients = (emails: string[]): string[] => {
    const existingLower = new Set(recipients.map((r) => r.toLowerCase()));
    const additions: string[] = [];
    for (const raw of emails) {
      const clean = raw.trim();
      const lower = clean.toLowerCase();
      if (clean && !existingLower.has(lower)) {
        existingLower.add(lower);
        additions.push(clean);
      }
    }
    const next =
      additions.length > 0 ? [...recipients, ...additions] : recipients;
    if (additions.length > 0) {
      onChange(next);
    }
    setInputValue("");
    setSuggestions([]);
    setIsDropdownOpen(false);
    setSelectedIndex(-1);
    return next;
  };

  useImperativeHandle(ref, () => ({
    commitPending: () => {
      const parts = splitRecipientList(inputValue);
      if (parts.length === 0) return recipients;
      return addRecipients(parts);
    },
  }));

  const selectSuggestion = async (item: AutocompleteItem) => {
    if (item.kind === "email") {
      addRecipients([item.email]);
      return;
    }
    try {
      const res = await peopleGroupMembers(item.group.id);
      const uniqueEmails = (res?.contacts || [])
        .map((c) => c.emails?.[0]?.address?.trim() || "")
        .filter(Boolean);
      addRecipients(uniqueEmails);
    } catch {
      setIsDropdownOpen(false);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (isDropdownOpen && suggestions.length > 0) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        setSelectedIndex((prev) =>
          prev < suggestions.length - 1 ? prev + 1 : 0,
        );
        return;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        setSelectedIndex((prev) =>
          prev > 0 ? prev - 1 : suggestions.length - 1,
        );
        return;
      }
      if (
        e.key === "Enter" &&
        selectedIndex >= 0 &&
        selectedIndex < suggestions.length
      ) {
        e.preventDefault();
        e.stopPropagation();
        const item = suggestions[selectedIndex];
        if (item) {
          void selectSuggestion(item);
          return;
        }
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        e.nativeEvent.stopImmediatePropagation?.();
        setIsDropdownOpen(false);
        return;
      }
    }

    if (
      e.key === "Enter" ||
      e.key === "," ||
      e.key === ";" ||
      (e.key === "Tab" && inputValue.trim().length > 0)
    ) {
      e.preventDefault();
      const parts = splitRecipientList(inputValue);
      if (parts.length > 0) {
        addRecipients(parts);
      }
    } else if (e.key === "Backspace" && !inputValue && recipients.length > 0) {
      onChange(recipients.slice(0, -1));
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLInputElement>) => {
    const text = e.clipboardData?.getData("text") ?? "";
    if (
      !text ||
      (!text.includes(",") && !text.includes(";") && !text.includes("\n"))
    ) {
      return;
    }
    const parts = splitRecipientList(text);
    if (parts.length > 0) {
      e.preventDefault();
      addRecipients(parts);
    }
  };

  const handleBlur = (e: React.FocusEvent<HTMLInputElement>) => {
    if (
      e.relatedTarget &&
      containerRef.current?.contains(e.relatedTarget as Node)
    ) {
      return;
    }
    const parts = splitRecipientList(inputValue);
    if (parts.length > 0) {
      addRecipients(parts);
    } else {
      setIsDropdownOpen(false);
    }
  };

  const handleRemove = (email: string) => {
    onChange(recipients.filter((r) => r !== email));
  };

  return (
    <div
      ref={containerRef}
      className="relative flex flex-wrap items-center gap-1.5 py-1 text-xs border-b border-[var(--vellum-row-hover)]"
    >
      <span className="w-12 text-[var(--vellum-ink-secondary)] shrink-0 font-medium">
        {label}:
      </span>
      <div className="flex-1 flex flex-wrap items-center gap-1 relative">
        {recipients.map((email) => {
          const valid = isValidRecipientEmail(email);
          return (
            <div
              key={email}
              data-testid={`recipient-pill-${email}`}
              data-invalid={!valid ? "true" : undefined}
              title={
                !valid ? t("webmail_next.invalid_email_format") : undefined
              }
              className={`flex items-center gap-1 pl-2 pr-1 py-0.5 rounded-full text-xs font-medium border ${
                valid
                  ? "bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] border-[var(--vellum-border)]"
                  : "bg-[var(--vellum-danger-fill-soft)] text-[var(--vellum-danger-text)] border-[var(--vellum-danger-border)]"
              }`}
            >
              {!valid && <AlertCircle className="w-3 h-3 shrink-0" />}
              <span>{email}</span>
              <button
                type="button"
                onClick={() => handleRemove(email)}
                className={`p-0.5 rounded-full ${
                  valid
                    ? "hover:bg-[var(--vellum-border-subtle)] text-[var(--vellum-ink-secondary)]"
                    : "hover:bg-[var(--vellum-danger-border)]/20 text-[var(--vellum-danger-text)]"
                }`}
              >
                <X className="w-3 h-3" />
              </button>
            </div>
          );
        })}
        <input
          data-testid={testId}
          type="text"
          // REVIEW-UIUX-016 ②: the accessible name must survive the
          // placeholder disappearing once a chip exists.
          aria-label={label}
          value={inputValue}
          onChange={(e) => setInputValue(e.target.value)}
          onKeyDown={handleKeyDown}
          onPaste={handlePaste}
          onBlur={handleBlur}
          onFocus={() => {
            if (suggestions.length > 0) setIsDropdownOpen(true);
          }}
          placeholder={
            recipients.length === 0
              ? (placeholder ?? t("compose.recipient_placeholder"))
              : ""
          }
          className="flex-1 min-w-[120px] bg-transparent outline-none text-xs text-[var(--vellum-ink)] py-0.5"
        />

        {/* Autocomplete Dropdown Card */}
        {isDropdownOpen && suggestions.length > 0 && (
          <div
            data-testid="corporate-autocomplete-dropdown"
            className="absolute left-0 top-full mt-1 w-80 max-h-64 overflow-y-auto bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg shadow-xl z-50 py-1"
          >
            {suggestions.map((item, idx) => {
              const isSelected = idx === selectedIndex;

              if (item.kind === "group") {
                return (
                  <div
                    key={`group-${item.group.id}`}
                    data-testid={`corporate-suggestion-${idx}`}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => void selectSuggestion(item)}
                    onMouseEnter={() => setSelectedIndex(idx)}
                    className={`px-3 py-2 cursor-pointer flex items-center gap-2 transition-colors ${
                      isSelected
                        ? "bg-[var(--vellum-row-selected)] text-[var(--vellum-ink)]"
                        : "hover:bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
                    }`}
                  >
                    <div className="w-7 h-7 rounded-full bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)] flex items-center justify-center shrink-0">
                      <Users className="w-3.5 h-3.5" />
                    </div>
                    <div className="flex-1 min-w-0">
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-semibold text-xs truncate">
                          {item.group.name}
                        </span>
                        <span className="px-1.5 py-0.5 rounded-full text-[10px] bg-[var(--vellum-ai-accent-soft)] text-[var(--vellum-ai-accent-strong)] shrink-0">
                          {t("webmail_next.contacts_chip_group", {
                            count: item.group.count ?? 0,
                          })}
                        </span>
                      </div>
                    </div>
                  </div>
                );
              }

              const sourceBadge =
                item.source === "corporate"
                  ? t("webmail_next.contacts_chip_directory")
                  : item.source === "recent"
                    ? t("webmail_next.contacts_chip_recent")
                    : null;

              return (
                <div
                  key={`${item.source}-${item.email.toLowerCase()}`}
                  data-testid={`corporate-suggestion-${idx}`}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => void selectSuggestion(item)}
                  onMouseEnter={() => setSelectedIndex(idx)}
                  className={`px-3 py-2 cursor-pointer flex items-center gap-2 transition-colors ${
                    isSelected
                      ? "bg-[var(--vellum-row-selected)] text-[var(--vellum-ink)]"
                      : "hover:bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
                  }`}
                >
                  <div className="w-7 h-7 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] font-bold text-xs flex items-center justify-center shrink-0">
                    {item.displayName.trim() ? (
                      avatarInitial(item.displayName, item.email)
                    ) : (
                      <User className="w-3.5 h-3.5" />
                    )}
                  </div>

                  <div className="flex-1 min-w-0">
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="flex items-center gap-1.5 min-w-0">
                        <span className="font-semibold text-xs truncate">
                          {item.displayName.trim() || item.email}
                        </span>
                        {item.subtitle && (
                          <span className="text-xs text-[var(--vellum-ink-secondary)] truncate">
                            · {item.subtitle}
                          </span>
                        )}
                      </div>
                      {sourceBadge && (
                        <span className="px-1.5 py-0.5 rounded text-[10px] bg-[var(--vellum-surface-muted)] border border-[var(--vellum-border)] text-[var(--vellum-ink-secondary)] shrink-0">
                          {sourceBadge}
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-[var(--vellum-ink-secondary)] truncate font-mono">
                      {item.email}
                      {item.emailLabel ? ` (${item.emailLabel})` : ""}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
});
