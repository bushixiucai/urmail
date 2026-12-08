import { Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

interface WebmailAICueStripProps {
  onTriggerSummary: () => void;
  isLoading?: boolean;
  longMessage: boolean;
}

export function WebmailAICueStrip({
  onTriggerSummary,
  isLoading,
  longMessage,
}: WebmailAICueStripProps) {
  const { t } = useTranslation();

  return (
    <div
      data-testid="ai-cue-strip"
      className="h-10 px-4 bg-[var(--vellum-surface-muted)] border border-[var(--vellum-border)] rounded-lg mb-4 flex items-center justify-between"
    >
      <div className="flex items-center gap-2 text-xs text-[var(--vellum-ink)]">
        <span className="text-[var(--vellum-ai-accent)]">
          <Sparkles className="w-4 h-4" />
        </span>
        <span>
          {t(
            longMessage
              ? "webmail_next.ai_cue_long_mail"
              : "webmail_next.ai_cue_foreign_mail",
          )}
        </span>
      </div>
      <div className="flex items-center gap-2">
        <Button
          data-testid="btn-trigger-summary"
          type="button"
          size="sm"
          onClick={onTriggerSummary}
          disabled={isLoading}
          className="h-7 px-3 bg-[var(--vellum-cta)] hover:bg-[var(--vellum-cta-hover)] disabled:opacity-50 text-[var(--vellum-cta-foreground)] text-xs font-semibold rounded-md flex items-center gap-1.5 transition-colors"
        >
          <span>{t("webmail_next.ai_cue_trigger_btn")}</span>
        </Button>
      </div>
    </div>
  );
}
