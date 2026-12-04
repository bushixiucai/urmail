import { Calendar, Clock } from "lucide-react";
import { cn } from "@/lib/utils";

export interface DateTimePickerProps {
  id?: string;
  value: string;
  onChange: (value: string) => void;
  min?: string;
  max?: string;
  disabled?: boolean;
  className?: string;
  dateAriaLabel?: string;
  timeAriaLabel?: string;
}

function splitDateTime(value: string): { date: string; time: string } {
  if (!value) return { date: "", time: "" };
  const [datePart = "", timeRaw = ""] = value.split("T");
  const timePart = timeRaw.slice(0, 5);
  return { date: datePart, time: timePart };
}

export function DateTimePicker({
  id,
  value,
  onChange,
  min,
  max,
  disabled,
  className,
  dateAriaLabel = "Date",
  timeAriaLabel = "Time",
}: DateTimePickerProps) {
  const { date, time } = splitDateTime(value);
  const minDate = min?.split("T")[0];
  const maxDate = max?.split("T")[0];

  const handleDateChange = (nextDate: string) => {
    if (!nextDate) {
      onChange("");
      return;
    }
    onChange(`${nextDate}T${time || "09:00"}`);
  };

  const handleTimeChange = (nextTime: string) => {
    if (!date) {
      const today = new Date().toISOString().slice(0, 10);
      onChange(`${today}T${nextTime || "09:00"}`);
      return;
    }
    onChange(`${date}T${nextTime || "09:00"}`);
  };

  const inputClass =
    "h-9 rounded-md border border-input bg-background px-2.5 text-sm text-foreground shadow-sm transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

  return (
    <div className={cn("flex flex-wrap items-center gap-2", className)}>
      <div className="relative flex items-center">
        <Calendar className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-muted-foreground" />
        <input
          id={id}
          type="date"
          aria-label={dateAriaLabel}
          value={date}
          min={minDate}
          max={maxDate}
          disabled={disabled}
          onChange={(e) => handleDateChange(e.target.value)}
          className={cn(inputClass, "pl-8")}
        />
      </div>
      <div className="relative flex items-center">
        <Clock className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-muted-foreground" />
        <input
          id={id ? `${id}-time` : undefined}
          type="time"
          aria-label={timeAriaLabel}
          value={time}
          disabled={disabled}
          onChange={(e) => handleTimeChange(e.target.value)}
          className={cn(inputClass, "pl-8")}
        />
      </div>
    </div>
  );
}
