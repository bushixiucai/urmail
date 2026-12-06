import { useTranslation } from "react-i18next";
import { PageHeader } from "@/components/console";
import { CaddySitesPanel } from "./caddy-sites-panel";

export function SitesPage() {
  const { t } = useTranslation();
  return (
    <div className="space-y-6">
      <PageHeader
        title={t("system.tab_sites", { defaultValue: "Web 站点 (Caddy)" })}
        description={t("caddy_sites.description", {
          defaultValue:
            "直接复用系统 Caddy 托管静态网站、反向代理或混合路径站点，联动平台 DNS 与统一 ACME 证书。",
        })}
      />
      <CaddySitesPanel />
    </div>
  );
}
