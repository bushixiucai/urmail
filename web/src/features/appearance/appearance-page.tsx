import { useState } from "react";
import { Link, Navigate, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Palette, Paintbrush, Store } from "lucide-react";
import { useConsoleBreadcrumb } from "@/app/console-context";
import {
  ConsoleTabs,
  PageHeader,
  type ConsoleTabItem,
} from "@/components/console";
import { Button } from "@/components/ui/button";
import { ThemesCatalogTab } from "./themes-catalog-tab";
import { ThemesGalleryPage } from "./themes-gallery-page";

type AppearanceTab = "themes" | "catalog";

export function AppearancePage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();

  const searchParams = new URLSearchParams(location.search);
  const isCatalogRedirect =
    location.pathname.endsWith("/themes") &&
    searchParams.get("tab") === "catalog";

  const activeTab: AppearanceTab = location.pathname.endsWith("/catalog")
    ? "catalog"
    : "themes";

  useConsoleBreadcrumb(
    activeTab === "catalog"
      ? t("appearance.tab_catalog", { defaultValue: "主题目录" })
      : location.pathname.startsWith("/console/appearance/themes")
        ? t("appearance.themes_library", { defaultValue: "主题库" })
        : null,
  );

  const [galleryRefreshKey, setGalleryRefreshKey] = useState(0);

  if (isCatalogRedirect) {
    return <Navigate to="/console/appearance/catalog" replace />;
  }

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
  ];

  const handleTabChange = (next: AppearanceTab) => {
    navigate(
      next === "catalog"
        ? "/console/appearance/catalog"
        : "/console/appearance/themes",
    );
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("appearance.title", { defaultValue: "Appearance" })}
        description={t("appearance.subtitle", {
          defaultValue: "管理已安装的主题、品牌身份、Logo、配色与布局预设。",
        })}
        actions={
          <Button asChild size="sm" data-testid="appearance-customize-cta">
            <Link to="/console/appearance/customize">
              <Paintbrush className="h-3.5 w-3.5 mr-1.5" />
              {t("appearance.tab_customize", { defaultValue: "自定义" })}
            </Link>
          </Button>
        }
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
