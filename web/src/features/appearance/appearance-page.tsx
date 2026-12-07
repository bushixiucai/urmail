import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Palette, Paintbrush } from "lucide-react";
import {
  ConsoleTabs,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { ThemesGalleryPage } from "./themes-gallery-page";

type AppearanceTab = "themes" | "customize";

export function AppearancePage() {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const tabs: ConsoleTabItem<AppearanceTab>[] = [
    {
      id: "themes",
      label: t("appearance.tab_themes", { defaultValue: "Themes" }),
      icon: Palette,
    },
    {
      id: "customize",
      label: t("appearance.tab_customize", { defaultValue: "Customize" }),
      icon: Paintbrush,
    },
  ];

  const handleTabChange = (next: AppearanceTab) => {
    if (next === "customize") {
      navigate("/console/appearance/customize");
    }
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("appearance.title", { defaultValue: "Appearance" })}
        description={t("appearance.subtitle", {
          defaultValue:
            "Manage installed webmail themes, brand identity, logos, colors, and layout presets.",
        })}
      />

      <ConsoleTabs
        tabs={tabs}
        value="themes"
        onChange={handleTabChange}
        ariaLabel={t("appearance.tabs_aria", {
          defaultValue: "Appearance sections",
        })}
      />

      <ThemesGalleryPage />
    </div>
  );
}
