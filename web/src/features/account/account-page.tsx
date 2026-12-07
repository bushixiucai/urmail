import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { KeyRound, Laptop, Lock, ShieldCheck } from "lucide-react";
import {
  PageHeader,
  SettingsShell,
  type SettingsShellItem,
} from "@/components/console";
import { MfaSettingsPage } from "@/features/auth/mfa-settings-page";
import { PersonalTokensSection } from "@/features/openplatform/personal-tokens-section";

type AccountTab = "password" | "mfa" | "sessions" | "tokens";

function resolveTab(raw: string | null): AccountTab {
  if (
    raw === "password" ||
    raw === "mfa" ||
    raw === "sessions" ||
    raw === "tokens"
  ) {
    return raw;
  }
  if (raw === "security") return "mfa";
  return "mfa";
}

export function AccountPage() {
  const { t } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = resolveTab(searchParams.get("tab"));

  const items: SettingsShellItem<AccountTab>[] = [
    {
      id: "password",
      label: t("page.account.tab_password", { defaultValue: "修改密码" }),
      icon: Lock,
    },
    {
      id: "mfa",
      label: t("page.account.tab_mfa", { defaultValue: "MFA 与 Telegram" }),
      icon: ShieldCheck,
    },
    {
      id: "sessions",
      label: t("page.account.tab_sessions", { defaultValue: "活跃会话" }),
      icon: Laptop,
    },
    {
      id: "tokens",
      label: t("account_menu.personal_tokens", {
        defaultValue: "个人访问令牌 (PAT)",
      }),
      icon: KeyRound,
    },
  ];

  const handleTabChange = (next: AccountTab) => {
    setSearchParams({ tab: next }, { replace: true });
  };

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("console.account.title", { defaultValue: "个人账号与安全" })}
        description={t("console.account.subtitle", {
          defaultValue: "管理登录密码、双因素认证、活跃会话与个人访问令牌。",
        })}
      />
      <SettingsShell
        items={items}
        value={activeTab}
        onChange={handleTabChange}
        ariaLabel={t("console.account.title", {
          defaultValue: "个人账号与安全",
        })}
      >
        {activeTab === "tokens" ? (
          <PersonalTokensSection authMode="panel" />
        ) : (
          <MfaSettingsPage section={activeTab} />
        )}
      </SettingsShell>
    </div>
  );
}
