import { lazy, Suspense, useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Building2, Users } from "lucide-react";
import {
  ContactsAppDataProvider,
  type AddressBookSourceItem,
} from "@urmail/sdk";
import { OrgDirectoryView } from "./org-directory-view";
import { vellumPageTitle } from "./components/vellum";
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

  const tabs: {
    id: ContactsPageTab;
    label: string;
    icon: typeof Building2;
  }[] = useMemo(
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
        className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-[var(--um-ground)] text-[var(--um-ink)]"
      >
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b border-[var(--um-border)] px-4 py-3 md:px-6">
          <h1 className={`${vellumPageTitle} !text-[20px] md:!text-[22px]`}>
            {t("workspace.nav.contacts")}
          </h1>
          <div
            role="tablist"
            aria-label={t("workspace.nav.contacts")}
            className="inline-flex items-center gap-0.5 rounded-full border border-[var(--um-border)] bg-[var(--um-surface-muted)] p-0.5"
          >
            {tabs.map((tab) => {
              const active = tab.id === activeTab;
              const Icon = tab.icon;
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => setTab(tab.id)}
                  className={`inline-flex h-7 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full px-3 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] ${
                    active
                      ? "bg-[var(--um-surface)] font-medium text-[var(--um-ink)] shadow-[var(--um-shadow-card)]"
                      : "text-[var(--um-ink-muted)] hover:text-[var(--um-ink)]"
                  }`}
                >
                  <Icon className="h-3.5 w-3.5 shrink-0" />
                  <span>{tab.label}</span>
                </button>
              );
            })}
          </div>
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
