import type { ComponentType, ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";

export interface ConsoleTabItem<T extends string = string> {
  id: T;
  label: string;
  icon?: ComponentType<{ className?: string }>;
  count?: number;
  badge?: ReactNode;
  hidden?: boolean;
}

interface ConsoleTabsProps<T extends string = string> {
  tabs: ConsoleTabItem<T>[];
  value: T;
  onChange: (next: T) => void;
  ariaLabel?: string;
  className?: string;
}

export function ConsoleTabs<T extends string = string>({
  tabs,
  value,
  onChange,
  ariaLabel,
  className,
}: ConsoleTabsProps<T>) {
  const { t } = useTranslation();
  const visible = tabs.filter((tab) => !tab.hidden);
  if (visible.length === 0) return null;

  return (
    <div
      className={cn(
        "border-b border-[var(--console-border,var(--border))]",
        className,
      )}
    >
      <nav
        className="flex items-center gap-1 -mb-px overflow-x-auto"
        aria-label={ariaLabel ?? t("console.tabs_aria")}
        role="tablist"
      >
        {visible.map((tab) => {
          const Icon = tab.icon;
          const active = tab.id === value;
          return (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => onChange(tab.id)}
              className={cn(
                "relative inline-flex items-center gap-2 px-3 py-2.5 text-sm border-b-2 transition-colors whitespace-nowrap cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-t-md",
                active
                  ? "border-foreground text-foreground font-medium"
                  : "border-transparent text-muted-foreground hover:text-foreground hover:border-foreground/25",
              )}
            >
              {Icon && (
                <Icon
                  className={cn(
                    "h-4 w-4 shrink-0 transition-colors",
                    active ? "text-foreground" : "text-muted-foreground",
                  )}
                />
              )}
              <span>{tab.label}</span>
              {typeof tab.count === "number" && (
                <Badge
                  variant="secondary"
                  className={cn(
                    "text-[11px] font-medium px-1.5 py-0 tabular-nums",
                    active
                      ? "bg-foreground/10 text-foreground"
                      : "text-muted-foreground",
                  )}
                >
                  {tab.count}
                </Badge>
              )}
              {tab.badge}
            </button>
          );
        })}
      </nav>
    </div>
  );
}
