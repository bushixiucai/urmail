import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Blocks, FileJson, Layers, Settings2, Store } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { ConsoleTabs, type ConsoleTabItem } from "@/components/console";

export type PluginsAppCenterTab =
  "installed" | "catalog" | "sources" | "governance" | "declarative";

export interface PluginsGovernanceTabsProps {
  active: PluginsAppCenterTab;
}

const TAB_ROUTES: Record<PluginsAppCenterTab, string> = {
  installed: "/console/plugins",
  catalog: "/console/plugins/catalog",
  sources: "/console/plugins/sources",
  governance: "/console/plugins/governance",
  declarative: "/console/plugins/declarative",
};

export function PluginsGovernanceTabs({ active }: PluginsGovernanceTabsProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const auth = useOptionalAuth();
  const canAccessPlugins = auth
    ? auth.hasPermission("plugins:read") || auth.hasPermission("plugins:write")
    : true;

  const tabs: ConsoleTabItem<PluginsAppCenterTab>[] = [
    {
      id: "installed",
      label: t("nav.plugins_installed", {
        defaultValue: "Installed apps",
      }),
      icon: Blocks,
      hidden: !canAccessPlugins,
    },
    {
      id: "catalog",
      label: t("nav.plugins_catalog", {
        defaultValue: "App catalog",
      }),
      icon: Store,
      hidden: !canAccessPlugins,
    },
    {
      id: "sources",
      label: t("page.plugins.tab_sources_publishers", {
        defaultValue: "Catalog Sources & Publishers",
      }),
      icon: Settings2,
      hidden: !canAccessPlugins,
    },
    {
      id: "governance",
      label: t("page.plugins.tab_capabilities_preflight", {
        defaultValue: "Capabilities & Upgrade Preflight",
      }),
      icon: Layers,
      hidden: !canAccessPlugins,
    },
    {
      id: "declarative",
      label: t("declarative_app.tab"),
      icon: FileJson,
      hidden: !canAccessPlugins,
    },
  ];

  return (
    <ConsoleTabs
      tabs={tabs}
      value={active}
      onChange={(next) => {
        if (next !== active) {
          navigate(TAB_ROUTES[next]);
        }
      }}
      ariaLabel={t("nav.plugins", {
        defaultValue: "Apps",
      })}
    />
  );
}
