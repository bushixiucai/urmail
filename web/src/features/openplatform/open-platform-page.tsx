import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Blocks, Code2, KeyRound, Shield } from "lucide-react";
import { cn } from "@/lib/utils";
import { useOptionalAuth } from "@/app/auth-context";
import { OverviewSection } from "./overview-section";
import { CredentialsSection } from "./credentials-section";
import { IntegrationsSection } from "./integrations-section";
import { SsoSection } from "./sso-section";

type OpenPlatformTab = "overview" | "credentials" | "integrations" | "sso";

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
  const canIntegrations = auth
    ? auth.hasAnyPermission(
        "plugins:read",
        "plugins:write",
        "open_api:read",
        "open_api:write",
      )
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
    ...(canIntegrations
      ? [
          {
            id: "integrations" as const,
            label: t("page.open_platform.tab_integrations"),
            icon: Blocks,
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

  const paramTab = searchParams.get("tab") as OpenPlatformTab | null;
  const activeTab: OpenPlatformTab =
    paramTab && tabs.some((tab) => tab.id === paramTab)
      ? paramTab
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
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {t("page.open_platform.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("page.open_platform.subtitle")}
        </p>
      </div>

      <div className="border-b">
        <nav
          className="flex flex-wrap gap-2 -mb-px pb-1"
          aria-label="Open Platform Tabs"
        >
          {tabs.map((tab) => {
            const Icon = tab.icon;
            const isActive = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => handleTabChange(tab.id)}
                className={cn(
                  "flex items-center gap-2 px-3.5 py-2 text-sm font-medium rounded-t-lg border-b-2 transition-all cursor-pointer",
                  isActive
                    ? "border-primary text-primary bg-background shadow-xs font-semibold"
                    : "border-transparent text-muted-foreground hover:text-foreground hover:border-muted-foreground/30",
                )}
              >
                <Icon className="h-4 w-4" />
                <span>{tab.label}</span>
              </button>
            );
          })}
        </nav>
      </div>

      {activeTab === "overview" && canOverview && <OverviewSection />}
      {activeTab === "credentials" && canCredentials && <CredentialsSection />}
      {activeTab === "integrations" && canIntegrations && (
        <IntegrationsSection />
      )}
      {activeTab === "sso" && canSso && <SsoSection />}
    </div>
  );
}
