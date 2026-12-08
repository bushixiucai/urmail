import * as React from "react";
import { cn } from "@/lib/utils";

export interface WorkspacePageHeaderProps {
  title: React.ReactNode;
  subtitle?: React.ReactNode;
  actions?: React.ReactNode;
  compact?: boolean;
  borderless?: boolean;
  className?: string;
}

export function WorkspacePageHeader({
  title,
  subtitle,
  actions,
  compact = false,
  borderless = false,
  className,
}: WorkspacePageHeaderProps) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-3",
        compact ? "px-4 py-3 md:px-6" : "px-4 py-4 md:px-6",
        !borderless && "border-b border-border/60",
        className,
      )}
    >
      <div className="min-w-0 space-y-0.5">
        <h1 className="text-xl font-semibold tracking-tight text-foreground truncate">
          {title}
        </h1>
        {subtitle && (
          <p className="text-sm text-muted-foreground">{subtitle}</p>
        )}
      </div>
      {actions && (
        <div className="flex flex-wrap items-center gap-2 shrink-0">
          {actions}
        </div>
      )}
    </div>
  );
}
