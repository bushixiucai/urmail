import "@/features/webmail-next/theme-vellum.css";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

export function NotFoundPage() {
  const { t } = useTranslation();

  return (
    <main className="vellum-shell flex min-h-screen flex-col items-center justify-center gap-4 bg-background p-6 text-foreground">
      <div className="flex flex-col items-center gap-2 text-center">
        <span className="text-xs font-mono uppercase tracking-widest text-muted-foreground">
          404
        </span>
        <h1 className="text-2xl font-semibold tracking-tight">
          {t("error.NOT_FOUND")}
        </h1>
      </div>
      <div className="flex flex-wrap items-center justify-center gap-2">
        <Button asChild variant="default" size="sm">
          <Link to="/">
            {t("action.back_home", { defaultValue: "返回首页" })}
          </Link>
        </Button>
        <Button asChild variant="outline" size="sm">
          <Link to="/console">
            {t("layout.tenant_console", { defaultValue: "租户控制台" })}
          </Link>
        </Button>
        <Button asChild variant="outline" size="sm">
          <Link to="/webmail/inbox">
            {t("nav.webmail", { defaultValue: "网页邮箱" })}
          </Link>
        </Button>
      </div>
    </main>
  );
}
