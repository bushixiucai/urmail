import { lazy, Suspense, useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Building2, Globe, Loader2, Mail, Phone, Users } from "lucide-react";
import { OrgDirectoryView } from "./org-directory-view";
import {
  useContactsSources,
  type ExternalContactItem,
} from "@/features/workspace/capabilities/contacts-source-client";
const WebmailContactsWorkspace = lazy(() =>
  import("@/features/webmail-next/components/contacts/webmail-contacts-workspace").then(
    (m) => ({ default: m.WebmailContactsWorkspace }),
  ),
);
import { cn } from "@/lib/utils";

export type ContactsPageTab = "org" | "personal" | "external";

export interface WorkspaceContactsPageProps {
  defaultTab?: ContactsPageTab;
}

export function WorkspaceContactsPage({
  defaultTab = "org",
}: WorkspaceContactsPageProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();

  const contactsSources = useContactsSources();
  const [externalContacts, setExternalContacts] = useState<ExternalContactItem[]>([]);
  const [loadingExternal, setLoadingExternal] = useState(false);

  const activeTab: ContactsPageTab = useMemo(() => {
    const param = searchParams.get("tab");
    if (
      param === "personal" ||
      param === "org" ||
      (param === "external" && contactsSources.available)
    ) {
      return param;
    }
    return defaultTab;
  }, [searchParams, defaultTab, contactsSources.available]);

  useEffect(() => {
    if (activeTab !== "external" || !contactsSources.available) return;
    let cancelled = false;
    setLoadingExternal(true);
    void contactsSources
      .listContacts()
      .then((list) => {
        if (!cancelled) setExternalContacts(list);
      })
      .finally(() => {
        if (!cancelled) setLoadingExternal(false);
      });
    return () => {
      cancelled = true;
    };
  }, [activeTab, contactsSources]);

  const setTab = (tab: ContactsPageTab) => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (tab === defaultTab) {
          next.delete("tab");
        } else {
          next.set("tab", tab);
        }
        return next;
      },
      { replace: true },
    );
  };

  return (
    <div
      data-testid="workspace-contacts-page"
      className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-background"
    >
      <div className="flex items-center gap-2 border-b border-border bg-card px-4 md:px-6 py-2.5 shrink-0">
        <div
          role="tablist"
          aria-label={t("workspace.nav.contacts")}
          className="inline-flex items-center gap-1 rounded-lg bg-muted p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "org"}
            data-testid="contacts-tab-org"
            onClick={() => setTab("org")}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors",
              activeTab === "org"
                ? "bg-background text-foreground shadow-sm"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Building2 className="h-3.5 w-3.5" />
            <span>{t("workspace.contacts.tab_org")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "personal"}
            data-testid="contacts-tab-personal"
            onClick={() => setTab("personal")}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors",
              activeTab === "personal"
                ? "bg-background text-foreground shadow-sm"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Users className="h-3.5 w-3.5" />
            <span>{t("workspace.contacts.tab_personal")}</span>
          </button>
          {contactsSources.available && (
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "external"}
              data-testid="contacts-tab-external"
              onClick={() => setTab("external")}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors",
                activeTab === "external"
                  ? "bg-background text-foreground shadow-sm"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              <Globe className="h-3.5 w-3.5" />
              <span>
                {t("workspace.contacts.tab_external", {
                  defaultValue: "External",
                })}
              </span>
            </button>
          )}
        </div>
      </div>

      <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
        {activeTab === "org" ? (
          <OrgDirectoryView />
        ) : activeTab === "external" ? (
          <div className="flex-1 overflow-y-auto p-4 md:p-6">
            {loadingExternal ? (
              <div className="flex items-center justify-center py-12">
                <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
              </div>
            ) : externalContacts.length === 0 ? (
              <p className="text-xs text-muted-foreground text-center py-12">
                {t("workspace.contacts.empty_external", {
                  defaultValue: "No external contacts found.",
                })}
              </p>
            ) : (
              <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
                {externalContacts.map((c) => (
                  <div
                    key={`${c.source_id}:${c.id}`}
                    className="rounded-lg border border-border bg-card p-3.5 space-y-1.5"
                  >
                    <div className="font-medium text-sm truncate">
                      {c.display_name}
                    </div>
                    {(c.organization || c.title) && (
                      <div className="text-xs text-muted-foreground truncate">
                        {[c.title, c.organization].filter(Boolean).join(" · ")}
                      </div>
                    )}
                    {c.email && (
                      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                        <Mail className="h-3 w-3 shrink-0" />
                        <button
                          type="button"
                          onClick={() =>
                            navigate(
                              `/workspace/mail/compose?to=${encodeURIComponent(c.email!)}`,
                            )
                          }
                          className="truncate hover:underline text-primary"
                        >
                          {c.email}
                        </button>
                      </div>
                    )}
                    {c.phone && (
                      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                        <Phone className="h-3 w-3 shrink-0" />
                        <span>{c.phone}</span>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : (
          <Suspense fallback={null}>
            <WebmailContactsWorkspace
              hideBackToMail
              onBackToMail={() => navigate("/workspace/mail")}
              onComposeTo={(address) =>
                navigate(
                  `/workspace/mail/compose?to=${encodeURIComponent(address)}`,
                )
              }
              onComposeMany={(addresses) =>
                navigate(
                  `/workspace/mail/compose?to=${encodeURIComponent(addresses.join(","))}`,
                )
              }
              onViewCorrespondence={(email) =>
                navigate(`/workspace/mail?q=${encodeURIComponent(email)}`)
              }
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
