import "@/features/webmail-next/theme-default.css";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { usePublicBrand } from "@/components/brand/public-brand";
import { hasMailboxSession } from "@/features/webmail/mailbox-api";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";

/**
 * Client auto-configuration and collaboration setup guides. Third-round
 * client matrix only: iOS/iPadOS and macOS native apps, Thunderbird, and
 * Android via DAVx⁵ plus one EAS client. No unspecified-app promises.
 */

export function resolveMailHost(brandMailHost?: string): string {
  if (brandMailHost && brandMailHost.trim() !== "") {
    return brandMailHost.trim();
  }
  if (
    typeof window !== "undefined" &&
    window.location.hostname &&
    window.location.hostname !== "localhost" &&
    window.location.hostname !== "127.0.0.1"
  ) {
    return window.location.hostname;
  }
  return "mail.example.com";
}

export interface GuideSection {
  id: string;
  titleKey: string;
  stepKeys: string[];
}

export const GUIDE_SECTIONS: GuideSection[] = [
  {
    id: "ios",
    titleKey: "page.guides.ios.title",
    stepKeys: [
      "page.guides.ios.s1",
      "page.guides.ios.s2",
      "page.guides.ios.s3",
      "page.guides.ios.s4",
    ],
  },
  {
    id: "macos",
    titleKey: "page.guides.macos.title",
    stepKeys: ["page.guides.macos.s1", "page.guides.macos.s2"],
  },
  {
    id: "thunderbird",
    titleKey: "page.guides.thunderbird.title",
    stepKeys: [
      "page.guides.thunderbird.s1",
      "page.guides.thunderbird.s2",
      "page.guides.thunderbird.s3",
    ],
  },
  {
    id: "davx5",
    titleKey: "page.guides.davx5.title",
    stepKeys: ["page.guides.davx5.s1", "page.guides.davx5.s2"],
  },
  {
    id: "android_eas",
    titleKey: "page.guides.android_eas.title",
    stepKeys: ["page.guides.android_eas.s1", "page.guides.android_eas.s2"],
  },
];

export function allGuideKeys(): string[] {
  const keys: string[] = [
    "page.guides.title",
    "page.guides.intro",
    "page.guides.server",
    "page.guides.ports",
    "page.guides.eas_caveat",
    "page.guides.davx5.note",
    "page.guides.thunderbird.note",
  ];
  for (const section of GUIDE_SECTIONS) {
    keys.push(section.titleKey, ...section.stepKeys);
  }
  return keys;
}

export function ClientGuidesPage() {
  const { t } = useTranslation();
  const brand = usePublicBrand();
  const mailHost = resolveMailHost(brand?.mail_host);
  const mailboxActive = hasMailboxSession();

  return (
    <div className="um-shell bg-background text-foreground">
      <Card>
        <CardHeader>
          <CardTitle>{t("page.guides.title")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-6 text-sm">
          <p className="text-muted-foreground">{t("page.guides.intro")}</p>
          <div className="flex flex-wrap gap-x-2 gap-y-1">
            <span className="font-medium">{t("page.guides.server")}</span>
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">
              {mailHost}
            </code>
            <span className="text-muted-foreground">
              {t("page.guides.ports")}
            </span>
          </div>
          {GUIDE_SECTIONS.map((section) => (
            <section key={section.id} className="space-y-2">
              <h2 className="text-base font-semibold">{t(section.titleKey)}</h2>
              <ol className="list-decimal space-y-1 pl-5">
                {section.stepKeys.map((key) => (
                  <li key={key}>{t(key, { host: mailHost })}</li>
                ))}
              </ol>
              {section.id === "thunderbird" && (
                <p className="text-xs text-muted-foreground">
                  {t("page.guides.thunderbird.note")}
                </p>
              )}
              {section.id === "davx5" && (
                <p className="text-xs text-muted-foreground">
                  {t("page.guides.davx5.note")}
                </p>
              )}
            </section>
          ))}
          <p className="rounded border border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] p-3 text-xs text-[var(--um-warning-text)]">
            {t("page.guides.eas_caveat")}
          </p>
          <p className="flex flex-wrap items-center gap-4">
            {mailboxActive ? (
              <>
                <Link
                  to="/workspace/settings?tab=account"
                  className="text-primary underline"
                >
                  {t("settings.security.app_pw_title")}
                </Link>
                <Link
                  to="/workspace/mail"
                  className="text-muted-foreground underline"
                >
                  {t("people.back_to_mail")}
                </Link>
              </>
            ) : (
              <Link to="/login" className="text-primary underline">
                {t("login.submit")}
              </Link>
            )}
            <Link to="/" className="text-muted-foreground underline">
              {t("action.back_home", { defaultValue: "返回首页" })}
            </Link>
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
