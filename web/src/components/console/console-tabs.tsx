import type { ComponentType } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";

export interface ConsoleTabItem<T extends string = string> {
  id: T;
  label: string;
  icon?: ComponentType<{ className?: string }>;
  count?: number;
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
    <div className={cn("border-b border-border", className)}>
      <nav
        className="flex flex-wrap gap-1 -mb-px overflow-x-auto"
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
                "inline-flex items-center gap-2 px-3.5 py-2.5 text-sm font-medium border-b-2 transition-colors whitespace-nowrap cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-t-md",
                active
                  ? "border-primary text-foreground font-semibold"
                  : "border-transparent text-muted-foreground hover:text-foreground hover:border-border",
              )}
            >
              {Icon && <Icon className="h-4 w-4 shrink-0" />}
              <span>{tab.label}</span>
              {typeof tab.count === "number" && (
                <Badge variant="secondary" className="text-[11px] px-1.5 py-0">
                  {tab.count}
                </Badge>
              )}
            </button>
          );
        })}
      </nav>
    </div>
  );
}
