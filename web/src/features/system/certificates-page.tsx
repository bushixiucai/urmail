import { useTranslation } from "react-i18next";
import { PageHeader } from "@/components/console";
import { CertificatesAcmePanel } from "./certificates-acme-panel";
import { SitesCertificatesTabs } from "./sites-page";

export function CertificatesPage() {
  const { t } = useTranslation();
  return (
    <div className="space-y-6">
      <PageHeader
        title={t("system.tab_certificates", { defaultValue: "证书与 ACME" })}
        description={t("certificates.subtitle", {
          defaultValue:
            "统一管理全平台 TLS 证书清单、到期续期与 ACME 签发配置。",
        })}
      />
      <SitesCertificatesTabs active="certificates" />
      <CertificatesAcmePanel />
    </div>
  );
}
