import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Globe, Server } from "lucide-react";
import {
  ConsoleTabs,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { BrandHostsPanel } from "./brand-hosts-panel";
import { CaddySitesPanel } from "./caddy-sites-panel";

type SitesTab = "sites" | "hosts";

export function SitesPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();

  const availableTabs: ConsoleTabItem<SitesTab>[] = [
    {
      id: "sites",
      label: t("system.tab_sites", { defaultValue: "Web 站点 (Caddy)" }),
      icon: Globe,
    },
    {
      id: "hosts",
      label: t("system.tab_hosts", { defaultValue: "访问主机" }),
      icon: Server,
    },
  ];

  const requestedTab = searchParams.get("tab") as SitesTab | null;
  const activeTab: SitesTab = requestedTab === "hosts" ? "hosts" : "sites";

  const setActiveTab = (tab: SitesTab) => {
    setSearchParams({ tab }, { replace: true });
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("system.sites_and_hosts_title", {
          defaultValue: "站点与主机",
        })}
        description={t("caddy_sites.description", {
          defaultValue:
            "直接复用系统 Caddy 托管静态网站、反向代理或混合路径站点，联动平台 DNS 与统一 ACME 证书。",
        })}
      />
      <ConsoleTabs
        tabs={availableTabs}
        value={activeTab}
        onChange={setActiveTab}
      />
      {activeTab === "sites" && <CaddySitesPanel />}
      {activeTab === "hosts" && <BrandHostsPanel />}
    </div>
  );
}
