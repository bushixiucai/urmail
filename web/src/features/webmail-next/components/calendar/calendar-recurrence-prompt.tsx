import { useTranslation } from "react-i18next";
import { Repeat } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

export type RecurrenceScope = "single" | "following" | "series";

interface CalendarRecurrencePromptProps {
  open: boolean;
  mode: "edit" | "delete";
  summary: string;
  onSelect: (scope: RecurrenceScope) => void;
  onCancel: () => void;
}

export function CalendarRecurrencePrompt({
  open,
  mode,
  summary,
  onSelect,
  onCancel,
}: CalendarRecurrencePromptProps) {
  const { t } = useTranslation();

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel();
      }}
    >
      <DialogContent
        data-testid="calendar-recurrence-prompt"
        className="sm:max-w-md border-[var(--vellum-border)] bg-[var(--vellum-ground)] text-[var(--vellum-ink)]"
      >
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-base">
            <Repeat className="h-4 w-4 text-[var(--vellum-ai-accent-strong)]" />
            <span>
              {mode === "delete"
                ? t("webmail_next.calendar_recurrence_delete_title")
                : t("webmail_next.calendar_recurrence_title")}
            </span>
          </DialogTitle>
        </DialogHeader>

        <p className="text-sm font-medium text-[var(--vellum-ink)] break-words">
          {summary}
        </p>

        <div className="grid gap-2 py-1">
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-single"
            onClick={() => onSelect("single")}
            className="justify-start border-[var(--vellum-border)] bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink)]"
          >
            {t("webmail_next.calendar_recurrence_single")}
          </Button>
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-following"
            onClick={() => onSelect("following")}
            className="justify-start border-[var(--vellum-border)] bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink)]"
          >
            {t("webmail_next.calendar_recurrence_following")}
          </Button>
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-series"
            onClick={() => onSelect("series")}
            className="justify-start border-[var(--vellum-border)] bg-[var(--vellum-surface)] hover:bg-[var(--vellum-row-hover)] text-[var(--vellum-ink)]"
          >
            {t("webmail_next.calendar_recurrence_series")}
          </Button>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            onClick={onCancel}
            className="text-[var(--vellum-ink-secondary)] hover:bg-[var(--vellum-row-hover)]"
          >
            {t("action.cancel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
