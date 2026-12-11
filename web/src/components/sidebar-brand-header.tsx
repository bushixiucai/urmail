import type { CSSProperties, ReactNode } from "react";
import { Link } from "react-router-dom";
import { Mail, PanelLeftClose, PanelLeftOpen } from "lucide-react";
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
  /**
   * `vellum` renders the paper/ink workspace look (ink square mark, hairline
   * type scale). The default keeps the original look used by the console.
   */
  variant?: "default" | "vellum";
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
  variant = "default",
}: SidebarBrandHeaderProps) {
  const vellum = variant === "vellum";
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

    if (vellum) {
      return (
        <div
          data-testid="sidebar-brand-mark"
          className={cn(
            "flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-[var(--um-ink)] text-[var(--um-ground)]",
            brandBadgeClassName,
          )}
          style={brandBadgeStyle}
        >
          {brandBadgeContent ?? (
            <Mail
              className="h-3.5 w-3.5"
              strokeWidth={2.2}
              aria-hidden="true"
            />
          )}
        </div>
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
      <div
        className={cn(
          "flex items-center justify-center px-2 shrink-0",
          vellum ? "h-10" : "h-12",
        )}
      >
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
    <div
      className={cn(
        "flex items-center justify-between gap-2 shrink-0",
        vellum ? "h-10 px-2" : "h-12 px-3",
      )}
    >
      <Link
        to={to}
        onClick={onNavigate}
        className={cn(
          "flex items-center min-w-0",
          vellum ? "gap-[9px]" : "gap-2",
        )}
      >
        {renderBrandMark()}
        <div className="min-w-0">
          <div
            className={cn(
              "font-semibold leading-tight truncate",
              vellum
                ? "text-[15px] tracking-[-0.02em] text-[var(--um-ink)]"
                : "text-sm text-foreground",
            )}
          >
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
