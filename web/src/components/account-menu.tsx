import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Building2,
  Check,
  ChevronDown,
  Globe,
  Inbox,
  LogOut,
  Monitor,
  Moon,
  ShieldCheck,
  Sun,
} from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { useI18nLocale } from "@/app/providers";
import { useThemeMode, type ThemeMode } from "@/app/theme-provider";
import {
  clearMailboxSession,
  deleteMailboxSession,
  getMailboxAddress,
} from "@/features/webmail/mailbox-api";
import { purgeClientSessionCaches } from "@/lib/query-client";
import { Badge } from "@/components/ui/badge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

export interface AccountMenuProps {
  compact?: boolean;
  currentSurface: "webmail" | "console" | "platform";
  className?: string;
  onSignOut?: () => void | Promise<void>;
}

function getInitials(name?: string | null, email?: string | null): string {
  const source = (name || email || "U").trim();
  if (!source) return "U";
  const parts = source.split(/\s+/);
  if (parts.length >= 2) {
    return `${parts[0][0] ?? ""}${parts[1][0] ?? ""}`.toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

export function AccountMenu({
  compact = false,
  currentSurface,
  className,
  onSignOut,
}: AccountMenuProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const auth = useOptionalAuth();
  const { locale, setLocale } = useI18nLocale();
  const { mode, setMode, resolvedTheme } = useThemeMode();

  const mailboxAddress =
    currentSurface === "webmail" ? getMailboxAddress() : null;
  const user = auth?.user ?? null;
  const isAdmin = Boolean(auth?.isAdmin);
  const admin = auth?.admin ?? null;

  const email =
    (currentSurface === "webmail"
      ? mailboxAddress || user?.email
      : user?.email) || "";
  const displayName =
    (currentSurface === "webmail"
      ? mailboxAddress || user?.display_name || user?.email
      : user?.display_name || user?.email) || "";
  const initials = getInitials(
    currentSurface === "webmail" ? null : user?.display_name,
    email,
  );
  const roleLabel = admin?.role_preset
    ? t(`admins.preset_${admin.role_preset}`, {
        defaultValue: admin.role_preset,
      })
    : isAdmin
      ? t("account_menu.role_admin", { defaultValue: "Platform Admin" })
      : undefined;

  const isConsoleSurface =
    currentSurface === "console" || currentSurface === "platform";
  const showWorkspaces = Boolean(auth?.isAuthenticated && (admin || isAdmin));
  const canOpenDashboard = Boolean(
    showWorkspaces && auth?.hasAnyPermission("monitoring:read"),
  );

  const handleSignOut = async () => {
    if (onSignOut) {
      await onSignOut();
      return;
    }
    try {
      await Promise.allSettled([deleteMailboxSession(), auth?.logout()]);
    } finally {
      clearMailboxSession();
      purgeClientSessionCaches();
      navigate("/login", { replace: true });
    }
  };

  const ThemeIcon =
    mode === "system" ? Monitor : resolvedTheme === "dark" ? Moon : Sun;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={t("account_menu.label", { defaultValue: "Account menu" })}
          className={cn(
            "inline-flex items-center gap-2 rounded-md border border-transparent px-2 py-1.5 text-sm font-medium text-foreground transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            compact && "h-9 w-9 justify-center gap-0 p-0",
            className,
          )}
        >
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary text-xs font-semibold text-primary-foreground">
            {initials}
          </span>
          {!compact &&
            displayName &&
            (isConsoleSurface && roleLabel ? (
              <span className="flex min-w-0 flex-1 flex-col text-left leading-tight">
                <span className="truncate text-sm font-medium">
                  {displayName}
                </span>
                <span className="text-[11px] text-muted-foreground truncate">
                  {roleLabel}
                </span>
              </span>
            ) : (
              <span className="hidden max-w-[10rem] truncate sm:inline">
                {displayName}
              </span>
            ))}
          {!compact && (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          )}
        </button>
      </DropdownMenuTrigger>

      <DropdownMenuContent
        side={compact ? "right" : undefined}
        align="end"
        className="w-64"
      >
        <DropdownMenuLabel className="font-normal">
          <div className="flex flex-col gap-1">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-sm font-semibold text-foreground">
                {displayName || email}
              </span>
              {roleLabel && (
                <Badge variant="secondary" className="text-[10px] px-1.5 py-0">
                  {roleLabel}
                </Badge>
              )}
            </div>
            {email && displayName !== email && (
              <span className="truncate text-xs text-muted-foreground">
                {email}
              </span>
            )}
          </div>
        </DropdownMenuLabel>

        {showWorkspaces && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>
              {t("account_menu.workspace", { defaultValue: "Workspace" })}
            </DropdownMenuLabel>
            <DropdownMenuGroup>
              <DropdownMenuItem
                onSelect={() => {
                  if (currentSurface === "webmail") {
                    navigate("/workspace");
                  } else {
                    window.location.assign("/workspace");
                  }
                }}
              >
                <Inbox className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="flex-1">
                  {t("workspace.nav.home", { defaultValue: "Workspace" })}
                </span>
                {currentSurface === "webmail" && (
                  <Check className="h-3.5 w-3.5 text-primary" />
                )}
              </DropdownMenuItem>
              <DropdownMenuItem
                onSelect={() => {
                  if (isConsoleSurface) {
                    navigate("/console");
                  } else {
                    window.location.assign("/console/");
                  }
                }}
              >
                <Building2 className="h-3.5 w-3.5 text-muted-foreground" />
                <span className="flex-1">
                  {t("account_menu.admin_console", {
                    defaultValue: "管理控制台",
                  })}
                </span>
                {isConsoleSurface && (
                  <Check className="h-3.5 w-3.5 text-primary" />
                )}
              </DropdownMenuItem>
              {canOpenDashboard && (
                <DropdownMenuItem
                  onSelect={() => {
                    window.location.assign("/dashboard/?__urmail_enter=1");
                  }}
                >
                  <Activity className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="flex-1">
                    {t("nav.monitoring", { defaultValue: "系统监控" })}
                  </span>
                </DropdownMenuItem>
              )}
            </DropdownMenuGroup>
          </>
        )}

        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <Globe className="h-3.5 w-3.5 text-muted-foreground" />
              <span className="flex-1">{t("appearance.language")}</span>
              <span className="text-[11px] text-muted-foreground">
                {locale === "en" ? "EN" : "中文"}
              </span>
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              <DropdownMenuRadioGroup
                value={locale}
                onValueChange={(value) => setLocale(value)}
              >
                <DropdownMenuRadioItem value="zh-CN">
                  简体中文
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="en">
                  English
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuSubContent>
          </DropdownMenuSub>

          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <ThemeIcon className="h-3.5 w-3.5 text-muted-foreground" />
              <span className="flex-1">{t("appearance.theme")}</span>
              <span className="text-[11px] text-muted-foreground">
                {mode === "system"
                  ? t("appearance.system")
                  : mode === "dark"
                    ? t("appearance.dark")
                    : t("appearance.light")}
              </span>
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              <DropdownMenuRadioGroup
                value={mode}
                onValueChange={(value) => setMode(value as ThemeMode)}
              >
                <DropdownMenuRadioItem value="light">
                  {t("appearance.light")}
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="dark">
                  {t("appearance.dark")}
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="system">
                  {t("appearance.system")}
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        </DropdownMenuGroup>

        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          {auth && (
            <>
              <DropdownMenuItem onSelect={() => navigate("/console/account")}>
                <ShieldCheck className="h-3.5 w-3.5 text-muted-foreground" />
                <span>
                  {t("account_menu.security", {
                    defaultValue: "Account Security",
                  })}
                </span>
              </DropdownMenuItem>
              <DropdownMenuItem
                onSelect={() => navigate("/console/account?tab=tokens")}
              >
                <ShieldCheck className="h-3.5 w-3.5 text-muted-foreground" />
                <span>
                  {t("account_menu.personal_tokens", {
                    defaultValue: "Personal Tokens & Apps",
                  })}
                </span>
              </DropdownMenuItem>
            </>
          )}
          <DropdownMenuItem
            onSelect={() => void handleSignOut()}
            className="text-destructive focus:text-destructive"
          >
            <LogOut className="h-3.5 w-3.5" />
            <span>
              {t("account_menu.sign_out", { defaultValue: "Sign Out" })}
            </span>
          </DropdownMenuItem>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
