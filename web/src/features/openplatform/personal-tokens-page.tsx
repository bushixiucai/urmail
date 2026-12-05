import { useTranslation } from "react-i18next";
import { PersonalTokensSection } from "./personal-tokens-section";

export function PersonalTokensPage() {
  const { t } = useTranslation();

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">
          {t("page.open_platform.personal.title")}
        </h2>
        <p className="text-sm text-muted-foreground">
          {t("page.open_platform.personal.desc")}
        </p>
      </div>
      <PersonalTokensSection authMode="panel" />
    </div>
  );
}
