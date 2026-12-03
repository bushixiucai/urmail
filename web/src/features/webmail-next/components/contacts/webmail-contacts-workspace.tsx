import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, BookUser, Building2, Mail, Search } from "lucide-react";
import { PeopleContactsPanel } from "@/features/webmail/people-contacts-panel";
import {
  listCorporateContacts,
  searchCorporateContacts,
  type CorporateContact,
} from "@/features/webmail/mailbox-api";

interface WebmailContactsWorkspaceProps {
  onBackToMail: () => void;
  onComposeTo: (address: string) => void;
}

export function WebmailContactsWorkspace({
  onBackToMail,
  onComposeTo,
}: WebmailContactsWorkspaceProps) {
  const { t } = useTranslation();
  const [tab, setTab] = useState<"personal" | "corporate">("personal");
  const [corpEnabled, setCorpEnabled] = useState(false);
  const [corpContacts, setCorpContacts] = useState<CorporateContact[]>([]);
  const [corpQuery, setCorpQuery] = useState("");
  const [corpError, setCorpError] = useState(false);
  const [retryCount, setRetryCount] = useState(0);
  const [loadingCorp, setLoadingCorp] = useState(false);

  useEffect(() => {
    if (tab !== "personal") return;
    const controller = new AbortController();
    let active = true;
    setLoadingCorp(true);
    setCorpError(false);
    Promise.resolve(listCorporateContacts?.(controller.signal))
      .then(
        (res) => {
          if (!active || !res) return;
          setCorpEnabled(Boolean(res.enabled));
          setCorpContacts(res.contacts || []);
        },
        () => {
          if (active) setCorpError(true);
        },
      )
      .finally(() => {
        if (active) setLoadingCorp(false);
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [tab, retryCount]);

  useEffect(() => {
    if (tab !== "corporate") return;
    const trimmed = corpQuery.trim();
    const controller = new AbortController();
    setLoadingCorp(true);
    setCorpError(false);
    const timer = setTimeout(async () => {
      try {
        const res = trimmed
          ? await searchCorporateContacts(trimmed, controller.signal)
          : await listCorporateContacts(controller.signal);
        if (!controller.signal.aborted) setCorpContacts(res.contacts);
      } catch {
        if (!controller.signal.aborted) setCorpError(true);
      } finally {
        if (!controller.signal.aborted) setLoadingCorp(false);
      }
    }, 180);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [corpQuery, tab, retryCount]);

  return (
    <section
      data-testid="webmail-contacts-workspace"
      className="flex-1 h-full flex flex-col overflow-hidden bg-[var(--vellum-ground)]"
    >
      <header className="h-12 px-4 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between gap-3 shrink-0">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2 text-sm font-semibold text-[var(--vellum-ink)]">
            <BookUser className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
            <span>{t("contacts.title", "Contacts")}</span>
          </div>

          <div className="flex items-center gap-1 p-0.5 rounded-md bg-[var(--vellum-ground)] border border-[var(--vellum-border)] text-xs">
            <button
              type="button"
              onClick={() => setTab("personal")}
              className={`px-2.5 py-1 rounded transition-colors ${
                tab === "personal"
                  ? "bg-[var(--vellum-surface)] font-semibold text-[var(--vellum-ink)] shadow-xs"
                  : "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
              }`}
            >
              {t("webmail_next.contacts_personal", "Personal & Groups")}
            </button>
            {corpEnabled && (
              <button
                type="button"
                onClick={() => setTab("corporate")}
                className={`px-2.5 py-1 rounded transition-colors flex items-center gap-1 ${
                  tab === "corporate"
                    ? "bg-[var(--vellum-surface)] font-semibold text-[var(--vellum-ink)] shadow-xs"
                    : "text-[var(--vellum-ink-secondary)] hover:text-[var(--vellum-ink)]"
                }`}
              >
                <Building2 className="w-3.5 h-3.5" />
                <span>{t("webmail_next.contacts_corporate", "Directory")}</span>
              </button>
            )}
          </div>
        </div>

        <button
          type="button"
          data-testid="btn-contacts-back-to-mail"
          onClick={onBackToMail}
          className="px-3 py-1.5 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1.5"
        >
          <ArrowLeft className="w-3.5 h-3.5" />
          <span>{t("webmail_next.back_to_mail", "Back to Mail")}</span>
        </button>
      </header>

      <div className="flex-1 overflow-y-auto p-4 sm:p-6">
        <div className="max-w-5xl mx-auto bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-xl p-4 sm:p-6 shadow-xs">
          {corpError && (
            <div role="alert" className="mb-2 text-xs">
              {t("error.DIRECTORY_UNAVAILABLE")}{" "}
              <button type="button" onClick={() => setRetryCount((n) => n + 1)}>
                {t("action.retry")}
              </button>
            </div>
          )}
          {tab === "personal" ? (
            <PeopleContactsPanel />
          ) : (
            <div className="space-y-4">
              <div className="relative max-w-sm">
                <Search className="w-3.5 h-3.5 absolute left-2.5 top-2.5 text-[var(--vellum-ink-secondary)]" />
                <input
                  type="text"
                  value={corpQuery}
                  onChange={(e) => setCorpQuery(e.target.value)}
                  placeholder={t(
                    "webmail_next.contacts_search_dir",
                    "Search corporate directory...",
                  )}
                  className="w-full h-8 pl-8 pr-3 text-xs rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-ground)]"
                />
              </div>

              {loadingCorp ? (
                <div className="text-xs text-[var(--vellum-ink-secondary)]">
                  {t("common.loading", "Loading...")}
                </div>
              ) : corpError ? null : corpContacts.length === 0 ? (
                <div className="text-xs text-[var(--vellum-ink-secondary)]">
                  {t(
                    "webmail_next.contacts_dir_empty",
                    "No directory contacts found.",
                  )}
                </div>
              ) : (
                <div className="divide-y divide-[var(--vellum-border)] border border-[var(--vellum-border)] rounded-lg">
                  {corpContacts.map((c) => {
                    const primaryEmail = c.emails?.[0]?.address || "";
                    return (
                      <div
                        key={c.id}
                        className="p-3 flex items-center justify-between gap-3 text-xs"
                      >
                        <div className="min-w-0">
                          <div className="font-semibold text-[var(--vellum-ink)] truncate">
                            {c.display_name || primaryEmail}
                          </div>
                          <div className="text-[var(--vellum-ink-secondary)] truncate">
                            {[c.department, c.job_title, primaryEmail]
                              .filter(Boolean)
                              .join(" • ")}
                          </div>
                        </div>
                        {primaryEmail && (
                          <button
                            type="button"
                            onClick={() => onComposeTo(primaryEmail)}
                            className="px-2.5 py-1 rounded border border-[var(--vellum-border-strong)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1 shrink-0"
                          >
                            <Mail className="w-3.5 h-3.5" />
                            <span>{t("webmail_next.compose", "Compose")}</span>
                          </button>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
