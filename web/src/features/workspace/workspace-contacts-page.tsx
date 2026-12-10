import { lazy, Suspense, useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Building2, Users } from "lucide-react";
import { useHookRegistry } from "@urmail/hooks";
import { isSourceList } from "@/lib/hook-validators";
import {
  ContactsAppDataProvider,
  resolveTemplate,
  type AddressBookSourceItem,
} from "@urmail/sdk";
import { OrgDirectoryView } from "./org-directory-view";
const WebmailContactsWorkspace = lazy(() =>
  import("@/features/webmail-next/components/contacts/webmail-contacts-workspace").then(
    (m) => ({ default: m.WebmailContactsWorkspace }),
  ),
);
import { cn } from "@/lib/utils";

export type ContactsPageTab = "org" | "personal";

export interface WorkspaceContactsPageProps {
  defaultTab?: ContactsPageTab;
}

function WorkspaceContactsPageDefault({
  defaultTab = "org",
}: WorkspaceContactsPageProps) {
  const { t } = useTranslation();
  const hooks = useHookRegistry();
  // Re-derive filter results when a hook is (un)registered after mount.
  const hookVersion = hooks.getVersion();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();

  const activeTab: ContactsPageTab = useMemo(() => {
    const param = searchParams.get("tab");
    if (param === "personal" || param === "org") {
      return param;
    }
    return defaultTab;
  }, [searchParams, defaultTab]);

  const sources = useMemo(() => {
    // `hookVersion` is a cache key: filters may be registered after mount.
    void hookVersion;
    const base: AddressBookSourceItem[] = [
      { id: "org", name: t("workspace.contacts.tab_org") },
      { id: "personal", name: t("workspace.contacts.tab_personal") },
    ];
    return hooks.applyFiltersChecked<AddressBookSourceItem[]>(
      "contacts.sources",
      base,
      isSourceList<AddressBookSourceItem>(),
      {
        activeTab,
      },
    );
  }, [hooks, hookVersion, t, activeTab]);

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
    <ContactsAppDataProvider
      addressBooks={{
        addressBooks: sources,
        activeAddressBookId: activeTab,
        isLoading: false,
      }}
    >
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
          </div>
        </div>

        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
          {activeTab === "org" ? (
            <OrgDirectoryView />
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
    </ContactsAppDataProvider>
  );
}

export function WorkspaceContactsPage(props: WorkspaceContactsPageProps) {
  const Template = resolveTemplate(
    "workspace.contacts",
    WorkspaceContactsPageDefault,
  );
  return <Template {...props} />;
}
