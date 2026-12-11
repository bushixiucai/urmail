import type { ReactNode } from "react";
import { AlertCircle, AlertTriangle, CheckCircle2, Info } from "lucide-react";
import { cn } from "@/lib/utils";

type AlertVariant = "info" | "success" | "warning" | "destructive";

interface InlineAlertProps {
  variant?: AlertVariant;
  title?: string;
  message: ReactNode;
  action?: ReactNode;
  className?: string;
}

const variantStyles: Record<AlertVariant, string> = {
  info: "border-[var(--console-border,var(--border))] bg-muted/40 text-foreground",
  success:
    "border-[var(--um-success-border)] bg-[var(--um-success-fill)] text-[var(--um-success-text)]",
  warning:
    "border-[var(--um-warning-border)] bg-[var(--um-warning-fill)] text-[var(--um-warning-text)]",
  destructive:
    "border-[var(--um-danger-border)] bg-[var(--um-danger-fill)] text-[var(--um-danger-text)]",
};

const variantIcons: Record<
  AlertVariant,
  React.ComponentType<{ className?: string }>
> = {
  info: Info,
  success: CheckCircle2,
  warning: AlertTriangle,
  destructive: AlertCircle,
};

export function InlineAlert({
  variant = "destructive",
  title,
  message,
  action,
  className,
}: InlineAlertProps) {
  const Icon = variantIcons[variant];
  return (
    <div
      role={variant === "destructive" ? "alert" : "status"}
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-lg border px-4 py-3 text-sm",
        variantStyles[variant],
        className,
      )}
    >
      <div className="flex items-start gap-2.5 min-w-0 flex-1">
        <Icon className="h-4 w-4 shrink-0 mt-0.5" />
        <div className="min-w-0 space-y-0.5">
          {title && <p className="font-medium leading-snug">{title}</p>}
          <div className="break-words leading-snug">{message}</div>
        </div>
      </div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  );
}
