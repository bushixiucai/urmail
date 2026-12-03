import React, { useState, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { X, User } from "lucide-react";
import { avatarInitial } from "../lib/avatar-initial";
import {
  searchCorporateContacts,
  type CorporateContact,
} from "@/features/webmail/mailbox-api";
import {
  peopleContacts,
  type PeopleContact,
} from "@/features/webmail/mailbox-people-api";

interface WebmailRecipientChipsProps {
  label: string;
  recipients: string[];
  onChange: (recipients: string[]) => void;
  placeholder?: string;
  testId?: string;
}

export function WebmailRecipientChips({
  label,
  recipients,
  onChange,
  placeholder,
  testId = "recipient-input",
}: WebmailRecipientChipsProps) {
  const { t } = useTranslation();
  const [inputValue, setInputValue] = useState("");
  const [suggestions, setSuggestions] = useState<CorporateContact[]>([]);
  const [selectedIndex, setSelectedIndex] = useState<number>(-1);
  const [isDropdownOpen, setIsDropdownOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  // Debounced search for corporate directory autocomplete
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
        const searchPersonal = async () => {
          const found: PeopleContact[] = [];
          let cursor = 0;
          do {
            const page = await peopleContacts(cursor, abort.signal);
            if (!page || abort.signal.aborted) break;
            for (const contact of page.contacts) {
              const byName = contact.display_name
                .toLowerCase()
                .includes(needle);
              const emails = contact.emails.filter(
                (e) => byName || e.address.toLowerCase().includes(needle),
              );
              if (emails.length) found.push({ ...contact, emails });
            }
            if (!page.next_cursor || page.next_cursor <= cursor) break;
            cursor = page.next_cursor;
          } while (found.length < 20);
          return found;
        };
        const [corpRes, personal] = await Promise.all([
          searchCorporateContacts(trimmed, abort.signal)?.catch(() => ({
            contacts: [],
          })),
          searchPersonal().catch(() => []),
        ]);
        if (abort.signal.aborted) return;
        const seen = new Set<string>();
        const merged: CorporateContact[] = [];
        for (const c of corpRes?.contacts || []) {
          const email = c.emails?.[0]?.address?.toLowerCase();
          if (email && !seen.has(email)) {
            seen.add(email);
            merged.push(c);
          }
        }
        for (const p of personal) {
          const email = p.emails?.[0]?.address;
          if (!email) continue;
          const matchesName = p.display_name?.toLowerCase().includes(needle);
          const matchesEmail = email.toLowerCase().includes(needle);
          if (!matchesName && !matchesEmail) continue;
          const lower = email.toLowerCase();
          if (!seen.has(lower)) {
            seen.add(lower);
            merged.push({
              id: p.id,
              display_name: p.display_name,
              organization: p.organization,
              job_title: p.job_title,
              emails: p.emails.map((e) => ({ address: e.address })),
              phones: p.phones.map((ph) => ({ number: ph.number })),
            });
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
  }, [inputValue]);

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

  const addRecipient = (email: string) => {
    const cleanEmail = email.trim();
    if (cleanEmail && !recipients.includes(cleanEmail)) {
      onChange([...recipients, cleanEmail]);
    }
    setInputValue("");
    setSuggestions([]);
    setIsDropdownOpen(false);
    setSelectedIndex(-1);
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
        const contact = suggestions[selectedIndex];
        const email = contact?.emails?.[0]?.address;
        if (email) {
          addRecipient(email);
          return;
        }
      }
      if (e.key === "Escape") {
        e.preventDefault();
        setIsDropdownOpen(false);
        return;
      }
    }

    if (e.key === "Enter" || e.key === "," || e.key === " ") {
      e.preventDefault();
      const val = inputValue.trim().replace(/,/g, "");
      if (val) {
        addRecipient(val);
      }
    } else if (e.key === "Backspace" && !inputValue && recipients.length > 0) {
      onChange(recipients.slice(0, -1));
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
        {recipients.map((email) => (
          <div
            key={email}
            data-testid={`recipient-pill-${email}`}
            className="flex items-center gap-1 pl-2 pr-1 py-0.5 bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] rounded-full text-xs font-medium border border-[var(--vellum-border)]"
          >
            <span>{email}</span>
            <button
              type="button"
              onClick={() => handleRemove(email)}
              className="p-0.5 rounded-full hover:bg-[var(--vellum-border-subtle)] text-[var(--vellum-ink-secondary)]"
            >
              <X className="w-3 h-3" />
            </button>
          </div>
        ))}
        <input
          data-testid={testId}
          type="text"
          // REVIEW-UIUX-016 ②: the accessible name must survive the
          // placeholder disappearing once a chip exists.
          aria-label={label}
          value={inputValue}
          onChange={(e) => setInputValue(e.target.value)}
          onKeyDown={handleKeyDown}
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

        {/* Corporate Directory Autocomplete Dropdown Card */}
        {isDropdownOpen && suggestions.length > 0 && (
          <div
            data-testid="corporate-autocomplete-dropdown"
            className="absolute left-0 top-full mt-1 w-80 max-h-56 overflow-y-auto bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-lg shadow-xl z-50 py-1"
          >
            {suggestions.map((contact, idx) => {
              const primaryEmail = contact?.emails?.[0]?.address || "";
              const deptOrTitle =
                contact?.department ||
                contact?.job_title ||
                contact?.organization ||
                "";
              const isSelected = idx === selectedIndex;

              return (
                <div
                  key={primaryEmail.toLowerCase()}
                  data-testid={`corporate-suggestion-${idx}`}
                  onClick={() => addRecipient(primaryEmail)}
                  onMouseEnter={() => setSelectedIndex(idx)}
                  className={`px-3 py-2 cursor-pointer flex items-center gap-2 transition-colors ${
                    isSelected
                      ? "bg-[var(--vellum-row-selected)] text-[var(--vellum-ink)]"
                      : "hover:bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
                  }`}
                >
                  {/* Avatar badge */}
                  <div className="w-7 h-7 rounded-full bg-[var(--vellum-surface-muted)] text-[var(--vellum-ink-secondary)] font-bold text-xs flex items-center justify-center shrink-0">
                    {contact?.display_name?.trim() ? (
                      avatarInitial(
                        contact.display_name,
                        contact.emails?.[0]?.address,
                      )
                    ) : (
                      <User className="w-3.5 h-3.5" />
                    )}
                  </div>

                  {/* Name, department, email */}
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="font-semibold text-xs truncate">
                        {contact?.display_name?.trim() ||
                          primaryEmail ||
                          "Unknown"}
                      </span>
                      {deptOrTitle && (
                        <span className="text-xs text-[var(--vellum-ink-secondary)] truncate">
                          · {deptOrTitle}
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-[var(--vellum-ink-secondary)] truncate font-mono">
                      {primaryEmail}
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
}
