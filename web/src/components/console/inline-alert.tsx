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
  info: "border-border bg-muted/50 text-foreground",
  success:
    "border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]",
  warning:
    "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]",
  destructive:
    "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]",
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
