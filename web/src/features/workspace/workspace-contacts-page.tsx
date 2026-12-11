import { lazy, Suspense, useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Building2, Users } from "lucide-react";
import {
  ContactsAppDataProvider,
  type AddressBookSourceItem,
} from "@urmail/sdk";
import { ConsoleTabs, type ConsoleTabItem } from "@/components/console";
import { OrgDirectoryView } from "./org-directory-view";
const WebmailContactsWorkspace = lazy(() =>
  import("@/features/webmail-next/components/contacts/webmail-contacts-workspace").then(
    (m) => ({ default: m.WebmailContactsWorkspace }),
  ),
);

export type ContactsPageTab = "org" | "personal";

export interface WorkspaceContactsPageProps {
  defaultTab?: ContactsPageTab;
}

function WorkspaceContactsPageDefault({
  defaultTab = "org",
}: WorkspaceContactsPageProps) {
  const { t } = useTranslation();
  // Re-derive filter results when a hook is (un)registered after mount.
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
    const base: AddressBookSourceItem[] = [
      { id: "org", name: t("workspace.contacts.tab_org") },
      { id: "personal", name: t("workspace.contacts.tab_personal") },
    ];
    return base;
  }, [t, activeTab]);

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

  const tabs: ConsoleTabItem<ContactsPageTab>[] = useMemo(
    () => [
      {
        id: "org",
        label: t("workspace.contacts.tab_org"),
        icon: Building2,
      },
      {
        id: "personal",
        label: t("workspace.contacts.tab_personal"),
        icon: Users,
      },
    ],
    [t],
  );

  const clearMemberFilter = () => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.delete("member");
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
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1 border-b border-border bg-card px-4 md:px-6 shrink-0">
          <h1 className="py-2.5 text-base font-semibold tracking-tight text-foreground">
            {t("workspace.nav.contacts")}
          </h1>
          <ConsoleTabs
            tabs={tabs}
            value={activeTab}
            onChange={setTab}
            ariaLabel={t("workspace.nav.contacts")}
            className="border-b-0"
          />
        </div>

        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
          {activeTab === "org" ? (
            <OrgDirectoryView
              initialMemberId={Number(searchParams.get("member")) || undefined}
              hideHeader
              onClearMemberFilter={clearMemberFilter}
            />
          ) : (
            <Suspense fallback={null}>
              <WebmailContactsWorkspace
                initialContactId={
                  Number(searchParams.get("contact")) || undefined
                }
                hideBackToMail
                embedded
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
  const Template = WorkspaceContactsPageDefault;
  return <Template {...props} />;
}
