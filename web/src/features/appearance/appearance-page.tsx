import { useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Palette, Paintbrush, Store } from "lucide-react";
import { useConsoleBreadcrumb } from "@/app/console-context";
import {
  ConsoleTabs,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { ThemesCatalogTab } from "./themes-catalog-tab";
import { ThemesGalleryPage } from "./themes-gallery-page";

type AppearanceTab = "themes" | "catalog" | "customize";

export function AppearancePage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const isThemesSubRoute = location.pathname.startsWith(
    "/console/appearance/themes",
  );
  useConsoleBreadcrumb(
    isThemesSubRoute
      ? t("appearance.themes_library", { defaultValue: "主题库" })
      : null,
  );
  const [activeTab, setActiveTab] = useState<"themes" | "catalog">("themes");
  const [galleryRefreshKey, setGalleryRefreshKey] = useState(0);

  const tabs: ConsoleTabItem<AppearanceTab>[] = [
    {
      id: "themes",
      label: t("appearance.tab_themes", { defaultValue: "主题" }),
      icon: Palette,
    },
    {
      id: "catalog",
      label: t("appearance.tab_catalog", { defaultValue: "主题目录" }),
      icon: Store,
    },
    {
      id: "customize",
      label: t("appearance.tab_customize", { defaultValue: "自定义" }),
      icon: Paintbrush,
    },
  ];

  const handleTabChange = (next: AppearanceTab) => {
    if (next === "customize") {
      navigate("/console/appearance/customize");
      return;
    }
    setActiveTab(next);
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("appearance.title", { defaultValue: "Appearance" })}
        description={t("appearance.subtitle", {
          defaultValue: "管理已安装的主题、品牌身份、Logo、配色与布局预设。",
        })}
      />

      <ConsoleTabs
        tabs={tabs}
        value={activeTab}
        onChange={handleTabChange}
        ariaLabel={t("appearance.tabs_aria", {
          defaultValue: "Appearance sections",
        })}
      />

      {activeTab === "themes" ? (
        <ThemesGalleryPage key={galleryRefreshKey} />
      ) : (
        <ThemesCatalogTab
          onInstalled={() => setGalleryRefreshKey((prev) => prev + 1)}
        />
      )}
    </div>
  );
}
