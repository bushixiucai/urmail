import "@/features/webmail-next/theme-vellum.css";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { ArrowRight, Languages, Layers, Settings2 } from "lucide-react";
import {
  BrandAppearance,
  safeBrandURL,
  usePublicBrand,
} from "@/components/brand/public-brand";
import { useAuth } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { Button } from "@/components/ui/button";

export function HomePage() {
  const { t } = useTranslation();
  const brand = usePublicBrand();
  const { isAuthenticated } = useAuth();
  const { locale, setLocale } = useI18nLocale();
  const brandName = brand?.name?.trim() || t("home.brand_fallback");
  const logo = safeBrandURL(brand?.logo_url);
  const consoleHref = isAuthenticated ? "/console" : "/login?next=/console";

  return (
    <div className="vellum-shell home-surface min-h-screen bg-[var(--home-paper)] text-[var(--home-ink)]">
      <BrandAppearance brand={brand} />
      <style>{`
        .home-surface {
          --home-paper: var(--vellum-ground);
          --home-ink: var(--vellum-ink);
          --home-mute: var(--vellum-ink-secondary);
          --home-line: var(--vellum-border);
          --home-accent: var(--primary);
          --home-accent-fg: var(--primary-foreground);
        }
        .home-display {
          font-family: "PingFang SC", "Noto Sans SC", system-ui, sans-serif;
        }
        .home-hero-field {
          background:
            radial-gradient(120% 80% at 85% 15%, color-mix(in oklab, var(--home-accent) 22%, transparent), transparent 55%),
            radial-gradient(90% 70% at 10% 90%, oklch(0.92 0.02 240 / 0.7), transparent 50%),
            linear-gradient(165deg, oklch(0.97 0.01 95), oklch(0.94 0.015 240));
        }
        .dark .home-hero-field {
          background:
            radial-gradient(120% 80% at 85% 15%, color-mix(in oklab, var(--home-accent) 20%, transparent), transparent 55%),
            radial-gradient(90% 70% at 10% 90%, oklch(0.24 0.03 255 / 0.55), transparent 50%),
            linear-gradient(165deg, oklch(0.16 0.01 260), oklch(0.13 0.012 250));
        }
        .home-hero-field::after {
          content: "";
          position: absolute;
          inset: 0;
          background-image:
            linear-gradient(105deg, transparent 40%, oklch(0.2 0.02 255 / 0.04) 40.5%, transparent 41%),
            linear-gradient(105deg, transparent 62%, oklch(0.2 0.02 255 / 0.05) 62.5%, transparent 63%),
            linear-gradient(105deg, transparent 78%, oklch(0.2 0.02 255 / 0.04) 78.5%, transparent 79%);
          pointer-events: none;
        }
        @keyframes home-rise {
          from { opacity: 0; transform: translateY(12px); filter: blur(4px); }
          to { opacity: 1; transform: translateY(0); filter: blur(0); }
        }
        .home-rise {
          animation: home-rise 700ms cubic-bezier(0.16, 1, 0.3, 1) both;
        }
        .home-rise-delay { animation-delay: 90ms; }
        .home-rise-delay-2 { animation-delay: 160ms; }
        @media (prefers-reduced-motion: reduce) {
          .home-rise { animation: none; }
        }
        .home-surface ::selection {
          background: color-mix(in oklab, var(--home-accent) 35%, white);
          color: var(--home-ink);
        }
      `}</style>

      <header className="relative z-10 flex items-center justify-between gap-4 px-5 py-5 sm:px-10">
        <Link
          to="/"
          className="home-display flex items-center gap-3 text-lg font-bold tracking-tight"
        >
          {logo ? (
            <img
              src={logo}
              alt=""
              className="h-8 max-w-[140px] object-contain"
            />
          ) : null}
          <span>{brandName}</span>
        </Link>
        <nav className="flex flex-wrap items-center gap-2 text-sm">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => setLocale(locale === "zh-CN" ? "en" : "zh-CN")}
            className="text-[var(--home-mute)] hover:text-[var(--home-ink)]"
          >
            <Languages className="mr-1.5 h-3.5 w-3.5" />
            {locale === "zh-CN" ? "English" : "中文"}
          </Button>
          <Button
            asChild
            size="sm"
            className="bg-[var(--home-accent)] text-[var(--home-accent-fg)] hover:opacity-90"
          >
            <Link to="/login">{t("home.nav_login")}</Link>
          </Button>
        </nav>
      </header>

      <section className="home-hero-field relative isolate min-h-[min(92vh,920px)] overflow-hidden border-b border-[var(--home-line)]">
        <div className="relative z-10 mx-auto flex min-h-[min(92vh,920px)] max-w-6xl flex-col justify-end gap-8 px-5 pb-16 pt-24 sm:px-10 sm:pb-24">
          <p className="home-display home-rise text-[clamp(3rem,12vw,6rem)] font-extrabold leading-[0.92] tracking-[-0.035em]">
            {brandName}
          </p>
          <div className="home-rise home-rise-delay max-w-2xl space-y-4">
            <h1 className="home-display text-[clamp(1.75rem,4vw,2.75rem)] font-semibold leading-tight tracking-[-0.02em]">
              {t("home.headline")}
            </h1>
            <p className="max-w-[42rem] text-base leading-relaxed text-[var(--home-mute)] sm:text-lg">
              {t("home.support")}
            </p>
          </div>
          <div className="home-rise home-rise-delay-2 flex flex-wrap gap-3">
            <Button
              asChild
              size="lg"
              className="h-12 rounded-md bg-[var(--home-accent)] px-6 text-[var(--home-accent-fg)] hover:opacity-90"
            >
              <Link to="/login">
                {t("home.nav_login")}
                <ArrowRight className="ml-2 h-4 w-4" />
              </Link>
            </Button>
            <Button
              asChild
              size="lg"
              variant="outline"
              className="h-12 rounded-md border-[var(--home-ink)]/25 bg-transparent px-6 text-[var(--home-ink)] hover:bg-[var(--home-ink)]/5"
            >
              <Link to="/workspace">{t("home.cta_workspace")}</Link>
            </Button>
          </div>
        </div>
      </section>

      <section className="mx-auto max-w-6xl space-y-10 px-5 py-20 sm:px-10">
        <div className="max-w-2xl space-y-3">
          <h2 className="home-display text-3xl font-semibold tracking-[-0.02em]">
            {t("home.entries_title")}
          </h2>
          <p className="text-[var(--home-mute)]">{t("home.entries_support")}</p>
        </div>
        <div className="grid gap-0 border-y border-[var(--home-line)] md:grid-cols-2">
          {[
            {
              icon: Layers,
              title: t("home.entry_workspace_title"),
              body: t("home.entry_workspace_body"),
              cta: t("home.entry_workspace_cta"),
              to: "/workspace",
              external: false,
            },
            {
              icon: Settings2,
              title: t("home.entry_console_title"),
              body: t("home.entry_console_body"),
              cta: t("home.entry_console_cta"),
              to: consoleHref,
              external: false,
            },
          ].map((entry, index) => {
            const Icon = entry.icon;
            const cardClass = `group flex flex-col gap-5 px-0 py-8 transition-colors hover:bg-[var(--home-ink)]/[0.03] md:px-8 ${
              index > 0 ? "md:border-l md:border-[var(--home-line)]" : ""
            } ${index > 0 ? "border-t border-[var(--home-line)] md:border-t-0" : ""}`;
            const cardBody = (
              <>
                <Icon
                  className="h-5 w-5 text-[var(--home-ink)]"
                  strokeWidth={1.75}
                />
                <div className="space-y-2">
                  <h3 className="home-display text-xl font-semibold tracking-tight">
                    {entry.title}
                  </h3>
                  <p className="text-sm leading-relaxed text-[var(--home-mute)]">
                    {entry.body}
                  </p>
                </div>
                <span className="mt-auto inline-flex items-center gap-2 text-sm font-medium text-[var(--home-ink)]">
                  {entry.cta}
                  <ArrowRight className="h-3.5 w-3.5 transition-transform group-hover:translate-x-0.5" />
                </span>
              </>
            );
            return entry.external ? (
              <a
                key={entry.to + entry.title}
                href={entry.to}
                className={cardClass}
              >
                {cardBody}
              </a>
            ) : (
              <Link
                key={entry.to + entry.title}
                to={entry.to}
                className={cardClass}
              >
                {cardBody}
              </Link>
            );
          })}
        </div>
      </section>

      <section className="border-t border-[var(--home-line)] bg-[var(--vellum-surface-muted)]">
        <div className="mx-auto max-w-6xl space-y-10 px-5 py-20 sm:px-10">
          <div className="max-w-2xl space-y-3">
            <h2 className="home-display text-3xl font-semibold tracking-[-0.02em]">
              {t("home.capabilities_title")}
            </h2>
            <p className="text-[var(--home-mute)]">
              {t("home.capabilities_support")}
            </p>
          </div>
          <ul className="grid gap-10 md:grid-cols-3">
            {[
              {
                title: t("home.cap_webmail_title"),
                body: t("home.cap_webmail_body"),
              },
              {
                title: t("home.cap_calendar_title"),
                body: t("home.cap_calendar_body"),
              },
              {
                title: t("home.cap_directory_title"),
                body: t("home.cap_directory_body"),
              },
              {
                title: t("home.cap_tasks_title"),
                body: t("home.cap_tasks_body"),
              },
              {
                title: t("home.cap_plugins_title"),
                body: t("home.cap_plugins_body"),
              },
              {
                title: t("home.cap_domain_title"),
                body: t("home.cap_domain_body"),
              },
            ].map((item) => (
              <li
                key={item.title}
                className="space-y-3 border-t border-[var(--home-line)] pt-6"
              >
                <h3 className="home-display text-lg font-semibold tracking-tight">
                  {item.title}
                </h3>
                <p className="text-sm leading-relaxed text-[var(--home-mute)]">
                  {item.body}
                </p>
              </li>
            ))}
          </ul>
        </div>
      </section>

      <footer className="border-t border-[var(--home-line)]">
        <div className="mx-auto flex max-w-6xl flex-col gap-6 px-5 py-10 sm:flex-row sm:items-center sm:justify-between sm:px-10">
          <p className="home-display text-sm font-semibold">{brandName}</p>
          <div className="flex flex-wrap gap-x-5 gap-y-2 text-sm text-[var(--home-mute)]">
            <Link to="/login" className="hover:text-[var(--home-ink)]">
              {t("home.nav_login")}
            </Link>
            <Link to="/workspace" className="hover:text-[var(--home-ink)]">
              {t("home.cta_workspace")}
            </Link>
            <Link to="/guides/clients" className="hover:text-[var(--home-ink)]">
              {t("home.footer_guides")}
            </Link>
          </div>
          <p className="text-xs text-[var(--home-mute)]">
            {t("home.footer_note")}
          </p>
        </div>
      </footer>
    </div>
  );
}
