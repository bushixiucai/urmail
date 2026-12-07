import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Blocks,
  Code2,
  KeyRound,
  Palette,
  Shield,
  Webhook,
} from "lucide-react";
import { ConsoleTabs, PageHeader } from "@/components/console";
import { useOptionalAuth } from "@/app/auth-context";
import { OverviewSection } from "./overview-section";
import { CredentialsSection } from "./credentials-section";
import { PluginsSection } from "./plugins-section";
import { ThemesSection } from "./themes-section";
import { WebhooksSection } from "./webhooks-section";
import { SsoSection } from "./sso-section";

type OpenPlatformTab =
  | "overview"
  | "credentials"
  | "plugins"
  | "themes"
  | "webhooks"
  | "sso";

export function OpenPlatformPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const auth = useOptionalAuth();

  const canOverview = auth
    ? auth.hasAnyPermission(
        "open_api:read",
        "open_api:write",
        "plugins:read",
        "plugins:write",
        "sso:read",
        "sso:write",
      )
    : true;
  const canCredentials = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;
  const canPlugins = auth
    ? auth.hasAnyPermission("plugins:read", "plugins:write")
    : true;
  const canWebhooks = auth
    ? auth.hasAnyPermission("open_api:read", "open_api:write")
    : true;
  const canSso = auth ? auth.hasAnyPermission("sso:read", "sso:write") : true;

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
    ...(canPlugins
      ? [
          {
            id: "plugins" as const,
            label: t("page.open_platform.tab_plugins", {
              defaultValue: "插件市场",
            }),
            icon: Blocks,
          },
          {
            id: "themes" as const,
            label: t("page.open_platform.tab_themes", {
              defaultValue: "Themes",
            }),
            icon: Palette,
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
    ...(canSso
      ? [
          {
            id: "sso" as const,
            label: t("page.open_platform.tab_sso"),
            icon: Shield,
          },
        ]
      : []),
  ];

  const rawTab = searchParams.get("tab");
  const normalizedTab = (
    rawTab === "integrations" ? "plugins" : rawTab
  ) as OpenPlatformTab | null;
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
      {activeTab === "plugins" && canPlugins && <PluginsSection />}
      {activeTab === "themes" && canPlugins && <ThemesSection />}
      {activeTab === "webhooks" && canWebhooks && <WebhooksSection />}
      {activeTab === "sso" && canSso && <SsoSection />}
    </div>
  );
}
