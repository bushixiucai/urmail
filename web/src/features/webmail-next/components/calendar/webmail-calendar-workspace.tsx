import { useTranslation } from "react-i18next";
import { ArrowLeft, Calendar } from "lucide-react";
import { PeopleCalendarPanel } from "@/features/webmail/people-calendar-panel";

interface WebmailCalendarWorkspaceProps {
  onBackToMail: () => void;
}

export function WebmailCalendarWorkspace({
  onBackToMail,
}: WebmailCalendarWorkspaceProps) {
  const { t } = useTranslation();

  return (
    <section
      data-testid="webmail-calendar-workspace"
      className="flex-1 h-full flex flex-col overflow-hidden bg-[var(--vellum-ground)]"
    >
      <header className="h-12 px-4 border-b border-[var(--vellum-border)] bg-[var(--vellum-surface)] flex items-center justify-between shrink-0">
        <div className="flex items-center gap-2 text-sm font-semibold text-[var(--vellum-ink)]">
          <Calendar className="w-4 h-4 text-[var(--vellum-ink-secondary)]" />
          <span>{t("webmail_next.app_calendar", "Calendar")}</span>
        </div>
        <button
          type="button"
          data-testid="btn-calendar-back-to-mail"
          onClick={onBackToMail}
          className="px-3 py-1.5 rounded-md border border-[var(--vellum-border-strong)] bg-[var(--vellum-surface)] text-xs font-medium text-[var(--vellum-ink)] hover:bg-[var(--vellum-row-hover)] flex items-center gap-1.5"
        >
          <ArrowLeft className="w-3.5 h-3.5" />
          <span>{t("webmail_next.back_to_mail", "Back to Mail")}</span>
        </button>
      </header>

      <div className="flex-1 overflow-y-auto p-4 sm:p-6">
        <div className="max-w-5xl mx-auto bg-[var(--vellum-surface)] border border-[var(--vellum-border)] rounded-xl p-4 sm:p-6 shadow-xs">
          <PeopleCalendarPanel />
        </div>
      </div>
    </section>
  );
}
