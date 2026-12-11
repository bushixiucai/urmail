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
import {
  calDialogContent,
  calDialogFooter,
  calDialogHeader,
  calDialogTitle,
  calGhostBtn,
  calSecondaryBtn,
} from "./calendar-styles";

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
        className={`sm:max-w-md ${calDialogContent}`}
      >
        <DialogHeader className={calDialogHeader}>
          <DialogTitle className={`flex items-center gap-2 ${calDialogTitle}`}>
            <Repeat className="h-4 w-4 text-[var(--um-ink-muted)]" />
            <span>
              {mode === "delete"
                ? t("webmail_next.calendar_recurrence_delete_title")
                : t("webmail_next.calendar_recurrence_title")}
            </span>
          </DialogTitle>
        </DialogHeader>

        <p className="break-words px-5 pt-4 text-[13px] font-medium text-[var(--um-ink)]">
          {summary}
        </p>

        <div className="grid gap-2 px-5 py-4">
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-single"
            onClick={() => onSelect("single")}
            className={`justify-start ${calSecondaryBtn} h-9`}
          >
            {t("webmail_next.calendar_recurrence_single")}
          </Button>
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-following"
            onClick={() => onSelect("following")}
            className={`justify-start ${calSecondaryBtn} h-9`}
          >
            {t("webmail_next.calendar_recurrence_following")}
          </Button>
          <Button
            type="button"
            variant="outline"
            data-testid="btn-recurrence-series"
            onClick={() => onSelect("series")}
            className={`justify-start ${calSecondaryBtn} h-9`}
          >
            {t("webmail_next.calendar_recurrence_series")}
          </Button>
        </div>

        <DialogFooter className={calDialogFooter}>
          <Button
            type="button"
            variant="ghost"
            onClick={onCancel}
            className={calGhostBtn}
          >
            {t("action.cancel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
