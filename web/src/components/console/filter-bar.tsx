import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { RefreshCw, RotateCcw, Search, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

interface FilterBarProps {
  search?: string;
  onSearchChange?: (next: string) => void;
  searchPlaceholder?: string;
  debounceMs?: number;
  filters?: ReactNode;
  actions?: ReactNode;
  onRefresh?: () => void;
  refreshing?: boolean;
  onReset?: () => void;
  hasActiveFilters?: boolean;
  className?: string;
}

export function FilterBar({
  search = "",
  onSearchChange,
  searchPlaceholder,
  debounceMs = 250,
  filters,
  actions,
  onRefresh,
  refreshing = false,
  onReset,
  hasActiveFilters = false,
  className,
}: FilterBarProps) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState(search);

  useEffect(() => {
    setDraft(search);
  }, [search]);

  useEffect(() => {
    if (!onSearchChange) return;
    if (draft === search) return;
    const timer = window.setTimeout(() => {
      onSearchChange(draft);
    }, debounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, search, debounceMs, onSearchChange]);

  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-2.5",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
        {onSearchChange && (
          <div className="relative w-full sm:w-64">
            <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5 pointer-events-none" />
            <Input
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              placeholder={
                searchPlaceholder ??
                t("action.search", { defaultValue: "搜索..." })
              }
              className="h-8 pl-8 pr-7 text-xs"
            />
            {draft && (
              <button
                type="button"
                aria-label={t("action.clear", { defaultValue: "清空" })}
                onClick={() => {
                  setDraft("");
                  onSearchChange("");
                }}
                className="absolute right-2 top-2 text-muted-foreground hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        )}
        {filters}
        {hasActiveFilters && onReset && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-8 text-xs text-muted-foreground"
            onClick={onReset}
          >
            <RotateCcw className="h-3.5 w-3.5 mr-1" />
            {t("action.reset", { defaultValue: "重置" })}
          </Button>
        )}
      </div>

      {(actions || onRefresh) && (
        <div className="flex items-center gap-2 shrink-0">
          {actions}
          {onRefresh && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-8 shrink-0"
              disabled={refreshing}
              onClick={onRefresh}
            >
              <RefreshCw
                className={cn(
                  "h-3.5 w-3.5 mr-1.5",
                  refreshing && "animate-spin",
                )}
              />
              {t("action.refresh", { defaultValue: "刷新" })}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
