import * as React from "react";
import { cn } from "@/lib/utils";
import { vellumEyebrow } from "./vellum";

export interface WorkspacePageHeaderProps {
  eyebrow?: React.ReactNode;
  title: React.ReactNode;
  subtitle?: React.ReactNode;
  actions?: React.ReactNode;
  compact?: boolean;
  borderless?: boolean;
  className?: string;
}

export function WorkspacePageHeader({
  eyebrow,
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
        !borderless && "border-b border-[var(--um-border)]",
        className,
      )}
    >
      <div className="min-w-0 space-y-0.5">
        {eyebrow && <p className={vellumEyebrow}>{eyebrow}</p>}
        <h1
          className={cn(
            "truncate font-semibold tracking-[-0.025em] text-[var(--um-ink)]",
            compact ? "text-xl leading-tight" : "text-[26px] leading-[1.2]",
          )}
        >
          {title}
        </h1>
        {subtitle && (
          <p className="text-sm text-[var(--um-ink-secondary)]">{subtitle}</p>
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
