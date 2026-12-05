import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Blocks, Code2, KeyRound, Shield } from "lucide-react";
import { cn } from "@/lib/utils";
import { OverviewSection } from "./overview-section";
import { CredentialsSection } from "./credentials-section";
import { IntegrationsSection } from "./integrations-section";
import { SsoSection } from "./sso-section";

interface OpenPlatformPageProps {
  mode?: "platform" | "tenant";
}

export function OpenPlatformPage({ mode = "platform" }: OpenPlatformPageProps) {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();

  const validTabs =
    mode === "platform"
      ? (["overview", "credentials", "integrations"] as const)
      : (["overview", "credentials", "integrations", "sso"] as const);

  type OpenPlatformTab = "overview" | "credentials" | "integrations" | "sso";

  const paramTab = searchParams.get("tab");
  const activeTab: OpenPlatformTab =
    paramTab && (validTabs as readonly string[]).includes(paramTab)
      ? (paramTab as OpenPlatformTab)
      : "overview";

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

  const tabs: Array<{
    id: OpenPlatformTab;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
  }> = [
    {
      id: "overview",
      label: t("page.open_platform.tab_overview"),
      icon: Code2,
    },
    {
      id: "credentials",
      label: t("page.open_platform.tab_credentials"),
      icon: KeyRound,
    },
    {
      id: "integrations",
      label: t("page.open_platform.tab_integrations"),
      icon: Blocks,
    },
    ...(mode === "tenant"
      ? [
          {
            id: "sso" as const,
            label: t("page.open_platform.tab_sso"),
            icon: Shield,
          },
        ]
      : []),
  ];

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {mode === "platform"
            ? t("page.open_platform.title")
            : t("page.open_platform.tenant_title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {mode === "platform"
            ? t("page.open_platform.subtitle")
            : t("page.open_platform.tenant_subtitle")}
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

      {activeTab === "overview" && <OverviewSection />}
      {activeTab === "credentials" && <CredentialsSection mode={mode} />}
      {activeTab === "integrations" && <IntegrationsSection mode={mode} />}
      {activeTab === "sso" && mode === "tenant" && <SsoSection />}
    </div>
  );
}
