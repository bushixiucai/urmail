import type { CSSProperties, ReactNode } from "react";
import { Link } from "react-router-dom";
import { PanelLeftClose, PanelLeftOpen } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

export interface SidebarBrandHeaderProps {
  to: string;
  brandName: string;
  subtitle?: string;
  logoUrl?: string | null;
  brandBadgeContent?: ReactNode;
  brandBadgeClassName?: string;
  brandBadgeStyle?: CSSProperties;
  collapsed: boolean;
  showCollapseButton?: boolean;
  onToggleCollapse: () => void;
  collapseLabel: string;
  expandLabel: string;
  toggleTestId?: string;
  onNavigate?: () => void;
}

export function SidebarBrandHeader({
  to,
  brandName,
  subtitle,
  logoUrl,
  brandBadgeContent,
  brandBadgeClassName,
  brandBadgeStyle,
  collapsed,
  showCollapseButton = true,
  onToggleCollapse,
  collapseLabel,
  expandLabel,
  toggleTestId,
  onNavigate,
}: SidebarBrandHeaderProps) {
  const renderBrandMark = () => {
    if (logoUrl) {
      return (
        <img
          src={logoUrl}
          alt={brandName}
          className="h-6 max-w-[104px] object-contain shrink-0"
        />
      );
    }

    return (
      <div
        className={cn(
          "h-7 w-7 rounded-md flex items-center justify-center font-bold text-xs shrink-0 bg-primary text-primary-foreground",
          brandBadgeClassName,
        )}
        style={brandBadgeStyle}
      >
        {brandBadgeContent ?? brandName.slice(0, 1).toUpperCase()}
      </div>
    );
  };

  if (collapsed) {
    return (
      <div className="h-12 flex items-center justify-center px-2 shrink-0">
        <div className="group relative flex h-9 w-9 items-center justify-center">
          <Link
            to={to}
            onClick={onNavigate}
            title={brandName}
            aria-label={brandName}
            className={cn(
              "flex h-9 w-9 items-center justify-center rounded-lg transition-opacity duration-150",
              showCollapseButton &&
                "group-hover:opacity-0 group-focus-within:opacity-0",
            )}
          >
            {renderBrandMark()}
          </Link>

          {showCollapseButton && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  data-testid={toggleTestId}
                  aria-label={expandLabel}
                  onClick={onToggleCollapse}
                  className="absolute inset-0 h-9 w-9 text-muted-foreground hover:text-foreground opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 transition-opacity duration-150"
                >
                  <PanelLeftOpen className="h-4 w-4" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="right">{expandLabel}</TooltipContent>
            </Tooltip>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="h-12 flex items-center justify-between gap-2 px-3 shrink-0">
      <Link
        to={to}
        onClick={onNavigate}
        className="flex items-center gap-2 min-w-0"
      >
        {renderBrandMark()}
        <div className="min-w-0">
          <div className="text-sm font-semibold leading-tight truncate text-foreground">
            {brandName}
          </div>
          {subtitle && (
            <div className="text-[11px] text-muted-foreground truncate">
              {subtitle}
            </div>
          )}
        </div>
      </Link>

      {showCollapseButton && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          data-testid={toggleTestId}
          className="h-7 w-7 shrink-0 text-muted-foreground hover:text-foreground"
          aria-label={collapseLabel}
          onClick={onToggleCollapse}
        >
          <PanelLeftClose className="h-4 w-4" />
        </Button>
      )}
    </div>
  );
}
