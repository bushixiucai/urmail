import { useLocation, useParams, useSearchParams } from "react-router-dom";
import "./extensions/mail-source";
import { WebmailNextWorkbench } from "./webmail-next-workbench";
import { WebmailErrorBoundary } from "./components/webmail-error-boundary";
import { WebmailSessionExpiredBanner } from "./components/webmail-session-expired-banner";
import type { AppSuiteModule } from "./components/webmail-app-rail";
import type { SettingsTab } from "./components/settings/webmail-settings-drawer";

const VALID_SETTINGS_TABS = new Set<SettingsTab>([
  "account",
  "quota",
  "signatures",
  "snippets",
  "rules",
  "vacation",
  "forwarding",
  "privacy",
  "import",
  "ai",
  "appearance",
]);

export function WebmailNextEntry() {
  const params = useParams<{ folderEnc?: string }>();
  const [searchParams] = useSearchParams();
  const location = useLocation();

  const folder = params.folderEnc || searchParams.get("folder") || "INBOX";

  const moduleParam = searchParams.get("module");
  const initialModule: AppSuiteModule =
    location.pathname.endsWith("/calendar") || moduleParam === "calendar"
      ? "calendar"
      : location.pathname.endsWith("/contacts") || moduleParam === "contacts"
        ? "contacts"
        : "mail";

  const settingsParam = searchParams.get("settings") as SettingsTab | null;
  const initialSettingsTab =
    settingsParam && VALID_SETTINGS_TABS.has(settingsParam)
      ? settingsParam
      : undefined;

  const initialOpenGuides = searchParams.get("guides") === "1";

  return (
    <WebmailErrorBoundary>
      {/* Session-expiry recovery surface: keeps the loaded UI usable and
          routes re-login back to the current position (REVIEW-UX-001). */}
      <WebmailSessionExpiredBanner />
      <WebmailNextWorkbench
        initialFolder={folder}
        initialModule={initialModule}
        initialSettingsTab={initialSettingsTab}
        initialOpenGuides={initialOpenGuides}
      />
    </WebmailErrorBoundary>
  );
}
