import { Navigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Code2, KeyRound, Webhook } from "lucide-react";
import { ConsoleTabs, PageHeader } from "@/components/console";
import { useOptionalAuth } from "@/app/auth-context";
import { OverviewSection } from "./overview-section";
import { CredentialsSection } from "./credentials-section";
import { WebhooksSection } from "./webhooks-section";

type OpenPlatformTab = "overview" | "credentials" | "webhooks";

export function OpenPlatformPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const auth = useOptionalAuth();

  const rawTab = searchParams.get("tab");
  if (rawTab === "plugins" || rawTab === "integrations") {
    return <Navigate to="/console/plugins" replace />;
  }

  const canOverview = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;
  const canCredentials = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;
  const canWebhooks = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;

  const tabs: Array<{
    id: OpenPlatformTab;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
  }> = [
    ...(canOverview
      ? [
          {
            id: "overview" as const,
            label: t("page.open_platform.tab_overview"),
            icon: Code2,
          },
        ]
      : []),
    ...(canCredentials
      ? [
          {
            id: "credentials" as const,
            label: t("page.open_platform.tab_credentials"),
            icon: KeyRound,
          },
        ]
      : []),
    ...(canWebhooks
      ? [
          {
            id: "webhooks" as const,
            label: t("page.open_platform.tab_webhooks", {
              defaultValue: "Webhooks",
            }),
            icon: Webhook,
          },
        ]
      : []),
  ];

  const normalizedTab = rawTab as OpenPlatformTab | null;
  const activeTab: OpenPlatformTab =
    normalizedTab && tabs.some((tab) => tab.id === normalizedTab)
      ? normalizedTab
      : (tabs[0]?.id ?? "overview");

  const handleTabChange = (tabId: OpenPlatformTab) => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.set("tab", tabId);
        return next;
      },
      { replace: false },
    );
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("page.open_platform.title")}
        description={t("page.open_platform.subtitle")}
      />

      <ConsoleTabs
        tabs={tabs}
        value={activeTab}
        onChange={handleTabChange}
        ariaLabel="Open Platform Tabs"
      />

      {activeTab === "overview" && canOverview && <OverviewSection />}
      {activeTab === "credentials" && canCredentials && <CredentialsSection />}
      {activeTab === "webhooks" && canWebhooks && <WebhooksSection />}
    </div>
  );
}
