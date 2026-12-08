import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

export interface PluginsGovernanceTabsProps {
  active: "sources" | "governance";
}

export function PluginsGovernanceTabs({ active }: PluginsGovernanceTabsProps) {
  const { t } = useTranslation();

  const tabs = [
    {
      id: "sources" as const,
      to: "/console/plugins/sources",
      label: t("page.plugins.tab_sources_publishers", {
        defaultValue: "Catalog Sources & Publishers",
      }),
    },
    {
      id: "governance" as const,
      to: "/console/plugins/governance",
      label: t("page.plugins.tab_capabilities_preflight", {
        defaultValue: "Capabilities & Upgrade Preflight",
      }),
    },
  ];

  return (
    <div
      role="tablist"
      aria-label={t("page.plugins.sources_governance_tabs_label", {
        defaultValue: "Sources & Governance",
      })}
      className="flex flex-wrap items-center gap-1 border-b border-border"
    >
      {tabs.map((tab) => {
        const isSelected = active === tab.id;
        return (
          <Link
            key={tab.id}
            to={tab.to}
            role="tab"
            aria-selected={isSelected}
            className={cn(
              "inline-flex items-center px-3.5 py-2 text-sm font-medium border-b-2 -mb-px transition-colors",
              isSelected
                ? "border-primary text-foreground"
                : "border-transparent text-muted-foreground hover:text-foreground hover:border-border",
            )}
          >
            {tab.label}
          </Link>
        );
      })}
    </div>
  );
}
